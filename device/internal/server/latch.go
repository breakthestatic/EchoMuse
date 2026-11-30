package server

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	internalLed "github.com/wilbowes/EchoMuse/internal/bindings/led"
)

// The Echo Dot 3rd gen's mute is a hardware latch (gpio-privacy, see
// internal/bindings/led/privacy.go): the button cuts the microphones itself,
// and the kernel reports the latch's state. Our mute follows that state; it
// is never toggled by counting key events. Counting them left the two
// opposite after the first press: a red button over a device that reported
// itself unmuted, then, a press later, a red ring with the latch open. The
// mics were dead both ways, by the latch or by our ADC mute.
//
// Every disagreement resolves to muted, as with biscuit's privacy driver
// (privacy.go): a closed latch always mutes us, and only the latch OPENING
// unmutes us. So a persisted mute restored at boot is kept while the latch
// is still being set (SetMuteButtonLED), or if setting it failed.

// latchPoll is how often the state file is read. Key events say when to
// look sooner, but they are not reliable enough to be the only look.
const latchPoll = 500 * time.Millisecond

// latchSettle is how long after a mute key event the state is read.
const latchSettle = 100 * time.Millisecond

type latchFollower struct {
	read    func() (bool, error)
	started atomic.Bool

	mu        sync.Mutex // one look at a time, so edges are seen in order
	known     bool       // the latch has been read at least once
	last      bool       // what it read
	errLogged bool
}

// latchTarget is what our mute should become given the latch now, the latch
// last seen (known is false before the first look) and our mute. change is
// false when ours stays as it is.
func latchTarget(known, last, now, ours bool) (target, change bool) {
	switch {
	case now && !ours:
		// The microphones are cut; say so.
		return true, true
	case !now && ours && known && last:
		// The button opened the latch.
		return false, true
	}
	return ours, false
}

// startLatch begins following the latch, on boards that have one. Called
// once the LEDs are up, after a restored mute has set the latch.
func (m *muteController) startLatch() {
	if !internalLed.PrivacyLatch() {
		return
	}
	if m.latch.started.Swap(true) {
		return
	}
	log.Println("Mute: following the gpio-privacy latch")
	m.checkLatch()
	go func() {
		t := time.NewTicker(latchPoll)
		defer t.Stop()
		for range t.C {
			m.checkLatch()
		}
	}()
}

// latchPressed is a mute key event on a latch board: look soon.
func (m *muteController) latchPressed() {
	if !m.latch.started.Load() {
		return // startLatch's first look will see it
	}
	time.AfterFunc(latchSettle, m.checkLatch)
}

func (m *muteController) checkLatch() {
	l := &m.latch
	l.mu.Lock()
	defer l.mu.Unlock()

	now, err := l.read()
	if err != nil {
		if !l.errLogged {
			log.Printf("Mute: %v", err)
			l.errLogged = true
		}
		return
	}
	l.errLogged = false

	target, change := latchTarget(l.known, l.last, now, m.IsMuted())
	l.known, l.last = true, now
	if change {
		log.Printf("Mute: privacy latch reads muted=%v — following it", now)
		m.setMuted(target)
	}
}
