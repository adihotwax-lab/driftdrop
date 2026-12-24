<p align="center"><img src="web/icon-192.png" width="96" alt=""></p>
<h1 align="center">Driftdrop</h1>
<p align="center">Share files between phones, tablets and laptops without internet.</p>

![The Driftdrop page on a laptop, with a file list and a QR code for connecting other devices](docs/laptop.png)

Run Driftdrop on a computer and its photos, videos and documents show up for the devices around it, like a cloud drive that never leaves the room. Other computers with Driftdrop find each other. Android phones do the same with the Android app, with no computer needed. Any other phone or tablet joins by scanning a code, and shares files from its browser.

Nobody can open anything until its owner taps **Allow**.

## What it does

- **Works with no internet.** The devices only need to be on the same Wi-Fi or hotspot.
- **Nothing to upload.** Files stay where they are. Others open photos, videos, music and PDFs directly, or download them.
- **Every device can share at once.** Each owner is asked once per device, gets a notification when something is opened, and can change the answer at any time.
- **Works across systems.** The app runs on Windows, macOS, Linux and Android. Any device with a current browser can join, including iPhone and iPad.
- **Can be reached from anywhere, if you want.** Turn on the internet link and share its address and password.

## Start sharing

1. Download Driftdrop from [Releases](../../releases/latest), or [build it yourself](#build-it-yourself).

   | System | Download |
   | --- | --- |
   | Windows | `driftdrop-windows-setup.exe` installs it. `driftdrop-windows-amd64.exe` runs without installing. |
   | macOS | `driftdrop-macos.zip`. Unpack it and move Driftdrop to Applications. |
   | Android | `driftdrop-android.apk`. See [On an Android phone](#on-an-android-phone). |
   | Linux | `driftdrop-linux-amd64` or `driftdrop-linux-arm64`. Run `chmod +x` on it first. |

2. Open it. Driftdrop keeps running as an icon in the tray or menu bar. Click it to open the window, to start Driftdrop with your computer, or to quit.
3. Your page opens with a QR code. Scan it with a phone or tablet. Other computers running Driftdrop appear in the list of devices by themselves.
4. When a device asks to see your files, choose **Allow** or **Don't allow**.

Driftdrop offers your Pictures, Videos (Movies on a Mac), Documents, Downloads and Desktop folders, plus a `Driftdrop` folder in your home folder where others can send you files. Open your own device in the list to stop sharing any of them, or choose **Share from this device** to add a folder or a single file.

To share one folder and nothing else:

```sh
driftdrop ~/Pictures/Trip
```

The downloads are not signed, so Windows and macOS may warn you the first time. If the firewall asks, allow Driftdrop on private networks, or other devices won't be able to connect.

## On an Android phone

Open `driftdrop-android.apk` on the phone. Android asks you to allow installs from the app you opened it with. It needs Android 8 or newer.

The app asks for access to your files once, then offers the camera folder, pictures, videos, music, documents, downloads, WhatsApp media and any memory card. As on a computer, nobody sees them until you tap **Allow**, which you can do from the notification. Sharing continues while the app is closed and starts again after the phone restarts. **Stop sharing** ends it.

What you download from other devices lands in `Download/Driftdrop`. The internet link works without installing anything else.

## No Wi-Fi around?

In the Android app, tap **No Wi-Fi? Use a hotspot**, then scan the code it shows with the other device. Otherwise:

Turn on a hotspot on a phone or a computer and join it from the other devices. The hotspot does not need mobile data. Then scan the code as usual; it updates when your computer changes networks.

Browsers cannot send files over Bluetooth or AirDrop, so the devices do need one of these two kinds of network.

## Reach your files over the internet

1. On a computer, install [cloudflared](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/downloads/) first. No account is needed. The Android app already includes it.
2. Choose **Turn on internet link** on your page, or start with `driftdrop --internet`.
3. Send someone the `https://….trycloudflare.com` address and the password.

The link works while Driftdrop is running and changes each time you turn it on. It uses a Cloudflare Quick Tunnel, which Cloudflare offers for testing, with no promise of uptime. Traffic passes through Cloudflare's servers.

Devices that come in this way still need your **Allow**. To let in anyone who has the password, for example while you are away, tick **Let anyone with the password in without asking me**. Other apps can then use the address and password too. The user name can be anything:

```sh
curl -u me:PASSWORD "https://ADDRESS/api/files"
curl -u me:PASSWORD -OJ "https://ADDRESS/api/file?path=Pictures/photo.jpg"
```

## Options

| Option | What it does |
| --- | --- |
| `--password` | Sets the password, at least 8 characters. Without it, you get a random one that stays the same. You can also set `DRIFTDROP_PASSWORD`. |
| `--new-password` | Makes a new random password, which signs every browser out. |
| `--no-ask` | Lets anyone with the password see this computer's files without asking. |
| `--read-only` | Others can't send files to the `Driftdrop` folder. |
| `--allow-delete` | Lets allowed devices delete files in the `Driftdrop` folder. Off by default. Folders shared in place can never be changed. |
| `--share "Name=/path"` | Offers this folder instead of the usual ones. Can be repeated. |
| `--data-dir` | Keeps settings, permissions and this device's key here. |
| `--internet` | Turns on the internet link at the start. |
| `--port` | Uses this port instead of 8080. |
| `--name` | Sets the name other devices see. |
| `--no-open` | Does not open the browser. |

Options go before the folder.

## Security

- **The owner decides.** Your files open only for devices you allowed. An answer covers everything you share, now and later, until you change it.
- **Between two Driftdrop apps, everything is encrypted.** Each install has its own key, and permission belongs to that key, not to a name or address. The prompt shows a 6-digit code; check that the other device shows the same one.
- **In a browser on the local network, the connection is not encrypted**, because browsers do not accept secure certificates for local addresses without extra setup. On public Wi-Fi, use your own hotspot instead. The internet link is encrypted with HTTPS up to and from Cloudflare.
- The QR code contains the password. Anyone who scans it can join and ask for access. After 10 wrong passwords, a device has to wait five minutes.
- Devices can't leave the shared folders. Hidden files, such as `.env`, are never shown.

## What a phone's browser can't do

- Share a whole photo library by itself. You pick the photos, files or, in some browsers, a folder.
- Keep sharing in the background. Others can open the files only while the page is open and the screen is on.

The Android app does both. There is no iPhone or iPad app yet, and Apple would limit it: an iOS app can share the photo library and files you pick, but not while it is closed.

## Build it yourself

You need [Go](https://go.dev/dl/) 1.25 or newer.

```sh
git clone https://github.com/adihotwax-lab/driftdrop
cd driftdrop
go build -tags desktop .   # leave out "-tags desktop" for a plain command-line program
go test ./...
```

`packaging/build.sh` makes the downloads.

The Android app is in [`android`](android). It runs the same Go program and shows the same page. With the Android SDK, NDK and Gradle 8.14:

```sh
ANDROID_NDK_HOME=/path/to/ndk android/build-native.sh
gradle -p android assembleDebug
```

[`docs/device-protocol.md`](docs/device-protocol.md) describes how devices find and talk to each other. The web page is plain HTML, CSS and JavaScript in [`web`](web), built into the program. There is no separate front-end build.

To publish a release, create one on the [Releases](../../releases/new) page with a new tag such as `v0.1.0`, or push the tag. GitHub Actions then builds every download and attaches it.
