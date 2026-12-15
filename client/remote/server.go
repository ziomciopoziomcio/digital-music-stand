package remote

import (
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
	"github.com/ziomciopoziomcio/digital-music-stand/client/pdf"
	"github.com/ziomciopoziomcio/digital-music-stand/client/webserver"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/syncpb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type ConcertState struct {
	ConcertID      string   `json:"concert_id"`
	ConcertName    string   `json:"concert_name"`
	CurrentItemIdx int      `json:"current_item_idx"`
	CurrentPage    int      `json:"current_page"`
	TotalPages     int      `json:"total_pages"`
	IsTimerRunning bool     `json:"is_timer_running"`
	TimerSeconds   int      `json:"timer_seconds"`
	IsLocked       bool     `json:"is_locked"`
	Setlist        []string `json:"setlist"`
	CurrentScoreID string   `json:"current_score_id"`
	CurrentPDFPath string   `json:"-"`
}

type Command struct {
	Action  string `json:"action"`
	Value   int    `json:"value"`
	Payload string `json:"payload"`
}

type PeerInfo struct {
	IP        string
	Port      int
	ConcertID string
	LastSeen  time.Time
}

type PairRequest struct {
	IP           string
	ResponseChan chan bool
}

type p2pStreamWrapper struct {
	stream syncpb.LiveSyncService_SyncConcertStreamServer
	mu     sync.Mutex
	closed bool
}

func (w *p2pStreamWrapper) send(resp *syncpb.SyncResponse) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return io.ErrClosedPipe
	}
	return w.stream.Send(resp)
}

type Server struct {
	syncpb.UnimplementedLiveSyncServiceServer
	mu          sync.RWMutex
	PIN         string
	State       ConcertState
	CommandChan chan Command

	ProfileName     string
	PairRequestChan chan PairRequest

	server           *http.Server
	port             int
	db               *localdb.DBManager
	grpcServer       *grpc.Server
	grpcPort         int
	localStreams     map[string]map[syncpb.LiveSyncService_SyncConcertStreamServer]*p2pStreamWrapper
	lastLeaderState  map[string]*syncpb.SyncResponse
	peers            map[string]PeerInfo
	isLeading        bool
	activeCID        string
	udpDiscoveryConn *net.UDPConn
	p2pListenConn    *net.UDPConn
	stopped          bool
	stopChan         chan struct{}
	stopOnce         sync.Once
}

func NewServer(port int, db *localdb.DBManager, profileName string) *Server {
	return &Server{
		PIN:             fmt.Sprintf("%04d", rand.Intn(10000)),
		CommandChan:     make(chan Command, 20),
		ProfileName:     profileName,
		PairRequestChan: make(chan PairRequest),
		port:            port,
		db:              db,
		grpcPort:        50052,
		localStreams:    make(map[string]map[syncpb.LiveSyncService_SyncConcertStreamServer]*p2pStreamWrapper),
		lastLeaderState: make(map[string]*syncpb.SyncResponse),
		peers:           make(map[string]PeerInfo),
		stopChan:        make(chan struct{}),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/command", s.handleCommand)
	mux.HandleFunc("/api/scores", s.handleScores)
	mux.HandleFunc("/api/render", s.handleRender)
	mux.HandleFunc("/api/pair", s.handlePair)
	return mux
}

func (s *Server) GetGRPCPort() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.grpcPort
}

func (s *Server) SetProfileName(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ProfileName = name
}

func (s *Server) GetProfileName() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ProfileName
}

func (s *Server) Start() {
	s.mu.Lock()
	s.server = &http.Server{Addr: fmt.Sprintf("0.0.0.0:%d", s.port), Handler: s.Handler()}
	httpSrv := s.server
	desiredGRPCPort := s.grpcPort
	s.mu.Unlock()

	go httpSrv.ListenAndServe()
	go s.startUDPDiscovery()
	go s.p2pListenLoop()

	lis, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", desiredGRPCPort))
	if err != nil {
		lis, err = net.Listen("tcp4", "0.0.0.0:0")
	}
	if err == nil {
		tcpAddr, ok := lis.Addr().(*net.TCPAddr)
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			_ = lis.Close()
			return
		}
		if ok && tcpAddr.Port > 0 {
			s.grpcPort = tcpAddr.Port
		}
		s.grpcServer = grpc.NewServer()
		syncpb.RegisterLiveSyncServiceServer(s.grpcServer, s)
		gs := s.grpcServer
		s.mu.Unlock()

		go gs.Serve(lis)
		go s.p2pBroadcastLoop()
	}
}

func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopChan)
	})
	s.mu.Lock()
	s.stopped = true
	httpSrv := s.server
	gs := s.grpcServer
	udpDisc := s.udpDiscoveryConn
	p2pListen := s.p2pListenConn
	s.server = nil
	s.grpcServer = nil
	s.udpDiscoveryConn = nil
	s.p2pListenConn = nil
	s.mu.Unlock()

	if httpSrv != nil {
		_ = httpSrv.Close()
	}
	if gs != nil {
		gs.Stop()
	}
	if udpDisc != nil {
		_ = udpDisc.Close()
	}
	if p2pListen != nil {
		_ = p2pListen.Close()
	}
}

func (s *Server) SetLeading(concertID string, leading bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !leading && s.activeCID != "" {
		delete(s.lastLeaderState, s.activeCID)
	}
	s.isLeading = leading
	s.activeCID = concertID
}

func (s *Server) p2pBroadcastLoop() {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return
	}
	defer conn.Close()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		s.mu.RLock()
		leading := s.isLeading
		cid := s.activeCID
		port := s.grpcPort
		s.mu.RUnlock()

		if leading && cid != "" && port > 0 {
			ip := webserver.GetLocalIP()
			msg := []byte(fmt.Sprintf("DMS_P2P|%s|%s|%d", cid, ip, port))
			for _, bcastIP := range webserver.GetBroadcastAddresses() {
				dst := &net.UDPAddr{IP: bcastIP, Port: 8091}
				_, _ = conn.WriteTo(msg, dst)
			}
		}

		select {
		case <-s.stopChan:
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) handleP2PPacket(raw string, localIP string) bool {
	var localIPs []string
	if localIP != "" {
		localIPs = []string{localIP}
	}
	return s.handleP2PPacketFrom(raw, "", localIPs)
}

func (s *Server) handleP2PPacketFrom(raw string, senderIP string, localIPs []string) bool {
	parts := strings.Split(strings.TrimSpace(raw), "|")
	if len(parts) != 4 || parts[0] != "DMS_P2P" {
		return false
	}

	cid := parts[1]
	ip := parts[2]
	port, err := strconv.Atoi(parts[3])
	if err != nil || cid == "" || port <= 0 {
		return false
	}

	if ip == "" || ip == "127.0.0.1" || ip == "0.0.0.0" {
		ip = senderIP
	}
	if ip == "" {
		return false
	}
	for _, lip := range localIPs {
		if ip == lip {
			return false
		}
	}

	s.mu.Lock()
	s.peers[cid] = PeerInfo{
		IP:        ip,
		Port:      port,
		ConcertID: cid,
		LastSeen:  time.Now(),
	}
	s.mu.Unlock()
	return true
}

func (s *Server) p2pListenLoop() {
	addr, _ := net.ResolveUDPAddr("udp4", ":8091")
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	s.p2pListenConn = conn
	s.mu.Unlock()
	defer conn.Close()

	buf := make([]byte, 1024)
	for {
		select {
		case <-s.stopChan:
			return
		default:
		}
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		senderIP := ""
		if remoteAddr != nil && remoteAddr.IP != nil {
			senderIP = remoteAddr.IP.String()
		}
		s.handleP2PPacketFrom(string(buf[:n]), senderIP, webserver.GetLocalIPv4Addresses())
	}
}

func (s *Server) GetDiscoveredPeers() []PeerInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var list []PeerInfo
	now := time.Now()
	for _, p := range s.peers {
		if now.Sub(p.LastSeen) < 10*time.Second {
			list = append(list, p)
		}
	}
	return list
}

func (s *Server) GetPeerForConcert(concertID string) (PeerInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	p, ok := s.peers[concertID]
	if ok && time.Since(p.LastSeen) < 10*time.Second {
		return p, true
	}
	return PeerInfo{}, false
}

func cloneSyncResponse(src *syncpb.SyncResponse) *syncpb.SyncResponse {
	if src == nil {
		return nil
	}
	return proto.Clone(src).(*syncpb.SyncResponse)
}

func (s *Server) SyncConcertStream(stream syncpb.LiveSyncService_SyncConcertStreamServer) error {
	req, err := stream.Recv()
	if err != nil {
		return err
	}
	cid := req.GetConcertId()
	wrapper := &p2pStreamWrapper{stream: stream}

	s.mu.Lock()
	if s.localStreams[cid] == nil {
		s.localStreams[cid] = make(map[syncpb.LiveSyncService_SyncConcertStreamServer]*p2pStreamWrapper)
	}
	s.localStreams[cid][stream] = wrapper
	cached := cloneSyncResponse(s.lastLeaderState[cid])
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if s.localStreams[cid] != nil {
			delete(s.localStreams[cid], stream)
			if len(s.localStreams[cid]) == 0 {
				delete(s.localStreams, cid)
			}
		}
		s.mu.Unlock()

		wrapper.mu.Lock()
		wrapper.closed = true
		wrapper.mu.Unlock()
	}()

	if cached != nil {
		_ = wrapper.send(cached)
	}

	for {
		req, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		if req.GetAction() == syncpb.ActionType_REQUEST_STATE {
			s.mu.RLock()
			stateResp := cloneSyncResponse(s.lastLeaderState[cid])
			s.mu.RUnlock()
			if stateResp != nil {
				_ = wrapper.send(stateResp)
			}
			continue
		}

		resp := &syncpb.SyncResponse{
			ConcertId:    req.GetConcertId(),
			Action:       req.GetAction(),
			PageNumber:   req.GetPageNumber(),
			ItemIndex:    req.GetItemIndex(),
			TimerSeconds: req.GetTimerSeconds(),
			IsAccent:     req.GetIsAccent(),
			IsLeader:     req.GetIsLeader(),
			TimestampMs:  time.Now().UnixMilli(),
			Payload:      req.GetPayload(),
		}

		s.mu.RLock()
		room := s.localStreams[cid]
		targets := make([]*p2pStreamWrapper, 0, len(room))
		for st, w := range room {
			if st != stream {
				targets = append(targets, w)
			}
		}
		s.mu.RUnlock()

		for _, w := range targets {
			_ = w.send(resp)
		}
	}
}

func (s *Server) BroadcastLocal(req *syncpb.SyncRequest) {
	cid := req.GetConcertId()
	resp := &syncpb.SyncResponse{
		ConcertId:    req.GetConcertId(),
		Action:       req.GetAction(),
		PageNumber:   req.GetPageNumber(),
		ItemIndex:    req.GetItemIndex(),
		TimerSeconds: req.GetTimerSeconds(),
		IsAccent:     req.GetIsAccent(),
		IsLeader:     req.GetIsLeader(),
		TimestampMs:  time.Now().UnixMilli(),
		Payload:      req.GetPayload(),
	}

	s.mu.Lock()
	if req.GetAction() == syncpb.ActionType_STATE_UPDATE && req.GetIsLeader() {
		s.lastLeaderState[cid] = cloneSyncResponse(resp)
	} else if req.GetAction() == syncpb.ActionType_STOP_LEADING {
		delete(s.lastLeaderState, cid)
	}
	room := s.localStreams[cid]
	targets := make([]*p2pStreamWrapper, 0, len(room))
	for _, w := range room {
		targets = append(targets, w)
	}
	s.mu.Unlock()

	for _, w := range targets {
		_ = w.send(resp)
	}
}

func (s *Server) SetState(state ConcertState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.State = state
}

func (s *Server) GetPIN() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.PIN
}

func (s *Server) auth(w http.ResponseWriter, r *http.Request) bool {
	pin := r.Header.Get("X-Remote-PIN")
	s.mu.RLock()
	valid := (pin == s.PIN)
	s.mu.RUnlock()

	if !valid {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return valid
	}
	return valid
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if !s.auth(w, r) {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.State)
}

func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.auth(w, r) {
		return
	}
	var cmd Command
	if err := json.NewDecoder(r.Body).Decode(&cmd); err == nil {
		select {
		case s.CommandChan <- cmd:
		default:
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleScores(w http.ResponseWriter, r *http.Request) {
	if !s.auth(w, r) {
		return
	}
	scores, err := s.db.GetScores()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(scores)
}

func (s *Server) handleRender(w http.ResponseWriter, r *http.Request) {
	if !s.auth(w, r) {
		return
	}
	id := r.URL.Query().Get("id")
	pageStr := r.URL.Query().Get("page")
	page, _ := strconv.Atoi(pageStr)

	filePath, err := s.db.GetScoreFilePath(id)
	if err != nil {
		http.Error(w, "Score not found", http.StatusNotFound)
		return
	}

	if _, err := os.Stat(filePath); err != nil {
		http.Error(w, "File not found", http.StatusNotFound)
		return
	}

	mgr, err := pdf.NewManager(filePath)
	if err != nil {
		http.Error(w, "PDF error", http.StatusInternalServerError)
		return
	}
	defer mgr.Close()

	img, err := mgr.GetPageImage(page)
	if err != nil {
		http.Error(w, "Page error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "image/png")
	png.Encode(w, img)
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	if !s.auth(w, r) {
		return
	}
	respChan := make(chan bool)
	s.PairRequestChan <- PairRequest{
		IP:           r.RemoteAddr,
		ResponseChan: respChan,
	}

	accepted := <-respChan
	if accepted {
		w.WriteHeader(http.StatusOK)
	} else {
		http.Error(w, "Rejected", http.StatusForbidden)
	}
}

func (s *Server) serveUDPDiscovery(conn *net.UDPConn) {
	buf := make([]byte, 1024)
	for {
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if string(buf[:n]) == "DMS_DISCOVER" {
			payload := fmt.Sprintf("%s|%s", s.GetPIN(), s.GetProfileName())
			_, _ = conn.WriteToUDP([]byte(payload), remoteAddr)
		}
	}
}

func (s *Server) startUDPDiscovery() {
	addr, err := net.ResolveUDPAddr("udp4", ":8090")
	if err != nil {
		return
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	s.udpDiscoveryConn = conn
	s.mu.Unlock()
	defer conn.Close()

	s.serveUDPDiscovery(conn)
}
