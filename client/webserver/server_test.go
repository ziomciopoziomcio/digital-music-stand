package webserver_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ziomciopoziomcio/digital-music-stand/client/webserver"
)

func postPDFUpload(t *testing.T, url, filename string, payload []byte) *http.Response {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("pdf_file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	_, _ = fw.Write(payload)
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST upload: %v", err)
	}
	return resp
}

func TestWebserver_PINStateMachineAndPDFUpload(t *testing.T) {
	uploadDir := t.TempDir()
	mgr := webserver.NewManager(uploadDir)
	handler, err := mgr.Handler()
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()

	if mgr.GetStatus() != webserver.StateIdle {
		t.Fatalf("expected initial state idle, got %s", mgr.GetStatus())
	}

	// Upload rejected while idle
	pdfBytes := []byte("%PDF-1.4\n%uploaded-score\n%%EOF\n")
	respIdle := postPDFUpload(t, srv.URL+"/api/upload", "chart.pdf", pdfBytes)
	respIdle.Body.Close()
	if respIdle.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 upload while idle, got %d", respIdle.StatusCode)
	}

	// Request PIN -> transitions to pending
	respPin, err := http.Get(srv.URL + "/api/request_pin")
	if err != nil {
		t.Fatalf("GET /api/request_pin: %v", err)
	}
	var pinBody map[string]string
	_ = json.NewDecoder(respPin.Body).Decode(&pinBody)
	respPin.Body.Close()

	pin := pinBody["pin"]
	if len(pin) != 4 {
		t.Fatalf("expected 4-digit PIN, got %q", pin)
	}
	if mgr.GetStatus() != webserver.StatePending {
		t.Fatalf("expected pending state after request_pin, got %s", mgr.GetStatus())
	}

	// Upload still rejected while pending
	respPending := postPDFUpload(t, srv.URL+"/api/upload", "chart.pdf", pdfBytes)
	respPending.Body.Close()
	if respPending.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 upload while pending, got %d", respPending.StatusCode)
	}

	// Wrong PIN fails confirmation
	badPin := "9999"
	if badPin == pin {
		badPin = "0000"
	}
	if mgr.ConfirmPIN(badPin) {
		t.Fatalf("ConfirmPIN(%q) should fail when actual PIN is %q", badPin, pin)
	}
	if mgr.GetStatus() != webserver.StatePending {
		t.Fatalf("expected state to remain pending after wrong PIN")
	}

	// Correct PIN transitions to connected
	if !mgr.ConfirmPIN(pin) {
		t.Fatalf("ConfirmPIN(%q) failed", pin)
	}
	if mgr.GetStatus() != webserver.StateConnected {
		t.Fatalf("expected connected state after ConfirmPIN, got %s", mgr.GetStatus())
	}

	// /api/status reflects connected
	respStatus, err := http.Get(srv.URL + "/api/status")
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	var stBody map[string]string
	_ = json.NewDecoder(respStatus.Body).Decode(&stBody)
	respStatus.Body.Close()
	if stBody["status"] != string(webserver.StateConnected) {
		t.Errorf("expected status 'connected', got %q", stBody["status"])
	}

	// Upload succeeds and writes exact PDF bytes
	respOK := postPDFUpload(t, srv.URL+"/api/upload", "chart.pdf", pdfBytes)
	respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 upload when connected, got %d", respOK.StatusCode)
	}

	savedBytes, err := os.ReadFile(filepath.Join(uploadDir, "chart.pdf"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if !bytes.Equal(savedBytes, pdfBytes) {
		t.Errorf("uploaded file content mismatch: got %q, want %q", string(savedBytes), string(pdfBytes))
	}
}

func TestWebserver_NetworkAddressHelpers(t *testing.T) {
	bcasts := webserver.GetBroadcastAddresses()
	if len(bcasts) == 0 {
		t.Fatalf("expected at least 255.255.255.255 from GetBroadcastAddresses")
	}
	hasLimited := false
	for _, ip := range bcasts {
		if ip.String() == "255.255.255.255" {
			hasLimited = true
		}
	}
	if !hasLimited {
		t.Errorf("expected 255.255.255.255 in broadcast addresses, got %v", bcasts)
	}

	localIP := webserver.GetLocalIP()
	if localIP == "" {
		t.Errorf("expected non-empty GetLocalIP()")
	}
	_ = webserver.GetLocalIPv4Addresses()
}

func TestWebserver_StartAndStop(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	mgr := webserver.NewManager(t.TempDir())
	if err := mgr.Start(port); err != nil {
		t.Fatalf("Start(%d) failed: %v", port, err)
	}
	if err := mgr.Stop(); err != nil {
		t.Fatalf("Stop() failed: %v", err)
	}
}
