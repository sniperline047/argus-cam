package cameras

import "argus/internal/config"

// MissesBeforeLost is how many rounds in a row a camera must miss before it is reported as quiet.
const MissesBeforeLost = 2

// Presence remembers which cameras have gone quiet. One missed round is forgiven, because a single
// discovery answer can get lost on Wi-Fi. The zero value is ready to use.
type Presence struct {
	misses map[string]int
}

// Observe records one round of answers and returns the cameras that just went quiet or came back.
func (p *Presence) Observe(cams []config.Camera, found map[string]string) (lost, back []config.Camera) {
	if p.misses == nil {
		p.misses = map[string]int{}
	}
	for _, c := range cams {
		if _, ok := found[Key(c)]; ok {
			if p.misses[c.ID] >= MissesBeforeLost {
				back = append(back, c)
			}
			p.misses[c.ID] = 0
			continue
		}
		p.misses[c.ID]++
		if p.misses[c.ID] == MissesBeforeLost {
			lost = append(lost, c)
		}
	}
	return lost, back
}

// Assume counts camera id as already lost, for a camera reported offline before the app restarted.
func (p *Presence) Assume(id string) {
	if p.misses == nil {
		p.misses = map[string]int{}
	}
	p.misses[id] = MissesBeforeLost
}

// Keep forgets every camera whose id is not in ids, for when cameras are removed from the list.
func (p *Presence) Keep(ids map[string]bool) {
	for id := range p.misses {
		if !ids[id] {
			delete(p.misses, id)
		}
	}
}

// Answering counts the cameras that appear in found, keyed by Key.
func Answering(cams []config.Camera, found map[string]string) int {
	n := 0
	for _, c := range cams {
		if _, ok := found[Key(c)]; ok {
			n++
		}
	}
	return n
}

// Moved updates cams from found, which maps hardware addresses to network addresses, and returns the
// cameras that changed. A camera that was not found loses its address when another device now holds it.
func Moved(cams []config.Camera, found map[string]string) []config.Camera {
	taken := map[string]bool{}
	for _, ip := range found {
		taken[ip] = true
	}
	var changed []config.Camera
	for i := range cams {
		c := &cams[i]
		if c.MAC == "" {
			continue
		}
		next := c.IP
		if ip, ok := found[c.MAC]; ok {
			next = ip
		} else if taken[c.IP] {
			next = ""
		}
		if next != c.IP {
			c.IP = next
			changed = append(changed, *c)
		}
	}
	return changed
}
