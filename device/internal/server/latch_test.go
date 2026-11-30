package server

import (
	"testing"

	"github.com/wilbowes/EchoMuse/pkg/led"
)

func TestLatchTargetResolvesToMuted(t *testing.T) {
	cases := []struct {
		name                   string
		known, last, now, ours bool
		want, change           bool
	}{
		{"in step, unmuted", true, false, false, false, false, false},
		{"in step, muted", true, true, true, true, true, false},
		{"the button closes the latch", true, false, true, false, true, true},
		{"the button opens the latch", true, true, false, true, false, true},
		// A persisted mute at boot: the latch is still being set.
		{"boot, restored mute, latch open", false, false, false, true, true, false},
		// Still open after that: setting it failed. Stay muted.
		{"latch never closed", true, false, false, true, true, false},
		// The latch came up closed at boot, or the state was missed.
		{"boot, latch closed", false, false, true, false, true, true},
	}
	for _, c := range cases {
		got, change := latchTarget(c.known, c.last, c.now, c.ours)
		if got != c.want || change != c.change {
			t.Errorf("%s: latchTarget(known=%v, last=%v, now=%v, ours=%v) = (%v, %v), want (%v, %v)",
				c.name, c.known, c.last, c.now, c.ours, got, change, c.want, c.change)
		}
	}
}

// The reported fault on the Dot 3: ours toggled on key events while the latch
// moved on its own, so after one press they disagreed. Following the state
// file, ours matches the latch after every look, however many key events
// arrived in between.
func TestMuteFollowsTheLatch(t *testing.T) {
	latch := false
	var reported []bool
	m := newMuteController(func() led.Controller { return nil }, func(muted bool) {
		reported = append(reported, muted)
	})
	m.latch.read = func() (bool, error) { return latch, nil }

	m.checkLatch() // the first look, at start
	for i, l := range []bool{true, true, false, true, false, false} {
		latch = l
		m.checkLatch()
		if m.IsMuted() != l {
			t.Fatalf("look %d: latch muted=%v, ours muted=%v", i, l, m.IsMuted())
		}
	}
	want := []bool{true, false, true, false}
	if len(reported) != len(want) {
		t.Fatalf("reported %v, want %v (one report per change)", reported, want)
	}
	for i := range want {
		if reported[i] != want[i] {
			t.Fatalf("reported %v, want %v", reported, want)
		}
	}
}

// A mute restored from state.json is not undone while the latch is still
// open: the latch has to open after having been closed.
func TestRestoredMuteSurvivesAnOpenLatch(t *testing.T) {
	m := newMuteController(func() led.Controller { return nil }, nil)
	m.muted = true
	m.latch.read = func() (bool, error) { return false, nil }
	for i := 0; i < 3; i++ {
		m.checkLatch()
	}
	if !m.IsMuted() {
		t.Fatal("a restored mute was undone by a latch that never closed")
	}
}
