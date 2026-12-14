package webserver

import (
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
	mu             sync.Mutex
	CurrentPIN     string
	Status         State
	UploadDir      string
	server         *http.Server
	onFileUploaded func(title, savedPath string)
}

func (m *Manager) SetOnFileUploaded(fn func(title, savedPath string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onFileUploaded = fn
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
	onUploaded := m.onFileUploaded
	m.mu.Unlock()

	if status != StateConnected {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	if err := r.ParseMultipartForm(100 << 20); err != nil {
		http.Error(w, "Error parsing multipart form", http.StatusBadRequest)
		return
	}

	var fileHeaders []*multipart.FileHeader
	if r.MultipartForm != nil {
		fileHeaders = append(fileHeaders, r.MultipartForm.File["pdf_file"]...)
		fileHeaders = append(fileHeaders, r.MultipartForm.File["pdf_files"]...)
	}
	if len(fileHeaders) == 0 {
		http.Error(w, "Error retrieving the file", http.StatusBadRequest)
		return
	}

	var uploaded []string
	var failed []string

	for _, fh := range fileHeaders {
		safeName := filepath.Base(strings.TrimSpace(fh.Filename))
		if safeName == "" || safeName == "." || strings.ToLower(filepath.Ext(safeName)) != ".pdf" {
			failed = append(failed, fh.Filename)
			continue
		}

		src, err := fh.Open()
		if err != nil {
			failed = append(failed, fh.Filename)
			continue
		}

		dstPath := filepath.Join(m.UploadDir, safeName)
		dst, err := os.Create(dstPath)
		if err != nil {
			_ = src.Close()
			failed = append(failed, safeName)
			continue
		}

		_, copyErr := io.Copy(dst, src)
		_ = src.Close()
		closeErr := dst.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(dstPath)
			failed = append(failed, safeName)
			continue
		}

		uploaded = append(uploaded, safeName)
		if onUploaded != nil {
			title := strings.TrimSuffix(safeName, filepath.Ext(safeName))
			onUploaded(title, dstPath)
		}
	}

	if len(uploaded) == 0 {
		http.Error(w, "No valid PDF files uploaded", http.StatusBadRequest)
		return
	}

	msg := "File uploaded successfully"
	if len(uploaded) > 1 {
		msg = fmt.Sprintf("%d files uploaded successfully", len(uploaded))
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"message":  msg,
		"uploaded": uploaded,
		"count":    len(uploaded),
		"failed":   failed,
	})
}

func (m *Manager) GetStatus() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Status
}
