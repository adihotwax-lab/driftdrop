"""Runs the app in an iPhone simulator next to the desktop version and checks what each can do.

Usage: python3 e2e.py Driftdrop.app path/to/driftdrop screenshots-folder simulator-id photo.heic
"""
import json, os, sqlite3, subprocess, sys, tempfile, time, urllib.error, urllib.parse, urllib.request

APP, DESKTOP, SHOTS, SIM, HEIC = sys.argv[1:6]
BUNDLE = "io.github.adihotwaxlab.driftdrop"
PC, PC_KEY = 8200, "e2e-test-host-key-0123456789abcdef"
os.makedirs(SHOTS, exist_ok=True)


def simctl(*args, check=True, **kw):
    r = subprocess.run(["xcrun", "simctl", *args], capture_output=True, text=True, timeout=180, **kw)
    if check and r.returncode:
        raise RuntimeError(f"simctl {args}: {r.stdout} {r.stderr}")
    return r.stdout.strip()


def shot(name):
    simctl("io", SIM, "screenshot", f"{SHOTS}/{name}.png")


def fail(why):
    shot("failed")
    print(simctl("spawn", SIM, "log", "show", "--last", "3m", "--style", "compact", "--predicate", 'process == "Driftdrop" AND messageType >= 16', check=False)[-6000:])
    raise SystemExit(f"FAILED: {why}")


def until(what, fn, seconds=60):
    end, last = time.time() + seconds, None
    while time.time() < end:
        try:
            got = fn()
            if got:
                print("ok:", what, flush=True)
                return got
        except (OSError, RuntimeError, ValueError) as e:
            last = e
        time.sleep(0.5)
    fail(f"{what} ({last})")


def call(port, key, method, path, body=None, raw=False):
    req = urllib.request.Request(f"http://127.0.0.1:{port}{path}", method=method,
                                 data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": f"Bearer {key}", "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as res:
        data = res.read()
    return data if raw else (json.loads(data) if data else None)


def status(*args):
    try:
        call(*args, raw=True)
        return 200
    except urllib.error.HTTPError as e:
        return e.code


def hello(port):
    return json.load(urllib.request.urlopen(f"http://127.0.0.1:{port}/api/hello", timeout=5))


def q(**kw):
    return urllib.parse.urlencode(kw)


def check(ok, what):
    if not ok:
        fail(what)
    print("ok:", what, flush=True)


simctl("install", SIM, APP)
simctl("launch", SIM, BUNDLE)
time.sleep(6)
shot("1-setup")
simctl("terminate", SIM, BUNDLE)
simctl("addmedia", SIM, HEIC)
simctl("privacy", SIM, "grant", "photos", BUNDLE)
# The entry this makes says version 1. Photos ignores that since iOS 26 and asks again; a tap on Allow saves version 2.
tcc = sqlite3.connect(os.path.expanduser(f"~/Library/Developer/CoreSimulator/Devices/{SIM}/data/Library/TCC/TCC.db"), timeout=30)
with tcc:
    changed = tcc.execute("UPDATE access SET auth_reason = 2, auth_version = 2 WHERE service = 'kTCCServicePhotos' AND client = ?", (BUNDLE,)).rowcount
tcc.close()
check(changed == 1, "the photo permission is set")
env = {**os.environ, "SIMCTL_CHILD_DRIFTDROP_SKIP_SETUP": "1"}
simctl("launch", SIM, BUNDLE, env=env)

data = simctl("get_app_container", SIM, BUNDLE, "data")
PHONE = 8080
phone = until("the phone's Driftdrop answers", lambda: hello(PHONE))
phone_key = open(f"{data}/Library/Application Support/host-key").read()
names = lambda path, **kw: [f["name"] for f in call(PHONE, phone_key, "GET", "/api/files?" + q(path=path, **kw))["files"]]
check("Photos" in names(""), "the phone offers its photo library")
months = until("the library has months", lambda: names("Photos"))
print("months:", months)

tmp = tempfile.mkdtemp()
os.makedirs(f"{tmp}/pc")
with open(f"{tmp}/pc/report.pdf", "wb") as f:
    f.write(os.urandom(5_000_000))
pc = subprocess.Popen([DESKTOP, "--no-open", "--port", str(PC), "--name", "Test PC", "--data-dir", f"{tmp}/data",
                       "--share", f"Papers={tmp}/pc", f"{tmp}/inbox"], env={**os.environ, "DRIFTDROP_HOST_KEY": PC_KEY}, stdout=subprocess.DEVNULL)
try:
    pc_id, phone_id = until("the desktop version answers", lambda: hello(PC))["id"], phone["id"]
    # Both run on one computer, so only one of them can listen for announcements.
    until("they connect", lambda: status(PC, PC_KEY, "POST", "/api/peers", {"address": f"127.0.0.1:{PHONE}"}) < 300)
    there = dict(device=phone_id)
    until("the phone's files need permission", lambda: status(PC, PC_KEY, "GET", "/api/files?" + q(**there)) == 403)
    until("the computer asks", lambda: status(PC, PC_KEY, "POST", f"/api/access/{phone_id}") < 300)
    until("the phone's owner is asked", lambda: any(d["id"] == pc_id and d["theirs"] == "asked" for d in call(PHONE, phone_key, "GET", "/api/share")["devices"]))
    time.sleep(3)
    shot("2-request")
    call(PHONE, phone_key, "PUT", f"/api/access/{pc_id}", {"state": "allowed"})
    until("the computer may look after Allow", lambda: status(PC, PC_KEY, "GET", "/api/files?" + q(**there)) == 200)

    files = []
    for m in months:
        for f in call(PC, PC_KEY, "GET", "/api/files?" + q(path=f"Photos/{m}", **there))["files"]:
            files.append((f"Photos/{m}/{f['name']}", f))
    print("photos:", [p for p, _ in files])
    check(files and all(p.lower().endswith((".jpg", ".jpeg", ".png")) for p, _ in files), "every photo has a type that any device can open")
    converted = next((p for p, _ in files if "testphoto" in p.lower()), None)
    check(converted and converted.endswith(".jpg"), "the HEIC photo is offered as JPEG")
    got = call(PC, PC_KEY, "GET", "/api/file?" + q(path=converted, **there), raw=True)
    check(got[:3] == b"\xff\xd8\xff" and len(got) > 5000, f"the computer opens it ({len(got)} bytes)")
    thumb = call(PC, PC_KEY, "GET", "/api/thumb?" + q(path=converted, **there), raw=True)
    check(thumb[:3] == b"\xff\xd8\xff" and len(thumb) < 60_000, "its preview works")
    time.sleep(3)
    shot("3-access")

    until("the phone finds the computer", lambda: status(PHONE, phone_key, "POST", f"/api/access/{pc_id}") < 300)
    until("the computer is asked", lambda: any(d["id"] == phone_id and d["theirs"] == "asked" for d in call(PC, PC_KEY, "GET", "/api/share")["devices"]))
    call(PC, PC_KEY, "PUT", f"/api/access/{phone_id}", {"state": "allowed"})
    until("the phone opens the computer's file", lambda: call(PHONE, phone_key, "GET", "/api/file?" + q(path="Papers/report.pdf", device=pc_id), raw=True) == open(f"{tmp}/pc/report.pdf", "rb").read())

    call(PHONE, phone_key, "PUT", f"/api/access/{pc_id}", {"state": "blocked"})
    check(status(PC, PC_KEY, "GET", "/api/files?" + q(**there)) == 403, "Block takes effect at once")
    check(status(PHONE, phone_key, "POST", "/api/internet", {"on": True}) == 501, "the internet link is refused")

    # Away and back again: another app opens, then this one returns.
    simctl("launch", SIM, "com.apple.Preferences")
    time.sleep(5)
    simctl("launch", SIM, BUNDLE, env=env)
    until("it still answers after coming back", lambda: hello(PHONE)["id"] == phone_id)
    simctl("terminate", SIM, BUNDLE)
    simctl("launch", SIM, BUNDLE, env=env)
    until("it is the same device after a restart", lambda: hello(PHONE)["id"] == phone_id)
    time.sleep(4)
    shot("4-page")
    print("ALL PASSED")
finally:
    pc.terminate()
