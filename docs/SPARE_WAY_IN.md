# The spare way in (argus-door)

`argus-door` is a second, very small program for the machine the app runs on. It joins Tailscale as a device of its
own and does one thing: it passes connections that arrive on one port of its own Tailscale name to the SSH server on
the same machine.

It is there for the day the app itself will not start, or the only admin device has been replaced, and the app's own
maintenance door is therefore out of reach. It is also the way to restart the app from far away, because the
maintenance door goes down with the app. It shares nothing with the running app: its own program file, settings
file, state folder and Tailscale name. It has no page and opens no port on the machine or the home network.

## Who gets through

Only a person's own device signed in to Tailscale with one of the names in `DOOR_ALLOWED_LOGINS`. Every device
signed in with such a name gets through, so the SSH server's own key check stays the real lock; the helper never
looks inside a connection. Everyone else is closed at once with one line in the log (at most one a minute per
device). At most 2 connections at a time, each closed after 15 minutes with nothing passing.

## Settings

`door.env.example` lists them with made-up values.

| Setting | Meaning |
|---|---|
| `DOOR_TAILSCALE_HOSTNAME` | The helper's own Tailscale name. Required; different from the app's. |
| `DOOR_STATE_DIR` | Its own folder for its Tailscale keys, a full path. Required; refused if it is the app's state folder or inside it. |
| `DOOR_ALLOWED_LOGINS` | Tailscale sign-in names, comma-separated, written out in full. Required; no wildcards. |
| `DOOR_PORT` | Port on the helper's Tailscale name. Default 2222. |
| `DOOR_TARGET` | The SSH server, an address on this machine with a port. Default `127.0.0.1:8022`. |
| `DOOR_LOG_FILE`, `DOOR_LOG_MAX_MB` | Optional log file (full path) and its size limit in megabytes (default 5). |
| `DOOR_DNS_SERVERS` | Optional name-lookup servers for systems with no `/etc/resolv.conf`. Default `1.1.1.1,8.8.8.8`. |

## Run it

1. Copy `door.env.example` to `.env.door`, fill it in and run `chmod 600 .env.door`. The helper refuses a settings
   file that other users can read, and one that holds any setting it does not know.
2. `make door`, then `./bin/argus-door -env .env.door`. For an Android phone, build with
   `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags timetzdata -o bin/argus-door-linux-arm64 ./cmd/argus-door`.
3. The first start prints a Tailscale sign-in link. Open it on a device where you are signed in and approve the new
   device. In the Tailscale admin console, switch off key expiry for it, or it drops off the network when its key
   runs out.
4. From an allowed device: `ssh -p 2222 USER@NAME`, where NAME is the name the helper prints when it opens.

## What has been tried

It has been run on a real Tailscale network, on an Android hub: an allowed device reached the SSH server through
it, it came back by itself after the hub was restarted, and it was used to restart the app while the app's own
maintenance door was down. Turning a caller away has been tested with stand-ins for Tailscale only.
