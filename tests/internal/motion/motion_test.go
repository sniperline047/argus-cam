package motion_test

import (
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"argus/internal/motion"
)

var t0 = time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)

type feed struct {
	key     int
	d       *motion.FrameSize
	at      time.Time
	changes []string
}

func newFeed() *feed { return &feed{d: motion.NewFrameSize(motion.Options{}), at: t0} }

// run feeds size at 10 frames a second for dur, with a keyframe every 2 seconds.
func (f *feed) run(dur time.Duration, size int) {
	end := f.at.Add(dur)
	for i := 0; f.at.Before(end); i++ {
		key := f.at.Sub(t0)%(2*time.Second) == 0
		s := size
		if key {
			s = f.key
			if s == 0 {
				s = 20000
			}
		}
		switch f.d.Feed(motion.Sample{Time: f.at, Size: s, Key: key}) {
		case motion.Started:
			f.changes = append(f.changes, "start@"+f.at.Sub(t0).String())
		case motion.Ended:
			f.changes = append(f.changes, "end@"+f.at.Sub(t0).String())
		}
		f.at = f.at.Add(100 * time.Millisecond)
	}
}

func TestQuietSceneNeverTriggers(t *testing.T) {
	f := newFeed()
	for i := 0; i < 600; i++ {
		f.run(time.Second, 1000+(i%7)*40)
	}
	if len(f.changes) != 0 {
		t.Errorf("a quiet scene with noise gave %v", f.changes)
	}
}

func TestMovementStartsAndEndsOnce(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.run(20*time.Second, 3000)
	f.run(30*time.Second, 1000)
	if len(f.changes) != 2 {
		t.Fatalf("changes = %v, want one start and one end", f.changes)
	}
	start, _ := time.ParseDuration(f.changes[0][len("start@"):])
	end, _ := time.ParseDuration(f.changes[1][len("end@"):])
	if start < 63*time.Second || start > 65*time.Second {
		t.Errorf("start at %s, want about 3 s after the rise at 60 s", start)
	}
	if end < 90*time.Second || end > 92*time.Second {
		t.Errorf("end at %s, want about 10 s after the fall at 80 s", end)
	}
	if f.d.Active() {
		t.Error("still active")
	}
}

func TestShortBlipsAndWarmupAreIgnored(t *testing.T) {
	f := newFeed()
	f.run(10*time.Second, 1000)
	f.run(10*time.Second, 5000)
	f.run(40*time.Second, 1000)
	for i := 0; i < 5; i++ {
		f.run(2*time.Second, 4000)
		f.run(8*time.Second, 1000)
	}
	if len(f.changes) != 0 {
		t.Errorf("warm-up rise and 2-second blips gave %v", f.changes)
	}
}

func TestCooldownMakesOneEventOfABurst(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.run(10*time.Second, 3000)
	f.run(12*time.Second, 1000)
	f.run(10*time.Second, 3000)
	f.run(40*time.Second, 1000)
	starts := 0
	for _, c := range f.changes {
		if c[:5] == "start" {
			starts++
		}
	}
	if starts != 1 {
		t.Errorf("changes = %v, want the second burst inside the cooldown to start nothing", f.changes)
	}
}

func TestDayNightSwitchIsNotMovement(t *testing.T) {
	f := newFeed()
	f.key = 60000
	f.run(60*time.Second, 3000)
	f.key = 12000
	f.run(60*time.Second, 600)
	f.run(60*time.Second, 620)
	if len(f.changes) != 0 {
		t.Errorf("day to night (keyframes and frames both drop) gave %v", f.changes)
	}
	night := newFeed()
	night.key = 12000
	night.run(90*time.Second, 600)
	night.key = 60000
	night.run(90*time.Second, 3000)
	if len(night.changes) > 2 || night.d.Active() {
		t.Errorf("night to day (keyframes and frames both rise) gave %v and active=%v, want no lasting event", night.changes, night.d.Active())
	}
	for _, c := range night.changes {
		if strings.HasPrefix(c, "start") {
			at, _ := time.ParseDuration(strings.TrimPrefix(c, "start@"))
			if at > 100*time.Second {
				t.Errorf("night to day started an event at %s, after the keyframes showed the new scene", at)
			}
		}
	}
	steady := newFeed()
	steady.run(60*time.Second, 1000)
	steady.run(7*time.Minute, 3000)
	if len(steady.changes) != 1 || !steady.d.Active() {
		t.Errorf("a rise without any keyframe change: %v active=%v, want one event that stays open", steady.changes, steady.d.Active())
	}
}

func TestSensitivityAndDebug(t *testing.T) {
	if !(motion.Threshold(motion.High) < motion.Threshold(motion.Medium) && motion.Threshold(motion.Medium) < motion.Threshold(motion.Low)) {
		t.Error("high must need less than medium, medium less than low")
	}
	if motion.Threshold("") != motion.Threshold(motion.Medium) {
		t.Error("an empty sensitivity is not medium")
	}
	f := newFeed()
	f.d.SetThreshold(motion.Threshold(motion.High))
	f.run(60*time.Second, 1000)
	f.run(10*time.Second, 1600)
	if len(f.changes) == 0 {
		t.Error("high sensitivity missed a 60% rise")
	}
	pts := f.d.Debug()
	if len(pts) < 60 || pts[len(pts)-1].Baseline <= 0 || pts[len(pts)-1].Threshold <= pts[len(pts)-1].Baseline {
		t.Errorf("debug points: %d, last %+v", len(pts), pts[len(pts)-1])
	}
	f.run(10*time.Minute, 1000)
	if first := f.d.Debug()[0]; f.at.Sub(first.Time) > 5*time.Minute+2*time.Second {
		t.Errorf("debug keeps %s of history, want 5 minutes", f.at.Sub(first.Time))
	}
	f.d.Restart()
	f.run(5*time.Second, 9000)
	if f.d.Active() {
		t.Error("after a restart the warm-up did not apply")
	}
}

func TestBurstAfterANewRequestIsIgnored(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	for i := 0; i < 5; i++ {
		f.d.Continue()
		f.run(4*time.Second, 5000)
		f.run(56*time.Second, 1000)
	}
	if len(f.changes) != 0 {
		t.Errorf("bursts right after each new request gave %v", f.changes)
	}
	f.run(10*time.Second, 5000)
	if len(f.changes) != 1 {
		t.Errorf("a real rise later in the stream gave %v, want a start", f.changes)
	}
}

func TestSwingingNightPictureIsNotMovement(t *testing.T) {
	f := newFeed()
	for i := 0; i < 40; i++ {
		f.run(5*time.Second, 300)
		f.run(5*time.Second, 600)
		f.run(5*time.Second, 1300)
	}
	if len(f.changes) != 0 {
		t.Fatalf("a picture that swings on its own every 15 s gave %v", f.changes)
	}
	f.run(15*time.Second, 6000)
	if len(f.changes) != 1 {
		t.Errorf("a big lasting rise on top of the swinging gave %v, want a start", f.changes)
	}
}

func finite(t *testing.T, what string, pts []motion.Point) {
	t.Helper()
	for _, p := range pts {
		for _, v := range []float64{p.Baseline, p.Short, p.Threshold} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("%s: a debug point holds %v: %+v", what, v, p)
			}
		}
	}
}

func (f *feed) starts() int {
	n := 0
	for _, c := range f.changes {
		if strings.HasPrefix(c, "start") {
			n++
		}
	}
	return n
}

func TestHugeKeyframesAreIgnored(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	for i := 0; i < 600; i++ {
		f.d.Feed(motion.Sample{Time: f.at, Size: 1 << 30, Key: true})
		f.at = f.at.Add(100 * time.Millisecond)
	}
	f.run(5*time.Second, 1000)
	if len(f.changes) != 0 || f.d.Active() {
		t.Errorf("a minute of enormous keyframes gave %v", f.changes)
	}
	if last := f.d.Debug(); last[len(last)-1].Baseline > 1100 {
		t.Errorf("keyframes moved the baseline to %v", last[len(last)-1].Baseline)
	}
}

func TestOneSecondSpikeNeverTriggers(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	for i := 0; i < 10; i++ {
		f.run(time.Second, 20000)
		f.run(40*time.Second, 1000)
	}
	if len(f.changes) != 0 {
		t.Errorf("one-second spikes, twenty times the normal size, gave %v", f.changes)
	}
}

func TestOneSecondSpikeUpToSevenTimesDoesNotTrigger(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	for i := 0; i < 10; i++ {
		f.run(time.Second, 7000)
		f.run(40*time.Second, 1000)
	}
	if len(f.changes) != 0 {
		t.Errorf("one-second spikes at seven times the usual size gave %v", f.changes)
	}
}

func TestTwoSeparatedEventsAreTwoEvents(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.run(10*time.Second, 3000)
	f.run(60*time.Second, 1000)
	f.run(10*time.Second, 3000)
	f.run(30*time.Second, 1000)
	if f.starts() != 2 || len(f.changes) != 4 {
		t.Errorf("two bursts a minute apart gave %v, want two starts and two ends", f.changes)
	}
}

func TestLongMovementWithShortPausesIsOneEvent(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	for i := 0; i < 8; i++ {
		f.run(15*time.Second, 3000)
		f.run(5*time.Second, 1000)
	}
	f.run(30*time.Second, 1000)
	if f.starts() != 1 || len(f.changes) != 2 {
		t.Errorf("movement with 5-second pauses for 160 s gave %v, want one event", f.changes)
	}
}

func TestEachSensitivityAgainstTheSameRises(t *testing.T) {
	for _, tc := range []struct {
		rise              int
		low, medium, high bool
	}{
		{1300, false, false, false},
		{1600, false, false, true},
		{2200, false, true, true},
		{3200, true, true, true},
	} {
		got := map[string]bool{}
		for _, level := range []string{motion.Low, motion.Medium, motion.High} {
			f := newFeed()
			f.d.SetSensitivity(level)
			f.run(60*time.Second, 1000)
			f.run(15*time.Second, tc.rise)
			f.run(20*time.Second, 1000)
			got[level] = f.starts() > 0
		}
		want := map[string]bool{motion.Low: tc.low, motion.Medium: tc.medium, motion.High: tc.high}
		for level, w := range want {
			if got[level] != w {
				t.Errorf("a rise to %d at %s sensitivity: started %v, want %v", tc.rise, level, got[level], w)
			}
		}
	}
	if motion.Noise(motion.High) >= motion.Noise(motion.Medium) || motion.Noise(motion.Medium) >= motion.Noise(motion.Low) || motion.Noise("loud") != motion.Noise(motion.Medium) {
		t.Error("the swing multipliers are not ordered high < medium < low with medium as the default")
	}
}

func TestMovementLongerThanTenMinutesBecomesTheNewNormal(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.run(9*time.Minute, 3000)
	if len(f.changes) != 1 || !f.d.Active() {
		t.Fatalf("9 minutes of steady movement gave %v; want one event, still open", f.changes)
	}
	if b := f.d.Debug(); b[len(b)-1].Baseline > 1500 {
		t.Errorf("the baseline crept up to %v during movement, want it to stay near the quiet level", b[len(b)-1].Baseline)
	}
	f.run(3*time.Minute, 3000)
	if len(f.changes) != 2 || f.d.Active() {
		t.Fatalf("12 minutes at one raised level gave %v; want the event ended once the level is taken as normal", f.changes)
	}
	end, _ := time.ParseDuration(strings.TrimPrefix(f.changes[1], "end@"))
	if end < 10*time.Minute+59*time.Second || end > 11*time.Minute+5*time.Second {
		t.Errorf("the raised level was taken as normal at %s, want 10 minutes after it began at 1m", end)
	}
	if b := f.d.Debug(); b[len(b)-1].Baseline < 2500 {
		t.Errorf("after the change was learned the baseline is %v, want about 3000", b[len(b)-1].Baseline)
	}
	f.run(5*time.Minute, 3000)
	if len(f.changes) != 2 {
		t.Errorf("the new normal level started movement again: %v", f.changes)
	}
	f.run(3*time.Minute, 1000)
	f.run(15*time.Second, 3000)
	if f.starts() != 2 {
		t.Errorf("a fresh rise after the level came back down gave %v, want a second start", f.changes)
	}
}

func TestOddInput(t *testing.T) {
	empty := motion.NewFrameSize(motion.Options{})
	if empty.Active() || len(empty.Debug()) != 0 {
		t.Error("a detector that was never fed is active or has history")
	}
	one := motion.NewFrameSize(motion.Options{})
	if one.Feed(motion.Sample{Time: t0, Size: 1000}) != motion.None || one.Active() {
		t.Error("a single sample changed something")
	}
	zero := newFeed()
	for i := 0; i < 600; i++ {
		zero.d.Feed(motion.Sample{Time: zero.at, Size: 0})
		zero.d.Feed(motion.Sample{Time: zero.at, Size: -500})
		zero.at = zero.at.Add(100 * time.Millisecond)
	}
	if len(zero.d.Debug()) != 0 {
		t.Error("zero-size and negative frames were counted")
	}

	big := newFeed()
	big.run(60*time.Second, 1000)
	big.run(10*time.Second, math.MaxInt32)
	big.run(30*time.Second, 1000)
	if big.starts() != 1 {
		t.Errorf("enormous frames: %v, want one event", big.changes)
	}
	finite(t, "enormous frames", big.d.Debug())

	huge := newFeed()
	huge.run(60*time.Second, math.MaxInt64/4)
	huge.run(10*time.Second, math.MaxInt64/2)
	finite(t, "frames near the top of the integer range", huge.d.Debug())
}

func TestTimeGoingBackwards(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	back := f.at
	for i := 0; i < 300; i++ {
		at := back.Add(-time.Duration(i) * 7 * time.Second)
		if c := f.d.Feed(motion.Sample{Time: at, Size: 1000}); c != motion.None {
			t.Fatalf("a sample from the past gave %v", c)
		}
	}
	f.at = back.Add(time.Second)
	f.run(60*time.Second, 1000)
	if len(f.changes) != 0 {
		t.Errorf("a clock going back gave %v", f.changes)
	}
	finite(t, "time going backwards", f.d.Debug())
	f.run(15*time.Second, 3000)
	if f.starts() != 1 {
		t.Errorf("after the clock settled a real rise gave %v", f.changes)
	}
}

func TestAnHourWithoutFrames(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.at = f.at.Add(time.Hour)
	f.run(60*time.Second, 1000)
	if len(f.changes) != 0 {
		t.Errorf("an hour's gap at the same level gave %v", f.changes)
	}
	finite(t, "an hour's gap", f.d.Debug())
	pts := f.d.Debug()
	if f.at.Sub(pts[0].Time) > 5*time.Minute+2*time.Second {
		t.Errorf("debug history after a gap reaches back %s", f.at.Sub(pts[0].Time))
	}
	mid := newFeed()
	mid.run(60*time.Second, 1000)
	mid.run(10*time.Second, 3000)
	mid.at = mid.at.Add(time.Hour)
	mid.run(30*time.Second, 1000)
	if mid.d.Active() {
		t.Errorf("movement that stopped during an hour's gap is still active: %v", mid.changes)
	}
}

func TestRestartDuringMovement(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.run(10*time.Second, 3000)
	if !f.d.Active() {
		t.Fatal("no movement before the restart")
	}
	f.d.Restart()
	if f.d.Active() {
		t.Error("still active after a restart")
	}
	f.run(20*time.Second, 3000)
	if f.d.Active() || f.starts() != 1 {
		t.Errorf("movement during the new warm-up: %v", f.changes)
	}
}

func TestDebugIsAboutOnePointASecond(t *testing.T) {
	f := newFeed()
	f.run(100*time.Second, 1000)
	pts := f.d.Debug()
	if len(pts) < 95 || len(pts) > 101 {
		t.Errorf("100 seconds gave %d points", len(pts))
	}
	for i := 1; i < len(pts); i++ {
		if !pts[i].Time.After(pts[i-1].Time) {
			t.Fatalf("debug points are not in time order at %d", i)
		}
	}
	pts[0].Baseline = -1
	if f.d.Debug()[0].Baseline == -1 {
		t.Error("changing what Debug returned changed the detector")
	}
}

func TestManyGoroutinesFeedingAndReading(t *testing.T) {
	d := motion.NewFrameSize(motion.Options{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	at := t0
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 3000; i++ {
				mu.Lock()
				at = at.Add(100 * time.Millisecond)
				s := motion.Sample{Time: at, Size: 1000 + (i%50)*100, Key: i%20 == 0}
				mu.Unlock()
				d.Feed(s)
			}
		}()
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				finite(t, "concurrent reads", d.Debug())
				_ = d.Active()
				if i%100 == 0 {
					d.SetSensitivity([]string{motion.Low, motion.Medium, motion.High}[i%3])
				}
				if i%500 == 0 {
					d.Continue()
				}
			}
		}()
	}
	wg.Wait()
	if len(d.Debug()) == 0 {
		t.Error("no debug history after concurrent feeding")
	}
}

func TestSlowRampDoesNotHideALaterRise(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	for size := 1000; size <= 1350; size += 10 {
		f.run(10*time.Second, size)
	}
	before := len(f.changes)
	f.run(10*time.Second, 4000)
	if len(f.changes) != before+1 {
		t.Errorf("after a slow ramp, a real rise gave %v", f.changes)
	}
	if b := f.d.Debug(); b[len(b)-1].Threshold > 2*1350*2 {
		t.Errorf("the ramp lifted the limit to %v", b[len(b)-1].Threshold)
	}
}

func TestWatchingResumesAtTheFirstQuietFrameAfterANewRequest(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.d.Continue()
	f.run(500*time.Millisecond, 1000)
	at := f.at
	f.run(6*time.Second, 4000)
	if len(f.changes) != 1 {
		t.Fatalf("movement right after a new request gave %v", f.changes)
	}
	start, _ := time.ParseDuration(strings.TrimPrefix(f.changes[0], "start@"))
	if got := t0.Add(start).Sub(at); got > 4*time.Second {
		t.Errorf("movement after a new request was seen %s after it began, want within the usual 3 to 4 s", got)
	}
}

func TestSwingIsCappedAtTheBaseline(t *testing.T) {
	f := newFeed()
	for i := 0; i < 60; i++ {
		f.run(time.Second, 200)
		f.run(time.Second, 1400)
	}
	if b := f.d.Debug(); len(b) > 0 {
		last := b[len(b)-1]
		if last.Threshold > last.Baseline*(1+5)+1 {
			t.Errorf("limit %v over baseline %v: the swing term went past one baseline", last.Threshold, last.Baseline)
		}
	}
}

// runNoisy feeds frames whose sizes vary by up to ±spread around size, from a fixed seed.
func (f *feed) runNoisy(dur time.Duration, size, spread int, seed uint32) {
	end := f.at.Add(dur)
	x := seed | 1
	for f.at.Before(end) {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		s := size + int(x%uint32(2*spread+1)) - spread
		key := f.at.Sub(t0)%(2*time.Second) == 0
		if key {
			s = 20000
		}
		switch f.d.Feed(motion.Sample{Time: f.at, Size: s, Key: key}) {
		case motion.Started:
			f.changes = append(f.changes, "start@"+f.at.Sub(t0).String())
		case motion.Ended:
			f.changes = append(f.changes, "end@"+f.at.Sub(t0).String())
		}
		f.at = f.at.Add(100 * time.Millisecond)
	}
}

func TestVaryingFrameSizes(t *testing.T) {
	f := newFeed()
	f.runNoisy(10*time.Minute, 1000, 400, 7)
	if len(f.changes) != 0 {
		t.Errorf("ten minutes of frames varying by ±40%% gave %v", f.changes)
	}
	f.runNoisy(20*time.Second, 5000, 1500, 9)
	f.runNoisy(30*time.Second, 1000, 400, 11)
	if len(f.changes) != 2 {
		t.Errorf("a noisy rise to five times the level gave %v, want one start and one end", f.changes)
	}
}

func TestFiveMinutesOfSomeoneStandingThere(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	f.runNoisy(5*time.Minute, 3500, 1000, 3)
	if f.starts() != 1 || !f.d.Active() {
		t.Errorf("five minutes of presence gave %v active=%v, want one event still going on", f.changes, f.d.Active())
	}
	f.run(30*time.Second, 1000)
	if len(f.changes) != 2 {
		t.Errorf("after the person left: %v, want the one event ended", f.changes)
	}
}

// patioAtDusk is the Patio camera's two-second average frame size, one value a second, from a live run at dusk
// with nobody known to be in front of it: the picture swings between a fifth and twice its usual level on its own.
const patioAtDusk = "" +
	"1878,2049,1832,1747,1725,1280,1287,1302,957,909,985,1000,994,1184,1385,1360,1528,1492,1531,1738,1733" +
	",1677,1775,1627,1484,1444,1052,836,887,757,639,593,450,431,647,594,565,495,458,349,255,275,231,207,2" +
	"33,166,131,205,209,270,399,433,458,580,581,601,652,612,581,776,777,759,1024,949,845,789,637,581,625," +
	"591,574,633,643,805,1131,1220,1278,1372,1288,1210,1013,775,608,540,369,246,312,345,430,888,1393,1826" +
	",1773,1794,2026,2099,2018,1975,1874,1804,1781,1467,1274,1361,1541,1263,863,802,836,897,1207,1329,140" +
	"5,1545,1532,1500,1598,1570,1518,1736,1841,1603,1258,924,700,610,417,291,807,1164,1349,1582,1633,1607" +
	",1731,1733,1716,1739,1723,1666,1714,1578,1428,1184,871,630,533,354,362,884,1359,1568,1639,1674,1750," +
	"1854,1971,1906,1719,1692,1681,1720,1750,1765,1793,1966,2155,1937,1624,1856,2035,1916,1676,1443,1080," +
	"859,783,612,498,460,313,206,271,264,279,408,402,437,569,535,518,851,1192,1070,889,668,527"

// perSecond feeds each value as one second of frames (10 a second, ±10% around it) with a keyframe every 3 s.
func (f *feed) perSecond(values []int, seed uint32) {
	x := seed | 1
	for _, v := range values {
		for i := 0; i < 10; i++ {
			x ^= x << 13
			x ^= x >> 17
			x ^= x << 5
			s := v + int(x%uint32(v/5+1)) - v/10
			key := f.at.Sub(t0)%(3*time.Second) == 0
			if key {
				s = 20000
			}
			switch f.d.Feed(motion.Sample{Time: f.at, Size: max(s, 1), Key: key}) {
			case motion.Started:
				f.changes = append(f.changes, "start@"+f.at.Sub(t0).String())
			case motion.Ended:
				f.changes = append(f.changes, "end@"+f.at.Sub(t0).String())
			}
			f.at = f.at.Add(100 * time.Millisecond)
		}
	}
}

func parseTrace(t *testing.T, s string) []int {
	t.Helper()
	var out []int
	for _, p := range strings.Split(s, ",") {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			t.Fatalf("trace value %q: %v", p, err)
		}
		out = append(out, v)
	}
	return out
}

// swinging returns n seconds whose level jumps every 2 s to somewhere from lo to hi, from a fixed seed.
func swinging(n, lo, hi int, seed uint32) []int {
	x := seed | 1
	out := make([]int, 0, n)
	level := lo
	for i := 0; i < n; i++ {
		if i%2 == 0 {
			x ^= x << 13
			x ^= x >> 17
			x ^= x << 5
			level = lo + int(x%uint32(hi-lo+1))
		}
		out = append(out, level)
	}
	return out
}

func repeat(n, v int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func lastThreshold(d *motion.FrameSize) float64 {
	pts := d.Debug()
	return pts[len(pts)-1].Threshold
}

func TestPatioShapedWalkPastIsSeen(t *testing.T) {
	f := newFeed()
	f.perSecond(swinging(240, 250, 800, 5), 1)
	if len(f.changes) != 0 {
		t.Fatalf("four minutes of a swinging quiet Patio gave %v", f.changes)
	}
	before := lastThreshold(f.d)
	walk := []int{1230, 1310, 1420, 1530, 1677, 1600, 1550, 1480, 1400, 1350, 1300, 1260, 1290, 1380, 1460, 1520, 1440, 1380, 1300, 1240}
	f.perSecond(walk, 2)
	if f.starts() != 1 {
		t.Fatalf("a 20-second rise to about three times the quiet level gave %v (limit before it %.0f)", f.changes, before)
	}
	for _, p := range f.d.Debug()[len(f.d.Debug())-20:] {
		if p.Threshold > before*1.05 {
			t.Errorf("the limit rose with the movement: %.0f before, %.0f at %s", before, p.Threshold, p.Time.Format("15:04:05"))
			break
		}
	}
	f.perSecond(swinging(60, 250, 800, 6), 3)
	if len(f.changes) != 2 || f.d.Active() {
		t.Errorf("after the walk: %v, want the one event ended", f.changes)
	}
}

func TestCabinShapedPersonIsSeen(t *testing.T) {
	f := newFeed()
	f.perSecond(swinging(180, 40, 190, 9), 4)
	if len(f.changes) != 0 {
		t.Fatalf("three minutes of a quiet Cabin gave %v", f.changes)
	}
	f.perSecond([]int{229, 1407, 2004, 1800, 1650, 1900, 1700, 1500, 1300, 1100, 900, 700}, 5)
	if f.starts() != 1 {
		t.Errorf("someone at the Cabin (rise from about 120 to 2,000) gave %v", f.changes)
	}
}

func TestBusyQuietPicturesDoNotTrigger(t *testing.T) {
	dusk := parseTrace(t, patioAtDusk)
	for _, level := range []string{motion.Low, motion.Medium} {
		f := newFeed()
		f.d.SetSensitivity(level)
		for i := 0; i < 4; i++ {
			f.perSecond(dusk, uint32(10+i))
		}
		if len(f.changes) != 0 {
			t.Errorf("%s: 13 minutes of the real Patio picture at dusk gave %v", level, f.changes)
		}
	}
	landing := newFeed()
	values := repeat(600, 54)
	for i := 45; i < len(values); i += 97 {
		values[i], values[i+1] = 251, 180
	}
	landing.perSecond(values, 7)
	if len(landing.changes) != 0 {
		t.Errorf("a dim Landing with a two-second flicker every 97 s gave %v", landing.changes)
	}
	for seed := uint32(1); seed <= 5; seed++ {
		g := newFeed()
		g.perSecond(swinging(600, 250, 800, seed), seed)
		if len(g.changes) != 0 {
			t.Errorf("seed %d: ten minutes of a picture swinging between 250 and 800 gave %v", seed, g.changes)
		}
	}
}

func TestOneHugeFrameDoesNotTrigger(t *testing.T) {
	f := newFeed()
	f.run(60*time.Second, 1000)
	for i := 0; i < 5; i++ {
		f.d.Feed(motion.Sample{Time: f.at, Size: 5_000_000})
		f.at = f.at.Add(100 * time.Millisecond)
		f.run(60*time.Second, 1000)
	}
	if len(f.changes) != 0 || f.d.Active() {
		t.Errorf("single frames 5,000 times the usual size gave %v", f.changes)
	}
	if th := lastThreshold(f.d); th > 2500 {
		t.Errorf("single huge frames left the limit at %.0f", th)
	}
}
