package server

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/pkg/board"
	"github.com/wilbowes/EchoMuse/pkg/led"
)

// Ring layouts: LED 0 at 240 degrees on biscuit and radar and at 210 on the
// Dot 3 (pkg/board), LEDs on the hours; and a ring whose LEDs straddle the
// hours (LED 0 at 195), which no board has today. mute is the red LEDs for 3
// and for 9 o'clock; dark, whether their neighbours go dark.
var countdownBoards = []struct {
	name  string
	led0  float64
	start int // the 12 o'clock LED
	mute  [2][]int
	dark  bool
	left  int // countdown LEDs a full ring keeps beside the marks
}{
	{"biscuit/radar", 240, 4, [2][]int{{7}, {1}}, true, 6},
	{"donut", 210, 5, [2][]int{{8}, {2}}, true, 6},
	{"straddling", 195, 6, [2][]int{{8, 9}, {2, 3}}, false, 8},
}

var amber = [][3]uint8{{200, 100, 0}}

func lit(l led.Led) bool { return l.R != 0 || l.G != 0 || l.B != 0 }

// isAmber is a full-brightness countdown LED, or the shimmer's 90% dip.
func isAmber(l led.Led) bool { return l.R >= dipped(200) && l.R <= 200 && l.B == 0 }

// dipped is a full-brightness channel at the shimmer's dip, after the gamma.
func dipped(c float64) uint8 { return uint8(math.Round(c * countdownDipDuty)) }

// The physical angle of each LED, so the tests say where on the dial a
// countdown starts rather than restating the index arithmetic.
func ledAngle(i int, led0 float64) float64 {
	a := led0 + 30*float64(i)
	for a >= 360 {
		a -= 360
	}
	return a
}

func TestRingIndexForMatchesTheTwelveLEDRing(t *testing.T) {
	for _, led0 := range []float64{0, 195, 210, 240} {
		for a := 0.0; a < 360; a += 7.5 {
			if got, want := ringIndexFor(a, led0, 12), ringLEDFor(a, led0); got != want {
				t.Fatalf("ringIndexFor(%v, %v, 12) = %d, ringLEDFor = %d", a, led0, got, want)
			}
		}
	}
}

// The countdown starts at 12 o'clock on every board: on the hour where the
// LEDs sit on the hours, and the LED just clockwise of it on the Dot 3.
func TestCountdownStartsAtTwelveOClock(t *testing.T) {
	for _, b := range countdownBoards {
		start := countdownStart(b.led0, 12)
		if start != b.start {
			t.Errorf("%s: start LED %d, want %d", b.name, start, b.start)
		}
		if a := ledAngle(start, b.led0); a >= 30 {
			t.Errorf("%s: start LED sits at %v degrees, want 0 to 30", b.name, a)
		}
	}
}

// Voice PE's Timer Tick: N × left / total LEDs lit from the start, clockwise,
// the last one dimmed by its fraction.
func TestCountdownFrameIsTheFractionLeft(t *testing.T) {
	total := 12 * time.Minute
	cases := []struct {
		left  time.Duration
		want  []float64 // brightness by position from the start
		label string
	}{
		{12 * time.Minute, []float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}, "full"},
		{6 * time.Minute, []float64{1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0}, "half"},
		{210 * time.Second, []float64{1, 1, 1, 0.5, 0, 0, 0, 0, 0, 0, 0, 0}, "3.5 LEDs"},
		{15 * time.Second, []float64{0.25, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, "a quarter LED"},
		{0, []float64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, "done"},
	}
	for _, b := range countdownBoards {
		for _, c := range cases {
			// Shimmer parked on the last position so it dips nothing lit
			// except in the full case, checked separately below.
			f := countdownFrame(c.left, total, 12, b.start, 11, [][3]uint8{{200, 0, 0}})
			for pos, w := range c.want {
				p := (b.start + pos) % 12
				if f[p].ID != p {
					t.Fatalf("%s %s: LED %d carries ID %d", b.name, c.label, p, f[p].ID)
				}
				// Position 11 is the last lit LED when full, so it is
				// never dipped.
				want := uint8(math.Round(200 * math.Pow(w, countdownGamma)))
				if f[p].R != want {
					t.Errorf("%s %s: position %d (LED %d) R=%d, want %d", b.name, c.label, pos, p, f[p].R, want)
				}
			}
		}
	}
}

// The shimmer dips one LED to half, never the last lit one, and steps
// counterclockwise.
func TestCountdownShimmerMatchesVoicePE(t *testing.T) {
	// ESPHome's default gamma_correct for the fade; the dip at least as deep
	// as Voice PE's 0.9^2.8 (about 74% duty), so it never reads fainter.
	if countdownGamma != 2.8 {
		t.Fatalf("gamma %v, want ESPHome's 2.8", countdownGamma)
	}
	if countdownDipDuty > math.Pow(0.9, 2.8) || countdownDipDuty < 0.3 {
		t.Fatalf("dip duty %v: want no shallower than Voice PE's, and the LED still lit", countdownDipDuty)
	}
	if d := dipped(200); d != 100 {
		t.Fatalf("the dip leaves %d of 200, want 100", d)
	}
}

func TestCountdownShimmer(t *testing.T) {
	total, left := 12*time.Minute, 6*time.Minute // positions 0..5 lit
	for _, b := range countdownBoards {
		f := countdownFrame(left, total, 12, b.start, 2, [][3]uint8{{200, 200, 200}})
		for pos := 0; pos < 6; pos++ {
			p := (b.start + pos) % 12
			want := uint8(200)
			if pos == 2 {
				want = dipped(200)
			}
			if f[p].R != want {
				t.Errorf("%s: position %d R=%d, want %d", b.name, pos, f[p].R, want)
			}
		}
		f = countdownFrame(left, total, 12, b.start, 5, [][3]uint8{{200, 200, 200}})
		if p := (b.start + 5) % 12; f[p].R != 200 {
			t.Errorf("%s: shimmer dipped the last lit LED (R=%d)", b.name, f[p].R)
		}
		// Out-of-range and negative steps wrap rather than vanish.
		a := countdownFrame(left, total, 12, b.start, -10, [][3]uint8{{200, 200, 200}})
		if p := (b.start + 2) % 12; a[p].R != dipped(200) {
			t.Errorf("%s: shimmer -10 should dip position 2, R=%d", b.name, a[p].R)
		}
	}

	ring := &recordingRing{}
	s := testServer(ring)
	s.countdown.shimmer = 0
	s.SetCountdown(spec(10*time.Minute, 10*time.Minute, amber))
	defer s.clearCountdown()
	time.Sleep(2*countdownTick + countdownTick/2)
	s.countdown.mu.Lock()
	got := s.countdown.shimmer
	s.countdown.mu.Unlock()
	if got != 10 && got != 9 && got != 11 {
		t.Errorf("after two ticks the shimmer is at %d, want it stepped down from 0 (10)", got)
	}
}

// A palette maps by position from the start, so a rainbow stays put while
// the arc shrinks through it.
func TestCountdownPaletteByPosition(t *testing.T) {
	palette := make([][3]uint8, 12)
	for i := range palette {
		palette[i] = [3]uint8{uint8(10 * (i + 1)), 0, 0}
	}
	f := countdownFrame(time.Minute, time.Minute, 12, 4, 11, palette)
	for pos := 0; pos < 11; pos++ {
		if got := f[(4+pos)%12].R; got != uint8(10*(pos+1)) {
			t.Fatalf("position %d R=%d, want %d", pos, got, 10*(pos+1))
		}
	}
}

func TestCountdownFrameDegenerateInputs(t *testing.T) {
	for _, f := range [][]led.Led{
		countdownFrame(time.Minute, 0, 12, 0, 0, amber),
		countdownFrame(-time.Second, time.Minute, 12, 0, 0, amber),
		countdownFrame(time.Minute, time.Minute, 12, 0, 0, nil),
	} {
		for _, l := range f {
			if lit(l) {
				t.Fatalf("degenerate input lit LED %d", l.ID)
			}
		}
	}
	// More left than the total fills the ring and no more.
	f := countdownFrame(2*time.Minute, time.Minute, 12, 0, 11, amber)
	for _, l := range f[:11] {
		if !lit(l) {
			t.Fatalf("LED %d dark with more left than the total", l.ID)
		}
	}
	if len(countdownFrame(time.Minute, time.Minute, 0, 0, 0, amber)) != 0 {
		t.Fatal("a ring of no LEDs returned LEDs")
	}
}

// Muted, Voice PE marks the mute on the countdown: red at 3 and 9 o'clock,
// the LEDs either side dark. Where no LED sits on the hour the mark is the
// pair straddling it, centred on the hour.
func TestMuteMarkersAtThreeAndNine(t *testing.T) {
	for _, b := range countdownBoards {
		f := withMuteMarkers(countdownFrame(time.Minute, time.Minute, 12, b.start, 0, [][3]uint8{{0, 200, 0}}), b.led0)
		for h, marks := range b.mute {
			hour := []float64{90, 270}[h]
			sum := 0.0
			for _, m := range marks {
				if !isRed(f[m]) {
					t.Errorf("%s: marker LED %d is %+v, want mute red", b.name, m, f[m])
				}
				a := ledAngle(m, b.led0)
				if a-hour > 180 {
					a -= 360
				}
				sum += a
			}
			if centre := sum / float64(len(marks)); centre != hour {
				t.Errorf("%s: the mark for %v degrees is centred on %v", b.name, hour, centre)
			}
			if b.dark {
				for _, n := range []int{(marks[0] + 11) % 12, (marks[0] + 1) % 12} {
					if lit(f[n]) {
						t.Errorf("%s: LED %d beside the marker is lit", b.name, n)
					}
				}
			}
		}
		lights := 0
		for _, l := range f {
			if l.G > 0 {
				lights++
			}
		}
		if lights != b.left {
			t.Errorf("%s: %d countdown LEDs left beside the markers, want %d", b.name, lights, b.left)
		}
	}
}

func TestCountdownShowsTable(t *testing.T) {
	for _, c := range []struct {
		linkDown, volume, flash, muted, owned, want bool
	}{
		{false, false, false, false, false, true}, // idle: the countdown shows
		{false, false, false, false, true, false}, // a turn holds the ring
		{false, false, false, true, false, true},  // muted: shown, marked
		{false, false, false, true, true, true},   // muted beats a turn's frame
		{true, false, false, false, false, false}, // the link ring
		{true, false, false, true, false, false},
		{false, true, false, false, false, false}, // the volume arc
		{false, true, false, true, false, false},
		{false, false, true, false, false, false}, // a flash
	} {
		if got := countdownShows(c.linkDown, c.volume, c.flash, c.muted, c.owned); got != c.want {
			t.Errorf("countdownShows(link=%v vol=%v flash=%v muted=%v owned=%v) = %v, want %v",
				c.linkDown, c.volume, c.flash, c.muted, c.owned, got, c.want)
		}
	}
}

func spec(left, total time.Duration, colors [][3]uint8) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"type":        "led_timer",
		"remainingMs": left.Milliseconds(),
		"totalMs":     total.Milliseconds(),
		"colors":      colors,
	})
	return b
}

func lastFrame(r *recordingRing) []led.Led {
	f := r.allFrames()
	if len(f) == 0 {
		return nil
	}
	return f[len(f)-1]
}

func countLit(f []led.Led) int {
	n := 0
	for _, l := range f {
		if lit(l) {
			n++
		}
	}
	return n
}

func start() int { return countdownStart(board.CurrentLayout().RingLED0, numLEDs) }

func TestCountdownPaintsWhenIdle(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	defer s.clearCountdown()
	f := lastFrame(ring)
	if countLit(f) != 6 || !isAmber(f[start()]) {
		t.Fatalf("idle countdown frame %v, want 6 LEDs from LED %d", f, start())
	}
}

// Every turn animation sits above the countdown; the ring comes back to the
// countdown, not dark, when the turn lets go.
func TestTurnAnimationsHoldTheRingAgainstTheCountdown(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	defer s.clearCountdown()

	s.StartAnim(AnimSpec{Pattern: "solid", Colors: [][3]uint8{{0, 180, 0}}, TTLSec: 30})
	n := len(ring.allFrames())
	time.Sleep(3 * countdownTick)
	for _, f := range ring.allFrames()[n-1:] {
		for _, l := range f {
			if isAmber(l) {
				t.Fatalf("the countdown painted over the listening ring: %v", f)
			}
		}
	}

	s.StartAnim(AnimSpec{Pattern: "off"})
	if f := lastFrame(ring); countLit(f) != 6 || !isAmber(f[start()]) {
		t.Fatalf("after off the ring is %v, want the countdown back at once", f)
	}

	// A lit controller frame holds it too; a dark one lets it go.
	s.SetControllerFrame(frame(0, 0, 90), nil)
	time.Sleep(2 * countdownTick)
	if f := lastFrame(ring); f[0].B != 90 {
		t.Fatalf("the countdown painted over a controller frame: %v", f)
	}
	s.SetControllerFrame(frame(0, 0, 0), nil)
	if f := lastFrame(ring); countLit(f) != 6 {
		t.Fatalf("a dark controller frame did not hand back to the countdown: %v", f)
	}
}

// A TTL'd animation that expires hands back to the countdown.
func TestAnimationExpiryHandsBackToTheCountdown(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	defer s.clearCountdown()
	s.StartAnim(AnimSpec{Pattern: "pulse", Colors: [][3]uint8{{0, 0, 200}}, PeriodMs: 200, TTLSec: 1})
	time.Sleep(1300 * time.Millisecond)
	if f := lastFrame(ring); countLit(f) != 6 || !isAmber(f[start()]) {
		t.Fatalf("after the TTL the ring is %v, want the countdown", f)
	}
}

func TestMutedCountdownCarriesTheMarkers(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.mute.muted = true
	s.SetCountdown(spec(12*time.Minute, 12*time.Minute, amber))
	defer s.clearCountdown()
	led0 := board.CurrentLayout().RingLED0
	m := ringIndexFor(90, led0, 12)
	f := lastFrame(ring)
	if !isRed(f[m]) || lit(f[(m+1)%12]) || !isAmber(f[start()]) {
		t.Fatalf("muted countdown frame %v, want countdown with a red marker at LED %d", f, m)
	}
	// The mute ring's own painters show the same while a timer runs.
	s.mute.showMuteLEDs()
	if f := lastFrame(ring); !isRed(f[m]) || !isAmber(f[start()]) {
		t.Fatalf("showMuteLEDs during a countdown painted %v", f)
	}
	// And go back to the plain red ring when it ends.
	s.clearCountdown()
	for _, l := range lastFrame(ring) {
		if !isRed(l) {
			t.Fatalf("countdown ended while muted: LED %d is %+v, want the red ring", l.ID, l)
		}
	}
}

// Unmuting with a timer running goes to the countdown, not dark.
func TestUnmuteShowsTheCountdown(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	defer s.clearCountdown()
	s.mute.clearLEDs()
	if f := lastFrame(ring); countLit(f) != 6 {
		t.Fatalf("unmute painted %v, want the countdown", f)
	}
}

func TestCountdownYieldsToTheLinkRing(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetLinkDown(true)
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	defer s.clearCountdown()
	s.SetLEDs(frame(60, 10, 0), nil) // a link pulse frame
	time.Sleep(2 * countdownTick)
	if f := lastFrame(ring); f[0].R != 60 || f[0].G != 10 {
		t.Fatalf("the countdown painted over the link pulse: %v", f)
	}
}

// The device ends the countdown on its own clock and hands the ring back.
func TestCountdownEndsOnItsOwn(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(250*time.Millisecond, time.Minute, amber))
	time.Sleep(250*time.Millisecond + 2*countdownTick)
	if f := lastFrame(ring); countLit(f) != 0 {
		t.Fatalf("after the end the ring is %v, want dark", f)
	}
	s.countdown.mu.Lock()
	active := s.countdown.active
	s.countdown.mu.Unlock()
	if active {
		t.Fatal("countdown still active after its deadline")
	}
}

func TestCountdownClearAndBadSpecs(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	for i, raw := range []json.RawMessage{
		spec(0, 12*time.Minute, amber),
		json.RawMessage(`{"type":"led_timer"}`),
		spec(time.Minute, time.Minute, nil),
	} {
		s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
		s.SetCountdown(raw)
		if f := lastFrame(ring); countLit(f) != 0 {
			t.Fatalf("clear %d left %v on the ring", i, f)
		}
	}
	// Malformed JSON changes nothing.
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	n := len(ring.allFrames())
	s.SetCountdown(json.RawMessage(`{"remainingMs":"soon"}`))
	if len(ring.allFrames()) != n {
		t.Fatal("a malformed spec painted the ring")
	}
	s.clearCountdown()
}

// An update while running moves the deadline without restarting the ticker,
// so the shimmer keeps its step (a restart reads as a jump).
func TestCountdownUpdateKeepsOneTicker(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(6*time.Minute, 12*time.Minute, amber))
	defer s.clearCountdown()
	s.countdown.mu.Lock()
	gen := s.countdown.gen
	s.countdown.mu.Unlock()
	s.SetCountdown(spec(3*time.Minute, 12*time.Minute, amber))
	s.countdown.mu.Lock()
	same := s.countdown.gen == gen
	s.countdown.mu.Unlock()
	if !same {
		t.Fatal("an update restarted the countdown")
	}
	if f := lastFrame(ring); countLit(f) != 3 {
		t.Fatalf("after the update the ring shows %d LEDs, want 3", countLit(f))
	}
}

func TestCountdownClampsLongTimers(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	s.SetCountdown(spec(100*time.Hour, 100*time.Hour, amber))
	defer s.clearCountdown()
	s.countdown.mu.Lock()
	left := time.Until(s.countdown.deadline)
	s.countdown.mu.Unlock()
	if left > countdownMax {
		t.Fatalf("deadline %v away, want at most %v", left, countdownMax)
	}
}

func ExampleCountdownSpec() {
	var c CountdownSpec
	_ = json.Unmarshal([]byte(`{"type":"led_timer","remainingMs":90000,"totalMs":300000,"colors":[[200,170,120]]}`), &c)
	fmt.Println(c.RemainingMs, c.TotalMs, c.Colors)
	// Output: 90000 300000 [[200 170 120]]
}
