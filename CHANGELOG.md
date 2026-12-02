# Changelog

What changed in each version of Argus, newest first, in the shape of
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## Unreleased

### Added

- The Recording screen shows an admin when the last clip was uploaded to the cloud and how many are waiting.

### Removed

- The numbered `CAMERA_1_...` lines in the settings file. They are no longer read; cameras are added in the app, under Settings, Cameras.
- The Tuya ID of a camera, which was stored and never used.
- Router groups: the `ROUTER_1_...` lines, the link from a camera to a router, and the single "Wi-Fi is down" event and alert for all cameras behind one router. Each camera that goes offline or comes back is now its own event and alert.

## 0.3.0 - 2026-12-01

The first public version.

### Added

- Live view of every camera, with sound, in layouts for a phone, a wide screen and a TV with a remote (`?tv=1`).
- Cameras are added, given a new address and removed in the app. The hub can look for cameras on the home network,
  and tests each one (it answers, it accepts the sign-in, both video streams are there) before it is saved.
- Cameras are followed by hardware address when the router gives them a new address.
- Recording in one-minute segments, always or only on motion, in a loop with an equal share of the space for each
  camera. Recordings are watched on a timeline in the page.
- Cloud backup of motion clips to any S3-compatible storage. Every clip is locked on the hub with the owner's
  public key before it is uploaded, with the commands `cloud test`, `keygen`, `keynumber`, `lock` and `unlock`.
- Devices and roles: a new device waits with a 4-digit code until an admin approves it as a viewer or an admin.
  The `devices` command manages them without the page.
- Remote access through Tailscale only, with the app as its own device on the network and no open ports.
- The home-network check: camera passwords are used only while the hub can tell it is at home.
- Alerts for movement and for cameras going offline and coming back, shown in Activity and optionally sent to ntfy
  or a webhook, with quiet hours.
- Pan and tilt for cameras that support it, for admins, with a switch to turn it off altogether.
- A device that cannot play the sharp picture keeps showing the smaller one, and says so.
- The maintenance door: admin devices can reach the hub's SSH server through the app's Tailscale name.
- `argus-door`, the spare way in: a separate small program for the day the app itself will not start.
- A one-line fix for go2rtc v1.9.15, which could crash when a recording request ended, and a script that builds
  the engine with it.
- Automated checks: formatting, `go vet`, the Go tests and the page's tests with coverage floors, and builds for
  this machine and for linux/arm64.
