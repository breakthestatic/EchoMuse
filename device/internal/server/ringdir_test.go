package server

import (
	"math"
	"testing"
)

// The old mapping, kept here to hold a ring with LED 0 at 240 (radar, and
// biscuit until 2026-11-30) to it: round to the nearest 30 degrees, then
// count from LED 0 at 240.
func oldBiscuitLED(angleDeg float64) int {
	norm := int(math.Round(angleDeg/30)) * 30
	return ((norm - 240 + 360) % 360) / 30 % 12
}

func TestRingLEDForKeepsBiscuitsMapping(t *testing.T) {
	for a := 0.0; a < 360; a += 1 {
		if got, want := ringLEDFor(a, 240), oldBiscuitLED(a); got != want {
			t.Errorf("%v degrees: LED %d, was %d", a, got, want)
		}
	}
}

// The Dot 3's microphones and LEDs are both on the hours, LED 0 at 7 o'clock
// (PCB 30-004047, 2026-11-30): each microphone takes the LED beside it.
func TestRingLEDForTheDot3(t *testing.T) {
	for _, c := range []struct {
		angle float64
		want  int
	}{{210, 0}, {0, 5}, {90, 8}, {180, 11}, {270, 2}, {195, 0}, {359, 5}} {
		if got := ringLEDFor(c.angle, 210); got != c.want {
			t.Errorf("%v degrees: LED %d, want %d", c.angle, got, c.want)
		}
	}
}

// A ring whose LEDs straddle the hours (LED 0 at 195): a microphone on the
// hour lands halfway and takes the LED clockwise of it.
func TestRingLEDForAStraddlingRing(t *testing.T) {
	for _, c := range []struct {
		angle float64
		want  int
	}{{180, 0}, {270, 3}, {0, 6}, {90, 9}, {195, 0}, {165, 11}, {359, 5}} {
		if got := ringLEDFor(c.angle, 195); got != c.want {
			t.Errorf("%v degrees: LED %d, want %d", c.angle, got, c.want)
		}
	}
}
