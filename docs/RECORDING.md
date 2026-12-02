# Recording and cloud backup

How recording works, where the files go, and how motion clips are locked before they leave the house. For the
everyday version, see the [README](../README.md#living-with-it).

## Switching it on

Recording is off until an admin switches it on in the page, under Settings, Recording: **Off**, **Always** or
**Motion only**, with a switch for each camera. (Through the API that is `PUT /api/settings`, `recording.mode`
`always` or `motion`, and each camera's `recording` switch.) Switching recording off keeps what was recorded up to
that moment.

Motion alerts are off for every camera until switched on. Motion is guessed from frame sizes, not from the picture.

## Where the files go

Segments of about one minute go to
`<state folder>/recordings/<camera>/<local day>/<first frame in UTC, ms>-<length in ms>ms.mp4`, for example
`cam1/2026-11-30/20261130T040000.250Z-58750ms.mp4`. Each is a complete MP4 that plays on its own.

Consecutive segments overlap by about 1 to 3 seconds on every camera, so the camera connection stays open from one
segment to the next; the API's `skip` says how much to skip. A file that goes missing from the drive is dropped
from the list and the space figures when it is next opened, or within 10 minutes.

## How much is kept

Recording is a loop. `recording.capGB` (default `RECORD_MAX_GB`, else 20) is split equally between the cameras, and
when a camera's share is full its own oldest files are deleted. There is no time limit.

`GET /api/recordings/status` tells an admin per camera how long its share holds at its recent rate
(`holdsSeconds`); a viewer is never given the space or retention figures. A change of `capGB` above what the drive
can hold is refused with the largest value allowed.

## Cloud backup of motion clips

Motion clips are uploaded only when cloud storage is set up: any S3-compatible storage, through the `CLOUD_*`
settings. To check the settings once they are filled in:

```
./bin/argus -env .env cloud test
```

It uploads and deletes a tiny file.

On the Recording screen, under Cloud backup, an admin sees when the last clip was uploaded and how many are waiting.

The uploader has been tested against a stand-in storage server only. It has not been run against a real storage
service yet.

### Clips are locked before they are uploaded

Every clip is locked (encrypted) on the hub before it is uploaded, so the storage company cannot watch it. The hub
holds only a locking key; the unlocking key stays with the owner. Set it up once, on your own computer, not on the
hub:

```
./bin/argus cloud keygen -out argus-unlocking-key.txt
```

It writes the unlocking key (one line, a file only you can read; it never replaces an existing file) and prints a
`CLOUD_ENCRYPT_PUBLIC_KEY=...` line and the key number of the pair, for example `3F9A-0C21-77BE-45D0`. Paste the
line into the hub's settings file.

- The locking key cannot open clips, but keep it private all the same: anyone who has it could make clips that look
  as if they came from your cameras.
- Copy the unlocking key into your password manager, with its key number beside it.
- If the unlocking key is lost, the uploaded clips can never be opened again; whoever has it can open them all.

### Try the pair once

Before you trust the pair with footage, try it once, still on your own computer and before you delete the key file.
Lock any small file with the line you pasted into the hub, then unlock it with the key you kept:

```
echo "trial" > trial.txt
./bin/argus cloud lock -to 'CLOUD_ENCRYPT_PUBLIC_KEY=argus-lock-v1:...' trial.txt
./bin/argus cloud unlock -key argus-unlocking-key.txt -out trial-unlocked.txt trial.txt.enc
```

If the last command answers `Unlocked trial.txt.enc into trial-unlocked.txt`, the two keys belong together; a key of
another pair is refused, and the refusal names both key numbers. Then delete the key file and the trial files.

Later, to check the hub itself: its log line at start and `./bin/argus -env .env cloud test` both show the key
number the hub locks with, and `./bin/argus cloud keynumber -key argus-unlocking-key.txt` shows the number of an
unlocking key without unlocking anything. The two numbers must be the same; if they are not, the hub is locking
clips that your key cannot open.

### Watching a locked clip

Locked clips are stored under their usual name plus `.enc`. To watch one, download it and run:

```
./bin/argus cloud unlock -key argus-unlocking-key.txt 20261130T040000.250Z-58750ms.mp4.enc
```

- The key file must be readable by you alone (`chmod 600`). Without `-key` the unlocking key is piped in on
  standard input (`your-password-manager-command | ./bin/argus cloud unlock FILE.enc`); it is never taken from the
  command line and never typed or pasted at the keyboard, where it would stay on the screen.
- The clip is written beside the locked file, under the name the hub locked it under (the last part of it, never
  its folders), and the whole name with camera and day is printed; `-out FILE` chooses another place.
- A locked file that is not called what it was locked as is refused, because that is how a clip swapped or
  relabelled in the storage shows; if you renamed or moved the file yourself, add `-renamed`. When the file sits in
  a plain download folder only the file name can be compared, and the command says so.
- An existing file is never replaced. A locked file that was changed, cut short or locked with another key is
  refused and nothing is kept; while a clip is being unlocked it is called `<name>.part`, which is never a whole
  clip, and a `.part` file left by a run that was stopped is cleared by the next run.

None of `keygen`, `keynumber`, `lock` and `unlock` needs a settings file. With cloud storage set up and no
`CLOUD_ENCRYPT_PUBLIC_KEY`, the app refuses to start; `CLOUD_ENCRYPT=off` uploads clips unlocked on purpose. The
names and sizes of the uploaded files are not hidden, and clips uploaded before the key was set stay as they were.

The format of a locked file is described byte by byte in [ARCHITECTURE.md](ARCHITECTURE.md).
