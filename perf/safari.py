import json, os, subprocess, sys, time, urllib.request, glob, hashlib, struct
sim = sys.argv[1]; os.makedirs("shots", exist_ok=True); os.makedirs("share", exist_ok=True)
SIZE = 120_000_000
with open("share/big.bin", "wb") as f: f.write(b"".join(struct.pack("<I", i) for i in range(SIZE // 4)))
ip = subprocess.getoutput("ipconfig getifaddr en0").strip()
app = subprocess.Popen(["./dd", "--no-open", "--no-ask", "--port", "8200", "--password", "test-pass-1", "--data-dir", "data", "share"], stdout=subprocess.DEVNULL)
drv = subprocess.Popen(["safaridriver", "-p", "4444"])
time.sleep(3)
def wd(method, path, body=None, timeout=200):
    r = urllib.request.Request("http://localhost:4444" + path, method=method, data=None if body is None else json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    try: return json.load(urllib.request.urlopen(r, timeout=timeout))["value"]
    except urllib.error.HTTPError as e: raise RuntimeError(e.read().decode()[:600])
def shape(cfg):
    subprocess.run("sudo dnctl -q flush; sudo pfctl -d", shell=True, stderr=subprocess.DEVNULL)
    if cfg:
        subprocess.run("sudo ifconfig lo0 mtu 1500; sudo dnctl pipe 1 config " + cfg + " queue 200", shell=True, check=True)
        rules = "dummynet out quick proto tcp from any port 8200 to any pipe 1\ndummynet out quick proto tcp from any to any port 8200 pipe 1\npass all\n"
        subprocess.run(["sudo", "pfctl", "-e", "-f", "-"], input=rules.encode(), check=True, stderr=subprocess.DEVNULL)
def shot(n): subprocess.run(["xcrun", "simctl", "io", sim, "screenshot", f"shots/{n}.png"], stderr=subprocess.DEVNULL)
s = None
for i in range(4):
    try:
        s = wd("POST", "/session", {"capabilities": {"alwaysMatch": {"browserName": "Safari", "platformName": "iOS", "safari:useSimulator": True, "safari:deviceUDID": sim}}}); break
    except Exception as e: print("RESULT session", e); shot(f"session{i}"); time.sleep(10)
p = "/session/" + s["sessionId"]
print("RESULT", s["capabilities"].get("platformVersion"), s["capabilities"].get("browserVersion"))
js = lambda code, *a: wd("POST", p + "/execute/sync", {"script": code, "args": list(a)})
ajs = lambda code, *a: wd("POST", p + "/execute/async", {"script": code, "args": list(a)})
wd("POST", p + "/timeouts", {"script": 180000})
def opened():
    wd("POST", p + "/url", {"url": f"http://{ip}:8200/#p=test-pass-1"}); time.sleep(3)
    js("location.hash = '#/computer'"); time.sleep(3)
def click(label):
    e = wd("POST", p + "/element", {"using": "css selector", "value": f'[aria-label="{label}"]'})
    wd("POST", p + "/element/" + list(e.values())[0] + "/click", {})
opened(); print("RESULT secure", js("return isSecureContext"), js("return document.querySelector('#list').innerText"))
for name, cfg in [("no limit", None), ("60 Mbit, no loss", "bw 60Mbit/s delay 3"), ("60 Mbit, 6 ms, 1% loss", "bw 60Mbit/s delay 3 plr 0.01"), ("60 Mbit, 30 ms, 1% loss", "bw 60Mbit/s delay 15 plr 0.01")]:
    shape(cfg)
    one = ajs("""const done=arguments[0];const x=new XMLHttpRequest();let n=0;const t=performance.now();x.open('GET','/api/file?device=computer&path=big.bin');x.responseType='blob';
      x.onprogress=e=>n=e.loaded;const end=()=>done(n*8/1e3/(performance.now()-t));x.onloadend=end;setTimeout(()=>x.abort(),12000);x.send()""")
    t = time.time(); click("Download big.bin"); time.sleep(3)
    if cfg and "plr" in cfg: shot("going")
    while time.time() - t < 150 and not js("return !!document.querySelector('[aria-label=\"Save big.bin\"]')"): time.sleep(.3)
    took = time.time() - t
    ok = ajs("""const done=arguments[0];(async()=>{const b=await(await openPieces(),fetch(document.querySelector('[aria-label="Save big.bin"]').href)).blob();return b.size})().then(done,async e=>{
      const db=await openPieces();const t=db.transaction('pieces').objectStore('pieces');const parts=await finished(t.getAll());const w=new Blob(parts);const u=new Uint32Array(await w.arrayBuffer());let bad=0;for(let i=0;i<u.length;i++)if(u[i]!==i)bad++;done('direct '+w.size+' wrong '+bad)})""") if js("return !!document.querySelector('[aria-label=\"Save big.bin\"]')") else js("return document.querySelector('#getting').innerText")
    print(f"RESULT {name:26} 1 connection {one:6.1f}   fast {SIZE*8/1e6/took:6.1f} Mbit/s  in {took:.0f}s  {ok}", flush=True)
    if name != "60 Mbit, 30 ms, 1% loss":
        click("Discard big.bin"); time.sleep(1)
shape(None); shot("ready")
click("Save big.bin"); time.sleep(4); shot("save")
try: wd("POST", p + "/alert/accept", {}); print("RESULT alert accepted")
except Exception as e: print("RESULT alert", e)
time.sleep(8); shot("saved")
want = hashlib.sha256(open("share/big.bin", "rb").read()).hexdigest()
root = os.path.expanduser(f"~/Library/Developer/CoreSimulator/Devices/{sim}/data")
for f in subprocess.getoutput(f"find '{root}' -name 'big*.bin*' 2>/dev/null").splitlines():
    print("RESULT found", f.replace(root, ""), os.path.isfile(f) and hashlib.sha256(open(f, "rb").read()).hexdigest() == want)
print("RESULT page", js("return document.querySelector('#getting').innerText"))
app.kill(); drv.kill()
