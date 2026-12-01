package fmp4_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"argus/internal/fmp4"
)

func box(typ string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	out := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(out, uint32(8+len(body)))
	copy(out[4:], typ)
	return append(out, body...)
}

func u32s(vals ...uint32) []byte {
	out := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.BigEndian.PutUint32(out[4*i:], v)
	}
	return out
}

func trak(id uint32, handler string) []byte {
	tkhd := box("tkhd", u32s(0, 0, 0, id, 0))
	hdlr := box("hdlr", u32s(0, 0), []byte(handler), u32s(0, 0, 0))
	return box("trak", tkhd, box("mdia", hdlr))
}

// fragment is a moof and mdat the way go2rtc writes them: one frame, size and flags in tfhd, a data offset in trun.
func fragment(track, size uint32, key bool) []byte {
	flags := uint32(0x1010000)
	if key {
		flags = 0x2000000
	}
	tfhd := box("tfhd", u32s(0x020038, track, 1000, size, flags))
	trun := box("trun", u32s(0x000001, 1, 0))
	moof := box("moof", box("mfhd", u32s(0, 1)), box("traf", tfhd, box("tfdt", u32s(0, 0)), trun))
	return append(moof, box("mdat", make([]byte, size))...)
}

func stream(frames ...[]byte) []byte {
	moov := box("moov", box("mvhd", make([]byte, 100)), trak(1, "vide"), trak(2, "soun"),
		box("mvex", box("trex", u32s(0, 1, 1, 0, 0, 0)), box("trex", u32s(0, 2, 1, 0, 0, 0))))
	out := append(box("ftyp", []byte("isom")), moov...)
	for _, f := range frames {
		out = append(out, f...)
	}
	return out
}

func TestReadsVideoFrameSizesAndKeyframes(t *testing.T) {
	data := stream(fragment(1, 5000, true), fragment(2, 160, true), fragment(1, 700, false), fragment(1, 650, false))
	r := fmp4.NewReader(bytes.NewReader(data))
	var got []fmp4.Sample
	for {
		s, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, s...)
	}
	want := []fmp4.Sample{{Size: 5000, Sync: true}, {Size: 700, Sync: false}, {Size: 650, Sync: false}}
	if len(got) != len(want) {
		t.Fatalf("samples = %v, want %v (audio left out)", got, want)
	}
	for i := range want {
		if got[i].Size != want[i].Size || got[i].Sync != want[i].Sync {
			t.Errorf("sample %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestPerSampleSizesAndFlagsInTrun(t *testing.T) {
	tfhd := box("tfhd", u32s(0x020000, 1))
	trun := box("trun", u32s(0x000E05, 3, 0, 0x2000000, 400, 0x1010000, 0, 300, 0x1010000, 0, 250, 0x1010000, 0))
	moof := box("moof", box("traf", tfhd, trun))
	data := stream(append(moof, box("mdat", make([]byte, 850))...))
	s, err := fmp4.NewReader(bytes.NewReader(data)).Next()
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 3 || s[0] != (fmp4.Sample{Size: 400, Sync: true}) || s[1] != (fmp4.Sample{Size: 300, Sync: false}) || s[2] != (fmp4.Sample{Size: 250, Sync: false}) {
		t.Errorf("samples = %+v", s)
	}
}

func TestDamageIsAnErrorNotAPanic(t *testing.T) {
	cases := map[string][]byte{
		"fragment before track list": fragment(1, 10, true),
		"huge moof":                  append(u32s(fmp4.MaxHeaderBox+100), []byte("moof")...),
		"impossible size":            append(u32s(4), []byte("moof")...),
		"trun count too big":         stream(box("moof", box("traf", box("tfhd", u32s(0, 1)), box("trun", u32s(0x200, 50000))))),
	}
	for name, data := range cases {
		r := fmp4.NewReader(bytes.NewReader(data))
		var err error
		for range 10 {
			if _, err = r.Next(); err != nil {
				break
			}
		}
		if err == nil || errors.Is(err, io.EOF) && name != "huge moof" {
			if !(errors.Is(err, io.EOF) && strings.Contains(name, "huge")) {
				t.Errorf("%s: %v, want an error", name, err)
			}
		}
	}
	if _, err := fmp4.NewReader(bytes.NewReader(stream()[:10])).Next(); !errors.Is(err, io.EOF) {
		t.Errorf("a cut-off stream: %v, want EOF", err)
	}
}

func box64(typ string, body []byte) []byte {
	out := make([]byte, 16, 16+len(body))
	binary.BigEndian.PutUint32(out, 1)
	copy(out[4:], typ)
	binary.BigEndian.PutUint64(out[8:], uint64(16+len(body)))
	return append(out, body...)
}

func rawBox(size uint32, typ string, body []byte) []byte {
	out := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(out, size)
	copy(out[4:], typ)
	return append(out, body...)
}

func readAll(t *testing.T, data []byte, limit int) ([]fmp4.Sample, error) {
	t.Helper()
	r := fmp4.NewReader(bytes.NewReader(data))
	var got []fmp4.Sample
	for i := 0; i < limit; i++ {
		s, err := r.Next()
		if err != nil {
			return got, err
		}
		got = append(got, s...)
	}
	t.Fatalf("still reading after %d calls: an endless loop", limit)
	return nil, nil
}

func TestEverySizeForm(t *testing.T) {
	good := fragment(1, 700, false)
	for name, tc := range map[string]struct {
		data    []byte
		samples int
		clean   bool
	}{
		"64-bit size on a skipped box": {stream(box64("free", make([]byte, 40)), good), 1, true},
		"64-bit size on moof":          {stream(append(box64("moof", box("traf", box("tfhd", u32s(0x020010, 1, 900)), box("trun", u32s(0, 1)))), box("mdat", make([]byte, 900))...)), 1, true},
		"size 0 means to the end":      {stream(good, rawBox(0, "mdat", make([]byte, 50))), 1, true},
		"size below the header":        {stream(good, rawBox(7, "free", nil), good), 1, false},
		"64-bit size below the header": {stream(good, func() []byte { b := box64("free", nil); binary.BigEndian.PutUint64(b[8:], 15); return b }()), 1, false},
		"size past the end of input":   {stream(good, rawBox(1<<30, "mdat", make([]byte, 10))), 1, true},
		"64-bit size past every limit": {stream(good, func() []byte { b := box64("mdat", nil); binary.BigEndian.PutUint64(b[8:], 1<<63+5); return b }()), 1, false},
		"header box past the end":      {stream(good, rawBox(5000, "moof", make([]byte, 20))), 1, true},
	} {
		got, err := readAll(t, tc.data, 100)
		if len(got) != tc.samples {
			t.Errorf("%s: %d samples before stopping, want %d", name, len(got), tc.samples)
		}
		if tc.clean && !errors.Is(err, io.EOF) {
			t.Errorf("%s: %v, want a clean end", name, err)
		}
		if !tc.clean && (err == nil || errors.Is(err, io.EOF)) {
			t.Errorf("%s: %v, want an error", name, err)
		}
	}
}

func TestChildBoxesLargerThanTheirParent(t *testing.T) {
	tfhd := box("tfhd", u32s(0x020010, 1, 600))
	trun := box("trun", u32s(0, 1))
	tooBig := append(u32s(1000), []byte("traf")...)
	moof := box("moof", tooBig, box("traf", tfhd, trun))
	got, err := readAll(t, stream(moof), 10)
	if !errors.Is(err, io.EOF) || len(got) != 0 {
		t.Errorf("a child larger than its parent: %v, %v; want the fragment read as empty and a clean end", got, err)
	}
	inner := box("moof", box("traf", append(u32s(100), []byte("tfhd")...), trun))
	if _, err := readAll(t, stream(inner), 10); !errors.Is(err, io.EOF) {
		t.Errorf("a tfhd claiming more than its traf: %v", err)
	}
}

func TestEveryCutOfAValidStream(t *testing.T) {
	data := stream(fragment(1, 3000, true), fragment(2, 100, true), fragment(1, 400, false))
	full, err := readAll(t, data, 100)
	if !errors.Is(err, io.EOF) || len(full) != 2 {
		t.Fatalf("the whole sample: %v, %v", full, err)
	}
	for cut := 0; cut <= len(data); cut++ {
		got, err := readAll(t, data[:cut], 100)
		if err == nil {
			t.Fatalf("cut at %d: no end reported", cut)
		}
		if len(got) > len(full) {
			t.Errorf("cut at %d: %d samples from a shorter stream", cut, len(got))
		}
		for i := range got {
			if got[i] != full[i] {
				t.Errorf("cut at %d: sample %d = %+v, want %+v", cut, i, got[i], full[i])
			}
		}
	}
}

func TestTfhdAndTrunFlagCombinations(t *testing.T) {
	const key, other = 0x2000000, 0x1010000
	for name, tc := range map[string]struct {
		tfhd []byte
		trun []byte
		want []fmp4.Sample
	}{
		"defaults from trex only": {u32s(0x020000, 1), u32s(0, 2), []fmp4.Sample{{Size: 0, Sync: true}, {Size: 0, Sync: true}}},
		"base offset, description, duration, size, flags": {
			u32s(0x00003B, 1, 0, 0, 7, 33, 512, other), u32s(0, 1), []fmp4.Sample{{Size: 512, Sync: false}}},
		"default size only":  {u32s(0x000010, 1, 800), u32s(0, 1), []fmp4.Sample{{Size: 800, Sync: true}}},
		"default flags only": {u32s(0x000020, 1, other), u32s(0, 1), []fmp4.Sample{{Size: 0, Sync: false}}},
		"first-sample flags override": {u32s(0x000030, 1, 300, other), u32s(0x000005, 3, 99, key),
			[]fmp4.Sample{{Size: 300, Sync: true}, {Size: 300, Sync: false}, {Size: 300, Sync: false}}},
		"per-sample sizes": {u32s(0x000020, 1, other), u32s(0x000201, 2, 0, 111, 222),
			[]fmp4.Sample{{Size: 111, Sync: false}, {Size: 222, Sync: false}}},
		"per-sample flags": {u32s(0x000010, 1, 50), u32s(0x000400, 2, key, other),
			[]fmp4.Sample{{Size: 50, Sync: true}, {Size: 50, Sync: false}}},
		"every per-sample field": {u32s(0x000000, 1), u32s(0x000F01, 2, 0, 10, 100, other, 0, 10, 200, key, 0),
			[]fmp4.Sample{{Size: 100, Sync: false}, {Size: 200, Sync: true}}},
		"first-sample flags with per-sample flags": {u32s(0x000000, 1), u32s(0x000604, 2, key, 100, other, 200, other),
			[]fmp4.Sample{{Size: 100, Sync: true}, {Size: 200, Sync: false}}},
		"zero samples": {u32s(0x000010, 1, 900), u32s(0x000001, 0, 0), nil},
	} {
		moof := box("moof", box("traf", box("tfhd", tc.tfhd), box("trun", tc.trun)))
		got, err := readAll(t, stream(moof), 10)
		if !errors.Is(err, io.EOF) {
			t.Errorf("%s: %v", name, err)
		}
		if len(got) != len(tc.want) {
			t.Errorf("%s: samples %+v, want %+v", name, got, tc.want)
			continue
		}
		for i := range got {
			if got[i].Size != tc.want[i].Size || got[i].Sync != tc.want[i].Sync {
				t.Errorf("%s: sample %d = %+v, want %+v", name, i, got[i], tc.want[i])
			}
		}
	}
}

func TestTrexDefaultsAndSyncFlag(t *testing.T) {
	moov := box("moov", trak(7, "vide"), box("mvex", box("trex", u32s(0, 7, 1, 0, 1234, 0x1010000))))
	frag := box("moof", box("traf", box("tfhd", u32s(0x020000, 7)), box("trun", u32s(0, 1))))
	got, err := readAll(t, append(moov, frag...), 10)
	if !errors.Is(err, io.EOF) || len(got) != 1 || got[0] != (fmp4.Sample{Size: 1234, Sync: false}) {
		t.Errorf("trex defaults: %+v, %v", got, err)
	}
	for flags, sync := range map[uint32]bool{0: true, 0x2000000: true, 0x1010000: false, 0x10000: false, 0x00ff0000: false, 0xfffeffff: true} {
		f := box("moof", box("traf", box("tfhd", u32s(0x000030, 1, 10, flags)), box("trun", u32s(0, 1))))
		got, _ := readAll(t, stream(f), 10)
		if len(got) != 1 || got[0].Sync != sync {
			t.Errorf("sample flags %#x: %+v, want sync %v", flags, got, sync)
		}
	}
}

const maxBare = fmp4.MaxBareSamples

func TestHugeSampleCounts(t *testing.T) {
	for name, trun := range map[string][]byte{
		"per-sample sizes promised, none given": u32s(0x200, 1<<31),
		"count past the limit":                  u32s(0, 100001),
		"bare count past the small limit":       u32s(0, maxBare+1),
		"sizes given for more than 1000":        append(u32s(0x200, 1001), make([]byte, 4*1001)...),
		"count near the top of 32 bits":         u32s(0, 0xffffffff),
		"data offset then nothing":              u32s(0x205, 10),
	} {
		moof := box("moof", box("traf", box("tfhd", u32s(0x020010, 1, 5)), box("trun", trun)))
		got, err := readAll(t, stream(moof), 10)
		if err == nil || errors.Is(err, io.EOF) {
			t.Errorf("%s: %d samples, %v; want an error", name, len(got), err)
		}
	}
	moof := box("moof", box("traf", box("tfhd", u32s(0x020010, 1, 5)), box("trun", u32s(0, maxBare))))
	got, err := readAll(t, stream(moof), 10)
	if !errors.Is(err, io.EOF) || len(got) != maxBare {
		t.Errorf("%d frames sharing the default size: %d, %v", maxBare, len(got), err)
	}
	full := append(u32s(0x200, 1000), make([]byte, 4*1000)...)
	split := box("moof", box("traf", box("tfhd", u32s(0x020010, 1, 5)), box("trun", full), box("trun", append(u32s(0x200, 1), 0, 0, 0, 5))))
	if got, err := readAll(t, stream(split), 10); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("1001 frames over two frame lists in one fragment: %d, %v; want an error", len(got), err)
	}
}

func TestOnlyTheVideoTrackCounts(t *testing.T) {
	moov := box("moov", trak(3, "soun"), trak(5, "meta"), trak(9, "vide"), trak(11, "vide"))
	var data []byte
	data = append(data, moov...)
	for _, track := range []uint32{3, 5, 9, 11, 9} {
		data = append(data, fragment(track, 100*track, track == 9)...)
	}
	got, err := readAll(t, data, 20)
	if !errors.Is(err, io.EOF) || len(got) != 2 || got[0].Size != 900 || got[1].Size != 900 {
		t.Errorf("samples = %+v, %v; want only the first video track's two frames", got, err)
	}
	noVideo := append(box("moov", trak(4, "soun"), trak(6, "soun")), fragment(4, 77, true)...)
	got, err = readAll(t, noVideo, 10)
	if !errors.Is(err, io.EOF) || len(got) != 1 || got[0].Size != 77 {
		t.Errorf("with no video track the first track is used: %+v, %v", got, err)
	}
	v1 := box("tkhd", []byte{1, 0, 0, 0}, make([]byte, 16), u32s(42))
	moov1 := box("moov", box("trak", v1, box("mdia", box("hdlr", u32s(0, 0), []byte("vide"), u32s(0, 0, 0)))))
	got, err = readAll(t, append(moov1, fragment(42, 66, false)...), 10)
	if !errors.Is(err, io.EOF) || len(got) != 1 || got[0].Size != 66 {
		t.Errorf("a version 1 tkhd: %+v, %v", got, err)
	}
}

func TestUnknownBoxesAreSkipped(t *testing.T) {
	var data []byte
	data = append(data, box("ftyp", []byte("isomiso2"))...)
	data = append(data, box("uuid", make([]byte, 64))...)
	data = append(data, box("\x00\x00\x00\x00", make([]byte, 3))...)
	data = append(data, stream(box("sidx", make([]byte, 20)), box("styp", nil), fragment(1, 321, true), box("emsg", []byte("hello")), box("mdat", make([]byte, 1000)))...)
	got, err := readAll(t, data, 50)
	if !errors.Is(err, io.EOF) || len(got) != 1 || got[0].Size != 321 {
		t.Errorf("samples = %+v, %v", got, err)
	}
	inner := box("moof", box("mfhd", u32s(0, 1)), box("junk", make([]byte, 12)), box("traf", box("zzzz", nil), box("tfhd", u32s(0x020010, 1, 55)), box("trun", u32s(0, 1))))
	if got, err := readAll(t, stream(inner), 10); !errors.Is(err, io.EOF) || len(got) != 1 || got[0].Size != 55 {
		t.Errorf("unknown children: %+v, %v", got, err)
	}
}

func TestHeaderBoxLimit(t *testing.T) {
	for _, typ := range []string{"moov", "moof"} {
		head := append(u32s(fmp4.MaxHeaderBox+9), []byte(typ)...)
		r := fmp4.NewReader(io.MultiReader(bytes.NewReader(stream()), bytes.NewReader(head), endless{}))
		_, err := r.Next()
		if err == nil || errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "too large") {
			t.Errorf("%s past the limit: %v, want it refused as too large", typ, err)
		}
	}
	atLimit := append(u32s(fmp4.MaxHeaderBox+8), []byte("moof")...)
	atLimit = append(atLimit, make([]byte, fmp4.MaxHeaderBox)...)
	if _, err := readAll(t, append(stream(), atLimit...), 10); !errors.Is(err, io.EOF) {
		t.Errorf("a moof exactly at the limit: %v", err)
	}
}

type endless struct{}

func (endless) Read(p []byte) (int, error) { return len(p), nil }

type generated struct {
	frames   int
	pending  []byte
	biggest  int
	produced int
}

func (g *generated) Read(p []byte) (int, error) {
	if len(p) > g.biggest {
		g.biggest = len(p)
	}
	for len(g.pending) == 0 {
		if g.produced == 0 {
			g.pending = stream()
		} else if g.produced > g.frames {
			return 0, io.EOF
		} else {
			moof := box("moof", box("traf", box("tfhd", u32s(0x020030, 1, 60000, 0x1010000)), box("trun", u32s(1, 1, 0))))
			mdat := make([]byte, 8)
			binary.BigEndian.PutUint32(mdat, 8+60000)
			copy(mdat[4:], "mdat")
			g.pending = append(moof, mdat...)
			g.pending = append(g.pending, make([]byte, 60000)...)
		}
		g.produced++
	}
	n := copy(p, g.pending)
	g.pending = g.pending[n:]
	return n, nil
}

func TestThousandsOfFragmentsInConstantMemory(t *testing.T) {
	g := &generated{frames: 5000}
	r := fmp4.NewReader(g)
	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	before := ms.HeapInuse
	count := 0
	for {
		s, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		count += len(s)
	}
	runtime.GC()
	runtime.ReadMemStats(&ms)
	if count != 5000 {
		t.Errorf("read %d frames, want 5000", count)
	}
	if ms.HeapInuse > before+16<<20 {
		t.Errorf("memory grew from %d to %d bytes over 300 MB of stream", before, ms.HeapInuse)
	}
	if g.biggest > 64<<10 {
		t.Errorf("the reader asked for %d bytes at once while skipping frame data", g.biggest)
	}
}

func FuzzReader(f *testing.F) {
	f.Add(stream(fragment(1, 3000, true), fragment(1, 400, false)))
	f.Add(stream(box("moof", box("traf", box("tfhd", u32s(0, 1)), box("trun", u32s(0xF05, 2, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8))))))
	f.Add(append(box("moov", trak(1, "vide")), box64("moof", box("traf", box("tfhd", u32s(0x10, 1, 9)), box("trun", u32s(0, 3))))...))
	f.Add([]byte{0, 0, 0, 1, 'm', 'o', 'o', 'v', 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, data []byte) {
		r := fmp4.NewReader(bytes.NewReader(data))
		for i := 0; i < len(data)+2; i++ {
			s, err := r.Next()
			for _, x := range s {
				if x.Size < 0 {
					t.Fatalf("negative frame size %d", x.Size)
				}
			}
			if err != nil {
				return
			}
		}
		t.Fatalf("no end after %d calls on %d bytes", len(data)+2, len(data))
	})
}

func timedTrak(id uint32, handler string, timescale uint32) []byte {
	tkhd := box("tkhd", u32s(0, 0, 0, id, 0))
	hdlr := box("hdlr", u32s(0, 0), []byte(handler), u32s(0, 0, 0))
	mdhd := box("mdhd", u32s(0, 0, 0, timescale, 0, 0))
	return box("trak", tkhd, box("mdia", mdhd, hdlr))
}

func timedFragment(track, size uint32, key bool, dts uint64, dur uint32, v1 bool) []byte {
	flags := uint32(0x1010000)
	if key {
		flags = 0x2000000
	}
	tfdt := box("tfdt", u32s(0, uint32(dts)))
	if v1 {
		tfdt = box("tfdt", u32s(1<<24, uint32(dts>>32), uint32(dts)))
	}
	tfhd := box("tfhd", u32s(0x020038, track, dur, size, flags))
	moof := box("moof", box("mfhd", u32s(0, 1)), box("traf", tfhd, tfdt, box("trun", u32s(0x000001, 1, 0))))
	return append(moof, box("mdat", make([]byte, size))...)
}

func timedFile(frames int, startDTS uint64, v1 bool) ([]byte, []int) {
	moov := box("moov", timedTrak(1, "vide", 90000), timedTrak(2, "soun", 8000))
	out := append(box("ftyp", []byte("isom")), moov...)
	var ends []int
	for i := 0; i < frames; i++ {
		out = append(out, timedFragment(1, 300, i%30 == 0, startDTS+uint64(i)*3000, 3000, v1)...)
		out = append(out, timedFragment(2, 80, true, uint64(i)*266, 266, false)...)
		ends = append(ends, len(out))
	}
	return out, ends
}

func TestMeasureGivesThePlayLengthFromDecodeTimes(t *testing.T) {
	for _, v1 := range []bool{false, true} {
		data, ends := timedFile(90, 5_000_000_000, v1)
		info, err := fmp4.Measure(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if info.Frames != 90 || info.Length != 3*time.Second || info.Complete != int64(ends[len(ends)-1]) {
			t.Errorf("tfdt version 1 = %v: %+v, want 90 frames, 3 s, complete at %d", v1, info, ends[len(ends)-1])
		}
	}
}

func TestMeasureStopsAtTheLastWholeFragment(t *testing.T) {
	data, ends := timedFile(60, 0, false)
	cut := data[:ends[44]+40]
	info, err := fmp4.Measure(bytes.NewReader(cut))
	if err != nil {
		t.Fatal(err)
	}
	if info.Frames != 45 || info.Complete != int64(ends[44]) || info.Length != 1500*time.Millisecond {
		t.Errorf("a file cut inside a fragment: %+v, want 45 frames, 1.5 s, complete at %d", info, ends[44])
	}
	again, _ := fmp4.Measure(bytes.NewReader(cut[:info.Complete]))
	if again != info {
		t.Errorf("the file cut at Complete measures %+v, want the same %+v", again, info)
	}
	if info, _ := fmp4.Measure(bytes.NewReader(data[:100])); info.Frames != 0 || info.Length != 0 {
		t.Errorf("only part of the header: %+v", info)
	}
}

func TestSamplesCarryDecodeTimes(t *testing.T) {
	data, _ := timedFile(3, 100, false)
	r := fmp4.NewReader(bytes.NewReader(data))
	var got []fmp4.Sample
	for {
		s, err := r.Next()
		if err != nil {
			break
		}
		got = append(got, s...)
	}
	if len(got) != 3 || got[0].DTS != 100 || got[2].DTS != 6100 || got[1].Duration != 3000 || r.Timescale() != 90000 {
		t.Errorf("samples %+v, timescale %d", got, r.Timescale())
	}
}

func TestTicksAreConvertedExactly(t *testing.T) {
	for _, tc := range []struct {
		n    uint64
		ts   uint32
		want time.Duration
	}{
		{41000, 10000, 4100 * time.Millisecond},
		{3000, 90000, 33333333 * time.Nanosecond},
		{5_310_000, 90000, 59 * time.Second},
		{1, 3, 333333333 * time.Nanosecond},
	} {
		if got := fmp4.Ticks(tc.n, tc.ts); got != tc.want {
			t.Errorf("%d ticks at %d per second = %v, want %v", tc.n, tc.ts, got, tc.want)
		}
	}
	for frames := 1; frames <= 1200; frames++ {
		got := fmp4.Ticks(uint64(frames)*1000, 10000)
		if got != time.Duration(frames)*100*time.Millisecond {
			t.Fatalf("%d frames of 100 ms = %v", frames, got)
		}
	}
}

func TestSpotterFindsTheFirstVideoNotTheHeader(t *testing.T) {
	header := stream()
	whole := stream(fragment(1, 500, true), fragment(1, 300, false))
	for _, step := range []int{1, 3, 7, 8, 9, 16, len(header), len(whole)} {
		calls := 0
		at := -1
		s := &fmp4.Spotter{Found: func() { calls++ }}
		for i := 0; i < len(whole); i += step {
			end := min(i+step, len(whole))
			if n, err := s.Write(whole[i:end]); n != end-i || err != nil {
				t.Fatalf("step %d: Write took %d of %d bytes, err %v", step, n, end-i, err)
			}
			if calls > 0 && at < 0 {
				at = end
			}
		}
		if calls != 1 {
			t.Errorf("step %d: found %d times, want once", step, calls)
		}
		if at <= len(header) {
			t.Errorf("step %d: found after %d bytes, but the header alone is %d bytes", step, at, len(header))
		}
	}
	none := 0
	s := &fmp4.Spotter{Found: func() { none++ }}
	_, _ = s.Write(header)
	if none != 0 {
		t.Error("the stream's header alone counted as video")
	}
}

func TestSpotterFollowsLargeSizesAndStopsOnDamage(t *testing.T) {
	found := 0
	s := &fmp4.Spotter{Found: func() { found++ }}
	_, _ = s.Write(append(box64("ftyp", []byte("isom")), fragment(1, 10, true)...))
	if found != 1 {
		t.Errorf("after a 64-bit sized box: found %d times", found)
	}
	for _, bad := range [][]byte{rawBox(3, "ftyp", nil), box64("ftyp", nil)[:16]} {
		found = 0
		s = &fmp4.Spotter{Found: func() { found++ }}
		data := append([]byte(nil), bad...)
		if len(bad) == 16 {
			binary.BigEndian.PutUint64(data[8:], 4)
		}
		_, _ = s.Write(append(data, fragment(1, 10, true)...))
		if found != 0 {
			t.Errorf("a damaged box %x: found %d times, want it to stop looking", bad, found)
		}
	}
	var nilFound fmp4.Spotter
	_, _ = nilFound.Write(stream(fragment(1, 10, true)))
}
