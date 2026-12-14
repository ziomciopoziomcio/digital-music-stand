package eyetrack

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
)

//go:embed tracker.py
var trackerScript []byte

const DefaultMaxHeadYaw = 0.35

type GazePoint struct {
	X            float64 `json:"x"`
	Y            float64 `json:"y"`
	Frame        string  `json:"frame"`
	HeadYaw      float64 `json:"yaw,omitempty"`
	FaceFrontal  *bool   `json:"face_frontal,omitempty"`
	FaceDetected *bool   `json:"face_detected,omitempty"`
}

func (p GazePoint) IsFaceDetected() bool {
	if p.FaceDetected != nil {
		return *p.FaceDetected
	}
	return true
}

func (p GazePoint) IsFaceFrontal(maxYaw float64) bool {
	if !p.IsFaceDetected() {
		return false
	}
	if p.FaceFrontal != nil && !*p.FaceFrontal {
		return false
	}
	if maxYaw > 0 && math.Abs(p.HeadYaw) > maxYaw {
		return false
	}
	return true
}

type Tracker struct {
	mu        sync.Mutex
	cmd       *exec.Cmd
	GazeChan  chan GazePoint
	isRunning bool
	cameraID  int
	preview   bool
}

var instance *Tracker
var once sync.Once

var (
	pythonCmdMu       sync.Mutex
	cachedEnvPyPath   string
	cachedPythonCmd   string
	depsMu            sync.Mutex
	verifiedDeps      = make(map[string]bool)
	dependencyChecker = checkDependenciesFast
	dependencyInstall = installDependencies
)

func GetTracker() *Tracker {
	once.Do(func() {
		instance = &Tracker{
			GazeChan: make(chan GazePoint, 5),
		}
	})
	return instance
}

func getPythonCommand() string {
	envPath := os.Getenv("DMS_PYTHON_PATH")
	if envPath != "" {
		return envPath
	}

	pythonCmdMu.Lock()
	defer pythonCmdMu.Unlock()
	if cachedPythonCmd != "" && cachedEnvPyPath == "" {
		return cachedPythonCmd
	}

	resolved := "python3.11"
	for _, candidate := range []string{"python3.11", "python3", "python"} {
		if _, err := exec.LookPath(candidate); err == nil {
			resolved = candidate
			break
		}
	}
	cachedEnvPyPath = ""
	cachedPythonCmd = resolved
	return resolved
}

func GetAvailableCameras() []string {
	pyCmd := getPythonCommand()
	backend := "None"
	if runtime.GOOS == "windows" {
		backend = "cv2.CAP_DSHOW"
	} else if runtime.GOOS == "linux" {
		backend = "cv2.CAP_V4L2"
	}

	script := fmt.Sprintf(`import os, cv2, json
os.environ["OPENCV_LOG_LEVEL"] = "SILENT"
backend = %s
cams = []
consecutive_misses = 0
for i in range(4):
	cap = cv2.VideoCapture(i, backend) if backend is not None else cv2.VideoCapture(i)
	if not cap.isOpened() and backend is not None:
		cap.release()
		cap = cv2.VideoCapture(i)
	if cap.isOpened():
		cams.append(f"Camera {i}")
		cap.release()
		consecutive_misses = 0
	else:
		cap.release()
		consecutive_misses += 1
		if i >= 1 and consecutive_misses >= 2:
			break
print(json.dumps(cams))`, backend)

	out, err := exec.Command(pyCmd, "-c", script).Output()
	var cams []string
	if err == nil {
		_ = json.Unmarshal(out, &cams)
	}
	if len(cams) == 0 {
		cams = []string{"Camera 0"}
	}
	return cams
}

func checkDependenciesFast(pyCmd string) error {
	// Check package specs and solutions/face_mesh.py presence without importing heavy native libs twice.
	checkScript := "import importlib.util, os, sys\n" +
		"for m in ('cv2', 'numpy', 'mediapipe'):\n" +
		"    if importlib.util.find_spec(m) is None:\n" +
		"        sys.exit(1)\n" +
		"s = importlib.util.find_spec('mediapipe')\n" +
		"d = os.path.dirname(s.origin) if s and s.origin else ''\n" +
		"sys.exit(0 if d and os.path.exists(os.path.join(d, 'python', 'solutions', 'face_mesh.py')) else 1)\n"
	checkCmd := exec.Command(pyCmd, "-c", checkScript)
	return checkCmd.Run()
}

func installDependencies(pyCmd string) error {
	installArgs := []string{"-m", "pip", "install", "opencv-python", "mediapipe==0.10.21", "protobuf", "numpy"}
	installCmd := exec.Command(pyCmd, installArgs...)
	installCmd.Stdout = os.Stdout
	installCmd.Stderr = os.Stderr
	if errInstall := installCmd.Run(); errInstall != nil {
		installArgs = append(installArgs, "--break-system-packages")
		fallbackCmd := exec.Command(pyCmd, installArgs...)
		fallbackCmd.Stdout = os.Stdout
		fallbackCmd.Stderr = os.Stderr
		if errFallback := fallbackCmd.Run(); errFallback != nil {
			return fmt.Errorf("pip install failed: %v", errFallback)
		}
	}
	return nil
}

func ensureDependencies(pyCmd string) error {
	depsMu.Lock()
	alreadyVerified := verifiedDeps[pyCmd]
	checker := dependencyChecker
	installer := dependencyInstall
	depsMu.Unlock()

	if alreadyVerified {
		return nil
	}

	if err := checker(pyCmd); err != nil {
		if errInstall := installer(pyCmd); errInstall != nil {
			return errInstall
		}
	}

	depsMu.Lock()
	verifiedDeps[pyCmd] = true
	depsMu.Unlock()
	return nil
}

func ensureTrackerScript(tempDir string) (string, error) {
	scriptPath := filepath.Join(tempDir, "dms_tracker.py")
	if existing, err := os.ReadFile(scriptPath); err == nil && bytes.Equal(existing, trackerScript) {
		return scriptPath, nil
	}
	if err := os.WriteFile(scriptPath, trackerScript, 0644); err != nil {
		return "", err
	}
	return scriptPath, nil
}

func (t *Tracker) Start(cameraID int, preview bool) error {
	t.mu.Lock()
	if t.isRunning && t.cameraID == cameraID && t.preview == preview {
		t.mu.Unlock()
		return nil
	}
	if t.isRunning {
		if t.cmd != nil && t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
		t.isRunning = false
	}
	t.mu.Unlock()

	pyCmd := getPythonCommand()

	if err := ensureDependencies(pyCmd); err != nil {
		return fmt.Errorf("failed to install dependencies: %v", err)
	}

	scriptPath, err := ensureTrackerScript(os.TempDir())
	if err != nil {
		return err
	}

	prevArg := "0"
	if preview {
		prevArg = "1"
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.isRunning && t.cameraID == cameraID && t.preview == preview {
		return nil
	}
	if t.isRunning {
		if t.cmd != nil && t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
		t.isRunning = false
	}
	t.cameraID = cameraID
	t.preview = preview

	cmd := exec.Command(pyCmd, scriptPath, "--camera", strconv.Itoa(cameraID), "--preview", prevArg)
	cmd.Stderr = os.Stderr
	return t.startCmd(cmd)
}

func (t *Tracker) startCmd(cmd *exec.Cmd) error {
	t.cmd = cmd
	stdout, err := t.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := t.cmd.Start(); err != nil {
		return err
	}
	t.isRunning = true

	go func() {
		t.consumeOutput(stdout)
		_ = cmd.Wait()
	}()
	return nil
}

func (t *Tracker) consumeOutput(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 2*1024*1024)
	for scanner.Scan() {
		var p GazePoint
		if err := json.Unmarshal(scanner.Bytes(), &p); err == nil {
			select {
			case t.GazeChan <- p:
			default:
			}
		}
	}
	t.mu.Lock()
	t.isRunning = false
	t.mu.Unlock()
}

func (t *Tracker) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cmd != nil && t.cmd.Process != nil {
		t.cmd.Process.Kill()
	}
	t.isRunning = false
}
