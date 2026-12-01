<p align="center">
  <img src="web/icons/icon-192.png" width="96" height="96" alt="Argus logo: a pixel-art dog">
</p>

# Argus

Named after the watchman of Greek myth, and after the dog who waited twenty years for Odysseus.

A small, private, ad-free web app for watching and recording IP cameras. One Go program serves one web page, keeps
the cameras' passwords to itself, and can be reached from outside the local network only through
[Tailscale](https://tailscale.com). The hub it runs on can be any always-on Linux machine; a spare Android phone
under Termux is one tested option.

## What it does

- **Live view** of any camera that speaks RTSP, with sound, on a phone, a tablet or a TV driven by a remote.
- **Finds cameras by hardware address** through ONVIF, so a camera that gets a new address from the router is followed;
  a camera that stops hearing the network-wide search is still found at its last address, and the camera login only
  goes to devices the neighbour table shows as one of the cameras.
- **Cameras are added in the app.** An admin lets the hub look for cameras on the home network, or types an
  address; the camera is tested (it answers, it accepts the sign-in, both video streams are there) before it is
  saved. Cameras can be given a new address or removed the same way, without a restart.
- **Moves cameras** that support ONVIF pan and tilt (admins only; can be switched off).
- **Records** in one-minute segments, always or only on motion, in a loop: each camera gets an equal share of the
  space set for recordings and its oldest recordings are deleted when its share is full.
- **Uploads motion clips** to any S3-compatible storage.
- **Alerts** when a camera goes offline or comes back (one alert for all cameras behind a router whose Wi-Fi is down),
  and on motion, through the log, [ntfy](https://ntfy.sh) or a webhook.
- **Devices and roles:** a new device sees nothing until an admin approves it. Viewers can watch; only admins can
  change anything.

## How it is built

- A Go server with no cgo. It starts [go2rtc](https://github.com/AlexxIT/go2rtc) as a private helper on a unix socket;
  the video engine has no network listener of its own.
- A page made of native web components, with no packages and a strict Content-Security-Policy.
- Remote access through Tailscale's `tsnet`, so the app is its own device on the network and needs no open ports.
  The HTTPS certificate for the app's Tailscale name is fetched at start-up, before any device connects.
- Camera passwords are sent only when the machine can prove it is on the home network, and never appear in logs.

More detail is in `docs/ARCHITECTURE.md`, `docs/API.md` (every endpoint) and `docs/FRONTEND.md`.

## Layout

```
cmd/argus/         entry point: reads the -env flag and starts the app
cmd/argus-door/    entry point of the spare way in, a separate small program (see "The spare way in")
internal/app         starts everything in the right order and stops it cleanly
internal/access      the list of approved devices and their approval codes
internal/alerts      which events become alerts, and the log, ntfy and webhook senders
internal/aside       keeps a damaged state file aside (the newest three) instead of losing it
internal/camadmin    adds, re-addresses and removes cameras while the app runs
internal/camcheck    tests a camera before it is saved: reach, sign-in, video
internal/cameras     follows cameras to their current address, notices when one goes quiet
internal/certroots   uses Termux's list of trusted certificate authorities when Android's own is too old
internal/cloud       the S3-compatible uploader and the upload queue for motion clips
internal/cloudcmd    the "cloud" commands: test, keygen, keynumber, lock, unlock
internal/config      reads the settings file
internal/devicecmd   the "devices" command: list, set-role, forget
internal/disk        free space on the state folder's drive
internal/dnsfix      name lookups on systems that have no /etc/resolv.conf
internal/door        the spare way in: its settings, its Tailscale device, and passing connections to SSH
internal/engine      runs go2rtc on a private socket and keeps track of the running copy
internal/events      the event list (motion, offline, online, router, disk, recording problems, camera list changes)
internal/fmp4        reads frame sizes out of the engine's fragmented MP4 stream
internal/listen      where the local page listens: loopback port, private socket, or off
internal/lockbox     locks (encrypts) a clip with the owner's public key before upload, and unlocks it again
internal/logfile     the size-limited log file
internal/maintenance the SSH maintenance door for admin devices over Tailscale
internal/motion      guesses movement from frame sizes
internal/netguard    checks this machine is on the home network before camera passwords are used, and which addresses a camera may have
internal/onvif       finds cameras and talks to their control service
internal/recorder    recording segments, motion watching, keeping and deleting old recordings
internal/roster      the camera list, saved in the state folder
internal/rtsp        asks a camera to describe a video stream, for the camera test
internal/server      the web page, the camera and device API, the video proxy, roles
internal/settings    the Alerts and Recording choices, saved in the state folder
internal/streams     each camera's stream names and video sources
internal/tailnet     joins the Tailscale network
web/                 the page itself, built into the program
tests/               all tests, laid out like the source
docs/                ARCHITECTURE.md, API.md, FRONTEND.md
scripts/             smoke-local.sh: start the test server, print the camera list, stop it
                     build-engine.sh: build the video engine with the fix in patches/
patches/             the one-line fix for go2rtc v1.9.15
```

## Build and test

Everything is built with `CGO_ENABLED=0`; the Makefile sets it.

```
make build        # bin/argus
make test         # all Go tests
make web-test     # the page's tests (node --test tests/web/, no packages)
make vet          # go vet for this machine
make vet-phone    # go vet for linux/arm64
make fmt-check    # fails if any file needs gofmt
make phone-build  # compile check for linux/arm64
make door         # bin/argus-door, the spare way in
make door-phone   # compile check of argus-door for linux/arm64
make check        # all of the above, in one go
```

The test that swaps the video engine needs go2rtc installed (on the PATH or in `~/go/bin`) and is skipped otherwise.

### The video engine

Use go2rtc v1.9.15 built with the small fix in `patches/`. The unchanged v1.9.15 can crash when a recording request
ends, because it may still write to a connection it has already finished; with recording on, that happened several
times an hour on a slow hub. Once the engine's source is in Go's module cache
(`go mod download github.com/AlexxIT/go2rtc@v1.9.15`):

```
scripts/build-engine.sh bin/go2rtc                           # for this machine
scripts/build-engine.sh bin/go2rtc-linux-arm64 linux arm64   # for a Linux arm64 hub
```

Point `GO2RTC_BIN` in the settings file at the result.

## Run locally

1. Copy `.env.example` to `.env.local`, fill it in, **change `PTZ_ENABLED=true` to `PTZ_ENABLED=false`**, and run
   `chmod 600 .env.local`. The test server must never move a real camera. The app refuses a settings file that other
   users can read.
2. `make run-local`, then open the address it prints (for example `http://127.0.0.1:8085`). It refuses to start
   unless `.env.local` has `PTZ_ENABLED=false`.

The page opened on this computer is the admin console. Other devices reach the app only through Tailscale and start
as "waiting for approval" until an admin lets them in.

Set `PTZ_ENABLED=false` to switch moving the cameras off: the arrows disappear and the app never asks a camera to move.

### Cameras

Cameras are added in the app, by an admin, under Settings, Cameras: "Look for cameras" lets the hub search the home
network, or the address can be typed. The camera is checked before it is saved: it answers, it accepts the sign-in
(`CAMERA_USERNAME` and `CAMERA_PASSWORD`, shared by all cameras and still set in the settings file), and both video
streams are there. A camera can be given another address or removed in the same place; removing a camera deletes
its recordings. Up to 16 cameras. The hub must be at home to add or check a camera, and only addresses on the home
network are accepted.

The list is kept in `cameras.json` in the state folder. The `CAMERA_n_*` block in the settings file is optional: the
cameras listed there are copied into the app's list the first time the app starts, and those lines are never read
again (the log says so once per start while they are still there). With no such lines the app starts with no
cameras and invites the admin to add the first one.

`APP_LISTEN` can also be `unix:/path/to.sock` or `off`. The socket's folder must be yours alone (`chmod 700`).
Reach the socket with `curl --unix-socket /path/to.sock -H 'Host: 127.0.0.1:8080' http://127.0.0.1:8080/api/me`;
anything that changes something also needs `-H 'Origin: http://127.0.0.1:8080'`, for example
`curl --unix-socket /path/to.sock -H 'Host: 127.0.0.1:8080' -H 'Origin: http://127.0.0.1:8080' -X POST -d '{"role":"viewer"}' http://127.0.0.1:8080/api/devices/ID/role`.
Set `LOG_FILE` to keep the log in a file that never grows past `LOG_MAX_MB` megabytes.

Alerts go to the app log unless `ALERT_SENDER` and the matching `ALERT_NTFY_*` or `ALERT_WEBHOOK_URL` keys are set.
Keep the local test server on the log sender so nothing is sent anywhere.

With remote access on (`TAILSCALE_HOSTNAME` set) the app refuses to start unless `HOME_GATEWAY_IP` and
`HOME_GATEWAY_MAC` name the home router, because without them it cannot tell whether it is at home before it uses the
camera password. To run without that check on purpose, set `HOME_NETWORK_CHECK=off` and leave `HOME_GATEWAY_MAC`
empty. With remote access off (the local test server) nothing changes: an empty `HOME_GATEWAY_MAC` only logs a warning.

## Recording and cloud upload

Recording is off until it is switched on from the settings (`PUT /api/settings`, `recording.mode` `always` or
`motion`, and each camera's `recording` switch). Segments of about one minute go to
`<state folder>/recordings/<camera>/<local day>/<first frame in UTC, ms>-<length in ms>ms.mp4`, for example
`cam1/2026-11-30/20261130T040000.250Z-58750ms.mp4`; each is a complete MP4 that plays on its own. Consecutive
segments overlap by about 1 to 3 seconds on every camera, so the camera connection stays open from one segment to the
next; the API's `skip` says how much to skip. A file that goes missing from the drive is dropped from the list and the
space figures when it is next opened, or within 10 minutes. Switching recording off keeps what was recorded up to that moment. Recording is a loop:
`recording.capGB` (default `RECORD_MAX_GB`, else 20) is split equally between the cameras, and when a camera's share is
full its own oldest files are deleted; there is no time limit. `GET /api/recordings/status` tells an admin per camera how long
its share holds at its recent rate (`holdsSeconds`); a viewer is never given the space or retention figures. A change of `capGB` above what the drive can hold is refused with
the largest value allowed. Motion alerts are off for every camera until switched on; motion is guessed from frame
sizes, not from the picture. Motion clips are uploaded
only when cloud storage is set up. To check cloud storage settings once they are filled in:
`./bin/argus -env .env cloud test` (uploads and deletes a tiny file).

Every clip is locked (encrypted) on the hub before it is uploaded, so the storage company cannot watch it. The hub
holds only a locking key; the unlocking key stays with the owner. Set it up once, on your own computer, not on the hub:

```
./bin/argus cloud keygen -out argus-unlocking-key.txt
```

It writes the unlocking key (one line, a file only you can read; it never replaces an existing file) and prints a
`CLOUD_ENCRYPT_PUBLIC_KEY=...` line and the key number of the pair, for example `3F9A-0C21-77BE-45D0`. Paste the line
into the hub's settings file. The locking key cannot open clips, but keep it private all the same: anyone who has it
could make clips that look as if they came from your cameras. Copy the unlocking key into your password manager,
with its key number beside it. If the unlocking key is lost, the uploaded clips can never be opened again; whoever
has it can open them all.

Before you trust the pair with footage, try it once, still on your own computer and before you delete the key file.
Lock any small file with the line you pasted into the hub, then unlock it with the key you kept:

```
echo "trial" > trial.txt
./bin/argus cloud lock -to 'CLOUD_ENCRYPT_PUBLIC_KEY=argus-lock-v1:...' trial.txt
./bin/argus cloud unlock -key argus-unlocking-key.txt -out trial-unlocked.txt trial.txt.enc
```

If the last command answers `Unlocked trial.txt.enc into trial-unlocked.txt`, the two keys belong together; a key of
another pair is refused, and the refusal names both key numbers. Then delete the key file and the trial files. Later, to check the hub itself:
its log line at start and `./bin/argus -env .env cloud test` both show the key number the hub locks with, and
`./bin/argus cloud keynumber -key argus-unlocking-key.txt` shows the number of an unlocking key without unlocking
anything. The two numbers must be the same; if they are not, the hub is locking clips that your key cannot open.

Locked clips are stored under their usual name plus `.enc`. To watch one, download it and run:

```
./bin/argus cloud unlock -key argus-unlocking-key.txt 20261130T040000.250Z-58750ms.mp4.enc
```

The key file must be readable by you alone (`chmod 600`). Without `-key` the unlocking key is piped in on standard
input (`your-password-manager-command | ./bin/argus cloud unlock FILE.enc`); it is never taken from the command line
and never typed or pasted at the keyboard, where it would stay on the screen. The clip is written beside the locked
file, under the name the hub locked it under (the last part of it, never its folders), and the whole name with camera
and day is printed; `-out FILE` chooses another place. A locked file that is not called what it was locked as is
refused, because that is how a clip swapped or relabelled in the storage shows; if you renamed or moved the file
yourself, add `-renamed`. When the file sits in a plain download folder only the file name can be compared, and the
command says so. An existing file is never replaced. A locked file that was changed, cut short or locked with another
key is refused and nothing is kept; while a clip is being unlocked it is called `<name>.part`, which is never a whole
clip, and a `.part` file left by a run that was stopped is cleared by the next run. None of `keygen`, `keynumber`,
`lock` and `unlock` needs a settings file. With cloud storage set up and no `CLOUD_ENCRYPT_PUBLIC_KEY`, the app refuses
to start; `CLOUD_ENCRYPT=off` uploads clips unlocked on purpose. The names and sizes of the uploaded files are not
hidden, and clips uploaded before the key was set stay as they were.

## Managing devices without the page

For recovery, for example when no admin device can open the page:

```
./bin/argus -env .env devices list
./bin/argus -env .env devices set-role DEVICE-ID admin     # or viewer, pending, blocked
./bin/argus -env .env devices forget DEVICE-ID
```

It only reads the settings file and the device list, so it works without the cameras or the network, and it is safe
to use while the app is running: the app picks up the change within a second and restarts live video.

Admins have an order. An admin device may make a viewer, block or forget another admin only if that one became an
admin after it did; an admin from before this was recorded counts as the earliest, and two such admins cannot change
each other. So a relative who is made an admin cannot lock the owner's phone out. The two ways around the order are
this command and the page opened on the hub itself (the local page, `APP_LISTEN`, with `LOCAL_ROLE` left as admin):
both may change any device. Use them to lower or remove an early admin, or when a device was lost.

## The spare way in (argus-door)

`argus-door` is a second, very small program for the machine the app runs on. It joins Tailscale as a device of its
own and does one thing: it passes connections that arrive on one port of its own Tailscale name to the SSH server on
the same machine. It is there for the day the app itself will not start, or the only admin device has been replaced,
and the app's own maintenance door is therefore out of reach. It shares nothing with the running app: its own
program file, settings file, state folder and Tailscale name. It has no page and opens no port on the machine or the
home network.

Who gets through: only a person's own device signed in to Tailscale with one of the names in `DOOR_ALLOWED_LOGINS`.
Every device signed in with such a name gets through, so the SSH server's own key check stays the real lock; the
helper never looks inside a connection. Everyone else is closed at once with one line in the log (at most one a
minute per device). At most 2 connections at a time, each closed after 15 minutes with nothing passing.

Settings (`door.env.example` lists them with made-up values):

| Setting | Meaning |
|---|---|
| `DOOR_TAILSCALE_HOSTNAME` | The helper's own Tailscale name. Required; different from the app's. |
| `DOOR_STATE_DIR` | Its own folder for its Tailscale keys, a full path. Required; refused if it is the app's state folder or inside it. |
| `DOOR_ALLOWED_LOGINS` | Tailscale sign-in names, comma-separated, written out in full. Required; no wildcards. |
| `DOOR_PORT` | Port on the helper's Tailscale name. Default 2222. |
| `DOOR_TARGET` | The SSH server, an address on this machine with a port. Default `127.0.0.1:8022`. |
| `DOOR_LOG_FILE`, `DOOR_LOG_MAX_MB` | Optional log file (full path) and its size limit in megabytes (default 5). |
| `DOOR_DNS_SERVERS` | Optional name-lookup servers for systems with no `/etc/resolv.conf`. Default `1.1.1.1,8.8.8.8`. |

To run it:

1. Copy `door.env.example` to `.env.door`, fill it in and run `chmod 600 .env.door`. The helper refuses a settings
   file that other users can read, and one that holds any setting it does not know.
2. `make door`, then `./bin/argus-door -env .env.door`. For an Android phone, build with
   `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags timetzdata -o bin/argus-door-linux-arm64 ./cmd/argus-door`.
3. The first start prints a Tailscale sign-in link. Open it on a device where you are signed in and approve the new
   device. In the Tailscale admin console, switch off key expiry for it, or it drops off the network when its key
   runs out.
4. From an allowed device: `ssh -p 2222 USER@NAME`, where NAME is the name the helper prints when it opens.

It has been tested with stand-ins for Tailscale and the SSH server only; it has not been run on a real Tailscale
network yet.

## Secrets

Camera passwords and storage keys live only in `.env` files, which are never committed. `.env.example` lists every
setting with placeholder values.

## License

[MIT](LICENSE) © 2026 sniperline047.
