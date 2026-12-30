package messages

import (
	"sync"
	"time"
)

// busyTracker says whether whatscli is loading anything: connecting,
// catching up on what was missed, syncing history, fetching older messages,
// downloading media. Each reason is a key, on until stopped or (for ones
// with no clear end) until its deadline passes. notify hears only changes.
type busyTracker struct {
	mu     sync.Mutex
	until  map[string]time.Time // zero time: until stopped
	shown  bool
	timer  *time.Timer
	notify func(bool)
}

func newBusyTracker(notify func(bool)) *busyTracker {
	return &busyTracker{until: map[string]time.Time{}, notify: notify}
}

// on until stop
func (b *busyTracker) start(key string) {
	if b != nil {
		b.set(key, time.Time{})
	}
}

// on for d from now (each call extends it), or until stop
func (b *busyTracker) pulse(key string, d time.Duration) {
	if b != nil {
		b.set(key, time.Now().Add(d))
	}
}

func (b *busyTracker) stop(key string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.until, key)
	b.updateLocked()
}

func (b *busyTracker) set(key string, t time.Time) {
	b.mu.Lock()
	b.until[key] = t
	b.updateLocked()
}

// whether anything is loading
func (b *busyTracker) busy() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shown
}

// drops expired keys, tells notify about a change and arms the timer for
// the next deadline; unlocks b.mu
func (b *busyTracker) updateLocked() {
	now := time.Now()
	var next time.Time
	for k, t := range b.until {
		switch {
		case t.IsZero():
		case !t.After(now):
			delete(b.until, k)
		case next.IsZero() || t.Before(next):
			next = t
		}
	}
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	if !next.IsZero() {
		b.timer = time.AfterFunc(next.Sub(now), func() {
			b.mu.Lock()
			b.updateLocked()
		})
	}
	on := len(b.until) > 0
	changed := on != b.shown
	b.shown = on
	notify := b.notify
	b.mu.Unlock()
	if changed && notify != nil {
		notify(on)
	}
}
