package updater

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestHelperWaitProcess is a short-lived helper subprocess for parent-PID wait tests.
func TestHelperWaitProcess(t *testing.T) {
	if os.Getenv("GO_WANT_UPDATER_WAIT_HELPER") != "1" {
		return
	}
	time.Sleep(150 * time.Millisecond)
	os.Exit(0)
}

func TestDownloadToTemp_SuccessAndHTTPError(t *testing.T) {
	payload := []byte("fake-executable-binary-payload-v2")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	stagedPath, err := DownloadToTemp(srv.URL + "/ok")
	if err != nil {
		t.Fatalf("DownloadToTemp(/ok) failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(stagedPath) })

	got, err := os.ReadFile(stagedPath)
	if err != nil {
		t.Fatalf("read staged file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("staged payload mismatch: got %q, want %q", string(got), string(payload))
	}

	if _, err := DownloadToTemp(srv.URL + "/missing"); err == nil {
		t.Fatalf("expected error on HTTP 404")
	}
}

func TestApplyStagedUpdate_ReplacesBinaryAndCleansLegacyOldFiles(t *testing.T) {
	installDir := t.TempDir()
	stageDir := t.TempDir()

	targetPath := filepath.Join(installDir, "dms-client.exe")
	legacyHiddenOld := filepath.Join(installDir, ".dms-client.exe.old")
	legacyPlainOld := filepath.Join(installDir, "dms-client.exe.old")
	stagedPath := filepath.Join(stageDir, "dms-staged.exe")

	if err := os.WriteFile(targetPath, []byte("old-binary-v1"), 0755); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.WriteFile(legacyHiddenOld, []byte("stale-hidden-old"), 0644); err != nil {
		t.Fatalf("write legacy hidden old: %v", err)
	}
	if err := os.WriteFile(legacyPlainOld, []byte("stale-old"), 0644); err != nil {
		t.Fatalf("write legacy old: %v", err)
	}
	if err := os.WriteFile(stagedPath, []byte("new-binary-v2"), 0755); err != nil {
		t.Fatalf("write staged: %v", err)
	}

	err := ApplyStagedUpdate(ApplyOptions{
		TargetPath: targetPath,
		StagedPath: stagedPath,
		Relaunch:   false,
	})
	if err != nil {
		t.Fatalf("ApplyStagedUpdate failed: %v", err)
	}

	got, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("read replaced target: %v", err)
	}
	if string(got) != "new-binary-v2" {
		t.Fatalf("expected replaced target 'new-binary-v2', got %q", string(got))
	}

	if _, err := os.Stat(stagedPath); !os.IsNotExist(err) {
		t.Errorf("expected staged file to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(legacyHiddenOld); !os.IsNotExist(err) {
		t.Errorf("expected legacy hidden .old file to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(legacyPlainOld); !os.IsNotExist(err) {
		t.Errorf("expected legacy .old file to be removed, stat err=%v", err)
	}

	entries, err := os.ReadDir(installDir)
	if err != nil {
		t.Fatalf("ReadDir installDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "dms-client.exe" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected only target binary remaining in installDir, got %v", names)
	}
}

func TestApplyStagedUpdate_WaitsForParentProcessExit(t *testing.T) {
	installDir := t.TempDir()
	stageDir := t.TempDir()

	targetPath := filepath.Join(installDir, "dms-client")
	stagedPath := filepath.Join(stageDir, "dms-new")
	if err := os.WriteFile(targetPath, []byte("v1"), 0755); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.WriteFile(stagedPath, []byte("v2"), 0755); err != nil {
		t.Fatalf("write staged: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWaitProcess$")
	cmd.Env = append(os.Environ(), "GO_WANT_UPDATER_WAIT_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	pid := cmd.Process.Pid
	doneWait := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(doneWait)
	}()

	start := time.Now()
	err := ApplyStagedUpdate(ApplyOptions{
		TargetPath:  targetPath,
		StagedPath:  stagedPath,
		ParentPID:   pid,
		WaitTimeout: 5 * time.Second,
		Relaunch:    false,
	})
	elapsed := time.Since(start)
	<-doneWait

	if err != nil {
		t.Fatalf("ApplyStagedUpdate waiting on parent PID failed: %v", err)
	}
	if elapsed < 100*time.Millisecond {
		t.Errorf("expected updater to wait for parent exit (~150ms), finished too quickly in %v", elapsed)
	}

	got, err := os.ReadFile(targetPath)
	if err != nil || string(got) != "v2" {
		t.Fatalf("expected updated target 'v2', got %q (err=%v)", string(got), err)
	}
}

func TestHandleUpdaterArgs_CleanupHelperAndApplyFlags(t *testing.T) {
	// 1. Cleanup helper flag removes temp helper and returns false (normal startup continues)
	tmpHelper := filepath.Join(t.TempDir(), "dms-updater-helper.exe")
	if err := os.WriteFile(tmpHelper, []byte("helper"), 0755); err != nil {
		t.Fatalf("write tmp helper: %v", err)
	}

	if exited := HandleUpdaterArgs([]string{FlagCleanupHelper, tmpHelper}); exited {
		t.Fatalf("expected HandleUpdaterArgs(cleanup) to return false so app continues launching")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(tmpHelper); os.IsNotExist(err) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(tmpHelper); !os.IsNotExist(err) {
		t.Errorf("expected temp helper file to be removed in background, stat err=%v", err)
	}

	// 2. Apply flag executes update headlessly and returns true (caller exits before GUI)
	installDir := t.TempDir()
	target := filepath.Join(installDir, "app.bin")
	staged := filepath.Join(t.TempDir(), "app-new.bin")
	_ = os.WriteFile(target, []byte("old"), 0755)
	_ = os.WriteFile(staged, []byte("updated"), 0755)

	if exited := HandleUpdaterArgs([]string{FlagApplyUpdate, "--target", target, "--staged", staged}); !exited {
		t.Fatalf("expected HandleUpdaterArgs(apply) to return true")
	}

	got, err := os.ReadFile(target)
	if err != nil || string(got) != "updated" {
		t.Fatalf("expected updated target content 'updated', got %q (err=%v)", string(got), err)
	}
}
