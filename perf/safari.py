import json, os, subprocess, sys, time, glob, hashlib, struct, threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
sim, ip = sys.argv[1:3]; os.makedirs("shots", exist_ok=True); os.makedirs("share", exist_ok=True)
SIZE = 160_000_000
with open("share/big.bin", "wb") as f: f.write(b"".join(struct.pack("<I", i) for i in range(SIZE // 4)))
cfgs = [None, "bw 60Mbit/s delay 3", "bw 60Mbit/s delay 3 plr 0.01", "bw 60Mbit/s delay 15 plr 0.01"]
def shape(cfg):
    subprocess.run("sudo dnctl -q flush; sudo pfctl -d", shell=True, stderr=subprocess.DEVNULL)
    if cfg:
        subprocess.run("sudo ifconfig lo0 mtu 1500; sudo dnctl pipe 1 config " + cfg + " queue 200", shell=True, check=True)
        rules = "dummynet out quick proto tcp from any port 8200 to any pipe 1\ndummynet out quick proto tcp from any to any port 8200 pipe 1\npass all\n"
        subprocess.run(["sudo", "pfctl", "-e", "-f", "-"], input=rules.encode(), check=True, stderr=subprocess.DEVNULL)
def shot(n): subprocess.run(["xcrun", "simctl", "io", sim, "screenshot", f"shots/{n}.png"], stderr=subprocess.DEVNULL)
done = threading.Event()
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        o = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        print("RESULT", json.dumps(o), flush=True)
        if "shape" in o: shape(cfgs[o["shape"]])
        if "shot" in o: shot(o["shot"])
        if "finish" in o or "failed" in o: done.set()
        self.send_response(200); self.send_header("Access-Control-Allow-Origin", "*"); self.end_headers(); self.wfile.write(b"ok")
    def log_message(self, *a): pass
threading.Thread(target=ThreadingHTTPServer(("", 8300), H).serve_forever, daemon=True).start()
app = subprocess.Popen(["./dd", "--no-open", "--no-ask", "--port", "8200", "--password", "test-pass-1", "--data-dir", "data", "share"], stdout=subprocess.DEVNULL)
time.sleep(2)
subprocess.run(["xcrun", "simctl", "openurl", sim, f"http://{ip}:8200/#p=test-pass-1"], check=True)
if not done.wait(600): print("RESULT timed out")
shot("end")
def ui(*a): return subprocess.run(["idb", "ui", *a, "--udid", sim], capture_output=True, text=True)
def tap(word):
    items = json.loads(ui("describe-all").stdout or "[]")
    for i in items:
        if (i.get("AXLabel") or "").lower() == word.lower():
            f = i["frame"]; ui("tap", str(int(f["x"] + f["width"] / 2)), str(int(f["y"] + f["height"] / 2))); print("RESULT tapped", word); return True
    print("RESULT no", word, [i.get("AXLabel") for i in items][:60]); return False
try:
    tap("Save big.bin"); time.sleep(4); shot("prompt")
    tap("Download"); time.sleep(10); shot("saved")
except Exception as e: print("RESULT tap", repr(e))
want = hashlib.sha256(open("share/big.bin", "rb").read()).hexdigest()
root = os.path.expanduser(f"~/Library/Developer/CoreSimulator/Devices/{sim}/data")
for f in subprocess.getoutput(f"find '{root}' -name 'big*' 2>/dev/null").splitlines():
    print("RESULT found", f.replace(root, ""), os.path.isfile(f) and hashlib.sha256(open(f, "rb").read()).hexdigest() == want)
app.kill()
