package updater

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	FlagApplyUpdate   = "--dms-apply-update"
	FlagCleanupHelper = "--dms-cleanup-helper"
)

type GitHubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

type ApplyOptions struct {
	TargetPath   string
	StagedPath   string
	ParentPID    int
	Relaunch     bool
	RelaunchArgs []string
	HelperPath   string
	WaitTimeout  time.Duration
}

func CheckForUpdates(owner, repo, currentVersion string) (bool, string, string, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases", owner, repo)

	resp, err := http.Get(url)
	if err != nil {
		return false, "", "", fmt.Errorf("failed to fetch releases: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, "", "", fmt.Errorf("unexpected status fetching releases: %s", resp.Status)
	}

	var releases []GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return false, "", "", fmt.Errorf("failed to decode releases: %v", err)
	}

	for _, release := range releases {
		if strings.HasPrefix(release.TagName, "client-") {
			if release.TagName != currentVersion {
				targetAsset := fmt.Sprintf("dms-%s-%s", runtime.GOOS, runtime.GOARCH)
				for _, asset := range release.Assets {
					if strings.Contains(asset.Name, targetAsset) {
						return true, release.TagName, asset.BrowserDownloadURL, nil
					}
				}
			}
			return false, "", "", nil
		}
	}
	return false, "", "", nil
}

// DownloadToTemp downloads the update binary to a temporary staging file.
func DownloadToTemp(downloadURL string) (string, error) {
	resp, err := http.Get(downloadURL)
	if err != nil {
		return "", fmt.Errorf("failed to download update: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed with status %s", resp.Status)
	}

	pattern := "dms-update-*"
	if runtime.GOOS == "windows" {
		pattern = "dms-update-*.exe"
	}

	tmpFile, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", fmt.Errorf("failed to create staging file: %w", err)
	}
	stagedPath := tmpFile.Name()

	n, copyErr := io.Copy(tmpFile, resp.Body)
	closeErr := tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(stagedPath)
		return "", fmt.Errorf("failed to write staged update: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(stagedPath)
		return "", fmt.Errorf("failed to close staged update: %w", closeErr)
	}
	if n == 0 {
		_ = os.Remove(stagedPath)
		return "", fmt.Errorf("downloaded update file is empty")
	}

	if runtime.GOOS != "windows" {
		_ = os.Chmod(stagedPath, 0755)
	}
	return stagedPath, nil
}

// CleanupLegacyOldFiles removes leftover .old / hidden .<name>.old / .new files next to targetPath.
func CleanupLegacyOldFiles(targetPath string) {
	if targetPath == "" {
		return
	}
	dir := filepath.Dir(targetPath)
	base := filepath.Base(targetPath)
	candidates := []string{
		filepath.Join(dir, "."+base+".old"),
		filepath.Join(dir, base+".old"),
		filepath.Join(dir, base+".new"),
	}
	for _, p := range candidates {
		_ = removeHiddenFile(p)
	}
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dst, mode)
	}
	return nil
}

// ApplyStagedUpdate waits for the parent process to exit, cleanly replaces TargetPath
// with StagedPath without leaving stale or hidden .old files behind, and optionally relaunches TargetPath.
func ApplyStagedUpdate(opts ApplyOptions) error {
	if opts.TargetPath == "" || opts.StagedPath == "" {
		return fmt.Errorf("target and staged paths are required")
	}

	waitTimeout := opts.WaitTimeout
	if waitTimeout <= 0 {
		waitTimeout = 15 * time.Second
	}

	if opts.ParentPID > 0 {
		deadline := time.Now().Add(waitTimeout)
		for isProcessRunning(opts.ParentPID) {
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for process %d to exit", opts.ParentPID)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	CleanupLegacyOldFiles(opts.TargetPath)

	targetMode := os.FileMode(0755)
	hasExistingTarget := false
	if st, err := os.Stat(opts.TargetPath); err == nil {
		hasExistingTarget = true
		if runtime.GOOS != "windows" {
			targetMode = st.Mode().Perm() | 0111
		}
	}

	var backupPath string
	if hasExistingTarget {
		if tmp, err := os.CreateTemp("", "dms-rollback-*"); err == nil {
			backupPath = tmp.Name()
			_ = tmp.Close()
			if err := copyFile(opts.TargetPath, backupPath, targetMode); err != nil {
				_ = os.Remove(backupPath)
				backupPath = ""
			}
		}
	}
	defer func() {
		if backupPath != "" {
			_ = os.Remove(backupPath)
		}
	}()

	newPath := opts.TargetPath + ".new"
	if err := copyFile(opts.StagedPath, newPath, targetMode); err != nil {
		return fmt.Errorf("failed to prepare replacement binary: %w", err)
	}

	var replaceErr error
	for attempt := 0; attempt < 20; attempt++ {
		if runtime.GOOS == "windows" {
			if _, statErr := os.Stat(opts.TargetPath); statErr == nil {
				if rmErr := removeHiddenFile(opts.TargetPath); rmErr != nil {
					replaceErr = rmErr
					time.Sleep(100 * time.Millisecond)
					continue
				}
			}
		}
		if err := os.Rename(newPath, opts.TargetPath); err != nil {
			replaceErr = err
			time.Sleep(100 * time.Millisecond)
			continue
		}
		replaceErr = nil
		break
	}

	if replaceErr != nil {
		_ = os.Remove(newPath)
		if backupPath != "" {
			_ = copyFile(backupPath, opts.TargetPath, targetMode)
		}
		return fmt.Errorf("failed to replace executable: %w", replaceErr)
	}

	_ = os.Remove(opts.StagedPath)
	CleanupLegacyOldFiles(opts.TargetPath)

	if opts.Relaunch {
		relaunchArgs := append([]string(nil), opts.RelaunchArgs...)
		if opts.HelperPath != "" {
			relaunchArgs = append(relaunchArgs, FlagCleanupHelper, opts.HelperPath)
		}
		cmd := exec.Command(opts.TargetPath, relaunchArgs...)
		cmd.Dir = filepath.Dir(opts.TargetPath)
		detachProcess(cmd, false)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("updated executable but failed to relaunch: %w", err)
		}
	}

	return nil
}

// LaunchStandaloneUpdater spawns an external detached updater process to replace the
// current executable once this process exits, then relaunch it.
func LaunchStandaloneUpdater(stagedPath string) error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to locate current executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}

	helperName := "dms-updater"
	if runtime.GOOS == "windows" {
		helperName = "dms-updater.exe"
	}

	siblingHelper := filepath.Join(filepath.Dir(exePath), helperName)
	var helperCmdPath string
	var tempHelperPath string

	if st, err := os.Stat(siblingHelper); err == nil && !st.IsDir() {
		helperCmdPath = siblingHelper
	} else {
		pattern := fmt.Sprintf("dms-updater-%d-*", os.Getpid())
		if runtime.GOOS == "windows" {
			pattern += ".exe"
		}
		tmpHelper, err := os.CreateTemp("", pattern)
		if err != nil {
			return fmt.Errorf("failed to create temp updater helper: %w", err)
		}
		tempHelperPath = tmpHelper.Name()
		_ = tmpHelper.Close()

		if err := copyFile(exePath, tempHelperPath, 0755); err != nil {
			_ = os.Remove(tempHelperPath)
			return fmt.Errorf("failed to copy updater helper: %w", err)
		}
		helperCmdPath = tempHelperPath
	}

	args := []string{
		FlagApplyUpdate,
		"--target", exePath,
		"--staged", stagedPath,
		"--pid", strconv.Itoa(os.Getpid()),
		"--relaunch",
	}
	if tempHelperPath != "" {
		args = append(args, "--helper-path", tempHelperPath)
	}

	cmd := exec.Command(helperCmdPath, args...)
	cmd.Dir = os.TempDir()
	detachProcess(cmd, true)
	if err := cmd.Start(); err != nil {
		if tempHelperPath != "" {
			_ = os.Remove(tempHelperPath)
		}
		return fmt.Errorf("failed to launch standalone updater: %w", err)
	}
	return nil
}

// DoUpdate downloads the update binary and hands replacement and relaunch off to the standalone updater.
func DoUpdate(downloadURL string) error {
	stagedPath, err := DownloadToTemp(downloadURL)
	if err != nil {
		return err
	}
	if err := LaunchStandaloneUpdater(stagedPath); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}
	return nil
}

// RunCLI parses standalone updater CLI flags and applies the staged update.
func RunCLI(args []string) error {
	fs := flag.NewFlagSet("dms-updater", flag.ContinueOnError)
	targetPath := fs.String("target", "", "target executable path")
	stagedPath := fs.String("staged", "", "staged update binary path")
	parentPID := fs.Int("pid", 0, "parent process ID to wait for")
	relaunch := fs.Bool("relaunch", false, "relaunch target executable after update")
	helperPath := fs.String("helper-path", "", "temporary helper path to delete after relaunch")

	if err := fs.Parse(args); err != nil {
		return err
	}

	return ApplyStagedUpdate(ApplyOptions{
		TargetPath: *targetPath,
		StagedPath: *stagedPath,
		ParentPID:  *parentPID,
		Relaunch:   *relaunch,
		HelperPath: *helperPath,
	})
}

// HandleUpdaterArgs processes standalone updater invocation flags before UI startup.
// It returns true if the process ran in updater helper mode and should exit immediately.
func HandleUpdaterArgs(args []string) bool {
	if len(args) > 0 && args[0] == FlagApplyUpdate {
		if err := RunCLI(args[1:]); err != nil {
			log.Printf("standalone updater error: %v", err)
		}
		return true
	}

	var helperToRemove string
	for i := 0; i < len(args)-1; i++ {
		if args[i] == FlagCleanupHelper && args[i+1] != "" {
			helperToRemove = args[i+1]
			break
		}
	}

	if helperToRemove != "" {
		go func(path string) {
			for attempt := 0; attempt < 20; attempt++ {
				if err := removeHiddenFile(path); err == nil || os.IsNotExist(err) {
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		}(helperToRemove)
	}

	if exePath, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
			exePath = resolved
		}
		CleanupLegacyOldFiles(exePath)
	}

	return false
}
