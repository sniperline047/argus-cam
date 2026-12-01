# argus HTTP API

Every endpoint the app serves, on both sites: the local page (`http://127.0.0.1:<port>` or a unix socket; the caller
is always the local admin) and the Tailscale page (`https://<name>.ts.net`; the caller is the Tailscale device).

## Rules that apply to every request

- **Host check.** The `Host` header must be one of the site's names, otherwise `421 unknown host` (plain text).
- **Origin check.** Anything other than GET/HEAD, and every WebSocket, must send `Origin` equal to the site's own
  address, otherwise `403 cross-site request refused` (plain text).
- **Other sites.** A request a browser marks `Sec-Fetch-Site: cross-site` is refused with `403 cross-site request
  refused` (plain text), except opening the page itself in a tab (a GET navigation to a path outside `/api/` and
  `/rtc/`). Every answer has `Cross-Origin-Resource-Policy: same-origin`.
- **Device.** On the Tailscale page, a device seen for the first time is saved as `pending`. A `blocked` device gets
  `403 this device is blocked` (plain text) for everything except GET of the page's own files and of `/api/me`,
  which then answers only `{"role": "blocked"}`, so the page can show its "this device has been blocked" screen.
- **Roles.** `blocked < pending < viewer < admin`. "Viewer" below means viewer or admin. A role that is too low gets
  `403 {"error":"this device is not allowed to do that"}`.
- **Errors** from API endpoints are JSON: `{"error": "plain words"}`. Any path under `/api/` that does not exist
  answers `404 {"error": "there is nothing at this address"}`.
- **Headers.** Every answer has a `'self'`-only Content-Security-Policy (`style-src 'self'`, no inline styles;
  `media-src 'self' blob:`; `connect-src` only the site itself and its own ws/wss address), `X-Frame-Options: DENY`, `nosniff`,
  `no-referrer` and `Cache-Control: no-store`; the Tailscale page adds HSTS.
- Times are RFC 3339 in UTC, in whole seconds, for example `"2026-11-30T03:58:00Z"`. Days (`2026-11-30`) are in the
  app's time zone, `TIME_ZONE` in `.env` (the system's zone when empty).
- JSON key names in requests match without regard to case (Go's rule). When a key is given twice, the last one wins.

## Endpoints

| Method | Path | Who |
|---|---|---|
| GET | `/` and page files | anyone not blocked |
| GET | `/api/me` | anyone not blocked |
| GET | `/api/cameras` | viewer |
| POST | `/api/cameras/{id}/check` | viewer |
| POST | `/api/cameras/{id}/ptz` | admin |
| POST | `/api/cameras/search` | admin |
| POST | `/api/cameras/test` | admin |
| POST | `/api/cameras` | admin |
| PATCH | `/api/cameras/{id}` | admin |
| DELETE | `/api/cameras/{id}` | admin |
| GET | `/rtc/video-rtc.js` | viewer |
| GET (WebSocket) | `/rtc/api/ws?src=<stream>` | viewer |
| GET | `/api/events` | viewer |
| GET | `/api/settings` | viewer (reduced) / admin (full) |
| PUT | `/api/settings` | admin |
| GET | `/api/system` | admin |
| GET | `/api/recordings/status` | viewer (reduced) / admin (full) |
| GET | `/api/recordings/days` | viewer |
| GET | `/api/recordings/segments` | viewer |
| GET | `/api/recordings/segments/{id}/video` | viewer |
| GET | `/api/recordings/clip` | viewer |
| GET | `/api/motion/debug` | admin |
| GET | `/api/devices` | admin |
| POST | `/api/devices/{id}/role` | admin |
| DELETE | `/api/devices/{id}` | admin |

Any other path under `/rtc/` is `404`; go2rtc's own pages and API are never reachable.

### GET `/` (page files)

The embedded page: `index.html`, `app.js`, `style.css`. A pending device gets the page too, which shows the
"waiting for approval" notice.

### GET `/api/me`

Who the caller is. A viewer or an admin gets:

```json
{"local": false, "role": "viewer", "device": "Living room TV", "id": "nXYZ",
 "timeZone": "Europe/London", "now": "2026-11-30T03:58:00Z"}
```

A device that may not watch learns nothing about the home. A pending device gets only what its waiting screen
shows, and a blocked one only its role:

```json
{"role": "pending", "device": "Living room TV", "code": "4821"}
{"role": "blocked"}
```

- `local`: true on the local page.
- `role`: `admin`, `viewer`, `pending` or `blocked`.
- `device`: the Tailscale device name (empty on the local page).
- `id`: the device id exactly as in `/api/devices` (empty on the local page).
- `timeZone`: the IANA name of the zone the server works in (`TIME_ZONE`, else the system's zone; `UTC` when the
  system does not say, and then the server works in UTC too). Compute "today" and day headings in this zone.
- `now`: the server's current time, UTC, whole seconds, so the page can notice a wrong clock on the device.
- `local`, `id`, `timeZone` and `now` are never sent to a pending or blocked device.
- On the local page `role` is `LOCAL_ROLE` (admin unless set lower); with `pending` the answer carries a `code`
  made when the app started, and nothing else works, as for a real pending device.
- `code`: only for a pending device: its 4-digit approval code, made when it was first seen. The admin sees the same
  code in the device list, so they can tell which device to approve. It is removed when the device stops being pending.

### GET `/api/cameras`

```json
{
  "atHome": true,
  "ptzEnabled": false,
  "cameras": [
    {
      "id": "cam1", "name": "Patio", "sd": "cam1_sd", "hd": "cam1_hd",
      "state": "live", "offlineSince": null, "lastSeen": "2026-11-30T03:58:00Z",
      "checkedAt": "2026-11-30T03:58:00Z", "addressKnown": true, "recording": false,
      "router": {"id": "router1", "name": "Garden router"}
    }
  ]
}
```

- `atHome`: whether this machine is on the home network. When false no video can be opened and the cameras are not
  contacted at all, so every camera in the list has `state` `away` (see below): show that Argus is away, never that
  a camera is live or offline. The next answer with `atHome` true carries the remembered states again.
- `ptzEnabled`: false when `PTZ_ENABLED=false`; the page then hides the move controls.
- The cameras are the app's own camera list, which an admin changes with the routes below. `cameras` is `[]` when
  there are none yet, and a camera can appear or disappear between two answers while the page is open.
- Cameras are listed in their effective order, with their effective `name`: what the owner set in the settings,
  else the name the camera was added with and its place in the list.
- `address` (admins only; viewers do not get the field at all): the camera's current network address, or `""`.
- `recordedBytes` (admins only; viewers do not get the field at all): the space that camera's recordings use now, in
  bytes, which is what removing the camera would delete. It comes from the recorder's own list of recordings, the
  same one `GET /api/recordings/status` adds up, so asking for it never reads the drive.
- `sd`, `hd`: stream names for the small and sharp picture, used with `/rtc/api/ws`.
- `state`: exactly one of `live`, `offline`, `starting` or `away`. `away` is reported for every camera while
  `atHome` is false, whatever was last known, with `offlineSince` `null`; `lastSeen` and `checkedAt` stay, as they
  are still true. It is only how the list is reported: the remembered state is kept and reported again once at
  home, and going away or coming back raises no event and no alert. `starting` is used only from the moment the app
  starts until its first search for the cameras has been completed (reported as `away` while away from home); show
  no status word for it. After that the state is always the last one decided: a camera found by a search is `live` at once; one not
  found by the first search is `offline` at once; a camera that was `live` becomes `offline` only after two searches
  in a row miss it (about four minutes), so a single lost answer on Wi-Fi changes nothing. A search that could not
  look (away from home, or the search failed) leaves every state as it was. Cameras are searched for every two
  minutes (every 15 seconds while some camera is still `starting`), first on the whole home network and then
  directly at the last known address of each camera that did not answer; cameras without a known hardware ID are
  looked for at their saved address. A camera reported offline before the app restarted stays `offline` (with its
  `offlineSince`) until it answers, and is not reported offline again.
- `checkedAt`: the last search that could look at the cameras, or `null` before the first.
- `offlineSince`: when it first missed a check, only while `state` is `offline`; otherwise `null`.
- `lastSeen`: the last check it answered, or `null`.
- `addressKnown`: false when the camera's last address now belongs to another device.
- `recording`: true while that camera is being recorded.
- `router`: the router the camera was linked to with `CAMERA_n_ROUTER` when the camera list was first copied from
  the settings file, or `null`. A camera added in the app has none.

### POST `/api/cameras/{id}/check`

Looks for the cameras now (the "Check again" button) and answers with that camera, exactly as one entry of
`cameras` in `GET /api/cameras` (an admin's answer has `address`, a viewer's does not). No body is needed. Origin-
checked like every POST. Only one search runs at a time: a request while one runs waits for it and shares its result.
A search takes a few seconds (about 2 for the network-wide search, up to 2 more for direct searches and about 1
per camera to confirm it); the request waits at most 30 seconds and then answers with what is known. Away from
home nothing is searched and the answer has `state` `away`.

| Status | Error |
|---|---|
| 404 | `unknown camera` |
| 429 | `the cameras were just checked; try again in a few seconds` (more than one request from the same device in 5 seconds) |

### POST `/api/cameras/{id}/ptz` (admin)

One short pan or tilt step, then stop. Body: `{"direction": "left" | "right" | "up" | "down"}` (at most 1 KB).

Answer `200 {"ok": true}`. Errors:

| Status | Error |
|---|---|
| 403 | `moving is switched off` (when `PTZ_ENABLED=false`; checked first, no camera is contacted) |
| 404 | `unknown camera` |
| 400 | `bad request`, `unknown direction` |
| 503 | `not on the home network` |
| 429 | `camera is still moving` |
| 502 | `camera is not on the network right now`, `camera did not answer`, `camera refused the move`, `camera did not confirm the stop` |

### Adding, changing and removing cameras (admin)

The camera list lives in `cameras.json` in the state folder and is changed only through these five routes. They
share these rules:

- Admin only; every other role gets the usual `403`. Host and Origin are checked as for every changing request.
- Search, test, add and change-address work only while the hub is at home (the home-network check passes).
  Away from home they answer `409 {"error":"Argus is away from home, so it cannot reach the cameras"}` and nothing
  is sent to any camera. Removing a camera works away from home too.
- **The address rule.** An address is accepted only when it is written as four plain numbers (`192.168.1.20`: no
  name, no port, no spaces, no leading zeros, no IPv6), lies in a private range on the hub's own home network (the
  local network `HOME_GATEWAY_IP` is on), and is not the hub itself, not the home router, not the network's own or
  broadcast address, and not an address another camera in the list already has. This is the one rule that decides
  where the camera sign-in may be sent; search results, test, add and change-address all go through it. When the
  home-network check is switched off (`HOME_NETWORK_CHECK=off`, or no `HOME_GATEWAY_MAC` without remote access),
  "home network" means every private IPv4 network this machine is directly connected to.
- The camera password never appears in an answer, an error or a log line.
- One search, test, add or change-address at a time per device: a second one while the first runs answers
  `429 {"error":"this device is already looking for a camera or checking one; wait for that to finish"}`.
- Bodies are JSON, at most 1 KB, with no fields other than the ones named; anything else is
  `400 {"error":"send the camera's address as JSON, like {\"address\": \"192.168.1.20\"}"}`.
- `503 {"error":"cameras cannot be added or removed in this copy of the app"}` when the app runs without a camera
  manager (tests only). `500 {"error":"the change could not be made, and nothing was changed; try again"}` when the
  new list could not be saved or video could not be started for it; the old list then carries on unchanged.

Address refusals, all `400` unless marked:

| Error | When |
|---|---|
| `that is not an address like 192.168.1.20` | a name, a port, IPv6, spaces, leading zeros, anything not four plain numbers |
| `that is the address of the Argus hub itself, not of a camera` | the hub's own address |
| `that is the address of the home router, not of a camera` | `HOME_GATEWAY_IP` |
| `that address is not on the home network; a camera's address starts like the hub's own, 192.168.1.…` | another network, a public address |
| `that address stands for the whole home network, not for one camera` | the network or broadcast address |
| `another camera in the list already has that address` (`409`) | taken by a camera in the list |
| `Argus could not tell which home network it is on, so it cannot check that address` (`409`) | this machine's own network addresses could not be read |

### POST `/api/cameras/search` (admin)

The hub looks for cameras on the home network in two ways at once, from its own address there: the ONVIF discovery
announcement to the whole network, and the same question sent straight to every address a new camera could have
(every address the address rule accepts; at most 1024 addresses of the network, on a larger one only the 256 around
the hub). The second way is there because these cameras sometimes stop hearing the network-wide announcement while
they still answer one sent to themselves. Each question is sent twice, and the hub listens for 3 seconds; on a
usual home network of 254 addresses the whole search takes about 4 seconds. No sign-in is sent: the question is
the same small ONVIF "who is a camera?" packet either way. No body is needed.

```json
{"found": [{"address": "192.0.2.20", "label": "IPC-2000"}]}
```

`label` is what the camera calls itself in its answer (its name, else its model; letters, digits, spaces and
`-_.()+` only, at most 40 characters), or `""`. Answers from addresses that fail the address rule, and cameras
already in the list, are left out. Sorted by address. `"found": []` is a normal answer. Errors: the shared ones above,
and `502 {"error":"Argus could not look for cameras just now; try again, or enter the address instead"}` when the
search could not be sent at all.

### POST `/api/cameras/test` (admin)

Body `{"address": "192.0.2.20"}`. Checks a camera without saving anything and without changing anything on it.

```json
{
  "address": "192.0.2.20",
  "ok": true,
  "checks": [
    {"step": "reach",  "ok": true, "detail": "The camera answers at this address."},
    {"step": "signin", "ok": true, "detail": "The camera accepted the sign-in."},
    {"step": "video",  "ok": true, "detail": "Both video streams are there."}
  ],
  "hardwareId": "02:00:00:00:01:09",
  "sharp": "H265",
  "small": "H264"
}
```

- `checks` always holds `reach`, `signin`, `video`, in that order. A step after a failed one has `"ok": false` and a
  `detail` saying it was not tried. `ok` at the top is true only when all three passed. A camera that fails is still
  a `200` answer here.
- `reach`: a direct ONVIF discovery probe to the address (no sign-in), up to 2 seconds.
- `signin`: the camera is asked for its hardware address over ONVIF with `CAMERA_USERNAME` and `CAMERA_PASSWORD`
  (up to 6 seconds). The password is sent only as a one-time digest, never as it is.
- `video`: the hub asks the camera to describe its sharp and its small stream (RTSP `DESCRIBE` on `RTSP_PATH_HD`
  and `RTSP_PATH_SD`, up to 8 seconds each) with its own small RTSP client; go2rtc is not involved. It signs in only
  in answer to a Digest challenge. A camera that asks for the password in the clear (Basic) is not answered and the
  step fails with `The camera asked for the password in a way that is not safe, so it was not sent.` No video is
  played.
- `hardwareId`: the camera's factory-set network ID, lower case with colons, or `""`. It is reported only when the
  hub's own neighbour table and the camera's own answer agree on it, the same rule the tracker follows cameras by.
  When they do not agree the sign-in step still passes, with the detail `The camera accepted the sign-in. Its
  hardware ID could not be confirmed, so Argus will not follow it if its address changes.`
- `sharp`, `small`: the video format of each stream, `H264` or `H265`, or `""` when the camera names another one or
  none.
- Errors: `400` for an address that fails the address rule (see the table), `409` when away or when the address
  already belongs to a camera in the list, and the shared ones above.

### POST `/api/cameras` (admin)

Body `{"address": "192.0.2.20", "name": "Garage"}`. Runs the same test and saves the camera only when it passes.
The name follows the camera-name rules of the settings (1 to 20 characters after trimming, no control characters).

Answer `201` with the new camera exactly as one entry of `cameras` in `GET /api/cameras` for an admin. The answer is
sent once the camera is part of the running app: it is in `GET /api/cameras`, its streams can be opened, it has the
default switches in the settings, and it is recorded if recording is on. Before answering, the app looks for the
cameras once more (at most 20 seconds), so the entry normally already says `live`. A request can take up to a
minute in all; it is finished even if the page goes away meanwhile. The new camera gets the next id (`cam4`, ...);
an id is never used twice.

Adding a camera starts a fresh video engine for the new list and then stops the old one, so every live picture
closes for a moment and reopens (the page already copes with that), and recording pauses for a few seconds: the
recordings in progress are finished as whole files first.

| Status | Error |
|---|---|
| 400 | an address refusal (see the table); `the name must have 1 to 20 characters`; `the name may not hold control characters` |
| 409 | `Argus is away from home, so it cannot reach the cameras` |
| 409 | `another camera in the list already has that address`; `this camera is already in the list, as Landing` (the camera at that address has the hardware ID of a listed camera) |
| 409 | `there are already 16 cameras` |
| 409 | the test failed: `{"error": "<the detail of the first failed step>", "checks": [ ...the three checks... ]}` |
| 500 | `the change could not be made, and nothing was changed; try again` |

### PATCH `/api/cameras/{id}` (admin)

Body `{"address": "192.0.2.21"}`. Changes a camera's address by hand, after the same test. For a camera with a known
hardware ID the camera at the new address must be that same camera: the sign-in is sent only when the hub's
neighbour table already shows that hardware ID at the new address, and the camera must then claim it too; otherwise
`409` with `The device at this address is not this camera.` and the `checks` list. Answer `200` with the camera
entry, as for an add. Giving the address the camera already has answers `200` and changes nothing. Renaming stays in
the settings (`PUT /api/settings`). Errors: `404 unknown camera`, and the same `400`, `409` and `500` answers as an
add (without the name and limit ones).

### DELETE `/api/cameras/{id}` (admin)

Removes the camera from the list, together with its name, place and switches in the settings, its files waiting for
upload and all of its recordings. Works at home and away. No body.

```json
{"removed": "cam4", "recordingsDeletedBytes": 123456}
```

The recordings folder that is deleted is always `recordings/<id>` for an id found in the saved list, never a path
taken from the request, and it is reached through `os.Root` on the recordings folder, so nothing outside it can be
touched. That camera's recording is stopped before its folder goes. `recordingsDeletedBytes` counts the files that
were deleted. Live pictures and recording are interrupted for a moment, as for an add. The events list keeps the
camera's history; those events still carry its id, which is no longer in `GET /api/cameras`. Errors:
`404 unknown camera`, `500 the change could not be made, and nothing was changed; try again`.

### GET `/rtc/video-rtc.js`

go2rtc's player scripts, passed through from the private engine. `502` if the engine does not answer.

### GET `/rtc/api/ws?src=<stream>` (WebSocket)

Live video for one stream name from `/api/cameras` (`cam1_sd`, `cam1_hd`, ...). Errors are plain text:
`404 unknown stream`, `400 websocket required`, `503 not on the home network`, `429 too many live videos open on this
device`. One device may have as many live videos open at once as there are cameras in the list plus 4, and never
fewer than 8 (3 cameras: 8; 9 cameras: 13; 16 cameras: 20); the number follows the list as cameras are added and
removed, with no restart. A removed camera's stream names are unknown from then on. Live connections are closed when
the machine leaves the home network, when the video engine is restarted (which adding, removing or re-addressing a
camera does), and when the device list is changed from outside the app; when a device's access is
lowered below viewer or the device is removed, only that device's connections are closed. Recording downloads in progress are cut at the same moments (for a lowered or removed device, only its own).

### GET `/api/events`

The event list, newest first.

Query parameters, all optional:

| Name | Meaning |
|---|---|
| `day` | a local date, `2026-11-30` |
| `camera` | a camera id, `cam1` |
| `kind` | one of the kinds below |
| `limit` | 1 to 1000, default 100 |
| `before` | an event id; only older events are returned |

```json
{
  "events": [
    {"id": 12, "time": "2026-11-30T03:58:00Z", "kind": "offline", "camera": "cam2", "router": "router1", "detail": "Cabin stopped answering", "recorded": false}
  ],
  "next": 12
}
```

Every kind there is:

| Kind | What happened | `camera` | `router` |
|---|---|---|---|
| `motion` | a camera saw motion (has `end` once it is over) | yes | no |
| `offline` | a camera went offline | yes | its router, if any |
| `online` | a camera is back online | yes | its router, if any |
| `router_down` | a router stopped answering, so every camera behind it is offline together (one event instead of one per camera; Wi-Fi down) | no | yes |
| `router_up` | that router answers again (Wi-Fi back); cameras still offline then get their own `offline` event | no | yes |
| `disk_low` | the drive is nearly full and deleting the oldest recordings could not make room, so recording stopped | no | no |
| `disk_ok` | there is room on the drive again and recording started again | no | no |
| `recording_problem` | a camera's recording failed three times in a row | yes | no |
| `recording_ok` | that camera's recording works again | yes | no |
| `camera_added` | an admin added a camera | yes | no |
| `camera_changed` | an admin changed a camera's address by hand | yes | no |
| `camera_removed` | an admin removed a camera (its recordings were deleted) | yes | no |

The three `camera_` kinds send no alert. Their `detail` names the camera and the device that did it
(`Garage was added by Dad's phone`). They also carry `cameraName`, the camera's name at that moment, which
**everyone gets** (viewers too), so the row can still name a camera that has since been removed. An event can carry
the id of a camera that has since been removed.

`detail` is a note for the owner, sometimes with a technical cause; **only admins get it**. Viewers never get the
field. Give every kind its own plain words on the page; do not show `detail` to viewers.

`recorded` is true when a finished recording of the event's camera covers the event's `time` (for a motion event,
its start), so there is something to play; false otherwise, for events without a camera, and when recording is not
set up. It is worked out when the list is asked for, so it becomes false once that recording has been deleted.
Viewers get it too.

A `motion` event has `end` once the movement is over (`null` or left out while it goes on, and for every other
kind). A motion event that was still going on when the app stopped is closed when it starts again, with `end` equal
to its `time` and `"endUnknown": true`; `endUnknown` is left out otherwise. Events are strictly newest first by id; ids only ever increase. `camera`, `router` and `detail` are left out when
empty. `next` is present only when older matching events exist; pass it as `before` to get the next page. Errors: `400` for a bad `day`, `kind`, `limit`, `before` or unknown `camera` (a removed camera is unknown; its
events stay in the unfiltered list);
`503 the event list is not available`.

### GET `/api/settings`

Admin answer:

```json
{
  "settings": {
    "cameras": {"cam1": {"motionAlerts": false, "recording": true}},
    "problems": {"cameraOffline": true},
    "quietHours": {"enabled": false, "from": "22:00", "to": "07:00"},
    "recording": {"mode": "off", "capGB": 20},
    "alertSender": "log"
  },
  "senders": ["log"]
}
```

`motionAlerts` is `false` for every camera until the owner switches it on; a settings file that already has a value
keeps it. While it is off and recording is not in motion mode, nothing reads that camera's stream for motion.

`senders` lists the alert senders that are set up in `.env` and may be chosen, always in the order `log`, `ntfy`,
`webhook` (those not set up are left out).

Every camera also has `name` and `order`, always filled in with the effective values (the name the camera was added
with and its place in the camera list, until the owner changes them). A camera added in the app appears here with
the default switches at once, and a removed one is gone, switches, name and place. A viewer gets exactly these fields, so the page knows what is switched on, and
nothing else:

```json
{"settings": {
  "cameras": {"cam1": {"motionAlerts": false, "recording": true, "name": "Patio", "order": 1}},
  "problems": {"cameraOffline": true},
  "quietHours": {"enabled": false, "from": "22:00", "to": "07:00"},
  "recording": {"mode": "off"}
}}
```

No `senders`, `alertSender` or `capGB`.

- `problems.cameraOffline`: alerts when a camera goes offline and comes back. Cameras behind one router that drop
  together always become one alert about that router ("Garden router Wi-Fi is down: 2 cameras offline") instead of
  one per camera; there is no switch for that. The old `problems.routerDown` switch is gone: it is ignored when sent.
- `recording.capGB` (admins only): the space all recordings together may use, in whole gigabytes (2^30 bytes),
  shared equally by the cameras (see the recordings status). Default: `RECORD_MAX_GB` from `.env`, rounded to a whole
  number of at least 1, else 20. The old `recording.keepDays` is gone: there is no time limit; it is ignored when
  sent and dropped from a saved settings file. Error: `503 settings are not available`.

### PUT `/api/settings` (admin)

A change in the same shape as `settings` above, at most 64 KB, sent with `Content-Type: application/json`. Every
field may be left out and keeps its value, all the way down: `{"cameras":{"cam2":{"motionAlerts":false}}}` changes
only that one switch. Refused, with nothing changed:

- unknown fields at any level, and unknown cameras;
- a section given as `null` (`"problems": null`);
- quiet-hours times not written exactly `HH:MM` with two digits each (`7:05` is refused), and a start equal to the
  end while quiet hours are on;
- a mode other than `always`, `motion` or `off`; a `capGB` that is not a whole number from 1 to 100000; a sender
  that is not set up;
- raising `capGB` above what the drive can hold now (the recordings kept plus the free space, less 1 GB kept free):
  `settings not accepted: this drive has room for at most 37 GB of recordings` (the same number as `maxCapGB` in the
  recordings status). Lowering it, or saving anything else, is never refused for this;
- a camera `sensitivity` other than `low`, `medium` or `high` (motion; answers always fill in `medium` when unset);
- a camera `name` that is empty after trimming spaces, longer than 20 characters or holds control characters, and
  an `order` outside 1 to 99. Names are stored trimmed; cameras with the same order keep their order in the camera list.

Answer `200` with the same body as the admin GET. Errors, all starting with `settings not accepted: `:
`400` for every refusal above, for JSON that is empty, cut short or not valid, and for a change over 64 KB;
`415` without the JSON Content-Type. `500 the settings could not be saved` if the disk write fails.

Quiet hours hold back motion alerts only, in local time, and may run over midnight. Problem alerts always go out.

### GET `/api/system` (admin)

```json
{
  "version": "0.3.0", "uptimeSeconds": 5321, "atHome": true, "stateFreeBytes": 52428800000,
  "logFile": "", "alertSender": "log", "remoteAccess": false,
  "motionNote": "Motion alerts are off until you switch them on for a camera. ...",
  "warnings": ["the settings file could not be read (...); it was kept as settings.json.damaged-20261130T041200Z and the defaults are in use"]
}
```

`logFile` is empty when the log goes to standard error. `stateFreeBytes` is 0 if the free space could not be read.
`motionNote` says in plain words what the motion settings do ("Motion alerts are off until you switch them on for a
camera."); it carries no developer notes. `warnings` (never null) lists, in plain words, problems found with the device list, the camera list, the event list or the settings
file (a damaged file set aside, a backup copy in use, an unusable entry kept as it was, a saved alert sender that is
no longer set up).

### GET `/api/recordings/status`

A viewer gets what is switched on and whether it works, and nothing about how much is kept or for how long (no
space, no share, no oldest recording, no "holds" figure):

```json
{"mode": "always", "recordingNow": true, "hasRecordings": true, "cloud": "off", "diskLow": false, "enabled": true,
 "cameras": [
   {"id": "cam1", "recordingProblem": false},
   {"id": "cam2", "recordingProblem": true}
 ]}
```

An admin gets the same keys, with the full camera entries, plus the space and retention figures:

```json
{"mode": "always", "recordingNow": true, "hasRecordings": true, "cloud": "off", "diskLow": false, "enabled": true,
 "capBytes": 21474836480,
 "cameras": [
   {"id": "cam1", "usedBytes": 7340032000, "shareBytes": 7158278826, "oldest": "2026-11-27T04:00:00Z",
    "holdsSeconds": 259200, "recordingProblem": false},
   {"id": "cam2", "usedBytes": 0, "shareBytes": 7158278826, "oldest": null, "holdsSeconds": null,
    "recordingProblem": true}
 ],
 "detail": "", "cloudDetail": "", "usedBytes": 7340032000, "oldest": "2026-11-27T04:00:00Z",
 "diskFreeBytes": 52428800000, "diskTotalBytes": 256000000000, "maxCapGB": 55}
```

and each camera of an admin's answer also has `"problemDetail": "no video arrived from the camera"` while
`recordingProblem` is true.

- `mode`: `always`, `motion` or `off`, from the settings. In `motion` mode segments are written all the time and a
  finished segment is kept only if motion happened in it or in the segment before or after it, so every clip has
  up to a minute before and after. The decision waits until the next segment exists, or 90 seconds.
- `recordingNow`: at least one camera is being recorded, which means video is actually arriving for its current
  segment. `hasRecordings`: anything is stored.
- `enabled`: **deprecated**, kept as mode != `off` until the page stops reading it.
- `cloud`: `off` (no `CLOUD_` keys), `waiting` (set up, nothing uploaded or tested yet), `ok` (the last upload or
  `cloud test` worked), `error` (it failed). The last result is kept across restarts.
- `diskLow`: true while recording is stopped because the drive is nearly full (under 1 GB free) and deleting the
  oldest recordings could not make room. Only this is a warning; recordings filling their share is normal.
- `capBytes` (admins only): `capGB` from the settings in bytes: the space all recordings together may use.
- `cameras`: one entry per camera, in the cameras' effective order. A viewer's entry has only `id` and
  `recordingProblem`; `usedBytes`, `shareBytes`, `oldest` and `holdsSeconds` are for admins only:
  - `usedBytes`: what its recordings take now. `shareBytes`: its equal share, `capBytes` / number of cameras.
    Recording is a loop: once a camera's recordings pass its share, its own oldest files are deleted, so a full share
    is the normal state.
  - `oldest`: the start of its oldest recording, or `null`.
  - `holdsSeconds`: how much recorded time its share holds at the rate its latest recordings (up to its newest 30
    files) were made at, or `null` until at least a minute has been recorded. In `motion` mode this is recorded time,
    not days on the calendar.
  - `recordingProblem`: true while recording is wanted for that camera (mode not `off`, its switch on) but not
    working: its recording failed three times in a row, or the drive is nearly full. Viewers see "Not recording right
    now"; the reason (`problemDetail`) is for admins only.
- Admins: `detail` is empty or one of "Recording has stopped because the drive is nearly full.", "Recording {name}
  keeps failing: {reason}." (one sentence per camera) or "No camera is set to record." `diskFreeBytes` and
  `diskTotalBytes` describe the drive holding the recordings (0 when unknown). `maxCapGB` is the largest `capGB` a
  settings change may set now (0 when the free space cannot be read). `cloudDetail` is empty or one of: "could not
  reach the storage service", "the storage service refused the sign-in (check CLOUD_ACCESS_KEY and
  CLOUD_SECRET_KEY)", "the bucket was not found (check CLOUD_BUCKET and CLOUD_REGION)", "the storage service had a
  problem; it will be tried again later", "a recording to upload could not be read". It never holds an address, a
  path or a raw error; the technical cause goes to the app log only, without the address. `oldest` is the start of
  the oldest stored segment of any camera, or `null`.

Segment ids look like `cam1-20261130T231543.250Z`: the camera and the segment's first frame in UTC, to the
millisecond. Treat them as opaque. Files are named `<first frame in UTC, ms>-<play length in ms>ms.mp4` (for example
`20261130T231543.250Z-58750ms.mp4`) inside a folder for the local day; a segment's end is its start plus that
length, never the file's time. Files from earlier versions, named `<request start in UTC>-<seconds>.mp4`, are still
listed, with their times to the second and `skip` 0. Files with other names are not listed.

Any method other than GET or HEAD on a `/api/recordings/...` or `/api/motion/...` path answers
`405 {"error": "this address can only be read"}` with `Allow: GET, HEAD`. Segment and clip downloads end at once
when the downloading device is lowered below viewer or removed, and each device may run at most 3 at a time
(`429` beyond that).

Recording happens only while all of these hold: mode `always` or `motion`, the camera's switch on, at home, the
camera not known to be offline, and the drive not nearly full. Gaps are normal. Each camera keeps within its share:
when its recordings pass `shareBytes`, its own oldest files are deleted, oldest first; there is no time limit. When
the drive itself falls under 1 GB free, the oldest files of all cameras together are deleted until 1.1 GB is free;
only when that cannot free enough does recording stop (`diskLow`, a `disk_low` event) until 1.1 GB is free again
(a `disk_ok` event). The segment being written, a segment still waiting for its motion-mode decision and the newest
segment of each camera are never deleted. Each request starts at least 4 seconds before the previous one
ends (longer for a camera that is slow to send video: its last wait plus 2 seconds), counted from when the previous
request was made, so the camera stays connected; since a request's video begins at the next keyframe, consecutive
files overlap by about 1 to 3 seconds, and a segment's `end` is a little after the next one's `start` (see `skip`).
A segment whose file has gone from the drive is dropped from this list and from the status figures when it is next
opened (`404`) or at the regular check, at most every 10 minutes.

A recording switched off part-way (for that camera, or the mode set to `off`), or stopped by the app stopping,
leaving home or the camera going quiet, keeps what was recorded up to that moment as a shorter segment, cut at the
last whole frame, when it holds at least 2 seconds. A request that failed is thrown away.

### GET `/api/recordings/days?camera=cam1`

`{"days": ["2026-11-30", "2026-11-29"]}`, newest first, only days with segments. `400 unknown camera`.

### GET `/api/recordings/segments?camera=cam1&day=2026-11-30`

```json
{"segments": [{"id": "cam1-20261130T040000.250Z", "start": "2026-11-30T04:00:00.250Z", "end": "2026-11-30T04:00:59.000Z", "bytes": 1048576, "skip": 0},
              {"id": "cam1-20261130T040057.250Z", "start": "2026-11-30T04:00:57.250Z", "end": "2026-11-30T04:01:56.250Z", "bytes": 1048576, "skip": 1.75}],
 "motion": [{"id": 12, "time": "2026-11-30T04:00:30Z"}],
 "offline": [{"start": "2026-11-30T03:00:00Z", "end": "2026-11-30T03:30:00Z"}, {"start": "2026-11-30T05:00:00Z", "end": null}]}
```

All in time order. Segment `start` is when the file's first frame arrived and `end` is start plus the file's real
play length, both in UTC to the millisecond (other times in this answer stay in whole seconds). `skip` is how many
seconds at the beginning of this segment the previous segment of the same camera already holds (previous end minus
this start; 0 for the first segment, after a gap, and for files from earlier versions); a player going from one
segment to the next starts the next one `skip` seconds in, so nothing plays twice. Every field comes from the file
names, so it is the same after a restart. `motion` and `offline` come from the event list for that camera and day; an offline span with no
matching `online` event has `end: null`. Errors: `400 unknown camera`, `400 day must be a date like 2026-11-30`.

### GET `/api/recordings/segments/{id}/video`

The MP4 file (`Content-Type: video/mp4`), with `Range` support (`206 Partial Content`). The id must name a segment
in the index; files are opened through the recordings folder itself, so no id or symbolic link reaches a file
outside it. `404 there is no such recording`.

### GET `/api/recordings/clip?camera=cam1&from=…Z&to=…Z`

A download (`Content-Disposition: attachment`) of every whole segment that overlaps the span, at most 10 minutes.
When one segment covers it, the answer is that MP4 (`video/mp4`, with Range support), named after that segment's
own local start. When it takes several, the
answer is a `.zip` (`application/zip`, stored without compression) of those MP4 files, named and dated by their
local start time; if one cannot be read the answer is `404` before anything is sent, and if sending fails part-way
the connection is cut so no truncated zip looks complete: the segments are separate fragmented MP4 files, each with its own start, and joining them into one correct MP4
would mean rewriting their timing tables. Errors: `400` for a bad time, an end not after the start, more than
10 minutes or an unknown camera; `404 nothing was recorded in that time`.

### GET `/api/motion/debug?camera=cam1` (admin)

What the motion detector saw over the last five minutes, about one point a second, so the owner can walk past a
camera and see whether it would trigger:

```json
{"camera": "cam1", "watching": true, "motion": false, "note": "Motion alerts are on for this camera. Movement is guessed ...",
 "events24h": 3, "maxRatio24h": 1.42, "noFramesFor": 0,
 "points": [{"time": "2026-11-30T05:40:00Z", "baseline": 2310, "short": 2405, "threshold": 4158, "motion": false}]}
```

`baseline` is the usual size in bytes of the in-between (non-key) frames: the median, over the last 3 minutes, of
`short` taken once a second, leaving out seconds above the threshold and seconds of movement. `short` is the last
two seconds' average. `threshold` is the level `short` must stay above for 3 seconds to count as movement: the
higher of baseline × 2.5 / 1.8 / 1.4 and baseline + 5.5 / 4 / 2.5 times how much the picture swings on its own (the
median distance from the baseline, scaled to a standard deviation), but never more than baseline × 3.5 / 2.4 / 1.8,
for sensitivity low / medium / high. A level that stays above the threshold for 10 minutes becomes the new
baseline. `watching` is false when nothing asks for movement on that camera (its motion
alerts are off and recording is not in motion mode), away from home, or while it is not answering. `points` is empty
until it has watched. `note` says in plain words whether motion alerts are on for that camera (or recording only
around motion).
`events24h` counts that camera's motion events of the last 24 hours (`null` without an event
list). `maxRatio24h` is the highest `short` / `threshold` seen in the last 24 hours (above 1 means it went over the
limit, whether or not that lasted long enough to be movement); `0` when nothing was watched. `noFramesFor` is how
many seconds since the last frame, `null` if none has been seen since the app started. When motion alerts are
switched on for a camera that is being recorded, the detector starts reading the recording's stream within about a
second; for a camera not being recorded, a watch-only request starts within the next settings check (under a
second). Either way the first 30 seconds are learning only, so `points` fill in but no movement is reported yet. Errors: `400 unknown camera`,
`404 recording is not set up yet`.

### GET `/api/devices` (admin)

```json
{"devices": [{"id": "nXYZ", "name": "Living room TV", "user": "owner@example.com", "role": "pending",
  "firstSeen": "2026-11-30T03:00:00Z", "lastSeen": "2026-11-30T03:58:00Z", "code": "4821"},
 {"id": "nABC", "name": "Papa's iPhone", "user": "owner@example.com", "role": "admin",
  "firstSeen": "2026-11-01T03:00:00Z", "lastSeen": "2026-11-30T03:50:00Z", "adminSince": "2026-11-20T09:15:02.118204Z"}]}
```

Newest contact first. `code` appears only on pending devices. An admin also has `adminSince`, the time it became an
admin (UTC, to the nanosecond), unless it already was one before this was recorded; the field is then left out and
the device counts as the earliest admin of all. Devices that are not admins never have it.

**Admin order.** On the Tailscale page an admin may lower (`viewer`, `pending`), block or forget another admin only
if that one's `adminSince` is later than its own; an admin without `adminSince` may change every admin that has one
and can be changed by none, so two such admins cannot change each other. Anything else is refused with
`403 {"error": "that device was an admin before this one; it can only be changed on the hub"}`. Devices that are not
admins may be changed by any admin, and any admin may make an admin. The local page and the `devices` command are
not bound by the order.

### POST `/api/devices/{id}/role` (admin)

Body `{"role": "admin" | "viewer" | "pending" | "blocked"}`; any other field is refused. Answer `200 {"ok": true}`.
A device set back to `pending` always gets a fresh approval code. Errors: `400 unknown role ...`, `400 a device cannot change its own role`, `403` when the admin order forbids it (above), `404 unknown device`. A device that becomes an admin gets `adminSince` (later than every other admin's); one that stops being an admin loses it. Lowering a device below viewer
closes all live video and recording downloads. Every role change is also passed to the maintenance door, which
closes the device's SSH connection if it is no longer an admin.

### DELETE `/api/devices/{id}` (admin)

Forgets a device; if it comes back it is pending again. Answer `200 {"ok": true}`. Errors:
`400 a device cannot remove itself`, `403` when the admin order forbids it, `404 unknown device`. Closes all live video and recording downloads, and the
device's maintenance-door connection.
