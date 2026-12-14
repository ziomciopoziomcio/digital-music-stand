package plugins

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

type stubMixerPlugin struct {
	UnimplementedMixerPlugin
	name string
}

func (s *stubMixerPlugin) Name() string { return s.name }

func TestUnimplementedMixerPlugin_Defaults(t *testing.T) {
	var base UnimplementedMixerPlugin

	if base.Name() != "Unknown Mixer" {
		t.Errorf("Name() = %q, want 'Unknown Mixer'", base.Name())
	}
	if base.GetConnectionStatus() {
		t.Errorf("GetConnectionStatus() = true, want false")
	}
	if base.GetChannelCount() != 0 || base.GetBusCount() != 0 {
		t.Errorf("expected 0 channels and 0 buses")
	}

	checks := []struct {
		name string
		err  error
	}{
		{"Connect", base.Connect("127.0.0.1")},
		{"Disconnect", base.Disconnect()},
		{"SetMainVolume", base.SetMainVolume(0.5)},
		{"MuteMain", base.MuteMain(true)},
		{"SetChannelVolume", base.SetChannelVolume(1, 0.5)},
		{"MuteChannel", base.MuteChannel(1, true)},
		{"SetBusVolume", base.SetBusVolume(1, 0.5)},
		{"SetChannelSendVolume", base.SetChannelSendVolume(1, 1, 0.5)},
		{"SetMonitorVolume", base.SetMonitorVolume(0.5)},
		{"MuteMonitor", base.MuteMonitor(true)},
		{"SetChannelPan", base.SetChannelPan(1, 0.0)},
		{"SetChannelName", base.SetChannelName(1, "Vox")},
	}
	for _, c := range checks {
		if !errors.Is(c.err, ErrNotImplemented) {
			t.Errorf("%s: got err=%v, want ErrNotImplemented", c.name, c.err)
		}
	}

	if _, err := base.GetMainVolume(); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("GetMainVolume: got %v, want ErrNotImplemented", err)
	}
	if _, err := base.GetChannelVolume(1); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("GetChannelVolume: got %v, want ErrNotImplemented", err)
	}
	if _, err := base.GetBusVolume(1); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("GetBusVolume: got %v, want ErrNotImplemented", err)
	}
	if _, err := base.GetChannelSendVolume(1, 1); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("GetChannelSendVolume: got %v, want ErrNotImplemented", err)
	}
	if _, err := base.GetChannelName(1); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("GetChannelName: got %v, want ErrNotImplemented", err)
	}
	if _, err := base.GetBusName(1); !errors.Is(err, ErrNotImplemented) {
		t.Errorf("GetBusName: got %v, want ErrNotImplemented", err)
	}
}

func TestMixerRegistry_InitRegistrationAndPanics(t *testing.T) {
	p, err := GetMixer("Behringer X-Air (XR18/OSC)")
	if err != nil || p == nil {
		t.Fatalf("expected BehringerXAirPlugin registered by init(), got err=%v", err)
	}

	if _, err := GetMixer("NonExistentMixer"); err == nil {
		t.Errorf("expected error for unknown mixer")
	}

	// RegisterMixer(nil) must panic
	func() {
		defer func() {
			if recover() == nil {
				t.Errorf("expected RegisterMixer(nil) to panic")
			}
		}()
		RegisterMixer(nil)
	}()

	// Duplicate registration must panic
	dupName := "TestDupMixer"
	t.Cleanup(func() {
		mixersMu.Lock()
		delete(mixers, dupName)
		mixersMu.Unlock()
	})
	RegisterMixer(&stubMixerPlugin{name: dupName})
	func() {
		defer func() {
			if recover() == nil {
				t.Errorf("expected duplicate RegisterMixer to panic")
			}
		}()
		RegisterMixer(&stubMixerPlugin{name: dupName})
	}()
}

func TestMixerRegistry_ConcurrentAccessRace(t *testing.T) {
	const workers = 16
	names := make([]string, workers)
	for i := 0; i < workers; i++ {
		names[i] = fmt.Sprintf("ConcurrentTestMixer_%d", i)
	}
	t.Cleanup(func() {
		mixersMu.Lock()
		for _, n := range names {
			delete(mixers, n)
		}
		activeMixer = nil
		mixersMu.Unlock()
	})

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			plugin := &stubMixerPlugin{name: names[idx]}
			RegisterMixer(plugin)
			SetActiveMixer(plugin)
			_, _ = GetMixer(names[idx])
			_ = GetAvailableMixers()
			_ = GetActiveMixer()
		}(i)
	}
	wg.Wait()

	for _, n := range names {
		if _, err := GetMixer(n); err != nil {
			t.Errorf("expected %s registered after concurrent workers: %v", n, err)
		}
	}
}
