import json, os, subprocess, sys, time, glob, hashlib, struct, threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
sim, ip = sys.argv[1:3]; os.makedirs("shots", exist_ok=True); os.makedirs("share", exist_ok=True)
SIZE = 160_000_000
with open("share/big.bin", "wb") as f: f.write(b"".join(struct.pack("<I", i) for i in range(SIZE // 4)))
cfgs = [None, "bw 60Mbit/s delay 3", "bw 60Mbit/s delay 3 plr 0.01", "bw 60Mbit/s delay 15 plr 0.01"]
def shape(cfg):
    subprocess.run("sudo dnctl -q flush; sudo pfctl -d", shell=True, stderr=subprocess.DEVNULL)
    if cfg:
        subprocess.run("sudo ifconfig lo0 mtu 1500; sudo dnctl pipe 1 config " + cfg + " queue 100", shell=True, check=True)
        rules = "dummynet out quick proto tcp from any port 8200 to any pipe 1\ndummynet out quick proto tcp from any to any port 8200 pipe 1\npass all\n"
        subprocess.run(["sudo", "pfctl", "-e", "-f", "-"], input=rules.encode(), check=True, stderr=subprocess.DEVNULL)
def shot(n): subprocess.run(["xcrun", "simctl", "io", sim, "screenshot", f"shots/{n}.png"], stderr=subprocess.DEVNULL)
done = threading.Event()
class H(BaseHTTPRequestHandler):
    def do_POST(self):
        o = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        print("RESULT", json.dumps(o), flush=True)
        if "shape" in o: shape(cfgs[o["shape"]])
        if "grow" in o:
            with open("share/big.bin", "ab") as f:
                for k in range(1, 16): f.write(b"".join(struct.pack("<I", i) for i in range(k * SIZE // 4, (k + 1) * SIZE // 4)))
        if "shot" in o: shot(o["shot"])
        if "finish" in o or "failed" in o: done.set()
        self.send_response(200); self.send_header("Access-Control-Allow-Origin", "*"); self.end_headers(); self.wfile.write(b"ok")
    def log_message(self, *a): pass
threading.Thread(target=ThreadingHTTPServer(("", 8300), H).serve_forever, daemon=True).start()
app = subprocess.Popen(["./dd", "--no-open", "--no-ask", "--port", "8200", "--password", "test-pass-1", "--data-dir", "data", "share"], stdout=subprocess.DEVNULL)
time.sleep(2)
subprocess.run(["xcrun", "simctl", "openurl", sim, f"http://{ip}:8200/#p=test-pass-1"], check=True)
if not done.wait(900): print("RESULT timed out")
shot("end")
r = subprocess.run(f"cd perf/ui && xcodegen --quiet && xcodebuild test -project Tap.xcodeproj -scheme Tap -destination 'id={sim}' 2>&1 | grep -E 'RESULT|error|Failing|passed|failed' | head -40", shell=True, capture_output=True, text=True)
for l in r.stdout.splitlines(): print("RESULT ui", l)
shot("saved")
subprocess.run("cp /tmp/prompt.png shots/prompt.png", shell=True)
def sha(p):
    with open(p, "rb") as f: return hashlib.file_digest(f, "sha256").hexdigest()
want = sha("share/big.bin")
root = os.path.expanduser(f"~/Library/Developer/CoreSimulator/Devices/{sim}/data")
for f in subprocess.getoutput(f"find '{root}' -name 'big*' 2>/dev/null").splitlines():
    print("RESULT found", f.replace(root, ""), os.path.isfile(f) and (os.path.getsize(f), sha(f) == want))
app.kill()
