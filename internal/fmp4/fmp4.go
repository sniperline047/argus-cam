// Package fmp4 reads the structure of a fragmented MP4 stream, as the video engine sends it, and reports the size
// of each video frame and whether it is a keyframe. It never decodes video and skips the frame data itself.
package fmp4

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

// MaxSamples is the most frames one fragment may list, counted over all its frame lists; more is treated as damage.
const MaxSamples = 1000

// MaxBareSamples is the most frames a frame list may claim when it carries no per-frame fields, since such a list
// costs nothing to write but a slice entry per frame to read.
const MaxBareSamples = 64

// MaxHeaderBox is the largest moov or moof box read into memory; anything bigger is treated as damage.
const MaxHeaderBox = 4 << 20

// Sample is one video frame: its encoded size in bytes, whether it can be decoded on its own (a keyframe), and its
// decode time and duration in the track's own time units (Reader.Timescale per second).
type Sample struct {
	Size     int
	Sync     bool
	DTS      uint64
	Duration uint32
}

type defaults struct {
	size     uint32
	flags    uint32
	duration uint32
}

// Reader walks a fragmented MP4 stream box by box.
type Reader struct {
	r         *counter
	video     uint32
	found     bool
	trex      map[uint32]defaults
	timescale map[uint32]uint32
	nextDTS   uint64
}

type counter struct {
	r io.Reader
	n int64
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// NewReader returns a Reader for r.
func NewReader(r io.Reader) *Reader {
	return &Reader{r: &counter{r: r}, trex: map[uint32]defaults{}, timescale: map[uint32]uint32{}}
}

// Timescale is how many time units the video track counts per second, from the track list; 0 before it is read.
func (r *Reader) Timescale() uint32 { return r.timescale[r.video] }

// Ticks turns n units of a track's timescale into a duration exactly, in whole nanoseconds rounded down, without
// going through floating point.
func Ticks(n uint64, timescale uint32) time.Duration {
	ts := uint64(timescale)
	secs, rest := n/ts, n%ts
	if secs > uint64(math.MaxInt64/int64(time.Second)) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(secs)*time.Second + time.Duration(rest*uint64(time.Second)/ts)
}

// Info is what Measure found in a whole file.
type Info struct {
	// Length is the video's play length: from the first frame's decode time to the end of the last frame.
	Length time.Duration
	// Frames is the number of video frames.
	Frames int
	// Complete is how many bytes from the start hold the header and only whole fragments (a fragment's header and
	// all its data); a file cut there plays to its last whole frame.
	Complete int64
}

// Measure reads a fragmented MP4 file to its end. A cut-short final fragment is not counted and is not an error.
func Measure(src io.Reader) (Info, error) {
	r := NewReader(src)
	var info Info
	var first, last uint64
	seen, header := false, false
	pending := []Sample(nil)
	for {
		typ, body, err := r.box()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return info, err
		}
		switch typ {
		case "moov":
			r.parseMoov(body)
			header, pending = true, nil
			info.Complete = r.r.n
		case "moof":
			if !r.found {
				return info, errors.New("fmp4: a fragment came before the track list")
			}
			samples, err := r.parseMoof(body)
			if err != nil {
				return info, err
			}
			pending = samples
		case "mdat":
			if !header {
				continue
			}
			for _, s := range pending {
				if !seen {
					first, seen = s.DTS, true
				}
				last = max(last, s.DTS+uint64(s.Duration))
				info.Frames++
			}
			pending = nil
			info.Complete = r.r.n
		}
	}
	if ts := r.Timescale(); seen && ts > 0 && last > first {
		info.Length = Ticks(last-first, ts)
	}
	return info, nil
}

// Next returns the video samples of the next fragment, reading past everything else. It returns io.EOF at the end
// of the stream.
func (r *Reader) Next() ([]Sample, error) {
	for {
		typ, body, err := r.box()
		if err != nil {
			return nil, err
		}
		switch typ {
		case "moov":
			r.parseMoov(body)
		case "moof":
			if !r.found {
				return nil, errors.New("fmp4: a fragment came before the track list")
			}
			return r.parseMoof(body)
		}
	}
}

// box reads one top-level box. moov and moof are returned whole; any other box is skipped and returned empty.
func (r *Reader) box() (string, []byte, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r.r, hdr[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return "", nil, io.EOF
		}
		return "", nil, err
	}
	size := uint64(binary.BigEndian.Uint32(hdr[:4]))
	typ := string(hdr[4:8])
	head := uint64(8)
	switch size {
	case 1:
		var ext [8]byte
		if _, err := io.ReadFull(r.r, ext[:]); err != nil {
			return "", nil, io.EOF
		}
		size, head = binary.BigEndian.Uint64(ext[:]), 16
		if size > math.MaxInt64 {
			return "", nil, fmt.Errorf("fmp4: box %q has an impossible size", typ)
		}
	case 0:
		return "", nil, io.EOF
	}
	if size < head {
		return "", nil, fmt.Errorf("fmp4: box %q has an impossible size", typ)
	}
	n := size - head
	if typ != "moov" && typ != "moof" {
		if _, err := io.CopyN(io.Discard, r.r, int64(n)); err != nil {
			return "", nil, io.EOF
		}
		return typ, nil, nil
	}
	if n > MaxHeaderBox {
		return "", nil, fmt.Errorf("fmp4: box %q is too large", typ)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r.r, body); err != nil {
		return "", nil, io.EOF
	}
	return typ, body, nil
}

// children calls fn for each box inside b.
func children(b []byte, fn func(typ string, body []byte)) {
	for len(b) >= 8 {
		size := int(binary.BigEndian.Uint32(b[:4]))
		typ := string(b[4:8])
		head := 8
		if size == 1 && len(b) >= 16 {
			big := binary.BigEndian.Uint64(b[8:16])
			if big > uint64(len(b)) {
				return
			}
			size, head = int(big), 16
		}
		if size < head || size > len(b) {
			return
		}
		fn(typ, b[head:size])
		b = b[size:]
	}
}

func u32(b []byte, at int) (uint32, bool) {
	if at < 0 || at+4 > len(b) {
		return 0, false
	}
	return binary.BigEndian.Uint32(b[at:]), true
}

func (r *Reader) parseMoov(moov []byte) {
	r.found, r.video = false, 0
	var first uint32
	children(moov, func(typ string, body []byte) {
		switch typ {
		case "trak":
			id, vide, ts := trackInfo(body)
			r.timescale[id] = ts
			if first == 0 {
				first = id
			}
			if vide && !r.found {
				r.video, r.found = id, true
			}
		case "mvex":
			children(body, func(typ string, trex []byte) {
				if typ != "trex" {
					return
				}
				id, ok1 := u32(trex, 4)
				duration, _ := u32(trex, 12)
				size, ok2 := u32(trex, 16)
				flags, ok3 := u32(trex, 20)
				if ok1 && ok2 && ok3 {
					r.trex[id] = defaults{size: size, flags: flags, duration: duration}
				}
			})
		}
	})
	if !r.found && first != 0 {
		r.video, r.found = first, true
	}
}

func trackInfo(trak []byte) (id uint32, video bool, timescale uint32) {
	children(trak, func(typ string, body []byte) {
		switch typ {
		case "tkhd":
			at := 12
			if len(body) > 0 && body[0] == 1 {
				at = 20
			}
			id, _ = u32(body, at)
		case "mdia":
			children(body, func(typ string, box []byte) {
				switch {
				case typ == "hdlr" && len(box) >= 12 && string(box[8:12]) == "vide":
					video = true
				case typ == "mdhd":
					at := 12
					if len(box) > 0 && box[0] == 1 {
						at = 20
					}
					timescale, _ = u32(box, at)
				}
			})
		}
	})
	return id, video, timescale
}

func (r *Reader) parseMoof(moof []byte) ([]Sample, error) {
	var out []Sample
	var bad error
	children(moof, func(typ string, traf []byte) {
		if typ != "traf" || bad != nil {
			return
		}
		var track uint32
		base := r.nextDTS
		def := defaults{}
		children(traf, func(typ string, body []byte) {
			switch typ {
			case "tfhd":
				flags, _ := u32(body, 0)
				flags &= 0xffffff
				track, _ = u32(body, 4)
				def = r.trex[track]
				at := 8
				if flags&0x01 != 0 {
					at += 8
				}
				if flags&0x02 != 0 {
					at += 4
				}
				if flags&0x08 != 0 {
					def.duration, _ = u32(body, at)
					at += 4
				}
				if flags&0x10 != 0 {
					def.size, _ = u32(body, at)
					at += 4
				}
				if flags&0x20 != 0 {
					def.flags, _ = u32(body, at)
				}
			case "tfdt":
				if len(body) > 0 && body[0] == 1 && len(body) >= 12 {
					base = binary.BigEndian.Uint64(body[4:12])
				} else if v, ok := u32(body, 4); ok {
					base = uint64(v)
				}
			case "trun":
				if track != r.video {
					return
				}
				samples, err := parseTrun(body, def, base)
				if err != nil {
					bad = err
					return
				}
				if len(out)+len(samples) > MaxSamples {
					bad = errors.New("fmp4: a fragment lists too many frames")
					return
				}
				out = append(out, samples...)
				for _, x := range samples {
					base = x.DTS + uint64(x.Duration)
				}
				r.nextDTS = base
			}
		})
	})
	return out, bad
}

func parseTrun(b []byte, def defaults, dts uint64) ([]Sample, error) {
	flags, ok := u32(b, 0)
	count, ok2 := u32(b, 4)
	if !ok || !ok2 {
		return nil, errors.New("fmp4: a fragment's frame list is cut short")
	}
	flags &= 0xffffff
	at := 8
	if flags&0x01 != 0 {
		at += 4
	}
	firstFlags, hasFirst := uint32(0), flags&0x04 != 0
	if hasFirst {
		firstFlags, _ = u32(b, at)
		at += 4
	}
	per := 0
	for _, bit := range []uint32{0x100, 0x200, 0x400, 0x800} {
		if flags&bit != 0 {
			per += 4
		}
	}
	if count > MaxSamples || per == 0 && count > MaxBareSamples {
		return nil, errors.New("fmp4: a fragment lists too many frames")
	}
	if per > 0 && int(count) > (len(b)-at)/per {
		return nil, errors.New("fmp4: a fragment's frame list is cut short")
	}
	out := make([]Sample, 0, count)
	for i := 0; i < int(count); i++ {
		size, sflags, dur := def.size, def.flags, def.duration
		if flags&0x100 != 0 {
			dur, _ = u32(b, at)
			at += 4
		}
		if flags&0x200 != 0 {
			size, _ = u32(b, at)
			at += 4
		}
		if flags&0x400 != 0 {
			sflags, _ = u32(b, at)
			at += 4
		}
		if flags&0x800 != 0 {
			at += 4
		}
		if i == 0 && hasFirst {
			sflags = firstFlags
		}
		out = append(out, Sample{Size: int(size), Sync: sflags&0x00010000 == 0, DTS: dts, Duration: dur})
		dts += uint64(dur)
	}
	return out, nil
}

// Spotter follows the top-level boxes of a stream as its bytes go by and calls Found once, at the start of the
// first fragment (moof): the moment video starts to arrive, as opposed to the stream's header. It never fails;
// on a box it cannot follow it stops looking.
type Spotter struct {
	Found func()
	hdr   [16]byte
	n     int
	skip  uint64
	done  bool
}

// Write looks at p; it always takes all of it.
func (s *Spotter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 && !s.done {
		if s.skip > 0 {
			k := min(s.skip, uint64(len(p)))
			s.skip -= k
			p = p[k:]
			continue
		}
		k := copy(s.hdr[s.n:8], p)
		if s.n < 8 {
			s.n += k
			p = p[k:]
			if s.n < 8 {
				break
			}
		}
		size, head := uint64(binary.BigEndian.Uint32(s.hdr[:4])), uint64(8)
		if size == 1 {
			k := copy(s.hdr[s.n:16], p)
			s.n += k
			p = p[k:]
			if s.n < 16 {
				break
			}
			size, head = binary.BigEndian.Uint64(s.hdr[8:16]), 16
		}
		if string(s.hdr[4:8]) == "moof" {
			s.done = true
			if s.Found != nil {
				s.Found()
			}
			break
		}
		if size < head {
			s.done = true
			break
		}
		s.skip, s.n = size-head, 0
	}
	return total, nil
}
