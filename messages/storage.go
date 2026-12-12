package messages

import (
	"github.com/normen/whatscli/config"
	"github.com/rivo/tview"
	"sort"
	"strings"
	"sync"
	"time"
)

// MessageDatabase stores messages and contact data.
type MessageDatabase struct {
	messages     map[string][]Message
	// where each message is: its chat and position in md.messages[chat]
	// (the messages are stored once; this used to be a full second copy)
	msgIndex map[string]msgLoc
	chats        map[string]Chat
	contacts     map[string]Contact

	contactLock sync.RWMutex
	chatLock    sync.RWMutex
	messageLock sync.RWMutex

	persist *persister

	// reactions that arrived before the message they react to
	pendingReactions map[string]map[string]string

	// chat -> time up to which you read it on another device; messages up to
	// then that arrive later (replayed on reconnect) are not unread
	readUntil map[string]uint64
}

// Init initializes the message database.
func (md *MessageDatabase) Init() {
	md.messages = make(map[string][]Message)
	md.msgIndex = make(map[string]msgLoc)
	md.chats = make(map[string]Chat)
	md.contacts = make(map[string]Contact)
	md.readUntil = make(map[string]uint64)
}

// AddMessage stores a message and updates related chat state.
func (md *MessageDatabase) AddMessage(msg Message, markUnread bool) bool {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()

	if markUnread && msg.Timestamp <= md.readUntil[msg.ChatId] {
		markUnread = false
	}
	if existing, ok := md.getMsgLocked(msg.Id); ok {
		// Keep the first version, but upgrade metadata if the newer message has richer data.
		if existing.RawData == nil && len(msg.RawData) > 0 {
			existing.RawData = msg.RawData
		}
		if existing.Kind == MessageKindUnknown && msg.Kind != MessageKindUnknown {
			existing.Kind = msg.Kind
		}
		if existing.Text == "" && msg.Text != "" {
			existing.Text = msg.Text
		}
		if existing.FileName == "" && msg.FileName != "" {
			existing.FileName = msg.FileName
		}
		if existing.MimeType == "" && msg.MimeType != "" {
			existing.MimeType = msg.MimeType
		}
		if msg.Status > existing.Status {
			existing.Status = msg.Status
		}
		if len(existing.Reactions) == 0 && len(msg.Reactions) > 0 {
			existing.Reactions = msg.Reactions
		}
		if existing.QuotedId == "" && msg.QuotedId != "" {
			existing.QuotedId, existing.QuotedSender = msg.QuotedId, msg.QuotedSender
			existing.QuotedName, existing.QuotedText = msg.QuotedName, msg.QuotedText
		}
		// a message delivered twice (reconnects, retries) only counts once
		countIt := markUnread && !existing.Unread
		existing.Unread = existing.Unread || markUnread
		md.setMsgLocked(existing)
		md.markMsgDirty(msg.Id)
		md.updateChatFromMessageLocked(existing, countIt)
		return false
	}

	msg.Unread = markUnread
	if pending, ok := md.pendingReactions[msg.Id]; ok {
		if msg.Reactions == nil {
			msg.Reactions = map[string]string{}
		}
		for who, emoji := range pending {
			msg.Reactions[who] = emoji
		}
		delete(md.pendingReactions, msg.Id)
	}
	md.appendMsgLocked(msg)
	md.markMsgDirty(msg.Id)
	md.updateChatFromMessageLocked(msg, markUnread)
	return true
}

// SetReaction records (or, with an empty emoji, removes) who's reaction to a
// message. It returns the message's chat, or "" when the message is not
// stored yet (the reaction is then applied when it arrives).
func (md *MessageDatabase) SetReaction(targetID, who, emoji string) string {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()
	msg, ok := md.getMsgLocked(targetID)
	if !ok {
		if md.pendingReactions == nil {
			md.pendingReactions = map[string]map[string]string{}
		}
		if md.pendingReactions[targetID] == nil {
			md.pendingReactions[targetID] = map[string]string{}
		}
		if emoji == "" {
			delete(md.pendingReactions[targetID], who)
		} else {
			md.pendingReactions[targetID][who] = emoji
		}
		return ""
	}
	// copy: the old map may be shared with messages handed to the UI
	r := make(map[string]string, len(msg.Reactions)+1)
	for k, v := range msg.Reactions {
		r[k] = v
	}
	if emoji == "" {
		delete(r, who)
	} else {
		r[who] = emoji
	}
	msg.Reactions = r
	md.setMsgLocked(msg)
	md.markMsgDirty(targetID)
	return msg.ChatId
}

type msgLoc struct {
	chat string
	idx  int
}

// the stored message with this id
func (md *MessageDatabase) getMsgLocked(id string) (Message, bool) {
	loc, ok := md.msgIndex[id]
	if !ok {
		return Message{}, false
	}
	msgs := md.messages[loc.chat]
	if loc.idx >= len(msgs) || msgs[loc.idx].Id != id {
		return Message{}, false
	}
	return msgs[loc.idx], true
}

// byID is getMsgLocked without the found flag (for tests)
func (md *MessageDatabase) byID(id string) Message {
	m, _ := md.getMsgLocked(id)
	return m
}

// stores a changed message in its place
func (md *MessageDatabase) setMsgLocked(msg Message) {
	if loc, ok := md.msgIndex[msg.Id]; ok {
		if msgs := md.messages[loc.chat]; loc.idx < len(msgs) && msgs[loc.idx].Id == msg.Id {
			msgs[loc.idx] = msg
		}
	}
}

// adds a new message to the end of its chat
func (md *MessageDatabase) appendMsgLocked(msg Message) {
	md.msgIndex[msg.Id] = msgLoc{chat: msg.ChatId, idx: len(md.messages[msg.ChatId])}
	md.messages[msg.ChatId] = append(md.messages[msg.ChatId], msg)
}

// re-records the positions of a chat's messages after it was reordered
func (md *MessageDatabase) indexChatLocked(chat string) {
	for i, m := range md.messages[chat] {
		md.msgIndex[m.Id] = msgLoc{chat: chat, idx: i}
	}
}

func (md *MessageDatabase) replaceMessageLocked(msg Message) {
	md.setMsgLocked(msg)
}

func (md *MessageDatabase) updateChatFromMessageLocked(msg Message, markUnread bool) {
	md.chatLock.Lock()
	defer md.chatLock.Unlock()

	chat, exists := md.chats[msg.ChatId]
	if !exists {
		chat = Chat{
			Id:      msg.ChatId,
			IsGroup: strings.Contains(msg.ChatId, GROUPSUFFIX),
		}
	}
	// only a one-to-one chat is named after its sender (not a group, the
	// status feed or a channel)
	if chat.Name == "" && personChat(msg.ChatId) {
		chat.Name = msg.ContactName
	}
	if int64(msg.Timestamp) > chat.LastMessage {
		chat.LastMessage = int64(msg.Timestamp)
	}
	if markUnread {
		chat.Unread++
	}
	md.chats[msg.ChatId] = chat
	md.markChatDirty(msg.ChatId)

	if msg.ContactId != "" {
		md.contactLock.Lock()
		if _, ok := md.contacts[msg.ContactId]; !ok {
			md.contacts[msg.ContactId] = Contact{
				Id:    msg.ContactId,
				Name:  msg.ContactName,
				Short: msg.ContactShort,
			}
		}
		md.contactLock.Unlock()
	}
}

// AddChat adds or updates a chat in the database.
func (md *MessageDatabase) AddChat(chat Chat) {
	md.chatLock.Lock()
	defer md.chatLock.Unlock()

	existing, ok := md.chats[chat.Id]
	if ok {
		if chat.Name == "" {
			chat.Name = existing.Name
		}
		if chat.LastMessage < existing.LastMessage {
			chat.LastMessage = existing.LastMessage
		}
		if chat.Unread < existing.Unread {
			chat.Unread = existing.Unread
		}
		if !chat.IsCommunity && chat.Parent == "" {
			// only the group list knows these; other sources leave them out
			chat.IsCommunity, chat.Parent = existing.IsCommunity, existing.Parent
		}
	}
	md.chats[chat.Id] = chat
	md.markChatDirty(chat.Id)
}

// UpdateChatUnread syncs unread counts from external sources such as history sync.
func (md *MessageDatabase) UpdateChatUnread(chatID string, unread int) {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()

	ids := md.lastIncomingMessageIDsLocked(chatID, unread)
	unreadSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		unreadSet[id] = struct{}{}
	}

	msgs := md.messages[chatID]
	for idx, msg := range msgs {
		_, ok := unreadSet[msg.Id]
		if msg.Unread != ok {
			md.markMsgDirty(msg.Id)
		}
		msg.Unread = ok
		msgs[idx] = msg
	}
	md.messages[chatID] = msgs

	md.chatLock.Lock()
	if chat, ok := md.chats[chatID]; ok {
		chat.Unread = len(ids)
		md.chats[chatID] = chat
		md.markChatDirty(chatID)
	}
	md.chatLock.Unlock()
}

func (md *MessageDatabase) lastIncomingMessageIDsLocked(chatID string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	msgs := md.messages[chatID]
	ids := make([]string, 0, limit)
	for idx := len(msgs) - 1; idx >= 0 && len(ids) < limit; idx-- {
		if !msgs[idx].FromMe {
			ids = append(ids, msgs[idx].Id)
		}
	}
	return ids
}

// MarkChatRead clears unread state for the given chat and returns the unread messages that were cleared.
func (md *MessageDatabase) MarkChatRead(chatID string) []Message {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()

	msgs := md.messages[chatID]
	cleared := make([]Message, 0)
	for idx, msg := range msgs {
		if msg.Unread {
			cleared = append(cleared, msg)
			msg.Unread = false
			msgs[idx] = msg
			md.markMsgDirty(msg.Id)
		}
	}
	md.messages[chatID] = msgs

	md.chatLock.Lock()
	if chat, ok := md.chats[chatID]; ok {
		chat.Unread = 0
		md.chats[chatID] = chat
		md.markChatDirty(chatID)
	}
	md.chatLock.Unlock()

	return cleared
}

// MarkChatReadUntil records that you read chatID on another device: the
// messages ids and everything up to ts (or the newest of ids, if later) are
// read; messages after that stay unread. It reports whether anything changed.
func (md *MessageDatabase) MarkChatReadUntil(chatID string, ids []string, ts uint64) bool {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()
	for _, id := range ids {
		if m, ok := md.getMsgLocked(id); ok && m.Timestamp > ts {
			ts = m.Timestamp
		}
	}
	listed := make(map[string]bool, len(ids))
	for _, id := range ids {
		listed[id] = true
	}
	return md.markReadUntilLocked(chatID, ts, listed)
}

// marks chatID's messages up to ts (and those listed) read and recounts the
// chat's unread badge; the caller holds messageLock
func (md *MessageDatabase) markReadUntilLocked(chatID string, ts uint64, listed map[string]bool) bool {
	if md.readUntil == nil {
		md.readUntil = make(map[string]uint64)
	}
	if ts > md.readUntil[chatID] {
		md.readUntil[chatID] = ts
	}
	changed := false
	left := 0
	msgs := md.messages[chatID]
	for idx, msg := range msgs {
		if !msg.Unread {
			continue
		}
		if msg.Timestamp > ts && !listed[msg.Id] {
			left++
			continue
		}
		msg.Unread = false
		msgs[idx] = msg
		md.markMsgDirty(msg.Id)
		changed = true
	}

	md.chatLock.Lock()
	if chat, ok := md.chats[chatID]; ok && chat.Unread != left {
		chat.Unread = left
		md.chats[chatID] = chat
		md.markChatDirty(chatID)
		changed = true
	}
	md.chatLock.Unlock()
	return changed
}

// HasChat reports whether a chat with this id is stored
func (md *MessageDatabase) HasChat(id string) bool {
	md.chatLock.RLock()
	defer md.chatLock.RUnlock()
	_, ok := md.chats[id]
	return ok
}

// MarkChatUnread gives a chat marked unread on another device a badge (the
// phone shows a dot with no count; here it counts as 1)
func (md *MessageDatabase) MarkChatUnread(chatID string) {
	md.chatLock.Lock()
	defer md.chatLock.Unlock()
	if chat, ok := md.chats[chatID]; ok && chat.Unread == 0 {
		chat.Unread = 1
		md.chats[chatID] = chat
		md.markChatDirty(chatID)
	}
}

// SetMessageStatus raises the delivery status of the given messages (it never
// goes back, e.g. from read to delivered) and returns the chats touched.
func (md *MessageDatabase) SetMessageStatus(ids []string, status MessageStatus) []string {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()
	chats := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		msg, ok := md.getMsgLocked(id)
		if !ok || msg.Status >= status {
			continue
		}
		msg.Status = status
		md.setMsgLocked(msg)
		md.markMsgDirty(id)
		if !seen[msg.ChatId] {
			seen[msg.ChatId] = true
			chats = append(chats, msg.ChatId)
		}
	}
	return chats
}

// MarkMessageRevoked updates a message to show that it was revoked.
func (md *MessageDatabase) MarkMessageRevoked(messageID string) bool {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()

	msg, ok := md.getMsgLocked(messageID)
	if !ok {
		return false
	}
	msg.Text = "[message revoked]"
	msg.RawData = []byte{} // cleared, also on disk
	msg.Kind = MessageKindUnknown
	md.setMsgLocked(msg)
	md.markMsgDirty(messageID)
	return true
}

// GetContact returns a cached contact.
func (md *MessageDatabase) GetContact(id string) (Contact, bool) {
	md.contactLock.RLock()
	defer md.contactLock.RUnlock()
	c, ok := md.contacts[id]
	return c, ok
}

// AddContact adds or updates a contact in the database.
func (md *MessageDatabase) AddContact(contact Contact) {
	md.contactLock.Lock()
	defer md.contactLock.Unlock()

	existing, ok := md.contacts[contact.Id]
	if ok {
		if contact.Name == "" {
			contact.Name = existing.Name
		}
		if contact.Short == "" {
			contact.Short = existing.Short
		}
	}
	md.contacts[contact.Id] = contact
}

// GetChatIds returns chats sorted by most recent message first.
func (md *MessageDatabase) GetChatIds() []Chat {
	// lock order matches the writers: messages, then chats
	md.messageLock.RLock()
	defer md.messageLock.RUnlock()
	md.chatLock.RLock()
	defer md.chatLock.RUnlock()

	// unseen statuses from the last day: who has one, and how many
	withStatus := map[string]bool{}
	var statusFrom []string
	statusNew := 0
	cutoff := uint64(time.Now().Add(-StatusLifetime).Unix())
	for _, m := range md.messages[STATUSSUFFIX] {
		if m.Unread && !m.FromMe && m.Timestamp > cutoff {
			statusNew++
			if !withStatus[m.ContactId] {
				withStatus[m.ContactId] = true
				statusFrom = append(statusFrom, contactShortName(m))
			}
		}
	}

	allChats := make([]Chat, 0, len(md.chats))
	for _, chat := range md.chats {
		chat.HasStatus = withStatus[chat.Id]
		if chat.Id == STATUSSUFFIX {
			chat.Unread, chat.StatusFrom = statusNew, statusFrom
		}
		var last *Message
		msgs := md.messages[chat.Id]
		for i := range msgs {
			if last == nil || msgs[i].Timestamp >= last.Timestamp {
				last = &msgs[i]
			}
		}
		if last != nil {
			chat.Preview, chat.PreviewFromMe = last.Text, last.FromMe
		}
		allChats = append(allChats, chat)
	}
	sort.Slice(allChats, func(i, j int) bool {
		if allChats[i].LastMessage == allChats[j].LastMessage {
			return allChats[i].Name < allChats[j].Name
		}
		return allChats[i].LastMessage > allChats[j].LastMessage
	})
	return allChats
}

// GetMessages returns all messages for the given chat, sorted by timestamp.
func (md *MessageDatabase) GetMessages(chatID string) []Message {
	md.messageLock.RLock()
	msgs := md.messages[chatID]
	out := make([]Message, len(msgs))
	copy(out, msgs)
	md.messageLock.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Timestamp == out[j].Timestamp {
			return out[i].Id < out[j].Id
		}
		return out[i].Timestamp < out[j].Timestamp
	})
	return out
}

// GetMessage returns a single message by ID.
func (md *MessageDatabase) GetMessage(id string) (Message, bool) {
	md.messageLock.RLock()
	defer md.messageLock.RUnlock()
	return md.getMsgLocked(id)
}

// GetOldestMessage returns the oldest stored message in a chat.
func (md *MessageDatabase) GetOldestMessage(chatID string) (Message, bool) {
	md.messageLock.RLock()
	defer md.messageLock.RUnlock()
	msgs := md.messages[chatID]
	if len(msgs) == 0 {
		return Message{}, false
	}
	oldest := msgs[0]
	for _, m := range msgs[1:] {
		if m.Timestamp < oldest.Timestamp || (m.Timestamp == oldest.Timestamp && m.Id < oldest.Id) {
			oldest = m
		}
	}
	return oldest, true
}

// GetMessageInfo returns a human-readable description of a message.
func (md *MessageDatabase) GetMessageInfo(id string) string {
	msg, ok := md.GetMessage(id)
	if !ok {
		return "Message not found"
	}

	name := md.GetIdName(msg.ContactId)
	short := md.GetIdShort(msg.ContactId)
	direction := "←"
	if msg.FromMe {
		direction = "→"
	}

	kind := string(msg.Kind)
	if kind == "" {
		kind = string(MessageKindUnknown)
	}

	rows := [][2]string{
		{"type", kind},
		{"from", fromLine(name, short, direction)},
		{"time", time.Unix(int64(msg.Timestamp), 0).Format("Mon 2 Jan 2006, 15:04:05")},
	}
	if msg.FileName != "" {
		rows = append(rows, [2]string{"file", msg.FileName})
	}
	if msg.MimeType != "" {
		rows = append(rows, [2]string{"mime", msg.MimeType})
	}
	if len(msg.Reactions) > 0 {
		var rs []string
		for who, emoji := range msg.Reactions {
			n := "you"
			if who != "me" {
				n = md.GetIdShort(who)
			}
			rs = append(rs, emoji+" "+n)
		}
		sort.Strings(rs)
		rows = append(rows, [2]string{"reactions", strings.Join(rs, ", ")})
	}
	rows = append(rows, [2]string{"chat", msg.ChatId})
	if msg.SenderId != "" {
		rows = append(rows, [2]string{"sender", msg.SenderId})
	}
	rows = append(rows, [2]string{"id", msg.Id})
	// "key   value" lines, keys in the accent colour and aligned
	var b strings.Builder
	b.WriteString("[" + config.Tag(config.T.Fg) + "::b]message info[::B][-]\n")
	for i, r := range rows {
		b.WriteString("[" + config.Tag(config.T.Accent) + "]" + r[0] + "[-]" + strings.Repeat(" ", 11-len(r[0])) +
			tview.Escape(r[1]))
		if i < len(rows)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func fromLine(name, short, direction string) string {
	if short == "" || short == name {
		return strings.TrimSpace(name + " " + direction)
	}
	return name + " (" + short + ") " + direction
}

// GetIdName resolves a contact or chat ID to a display name.
func (md *MessageDatabase) GetIdName(id string) string {
	if id == "" {
		return "Unknown"
	}

	md.contactLock.RLock()
	contact, ok := md.contacts[id]
	md.contactLock.RUnlock()
	if ok {
		if contact.Name != "" {
			return contact.Name
		}
		if contact.Short != "" {
			return contact.Short
		}
	}

	md.chatLock.RLock()
	chat, ok := md.chats[id]
	md.chatLock.RUnlock()
	if ok && chat.Name != "" {
		return chat.Name
	}

	return strings.TrimSuffix(strings.TrimSuffix(id, CONTACTSUFFIX), GROUPSUFFIX)
}

// GetIdShort resolves a contact or chat ID to a short display name.
func (md *MessageDatabase) GetIdShort(id string) string {
	if id == "" {
		return "Unknown"
	}

	md.contactLock.RLock()
	contact, ok := md.contacts[id]
	md.contactLock.RUnlock()
	if ok {
		if contact.Short != "" {
			return contact.Short
		}
		if contact.Name != "" {
			return contact.Name
		}
	}

	md.chatLock.RLock()
	chat, ok := md.chats[id]
	md.chatLock.RUnlock()
	if ok && chat.Name != "" {
		return chat.Name
	}

	return strings.TrimSuffix(strings.TrimSuffix(id, CONTACTSUFFIX), GROUPSUFFIX)
}

// RefreshContactNames copies the current contact names onto the chats and
// stored messages that still carry an older name (renames, new push names).
// With ids it only looks at those contacts. It returns whether anything
// changed.
func (md *MessageDatabase) RefreshContactNames(ids ...string) bool {
	md.messageLock.Lock()
	defer md.messageLock.Unlock()
	md.contactLock.RLock()
	contacts := md.contacts
	if len(ids) > 0 {
		contacts = make(map[string]Contact, len(ids))
		for _, id := range ids {
			if c, ok := md.contacts[id]; ok {
				contacts[id] = c
			}
		}
	}
	md.contactLock.RUnlock()

	changed := false
	for chatID, msgs := range md.messages {
		for idx, msg := range msgs {
			dirty := false
			// the name on a quote follows the quoted person's name too
			if q, ok := contacts[msg.QuotedSender]; ok && msg.QuotedName != "You" && msg.QuotedName != contactName(q) {
				msg.QuotedName = contactName(q)
				dirty = true
			}
			if c, ok := contacts[msg.ContactId]; ok && !msg.FromMe {
				name, short := contactName(c), contactShort(c)
				if msg.ContactName != name || msg.ContactShort != short {
					msg.ContactName, msg.ContactShort = name, short
					dirty = true
				}
			}
			if !dirty {
				continue
			}
			msgs[idx] = msg
			md.markMsgDirty(msg.Id)
			changed = true
		}
		md.messages[chatID] = msgs
	}

	md.chatLock.Lock()
	for id, c := range contacts {
		chat, ok := md.chats[id]
		bare := strings.SplitN(id, "@", 2)[0]
		if !ok || chat.IsGroup || c.Name == "" || c.Name == bare || chat.Name == c.Name {
			continue
		}
		chat.Name = c.Name
		md.chats[id] = chat
		md.markChatDirty(id)
		changed = true
	}
	md.chatLock.Unlock()
	return changed
}

// SetChatName renames a chat (a group's subject changing)
func (md *MessageDatabase) SetChatName(id, name string) bool {
	md.chatLock.Lock()
	defer md.chatLock.Unlock()
	chat, ok := md.chats[id]
	if !ok || name == "" || chat.Name == name {
		return false
	}
	chat.Name = name
	md.chats[id] = chat
	md.markChatDirty(id)
	return true
}

// SetContact stores a contact as given (unlike AddContact, which keeps old
// names when the new ones are empty)
func (md *MessageDatabase) SetContact(contact Contact) {
	md.contactLock.Lock()
	defer md.contactLock.Unlock()
	md.contacts[contact.Id] = contact
}

func contactName(c Contact) string {
	if c.Name != "" {
		return c.Name
	}
	return c.Short
}

func contactShort(c Contact) string {
	if c.Short != "" {
		return c.Short
	}
	return c.Name
}

func personChat(id string) bool {
	return strings.HasSuffix(id, CONTACTSUFFIX) || strings.HasSuffix(id, "@lid")
}

// SetChatCommunity records whether a group is a community, or which one it
// belongs to (the group list is the only source, so this overwrites)
func (md *MessageDatabase) SetChatCommunity(id string, isCommunity bool, parent string) {
	md.chatLock.Lock()
	defer md.chatLock.Unlock()
	chat, ok := md.chats[id]
	if !ok || (chat.IsCommunity == isCommunity && chat.Parent == parent) {
		return
	}
	chat.IsCommunity, chat.Parent = isCommunity, parent
	md.chats[id] = chat
	md.markChatDirty(id)
}

// statuses disappear after a day
const StatusLifetime = 24 * time.Hour

// the name to show for a message's sender: the one the chat list uses
// (from your address book), else their own push name
func contactShortName(m Message) string {
	return m.DisplayName()
}

// DisplayName is the sender's name as the chat list shows it: yours for them
// from the address book, else their own push name
func (m Message) DisplayName() string {
	if m.ContactName != "" && !strings.Contains(m.ContactName, "@") {
		return m.ContactName
	}
	if m.ContactShort != "" && !strings.Contains(m.ContactShort, "@") {
		return m.ContactShort
	}
	return m.ContactName
}
