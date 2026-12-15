package plugins

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/hypebeast/go-osc/osc"
)

type mockOSCServer struct {
	conn *net.UDPConn
	port int
	mu   sync.Mutex
	vals map[string]interface{}
	done chan struct{}
}

func startMockOSCServer(t *testing.T) *mockOSCServer {
	t.Helper()
	addr, err := net.ResolveUDPAddr("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve udp: %v", err)
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	m := &mockOSCServer{
		conn: conn,
		port: conn.LocalAddr().(*net.UDPAddr).Port,
		vals: map[string]interface{}{
			"/lr/mix/fader":       float32(0.75),
			"/bus/1/mix/fader":    float32(0.50),
			"/ch/03/mix/02/level": float32(0.40),
			"/ch/03/config/name":  "Lead Voc",
			"/bus/2/config/name":  "IEM Drums",
		},
		done: make(chan struct{}),
	}

	go func() {
		defer close(m.done)
		buf := make([]byte, 2048)
		for {
			n, remoteAddr, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			pkt, err := osc.ParsePacket(string(buf[:n]))
			if err != nil {
				continue
			}
			msg, ok := pkt.(*osc.Message)
			if !ok {
				continue
			}

			m.mu.Lock()
			if len(msg.Arguments) == 0 {
				// Query: reply with stored value
				if v, exists := m.vals[msg.Address]; exists {
					reply := osc.NewMessage(msg.Address, v)
					if b, err := reply.MarshalBinary(); err == nil {
						_, _ = conn.WriteToUDP(b, remoteAddr)
					}
				}
			} else {
				// Set: store first argument
				m.vals[msg.Address] = msg.Arguments[0]
			}
			m.mu.Unlock()
		}
	}()

	t.Cleanup(func() {
		_ = conn.Close()
		<-m.done
	})
	return m
}

func TestBehringerXAirPlugin_OSCRoundTrip(t *testing.T) {
	srv := startMockOSCServer(t)

	p := &BehringerXAirPlugin{port: srv.port}
	if p.GetChannelCount() != 16 || p.GetBusCount() != 6 {
		t.Fatalf("unexpected channel/bus count: %d/%d", p.GetChannelCount(), p.GetBusCount())
	}

	if err := p.Connect("127.0.0.1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if !p.GetConnectionStatus() {
		t.Fatalf("expected GetConnectionStatus == true after Connect")
	}

	// Verify initial main fader read
	if vol, err := p.GetMainVolume(); err != nil || vol < 0.74 || vol > 0.76 {
		t.Fatalf("GetMainVolume: got %.4f err=%v, want 0.75", vol, err)
	}

	// Set & read back /lr/mix/fader
	if err := p.SetMainVolume(0.85); err != nil {
		t.Fatalf("SetMainVolume: %v", err)
	}
	// UDP sendOSC uses an independent socket; allow brief scheduling window for loopback delivery
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		v, err := p.GetMainVolume()
		if err == nil && v > 0.84 && v < 0.86 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if v, err := p.GetMainVolume(); err != nil || v < 0.84 || v > 0.86 {
		t.Fatalf("main fader round-trip failed: got %.4f err=%v", v, err)
	}

	// Bus volume (/bus/%d/mix/fader)
	if err := p.SetBusVolume(1, 0.62); err != nil {
		t.Fatalf("SetBusVolume: %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	if bv, err := p.GetBusVolume(1); err != nil || bv < 0.61 || bv > 0.63 {
		t.Errorf("GetBusVolume(1): got %.4f err=%v, want ~0.62", bv, err)
	}

	// Channel send volume (/ch/%02d/mix/%02d/level)
	if err := p.SetChannelSendVolume(3, 2, 0.91); err != nil {
		t.Fatalf("SetChannelSendVolume: %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	if sv, err := p.GetChannelSendVolume(3, 2); err != nil || sv < 0.90 || sv > 0.92 {
		t.Errorf("GetChannelSendVolume(3, 2): got %.4f err=%v, want ~0.91", sv, err)
	}

	// Channel & bus names
	if err := p.SetChannelName(3, "Acoustic Gtr"); err != nil {
		t.Fatalf("SetChannelName: %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	if name, err := p.GetChannelName(3); err != nil || name != "Acoustic Gtr" {
		t.Errorf("GetChannelName(3): got %q err=%v", name, err)
	}
	if bname, err := p.GetBusName(2); err != nil || bname != "IEM Drums" {
		t.Errorf("GetBusName(2): got %q err=%v", bname, err)
	}

	if err := p.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if p.GetConnectionStatus() {
		t.Errorf("expected GetConnectionStatus == false after Disconnect")
	}
}

func TestBehringerXAirPlugin_MuteMainArgumentFraming(t *testing.T) {
	srv := startMockOSCServer(t)
	p := &BehringerXAirPlugin{port: srv.port}
	if err := p.Connect("127.0.0.1"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer func() { _ = p.Disconnect() }()

	waitForValue := func(addr string, want interface{}) {
		t.Helper()
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			srv.mu.Lock()
			val, exists := srv.vals[addr]
			srv.mu.Unlock()
			if exists && val == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		srv.mu.Lock()
		val, exists := srv.vals[addr]
		srv.mu.Unlock()
		t.Fatalf("%s did not receive %#v (got exists=%v val=%#v)", addr, want, exists, val)
	}

	if err := p.MuteMain(true); err != nil {
		t.Fatalf("MuteMain(true): %v", err)
	}
	waitForValue("/lr/mix/on", int32(0))

	if err := p.MuteMain(false); err != nil {
		t.Fatalf("MuteMain(false): %v", err)
	}
	waitForValue("/lr/mix/on", int32(1))

	if err := p.sendOSC("/lr/mix/on", struct{}{}); err == nil {
		t.Fatalf("expected error for unsupported OSC argument type")
	}
}

func TestBehringerXAirPlugin_TimeoutFaultTolerance(t *testing.T) {
	// Bind an ephemeral UDP socket that reads and drops all packets (unresponsive blackhole)
	addr, err := net.ResolveUDPAddr("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve udp: %v", err)
	}
	blackhole, err := net.ListenUDP("udp4", addr)
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer blackhole.Close()

	// Drain packets without replying so Windows does not emit ICMP Port Unreachable
	go func() {
		buf := make([]byte, 1024)
		for {
			if _, _, err := blackhole.ReadFromUDP(buf); err != nil {
				return
			}
		}
	}()

	port := blackhole.LocalAddr().(*net.UDPAddr).Port
	p := &BehringerXAirPlugin{port: port}

	start := time.Now()
	err = p.Connect("127.0.0.1")
	elapsed := time.Since(start)

	if err == nil {
		t.Fatalf("expected Connect to blackhole UDP port to fail with timeout")
	}
	if p.GetConnectionStatus() {
		t.Errorf("expected GetConnectionStatus == false after failed Connect")
	}
	if elapsed < 450*time.Millisecond || elapsed > 1500*time.Millisecond {
		t.Errorf("expected ~500ms timeout, elapsed=%v", elapsed)
	}
	t.Logf("Blackhole OSC Connect timeout measured: %v (err=%v)", elapsed, err)
}
