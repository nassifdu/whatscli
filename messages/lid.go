package messages

import (
	"context"
	"sort"
	"strings"
	"sync"

	"go.mau.fi/whatsmeow/types"
)

// WhatsApp now addresses people by two ids: their phone number
// (…@s.whatsapp.net, what history sync uses) and a LID (…@lid, what most live
// messages use). Stored as they come, one person ends up with two chats. Ids
// are therefore turned into the phone-number form wherever whatsmeow knows
// the mapping, and chats already split are merged at startup.

var lidCache sync.Map // "123@lid" -> "5512…@s.whatsapp.net" ("" = unknown)

// canonical returns the phone-number JID for a LID, when known
func (sm *SessionManager) canonical(jid types.JID) types.JID {
	if jid.Server != types.HiddenUserServer {
		return jid
	}
	key := jid.ToNonAD().String()
	if v, ok := lidCache.Load(key); ok {
		if v.(string) == "" {
			return jid
		}
		pn, _ := types.ParseJID(v.(string))
		return pn
	}
	client := sm.client
	if client == nil || client.Store == nil || client.Store.LIDs == nil {
		return jid
	}
	pn, err := client.Store.LIDs.GetPNForLID(context.Background(), jid.ToNonAD())
	if err != nil || pn.IsEmpty() {
		// not cached: the mapping may still arrive later
		return jid
	}
	pn = pn.ToNonAD()
	lidCache.Store(key, pn.String())
	return pn
}

// canonicalID is canonical for a JID string ("me" and non-JIDs pass through)
func (sm *SessionManager) canonicalID(id string) string {
	if !strings.HasSuffix(id, "@"+types.HiddenUserServer) {
		return id
	}
	jid, err := types.ParseJID(id)
	if err != nil {
		return id
	}
	return sm.canonical(jid).String()
}

// mergeLIDChats moves every LID chat whose phone number is known into the
// phone-number chat
func (sm *SessionManager) mergeLIDChats() int {
	merged := 0
	for _, c := range sm.db.GetChatIds() {
		if !strings.HasSuffix(c.Id, "@"+types.HiddenUserServer) {
			continue
		}
		to := sm.canonicalID(c.Id)
		if to == c.Id {
			continue
		}
		sm.db.MergeChat(c.Id, to, sm.canonicalID)
		merged++
	}
	return merged
}

// MergeChat moves all messages of chat from into chat to and removes from.
// who maps reaction authors (and the contact id) to their canonical form.
func (md *MessageDatabase) MergeChat(from, to string, who func(string) string) {
	md.messageLock.Lock()
	moved := md.messages[from]
	delete(md.messages, from)
	for _, m := range moved {
		m.ChatId = to
		if m.ContactId == from {
			m.ContactId = to
		}
		if len(m.Reactions) > 0 {
			r := make(map[string]string, len(m.Reactions))
			for k, v := range m.Reactions {
				r[who(k)] = v
			}
			m.Reactions = r
		}
		md.messagesById[m.Id] = m
		md.messages[to] = append(md.messages[to], m)
		md.markMsgDirty(m.Id)
	}
	msgs := md.messages[to]
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Timestamp < msgs[j].Timestamp })
	md.messageLock.Unlock()

	md.chatLock.Lock()
	old, hadOld := md.chats[from]
	dst, hadDst := md.chats[to]
	if hadOld {
		if !hadDst {
			dst = old
			dst.Id = to
		} else {
			if dst.Name == "" || strings.Contains(dst.Name, "@") {
				dst.Name = old.Name
			}
			dst.Unread += old.Unread
			if old.LastMessage > dst.LastMessage {
				dst.LastMessage = old.LastMessage
			}
		}
		md.chats[to] = dst
		delete(md.chats, from)
		md.markChatDirty(to)
		md.markChatDeleted(from)
	}
	md.chatLock.Unlock()
}
