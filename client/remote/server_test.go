package remote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
)

func writeMinimalValidPDF(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	var offsets []int
	addObj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	addObj("<< /Type /Catalog /Pages 2 0 R >>")
	addObj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	addObj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << >> /Contents 4 0 R >>")
	stream := "0 0 0 rg 20 20 160 160 re f"
	addObj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))

	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatalf("write minimal PDF: %v", err)
	}
}

func TestRemoteServer_UDPDiscovery(t *testing.T) {
	srv := NewServer(0, nil, "ViolinStand")

	srvAddr, err := net.ResolveUDPAddr("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve udp: %v", err)
	}
	udpConn, err := net.ListenUDP("udp4", srvAddr)
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer udpConn.Close()

	done := make(chan struct{})
	go func() {
		srv.serveUDPDiscovery(udpConn)
		close(done)
	}()

	cliConn, err := net.DialUDP("udp4", nil, udpConn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer cliConn.Close()

	_ = cliConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := cliConn.Write([]byte("DMS_DISCOVER")); err != nil {
		t.Fatalf("write DMS_DISCOVER: %v", err)
	}

	buf := make([]byte, 256)
	n, err := cliConn.Read(buf)
	if err != nil {
		t.Fatalf("read discovery response: %v", err)
	}
	want := fmt.Sprintf("%s|ViolinStand", srv.GetPIN())
	if string(buf[:n]) != want {
		t.Fatalf("discovery payload = %q, want %q", string(buf[:n]), want)
	}

	_ = udpConn.Close()
	<-done
}

func TestRemoteServer_HTTPAuthAndEndpoints(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	db, err := localdb.NewDBManager(filepath.Join(workDir, "remote_test.db"))
	if err != nil {
		t.Fatalf("NewDBManager: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	srcPDF := filepath.Join(workDir, "score.pdf")
	writeMinimalValidPDF(t, srcPDF)
	scoreID, err := db.AddScore("Remote Test Score", srcPDF)
	if err != nil {
		t.Fatalf("AddScore: %v", err)
	}

	srv := NewServer(0, db, "MainStand")
	srv.SetState(ConcertState{
		ConcertID:      "c-100",
		ConcertName:    "Evening Concert",
		CurrentItemIdx: 2,
		CurrentPage:    4,
		TotalPages:     12,
		CurrentScoreID: scoreID,
	})

	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	pin := srv.GetPIN()
	wrongPIN := "9999"
	if wrongPIN == pin {
		wrongPIN = "0000"
	}

	// 1. Missing and invalid X-Remote-PIN rejected across all endpoints
	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/state"},
		{http.MethodPost, "/api/command"},
		{http.MethodGet, "/api/scores"},
		{http.MethodGet, "/api/render?id=" + scoreID + "&page=0"},
		{http.MethodGet, "/api/pair"},
	}

	for _, ep := range endpoints {
		for _, hdrPin := range []string{"", wrongPIN} {
			req, _ := http.NewRequest(ep.method, httpSrv.URL+ep.path, nil)
			if hdrPin != "" {
				req.Header.Set("X-Remote-PIN", hdrPin)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("request %s %s: %v", ep.method, ep.path, err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s %s with pin=%q: got %d, want 401", ep.method, ep.path, hdrPin, resp.StatusCode)
			}
		}
	}

	// 2. Valid PIN -> /api/state
	reqState, _ := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/state", nil)
	reqState.Header.Set("X-Remote-PIN", pin)
	respState, err := http.DefaultClient.Do(reqState)
	if err != nil {
		t.Fatalf("GET /api/state: %v", err)
	}
	var gotState ConcertState
	_ = json.NewDecoder(respState.Body).Decode(&gotState)
	respState.Body.Close()
	if respState.StatusCode != http.StatusOK || gotState.ConcertID != "c-100" || gotState.CurrentPage != 4 {
		t.Fatalf("unexpected /api/state response: status=%d state=%+v", respState.StatusCode, gotState)
	}

	// 3. Valid PIN -> /api/command
	reqCmd, _ := http.NewRequest(http.MethodPost, httpSrv.URL+"/api/command", strings.NewReader(`{"action":"NEXT_PAGE","value":5}`))
	reqCmd.Header.Set("X-Remote-PIN", pin)
	respCmd, err := http.DefaultClient.Do(reqCmd)
	if err != nil {
		t.Fatalf("POST /api/command: %v", err)
	}
	respCmd.Body.Close()
	if respCmd.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/command status=%d", respCmd.StatusCode)
	}
	select {
	case cmd := <-srv.CommandChan:
		if cmd.Action != "NEXT_PAGE" || cmd.Value != 5 {
			t.Errorf("unexpected command: %+v", cmd)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for CommandChan")
	}

	// 4. Valid PIN -> /api/scores
	reqScores, _ := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/scores", nil)
	reqScores.Header.Set("X-Remote-PIN", pin)
	respScores, err := http.DefaultClient.Do(reqScores)
	if err != nil {
		t.Fatalf("GET /api/scores: %v", err)
	}
	var gotScores []localdb.Score
	_ = json.NewDecoder(respScores.Body).Decode(&gotScores)
	respScores.Body.Close()
	if respScores.StatusCode != http.StatusOK || len(gotScores) != 1 || gotScores[0].ID != scoreID {
		t.Fatalf("unexpected /api/scores: status=%d scores=%+v", respScores.StatusCode, gotScores)
	}

	// 5. Valid PIN -> /api/render produces decodable PNG
	reqRender, _ := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/render?id="+scoreID+"&page=0", nil)
	reqRender.Header.Set("X-Remote-PIN", pin)
	respRender, err := http.DefaultClient.Do(reqRender)
	if err != nil {
		t.Fatalf("GET /api/render: %v", err)
	}
	defer respRender.Body.Close()
	if respRender.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/render status=%d", respRender.StatusCode)
	}
	img, err := png.Decode(respRender.Body)
	if err != nil || img.Bounds().Dx() <= 0 {
		t.Fatalf("expected valid PNG from /api/render: err=%v", err)
	}

	// 6. Valid PIN -> /api/pair (accept & reject)
	for _, tc := range []struct {
		accept   bool
		wantCode int
	}{
		{true, http.StatusOK},
		{false, http.StatusForbidden},
	} {
		go func(acc bool) {
			pr := <-srv.PairRequestChan
			pr.ResponseChan <- acc
		}(tc.accept)

		reqPair, _ := http.NewRequest(http.MethodGet, httpSrv.URL+"/api/pair", nil)
		reqPair.Header.Set("X-Remote-PIN", pin)
		respPair, err := http.DefaultClient.Do(reqPair)
		if err != nil {
			t.Fatalf("GET /api/pair: %v", err)
		}
		respPair.Body.Close()
		if respPair.StatusCode != tc.wantCode {
			t.Errorf("pair accept=%v: got status %d, want %d", tc.accept, respPair.StatusCode, tc.wantCode)
		}
	}
}

func TestRemoteServer_SetProfileNameUpdatesUDPDiscovery(t *testing.T) {
	srv := NewServer(0, nil, "Initial Stand")
	if got := srv.GetProfileName(); got != "Initial Stand" {
		t.Fatalf("initial GetProfileName: got %q, want %q", got, "Initial Stand")
	}

	srvAddr, err := net.ResolveUDPAddr("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve udp: %v", err)
	}
	udpConn, err := net.ListenUDP("udp4", srvAddr)
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer udpConn.Close()

	done := make(chan struct{})
	go func() {
		srv.serveUDPDiscovery(udpConn)
		close(done)
	}()

	srv.SetProfileName("Renamed Stand")
	if got := srv.GetProfileName(); got != "Renamed Stand" {
		t.Fatalf("after SetProfileName: got %q, want %q", got, "Renamed Stand")
	}

	cliConn, err := net.DialUDP("udp4", nil, udpConn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	defer cliConn.Close()

	_ = cliConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := cliConn.Write([]byte("DMS_DISCOVER")); err != nil {
		t.Fatalf("write DMS_DISCOVER: %v", err)
	}

	buf := make([]byte, 256)
	n, err := cliConn.Read(buf)
	if err != nil {
		t.Fatalf("read discovery response: %v", err)
	}

	parts := strings.Split(string(buf[:n]), "|")
	if len(parts) != 2 || parts[1] != "Renamed Stand" {
		t.Fatalf("unexpected UDP discovery payload after rename: %q", string(buf[:n]))
	}

	_ = udpConn.Close()
	<-done
}
