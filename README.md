<p align="center"><img src="web/icon-192.png" width="96" alt=""></p>
<h1 align="center">Driftdrop</h1>
<p align="center">Share files between phones, tablets and laptops without internet.</p>

![The Driftdrop page on a laptop, with a file list and a QR code for connecting other devices](docs/laptop.png)

Run Driftdrop on one computer. Every other device, whatever its system, scans a QR code and opens the shared folder in its browser. Files go straight between the devices, in both directions, with nothing to install on the phone or tablet.

## What it does

- **Works with no internet.** The devices only need to be on the same Wi-Fi or hotspot.
- **Works across systems.** The app runs on Windows, macOS and Linux. Any device with a current browser can connect, including iPhone, iPad and Android.
- **Survives bad connections.** Files are sent in pieces, so an interrupted upload continues where it stopped.
- **Can be reached from anywhere, if you want.** Turn on the internet link and share its address and password.
- **Never overwrites a file.** A second `photo.jpg` becomes `photo (1).jpg`.

## Start sharing

1. Download the file for your computer from [Releases](../../releases/latest), or [build it yourself](#build-it-yourself).
2. Run it. On macOS and Linux, make it executable first:

   ```sh
   chmod +x driftdrop-macos-arm64
   ./driftdrop-macos-arm64
   ```

3. Your browser opens with a QR code. Scan it with the other device's camera, or type the address and password shown there.

Driftdrop shares a folder named `Driftdrop` in your home folder. To share a different one:

```sh
driftdrop ~/Pictures/Trip
```

The downloads are not signed, so Windows and macOS may warn you the first time. If the firewall asks, allow Driftdrop on private networks, or other devices won't be able to connect.

## No Wi-Fi around?

Turn on a hotspot on a phone or a computer and join it from the other devices. The hotspot does not need mobile data. Then scan the code as usual; it updates when your computer changes networks.

Browsers cannot send files over Bluetooth or AirDrop, so the devices do need one of these two kinds of network.

## Reach your files over the internet

1. Install [cloudflared](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/downloads/) on the sharing computer. No account is needed.
2. Choose **Turn on internet link** on your page, or start with `driftdrop --internet`.
3. Send someone the `https://….trycloudflare.com` address and the password.

The link works while Driftdrop is running and changes each time you turn it on. It uses a Cloudflare Quick Tunnel, which Cloudflare offers for testing, with no promise of uptime. Traffic passes through Cloudflare's servers.

Other apps can use the same address and password. The user name can be anything:

```sh
curl -u me:PASSWORD "https://ADDRESS/api/files"
curl -u me:PASSWORD -OJ "https://ADDRESS/api/file?path=photo.jpg"
```

## Options

| Option | What it does |
| --- | --- |
| `--password` | Sets the password, at least 8 characters. Without it, you get a new random one each time. You can also set `DRIFTDROP_PASSWORD`. |
| `--read-only` | Other devices can download but not add files. |
| `--allow-delete` | Lets every signed-in device delete files. Off by default. |
| `--internet` | Turns on the internet link at the start. |
| `--port` | Uses this port instead of 8080. |
| `--name` | Sets the name other devices see. |
| `--no-open` | Does not open the browser. |

Options go before the folder.

## Security

- Nothing in the folder can be seen without the password. After 10 wrong passwords, a device has to wait five minutes.
- Devices can only reach the shared folder. Hidden files, such as `.env`, are never shown.
- **On local networks the connection is not encrypted**, because browsers do not accept secure certificates for local addresses without extra setup. On public Wi-Fi, use your own hotspot instead. The internet link is encrypted with HTTPS up to and from Cloudflare.
- The QR code contains the password. Anyone who scans it can open the share.

## What it can't do yet

- Phones and tablets can't be the sharing device, so at least one computer is needed. That takes a native mobile app.
- Uploads pause if a phone locks its screen or leaves the page in the background, and continue when you return.

## Build it yourself

You need [Go](https://go.dev/dl/) 1.25 or newer.

```sh
git clone https://github.com/adihotwax-lab/driftdrop
cd driftdrop
go build .
go test ./...
```

The web page is plain HTML, CSS and JavaScript in [`web`](web), built into the program. There is no separate front-end build.

To publish a release, create one on the [Releases](../../releases/new) page with a new tag such as `v0.1.0`, or push the tag. GitHub Actions then builds every download and attaches it.
