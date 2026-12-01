package server

import (
	"encoding/json"
	"log"
	"math"
	"sync"
	"time"

	"github.com/wilbowes/EchoMuse/pkg/board"
	"github.com/wilbowes/EchoMuse/pkg/led"
)

// The timer countdown (led_timer): a running voice-assistant timer shown on
// the ring the way Home Assistant Voice PE shows it (its "Timer Tick" effect,
// home-assistant-voice.yaml):
//
//   - The lit arc is the fraction of the timer left, N × left / total LEDs,
//     starting at 12 o'clock and running clockwise. The last LED is dimmed by
//     its leftover fraction, so the arc's end moves back counterclockwise
//     toward 12 o'clock smoothly as the time runs out.
//   - A dark wave steps one LED counterclockwise every 100ms, never dimming
//     the last lit LED: a pulse runs through the arc, so a long timer still
//     reads as running. Wider and deeper than Voice PE's one-LED dip, for the
//     Dot 3's light guide (countdownWave); the fade goes through ESPHome's
//     gamma.
//   - It sits below every turn animation (listening, thinking, a reply, the
//     ringing alarm) and above idle. It shows while muted, with the mute
//     marked by red at 3 and 9 o'clock (withMuteMarkers) unless the board's
//     mute button lights itself (board MuteButtonLit), as both Dots' do. The
//     identify pulse, the volume arc, a flash and the link rings all beat it.
//
// The controller picks which timer to show and sends what is left of it; the
// device counts down on its own clock and stops at the end, so a controller
// that goes away cannot leave the ring counting.

// countdownTick is Voice PE's update interval for the effect.
const countdownTick = 100 * time.Millisecond

// countdownMax bounds what a message can ask for. Home Assistant timers run
// to hours; a day is beyond any of them and still ends on its own.
const countdownMax = 24 * time.Hour

// countdownWave is the pulse: a dark wave three LEDs wide that steps one LED
// counterclockwise every tick, the duty at its centre and either side.
//
// Voice PE dips one LED to 0.9 (its "Timer Tick"), about 74% duty once
// ESPHome's gamma correction (gamma_correct, default 2.8) has run. On the
// Dot 3 that, and then a one-LED dip to half, left the moving effect hard to
// make out (G090…H2Q, 2026-11-30): its light guide spreads each LED into its
// neighbours, which averages a narrow dip away. A wider, deeper wave survives
// the spread and reads as Voice PE's pulse running through the arc. Applied
// as a duty, after the fade's gamma, so the depth is the same wherever it is.
var countdownWave = [2]float64{0.15, 0.5}

// waveDuty is the wave's duty for a position dist steps from its centre
// around an n-LED ring.
func waveDuty(dist, n int) float64 {
	dist = ((dist % n) + n) % n
	if n-dist < dist {
		dist = n - dist
	}
	if dist < len(countdownWave) {
		return countdownWave[dist]
	}
	return 1
}

// countdownGamma is the curve the last LED's fade goes through, ESPHome's
// default, so the arc's end fades as on Voice PE. The colour itself is the
// scene's, as everywhere else on the ring.
const countdownGamma = 2.8

// muteRed is the mute ring's colour, and so the countdown's mute markers'.
var muteRed = led.Led{R: 180, G: 0, B: 0}

// CountdownSpec is a led_timer message. RemainingMs at or below zero, or a
// missing TotalMs, clears the countdown.
type CountdownSpec struct {
	RemainingMs int64      `json:"remainingMs"`
	TotalMs     int64      `json:"totalMs"`
	Colors      [][3]uint8 `json:"colors"`
}

type countdownState struct {
	mu       sync.Mutex
	gen      uint64
	active   bool
	deadline time.Time
	total    time.Duration
	colors   [][3]uint8
	shimmer  int
}

// ringIndexFor is the LED nearest angleDeg on an n-LED ring whose LED 0 sits
// at led0 degrees, both clockwise from 12 o'clock, the LEDs evenly spaced.
// ringLEDFor is the 12-LED case.
func ringIndexFor(angleDeg, led0 float64, n int) int {
	if n <= 0 {
		return 0
	}
	step := 360 / float64(n)
	i := int(math.Floor((angleDeg-led0)/step+0.5)) % n
	if i < 0 {
		i += n
	}
	return i
}

// countdownFrame is one frame of the countdown on an n-LED ring. start is the
// LED at (or nearest) 12 o'clock; positions run clockwise from it. shimmer is
// the position, counted from start, of the dipped LED.
func countdownFrame(remaining, total time.Duration, n, start, shimmer int, colors [][3]uint8) []led.Led {
	frame := make([]led.Led, n)
	for i := range frame {
		frame[i].ID = i
	}
	if n <= 0 || total <= 0 || remaining <= 0 || len(colors) == 0 {
		return frame
	}
	ratio := float64(n) * float64(remaining) / float64(total)
	if ratio > float64(n) {
		ratio = float64(n)
	}
	lastOn := int(math.Ceil(ratio)) - 1
	shimmer = ((shimmer % n) + n) % n
	for i := 0; i < n && float64(i) < ratio; i++ {
		b := math.Pow(math.Min(ratio-float64(i), 1), countdownGamma)
		if i != lastOn {
			b *= waveDuty(i-shimmer, n)
		}
		c := colors[0]
		if len(colors) > 1 {
			c = colors[i%len(colors)]
		}
		p := (start + i) % n
		frame[p] = led.Led{
			ID: p,
			R:  uint8(math.Round(float64(c[0]) * b)),
			G:  uint8(math.Round(float64(c[1]) * b)),
			B:  uint8(math.Round(float64(c[2]) * b)),
		}
	}
	return frame
}

// withMuteMarkers marks the mute on a countdown frame as Voice PE does: red
// at 3 and 9 o'clock, the LED either side of each dark. On a ring whose LEDs
// sat between the hours no LED would be at 3 or 9, and the nearest would read
// as 3:30 and 9:30; there the mark is the PAIR of LEDs straddling the hour,
// centred on it, and nothing is darkened, which would leave only four LEDs of
// countdown. The Dot 2's LEDs sit between the hours.
func withMuteMarkers(frame []led.Led, led0 float64) []led.Led {
	n := len(frame)
	if n == 0 {
		return frame
	}
	out := append([]led.Led(nil), frame...)
	red := func(p int) { out[p] = led.Led{ID: p, R: muteRed.R, G: muteRed.G, B: muteRed.B} }
	for _, angle := range []float64{90, 270} {
		marks := muteMarkLEDs(angle, led0, n)
		if len(marks) == 1 {
			m := marks[0]
			out[(m+n-1)%n] = led.Led{ID: (m + n - 1) % n}
			out[(m+1)%n] = led.Led{ID: (m + 1) % n}
		}
		for _, p := range marks {
			red(p)
		}
	}
	return out
}

// muteMarkLEDs are the LEDs that mark angleDeg: the one on it, or the two
// either side when the nearest is more than a quarter step away.
func muteMarkLEDs(angleDeg, led0 float64, n int) []int {
	pos := (angleDeg - led0) / (360 / float64(n))
	if off := pos - math.Floor(pos); off > 0.25 && off < 0.75 {
		lo := ((int(math.Floor(pos)) % n) + n) % n
		return []int{lo, (lo + 1) % n}
	}
	return []int{ringIndexFor(angleDeg, led0, n)}
}

// countdownStart is the board's 12 o'clock LED.
func countdownStart(led0 float64, n int) int { return ringIndexFor(0, led0, n) }

// SetCountdown applies a led_timer message. A new spec while one runs only
// moves the deadline and colours, so the shimmer keeps its step.
func (s *Server) SetCountdown(raw json.RawMessage) {
	var spec CountdownSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		log.Printf("led_timer: bad spec: %v", err)
		return
	}
	remaining := time.Duration(spec.RemainingMs) * time.Millisecond
	total := time.Duration(spec.TotalMs) * time.Millisecond
	if remaining <= 0 || total <= 0 || len(spec.Colors) == 0 {
		s.clearCountdown()
		return
	}
	if remaining > countdownMax {
		remaining = countdownMax
	}
	if total < remaining {
		total = remaining
	}

	c := &s.countdown
	c.mu.Lock()
	c.deadline = time.Now().Add(remaining)
	c.total = total
	c.colors = append([][3]uint8(nil), spec.Colors...)
	if c.active {
		c.mu.Unlock()
		s.paintCountdown()
		return
	}
	c.active = true
	c.gen++
	gen := c.gen
	c.mu.Unlock()

	log.Printf("led_timer: counting down %v of %v", remaining.Round(time.Second), total.Round(time.Second))
	s.paintCountdown()
	go s.runCountdown(gen)
}

// clearCountdown ends the countdown and hands the ring to what is under it.
func (s *Server) clearCountdown() {
	c := &s.countdown
	c.mu.Lock()
	was := c.active
	c.active = false
	c.gen++
	c.mu.Unlock()
	if was {
		log.Printf("led_timer: cleared")
		s.countdownEnded()
	}
}

func (s *Server) runCountdown(gen uint64) {
	ticker := time.NewTicker(countdownTick)
	defer ticker.Stop()
	for range ticker.C {
		c := &s.countdown
		c.mu.Lock()
		if c.gen != gen || !c.active {
			c.mu.Unlock()
			return
		}
		if !time.Now().Before(c.deadline) {
			c.active = false
			c.gen++
			c.mu.Unlock()
			s.countdownEnded()
			return
		}
		// Voice PE steps its index down each tick: counterclockwise.
		c.shimmer = (c.shimmer + numLEDs - 1) % numLEDs
		c.mu.Unlock()
		s.paintCountdown()
	}
}

// countdownEnded repaints whatever the countdown was showing over.
func (s *Server) countdownEnded() {
	if s.LinkDown() || s.flashActive() || s.volume.DisplayActive() {
		return // each of those hands the ring back itself
	}
	if s.mute.IsMuted() {
		s.mute.showMuteLEDs()
		return
	}
	if !s.ringOwned.Load() {
		s.paintBaseLEDs()
	}
}

// countdownNow is the frame to show, or nil when the countdown is not running.
func (s *Server) countdownNow() []led.Led {
	c := &s.countdown
	c.mu.Lock()
	if !c.active {
		c.mu.Unlock()
		return nil
	}
	remaining := time.Until(c.deadline)
	total, colors, shimmer := c.total, c.colors, c.shimmer
	c.mu.Unlock()
	if remaining <= 0 {
		return nil
	}
	led0 := board.CurrentLayout().RingLED0
	return countdownFrame(remaining, total, numLEDs, countdownStart(led0, numLEDs), shimmer, colors)
}

// countdownShows reports whether the countdown may take the ring, from what
// else wants it. Pure, so the table can be tested without hardware.
//
//   - linkDown, volumeActive, flash: those layers sit above it.
//   - muted: the countdown shows, with the mute marked on it (mutedFrame).
//   - owned: a turn animation or a controller frame holds the ring.
func countdownShows(linkDown, volumeActive, flash, muted, owned bool) bool {
	if linkDown || volumeActive || flash {
		return false
	}
	return muted || !owned
}

// paintCountdown paints the current frame if the countdown may show. Its
// frames are not recorded in baseLEDs: they are a layer of their own.
func (s *Server) paintCountdown() {
	s.ownMu.Lock()
	defer s.ownMu.Unlock()
	if !countdownShows(s.LinkDown(), s.volume.DisplayActive(), s.flashActive(), s.mute.IsMuted(), s.ringOwned.Load()) {
		return
	}
	frame := s.countdownNow()
	if frame == nil {
		return
	}
	if s.mute.IsMuted() {
		frame = mutedCountdown(frame)
	}
	lc := s.gatedLED()
	if lc == nil {
		return
	}
	if err := lc.SetLEDs(frame...); err != nil {
		log.Printf("led_timer: SetLEDs: %v", err)
	}
}

// mutedFrame is what the ring shows while muted: the countdown with the mute
// marked on it when a timer is running, else the red ring.
func (s *Server) mutedFrame() []led.Led {
	if frame := s.countdownNow(); frame != nil {
		return mutedCountdown(frame)
	}
	return redRing()
}

// mutedCountdown is the countdown as it shows while muted: whole where the
// mute button lights itself, else with Voice PE's red marks.
func mutedCountdown(frame []led.Led) []led.Led {
	if muteButtonLit() {
		return frame
	}
	return withMuteMarkers(frame, board.CurrentLayout().RingLED0)
}

// muteButtonLit is the board's MuteButtonLit; a variable so tests can take
// either side.
var muteButtonLit = func() bool { return board.CurrentLayout().MuteButtonLit }

func redRing() []led.Led {
	leds := make([]led.Led, numLEDs)
	for i := range leds {
		leds[i] = led.Led{ID: i, R: muteRed.R, G: muteRed.G, B: muteRed.B}
	}
	return leds
}

// idleFrame is what the ring shows when no turn animation holds it: the
// countdown if one is running, else nil (the stored base, normally dark).
func (s *Server) idleFrame() []led.Led {
	if s.ringOwned.Load() || s.LinkDown() {
		return nil
	}
	return s.countdownNow()
}

// SetControllerFrame is a raw `leds` frame from the controller. It replaces
// any device-local animation, and holds the ring against the countdown while
// anything in it is lit.
func (s *Server) SetControllerFrame(leds []led.Led, listening *bool) {
	s.StopAnim()
	s.setRingOwned(anyLit(leds))
	s.SetLEDs(leds, listening)
}

// ReleaseRing marks the ring free of any turn animation: a new controller
// session owns it from here, and has painted nothing yet.
func (s *Server) ReleaseRing() { s.setRingOwned(false) }

// setRingOwned records whether a turn holds the ring. It waits for a
// countdown paint in flight, so none lands on top of the turn's first frame.
func (s *Server) setRingOwned(owned bool) {
	s.ownMu.Lock()
	s.ringOwned.Store(owned)
	s.ownMu.Unlock()
}

func anyLit(leds []led.Led) bool {
	for _, l := range leds {
		if l.R != 0 || l.G != 0 || l.B != 0 {
			return true
		}
	}
	return false
}
