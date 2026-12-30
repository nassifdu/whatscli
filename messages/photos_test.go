package messages

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakePhotos struct {
	sync.Mutex
	got       []string
	now, peak int
}

func newFake(open string, fail error) (*photoQueue, *fakePhotos, chan string) {
	f, ready := &fakePhotos{}, make(chan string, 50)
	q := &photoQueue{
		open:   func() string { return open },
		online: func() bool { return true },
		fetch: func(id string) error {
			f.Lock()
			f.now++
			if f.now > f.peak {
				f.peak = f.now
			}
			f.Unlock()
			time.Sleep(5 * time.Millisecond)
			f.Lock()
			f.now--
			f.got = append(f.got, id)
			f.Unlock()
			return fail
		},
		ready: func(id, chat string) { ready <- id },
	}
	return q, f, ready
}

func (q *photoQueue) wait() {
	for i := 0; i < 400; i++ {
		q.lock.Lock()
		idle := q.workers == 0
		q.lock.Unlock()
		if idle {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPhotoQueue(t *testing.T) {
	q, f, ready := newFake("chat", nil)
	for i := 0; i < 2; i++ { // asked for on every redraw
		for _, id := range []string{"1", "2", "3", "4", "5", "6"} {
			q.add(id, "chat")
		}
		q.wait()
	}
	if len(f.got) != 6 || len(ready) != 6 {
		t.Fatalf("each photo once: %v", f.got)
	}
	if f.peak > 2 {
		t.Errorf("%d at a time", f.peak)
	}
}

func TestPhotoQueueSkipsClosedChats(t *testing.T) {
	q, f, _ := newFake("other", nil)
	q.add("1", "chat")
	q.wait()
	if len(f.got) != 0 {
		t.Error("fetched for a chat that is not open")
	}
	q.open = func() string { return "chat" }
	q.add("1", "chat") // opened again
	q.wait()
	if len(f.got) != 1 {
		t.Error("not fetched once the chat is open")
	}
}

func TestPhotoQueueFailure(t *testing.T) {
	q, f, ready := newFake("chat", errors.New("expired"))
	q.add("1", "chat")
	q.wait()
	q.add("1", "chat")
	q.wait()
	if len(f.got) != 1 || len(ready) != 0 {
		t.Error("a failed photo should not be asked for again right away")
	}
}

func TestPrunePhotos(t *testing.T) {
	dir := t.TempDir()
	for i, n := range []string{"old", "mid", "new"} {
		p := filepath.Join(dir, n)
		os.WriteFile(p, make([]byte, 100), 0o600)
		when := time.Now().Add(time.Duration(i-5) * time.Hour)
		os.Chtimes(p, when, when)
	}
	prunePhotos(dir, 250, filepath.Join(dir, "old"))
	for n, want := range map[string]bool{"old": true, "mid": false, "new": true} {
		if _, err := os.Stat(filepath.Join(dir, n)); (err == nil) != want {
			t.Errorf("%s: kept=%v", n, err == nil)
		}
	}
}
