# Running Argus on a hub

The hub is the always-on machine at home that runs Argus. This page takes you from a working copy on your own
computer (the [set-up steps](../README.md#set-it-up)) to a hub your family can reach from anywhere.

What has actually been run: a spare Android phone under [Termux](https://termux.dev) (Linux, arm64), which is the
hub this was built on, and macOS for development. Any always-on Linux machine should do, but only the phone has
been lived with.

## 1. Build for the hub

On your own computer, for a Linux arm64 hub such as a phone or a small board:

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags timetzdata -o bin/argus-linux-arm64 ./cmd/argus
scripts/build-engine.sh bin/go2rtc-linux-arm64 linux arm64
```

`-tags timetzdata` puts the world's time zones inside the program, for systems that have none of their own. A
Raspberry Pi with a 64-bit system takes the same arm64 build. For another kind of hub, change `GOARCH` (for
example `amd64` for an ordinary PC).

Copy both files to a folder on the hub, for example `~/argus/argus` and `~/argus/go2rtc`.

## 2. The settings file

Copy your `.env` next to the program and run `chmod 600 .env`; the app refuses a settings file that other users can
read. On a hub these settings matter:

| Setting | What to put |
|---|---|
| `TAILSCALE_HOSTNAME` | The name the hub gets on your Tailscale network, for example `argus`. Empty means no remote access. |
| `HOME_GATEWAY_IP`, `HOME_GATEWAY_MAC` | Your router's address and hardware address. Required with remote access. |
| `GO2RTC_BIN` | The full path of the video engine you copied. |
| `APP_STATE_DIR` | A folder of the app's own for the camera list, devices, recordings and Tailscale keys. |
| `LOG_FILE`, `LOG_MAX_MB` | A log file that never grows past the limit. |
| `TIME_ZONE` | Your zone, such as `Europe/London`. Needed on Android, which does not tell Termux programs its zone. |
| `LOCAL_ROLE` | `viewer` keeps anyone holding the hub itself from changing settings. |
| `PTZ_ENABLED` | `false` hides the arrows and never moves a camera. |

With remote access on, the app refuses to start unless `HOME_GATEWAY_IP` and `HOME_GATEWAY_MAC` name the home
router, because without them it cannot tell whether it is at home before it uses the camera password. To run
without that check on purpose, set `HOME_NETWORK_CHECK=off` and leave `HOME_GATEWAY_MAC` empty.

## 3. First start

In the Tailscale admin console, turn on MagicDNS and HTTPS Certificates (DNS page). Then start the app:

```
./argus -env .env
```

The first start prints a Tailscale sign-in link. Open it on a device where you are signed in and approve the new
device. In the admin console, switch off key expiry for it, or the hub drops off the network when its key runs out.

When the log says `from your other devices on Tailscale, open https://NAME`, the hub is reachable.

## 4. The first admin

A new device sees nothing until an admin approves it, so somebody has to be first:

- Open the page on the hub itself (the address the log prints). With `LOCAL_ROLE` left as `admin`, that page is the
  admin console.
- Or, on a hub with no screen, open the Tailscale address on your phone, which then waits for approval, and run on
  the hub:

  ```
  ./argus -env .env devices list
  ./argus -env .env devices set-role DEVICE-ID admin
  ```

After that, approve everyone else in the page, under Settings, Devices.

## 5. Keep it running

The tested hub runs the app under a small loop, `run.sh`, in the same folder:

```sh
cd "$HOME/argus" || exit 1
if [ -f run.pid ] && grep -q run.sh "/proc/$(cat run.pid)/cmdline" 2>/dev/null; then
  exit 0
fi
echo $$ > run.pid
while true; do
  if [ -f argus.next ]; then mv argus.next argus && chmod 700 argus; fi
  ./argus -env .env >> runner.log 2>&1
  echo "$(date '+%Y/%m/%d %H:%M:%S') runner: argus stopped (code $?), starting again in 5 seconds" >> runner.log
  sleep 5
done
```

It starts the app again if it ever stops, and it is how updates go in: copy the new program next to the old one as
`argus.next`, then stop the app (`kill` its process), and the loop swaps it in. The loop keeps no copy of the old
program, so make one yourself first.

On an ordinary Linux machine, a systemd service that runs `argus -env /path/.env` with `Restart=always` does the
same job. That has not been tried here.

## Android phone notes

These are what it took on the tested phone:

- Install Termux and Termux:Boot from the same source, and open Termux:Boot once.
- Add `termux-wake-lock` before the loop in `run.sh`, so the phone does not sleep.
- A boot entry starts everything after a restart. `~/.termux/boot/start-argus`:

  ```sh
  #!/data/data/com.termux/files/usr/bin/sh
  pidof sshd >/dev/null || sshd
  cd "$HOME/argus" && exec sh run.sh
  ```

  Android runs it only after the phone has been unlocked once. After that, everything came back by itself in
  about a minute and a half.
- Some phone makers' battery managers stop Termux when the phone runs on battery, whatever the usual "no battery
  restrictions" switches say. Test it: unplug the phone for an hour and see whether the app is still running.
- Android has no `/etc/resolv.conf`; `DNS_SERVERS` sets the name servers (default: the router, then `1.1.1.1`).
- Use `pidof argus` to find the app's process.

## Reaching the hub when something is wrong

- **Maintenance door.** With `MAINTENANCE_SSH=on`, admin devices can reach the hub's SSH server through port
  `MAINTENANCE_SSH_PORT` of the app's Tailscale name. It goes down with the app.
- **Spare way in.** A separate small program for when the app itself is down: see
  [SPARE_WAY_IN.md](SPARE_WAY_IN.md).

## Managing devices without the page

For recovery, for example when no admin device can open the page:

```
./argus -env .env devices list
./argus -env .env devices set-role DEVICE-ID admin     # or viewer, pending, blocked
./argus -env .env devices forget DEVICE-ID
```

It only reads the settings file and the device list, so it works without the cameras or the network, and it is safe
to use while the app is running: the app picks up the change within a second and restarts live video.

Admins have an order. An admin device may make a viewer, block or forget another admin only if that one became an
admin after it did; an admin from before this was recorded counts as the earliest, and two such admins cannot change
each other. So a relative who is made an admin cannot lock the owner's phone out. The two ways around the order are
this command and the page opened on the hub itself (the local page, `APP_LISTEN`, with `LOCAL_ROLE` left as admin):
both may change any device. Use them to lower or remove an early admin, or when a device was lost.

## The local page

`APP_LISTEN` can also be `unix:/path/to.sock` or `off`. The socket's folder must be yours alone (`chmod 700`).
Reach the socket with `curl --unix-socket /path/to.sock -H 'Host: 127.0.0.1:8080' http://127.0.0.1:8080/api/me`;
anything that changes something also needs `-H 'Origin: http://127.0.0.1:8080'`, for example
`curl --unix-socket /path/to.sock -H 'Host: 127.0.0.1:8080' -H 'Origin: http://127.0.0.1:8080' -X POST -d '{"role":"viewer"}' http://127.0.0.1:8080/api/devices/ID/role`.

## Alerts outside the app

Alerts show in the app's Activity list. To also send them somewhere, set `ALERT_SENDER` and the matching
`ALERT_NTFY_*` keys (an [ntfy](https://ntfy.sh) server and topic) or `ALERT_WEBHOOK_URL`. Keep a test server on the
log sender so nothing is sent anywhere.
