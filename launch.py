"""Start and verify both local services from the project directory."""
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import time
import urllib.request
import webbrowser

ROOT = Path(__file__).resolve().parent
os.chdir(ROOT)
http = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def request(url, data=None):
    payload = json.dumps(data).encode() if data else None
    req = urllib.request.Request(url, payload, {"Content-Type": "application/json"})
    with http.open(req, timeout=5) as response:
        return json.load(response)


def start(command, **kwargs):
    return subprocess.Popen(command, **kwargs)


def main():
    weights = ROOT / "artifacts" / "pump_models.pt"
    if not weights.exists():
        copies = list(weights.parent.glob("pump_models*.pt"))
        if len(copies) != 1:
            raise FileNotFoundError(weights)
        weights = copies[0]
    print("Weights:", weights, flush=True)
    env = dict(os.environ, PUMP_MODEL_WEIGHTS=str(weights), PUMP_WARM_INITIALIZER="mlp")
    env.pop("PUMP_TAYLOR_HEAD", None)
    bridge = start([sys.executable, "-u", "model_bridge.py", "--plugin", "learned_pump",
                    "--port", "0"], stdout=subprocess.PIPE, text=True, env=env)
    server = None
    try:
        url = bridge.stdout.readline().strip()
        if not url.startswith("http://127.0.0.1:"):
            raise RuntimeError("Model startup failed. Check Python errors above.")
        print("Bridge:", url)
        methods = ("warm_start", "taylor")
        for method in methods:
            output = request(url, dict(intent=method, head_intercept_m=24.3,
                                       quadratic_coefficient=0.0378125, max_flow_m3h=80))
            print(method, "candidate:", output["candidate_m3h"])
        with socket.socket() as probe:
            try:
                probe.bind(("127.0.0.1", 8081))
            except OSError:
                probe.bind(("127.0.0.1", 0))
            port = probe.getsockname()[1]
        address = f"127.0.0.1:{port}"
        home = "http://" + address
        binary = ROOT / ("pump-edge.exe" if os.name == "nt" else "pump-edge")
        server = start([str(binary), "serve", "-demo", "-addr", address, "-model-url", url])
        for _ in range(100):
            if server.poll() is not None:
                raise RuntimeError("Go server exited")
            try:
                request(home + "/healthz")
                break
            except OSError:
                time.sleep(.1)
        else:
            raise RuntimeError("Go startup timeout")
        for method in methods:
            result = request(home + "/predict", dict(speed_ratio=.9, valve_opening=.8, method=method))
            print(method, "=>", result["method_used"], "residual:", result["residual_m"])
            if result.get("fallback_reason") or result["residual_m"] > 1e-7:
                raise RuntimeError(result)
        print("Dashboard:", home, "\nRecording:", home + "/?view=recording", flush=True)
        if "--check" not in sys.argv:
            webbrowser.open(home + ("/?view=recording" if "--record" in sys.argv else "/"))
            print("Press Ctrl+C to stop.")
            while server.poll() is None and bridge.poll() is None:
                time.sleep(.5)
            raise RuntimeError("A service stopped. Check the messages above.")
    finally:
        for process in (server, bridge):
            if process and process.poll() is None:
                process.terminate()
                process.wait()


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        pass
