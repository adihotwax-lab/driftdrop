"""Runs the app on an emulator next to the desktop version and checks what each can do.

Usage: python3 e2e.py app-debug.apk path/to/driftdrop screenshots-folder
"""
import hashlib, json, os, re, subprocess, sys, tempfile, time, urllib.error, urllib.parse, urllib.request
import xml.etree.ElementTree as ET

APK, DESKTOP, SHOTS = sys.argv[1:4]
PKG = "io.github.adihotwaxlab.driftdrop"
# The computer learns the phone's port from the phone, so both sides must use 8080 for it.
PHONE, PC = 8080, 8081
PC_KEY = "e2e-test-host-key-0123456789abcdef"
os.makedirs(SHOTS, exist_ok=True)


def adb(*args, check=True, raw=False):
    r = subprocess.run(["adb", *args], capture_output=True, timeout=120)
    if check and r.returncode:
        raise RuntimeError(f"adb {args}: {r.stdout.decode()} {r.stderr.decode()}")
    return r.stdout if raw else r.stdout.decode(errors="replace").strip()


def shell(cmd, **kw):
    return adb("shell", cmd, **kw)


def shot(name):
    with open(f"{SHOTS}/{name}.png", "wb") as f:
        f.write(adb("exec-out", "screencap", "-p", raw=True))


def until(what, fn, seconds=40):
    end = time.time() + seconds
    last = None
    while time.time() < end:
        try:
            got = fn()
            if got:
                print("ok:", what, flush=True)
                return got
        except (OSError, RuntimeError, urllib.error.HTTPError, ET.ParseError) as e:
            last = e
        time.sleep(0.7)
    shot("failed")
    raise SystemExit(f"FAILED: {what} ({last})\n" + adb("logcat", "-d", "Driftdrop:V", "AndroidRuntime:E", "*:S"))


def call(port, key, method, path, body=None, raw=False):
    req = urllib.request.Request(f"http://127.0.0.1:{port}{path}", method=method,
                                 data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": f"Bearer {key}", "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=30) as res:
        data = res.read()
    return data if raw else (json.loads(data) if data else None)


def status(*args):
    try:
        call(*args, raw=True)
        return 200
    except urllib.error.HTTPError as e:
        return e.code


def on_screen(text):
    shell("uiautomator dump /sdcard/ui.xml")
    for n in ET.fromstring(shell("cat /sdcard/ui.xml")).iter("node"):
        if text in (n.get("text"), n.get("content-desc")):
            x1, y1, x2, y2 = map(int, re.findall(r"\d+", n.get("bounds")))
            return (x1 + x2) // 2, (y1 + y2) // 2
    return None


def tap(text, seconds=40):
    x, y = until(f"'{text}' is on the screen", lambda: on_screen(text), seconds)
    shell(f"input tap {x} {y}")


def q(**kw):
    return urllib.parse.urlencode(kw)


def digest(b):
    return hashlib.sha256(b).hexdigest()


tmp = tempfile.mkdtemp()
photo = os.urandom(3_000_000)
with open(f"{tmp}/holiday.jpg", "wb") as f:
    f.write(photo)
report = os.urandom(25_000_000)
os.makedirs(f"{tmp}/pc")
with open(f"{tmp}/pc/report.pdf", "wb") as f:
    f.write(report)

until("the emulator gives root", lambda: "already running as root" in adb("root") or adb("wait-for-device"))
until("the emulator's storage is ready", lambda: "Android" in shell("ls /sdcard/"))
# A slow emulator can put "Pixel Launcher isn't responding" over the app.
shell("settings put global hide_error_dialogs 1")
shell("mkdir -p /sdcard/DCIM/Camera")
adb("push", f"{tmp}/holiday.jpg", "/sdcard/DCIM/Camera/holiday.jpg")
adb("install", "-r", APK)

# First start: the permission screen, before and after file access.
shell(f"am start -W -n {PKG}/.MainActivity")
until("setup asks for file access", lambda: on_screen("Continue without sharing my files"))
shot("1-setup")
shell(f"appops set {PKG} MANAGE_EXTERNAL_STORAGE allow")
shell(f"pm grant {PKG} android.permission.POST_NOTIFICATIONS")
shell(f"dumpsys deviceidle whitelist +{PKG}")
shell("am force-stop " + PKG)
shell(f"am start -W -n {PKG}/.MainActivity")
tap("Start sharing")

adb("forward", f"tcp:{PHONE}", "tcp:8080")
phone = until("the phone's Driftdrop answers", lambda: json.load(urllib.request.urlopen(f"http://127.0.0.1:{PHONE}/api/hello", timeout=5)))
phone_key = shell(f"cat /data/data/{PKG}/files/host-key")
print("addresses:", shell(f"cat /data/data/{PKG}/files/addresses"), "| networks:", shell(f"cat /data/data/{PKG}/files/networks"))
assert shell(f"cat /data/data/{PKG}/files/networks"), "the phone's Wi-Fi network was not found"
folders = [f["name"] for f in call(PHONE, phone_key, "GET", "/api/files")["files"]]
print("phone offers:", folders)
assert "Camera" in folders and "Downloads" in folders, folders
time.sleep(4)
shot("2-page")

pc = subprocess.Popen([DESKTOP, "--no-open", "--port", str(PC), "--name", "Test PC", "--data-dir", f"{tmp}/data",
                       "--share", f"Papers={tmp}/pc", f"{tmp}/inbox"], env={**os.environ, "DRIFTDROP_HOST_KEY": PC_KEY},
                      stdout=subprocess.DEVNULL)
try:
    pc_id = until("the desktop version answers", lambda: json.load(urllib.request.urlopen(f"http://127.0.0.1:{PC}/api/hello", timeout=5)))["id"]
    phone_id = phone["id"]

    # The emulator's network carries no broadcasts, so introduce them by address.
    until("the phone connects to the computer", lambda: status(PHONE, phone_key, "POST", "/api/peers", {"address": f"10.0.2.2:{PC}"}) < 300)
    until("the computer connects to the phone", lambda: status(PC, PC_KEY, "POST", "/api/peers", {"address": f"127.0.0.1:{PHONE}"}) < 300)

    # Computer to phone: nothing until Allow, then everything.
    until("the computer lists the phone", lambda: any(d["id"] == phone_id for d in call(PC, PC_KEY, "GET", "/api/share")["devices"]))
    there = dict(device=phone_id)
    assert status(PC, PC_KEY, "GET", "/api/files?" + q(**there)) == 403, "files were visible before Allow"
    until("the computer asks the phone", lambda: status(PC, PC_KEY, "POST", f"/api/access/{phone_id}") < 300)
    until("the phone shows a request notification", lambda: "Test PC wants to see your files" in shell("dumpsys notification --noredact"))
    shell("cmd statusbar expand-notifications")
    time.sleep(2)
    shot("3-request")
    if not on_screen("Allow"):
        shell("input keyevent KEYCODE_HOME")
        shell("cmd statusbar expand-notifications")
    tap("Allow")
    until("the computer may look after Allow", lambda: status(PC, PC_KEY, "GET", "/api/files?" + q(**there)) == 200)
    shell("cmd statusbar collapse")
    got = call(PC, PC_KEY, "GET", "/api/file?" + q(path="Camera/Camera/holiday.jpg", **there), raw=True)
    assert digest(got) == digest(photo), "the photo changed on the way"
    print("ok: the computer opened the phone's photo")
    until("the phone tells its owner", lambda: "holiday.jpg" in shell("dumpsys notification --noredact"))
    shell("cmd statusbar expand-notifications")
    time.sleep(2)
    shot("4-access")
    shell("cmd statusbar collapse")

    # Phone to computer, saved by the app's own downloader.
    until("the phone lists the computer", lambda: any(d["id"] == pc_id for d in call(PHONE, phone_key, "GET", "/api/share")["devices"]))
    until("the phone asks the computer", lambda: status(PHONE, phone_key, "POST", f"/api/access/{pc_id}") < 300)
    until("the computer gets the request", lambda: any(d["id"] == phone_id and d["theirs"] == "asked" for d in call(PC, PC_KEY, "GET", "/api/share")["devices"]))
    call(PC, PC_KEY, "PUT", f"/api/access/{phone_id}", {"state": "allowed"})
    until("the phone may look after Allow", lambda: status(PHONE, phone_key, "GET", "/api/files?" + q(device=pc_id)) == 200)
    time.sleep(3)
    shot("5-allowed")
    url = f"http://localhost:8080/api/file?{q(path='Papers/report.pdf', device=pc_id)}"
    shell(f"am start-foreground-service -n {PKG}/.ShareService -a download -d '{url}'")
    want = digest(report)
    until("the phone saves a 25 MB file intact", lambda: want in shell("sha256sum /sdcard/Download/Driftdrop/report.pdf", check=False), 60)

    # The owner changes their mind.
    call(PHONE, phone_key, "PUT", f"/api/access/{pc_id}", {"state": "blocked"})
    got = status(PC, PC_KEY, "GET", "/api/files?" + q(**there))
    assert got == 403, f"answer {got} after Block"
    print("ok: Block takes effect at once")

    # Sharing goes on with the app closed, and comes back if the program dies.
    call(PHONE, phone_key, "PUT", f"/api/access/{pc_id}", {"state": "allowed"})
    shell("input keyevent KEYCODE_HOME")
    shell("am kill " + PKG)
    assert status(PC, PC_KEY, "GET", "/api/files?" + q(**there)) == 200
    print("ok: still shared with the app in the background")
    shell("pkill -f libdriftdrop.so")
    until("sharing restarts and remembers Allow", lambda: status(PC, PC_KEY, "GET", "/api/files?" + q(**there)) == 200, 60)
    assert re.search(r"cloudflared version", shell(f"$(dirname $(pm path {PKG} | cut -d: -f2))/lib/x86_64/libcloudflared.so --version")), "cloudflared does not run"
    print("ok: the bundled cloudflared runs")

    shell(f"am start -W -n {PKG}/.MainActivity")
    tap("Stop sharing")
    until("Stop sharing stops it", lambda: not shell("pidof libdriftdrop.so", check=False))
    print("ALL PASSED")
finally:
    pc.terminate()
