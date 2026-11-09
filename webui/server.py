#!/usr/bin/env python3
"""YotaFlash web UI — a local, stdlib-only control panel for the OBD flash reader.

Runs a tiny HTTP server on 127.0.0.1 (loopback only), serves a browser UI, and drives
`reader/read_ecu.py`. All hardware I/O stays in Python; the browser is only the view.

    python3 webui/server.py                 # opens http://127.0.0.1:8765 in your browser
    python3 webui/server.py --port 9000 --no-open

No `pip install` — Python 3.8+ standard library only. The UI exposes **read**, **identify**, a
read-only **CAN console**, an offline **self-test**, and a **virtual ECU** (`sim://`) so the whole
page works with no hardware. Writing is deliberately not wired up (it isn't hardware-verified), and
the console is gated by the reader's read-only allowlist so it can't reach a write either. The API
is gated by a per-launch token so a random local web page can't drive your ECU.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import secrets
import sys
import threading
import webbrowser
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse, parse_qs

HERE = Path(__file__).resolve().parent
STATIC = HERE / "static"
sys.path.insert(0, str(HERE.parent / "reader"))      # import the reader modules

from read_ecu import dump, identify, FLASH_SIZES, DEFAULT_SIZE, ReadCancelled, REQ_ID  # noqa: E402
from isotp import IsoTp                                              # noqa: E402
from link import open_link                                          # noqa: E402

TOKEN = secrets.token_urlsafe(16)                    # gate the API against drive-by localhost calls


class Job:
    """One read, run on a worker thread; append-only event log drained by the SSE stream."""
    _n = 0

    def __init__(self, params: dict):
        Job._n += 1
        self.id = str(Job._n)
        self.params = params
        self.events: list[dict] = []
        self.cond = threading.Condition()
        self.status = "running"
        self.result: bytes | None = None
        self.sha256: str | None = None
        self.cancel = threading.Event()

    def emit(self, ev: dict) -> None:
        with self.cond:
            self.events.append(ev)
            self.cond.notify_all()

    def since(self, idx: int, timeout: float) -> list[dict]:
        with self.cond:
            if idx >= len(self.events):
                self.cond.wait(timeout)
            return self.events[idx:]


JOBS: dict[str, Job] = {}


def run_read(job: Job) -> None:
    p = job.params
    try:
        start = int(p.get("start", 0))
        end = int(p["end"]) if p.get("end") else FLASH_SIZES[p.get("size", DEFAULT_SIZE)]

        def on_progress(done: int, total: int, rate: float) -> None:
            job.emit({"type": "progress", "done": done, "total": total,
                      "pct": round(100 * done / total, 1), "rate": round(rate, 1)})

        job.emit({"type": "log", "msg": f"connecting to {p['transport']} …"})
        job.emit({"type": "log", "msg": "entering extended session, reading flash …"})
        with open_link(p["transport"]) as link:
            img = dump(IsoTp(link, n_bs=3.0, n_cr=2.0), start, end,
                       progress=False, on_progress=on_progress, should_cancel=job.cancel.is_set)
        job.result = img
        job.sha256 = hashlib.sha256(img).hexdigest()
        job.status = "done"
        job.emit({"type": "done", "bytes": len(img), "sha256": job.sha256})
    except ReadCancelled:
        job.status = "cancelled"
        job.emit({"type": "cancelled"})
    except Exception as e:                            # noqa: BLE001 - surface any failure to the UI
        job.status = "error"
        job.emit({"type": "error", "msg": f"{type(e).__name__}: {e}"})


def run_selftest() -> dict:
    import os
    from selftest import SimEcuLink
    img = os.urandom(5003)
    got = dump(IsoTp(SimEcuLink(img)), 0, len(img), block=250, progress=False)
    return {"ok": got == img, "bytes": len(got)}


def run_identify(transport: str) -> dict:
    with open_link(transport) as link:
        return {"dids": identify(IsoTp(link, n_bs=3.0, n_cr=2.0))}


def run_send(transport: str, hexstr: str, arb=None) -> dict:
    data = bytes.fromhex(hexstr.replace("0x", "").replace(",", ""))   # fromhex also ignores spaces
    if not data:
        raise ValueError("empty request")
    req_id = int(str(arb), 16) if arb else REQ_ID
    with open_link(transport) as link:
        replies = IsoTp(link, n_bs=3.0, n_cr=2.0).request(req_id, data, timeout=2.0)
    return {"request": data.hex(), "arb": f"{req_id:X}",
            "frames": [{"hex": m.data.hex(), "negative": bool(m.negative)} for m in replies]}


class Handler(BaseHTTPRequestHandler):
    server_version = "YotaFlash/0.1"

    def log_message(self, *a):                        # keep the console quiet
        pass

    # -- helpers ---------------------------------------------------------------
    def _json(self, obj, code=200):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _body(self) -> dict:
        n = int(self.headers.get("Content-Length") or 0)
        return json.loads(self.rfile.read(n) or b"{}") if n else {}

    # -- GET -------------------------------------------------------------------
    def do_GET(self):
        u = urlparse(self.path)
        if u.path in ("/", "/index.html"):
            return self._serve_index()
        if u.path.startswith("/static/"):
            return self._serve_static(u.path[len("/static/"):])
        if u.path == "/api/info":
            return self._json({"name": "YotaFlash", "version": "0.1",
                               "sizes": sorted(FLASH_SIZES), "default_size": DEFAULT_SIZE,
                               "default_transport": "tcp://192.168.0.10:3333"})
        if u.path == "/api/read/stream":
            return self._stream(u)          # EventSource can't set headers -> token via query
        if u.path == "/api/read/download":
            return self._download(u)
        self.send_error(404)

    # -- POST (token-gated) ----------------------------------------------------
    def do_POST(self):
        if self.headers.get("X-YF-Token") != TOKEN:
            return self._json({"error": "bad or missing token"}, 403)
        u = urlparse(self.path)
        if u.path == "/api/selftest":
            try:
                return self._json(run_selftest())
            except Exception as e:                    # noqa: BLE001
                return self._json({"ok": False, "error": str(e)}, 500)
        if u.path == "/api/identify":
            p = self._body()
            if not p.get("transport"):
                return self._json({"error": "transport required"}, 400)
            try:
                return self._json(run_identify(p["transport"]))
            except Exception as e:                    # noqa: BLE001
                return self._json({"error": f"{type(e).__name__}: {e}"}, 500)
        if u.path == "/api/send":
            p = self._body()
            if not p.get("transport") or not p.get("hex"):
                return self._json({"error": "transport and hex required"}, 400)
            try:
                return self._json(run_send(p["transport"], p["hex"], p.get("arb")))
            except Exception as e:                    # noqa: BLE001
                return self._json({"error": f"{type(e).__name__}: {e}"}, 500)
        if u.path == "/api/read":
            p = self._body()
            if not p.get("transport"):
                return self._json({"error": "transport required"}, 400)
            job = Job(p)
            JOBS[job.id] = job
            threading.Thread(target=run_read, args=(job,), daemon=True).start()
            return self._json({"job": job.id, "status": "running"})
        if u.path == "/api/read/cancel":
            job = JOBS.get(parse_qs(u.query).get("job", [""])[0])
            if not job:
                return self._json({"error": "no such job"}, 404)
            job.cancel.set()
            return self._json({"ok": True})
        self.send_error(404)

    # -- views -----------------------------------------------------------------
    def _serve_index(self):
        html = (STATIC / "index.html").read_text().replace("{{TOKEN}}", TOKEN).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(html)))
        self.end_headers()
        self.wfile.write(html)

    def _serve_static(self, rel):
        f = (STATIC / rel).resolve()
        if STATIC not in f.parents or not f.is_file():
            return self.send_error(404)
        ctype = {".js": "text/javascript", ".css": "text/css",
                 ".svg": "image/svg+xml"}.get(f.suffix, "application/octet-stream")
        body = f.read_bytes()
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _stream(self, u):
        q = parse_qs(u.query)
        if q.get("token", [""])[0] != TOKEN:
            return self.send_error(403)
        job = JOBS.get(q.get("job", [""])[0])
        if not job:
            return self.send_error(404)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "keep-alive")
        self.end_headers()
        idx = 0
        try:
            while True:
                evs = job.since(idx, 15.0)
                if not evs:
                    self.wfile.write(b": ping\n\n"); self.wfile.flush(); continue
                for ev in evs:
                    self.wfile.write(f"data: {json.dumps(ev)}\n\n".encode()); self.wfile.flush()
                idx += len(evs)
                if evs[-1]["type"] in ("done", "error", "cancelled"):
                    break
        except (BrokenPipeError, ConnectionResetError):
            pass

    def _download(self, u):
        q = parse_qs(u.query)
        if q.get("token", [""])[0] != TOKEN:
            return self.send_error(403)
        job = JOBS.get(q.get("job", [""])[0])
        if not job or job.result is None:
            return self.send_error(404)
        name = (q.get("name", ["ecu_dump.bin"])[0] or "ecu_dump.bin").replace('"', "")
        self.send_response(200)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("Content-Disposition", f'attachment; filename="{name}"')
        self.send_header("Content-Length", str(len(job.result)))
        self.end_headers()
        self.wfile.write(job.result)


def main():
    ap = argparse.ArgumentParser(description="YotaFlash local web UI (loopback only)")
    ap.add_argument("--port", type=int, default=8765)
    ap.add_argument("--no-open", action="store_true")
    args = ap.parse_args()
    srv = ThreadingHTTPServer(("127.0.0.1", args.port), Handler)
    url = f"http://127.0.0.1:{args.port}/"
    print(f"YotaFlash UI  ->  {url}")
    print("loopback only; Ctrl-C to stop")
    if not args.no_open:
        threading.Timer(0.6, lambda: webbrowser.open(url)).start()
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        print("\nbye")


if __name__ == "__main__":
    main()
