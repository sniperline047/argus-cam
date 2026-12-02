<p align="center">
  <img src="web/icons/icon-192.png" width="96" height="96" alt="Argus logo: a pixel-art dog">
</p>

# Argus

Named after the watchman of Greek myth, and after the dog who waited twenty years for Odysseus.

[![Checks](https://github.com/sniperline047/argus-cam/actions/workflows/check.yml/badge.svg)](https://github.com/sniperline047/argus-cam/actions/workflows/check.yml)

Argus is one small program for the cameras in your home. It shows them live to your family on a phone, a tablet, a
computer or a TV, records them, and lets nobody else in.

There is no account to create, no ads, and no company in the middle. The video goes from your cameras to a machine
of your own, the hub, and from there only to devices you have approved.

<p align="center">
  <img src="docs/screenshots/live.png" width="24%" alt="The Live screen on a phone: three cameras, each live and recording">
  <img src="docs/screenshots/camera.png" width="24%" alt="One camera on a phone, with its picture quality and recordings">
  <img src="docs/screenshots/add-camera.png" width="24%" alt="Adding a camera: its address, its name, and three checks passed">
  <img src="docs/screenshots/devices.png" width="24%" alt="Devices: a new TV waiting for approval with its 4-digit code, and the approved devices">
</p>

<img src="docs/screenshots/tv.png" alt="The Live screen on a TV, made for a remote: one large picture, two small ones and the latest movement" width="100%">

<sub>These screens show made-up cameras with drawn pictures, not anybody's home.</sub>

## How it fits together

<img src="docs/overview.svg" alt="Cameras at home send video to the hub (a phone, a Raspberry Pi or a PC), which runs Argus and its video engine. Phones, tablets, computers and TVs reach the hub through Tailscale. Motion clips can go to cloud storage, locked first." width="100%">

## What it does

| | |
| --- | --- |
| **Watch** | Every camera live, with sound, on a phone, a tablet, a computer or a TV. |
| **Add cameras** | In the app: let the hub look for them, or type an address. Each one is tested before it is saved. |
| **Keep up** | A camera that gets a new address from the router is followed by its hardware address. |
| **Record** | All the time or only when something moves, in a loop that never fills the drive. |
| **Share** | A new device sees nothing until you approve it. Viewers can watch; only admins can change anything. |
| **Reach it from anywhere** | Through [Tailscale](https://tailscale.com), with no port opened on your router. |
| **Back up to the cloud** | Motion clips are copied to cloud storage of your choice, locked first, so the storage company cannot watch them. |
| **Move** | Pan and tilt, for cameras that can, and only for admins. |

## What it runs on

| | |
| --- | --- |
| **The hub**, which runs Argus | A spare Android phone (under [Termux](https://termux.dev)), a Raspberry Pi, or any Linux machine that stays on |
| **Watching** | An iPhone or Android phone, a tablet, a computer, a smart TV, or a TV stick such as an Amazon Fire TV Stick: anything with a modern browser |
| **Cameras** | Any that speak RTSP. With ONVIF as well, the hub can find them, follow them and move them. |
| **Cloud backup**, optional | Any S3-compatible storage |

Tried so far: an Android phone as the hub, and an iPhone and a desktop browser for watching. The others should
work, and have not been tried yet.

## Set it up

Try it on your own computer first, with a camera or two on the same Wi-Fi. You need [Go](https://go.dev/dl/) 1.27
or newer, and [Git](https://git-scm.com/).

1. **Download and build.**

   ```bash
   git clone https://github.com/sniperline047/argus-cam.git
   cd argus-cam
   make build
   ```

2. **Build the video engine.** Argus uses [go2rtc](https://github.com/AlexxIT/go2rtc) v1.9.15 with
   [a one-line fix](patches/); without the fix it can crash while recording.

   ```bash
   go mod download github.com/AlexxIT/go2rtc@v1.9.15
   scripts/build-engine.sh bin/go2rtc
   ```

3. **Make your settings file.**

   ```bash
   cp .env.example .env.local
   chmod 600 .env.local
   ```

   Open `.env.local` and fill in the cameras' sign-in (`CAMERA_USERNAME`, `CAMERA_PASSWORD`), where they serve
   video (`RTSP_PORT`, `RTSP_PATH_HD`, `RTSP_PATH_SD`; the camera's manual has them), your router
   (`HOME_GATEWAY_IP`, and `HOME_GATEWAY_MAC` from its label) and the full path of the engine you just built
   (`GO2RTC_BIN`). Set `PTZ_ENABLED=false`.

4. **Start it,** and open the address it prints.

   ```bash
   make run-local
   ```

   ```
   argus: on this computer, open http://127.0.0.1:8080
   ```

5. **Add your first camera.** In the page, go to Settings, Cameras, Add camera. Choose "Look for cameras", or type
   the camera's address. Argus checks that the camera answers, accepts the sign-in and has both video streams, and
   only then saves it.

The page you open on the hub itself is the admin console. Every other device has to be let in.

## Move it to a hub

The hub is the machine that stays on at home. A spare Android phone under [Termux](https://termux.dev) is the one
Argus was built on; a Raspberry Pi or any other Linux machine should do.

Build Argus for it, copy the program, the engine and your settings file over, and give the hub a name on Tailscale
with `TAILSCALE_HOSTNAME`. The first start prints a sign-in link: open it, approve the new device, and the hub is
at an address like `https://argus.example.ts.net` for every device on your Tailscale network. A free Tailscale account is
enough.

[Running Argus on a hub](docs/HUB.md) has every step, a start-up script, and what it took on an Android phone.

## Living with it

- **Watching.** Live shows every camera. Tap one to see it alone, choose the small or the sharp picture, and turn
  the sound on. A device that cannot play the sharp picture keeps the small one and says so.
- **On a TV.** In the TV's browser, or the browser of a stick such as an Amazon Fire TV Stick, open the page once
  with `?tv=1` at the end of the address. That layout is made for a remote's arrows and OK button.
- **Recording.** Off until you switch it on, under Settings, Recording. You choose how much space recordings may
  use; each camera gets an equal share, and its oldest recordings make room for new ones.
- **Family.** A new device shows a 4-digit code and waits. Check the code with the person, then approve the device
  under Settings, Devices, as a viewer or an admin.
- **Alerts.** Movement, and a camera going offline or coming back, show in Activity. They can also be sent to
  [ntfy](https://ntfy.sh) or a webhook.
- **Cloud backup.** Optional. Motion clips are copied to any S3-compatible storage, locked on the hub first. Only
  you hold the key that opens them, so the storage company cannot watch your home. See
  [Recording and cloud backup](docs/RECORDING.md).

## When it says no

Argus refuses rather than guesses. These are the refusals you are most likely to meet, in its own words.

| It says | What to do |
| --- | --- |
| `settings file ... is readable by other users` | Run the `chmod 600` it suggests. The file holds the camera password. |
| `refusing to start: .env.local must say PTZ_ENABLED=false` | Set it. The test server never moves a real camera. |
| `go2rtc was not found; set GO2RTC_BIN in the settings file` | Point `GO2RTC_BIN` at the engine from step 2. |
| `that address is not on the home network` | A camera's address starts like the hub's own. Check you typed the camera's, not the router's. |
| `Argus is away from home, so it cannot reach the cameras` | The hub is not on the home network it was set up for, so it will not use the camera password. |
| `remote access is on ... but HOME_GATEWAY_MAC is empty` | Fill in the router's hardware address, so the hub can tell it is at home. |
| `this Tailscale network has no HTTPS names yet` | Turn on MagicDNS and HTTPS Certificates in the Tailscale admin console. |

## Without the page

The page does almost everything. A few things are done at the command line, for setting up and for the day the
page is out of reach:

```
./bin/argus -env FILE                              start the app
./bin/argus -env FILE devices list                 list the devices and their roles
./bin/argus -env FILE devices set-role ID admin    change a role: admin, viewer, pending or blocked
./bin/argus -env FILE devices forget ID            forget a device
./bin/argus -env FILE cloud test                   check the cloud storage settings with a tiny file
./bin/argus cloud keygen -out FILE                 make the keys that lock and unlock cloud clips
./bin/argus cloud unlock -key FILE CLIP.enc        unlock a downloaded clip
./bin/argus-door -env FILE                         start the spare way in
```

Everything else is one settings file. `.env.example` lists every setting with a comment above it, and the file
with your camera password in it is never committed.

## How it keeps strangers out

- The only way in from outside the house is Tailscale. Argus opens no port on your router.
- A device nobody approved sees nothing, not even the camera names.
- Camera passwords are used only when the hub can tell it is on the home network, and never appear in a log.
- The video engine has no network listener of its own; Argus talks to it over a private socket.
- Clips are locked on the hub before they are uploaded. The unlocking key never goes near the hub.

> [!CAUTION]
> Argus is a personal project and has not been audited. Keep it behind Tailscale: never forward a port to it or put
> it on the open internet. It cannot protect a hub that somebody else can sign in to.

Found a security problem? Please report it privately with
[Report a vulnerability](https://github.com/sniperline047/argus-cam/security/advisories/new) on this repository's
Security tab, and not in a public issue.

## More to read

- [Running Argus on a hub](docs/HUB.md): building for the hub, the first admin, keeping it running, Android notes
- [Recording and cloud backup](docs/RECORDING.md): where recordings go, how much is kept, locking and unlocking clips
- [The spare way in](docs/SPARE_WAY_IN.md): a second small program for the day the app won't start
- [Architecture](docs/ARCHITECTURE.md), [API](docs/API.md) and [the page](docs/FRONTEND.md): how it is built, and
  what has and hasn't been tried
- [Contributing](CONTRIBUTING.md) and the [changelog](CHANGELOG.md)

## Licence

[MIT](LICENSE) © 2026 sniperline047. Argus has no connection to any camera maker, to Tailscale or to go2rtc.
