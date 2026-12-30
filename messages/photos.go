package messages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/normen/whatscli/config"
	"go.mau.fi/whatsmeow"
)

// Photos of the open chat are fetched for display, newest first and two at a
// time, into a cache folder capped at ui.photo_cache_mb.

const photoWorkers = 2

type photoRequest struct{ id, chat string }

type photoQueue struct {
	lock    sync.Mutex
	pending []photoRequest
	asked   map[string]time.Time // when it may be asked for again (zero: never)
	workers int

	open   func() string // the open chat
	online func() bool
	fetch  func(id string) error
	ready  func(id, chat string)
}

// PhotoPath is where a photo message's image is kept once fetched.
func PhotoPath(id string) string {
	return filepath.Join(config.GetPhotoDir(), filepath.Base(id))
}

// FetchPhoto asks for a photo of the open chat; it never blocks, and asking
// again on every redraw is fine.
func (sm *SessionManager) FetchPhoto(id, chat string) {
	sm.photos.add(id, chat)
}

func (sm *SessionManager) newPhotoQueue() *photoQueue {
	return &photoQueue{
		open:   sm.receiver,
		online: func() bool { return sm.client != nil && sm.client.IsConnected() },
		fetch:  sm.downloadPhoto,
		ready:  sm.uiHandler.PhotoReady,
	}
}

func (q *photoQueue) add(id, chat string) {
	q.lock.Lock()
	defer q.lock.Unlock()
	if again, ok := q.asked[id]; ok && (again.IsZero() || time.Now().Before(again)) {
		return
	}
	if q.asked == nil {
		q.asked = map[string]time.Time{}
	}
	q.asked[id] = time.Time{}
	q.pending = append(q.pending, photoRequest{id, chat})
	if q.workers < photoWorkers {
		q.workers++
		go q.work()
	}
}

func (q *photoQueue) work() {
	for {
		q.lock.Lock()
		n := len(q.pending)
		if n == 0 {
			q.workers--
			q.lock.Unlock()
			return
		}
		req := q.pending[n-1] // chats are drawn oldest first
		q.pending = q.pending[:n-1]
		if q.open() != req.chat {
			delete(q.asked, req.id) // asked for again when that chat opens
			q.lock.Unlock()
			continue
		}
		if !q.online() {
			q.pending = append(q.pending, req)
			q.lock.Unlock()
			time.Sleep(2 * time.Second)
			continue
		}
		q.lock.Unlock()
		if err := q.fetch(req.id); err == nil {
			q.ready(req.id, req.chat)
		} else if !errors.Is(err, errPhotoGone) {
			q.lock.Lock()
			q.asked[req.id] = time.Now().Add(time.Minute)
			q.lock.Unlock()
		}
	}
}

var errPhotoGone = errors.New("photo is no longer available")

func (sm *SessionManager) downloadPhoto(id string) error {
	path := PhotoPath(id)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	msg, ok := sm.db.GetMessage(id)
	if !ok {
		return errPhotoGone
	}
	media, err := downloadableFromMessage(msg)
	if err != nil {
		return errPhotoGone
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sm.busy.start("photo:" + id)
	data, err := sm.client.Download(ctx, media)
	sm.busy.stop("photo:" + id)
	if errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) ||
		errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410) {
		return errPhotoGone
	}
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// the reader never sees half a file
	if err = os.WriteFile(path+".part", data, 0o600); err != nil {
		return err
	}
	if err = os.Rename(path+".part", path); err != nil {
		return err
	}
	prunePhotos(filepath.Dir(path), int64(config.Config.Ui.PhotoCacheMb)<<20, path)
	return nil
}

var pruneLock sync.Mutex

// deletes the photos not shown for longest until the folder is under max
// bytes, always keeping the file keep
func prunePhotos(dir string, max int64, keep string) {
	pruneLock.Lock()
	defer pruneLock.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []os.FileInfo
	var total int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			files = append(files, info)
			total += info.Size()
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, f := range files {
		if total <= max {
			return
		}
		if path := filepath.Join(dir, f.Name()); path != keep && filepath.Ext(path) != ".part" && os.Remove(path) == nil {
			total -= f.Size()
		}
	}
}
