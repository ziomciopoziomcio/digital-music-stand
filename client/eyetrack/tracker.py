import argparse
import base64
import json
import os
import signal
import sys
import threading
import time

os.environ["OPENCV_LOG_LEVEL"] = "SILENT"
os.environ["OPENCV_VIDEOIO_DEBUG"] = "0"

try:
    signal.signal(signal.SIGPIPE, signal.SIG_DFL)
except Exception:
    pass

import cv2
import numpy as np

RIGHT_IRIS = [469, 470, 471, 472]
LEFT_IRIS = [474, 475, 476, 477]
RIGHT_EYE_OUTER = 33
RIGHT_EYE_INNER = 133
LEFT_EYE_INNER = 362
LEFT_EYE_OUTER = 263
NOSE_TIP = 1
LEFT_FACE_EDGE = 234
RIGHT_FACE_EDGE = 454
DEFAULT_MAX_HEAD_YAW = 0.35


class EMAFilter:
    def __init__(self, alpha=0.15):
        self.alpha = alpha
        self.val = None

    def update(self, new_val):
        if self.val is None:
            self.val = new_val
        else:
            self.val = self.alpha * new_val + (1 - self.alpha) * self.val
        return self.val


def normalize_gaze(r_cx, l_cy, r_cy, eye_left, eye_right, img_h):
    eye_width = eye_right - eye_left
    if eye_width <= 0 or img_h <= 0:
        return None
    raw_x = (r_cx - eye_left) / eye_width
    raw_y = ((l_cy + r_cy) / 2.0) / img_h
    return raw_x, raw_y


def clamp_norm(value, min_val=0.0, max_val=1.0):
    if max_val <= min_val:
        max_val = min_val + 0.1
    norm = (value - min_val) / (max_val - min_val)
    if norm < 0.0:
        return 0.0
    if norm > 1.0:
        return 1.0
    return norm


def estimate_head_yaw(nose_x, left_face_x, right_face_x):
    """Estimate horizontal head yaw in [-1.0, 1.0] where 0.0 faces the camera."""
    face_left = min(float(left_face_x), float(right_face_x))
    face_right = max(float(left_face_x), float(right_face_x))
    face_width = face_right - face_left
    if face_width <= 0.0:
        return None
    yaw = ((float(nose_x) - face_left) / face_width - 0.5) * 2.0
    if yaw < -1.0:
        return -1.0
    if yaw > 1.0:
        return 1.0
    return yaw


def is_face_frontal(head_yaw, max_head_yaw=DEFAULT_MAX_HEAD_YAW):
    if head_yaw is None:
        return False
    return abs(head_yaw) <= max_head_yaw


def normalize_binocular_gaze(r_iris_x, l_iris_x, l_cy, r_cy, r_eye_left, r_eye_right, l_eye_left, l_eye_right, img_h):
    """Compute floating-point binocular iris ratio without clamping off-screen gaze."""
    if img_h <= 0:
        return None
    ratios = []
    r_lo = min(float(r_eye_left), float(r_eye_right))
    r_hi = max(float(r_eye_left), float(r_eye_right))
    if r_hi > r_lo:
        ratios.append((float(r_iris_x) - r_lo) / (r_hi - r_lo))

    l_lo = min(float(l_eye_left), float(l_eye_right))
    l_hi = max(float(l_eye_left), float(l_eye_right))
    if l_hi > l_lo:
        ratios.append((float(l_iris_x) - l_lo) / (l_hi - l_lo))

    if not ratios:
        return None
    raw_x = sum(ratios) / len(ratios)
    raw_y = ((float(l_cy) + float(r_cy)) / 2.0) / float(img_h)
    return raw_x, raw_y


def extract_gaze_sample(landmarks, img_w, img_h, filter_x, filter_y, max_head_yaw=DEFAULT_MAX_HEAD_YAW):
    """Extract head-orientation-gated binocular gaze coordinates from MediaPipe landmarks."""
    pts = np.array([[p.x * img_w, p.y * img_h] for p in landmarks], dtype=np.float64)
    l_iris = pts[LEFT_IRIS].mean(axis=0)
    r_iris = pts[RIGHT_IRIS].mean(axis=0)

    head_yaw = estimate_head_yaw(
        pts[NOSE_TIP][0],
        pts[LEFT_FACE_EDGE][0],
        pts[RIGHT_FACE_EDGE][0],
    )
    frontal = is_face_frontal(head_yaw, max_head_yaw)

    gaze_x = filter_x.val if filter_x.val is not None else 0.5
    gaze_y = filter_y.val if filter_y.val is not None else 0.5

    if frontal:
        coords = normalize_binocular_gaze(
            r_iris[0],
            l_iris[0],
            l_iris[1],
            r_iris[1],
            pts[RIGHT_EYE_OUTER][0],
            pts[RIGHT_EYE_INNER][0],
            pts[LEFT_EYE_INNER][0],
            pts[LEFT_EYE_OUTER][0],
            img_h,
        )
        if coords is not None:
            raw_x, raw_y = coords
            gaze_x = filter_x.update(raw_x)
            gaze_y = filter_y.update(raw_y)

    return {
        "x": float(gaze_x),
        "y": float(gaze_y),
        "yaw": float(head_yaw) if head_yaw is not None else 0.0,
        "face_frontal": bool(frontal),
        "face_detected": True,
        "l_iris": (float(l_iris[0]), float(l_iris[1])),
        "r_iris": (float(r_iris[0]), float(r_iris[1])),
    }


def send_data(data_dict):
    try:
        print(json.dumps(data_dict), flush=True)
    except BrokenPipeError:
        sys.exit(0)
    except Exception:
        sys.exit(0)


def print_error(msg):
    img = np.zeros((240, 320, 3), dtype=np.uint8)
    words = msg.split()
    line = ""
    lines = []

    for word in words:
        if len(line) + len(word) < 45:
            line += word + " "
        else:
            lines.append(line)
            line = word + " "
    lines.append(line)

    y0, dy = 120, 20
    if len(lines) > 1:
        y0 = 120 - ((len(lines) // 2) * dy)

    for i, l in enumerate(lines):
        cv2.putText(img, l.strip(), (10, y0 + i * dy), cv2.FONT_HERSHEY_SIMPLEX, 0.4, (0, 0, 255), 1, cv2.LINE_AA)

    _, buffer = cv2.imencode('.jpg', img, [cv2.IMWRITE_JPEG_QUALITY, 60])
    send_data({"x": 0.5, "y": 0.5, "frame": base64.b64encode(buffer).decode('utf-8')})


def open_camera(camera_id):
    cap = None
    if os.name == "nt" or sys.platform == "win32":
        cap = cv2.VideoCapture(camera_id, cv2.CAP_DSHOW)
    elif sys.platform.startswith("linux"):
        cap = cv2.VideoCapture(camera_id, cv2.CAP_V4L2)

    if cap is None or not cap.isOpened():
        if cap is not None:
            cap.release()
        cap = cv2.VideoCapture(camera_id)

    if cap.isOpened():
        cap.set(cv2.CAP_PROP_FRAME_WIDTH, 640)
        cap.set(cv2.CAP_PROP_FRAME_HEIGHT, 480)
        cap.set(cv2.CAP_PROP_BUFFERSIZE, 1)
    return cap


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--camera', type=int, default=0)
    parser.add_argument('--preview', type=int, default=0)
    args = parser.parse_args()

    # Overlap camera acquisition with MediaPipe model import and initialization.
    cam_holder = {"cap": None}

    def _init_cam():
        cam_holder["cap"] = open_camera(args.camera)

    cam_thread = threading.Thread(target=_init_cam, daemon=True)
    cam_thread.start()

    try:
        import mediapipe as mp
        mp_face_mesh = mp.solutions.face_mesh
    except Exception as e:
        cam_thread.join(timeout=2.0)
        if cam_holder["cap"] is not None:
            cam_holder["cap"].release()
        msg = f"MP Err: {str(e)} ({sys.executable})"
        while True:
            if args.preview == 1:
                print_error(msg)
            else:
                send_data({"x": 0.5, "y": 0.5})
            time.sleep(1)

    filter_x = EMAFilter(alpha=0.15)
    filter_y = EMAFilter(alpha=0.15)

    with mp_face_mesh.FaceMesh(max_num_faces=1, refine_landmarks=True, min_detection_confidence=0.5, min_tracking_confidence=0.5) as face_mesh:
        cam_thread.join()
        cap = cam_holder["cap"]
        if cap is None or not cap.isOpened():
            if cap is not None:
                cap.release()
            while True:
                if args.preview == 1:
                    print_error(f"Cannot open camera {args.camera}!")
                else:
                    send_data({"x": 0.5, "y": 0.5})
                time.sleep(1)

        while cap.isOpened():
            success, image = cap.read()
            if not success:
                time.sleep(0.1)
                continue

            image = cv2.flip(image, 1)
            img_h, img_w = image.shape[:2]
            results = face_mesh.process(cv2.cvtColor(image, cv2.COLOR_BGR2RGB))

            if results.multi_face_landmarks:
                sample = extract_gaze_sample(
                    results.multi_face_landmarks[0].landmark,
                    img_w,
                    img_h,
                    filter_x,
                    filter_y,
                )
                out_dict = {
                    "x": sample["x"],
                    "y": sample["y"],
                    "yaw": sample["yaw"],
                    "face_frontal": sample["face_frontal"],
                    "face_detected": True,
                }

                if args.preview == 1:
                    dot_color = (0, 255, 0) if sample["face_frontal"] else (0, 140, 255)
                    lx, ly = sample["l_iris"]
                    rx, ry = sample["r_iris"]
                    cv2.circle(image, (int(round(lx)), int(round(ly))), 3, dot_color, -1)
                    cv2.circle(image, (int(round(rx)), int(round(ry))), 3, dot_color, -1)
            else:
                out_dict = {
                    "x": float(filter_x.val) if filter_x.val is not None else 0.5,
                    "y": float(filter_y.val) if filter_y.val is not None else 0.5,
                    "yaw": 0.0,
                    "face_frontal": False,
                    "face_detected": False,
                }

            if args.preview == 1:
                preview_img = cv2.resize(image, (320, 240))
                _, buffer = cv2.imencode('.jpg', preview_img, [cv2.IMWRITE_JPEG_QUALITY, 60])
                out_dict["frame"] = base64.b64encode(buffer).decode('utf-8')

            send_data(out_dict)

    if cap is not None:
        cap.release()


if __name__ == "__main__":
    main()
