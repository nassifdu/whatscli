package main

import (
	"sync/atomic"
	"time"
)

// While whatscli loads anything (connecting, catching up, syncing history,
// fetching older messages, downloading media) the dot on the wordmark's i
// blinks: i, ı, i, ı.

var (
	busyOn    atomic.Bool
	busyGen   atomic.Uint64
	busyBlink bool // the dot is off now (UI goroutine only)
)

const busyBlinkEvery = 500 * time.Millisecond

func (u UiHandler) SetBusy(on bool) {
	if busyOn.Swap(on) == on {
		return
	}
	gen := busyGen.Add(1)
	if on {
		go blinkWordmark(gen)
		return
	}
	go app.QueueUpdateDraw(func() {
		busyBlink = false
		updateHeader()
	})
}

// flips the dot until loading ends (or starts over, with a newer gen)
func blinkWordmark(gen uint64) {
	tick := time.NewTicker(busyBlinkEvery)
	defer tick.Stop()
	for range tick.C {
		if busyGen.Load() != gen {
			return
		}
		app.QueueUpdateDraw(func() {
			if busyGen.Load() != gen {
				return
			}
			busyBlink = !busyBlink
			updateHeader()
		})
	}
}

// the wordmark's last letter: a dotless i while the dot blinks off
func wordmarkI() string {
	if busyBlink {
		return "ı"
	}
	return "i"
}
