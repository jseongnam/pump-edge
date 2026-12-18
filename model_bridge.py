"""Local model adapter. Implement candidate(payload) in your model module."""

import argparse
import importlib
import json
import logging
import math
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Lock


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--plugin", required=True, help="Module exporting candidate(payload)")
    parser.add_argument("--port", type=int, default=8091)
    options = parser.parse_args()
    candidate = importlib.import_module(options.plugin).candidate
    if not callable(candidate):
        parser.error("plugin.candidate must be callable")
    model_lock = Lock()

    class Handler(BaseHTTPRequestHandler):
        def send_json(self, status, body):
            payload = json.dumps(body, allow_nan=False).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def do_POST(self):
            if self.path != "/candidate":
                return self.send_json(404, {"error": "unknown path"})
            try:
                length = int(self.headers.get("Content-Length", "0"))
                if not 1 <= length <= 8192:
                    raise ValueError("invalid request size")
                request = json.loads(self.rfile.read(length))
                if request["intent"] not in {"taylor", "warm_start"}:
                    raise ValueError("unknown intent")
            except (KeyError, TypeError, ValueError):
                return self.send_json(400, {"error": "invalid model request"})

            try:
                with model_lock:
                    value = float(candidate(request))
                if not math.isfinite(value):
                    raise ValueError("model output is not finite")
            except Exception:
                logging.exception("Model inference failed")
                return self.send_json(503, {"error": "model inference failed"})
            try:
                self.send_json(200, {"candidate_m3h": value})
            except (BrokenPipeError, ConnectionResetError):
                pass

    with ThreadingHTTPServer(("127.0.0.1", options.port), Handler) as server:
        print(f"http://127.0.0.1:{server.server_port}/candidate", flush=True)
        server.serve_forever()


if __name__ == "__main__":
    main()
