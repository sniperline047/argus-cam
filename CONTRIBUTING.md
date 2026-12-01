# Contributing to Argus

Argus looks after people's homes, so changes are kept small, tested and written in plain words. This page says
what a change needs before it can go in, and where things live.

## What a change needs

- It passes `make check`.
- It comes with tests, in the place where tests live.
- It adds no dependency.
- It keeps the two sets of rules further down: the rules of the house, and the rules that keep strangers out.

## Run the checks

With [Go](https://go.dev/dl/) 1.27 or newer and [Node](https://nodejs.org/) 22 installed, one command runs
everything the automated check runs:

```bash
make check
```

Or one at a time:

```bash
make fmt-check    # fails if any file needs gofmt
make vet          # go vet for this machine
make vet-phone    # go vet for linux/arm64
make test         # all Go tests
make web-test     # the page's tests (node --test tests/web/, no packages)
make build        # bin/argus
make phone-build  # compile check for linux/arm64
make door         # bin/argus-door, the spare way in
make door-phone   # compile check of argus-door for linux/arm64
```

Everything is built with `CGO_ENABLED=0`; the Makefile sets it. The test that swaps the video engine needs go2rtc
installed (on the PATH or in `~/go/bin`) and is skipped otherwise.

### Tests

- Tests live only under `tests/`, in the same folders as the code: `tests/internal/<package>/<file>_test.go` and
  `tests/web/src/<file>.test.js`. A code file has at most one test file. Go tests are in an external test package
  (`package config_test`), so logic that needs testing must be reachable through an exported function or type.
- Tests never contact real cameras, Tailscale or the internet. Use `httptest`, local sockets, temporary folders and
  stand-ins.
- No new dependencies. The Go code uses the standard library and the modules already in `go.mod`; the page uses no
  packages at all.

Test coverage must stay at 80% or more for the Go code and 84% or more for the page. The automated check measures
both and fails below them:

```bash
go test -count=1 -coverpkg=./internal/...,./cmd/...,./web/... -coverprofile=cover.out ./...
go tool cover -func=cover.out | tail -1
node --test --experimental-test-coverage --test-coverage-include='web/src/**' --test-coverage-lines=84 tests/web/
```

To try a change against real cameras, use the test server from the README's [set-up steps](README.md#set-it-up).
It refuses to start unless `.env.local` says `PTZ_ENABLED=false`, so a test never moves a real camera.

## Where things live

```
cmd/argus/           entry point: reads the -env flag and starts the app
cmd/argus-door/      entry point of the spare way in, a separate small program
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
web/                 the page itself, built into the program: index.html, src/ (native web components), styles/
tests/               all tests, laid out like the source
docs/                the reference pages and the README's diagram
scripts/             smoke-local.sh: start the test server, print the camera list, stop it
                     build-engine.sh: build the video engine with the fix in patches/
patches/             the one-line fix for go2rtc v1.9.15
```

`cmd/` holds only flags and wiring; all logic is in `internal/`, one job per package. How the parts talk to each
other is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), every endpoint is in [docs/API.md](docs/API.md), and the
page is described in [docs/FRONTEND.md](docs/FRONTEND.md).

### The video engine

Argus runs go2rtc v1.9.15 built with the small fix in `patches/`. The unchanged v1.9.15 can crash when a recording
request ends, because it may still write to a connection it has already finished. Once the engine's source is in
Go's module cache (`go mod download github.com/AlexxIT/go2rtc@v1.9.15`):

```bash
scripts/build-engine.sh bin/go2rtc                           # for this machine
scripts/build-engine.sh bin/go2rtc-linux-arm64 linux arm64   # for a Linux arm64 hub
```

## Rules of the house

- **Words.** Log messages and every word on the page are written for someone who is not technical: plain words, no
  jargon, no abbreviations.
- **Comments.** Doc comments above functions, types and constants are welcome. Inside a function, add a comment
  only for a constraint the code cannot show, in one short line.
- **Errors** are wrapped with what was being attempted. No panics outside `main`.
- **The look** is black and white. Yellow is only for things that need attention.

## Rules that keep strangers out

These must never regress. A change that weakens one of them will not go in, whatever else it does.

- Unknown devices are `pending` and see nothing. Roles go `blocked < pending < viewer < admin`. Changing settings
  and managing devices are admin-only. A viewer may read a reduced view of the settings, never the alert sender,
  addresses, tokens or retention. A device cannot change or remove its own role.
- Every request passes the Host allowlist and, for requests that change something and for WebSockets, the Origin
  check.
- The video engine listens only on a private unix socket. Only an explicit list of its paths is passed through.
- Content-Security-Policy stays `'self'`-only. No inline scripts, no external hosts, no `eval`.
- Camera passwords are used only when the home-network check passes, and are scrubbed from every log line.
- Anything that reads or serves files (recordings, clips) must be safe against path traversal and must check the
  role.
- Settings files must be mode 600, or the app refuses to start.

## A worked example: a new alert sender

Most changes touch one package and its test file. This one touches four places, which makes it a good map of
the project: a new place to send alerts, besides the Activity list, ntfy and a webhook. The example is a made-up
pager service.

1. In `internal/config/config.go`, give it a name next to `SenderLog`, `SenderNtfy` and `SenderWebhook`, a field
   in `Alerts` for each setting it needs, and a line in `Alerts.Senders()` so it only counts as set up when it has
   its details. Read the settings where the `ALERT_*` keys are read: an address must start with `https://`
   (`http://` only for this machine or the home network) and must not hold a user name or password. Add the new
   keys to `.env.example` with a comment.

2. In `internal/alerts/senders.go`, write the sender. It is anything with a `Send` method:

   ```go
   // PagerSender posts each alert as plain text to a pager service.
   type PagerSender struct {
   	URL    string
   	Client *http.Client
   }

   // Send posts a to the pager service.
   func (p PagerSender) Send(ctx context.Context, a Alert) error {
   	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, strings.NewReader(a.Title+"\n"+a.Message))
   	if err != nil {
   		return fmt.Errorf("alert to the pager service: %w", err)
   	}
   	return do(client(p.Client), req, "the pager service")
   }
   ```

   Then add it to `Senders` in the same file, under its name, when its settings are filled in. `do` sends the
   request and turns a refusal into a plain error; nothing is contacted until an alert is sent.

3. On the page, give it a name people will understand: one entry in `senderName` in `web/src/store.js`, and its
   label in the "Send alerts to" choice in `web/src/screens/settings-forms.js`.

4. Add tests where the others are: `tests/internal/alerts/senders_test.go`, `tests/internal/config/config_test.go`
   and `tests/web/src/store.test.js`. The existing sender tests check that a token or an address with a secret in
   it never shows up in an error or a log line; a new sender needs the same.

Which events become alerts, quiet hours and the one-alert-for-a-Wi-Fi-outage rule need no changes: they are decided
before a sender is called.

## Sending it in

Fork the repository, make your change on a branch, run `make check`, and open a pull request that says what the
change does and how you tried it. If it changes what people see on the page, say which screens you looked at.
