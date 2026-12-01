# The page (front end)

Plain ES modules and native web components. There is no framework, no build step and there are no packages. The Go
binary embeds `web/index.html`, `web/manifest.json`, `web/icons/`, `web/src/` and `web/styles/` (see `web/embed.go`).

## Structure

```
web/index.html            shell: nav, banner slot, <main id="screen">, toast region, <dialog>, hidden player park
web/src/app.js            entry: who am I, layout mode, polling, route rendering, keys, Back
web/src/context.js        shared store, API client, navigate(), player pool slot
web/src/router.js         hash routes: parse/build, parents, tabs, which role may open what        (pure, tested)
web/src/api.js            requests, error kinds, plain-words messages, 404 = "not set up"         (pure, tested)
web/src/store.js          state, merge rules, optimistic settings with rollback, wording helpers  (pure, tested)
web/src/device-words.js   one name per device, code and login that tell two apart, each question's words, list order (pure, tested)
web/src/camera-words.js   adding, changing and removing cameras: what a typed address may be, why Add is off, the three
                          checks as lines, what is said while waiting and when a save is refused, the remove
                          question's words                                                          (pure, tested)
web/src/focus.js          arrow-key geometry (pickNext, zones) + the DOM glue that uses it        (pure part tested)
web/src/format.js         times, days and dates in the house's zone (/api/me timeZone), clock fix (pure, tested)
web/src/keys.js           what a key means (Back closes dialogs, arrows, OK on rows)            (pure, tested)
web/src/poll.js           poll pauses, back-off, role changes, newest-answer-wins, shared reload (pure, tested)
web/src/pool.js           one player per stream, park and free bookkeeping, three parked at most,
                          the streams of a camera that left the list                          (pure, tested)
web/src/storage.js        guarded localStorage (blocked storage never breaks a screen)          (pure, tested)
web/src/tile-state.js     what a tile says: Live or Offline (plus Connecting/Reconnecting), no word while starting or away (pure, tested)
web/src/layout.js         phone / wide / TV choice, TV offer, TV arrangements                     (pure, tested)
web/src/timeline-math.js  time<->position, zoom windows, merged marks, bubble clamp, stepping     (pure, tested)
web/src/sound.js          sound only where MediaSource takes FLAC in MP4 and the stream has audio (pure, tested)
web/src/picture.js        streams this device cannot play, and which picture a camera screen asks for (tested)
web/src/dom.js            h() element builder (refuses style), reconcile() keyed lists, icons
web/src/components/       player (hc-player + pool), camera-tile, event-row, nav, timeline, ptz-pad, ui, feedback, troubleshoot,
                          camera-parts (the Add camera button, the address box with Check, removing a camera)
web/src/screens/          live, camera, activity, recordings, settings (+ System), devices,
                          settings-forms (alerts, recording, cameras list, one camera), waiting,
                          camera-setup (Add camera, Change address)
web/styles/               tokens.css, base.css, components.css, screens.css, tv.css
web/icons/                the pixel pup: icon.svg (on its cream tile), mark.svg, PNGs at 32/180/192/512
web/manifest.json         web app manifest (name, icons, standalone)
tests/web/                index.js loads every tests/web/src/*.test.js; run `node --test tests/web/`
tests/web/support/        a stand-in document (fake-dom.js) and presses (input.js), so dialogs and screens run under
                          node; a test installs it and restores what was there. fake-hub.js is a made-up hub that
                          answers the camera routes as agreed; camera-screens.js opens any screen in front of it
```

## How the pieces fit

- **Store.** One object (`store.get()`), changed with `store.set(patch)`. Polls fold server answers in
  (`camerasPatch`, `mergeEvents`) and skip notifying when nothing changed. Screens subscribe in `connectedCallback`,
  unsubscribe in `disconnectedCallback`, and re-render with `reconcile()`, which reuses nodes by key so focus never
  jumps.
- **Screens** are light-DOM custom elements (`hc-screen-<name>`). `app.js` creates one per route and puts it in `<main>`.
  A screen may have `handleKey(e, kind)` to take keys first (the TV camera screen does, for its hiding bars and move
  mode).
- **Polling.** `/api/me`, `/api/cameras`, `/api/events`, `/api/recordings/status` and `/api/settings` every 10 seconds
  (`/api/devices` too for admins), so a change made on one device shows on the others; waiting
  devices every 5 s, blocked ones every 30 s (they recover without a reload when allowed again). Never two polls at
  once, only the newest answer of each kind is used, errors back off 10 → 20 → 40 → 60 s. Paused while hidden.
- **Changes** all go through `mutate()` / `saveSettings()` in `context.js`; failures are handled once in `app.failed`
  (offline → banner, 401/403/421 → re-read `/api/me`, otherwise a toast). Settings saves are optimistic per setting:
  each setting remembers its newest request, so two quick changes never undo each other and a refusal puts back only
  what that request changed. A camera rename or reorder reloads the camera list when the save resolves, and the
  control stays disabled until then.
- **Time.** Days ("Today", headings, the day sent to the recordings API, the timeline's midnights) use the house's
  zone from `/api/me` `timeZone`; the device's zone until that arrives. If the device clock is more than two minutes
  off the server's `now`, "x minutes ago" uses the server's clock.
- **Live video.** `components/player.js` is loaded only after `/api/me` says viewer or admin (the engine script is
  viewer-only). `hc-player` extends the engine's `VideoRTC` from `/rtc/video-rtc.js` in MSE mode, video only, and
  reports `connecting / live / reconnecting / idle` (it keeps the last frame on a canvas while reconnecting). The pool
  keeps one player per stream; when a tile leaves the page its player is parked in a hidden element for 90 seconds, so
  going Live → camera → Live keeps the picture playing. At most three players stay parked (`MAX_PARKED`); one more
  frees the one parked longest. Argus allows a device as many live pictures as there are cameras plus four (never
  fewer than eight), so every tile on Live can have a picture with three more held warm, for any number of cameras;
  with three cameras nothing is ever freed early. When a camera leaves the list its players are freed at once
  (`streamsGone`, from `app.js`), because its stream names are unknown to Argus from then on. Adding, removing or
  re-addressing a camera restarts the video engine, which closes every live picture for a moment: each player
  reconnects by itself, as after any restart ("Reconnecting…" over the last frame). The camera screen takes the same `_sd` player the tile had, so
  opening a camera is instant. The tile remembers the wanted sound, so a quality change never silences it. SD/HD keeps
  the old picture until the new stream is live; if it is not live in
  8 s (a camera sometimes refuses a second stream: "wrong response on SETUP"), the old one is freed and the new one
  retried.
- **Roles.** Pending devices only get the waiting screen (name and code, re-checked every 5 s; `/api/me` gives them
  nothing else, so no zone and no server clock). Viewers get the four tabs and the reduced Settings; their
  `/api/recordings/status` carries no space or retention figures, and no viewer screen uses any. Admin-only routes are redirected to Settings for viewers (`router.resolve`).

## Cameras: add, change address, remove (admins only)

The camera list is no longer fixed: it comes from `/api/cameras`, can be empty, and can change on any poll.

- **Where.** Settings › Cameras lists each camera (name, address, and "Live" or "Offline" as a dot and a word), with
  **Add camera** under the list. A camera's own screen (`#/settings/cameras/{id}`) has its address with **Change
  address** (`#/settings/cameras/{id}/address`) and **Remove**. Add camera is `#/settings/cameras/add`. A viewer
  never gets any of these: Settings has no Cameras row for them and `router.resolve` sends the routes to Settings.
- **Add camera** (`screens/camera-setup.js`) is one screen with four steps: choose ("Look for cameras" or "Enter the
  address"), what the search found (an empty result offers "Look again" and "Enter the address instead"), the
  address and name with **Check**, and the new camera's live picture with "Looks right" and "Remove it". **Save**
  exists only while `check.passed()` is true: the last test answer passed all three steps and was for exactly the
  address now in the box, so changing the address takes Save away. Back (the remote's key, Escape) steps back
  through the steps before it leaves (`handleKey`); the steps are not in the address, so finishing leaves no step
  behind in history.
  A save that finishes after the screen was left (Back during the wait) is remembered as `justAdded` in the store:
  the Cameras list then shows "{name} was just added" with "Check that its picture is from the right camera.",
  which leads back here, and the screen opens on the picture with "Looks right" and "Remove it". Either answer
  clears it; so does reloading the page.
- **The address box** (`addressCheck` in `components/camera-parts.js`) is a text box with `inputmode="decimal"`, so a
  phone shows digits and the dot (a typed comma is read as a dot). The page checks only the shape (four numbers, 0
  to 255) to give a helpful sentence without asking the hub; everything else is the hub's answer.
- **Refusals.** These calls do not use `mutate()`'s generic toast: they show the hub's own sentence
  (`api.refusalMessage`, from the answer's `error`, capitalised, with a full stop), whatever the status: 400 (an
  address or name it will not take), 409 (away, taken, full, the same camera twice), 429 (this device is already
  searching or checking), 500, 502 (the search could not be sent) and 503. A lost connection and a device that is
  not allowed keep the usual words. A refused Save that comes with `checks` (the hub's own test failed) shows them
  and takes Save away; the hub's sentence is then the failed check's line, so the banner only says "The camera was
  not saved." or "The address was not changed." (`refusedSaveWords`) and nothing is said twice. `ApiError.data`
  carries the refused answer's body for this.
- **Working.** Search, Check, Save and Remove go through `whileBusy` (a second press does nothing), show their button
  as working under other words ("Looking", "Checking", "Saving", "Removing") and a line saying how long it can take
  (`WAIT_WORDS`: a few seconds for a search, up to half a minute for a check, up to a minute for saving a camera or a
  new address, with "Live pictures pause for a moment."). The address cannot be typed over while a check or a save
  runs, and Start again is off meanwhile. The page never sends two of these at once from one screen; a search set
  off from another step while a check still runs gets the hub's 429 sentence.
- **A save whose answer is lost.** The hub finishes an add even when the page goes away. If the connection drops
  while saving, the screen says so and keeps the address; when the list then shows a camera at that address, it is
  taken as the one just added and the last step opens (`adoptLost`). Leaving Change address while it saves does not
  pull the screen back afterwards; the toast still says the new address.
- **Change address** refuses the address the camera already has with its own sentence, without asking the hub (the
  hub's test would call it taken). Whether the camera at a new address is the same camera is the hub's decision,
  made on Save: Check can pass and Save still be refused with "The device at this address is not this camera."
- **A camera removed and added again is a new camera** (a new id, the default switches and place, no recordings).
  The page keeps nothing about a removed camera; the remove question says so when there are no recordings to lose.
- **A sign-in that passes without a hardware ID** is a passed check: Save is offered, the hub's sentence about not
  following the camera to a new address is shown as that check's line, and there is no "Hardware ID" line.
- **Switched off, with the reason.** While `atHome` is false, Add camera, the search, Check, Save and Change address
  are disabled with the visible line "Argus is away from home" (`switchOff` ties the line to each control with
  `aria-describedby`); Remove still works. At 16 cameras Add camera is off with its own reason.
- **Remove** always asks in the careful question (`confirmAction`: opens on Cancel, see below), with the camera's
  address and "Its recordings (1.5 GB) will be deleted and can't be brought back." from `recordedBytes`. A camera
  the hub no longer knows (404) counts as removed.
- **After a change** the answer is put into the store at once (`withCamera`, `withoutCamera`) and
  `app.refresh('cameras')` reads the list and the settings again, without waiting for the poll.
- **Every screen copes with the list changing.** Live reconciles tiles by camera id (the tiles that stay keep
  playing); with no cameras an admin reads "No cameras yet" with Add camera, a viewer "No cameras yet. Ask the owner
  to add one.". The camera being watched disappearing shows "This camera has been removed" and "See all cameras",
  built once so later polls do not take the focus; the same on its settings and address screens. Recordings rebuilds
  its camera picker when the list changes, says "{name} was removed. Showing {other}." when the camera it was
  showing goes, and shows one message with no cameras. The Troubleshoot sheet closes with "{name} was removed".
  Activity rows about a camera that is no longer listed are titled "{name} (removed)" when the name is known
  (from `cameraName` on that event, or on another added, changed or removed event of the same camera in the list
  on screen; `goneName` in `store.js`), else "Removed camera", and lead nowhere (its picture
  and recordings are gone), also when no camera is left at all (`camerasLoaded` tells an empty list from one not
  read yet); Alerts and Recording hide their camera lists while there is no camera.
- **Activity words for the three new kinds** (viewers get them too; the hub's `detail` is never shown): "{name}"
  over "Added · 9:31 pm", "{name}" over "Address changed · 9:31 pm", and "{name}" over "Removed · 9:31 pm" (the
  hub saves the name with the event as `cameraName`; "Camera" only for an old event without it). They lead nowhere. The page only ever asks for the unfiltered event list, so the
  hub's 400 for filtering by a removed camera cannot happen.
- **Do not name a screen method after an element's own** (`remove`, `focus`, `append`…): `element.remove()` would run
  it. `tests/web/src/element-names.test.js` checks every screen and component.

## Layout modes

`data-mode` on `<html>`: `phone` under 600px, `wide` from 600px, `tv` only when chosen (`?tv=1` is remembered on the
device, `?tv=0` forgets it, and the page offers it once when the first input is an arrow key at 960px or wider). CSS
switches on `:root[data-mode=…]`; TV sizes come from `tokens.css`.

The Live grid by number of cameras (`layout.js`): a phone always shows one column of full-size tiles; a tablet or
laptop one camera alone, two columns for two or four, three for three and for five to nine, four for ten to sixteen
(from 1200px wide; three from 1000px); the TV one, two side by side, one large and two small, 2×2, 3×2 (five or
six), 3×3 (seven to nine) and 4×4 (ten to sixteen), the last two sized so the whole grid fits the screen height.
Where tiles get small (four columns, and the TV's 3×3 and 4×4) an offline tile keeps only its word and its
Troubleshoot button (`compactTiles`).

## Design system

In code:

- **Type:** six styles as tokens in `tokens.css` (`--fs-display`, `--fs-title`, `--fs-strong`, `--fs-body`, `--fs-small`,
  `--fs-caption`, each with its `--lh-*`), redefined for the TV. No other `font-size` exists in the CSS except the large
  TV tile name (28px). Body and Body-strong are 16px on phone and laptop.
- **Spacing:** `--s1`…`--s8` = 4, 8, 12, 16, 24, 32, 48, 64. Gutter 16 / 32 / 64 (phone / laptop / TV).
- **Controls:** `.btn` is 40 tall (`.btn-sm` 32, `.btn-lg` 44, TV 62); the segmented control and stepper 36; every
  control under 44 on a phone gets an invisible `::after` tap area (the stepper's "−"/"+" reach 44×44, the timeline
  track a 44-tall `::before`); text inputs are 44 tall on a phone. Kinds: primary, secondary, quiet, danger,
  danger-fill (a destructive confirmation), icon, overlay.
- **Components in `ui.js`:** `button`, `linkButton`, `segmented` (single choice of 2–4, also the Recordings camera and
  day pickers with `scroll`), `radioList` (one ring-and-dot mark), `switchRow` (a `href` makes the title the link so
  switches stay in one column), `navRow`, `valueRow` (key–value), `stepper`/`stepperRow`, `banner` (info, warning,
  error), `emptyState` (no card on a full screen, `inCard` inside a section), `pageHeader` (back glyph box on the
  gutter), `section` (caps heading, card, footer note aligned to the card's text), `controlItem`/`controlRow` (the
  camera control row: value over caption).
- **Wrapping:** `balance` only on page, dialog, waiting, empty-state and banner titles; `pretty` on body text;
  one-line metadata (event subtitles, tile status) is `nowrap` with an ellipsis.

## Colours and theming

Every colour comes from `tokens.css`. Dark is the default; `@media (prefers-color-scheme: light)` swaps the colour
tokens on `:root:not([data-mode="tv"])`, so the TV is always dark. There is no theme switch and nothing is stored. There
is no accent: `--selected` / `--on-selected` (the text colour as a fill) mark the primary button, a switch that is on and
the TV's selected segment; the phone and laptop segmented control marks its choice with a raised segment instead.
`--warning` (yellow) is only for a camera that is offline, Wi-Fi that is down, Argus away from the home network (the
icon of its one message per screen), a disk that is nearly full (recording at risk) and a device waiting for approval, and then only on a dot, an icon or a short status word: never a whole tile or
card border. A full loop of recordings is normal and is not yellow. Anything drawn over video uses the
scheme-independent `--on-media`, `--on-media-2`, `--scrim`, `--scrim-strong`, `--fade`, `--fade-top`, `--ok-media` and
`--warning-media`. The light toast is inverted (black).

## Focus and keys

- Arrows move focus to the nearest element in that direction (`pickNext`). Each element is in a zone (`main` or
  `nav`); focus stays in its zone and only leaves toward the navigation (Left to the rail, Down to the phone bar) and
  back. Elements with `data-arrows="own"` (the timeline) handle Left/Right themselves; Up/Down leave them.
- In a one-line text box Left and Right stay with the text, but Up and Down move on (`keyAction` `oneLine`), so a
  remote can leave the box; Backspace deletes there instead of going back.
- OK is Enter (native for buttons and links). Back is Escape, Backspace, `BrowserBack`/`GoBack` or the TV remote codes
  461/10009: it closes a dialog, leaves move mode, goes back in history if the page made that entry, or else goes to
  the route's parent.
- Back always closes an open dialog first (also the TV offer). While a dialog is open no screen sees any key
  (`screenKey`), so OK always reaches the dialog's focused button. When the focused element disappears (a list
  refreshed, a dialog's opener gone) the nearest remaining element takes focus, except on Devices (below).
- **Careful questions** (`ask({careful: true})`, always for `confirmAction`): every question that changes who has
  access (approve, block, approve again, make viewer, make admin, forget) and the Options list on Devices. The dialog
  opens with Cancel focused, so a second OK, or a second tap that lands on the focused button, cancels. A choice takes
  no press in the first 400 ms (`SETTLE_MS`), none that arrives while a key repeats, and no tap within 48 px of the
  tap that opened the dialog (`pressAllowed`); the dialog moves up or down (`dialog-high`, `dialog-low`) so no choice
  opens under that tap (`choosePlace`). The answer therefore needs its own act: a move and then OK, or a tap
  somewhere else. Ordinary questions (the TV offer, "Pick a day") still open on their first choice.
- A held OK presses nothing anywhere (`keyAction` answers "hold" for a repeating Enter outside a text box).
- A button that changes one device is marked `data-focus-after`. When it goes (its row was approved, blocked,
  forgotten or removed by a poll), focus rests on the nearest row marked `data-focus-rest`, which does nothing when
  pressed, never on the same button of another device (`focusAfter`); an arrow key from a resting row goes to its
  own first button. Devices keeps each list in the order first shown while the screen is open; new devices go to the
  end (`keepOrder`).
- A row of choices (segmented control): focus landing in it goes to the chosen one (`preferChecked`); Left/Right past
  its ends go only to something level with it or to the navigation, never up or down a row (`mayCrossGroups`). A
  device's row on Devices is such a row too, so Left from "Options" goes to the rail, not to another device.
- **Admin order on Devices** (`mayChange`, mirroring the server): a row offers Options only when this device may
  change that device. An admin that became one before this device (or has no `adminSince`) shows no Options and the
  line "This admin can only be changed on the hub."; nothing is shown disabled. The hub's own page offers everything.
- **TV rail:** Live, Activity, Recordings, and for admins Settings, with the yellow waiting count and "N waiting"
  under it while devices wait. A viewer's TV rail has no Settings.
- The focused element shows a 4px ring (white in dark, near-black in light), 4px offset (`:focus-visible`; on the TV
  any focus). Tiles and event rows also scale to 1.03, and everything does on the TV; small buttons do not (it shifts
  their text). On the TV the first item is focused when a screen opens, and each screen remembers its last focused item
  (`data-focus-key`). TV Recordings opens on the chosen camera's chip; with nothing to press (recording off) focus goes
  to the rail's current item.

## Running in development

```
CGO_ENABLED=0 go build -o .local-state/web/argus ./cmd/argus
.local-state/web/argus -env <test env file>
```

`web.FS` is the built-in copy. `web.Files(dir, allowDev)` serves a folder from disk instead (development only): only
`index.html`, `manifest.json`, `icons/**`, `src/**` and `styles/**`, regular files, never through a symlink, and
never when `allowDev` is false (the server passes false while remote access is on). The server uses it when
`ARGUS_WEB_DIR` names the `web` folder, so page changes show on reload without a rebuild. The server sends `Cache-Control: no-store`; changing only the `#…` part of the address
does not reload the page, so reload properly after editing.

## Truth rules

- **A picture this device cannot play never says Live.** The cameras send the sharp picture as H.265. A browser that
  cannot play it is answered by the engine with sound only, or refused ("codecs not matched"). `hc-player` reads
  that answer (and, as a backstop, a playing picture with no size for 4 seconds, or two decode failures before any
  picture), sets `noPicture`, stops for good and records the stream in `picture.js` until the page is opened again.
  The tile lets that stream go without touching the picture already playing and fires `hc-no-picture`; the camera
  screen (`pictureChoice`) then asks for the smaller picture, hides Quality and shows one line: "This device cannot
  play the sharp picture, so the smaller one is showing." (under the picture, or in the TV bar). A camera whose
  smaller picture cannot play either shows "This device cannot show this camera's picture" on its tile, with no
  status word and no yellow.
- People see two camera states only: **Live** and **Offline**. A tile whose own player shows frames says Live; a camera
  the server calls offline says Offline; before the server's first search (`starting`) a tile shows no word. The
  header line is quiet: "3 cameras live", or "1 camera offline" as a link to that camera's Troubleshoot sheet (yellow
  only on the dot). While Argus can't be reached the line is empty (the banner says so) and tiles hide their
  "Recording" / "Not recording" badges.
- **Away from the home network** (`/api/cameras` `atHome: false`, every camera `state: "away"`): no screen says a
  camera is Live or Offline, no picture is asked for (the players are freed at once, `homeTransition`), and each
  screen says the same one thing once, from `awayWords`: a banner on Live, Activity and Recordings, the whole message
  in place of the picture on the camera screen (the TV keeps its bars up), "Away from home" in Settings and System.
  Tiles on Live say only "No picture right now", with no status word and no yellow. The camera screen hides Quality,
  Sound, Move, Troubleshoot and full screen; Recordings keeps playing what is stored and, at the end of the newest
  file, does not wait for a next minute (`nextMinuteCanCome`). The next poll with `atHome: true` puts everything
  back without a reload.
- An offline tile and the camera screen offer **Troubleshoot**: last seen, three plain steps, the address for admins, and
  "Check again" (`POST /api/cameras/{id}/check`). The sheet closes with "{name} is back online" as soon as the camera
  is back, from the check or from a poll.
- "Recording" comes only from `/api/cameras` `recording: true`. When a camera should record but is not, everyone reads
  "Not recording right now"; the reason (`problemDetail`) is shown to admins only, and only on that camera.
- The "Can't connect to Argus" banner floats at the bottom; it never moves the page. Settings are paused while it shows.
  A picture coming back or the browser going online re-checks at once.
- A motion row offers a recording only when the event says `recorded: true`; otherwise it reads "No recording" and opens
  that camera. Offline and back-online rows open the camera. The timeline starts zoomed to fit a day with under an hour
  recorded.
- Recordings at a one-minute join: segments overlap by a couple of seconds; the next file starts at its `skip`, the
  stamp never moves backwards during play, a seek inside an overlap uses the earlier file (unless in its last half
  second), and the timeline draws overlapping files as one stretch. Download saves the one minute being played.
- Today's recordings list is read again every 60 s while today is shown, when playback reaches the last known minute,
  and when a seek lands after it. Segments are matched by id across these re-reads (`sameSegment`, `nextSegment`). At
  the end of the newest file, playback waits for the next minute: the list is read again every 3 s (`nextToPlay`)
  until it appears, while the day is today and the person has not paused, picked another time or left.
- A rebuild of the Recordings screen (the layout changes, a phone turned sideways) keeps the position and whether it
  was playing (`resumePlace`, kept in the screen module, not in the address). A file that can't be played (removed to make room, or broken) makes the list reload
  and playback carry on after it. "Rewind 10 s" into a gap goes to the last ten seconds before the gap.
- Storage is a loop: one total space (`recording.capGB`, a stepper up to `maxCapGB`), shared equally between the
  cameras; each camera shows "Holds about N days" from `holdsSeconds` and its use of its share. Gigabytes are 2^30
  bytes everywhere, as the server counts them.

## Content-Security-Policy

The page uses no inline styles, no `style=""` and no `innerHTML`; `index.html` adds a `<meta>` policy
`style-src 'self'`; the server's header is now strict too, and Chrome reported no violations on any screen. Script changes
to `element.style` (timeline positions, and the engine's own `video.style`) are CSSOM and allowed.

## Known limits

- The page has been checked in desktop Chrome and in headless Chrome at 360, 390, 1280 and 1920 px (TV), in both
  colour schemes, with real key, mouse and touch events sent over DevTools. It has not been tried on a real phone,
  on a real TV with its remote, in Safari or with a screen reader.
- Pending, viewer and blocked views, devices with approval codes, the admin order and router-down groups cannot be
  produced from the local admin page (it may change anyone). Their rules are unit-tested, the server's refusals are
  in the Go tests, and their look was checked only with data injected into the store.
- The move pad and TV move mode have never been driven against a camera.
- Sound has been measured in desktop Chrome only (the stream carried a FLAC track with real samples); not on
  phones, Safari or TVs.
- First picture: a new viewer of a running stream waits for the camera's next keyframe (the cameras this was
  developed with send one every 3.0 to 3.3 s; a new viewer waited 1 to 5 s). A player with no picture after 8 s
  reconnects at once instead of waiting the engine script's 15 s. The TV camera screen starts from the small picture
  already running and swaps to the sharp one.
- A blocked device that reloads gets no page at all (the server refuses every file), so the blocked screen only shows
  on a page that was already open.
- Recordings: playing on past the end of the newest file (a wait of about 17 s for the next minute) and keeping the
  position across a resize were seen working. Skipping a file that cannot be played and the clip download are
  covered only by the unit tests of their decisions (`timeline-math`).
- Careful questions on Devices: a double click, a double tap, OK pressed two or three times, OK held down and a
  script pressing the focused button every 35 ms changed nothing; a move and then OK, or a tap and then a tap
  somewhere else, approved and blocked. The refusal of a second tap in the same place was never reached in the
  browser, because the dialog had moved out of the way; it is unit-tested.
- Away from the home network was seen only on a test server forced away (a made-up router hardware address): no
  live-video request was made while away. The return home was acted out in the page only, so the pictures coming
  back, recordings with stored video while away, a viewer's screens and the Troubleshoot sheet at the moment of
  leaving were not seen; their rules are unit-tested.
- Camera management (add, change address, remove) was run in desktop Chrome against a real hub and real cameras:
  the Cameras list, Remove (the question opens on Cancel), a search finding the removed camera, the three checks,
  Save and the new camera's live picture, the Activity rows with the camera's name, the reminder after leaving
  during a save, and the hub's refusals for a router's address, an outside address and an address already in the
  list. A failing check, the away state, Change address, Live with up to 16 cameras and the add flow with arrow
  keys were seen only against a made-up hub; the rest is covered by unit tests. Never tried: more than three real
  cameras on Live, a phone's own keyboard, a TV's on-screen keyboard, a screen reader.
- The smaller-picture fallback (a device that cannot play the sharp picture keeps the smaller one and says so)
  was run in desktop Chrome against real cameras, with the browser made to say it cannot play H.265: pressing
  Quality kept the smaller picture playing in the same player, showed the line, hid Quality and moved the focus
  to the next control; a camera opened with HD remembered went to the smaller picture; the TV layout did the
  same; and with nothing overridden HD played as before with no line. Not seen: a browser that really cannot play
  H.265, a real TV, a phone. The two backstops (an empty playing picture, decode failures) have no test, because
  `hc-player` cannot be loaded outside a browser.
