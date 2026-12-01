// Package streams names each camera's video streams and builds the camera addresses the video engine reads them from.
package streams

import (
	"net"
	"net/url"
	"strconv"

	"argus/internal/config"
	"argus/internal/engine"
)

// UnreachableHost stands in for a camera with no known address. It never resolves, so nothing is contacted.
const UnreachableHost = "camera-unreachable.invalid"

// SD returns the name of a camera's small stream.
func SD(cameraID string) string { return cameraID + "_sd" }

// HD returns the name of a camera's sharp stream.
func HD(cameraID string) string { return cameraID + "_hd" }

// Address returns the address of one of a camera's streams, without the sign-in: path is RTSPPathSD or RTSPPathHD.
func Address(cfg *config.Config, host, path string) string {
	u := url.URL{Scheme: "rtsp", Host: net.JoinHostPort(host, strconv.Itoa(cfg.RTSPPort)), Path: path}
	return u.String()
}

// Sources lists the video sources for cams, a small and a sharp one each. A camera with no address
// gets UnreachableHost, so its stream stays listed but nothing is contacted.
func Sources(cfg *config.Config, cams []config.Camera) []engine.Stream {
	var out []engine.Stream
	for _, c := range cams {
		host := c.IP
		if host == "" {
			host = UnreachableHost
		}
		for _, v := range []struct{ name, path string }{{SD(c.ID), cfg.RTSPPathSD}, {HD(c.ID), cfg.RTSPPathHD}} {
			src := url.URL{
				Scheme: "rtsp",
				User:   url.UserPassword(cfg.Username, cfg.Password),
				Host:   net.JoinHostPort(host, strconv.Itoa(cfg.RTSPPort)),
				Path:   v.path,
			}
			out = append(out, engine.Stream{Name: v.name, URL: src.String()})
		}
	}
	return out
}
