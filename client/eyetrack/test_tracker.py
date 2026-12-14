import argparse
import csv
import os
import sys
import tempfile
import time
import unittest

import cv2
import numpy as np

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tracker  # noqa: E402


EXPORT_DIR = os.environ.get("DMS_EXPORT_DIR", "")


class TestEMAFilterAndNormalization(unittest.TestCase):
    def test_ema_step_response_and_settling(self):
        alpha = 0.15
        ema = tracker.EMAFilter(alpha=alpha)

        # First sample initializes filter directly
        self.assertAlmostEqual(ema.update(0.0), 0.0, places=9)

        # Step input from 0.0 -> 1.0 follows 1 - (1 - alpha)^k
        for k in range(1, 31):
            val = ema.update(1.0)
            expected = 1.0 - ((1.0 - alpha) ** k)
            self.assertAlmostEqual(val, expected, places=7)

        # After 15 steps at alpha=0.15, response is > 90% settled (1 - 0.85^15 ~ 0.9126)
        self.assertGreater(ema.val, 0.90)

    def test_ema_jitter_variance_reduction_and_csv(self):
        rng = np.random.default_rng(42)
        frames = 120
        target = np.where(np.arange(frames) < 40, 0.5, np.where(np.arange(frames) < 80, 0.1, 0.9))
        raw = np.clip(target + rng.normal(0.0, 0.06, size=frames), 0.0, 1.0)

        ema = tracker.EMAFilter(alpha=0.15)
        filtered = np.array([ema.update(float(v)) for v in raw])

        # Steady segment variance reduction (frames 10..39)
        raw_var = float(np.var(raw[10:40]))
        ema_var = float(np.var(filtered[10:40]))
        reduction = 1.0 - (ema_var / raw_var)
        self.assertGreater(reduction, 0.85, f"expected >85% variance reduction, got {reduction:.2%}")

        if EXPORT_DIR:
            os.makedirs(EXPORT_DIR, exist_ok=True)
            csv_path = os.path.join(EXPORT_DIR, "eyetrack_ema.csv")
            with open(csv_path, "w", newline="", encoding="utf-8") as f:
                w = csv.writer(f)
                w.writerow(["frame", "raw_x", "ema_x", "target_x"])
                for i in range(frames):
                    w.writerow([i, f"{raw[i]:.6f}", f"{filtered[i]:.6f}", f"{target[i]:.6f}"])

    def test_normalize_gaze_and_clamp(self):
        self.assertIsNone(tracker.normalize_gaze(100, 100, 100, 100, 100, 480))
        self.assertIsNone(tracker.normalize_gaze(100, 100, 100, 120, 100, 480))
        self.assertIsNone(tracker.normalize_gaze(100, 100, 100, 100, 140, 0))

        rx, ry = tracker.normalize_gaze(120, 240, 240, 100, 140, 480)
        self.assertAlmostEqual(rx, 0.5, places=6)
        self.assertAlmostEqual(ry, 0.5, places=6)

        self.assertEqual(tracker.clamp_norm(-0.2, 0.3, 0.7), 0.0)
        self.assertEqual(tracker.clamp_norm(1.5, 0.3, 0.7), 1.0)
        self.assertAlmostEqual(tracker.clamp_norm(0.5, 0.3, 0.7), 0.5, places=6)
        # Guard when max_val <= min_val
        self.assertAlmostEqual(tracker.clamp_norm(0.35, 0.3, 0.3), 0.5, places=6)

    def test_zero_disk_writes_privacy_by_design(self):
        with tempfile.TemporaryDirectory() as tmpdir:
            cwd_before = os.getcwd()
            os.chdir(tmpdir)
            try:
                ema_x = tracker.EMAFilter(alpha=0.15)
                ema_y = tracker.EMAFilter(alpha=0.15)
                for idx in range(25):
                    frame = np.zeros((480, 640, 3), dtype=np.uint8)
                    cv2.circle(frame, (320 + idx % 10, 240), 20, (255, 255, 255), -1)
                    flipped = cv2.flip(frame, 1)
                    _ = cv2.cvtColor(flipped, cv2.COLOR_BGR2RGB)
                    coords = tracker.normalize_gaze(120 + (idx % 5), 240, 240, 100, 140, 480)
                    if coords is not None:
                        ema_x.update(coords[0])
                        ema_y.update(coords[1])

                files_created = os.listdir(tmpdir)
                self.assertEqual(files_created, [], f"unexpected disk writes during tracking: {files_created}")
            finally:
                os.chdir(cwd_before)

    def test_estimate_head_yaw_and_frontal_gate(self):
        self.assertIsNone(tracker.estimate_head_yaw(100, 100, 100))
        self.assertIsNone(tracker.estimate_head_yaw(100, 120, 120))
        self.assertFalse(tracker.is_face_frontal(None))

        # Centered face: nose midway between cheeks 220..420
        yaw_center = tracker.estimate_head_yaw(320, 220, 420)
        self.assertAlmostEqual(yaw_center, 0.0, places=6)
        self.assertTrue(tracker.is_face_frontal(yaw_center))

        # Small natural shift stays frontal (yaw = 0.25 <= 0.35)
        yaw_slight = tracker.estimate_head_yaw(345, 220, 420)
        self.assertAlmostEqual(yaw_slight, 0.25, places=6)
        self.assertTrue(tracker.is_face_frontal(yaw_slight))

        # Sideways head turn left/right exceeds max_head_yaw gate
        yaw_right = tracker.estimate_head_yaw(380, 220, 420)
        yaw_left = tracker.estimate_head_yaw(250, 220, 420)
        self.assertAlmostEqual(yaw_right, 0.60, places=6)
        self.assertAlmostEqual(yaw_left, -0.70, places=6)
        self.assertFalse(tracker.is_face_frontal(yaw_right))
        self.assertFalse(tracker.is_face_frontal(yaw_left))

    def test_normalize_binocular_gaze_offscreen_and_fallback(self):
        # Centered irises inside [100..140] and [200..240]
        coords = tracker.normalize_binocular_gaze(120, 220, 240, 240, 100, 140, 200, 240, 480)
        self.assertIsNotNone(coords)
        self.assertAlmostEqual(coords[0], 0.5, places=6)

        # Off-screen left and off-screen right while eyes stay open must preserve extreme values
        left_ext = tracker.normalize_binocular_gaze(96, 196, 240, 240, 100, 140, 200, 240, 480)
        right_ext = tracker.normalize_binocular_gaze(144, 244, 240, 240, 100, 140, 200, 240, 480)
        self.assertLess(left_ext[0], 0.0)
        self.assertGreater(right_ext[0], 1.0)

        # Degenerate right eye falls back cleanly to valid left eye
        fallback = tracker.normalize_binocular_gaze(100, 230, 240, 240, 100, 100, 200, 240, 480)
        self.assertAlmostEqual(fallback[0], 0.75, places=6)

    def test_extract_gaze_sample_gates_ema_on_head_turn(self):
        class _LM:
            def __init__(self, x, y):
                self.x = x
                self.y = y

        def build_landmarks(nose_x_norm, r_iris_x_norm, l_iris_x_norm):
            lms = [_LM(0.5, 0.5) for _ in range(478)]
            lms[tracker.LEFT_FACE_EDGE] = _LM(0.3, 0.5)
            lms[tracker.RIGHT_FACE_EDGE] = _LM(0.7, 0.5)
            lms[tracker.NOSE_TIP] = _LM(nose_x_norm, 0.5)
            lms[tracker.RIGHT_EYE_OUTER] = _LM(0.38, 0.45)
            lms[tracker.RIGHT_EYE_INNER] = _LM(0.46, 0.45)
            lms[tracker.LEFT_EYE_INNER] = _LM(0.54, 0.45)
            lms[tracker.LEFT_EYE_OUTER] = _LM(0.62, 0.45)
            for idx in tracker.RIGHT_IRIS:
                lms[idx] = _LM(r_iris_x_norm, 0.45)
            for idx in tracker.LEFT_IRIS:
                lms[idx] = _LM(l_iris_x_norm, 0.45)
            return lms

        fx = tracker.EMAFilter(alpha=0.15)
        fy = tracker.EMAFilter(alpha=0.15)

        # Facing camera, looking far left beyond eye corner
        sample_frontal = tracker.extract_gaze_sample(
            build_landmarks(nose_x_norm=0.50, r_iris_x_norm=0.37, l_iris_x_norm=0.53),
            640,
            480,
            fx,
            fy,
        )
        self.assertTrue(sample_frontal["face_frontal"])
        self.assertLess(sample_frontal["x"], 0.1)
        ema_before_turn = fx.val

        # Head turned sharply sideways with extreme opposite iris reading -> EMA must stay untouched
        sample_turned = tracker.extract_gaze_sample(
            build_landmarks(nose_x_norm=0.66, r_iris_x_norm=0.47, l_iris_x_norm=0.63),
            640,
            480,
            fx,
            fy,
        )
        self.assertFalse(sample_turned["face_frontal"])
        self.assertGreater(abs(sample_turned["yaw"]), tracker.DEFAULT_MAX_HEAD_YAW)
        self.assertAlmostEqual(fx.val, ema_before_turn, places=9)
        self.assertAlmostEqual(sample_turned["x"], ema_before_turn, places=9)


def run_benchmark(video_path: str | None, num_frames: int, export_dir: str):
    frames_bgr = []
    if video_path:
        cap = cv2.VideoCapture(video_path)
        if not cap.isOpened():
            raise RuntimeError(f"Cannot open benchmark video: {video_path}")
        while len(frames_bgr) < num_frames:
            ok, img = cap.read()
            if not ok:
                break
            frames_bgr.append(img)
        cap.release()
        if not frames_bgr:
            raise RuntimeError(f"No frames read from {video_path}")
    else:
        rng = np.random.default_rng(7)
        base = np.full((480, 640, 3), 200, dtype=np.uint8)
        cv2.ellipse(base, (320, 240), (90, 120), 0, 0, 360, (170, 190, 220), -1)
        cv2.circle(base, (285, 220), 12, (40, 40, 40), -1)
        cv2.circle(base, (355, 220), 12, (40, 40, 40), -1)
        for _ in range(num_frames):
            noise = rng.integers(-5, 6, size=base.shape, dtype=np.int16)
            img = np.clip(base.astype(np.int16) + noise, 0, 255).astype(np.uint8)
            frames_bgr.append(img)

    has_solutions = False
    mp_version = "unavailable"
    try:
        import mediapipe as mp
        mp_version = getattr(mp, "__version__", "unknown")
        has_solutions = hasattr(mp, "solutions") and hasattr(mp.solutions, "face_mesh")
    except Exception:
        pass

    ema_x = tracker.EMAFilter(alpha=0.15)
    ema_y = tracker.EMAFilter(alpha=0.15)
    latencies_ms = []

    if has_solutions:
        import mediapipe as mp
        mode_name = "mediapipe_solutions_facemesh"
        with mp.solutions.face_mesh.FaceMesh(
            max_num_faces=1,
            refine_landmarks=True,
            min_detection_confidence=0.5,
            min_tracking_confidence=0.5,
        ) as face_mesh:
            for img in frames_bgr:
                t0 = time.perf_counter()
                flipped = cv2.flip(img, 1)
                h, w = flipped.shape[:2]
                res = face_mesh.process(cv2.cvtColor(flipped, cv2.COLOR_BGR2RGB))
                if res.multi_face_landmarks:
                    pts = np.array([
                        np.multiply([p.x, p.y], [w, h]).astype(int)
                        for p in res.multi_face_landmarks[0].landmark
                    ])
                    (l_cx, l_cy), _ = cv2.minEnclosingCircle(pts[tracker.LEFT_IRIS])
                    (r_cx, r_cy), _ = cv2.minEnclosingCircle(pts[tracker.RIGHT_IRIS])
                    coords = tracker.normalize_gaze(r_cx, l_cy, r_cy, pts[33][0], pts[133][0], h)
                    if coords is not None:
                        ema_x.update(coords[0])
                        ema_y.update(coords[1])
                latencies_ms.append((time.perf_counter() - t0) * 1000.0)
    else:
        mode_name = "cv2_ema_preprocessing_only"
        print(
            f"[DIAGNOSTIC] mediapipe.solutions.face_mesh unavailable "
            f"(installed mediapipe={mp_version}, python={sys.version.split()[0]}); "
            f"reporting OpenCV+EMA preprocessing throughput only."
        )
        for img in frames_bgr:
            t0 = time.perf_counter()
            flipped = cv2.flip(img, 1)
            _ = cv2.cvtColor(flipped, cv2.COLOR_BGR2RGB)
            coords = tracker.normalize_gaze(120.0, 240.0, 240.0, 100.0, 140.0, flipped.shape[0])
            if coords is not None:
                ema_x.update(coords[0])
                ema_y.update(coords[1])
            latencies_ms.append((time.perf_counter() - t0) * 1000.0)

    arr = np.array(latencies_ms, dtype=np.float64)
    mean_ms = float(np.mean(arr))
    p50_ms = float(np.percentile(arr, 50))
    p95_ms = float(np.percentile(arr, 95))
    max_ms = float(np.max(arr))
    fps = 1000.0 / mean_ms if mean_ms > 0 else 0.0

    print(
        f"Eyetrack Benchmark [{mode_name}] frames={len(arr)} "
        f"mean={mean_ms:.3f}ms p50={p50_ms:.3f}ms p95={p95_ms:.3f}ms max={max_ms:.3f}ms "
        f"effective_fps={fps:.2f} (target 25-30 FPS)"
    )

    if export_dir:
        os.makedirs(export_dir, exist_ok=True)
        fps_path = os.path.join(export_dir, "eyetrack_fps.csv")
        with open(fps_path, "w", newline="", encoding="utf-8") as f:
            w = csv.writer(f)
            w.writerow(["mode", "mediapipe_version", "has_solutions", "frames", "mean_ms", "p50_ms", "p95_ms", "max_ms", "effective_fps"])
            w.writerow([mode_name, mp_version, str(has_solutions).lower(), len(arr), f"{mean_ms:.4f}", f"{p50_ms:.4f}", f"{p95_ms:.4f}", f"{max_ms:.4f}", f"{fps:.2f}"])


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--benchmark-synthetic", action="store_true")
    parser.add_argument("--benchmark-video", type=str, default=None)
    parser.add_argument("--frames", type=int, default=100)
    parser.add_argument("--export-dir", type=str, default=os.environ.get("DMS_EXPORT_DIR", ""))
    args, remaining = parser.parse_known_args()

    if args.export_dir:
        EXPORT_DIR = args.export_dir

    suite = unittest.defaultTestLoader.loadTestsFromTestCase(TestEMAFilterAndNormalization)
    result = unittest.TextTestRunner(verbosity=2).run(suite)

    if args.benchmark_synthetic or args.benchmark_video:
        run_benchmark(args.benchmark_video, args.frames, EXPORT_DIR)

    sys.exit(0 if result.wasSuccessful() else 1)
