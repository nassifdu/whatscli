package messages

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

)

// Messages and chats are kept in memory for speed and mirrored to a local
// SQLite file so history survives restarts (WhatsApp only sends the full
// history once, when the device is linked).
//
// Writes are not done inline: mutations only mark ids as dirty and a
// background flusher writes them in one transaction per second, which keeps
// big history syncs fast.

const persistSchema = `
CREATE TABLE IF NOT EXISTS messages (
	id            TEXT PRIMARY KEY,
	chat_id       TEXT NOT NULL,
	sender_id     TEXT,
	contact_id    TEXT,
	contact_name  TEXT,
	contact_short TEXT,
	ts            INTEGER,
	from_me       INTEGER,
	forwarded     INTEGER,
	text          TEXT,
	kind          TEXT,
	mime          TEXT,
	file_name     TEXT,
	unread        INTEGER,
	raw           BLOB
);
CREATE INDEX IF NOT EXISTS messages_chat ON messages(chat_id, ts);
CREATE TABLE IF NOT EXISTS chats (
	id           TEXT PRIMARY KEY,
	is_group     INTEGER,
	name         TEXT,
	unread       INTEGER,
	last_message INTEGER
);`

type persister struct {
	db         *sql.DB
	lock       sync.Mutex
	dirtyMsgs  map[string]struct{}
	dirtyChats map[string]struct{}
	deadChats  map[string]struct{}
	stop       chan struct{}
	done       chan struct{}
	ro         *sql.DB // read-only, for raw data lookups
}

// OpenFile loads stored messages and chats from path and starts writing
// changes back to it. Without it the database is memory-only.
func (md *MessageDatabase) OpenFile(path string) error {
	db, err := sql.Open("sqlite3", "file:"+path+"?_journal_mode=WAL&_busy_timeout=10000&_synchronous=NORMAL")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(persistSchema); err != nil {
		db.Close()
		return fmt.Errorf("creating message store: %v", err)
	}
	// columns added after the first release of the store; errors mean the
	// column is already there
	for _, col := range []string{"status INTEGER", "quoted_id TEXT", "quoted_sender TEXT", "quoted_name TEXT", "quoted_text TEXT", "reactions TEXT"} {
		db.Exec("ALTER TABLE messages ADD COLUMN " + col)
	}
	for _, col := range []string{"community INTEGER", "parent TEXT"} {
		db.Exec("ALTER TABLE chats ADD COLUMN " + col)
	}
	os.Chmod(path, 0600)
	if err = md.loadFrom(db); err != nil {
		db.Close()
		return fmt.Errorf("loading message store: %v", err)
	}
	md.persist = &persister{
		db:         db,
		dirtyMsgs:  make(map[string]struct{}),
		dirtyChats: make(map[string]struct{}),
		deadChats:  make(map[string]struct{}),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	go md.flushLoop()
	// raw messages stay on disk until something needs one; a second,
	// read-only connection so a lookup never waits for a write
	if ro, err := sql.Open("sqlite3", "file:"+path+"?mode=ro&_journal_mode=WAL&_busy_timeout=10000"); err == nil {
		md.persist.ro = ro
		rawLoader = func(id string) []byte {
			var b []byte
			if ro.QueryRow(`SELECT raw FROM messages WHERE id = ?`, id).Scan(&b) != nil {
				return nil
			}
			return b
		}
	}
	return nil
}

// fetches a message's raw data from disk (set by OpenFile)
var rawLoader func(id string) []byte

func (md *MessageDatabase) loadFrom(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, is_group, name, unread, last_message, COALESCE(community, 0), COALESCE(parent, '') FROM chats`)
	if err != nil {
		return err
	}
	md.chatLock.Lock()
	for rows.Next() {
		var c Chat
		var isGroup, community int
		if err := rows.Scan(&c.Id, &isGroup, &c.Name, &c.Unread, &c.LastMessage, &community, &c.Parent); err == nil {
			c.IsGroup, c.IsCommunity = isGroup != 0, community != 0
			if c.Id == STATUSSUFFIX {
				c.Name = "" // older versions named it after a contact
			}
			md.chats[c.Id] = c
		}
	}
	md.chatLock.Unlock()
	rows.Close()

	rows, err = db.Query(`SELECT id, chat_id, sender_id, contact_id, contact_name, contact_short, ts,
		from_me, forwarded, text, kind, mime, file_name, unread, COALESCE(status, 0),
		COALESCE(quoted_id, ''), COALESCE(quoted_sender, ''), COALESCE(quoted_name, ''),
		COALESCE(quoted_text, ''), COALESCE(reactions, '') FROM messages ORDER BY ts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	md.messageLock.Lock()
	defer md.messageLock.Unlock()
	// ids and names repeat across thousands of messages: keep one copy each
	pool := map[string]string{}
	intern := func(s *string) {
		if v, ok := pool[*s]; ok {
			*s = v
		} else {
			pool[*s] = *s
		}
	}
	for rows.Next() {
		var m Message
		var fromMe, forwarded, unread int
		var kind string
		var reactions string
		if err := rows.Scan(&m.Id, &m.ChatId, &m.SenderId, &m.ContactId, &m.ContactName, &m.ContactShort,
			&m.Timestamp, &fromMe, &forwarded, &m.Text, &kind, &m.MimeType, &m.FileName, &unread,
			&m.Status, &m.QuotedId, &m.QuotedSender, &m.QuotedName, &m.QuotedText, &reactions); err != nil {
			continue
		}
		for _, s := range []*string{&m.ChatId, &m.SenderId, &m.ContactId, &m.ContactName, &m.ContactShort,
			&m.MimeType, &m.QuotedSender, &m.QuotedName} {
			intern(s)
		}
		m.FromMe, m.Forwarded, m.Unread = fromMe != 0, forwarded != 0, unread != 0
		m.Kind = MessageKind(kind)
		if reactions != "" {
			json.Unmarshal([]byte(reactions), &m.Reactions)
		}
		if _, dup := md.msgIndex[m.Id]; dup {
			continue
		}
		md.appendMsgLocked(m)
	}
	md.fixUnreadCountsLocked()
	return rows.Err()
}

// older versions counted a message delivered twice twice; a badge is the
// number of unread messages (a chat marked unread with none flagged keeps
// its 1)
func (md *MessageDatabase) fixUnreadCountsLocked() {
	md.chatLock.Lock()
	defer md.chatLock.Unlock()
	for id, chat := range md.chats {
		n := 0
		for _, m := range md.messages[id] {
			if m.Unread {
				n++
			}
		}
		if n > 0 && chat.Unread != n {
			chat.Unread = n
			md.chats[id] = chat
			md.markChatDirty(id)
		}
	}
}

func reactionsJSON(r map[string]string) string {
	if len(r) == 0 {
		return ""
	}
	b, _ := json.Marshal(r)
	return string(b)
}

// markChatDeleted removes a chat row on the next flush
func (md *MessageDatabase) markChatDeleted(id string) {
	if p := md.persist; p != nil {
		p.lock.Lock()
		p.deadChats[id] = struct{}{}
		delete(p.dirtyChats, id)
		p.lock.Unlock()
	}
}

func (md *MessageDatabase) markMsgDirty(id string) {
	if p := md.persist; p != nil {
		p.lock.Lock()
		p.dirtyMsgs[id] = struct{}{}
		p.lock.Unlock()
	}
}

func (md *MessageDatabase) markChatDirty(id string) {
	if p := md.persist; p != nil {
		p.lock.Lock()
		p.dirtyChats[id] = struct{}{}
		p.lock.Unlock()
	}
}

func (md *MessageDatabase) flushLoop() {
	p := md.persist
	defer close(p.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			md.flush()
		case <-p.stop:
			md.flush()
			return
		}
	}
}

// flush writes every dirty message and chat in a single transaction
func (md *MessageDatabase) flush() {
	p := md.persist
	p.lock.Lock()
	msgIds, chatIds, deadIds := p.dirtyMsgs, p.dirtyChats, p.deadChats
	if len(msgIds) == 0 && len(chatIds) == 0 && len(deadIds) == 0 {
		p.lock.Unlock()
		return
	}
	p.dirtyMsgs = make(map[string]struct{})
	p.dirtyChats = make(map[string]struct{})
	p.deadChats = make(map[string]struct{})
	p.lock.Unlock()

	msgs := make([]Message, 0, len(msgIds))
	md.messageLock.RLock()
	for id := range msgIds {
		if m, ok := md.getMsgLocked(id); ok {
			msgs = append(msgs, m)
		}
	}
	md.messageLock.RUnlock()
	chats := make([]Chat, 0, len(chatIds))
	md.chatLock.RLock()
	for id := range chatIds {
		if c, ok := md.chats[id]; ok {
			chats = append(chats, c)
		}
	}
	md.chatLock.RUnlock()

	tx, err := p.db.Begin()
	if err != nil {
		md.requeue(msgIds, chatIds, deadIds)
		return
	}
	// raw is only in memory for new messages (see Message.Proto): a NULL
	// here keeps the stored one, an empty blob (a revoked message) clears it
	msgStmt, err1 := tx.Prepare(`INSERT INTO messages (id, chat_id, sender_id, contact_id,
		contact_name, contact_short, ts, from_me, forwarded, text, kind, mime, file_name, unread, raw,
		status, quoted_id, quoted_sender, quoted_name, quoted_text, reactions)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET chat_id = excluded.chat_id, sender_id = excluded.sender_id,
		contact_id = excluded.contact_id, contact_name = excluded.contact_name,
		contact_short = excluded.contact_short, ts = excluded.ts, from_me = excluded.from_me,
		forwarded = excluded.forwarded, text = excluded.text, kind = excluded.kind, mime = excluded.mime,
		file_name = excluded.file_name, unread = excluded.unread, raw = COALESCE(excluded.raw, messages.raw),
		status = excluded.status, quoted_id = excluded.quoted_id, quoted_sender = excluded.quoted_sender,
		quoted_name = excluded.quoted_name, quoted_text = excluded.quoted_text, reactions = excluded.reactions`)
	chatStmt, err2 := tx.Prepare(`INSERT OR REPLACE INTO chats (id, is_group, name, unread, last_message, community, parent)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err1 != nil || err2 != nil {
		tx.Rollback()
		md.requeue(msgIds, chatIds, deadIds)
		return
	}
	for _, m := range msgs {
		var raw interface{}
		if m.RawData != nil {
			raw = m.RawData
		}
		msgStmt.Exec(m.Id, m.ChatId, m.SenderId, m.ContactId, m.ContactName, m.ContactShort,
			int64(m.Timestamp), b2i(m.FromMe), b2i(m.Forwarded), m.Text, string(m.Kind), m.MimeType,
			m.FileName, b2i(m.Unread), raw, int(m.Status), m.QuotedId, m.QuotedSender, m.QuotedName,
			m.QuotedText, reactionsJSON(m.Reactions))
	}
	for _, c := range chats {
		chatStmt.Exec(c.Id, b2i(c.IsGroup), c.Name, c.Unread, c.LastMessage, b2i(c.IsCommunity), c.Parent)
	}
	for id := range deadIds {
		tx.Exec(`DELETE FROM chats WHERE id = ?`, id)
	}
	if err := tx.Commit(); err != nil {
		md.requeue(msgIds, chatIds, deadIds)
		return
	}
	// saved: their raw data is on disk now, so memory can let it go (unless
	// it was replaced in the meantime)
	md.messageLock.Lock()
	for _, saved := range msgs {
		if saved.RawData == nil {
			continue
		}
		if m, ok := md.getMsgLocked(saved.Id); ok && sameBytes(m.RawData, saved.RawData) {
			m.RawData = nil
			md.setMsgLocked(m)
		}
	}
	md.messageLock.Unlock()
}

// whether a and b are the same slice (not just equal contents)
func sameBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

func (md *MessageDatabase) requeue(msgIds, chatIds, deadIds map[string]struct{}) {
	p := md.persist
	p.lock.Lock()
	for id := range deadIds {
		p.deadChats[id] = struct{}{}
	}
	for id := range msgIds {
		p.dirtyMsgs[id] = struct{}{}
	}
	for id := range chatIds {
		p.dirtyChats[id] = struct{}{}
	}
	p.lock.Unlock()
}

// Close writes pending changes and closes the file.
func (md *MessageDatabase) Close() {
	p := md.persist
	if p == nil {
		return
	}
	close(p.stop)
	<-p.done
	p.db.Close()
	if p.ro != nil {
		rawLoader = nil
		p.ro.Close()
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
