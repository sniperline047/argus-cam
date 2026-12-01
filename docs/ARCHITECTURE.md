# How argus fits together

## The pieces

| Package | What it does |
|---|---|
| `cmd/argus` | Reads the `-env` flag and calls `app.Run`, `devicecmd.Run` when the words `devices ...` follow, or `cloudcmd.Run` for `cloud test`, `cloud keygen` and `cloud unlock`. Nothing else. |
| `internal/app` | Loads settings, switches the log to `LOG_FILE` if set, prepares the state folder and takes its lock (`argus.lock`, one running copy per state folder), starts the video engine, the camera tracker, the recorder, the upload queue, the local page and (if `TAILSCALE_HOSTNAME` is set) the Tailscale page and the maintenance door. Stops everything when the process is told to stop or the video engine dies. |
| `internal/listen` | Reads `APP_LISTEN`: a loopback port (1 to 65535), `unix:/path`, or `off`. A socket is only made in a folder owned by the user running the app with no group or other access, is created under a 177 umask so it is mode 600 from the first moment, and is checked to be a socket before use. The accepted names come from `APP_LOCAL_HOSTS`. Refuses `off` without Tailscale, since nothing could reach the app. The listener is opened before any camera is contacted, so a bad setting fails at once. |
| `internal/logfile` | A log file that is moved to `<name>.1` and started fresh when it would pass `LOG_MAX_MB` (emptied instead if the move fails). Mode 600. If the file or its folder disappears it is made again; while it cannot be written at all, lines go to standard error. Everything the app and go2rtc log goes through it, after the password is scrubbed; go2rtc's notes of where in its own source code a line was written (`…/producer.go:170 >`) are removed. |
| `internal/devicecmd` | `argus -env F devices list / set-role ID ROLE / forget ID`, for recovery. Needs only the settings file and the device list. |
| `internal/config` | Reads the `.env` file into a `Config`. Refuses a file other users can read. Refuses remote access (`TAILSCALE_HOSTNAME` set) with an empty `HOME_GATEWAY_MAC` unless `HOME_NETWORK_CHECK=off` says the home-network check is not wanted. `Cloud.UploadCheck` is the app's refusal to start when cloud storage is set up with neither `CLOUD_ENCRYPT_PUBLIC_KEY` nor `CLOUD_ENCRYPT=off`; `Load` itself accepts such a file so `cloud test` still runs. The `CAMERA_n_*` lines are optional: `Load` accepts a file with none, reads the ones there are into `Cameras` only as a starting list for `internal/roster`, and keeps a mistake in them as `CamerasProblem` instead of refusing the file, because after the first start they are not used at all. |
| `internal/roster` | The camera list, `cameras.json` in the state folder (mode 600, written to a temporary file, synced and renamed). On the first start it copies the `CAMERA_n_*` cameras in under the same ids and logs that once; after that the file is the only source and the settings file's lines are only mentioned in one log line per start. Ids are `cam<n>`, never used twice: the file remembers the next number, and a number whose recordings folder still exists is skipped. At most 16 cameras. A file that cannot be read is put aside as `cameras.json.damaged-<time>`; the list is then taken from the settings file again when it lists cameras, else it is empty, and either way a warning is kept for `GET /api/system`. |
| `internal/camcheck` | The test a camera must pass before it is saved, three steps in order: `reach` (a direct ONVIF discovery probe, no sign-in), `signin` (the camera's hardware address over ONVIF, with the sign-in) and `video` (both streams described by `internal/rtsp`). It reports the hardware ID only when this machine's neighbour table and the camera agree on it; for a camera whose hardware ID is already known, the sign-in is sent only when the neighbour table shows that ID at the address, and the camera must then claim it too. Nothing on the camera is changed. |
| `internal/rtsp` | A small RTSP client on the standard library that sends one `DESCRIBE` and reads the video format (H264, H265) from the answer. It signs in only in answer to a Digest (MD5) challenge; a camera that offers only Basic, which would send the password as it is, gets no answer (`ErrUnsafe`). It never follows a redirect, never plays a stream, bounds every wait and reads at most 64 KB of answer. The test does not rely on go2rtc for any of this. |
| `internal/camadmin` | `Manager` adds, re-addresses and removes cameras while the app runs, one change at a time (see "Changing the camera list while the app runs"). It refuses everything but a removal while away from home, checks every address with `netguard.HomeRule`, runs the test, and records the `camera_added`, `camera_changed` and `camera_removed` events. |
| `internal/cameras` | `Tracker` looks for the cameras every two minutes (every 15 seconds while a camera's state is not decided yet): one ONVIF discovery on the whole home network (the announcement is sent twice), then a direct discovery to the last known address of each camera that did not answer, because a camera can stop hearing the network-wide search while it still works. With following on (`HOME_GATEWAY_MAC` and `CAMERA_n_MAC` set), an answer counts as a camera only when this machine's neighbour table shows one of the cameras' hardware addresses at that address; only then is the camera login sent, to ask the camera its hardware address, and a camera claiming anything else is ignored and logged. The ONVIF client refuses redirects, so the login never goes elsewhere. Cameras without a hardware address, and every camera when following is off, are only looked for at their fixed address and no login is sent. When a camera moved it updates the server and restarts video. `Search` runs one search at a time and shares it with callers that ask meanwhile (the "Check again" button). `Presence` reports a camera as quiet after two missed rounds in a row. `Seed` starts the tracker from the events of the last run, so a camera already reported offline is not reported again after a restart. Nothing is sent to any camera unless the home-network check passes. An optional `OnChange` hook hears every camera that goes quiet, comes back or changes address. `Change` replaces the camera list while the app runs (see "Changing the camera list while the app runs"); a search that began under an older list is thrown away, and engine swaps (`Restart` and `Change`) never overlap. |
| `internal/cameras` (status) | Each camera's state (`starting` until the first search, then `live` or `offline`, always the last decided one), when it went offline, when it was last seen and whether its address is known. When every followed camera behind a router (`CAMERA_n_ROUTER`) goes quiet in the same round, the router is tried on TCP 80, 443 and 53 (a refused connection counts as an answer); if nothing answers, one `RouterDown` change replaces the cameras' own, and one `RouterUp` follows when a camera behind it returns. |
| `internal/events` | Append-only JSON lines in `events.jsonl`, mode 600, ids counting up. When the file would pass `EVENTS_MAX_MB`, the oldest half is dropped by rewriting the file atomically. Queries by local day, camera, kind, limit and a `before` id. At start, motion events left open by the last run are closed with `endUnknown`. The kinds `camera_added`, `camera_changed` and `camera_removed` record changes to the camera list; they send no alert. |
| `internal/settings` | `settings.json`: per-camera motion-alert and recording switches, problem switches, quiet hours, recording mode, the space for recordings (`capGB`, refused above what the drive holds) and the alert sender. Defaults when missing, atomic writes, every change validated, unknown fields refused; retired settings (`keepDays`, `routerDown`) are ignored and dropped. `SetCameras` follows the camera list: a new camera gets the default switches, a removed one loses its switches, name and place. |
| `internal/alerts` | `Wanted` applies the rules (motion follows the camera switch and quiet hours; cameras offline and back, alone or grouped behind a router, follow the camera-offline switch and ignore quiet hours). `Describe` gives every event kind a plain title that names the camera first. A `Dispatcher` queues alerts and sends them in the background through the chosen `Notifier` (`log`, `ntfy`, `webhook`) with retries and doubling waits, so the tracker never waits. A full queue drops the alert with a log line. |
| `internal/recorder` | Records each camera whose settings ask for it in one-minute MP4 segments (see "Recording" below), watches for movement (see "Motion"), keeps an index rebuilt from the folder at start, keeps each camera within its equal share of `capGB` by deleting its oldest files (a loop, no time limit), deletes the oldest files of all cameras when the drive itself runs short, and stops only when that cannot make room. One loop per camera, started and stopped by `SetCameras` as the camera list changes; `Hold` finishes the recordings in progress as whole files and keeps new ones from starting while the video engine is swapped; `DeleteCamera` deletes a removed camera's folder through `os.Root` and counts the bytes; `UsedBytes` reads a camera's space from the in-memory index, so the camera list can show it on every poll without touching the drive. |
| `internal/fmp4` | Reads the engine's fragmented MP4 box by box and returns each video frame's size and whether it is a keyframe, without keeping the picture data. Bounded: header boxes of at most 4 MB, at most 1,000 frames per fragment. |
| `internal/motion` | `FrameSize`, the movement guess from frame sizes (see "Motion"). |
| `internal/maintenance` | The maintenance door (see "Maintenance door"). |
| `internal/door` | The spare way in, used only by `cmd/argus-door`, never by the app (see "Spare way in"). |
| `internal/aside` | Puts a damaged state file aside as `<name>.damaged-<time>`, keeping the newest three. |
| `internal/cloud` | An S3-compatible sender (path-style PUT and DELETE) with a Signature Version 4 signer written on the standard library and checked against AWS's published example, and an upload queue kept in `cloud-queue.json` (paths inside the recordings folder only, opened safely there). Only segments with movement are queued, and only when cloud storage is set up; its state (off, waiting, ok, error) is kept in `cloud-status.json`. `NewUploader` builds the sender the settings ask for: with a locking key it is wrapped by `Locking`, which locks each file into a scratch file in the state folder (unlinked as soon as it is created, so it has no name on disk and nothing is left after a crash) and sends that under the name plus `.enc`; a plain sender only with `CLOUD_ENCRYPT=off`; neither is refused. `DropCamera` takes a removed camera's waiting files out of the queue. |
| `internal/lockbox` | Locks a clip with the owner's public key and unlocks it with the private key (see "Locked clips"). Standard library only (`crypto/hpke`). The private key's type prints as "(unlocking key, not shown)" whatever the format verb. |
| `internal/cloudcmd` | `argus -env F cloud test`: uploads and deletes a tiny file to check the storage settings, locked first when a locking key is set. `argus cloud keygen -out FILE` makes a key pair: the private key goes to a new mode-600 file (never over an existing one), the settings line with the public key is printed. `argus cloud unlock [-key FILE] [-out FILE] LOCKED` opens one downloaded clip; the key comes from a file that only its owner can read, or from standard input, never from the command line, and a file that fails any check leaves no output. Keygen and unlock read no settings file. |
| `internal/streams` | Stream names (`cam1_sd`, `cam1_hd`) and the camera addresses go2rtc reads them from. |
| `internal/engine` | Starts go2rtc with every network listener off, talking only on a unix socket in a private folder. Its process number and config path are recorded in `engine.pid`; if the app is killed hard, the next start stops that engine, but only after checking that its command line names go2rtc and a config inside our own `engine/` folder. On Linux and Android the kernel also stops it when the app dies (Pdeathsig). The kernel ties that signal to the thread that started the child, not the process, and a Go thread can end while the app runs; so the engine is started and waited for from one goroutine that holds runtime.LockOSThread for the child's whole life, which keeps that thread alive exactly as long as the engine. `Holder` keeps the current engine and tells `app` if it stops on its own (a planned swap is not a crash). `Keep` writes the running engine's record again after a newer engine that never took over was stopped, since stopping that one removes the record. |
| `internal/server` | All HTTP: the embedded page, `/api/me`, `/api/cameras`, pan and tilt, device management, events, settings, system, recordings and their downloads, the motion check, the routes that add, test, re-address and remove cameras, and a proxy to a short allowlist of go2rtc paths. The camera list it works from is one unchangeable value that `SetCameras` replaces as a whole, so a request always sees one consistent list. One device may have `LiveLimit` live videos open: the number of cameras plus 4, never fewer than 8, worked out from the current list on every request. |
| `internal/access` | The device list (`devices.json`) and the roles `blocked < pending < viewer < admin`. Every change takes the lock file `devices.json.lock` (waiting at most two seconds, never holding the in-memory list while it waits), re-reads the file, applies the change to a copy, keeps the current file as `devices.json.bak`, writes the new one, flushes both to disk and only then uses the copy. Reads notice a change made by another process within a second (time, size and file identity). A file damaged at start is replaced by the backup copy, with a log line; one damaged while running is reported once and the last good list is kept. |
| `internal/netguard` | Decides whether this machine is at home by checking the default router's hardware address. `NeighbourMAC` reads the neighbour table for any address (used to check that a discovery answer really comes from a camera). `HomeRule` is the one place that decides which addresses a camera may have (see "The security model"): `Check` for one address, `Candidates` for the list of every address that passes, which the camera search asks one by one. |
| `internal/onvif` | Camera discovery (a UDP multicast or a direct UDP probe, no password) and the few control calls used: hardware address, profile, move, stop. `Search` is the discovery behind "Look for cameras": it is sent from this machine's own address on the home network, both as the network-wide announcement and straight to each address it is given (`netguard.HomeRule.Candidates`: every address a new camera could have), because a camera can stop hearing the announcement while it still answers a question sent to itself; questions go out a moment apart, twice. It returns only private addresses, at most 64, and gives each camera's own name or model (`Label`, cut down to plain characters). A refused sign-in is marked `ErrSignIn`. |
| `internal/dnsfix` | On Android, where there is no `/etc/resolv.conf`, sends name lookups to `DNS_SERVERS`. |
| `internal/tailnet` | Joins Tailscale as its own device and tells the server who each caller is. |

## How a request flows

1. A request arrives on one of two sites: the local page (`http://127.0.0.1:port` or a private unix socket, the caller
   is always the local admin; it can also be switched off) or the Tailscale page (`https://<name>.ts.net`, the caller is looked up through Tailscale).
2. `server.checked` refuses any Host name the site does not own, and for anything that is not a plain GET, or is a
   WebSocket, refuses a missing or foreign Origin.
3. The caller is identified. A device seen for the first time is saved as `pending`. `blocked` devices get nothing.
4. Security headers are added (a `'self'`-only Content-Security-Policy, no framing, no caching).
5. The route checks the minimum role: viewing needs `viewer`, device management needs `admin`.
6. Video: the page loads go2rtc's player script and opens a WebSocket for one known stream name. Only those paths reach
   go2rtc, over its private socket. Live connections are cut when the machine leaves the home network or a device loses
   its access.
7. Events, settings and system: `GET /api/events` (viewer), `GET /api/settings` (viewer sees a reduced view, admin
   everything), `PUT /api/settings` and `GET /api/system` (admin). Every endpoint is described in `docs/API.md`.
8. Pan and tilt: refused with "moving is switched off" when `PTZ_ENABLED=false`, before any camera is contacted.
   Otherwise one short move and a stop, one at a time per camera, only at home.

## Changing the camera list while the app runs

Everything that depends on the cameras used to be wired once at start. Now an admin adds, re-addresses and removes
cameras in the app, so each part takes a new list while it runs. `camadmin.Manager` makes one change at a time, in
this order:

1. Checks, with nothing changed yet: the hub is at home (not needed to remove), the name, the 16-camera limit, the
   address rule (`netguard.HomeRule`), then the camera test (`camcheck`). Only then is anything touched.
2. `recorder.Hold`: recordings in progress are finished as whole files, and none starts until the hold is released,
   so no recording file is cut off by the engine going away.
3. `cameras.Tracker.Change` does the swap, under the same lock as the tracker's own video restarts, so two swaps
   never overlap:
   - it starts a fresh go2rtc for the new list (go2rtc takes its streams from its config at start; nothing is
     assumed about changing them in a running engine, which is also how a camera's new address has always been
     handled);
   - it saves the list (`roster`) and tells the settings (`settings.SetCameras`);
   - only when both worked does the new list take over: the tracker's own list and what it remembers per camera,
     then the server (`SetCameras`, then `UseEngine`, which closes the live pictures so the pages reconnect), and
     last the old engine is stopped.
   If the fresh engine does not start, or the list cannot be saved, the fresh engine (if any) is stopped and the
   old list, the old engine and the file are exactly as they were; the record in `engine.pid` is put back for the
   engine still running. For the length of the swap two engines exist, the old one serving and the fresh one not
   yet used; when `Change` returns there is always exactly one.
4. `recorder.SetCameras` starts or stops that camera's loop (it returns only when a stopped loop has ended); for a
   removal `recorder.DeleteCamera` then deletes `recordings/<id>` and `cloud.Queue.DropCamera` drops its waiting
   uploads. The hold is released.
5. For an add or an address change the tracker looks for the cameras once more (at most 20 seconds), so the answer
   already says whether the camera is live. The event is recorded.

Nothing here starts a goroutine that outlives the change except the one per engine and the one per camera loop,
both of which end with what they belong to. The Tailscale connection, the device list and the page server are not
touched by a change. Costs the owner sees: live pictures close and reopen, and recording pauses for a few seconds.

## How a camera problem becomes an alert

The tracker looks for the cameras every two minutes (only at home). Its `OnChange` hook, set up in
`internal/app/hook.go`, turns each change into an event in `events.jsonl` and offers it to the alert dispatcher, which
checks the settings and sends it in the background. Package `cameras` knows nothing about events, settings or alerts.

## Recording

What go2rtc v1.9.15 offers (read from its source, `internal/mp4/mp4.go` and `pkg/mp4`):
`GET /api/stream.mp4?src=<stream>&duration=<seconds>` streams a fragmented MP4 (an init block, then moof/mdat
fragments) and ends the response after that many seconds. Its consumer waits for a keyframe before it sends video,
so every response plays on its own. Without an `mp4=` parameter it offers H.264/H.265 video and AAC audio; the
cameras' G.711 audio is left out. There is no recording feature in go2rtc itself.

So the recorder makes one request per segment, `duration=60`, over the engine's private socket, writes the body to
`<camera>/<local day>/.<UTC start>.mp4.part` (mode 600, folders 700) and renames it (name below) only when the
response ended normally, or when the app stopped it (see below). A failed request or a crash leaves only a `.part`
file, which is deleted (at start for a crash). `RECORD_STREAM` picks the small (default) or sharp
stream.

The next request starts before the current one ends, so the stream always has a reader and the engine never hangs up
on the camera between segments (see "How go2rtc shares a camera"). The engine counts `duration` from when the request
arrives, but answers only when the camera's next keyframe comes, so the handover time is counted from the moment the
request was sent, not from its answer, and the head start is the camera's last measured wait for video plus 2 s, at
least 4 s (`DefaultOverlap`) and at most a quarter of the request (`Recorder.Overlap`). Counting from the answer
instead would count the wait twice: overlap = 4 s − wait − next wait, so a camera that waits about 2.9 s would have
a gap of about 1.8 s at every join, while one that waits about 1.2 s would overlap by 1.6 s. A request "arrives"
when its first video fragment (`moof`) comes, not its first bytes (`fmp4.Spotter`); a watch-only request that ends
without any video counts as a failure and waits before asking again. The price is that consecutive files share a
few seconds of video. The same handover keeps the camera connected when the
settings switch between recording and only watching for movement: the old request ends as soon as the new one's
video arrives. Only when nothing at all wants the camera is it let go.

Before the rename, `fmp4.Measure` reads the part file: its video play length (first frame's decode time to the
end of the last frame, from `tfdt` and the frame durations against the track's timescale) and where its last whole
fragment ends. The file is cut there, so it never ends in half a frame. A request asking for 60 s gives about
58.6 to 59 s of video, because its video starts at the first keyframe. The start is taken as the moment the last
bytes were written minus that length, so it is when the first frame arrived. Each finished segment is named
`<first frame in UTC, ms>-<play length in ms>ms.mp4` (for example `20261130T231543.250Z-58750ms.mp4`) inside a
folder for its local day, so a local hour that happens twice when the clocks go back cannot repeat a name, and a
change of TIME_ZONE between runs only changes which day a segment is listed under. The end is start plus length;
the file's modification time is never used, so a copied or touched file cannot stretch or move a segment.
`Segments` works out each one's `skip` (how much of its start the previous segment already holds) from these
names, so nothing needs storing beside the files. Files named the older way (`<request start in UTC>-<whole
seconds>.mp4`) are still read, with times to the second and no skip. A file whose name lacks a believable length
(up to 120 seconds) is left out and reported once in the log. Each request may run the segment length plus 30 s and bring at most 200 MB; going past either, or
the video stopping part-way, is a failed segment: the part is thrown away, the reason is logged once, and after 3
failures in a row one `recording_problem` event is recorded and the status and `/api/system` say so. A camera
counts as being recorded only while video is actually arriving. A stop the app makes itself (recording switched off
for the camera, mode `off`, leaving home, the camera going quiet, or the app stopping) ends the segment in progress
at once and keeps what it holds as a shorter segment, cut at the last whole fragment, if that is at least 2 seconds
(`MinKept`); less is thrown away. When movement is still wanted, the camera is handed over to watching first, which
keeps the stream open until the watch's video arrives; the file gets nothing written after the moment recording
was switched off. After
each rename the day folder is flushed to disk. Retention is a loop: every camera gets `capGB` divided by the number
of cameras, and when a camera passes its share its own oldest files go first. When the drive falls under 1 GB free,
the oldest files of all cameras go until 1.1 GB is free; recording stops (a `disk_low` event) only when that cannot
make room. Retention never removes today's day folder, and never the newest segment of a camera (if a share is
smaller than one segment, it says so once in the log and in `/api/system`). The recordings folder is created only when recording is first switched on.
With `RECORD_AUDIO=on` the recorder asks for `mp4=flac`, which makes go2rtc repack the cameras' G.711 (PCMA/PCMU) as
FLAC (`pkg/mp4/consumer.go`: PCMA/PCMU/PCM become CodecFLAC through `pcm.FLACEncoder`).

### How go2rtc shares a camera

Read from `internal/streams` (v1.9.15): each stream name (`cam1_sd`, `cam1_hd`) has one producer, which is one
RTSP connection to the camera. It is dialled when the first consumer of that stream joins and stopped when the last
one leaves. Every live viewer, the recorder and the motion detector reading `cam1_sd` share that single
connection; `cam1_hd` is a second connection to the same camera, which some cameras refuse while the first is
open ("wrong response on SETUP"). Recording and motion use the small stream by default, so they never add a
connection of their own and never depend on the sharp one; a viewer's refused sharp stream cannot stop them, and
they cannot make a viewer's small picture fail. With `RECORD_STREAM=hd` the recorder holds the sharp connection,
which can then be the one a viewer's sharp request competes with.

The engine hangs up the moment the last reader of a stream leaves (`Stream.RemoveConsumer` stops the producer at
once, with no grace time), so one request per segment with nothing overlapping would dial the camera again every
minute whenever the recorder is its only reader. The overlap above prevents that. Its log records each dial and
hang-up ("start producer" / "stop producer", the `streams` module is set to debug for this; the password in the
address is replaced by `***`). Switching between the small and the sharp stream (recording on the sharp stream while
movement was being watched on the small one) is a new connection by nature.

## Motion

`internal/fmp4` walks the stream's boxes (`moov` for the video track, `moof`/`traf`/`tfhd`/`trun` for each frame's
size and sync flag) and skips the frame data; go2rtc writes one `moof` per frame with the size and flags in `tfhd`.
`internal/motion.FrameSize` keeps a short average (2 s) of the non-key frame sizes. Once a second that short average
goes into a window of the last 3 minutes; the baseline is the window's median and the swing is the median distance
from it, scaled to a standard deviation (× 1.4826). Seconds when the short average is above the limit, and seconds of
movement, are left out of the window. The limit is the higher of baseline × factor (2.5 / 1.8 / 1.4 for low / medium
/ high) and baseline + k × swing (k = 5.5 / 4 / 2.5), but never above baseline × ceiling (3.5 / 2.4 / 1.8).
Movement starts when the short average stays above the limit for 3 s, at least half the frames in that time are
themselves above it, and one was within the last half second (so one short burst of big frames cannot start an
event through the average's tail), and ends after 10 s below it. A person standing still for minutes stays one open
event, and a rise does not carry the limit up with it. A rise that stays above the limit (and does not fall back
below halfway to the factor limit) for 10 minutes is taken as the new normal picture: any movement going on ends and
the window starts again from the current level, so a lasting change such as rain is not movement for ever.

Why medians: an earlier detector used a 60 s average that learned only from frames below 1.4 × itself, plus an
average of the swing that learned from everything. On a picture that swings both ways the first sank to the bottom
of the swing (on one outdoor camera at dusk, from 2,021 to 549 bytes in 13 minutes, against a middle of about
1,050), and the second learned from the very rise it should catch, so the limit climbed with a person walking past
(2,155 to 2,886 against a baseline of 502) and was never crossed. A median does not sink with dips and is not moved
by a rise shorter than half its window; the ceiling keeps a noisy picture's limit from drifting to 4 to 6 times its
baseline.

A change of scene (night picture switching on or off, a lamp) is told apart from movement by the keyframes: they
grow or shrink with the whole picture and barely move with a person in it. Three keyframes in a row more than
twice or less than half the usual keyframe size make a new scene, in either direction: the baseline jumps to the
current level, any movement going on ends, and nothing is reported for 10 s. A rise of the in-between frames
without that keyframe change is taken as normal only after 10 minutes (above). After an end, no new start for 30 s, so one long event is one
event. The first 30 s after the detector starts are learning only.

The detector starts over (and learns for 30 s again) when the stream it is fed changes (small to sharp or back,
when recording switches on or off with the sharp stream chosen), when no frame has come for more than 30 s, after
a pause, and when the frame reader fell behind. Otherwise it carries on across requests. A new request on a
running stream starts at a keyframe and its first frames are big, so frames above 1.5 × baseline are ignored after
a new request until the first one back near the baseline, for at most 5 s. Movement that is already going on when
a request starts is therefore not seen for up to 5 s; requests come every segment (recording) or every 10 minutes
(watching only), so that blind time is at most 5 s per minute while recording one-minute segments. If a watched
stream sends no frame for 20 s it is asked for again. Motion events left without an end when the app stopped are
closed when it starts again, with their end set to their start and `endUnknown`.

In one night test (a single camera, nobody moving), frame sizes swung on their own in a cycle of about 15 s,
between roughly 0.3 and 3 times the baseline (baseline about 400 to 750 bytes). With only the factor rule and a 1 s
average there were 3 false events in 5 minutes, at the start of new requests and at swing peaks; with the 2 s
average and the 5 s pause after each request, 1 in 5 minutes; with the swing term added, none in 5 minutes, the
limit sitting at about 3.9 times the baseline.

**This is a heuristic. It has not been checked against real movement.** `GET /api/motion/debug` shows its numbers,
with each camera's motion events of the last 24 hours and the highest short / limit ratio seen.

### What is not known about motion detection

- Five minutes of one camera at night, with the detector tuned on that same data, proves little. Nothing has been
  measured by day, on other cameras, or with anyone moving.
- The ceiling (2.4 times the median on medium) bounds the limit; a person far away, small in the picture or moving
  slowly will still be missed, and on a picture that swings as much as the dusk example above, nothing smaller than
  about 2.4 times its middle level is seen.
- The night test above was made with the earlier rules and has not been repeated with the medians and ceiling.
- Likely false alerts or misses: insects or spiders on the night-light lens, rain and snow, car headlights sweeping
  the picture, wind in trees, and cameras whose frame sizes barely grow with movement.
- No further tuning was done after these rules; the numbers above are a starting point, not a result.

The recorder is the only thing that pulls a camera's stream. A camera is pulled when it is being recorded, or when
movement is wanted (its motion-alert switch is on, or recording is in motion mode), only at home and while it
answers. Motion alerts are off for every camera until the owner switches them on, so by default nothing is pulled
for motion. When a camera is recorded, the detector reads a copy of the bytes on their way to the file: the copy
goes through a buffer of 256 chunks and is dropped when the buffer is full, so the file copy never waits on the
detector (the detector then starts over). Motion changes are handed to the event list and alerts from a separate
queue, so a slow alert never holds up the stream either. Otherwise the small stream is read and thrown away.
Motion events are written at the start (kind `motion`) and given an `end` when it ends (appended as a second line
with the same id). On a clean stop each camera's loop ends a movement still going on, at the stop time, and
`Recorder.Close` then waits until every queued motion change has reached the event list before the app exits; it
also ends any movement whose end never made it into the queue. The wait is bounded (5 s), so a stuck callback cannot
hang the stop; if it runs out, a line in the log says so and the next start marks the event as ended, end not known.

In motion mode a segment is kept if movement overlaps it or the segment before or after. Its decision waits until
the next segment exists, or 90 s have passed, so a short gap in recording does not delete it. A segment waiting for
its decision is never removed by the age or size limits. In "always" mode, when the size limit forces deletions,
segments without movement go before those with movement of the same day. Kept segments with movement in them are
queued for cloud upload when cloud is set up, and only if their file is still there.

## Sound (read from go2rtc v1.9.15)

The page plays video with go2rtc's `video-rtc.js` over `/rtc/api/ws` in MSE mode. On `sourceopen` the script sends
`{"type": "mse", "value": "<codecs>"}`, the list of `CODECS` its browser says it can play
(`MediaSource.isTypeSupported('video/mp4; codecs="…"')`), filtered by its `media` property (default
`"video,audio"`; audio codecs are dropped when `media` lacks `audio`). The list holds `mp4a.40.2`, `mp4a.40.5`,
`flac` and `opus` among the audio entries. go2rtc (`internal/mp4/ws.go` → `mp4.ParseCodecs`) turns `flac` into
"accept PCMA, PCMU, PCM", and the consumer then repacks the cameras' G.711 as FLAC; without `flac` in the list
there is no audio track at all. The script also strips codecs Safari claims but cannot play: FLAC only from
Safari 14, Opus never.

- Sound works where MSE plays FLAC in MP4: Chrome and Edge (desktop and Android), Firefox, Safari 14 and later on
  the Mac, and iPhone/iPad Safari 17.1 and later (they use ManagedMediaSource, which the script supports).
- No sound: Safari before 14, iPhones/iPads before iOS 17.1 (no MSE, so no video this way either), and any browser
  that does not list `flac`. This is read from the source and has not been checked on real devices.
- What the page must do: keep `media` including `audio` on the `<video-stream>` element (the default) and unmute
  the `<video>` after a tap, since browsers start autoplay muted (the script mutes on its own if play is refused).
- The server needs no change: `/rtc/api/ws` already passes the message through, and the stream names are the same.
- Measured once, in desktop Chrome on one camera at night: after unmuting there was one live audio track, decoded
  at about 16 KB a second, with samples around −73 dBFS (near silence at night). Nobody listened to it, so whether
  the sound is intelligible is not known.

## Maintenance door

With `MAINTENANCE_SSH=on` and remote access on, the Tailscale node listens on TCP `MAINTENANCE_SSH_PORT` (default
2222) and `internal/maintenance` forwards each connection to `MAINTENANCE_SSH_TARGET` (default 127.0.0.1:8022,
refused at start unless it is a loopback address). The caller is identified through Tailscale (at most 8
connections waiting to be identified at once, each given 10 s) and looked up in the device list without being added
to it: an unknown device is closed and stays unknown; it shows up as pending only once it opens the web page.
Anything but admin is closed at once. The role is checked again every 30 s and at once whenever the device list
changes (a role set, a device removed, a change from outside), and the connection is closed when the device is no
longer an admin or no longer in the list. At most 2 connections at a time, each closed after 15 minutes with
nothing passing in either direction. Refusals are logged at most once a minute per device; every open and close is
logged with the device name. When one side closes its sending half, the door passes that on (the other direction
keeps working until it ends too); when one side fails, both are closed. If accepting connections fails, the door
closes its listener, says so once and listens again after a growing wait (1 s doubling to a minute). The door is
built against a small `Node` interface (listen, identify) so tests use a fake; it has not been tried through real
Tailscale.

## Spare way in (`cmd/argus-door`, `internal/door`)

The maintenance door lives inside the app and admits only devices already marked admin in the app's device list. If
a new build does not start, or the only admin device is replaced, it is out of reach. `argus-door` is the way in
that does not depend on the app, so it is a separate program on purpose: its own process and program file, its own
settings file (`DOOR_*` keys only; any other key, such as one of the app's, stops it at start), its own state folder
(refused when it is the app's state folder or inside it, found by the app's files `argus.lock`, `devices.json` and
the like, links followed) and its own Tailscale device and name. It imports only `internal/logfile`,
`internal/dnsfix` and `internal/certroots` from the app; no camera, engine, page or device-list code.

It listens on one TCP port of its own Tailscale name and nowhere else, and passes each connection to `DOOR_TARGET`
(a loopback address, checked at start). For each connection it asks Tailscale who is calling and admits it only
when the caller is a known device, not tagged, with a user, not from another Tailscale network, and signed in with a
name that is exactly one of `DOOR_ALLOWED_LOGINS`; the answer is asked for again every 30 s while the connection is
open. The limits are the maintenance door's: 2 connections, 15 idle minutes, 8 waiting to be identified, a 5 s dial
to the target, refusals logged once a minute per device (64 devices kept apart, the rest share a line). Joining
Tailscale is retried every 30 s; stopping waits at most 10 s. The admission rule trusts the sign-in name, not a
device list, so every device signed in with an allowed name reaches the SSH server; SSH's own key check is the lock.
Tested with fakes only (`tests/internal/door`); the Tailscale glue in `node.go` (`Join`) has never run.

## Locked clips

Every clip is locked on the hub before it is uploaded (`internal/lockbox`). The hub holds only the public key
(`CLOUD_ENCRYPT_PUBLIC_KEY`), which can lock and cannot unlock; the private key is made by `argus cloud keygen` on the
owner's computer and kept in their password manager. A locked object is stored under the clip's name plus `.enc`.

The scheme is HPKE, RFC 9180, base mode, one context per file, with this suite:

| part | choice | RFC 9180 id |
|---|---|---|
| KEM | DHKEM(X25519, HKDF-SHA256) | `0x0020` |
| KDF | HKDF-SHA256 | `0x0001` |
| AEAD | AES-256-GCM | `0x0002` |

Keys as text: the public key is `argus-lock-v1:` and the private key `argus-unlock-v1:`, each followed by the 32 raw
key bytes in base64 with the URL alphabet and no padding (43 characters). The public key bytes are the X25519 public
key; the private key bytes are the X25519 private key (the scalar, as RFC 7748 takes it).

Every pair has a key number: the key id below (the first 8 bytes of SHA-256 over the public key bytes), written as
16 hexadecimal digits in four groups, for example `3F9A-0C21-77BE-45D0`. It is the same for both keys of a pair and
is not a secret. `cloud keygen` prints it, `cloud keynumber` prints it for an unlocking key, the app's start-up line
and `cloud test` print it for the locking key in the settings, and a refused unlock names the number in the file and
the number of the key that was tried. Nothing on the hub can check that the owner holds the unlocking key of the
pair it locks with; comparing the two numbers, and one trial with `cloud lock` and `cloud unlock`, is how they find out.

A locked file, version 1 (numbers are big-endian):

| offset | size | field |
|---|---|---|
| 0 | 8 | magic, the ASCII bytes `ARGUSENC` (`41 52 47 55 53 45 4E 43`) |
| 8 | 1 | version, `01` |
| 9 | 8 | key id: the first 8 bytes of SHA-256 over the 32 public key bytes |
| 17 | 2 | N, the length of the name in bytes, 0 to 1024 |
| 19 | N | name, UTF-8: the object name the clip was uploaded under, without prefix and without `.enc`, for example `cam1/2026-12-01/20261201T093000.250Z-58750ms.mp4` |
| 19+N | 32 | `enc`, the HPKE encapsulated key (the sender's one-time X25519 public key) |
| 51+N | rest | the sealed chunks, one after another, with nothing between or after them |

To unlock:

1. Check the magic and the version. Read N and the name. Compare the key id with the one worked out from the key in
   hand; if it differs, the file is marked for another key (or that part of it was changed) and is refused. Nothing
   read so far is proven: the version, the key id and the name count only once step 5 has accepted the whole file.
2. Set up an HPKE receiving context (`SetupBaseR`) from `enc` and the private key, with `info` = the first 19+N bytes
   of the file (everything before `enc`), no PSK. This gives `key` (32 bytes) and `base_nonce` (12 bytes).
3. Cut the rest of the file into pieces of 65552 bytes (65536 bytes of clip plus the 16-byte tag); only the last
   piece may be shorter, and it is never shorter than 16 bytes. Number the pieces from 0.
4. Open piece i with AES-256-GCM under `key`, nonce = `base_nonce` XOR i (i as a 12-byte big-endian number, which is
   HPKE's own sequence-number rule, so a standard HPKE context's `Open` called once per piece in order does this),
   and additional data of one byte: `00` if another piece follows, `01` for the last piece of the file.
5. The clip is the opened pieces joined in order. Every piece but the last holds exactly 65536 bytes. A last piece
   that holds no bytes is allowed only when it is piece 0 (an empty clip). Accept nothing unless every piece opened,
   the last one with `01`.

So the size of a locked file is 51 + N + clip size + 16 × number of pieces (at least one piece). A clip whose size is
an exact multiple of 65536 ends with a full last piece; there is no empty piece after it.

What this catches, each with a test in `tests/internal/lockbox`: a changed byte anywhere (header, name, `enc`, any
piece, any tag); a file cut short anywhere, at a piece boundary included, because the piece before the cut was sealed
as "another follows"; pieces swapped, dropped, repeated or added, because each is bound to its number; pieces from
another file, because every file has its own key; a renamed header, because the header is the HPKE `info`; and the
wrong key. A test also unlocks files with a second unlocker written only from this section and RFC 9180 (X25519,
HKDF and AES-GCM by hand, none of the standard library's HPKE), which is what keeps this description honest.

What it does not do:

- It does not prove who locked a file. Anyone who has the public key can make a file that unlocks cleanly under any
  name, so the public key is kept private even though it cannot open anything: with it and a way into the storage,
  someone could put made-up clips in place of real ones. Whoever takes the hub has both. What a clean unlock proves
  is that the file was not changed after it was locked, and under which name it was locked.
- It does not hide the name, the size or the time of an upload: the object name says camera, day, start and length.
- A renamed or swapped object is caught only as far as the file handed to `cloud unlock` still says where it came
  from. The file name (without `.enc`) must equal the last part of the name inside, or the unlock is refused unless
  `-renamed` is given. The folders are compared from the right against the folders the file sits in: all the same,
  the whole name fits; none the same, as after a plain download, only the file name was compared and the command
  says so; some the same and some not, it is refused like a wrong file name. So two clips with the same start time
  and length from different cameras, downloaded into a plain folder, cannot be told apart by the check; the full
  name inside is always printed for the owner to read. The clip is written under the last part of the name inside,
  never under its folders, and a name that is not a plain file name is refused unless `-out` says where to write.
- Unlocking writes pieces out as they are opened. `cloud unlock` writes them to `<clip>.part` beside the clip
  (mode 600, held with an exclusive lock so two runs cannot share it), syncs it, and gives it the clip's name only
  when the whole file checked out and the name fits; otherwise it removes it, and says so if it could not. A stop
  part-way leaves only the `.part` file, which the next run empties and uses again.
- Whole objects deleted from the storage are not noticed: there is no list of what was uploaded.
- X25519 is not safe against a large quantum computer. The version byte leaves room to change the suite.
- Locking needs free space for one locked copy of the clip in the state folder while it uploads. When there is none
  the log says the locked copy could not be written; the page still shows its fixed sentence for a file problem.

## Time

`TIME_ZONE` (an IANA name) sets the zone for event days, quiet hours and recording folder names; empty means the
system's. The binary carries its own zone database, so a zone name works on an Android phone too.

## Damaged files

Nothing found damaged at start stops the app. The event list keeps every readable line, puts the original aside as
`events.jsonl.damaged-<time>` and never reuses an id. A settings file that cannot be read is put aside as
`settings.json.damaged-<time>` and the defaults are used; a readable one with a bad value keeps the rest. The device
list falls back to its `.bak` copy. A camera list that cannot be read is put aside as `cameras.json.damaged-<time>`
and is never replaced by an empty list silently: the cameras listed in the settings file are used again when there
are any, otherwise the app starts with none. Each case is logged once and listed under `warnings` in
`GET /api/system`.

## The security model

- Nobody outside the house can reach the app except through Tailscale. The local page listens only on 127.0.0.1 or on
  a mode-600 unix socket inside a folder other users cannot open, and still checks Host and Origin against its names.
- The devices command can change roles while the app runs. The app picks the change up within a second and restarts
  all live video, so a device that was blocked stops watching.
- New devices see nothing until an admin approves them. Each pending device shows a 4-digit approval code that the
  admin also sees, so the right device gets approved; the code is removed once it is approved or blocked. A device cannot change or remove its own role.
- Camera passwords are only used when `netguard` says this machine is at home. They reach go2rtc through its environment,
  never through a file on disk, and every spelling of the password is replaced by `***` in go2rtc's log lines.
- A camera's address can be typed in the app, so the app decides where the camera sign-in may go. One rule,
  `netguard.HomeRule.Check`, is used by search results, test, add and change-address alike: the address must be
  four plain numbers (no name, port, IPv6, spaces or leading zeros), in a private range, on the local network the
  home router (`HOME_GATEWAY_IP`) is on, and not the hub itself, the router, the network's own or broadcast address,
  or another camera's address. With the home-network check switched off, "home network" means every private IPv4
  network this machine is directly connected to. All of this is refused while away from home, before any camera is
  contacted. The test's RTSP client answers only a Digest challenge, so a device at an accepted address still never
  gets the password as it is, and neither it nor the ONVIF client follows a redirect.
- Adding, testing, re-addressing and removing cameras are admin-only, like the settings. Removing deletes only
  `recordings/<id>` for an id from the saved list, through `os.Root`, so no request text and no symbolic link can
  point the deletion anywhere else.
- go2rtc has no network ports at all; the app is the only way in, and only an allowlist of its paths is forwarded.
- Every app log line also passes through a scrubber that replaces the camera password (in each spelling it can take
  in an address and as written inside JSON) and the cloud secret key with `***`, longest first. Known limit: a
  secret split across two separate log calls is not recognised, because each line is scrubbed on its own.
- Only one copy of the app runs per state folder: it holds an exclusive lock on `argus.lock` for its whole run,
  taken before anything else in the folder is touched; a second copy stops at once. The `devices` and `cloud`
  commands do not take that lock.
- The upload queue keeps paths relative to the recordings folder and opens them only through `os.Root` on it, so a
  tampered `cloud-queue.json` cannot make the app upload any other file. The S3 client never follows redirects.
- Clips leave the hub locked with the owner's public key (see "Locked clips"); the key that unlocks them is never on
  the hub, and the settings refuse it if it is pasted there. With cloud storage set up and no locking key the app
  does not start, unless `CLOUD_ENCRYPT=off` says plain uploads are wanted.
- With remote access on, the app does not start without the home router's hardware address (`HOME_GATEWAY_MAC`),
  so the home-network check cannot be off by accident; `HOME_NETWORK_CHECK=off` is the owner's explicit way out.
- A blocked device may load only the page's own files and `/api/me` (which says "blocked" and nothing else), so the
  page can tell it plainly; every other route, the player script included, stays refused.
- Recordings are served only through the index; each file is opened through `os.Root` on the recordings folder, so
  no id and no symbolic link can reach a file outside it. Viewers may watch recordings; only admins change settings.
- The settings file must be mode 600 and the state folder is mode 700.
- `PTZ_ENABLED=false` makes the server refuse every move request without contacting a camera.

## Where state lives

All in `APP_STATE_DIR` (by default the user config folder plus `/argus`):

- `devices.json`: every device that has opened the page, its role and when it was last seen.
- `events.jsonl`: the event list, capped at `EVENTS_MAX_MB`.
- `settings.json`: the Alerts and Recording choices; missing until the first change.
- `cameras.json`: the camera list (id, name, address, hardware ID, router link) and the next camera number. Written
  on the first start from the `CAMERA_n_*` lines, then changed only in the app. Mode 600. It never holds the
  camera password.
- `devices.json.lock`: an empty file locked while the device list is being changed.
- `engine/`: go2rtc's private folder and socket. Emptied at every start.
- `engine.pid`: the running engine's process number and config path, so a leftover engine can be stopped.
- `devices.json.bak`: the device list as it was before the last change.
- `recordings/`: the recorded segments (folders 700, files 600).
- `cloud-queue.json`: files waiting to be uploaded (paths relative to `recordings/`).
- `cloud-status.json`: the last upload or `cloud test` result.
- `argus.lock`: locked while the app runs.
- `*.damaged-<time>`: a damaged events, settings, camera list or queue file kept aside; only the newest three of each are kept.
- `tailscale/`: the Tailscale device keys. Never delete it by accident: the device would have to be approved again.
- `force-sign-in`: if present at start, Tailscale asks for a fresh sign-in once, then the file is removed.

The log goes to standard error, or to `LOG_FILE` and `LOG_FILE.1` when set. A unix socket for the local page is
removed when the app stops; one left by a crash is removed at the next start if nothing answers on it.

Camera addresses found by the tracker are kept in memory only; after a restart the app starts from the addresses in
the camera list and looks again. Which cameras and routers were offline is read back from the event list at start
(`events.Unresolved`), so a restart does not send their alerts again.
