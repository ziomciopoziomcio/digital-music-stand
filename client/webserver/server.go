package webserver

import (
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

//go:embed static
var staticFiles embed.FS

type State string

const (
	StateIdle      State = "idle"
	StatePending   State = "pending"
	StateConnected State = "connected"
)

type Manager struct {
	mu         sync.Mutex
	CurrentPIN string
	Status     State
	UploadDir  string
	server     *http.Server
}

func NewManager(uploadDir string) *Manager {
	os.MkdirAll(uploadDir, 0755)
	return &Manager{
		UploadDir: uploadDir,
		Status:    StateIdle,
	}
}

func GetLocalIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err == nil {
		defer conn.Close()
		if localAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok && localAddr.IP != nil && !localAddr.IP.IsLoopback() {
			return localAddr.IP.String()
		}
	}

	addrs := GetLocalIPv4Addresses()
	for _, addr := range addrs {
		if ip := net.ParseIP(addr); ip != nil && ip.IsPrivate() {
			return addr
		}
	}
	if len(addrs) > 0 {
		return addrs[0]
	}
	return "127.0.0.1"
}

// GetLocalIPv4Addresses returns all active non-loopback IPv4 interface addresses.
func GetLocalIPv4Addresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var result []string
	seen := make(map[string]bool)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			s := ip4.String()
			if !seen[s] {
				seen[s] = true
				result = append(result, s)
			}
		}
	}
	return result
}

// GetBroadcastAddresses returns directed subnet broadcast addresses for active IPv4
// interfaces followed by the limited broadcast address 255.255.255.255.
func GetBroadcastAddresses() []net.IP {
	ifaces, err := net.Interfaces()
	var result []net.IP
	seen := make(map[string]bool)

	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				ipNet, ok := addr.(*net.IPNet)
				if !ok || ipNet.IP == nil {
					continue
				}
				ip4 := ipNet.IP.To4()
				if ip4 == nil || ip4.IsLoopback() || len(ipNet.Mask) != 4 {
					continue
				}
				bcast := make(net.IP, 4)
				for i := 0; i < 4; i++ {
					bcast[i] = ip4[i] | ^ipNet.Mask[i]
				}
				key := bcast.String()
				if !seen[key] {
					seen[key] = true
					result = append(result, bcast)
				}
			}
		}
	}

	limited := net.IPv4bcast.To4()
	if !seen[limited.String()] {
		result = append(result, limited)
	}
	return result
}

func (m *Manager) Handler() (http.Handler, error) {
	mux := http.NewServeMux()

	subFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("failed to create sub filesystem: %w", err)
	}

	mux.Handle("/", http.FileServer(http.FS(subFS)))

	mux.HandleFunc("/api/request_pin", m.handleRequestPin)
	mux.HandleFunc("/api/status", m.handleStatus)
	mux.HandleFunc("/api/upload", m.handleUpload)

	return mux, nil
}

func (m *Manager) Start(port int) error {
	handler, err := m.Handler()
	if err != nil {
		return err
	}

	addr := fmt.Sprintf("0.0.0.0:%d", port)
	srv := &http.Server{
		Addr:    addr,
		Handler: handler,
	}

	m.mu.Lock()
	m.server = srv
	m.mu.Unlock()

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Printf("WEB SERVER ERROR: %v\n", err)
		}
	}()
	return nil
}

func (m *Manager) Stop() error {
	m.mu.Lock()
	srv := m.server
	m.server = nil
	m.mu.Unlock()
	if srv != nil {
		return srv.Close()
	}
	return nil
}

func (m *Manager) ConfirmPIN(pin string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.Status == StatePending && m.CurrentPIN == pin {
		m.Status = StateConnected
		return true
	}
	return false
}

func (m *Manager) handleRequestPin(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n, _ := rand.Int(rand.Reader, big.NewInt(10000))
	m.CurrentPIN = fmt.Sprintf("%04d", n)
	m.Status = StatePending

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"pin": m.CurrentPIN})
}

func (m *Manager) handleStatus(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": string(m.Status)})
}

func (m *Manager) handleUpload(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	status := m.Status
	m.mu.Unlock()

	if status != StateConnected {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	r.ParseMultipartForm(10 << 20)

	file, handler, err := r.FormFile("pdf_file")
	if err != nil {
		http.Error(w, "Error retrieving the file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	dstPath := filepath.Join(m.UploadDir, handler.Filename)
	dst, err := os.Create(dstPath)
	if err != nil {
		http.Error(w, "Error saving file", http.StatusInternalServerError)
		return
	}
	defer dst.Close()

	io.Copy(dst, file)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"message": "File uploaded successfully"})
}

func (m *Manager) GetStatus() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Status
}
