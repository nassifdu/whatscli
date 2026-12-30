package messages

import (
	"sync"
	"testing"
	"time"
)

func TestBusyTracker(t *testing.T) {
	var mu sync.Mutex
	var got []bool
	b := newBusyTracker(func(on bool) { mu.Lock(); got = append(got, on); mu.Unlock() })
	seen := func() []bool { mu.Lock(); defer mu.Unlock(); return append([]bool(nil), got...) }

	b.start("connect")
	b.start("download") // already on: no second notice
	b.stop("connect")
	if !b.busy() {
		t.Fatal("still downloading, should be busy")
	}
	b.stop("download")
	if b.busy() {
		t.Fatal("nothing left, should be idle")
	}
	if s := seen(); len(s) != 2 || !s[0] || s[1] {
		t.Fatalf("notices %v, want [true false]", s)
	}

	b.pulse("history", 30*time.Millisecond)
	b.pulse("history", 60*time.Millisecond) // extended
	time.Sleep(40 * time.Millisecond)
	if !b.busy() {
		t.Fatal("pulse ended before its extended deadline")
	}
	time.Sleep(60 * time.Millisecond)
	if b.busy() {
		t.Fatal("pulse never ended")
	}
}
