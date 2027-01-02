from __future__ import annotations

import json
import os
import sys
import threading
import time
from contextlib import redirect_stdout
from pathlib import Path


def _configure_stdio():
    for stream in (sys.stdin, sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure:
            try:
                reconfigure(encoding="utf-8", errors="replace")
            except Exception:
                pass


def _emit(payload):
    sys.stdout.write(json.dumps(payload, ensure_ascii=False))
    sys.stdout.write("\n")
    sys.stdout.flush()


def _line_from_row(row):
    text = ""
    confidence = 0.0
    points = []
    if isinstance(row, (list, tuple)):
        if len(row) >= 1:
            points = row[0] or []
        if len(row) >= 2:
            text = str(row[1] or "")
        if len(row) >= 3:
            try:
                confidence = float(row[2] or 0)
            except Exception:
                confidence = 0.0
    elif isinstance(row, dict):
        text = str(row.get("text") or "")
        confidence = float(row.get("score") or row.get("confidence") or 0)
        points = row.get("points") or row.get("box") or []

    xs = []
    ys = []
    for point in points:
        if isinstance(point, (list, tuple)) and len(point) >= 2:
            try:
                xs.append(float(point[0]))
                ys.append(float(point[1]))
            except Exception:
                pass
    rect = {}
    if xs and ys:
        min_x = min(xs)
        min_y = min(ys)
        rect = {
            "x": int(round(min_x)),
            "y": int(round(min_y)),
            "width": int(round(max(xs) - min_x)),
            "height": int(round(max(ys) - min_y)),
        }
    return {
        "text": text.strip(),
        "confidence": confidence,
        "rect": rect,
    }


def _run_image(engine, image_path_str: str):
    started = time.perf_counter()
    image_path = Path(image_path_str)
    if not image_path_str or not image_path.exists():
        return {
            "ok": False,
            "provider": "rapidocr_onnxruntime",
            "error": "image file not found",
            "elapsedMs": int(round((time.perf_counter() - started) * 1000)),
        }
    try:
        with redirect_stdout(sys.stderr):
            result, elapsed = engine(str(image_path))
        lines = []
        if isinstance(result, list):
            for row in result:
                line = _line_from_row(row)
                if line["text"]:
                    lines.append(line)
        text = "\n".join(line["text"] for line in lines).strip()
        elapsed_ms = int(round(float(elapsed) * 1000)) if isinstance(elapsed, (int, float)) else 0
        if elapsed_ms <= 0:
            elapsed_ms = int(round((time.perf_counter() - started) * 1000))
        return {
            "ok": True,
            "provider": "rapidocr_onnxruntime",
            "text": text,
            "lines": lines,
            "elapsedMs": elapsed_ms,
        }
    except Exception as exc:
        return {
            "ok": False,
            "provider": "rapidocr_onnxruntime",
            "error": str(exc),
            "elapsedMs": int(round((time.perf_counter() - started) * 1000)),
        }


def _serve(idle_timeout: float):
    started = time.perf_counter()
    try:
        with redirect_stdout(sys.stderr):
            from rapidocr_onnxruntime import RapidOCR

            engine = RapidOCR()
    except Exception as exc:
        _emit(
            {
                "ok": False,
                "provider": "rapidocr_onnxruntime",
                "error": str(exc),
                "elapsedMs": int(round((time.perf_counter() - started) * 1000)),
            }
        )
        return 1

    timer_lock = threading.Lock()
    idle_timer = [None]

    def _on_idle():
        os._exit(0)

    def _arm_idle():
        if idle_timeout <= 0:
            return
        with timer_lock:
            prev = idle_timer[0]
            if prev is not None:
                prev.cancel()
            t = threading.Timer(idle_timeout, _on_idle)
            t.daemon = True
            t.start()
            idle_timer[0] = t

    def _cancel_idle():
        with timer_lock:
            prev = idle_timer[0]
            if prev is not None:
                prev.cancel()
                idle_timer[0] = None

    while True:
        _arm_idle()
        raw_line = sys.stdin.readline()
        _cancel_idle()
        if not raw_line:
            break
        line = raw_line.strip()
        if not line:
            continue
        image_path = ""
        try:
            req = json.loads(line)
            if isinstance(req, dict):
                if req.get("cmd") == "quit":
                    break
                image_path = str(req.get("imagePath") or req.get("path") or "")
            elif isinstance(req, str):
                image_path = req
        except Exception:
            image_path = line
        _emit(_run_image(engine, image_path))
    return 0


def main():
    _configure_stdio()
    args = sys.argv[1:]
    if args and args[0] == "--serve":
        idle_timeout = 120.0
        if len(args) >= 3 and args[1] == "--idle-timeout":
            try:
                idle_timeout = float(args[2])
            except Exception:
                idle_timeout = 120.0
        return _serve(idle_timeout)

    if len(args) < 1:
        _emit({"ok": False, "error": "missing image path"})
        return 0

    image_path = Path(args[0])
    if not image_path.exists():
        _emit({"ok": False, "error": "image file not found"})
        return 0

    started = time.perf_counter()
    try:
        with redirect_stdout(sys.stderr):
            from rapidocr_onnxruntime import RapidOCR

            engine = RapidOCR()
        _emit(_run_image(engine, str(image_path)))
        return 0
    except Exception as exc:
        _emit(
            {
                "ok": False,
                "provider": "rapidocr_onnxruntime",
                "error": str(exc),
                "elapsedMs": int(round((time.perf_counter() - started) * 1000)),
            }
        )
        return 0


if __name__ == "__main__":
    raise SystemExit(main())
