package messages

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/gen2brain/beeep"
	_ "github.com/mattn/go-sqlite3" // SQLite driver
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/qrcode"
	"github.com/rivo/tview"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

var urlPattern = regexp.MustCompile(`https?://[^\s]+`)

// SessionManager deals with the connection and receives commands from the UI.
type SessionManager struct {
	db              *MessageDatabase
	currentReceiver string
	receiverLock    sync.RWMutex
	selectGen       uint64
	uiHandler       UiMessageHandler
	busy            *busyTracker
	photos          *photoQueue
	client          *whatsmeow.Client
	container       *sqlstore.Container
	BatteryChannel  chan BatteryMsg
	StatusChannel   chan StatusMsg
	CommandChannel  chan Command
	ChatChannel     chan Chat
	ContactChannel  chan Contact
	TextChannel     chan *waProto.Message
	statusInfo      SessionStatus
	lastSent        time.Time
	started         bool
	eventHandler    *eventHandler

	storeErr         error
	historyLock      sync.Mutex
	historyRequested map[string]bool
}

// Close saves pending messages to disk; call it before exiting.
func (sm *SessionManager) Close() {
	sm.db.Close()
}

// Init initializes the SessionManager.
func (sm *SessionManager) Init(handler UiMessageHandler) {
	sm.db = &MessageDatabase{}
	sm.db.Init()
	// the UI is not up yet: keep the error and show it once the manager runs
	sm.storeErr = sm.db.OpenFile(config.GetMessagesFilePath())
	sm.historyRequested = make(map[string]bool)
	sm.uiHandler = handler
	sm.busy = newBusyTracker(handler.SetBusy)
	sm.photos = sm.newPhotoQueue()
	sm.BatteryChannel = make(chan BatteryMsg, 10)
	sm.StatusChannel = make(chan StatusMsg, 10)
	sm.CommandChannel = make(chan Command, 10)
	sm.ChatChannel = make(chan Chat, 10)
	sm.ContactChannel = make(chan Contact, 10)
	sm.TextChannel = make(chan *waProto.Message, 10)
	sm.eventHandler = &eventHandler{sm: sm}
}

// StartManager starts the receiver and message handling goroutine.
func (sm *SessionManager) StartManager() error {
	if sm.started {
		return errors.New("session manager running, send commands to control")
	}
	sm.started = true
	go sm.runManager()
	return nil
}

func (sm *SessionManager) runManager() error {
	if sm.storeErr != nil {
		sm.uiHandler.PrintError(fmt.Errorf("message history will not be saved: %v", sm.storeErr))
	}
	// show the stored chats right away, before connecting
	sm.uiHandler.SetChats(sm.db.GetChatIds())
	client, err := sm.getConnection()
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("failed to create WhatsApp connection: %v", err))
		return err
	}
	if client == nil {
		return errors.New("could not establish WhatsApp connection")
	}
	// one chat per person: fold LID chats into their phone-number chats
	if n := sm.mergeLIDChats(); n > 0 {
		sm.uiHandler.SetChats(sm.db.GetChatIds())
	}

	if err = sm.loginWithConnection(client); err != nil {
		sm.uiHandler.PrintError(err)
	}

	for sm.started {
		select {
		case command := <-sm.CommandChannel:
			func() {
				defer recoverPanic(sm, "command "+command.Name)
				sm.execCommand(command)
			}()
		case batteryMsg := <-sm.BatteryChannel:
			sm.statusInfo.BatteryLoading = batteryMsg.loading
			sm.statusInfo.BatteryPowersave = batteryMsg.powersave
			sm.statusInfo.BatteryCharge = batteryMsg.charge
			sm.uiHandler.SetStatus(sm.statusInfo)
		case statusMsg := <-sm.StatusChannel:
			prevStatus := sm.statusInfo.Connected
			if statusMsg.err == nil {
				sm.statusInfo.Connected = statusMsg.connected
			}
			if sm.client != nil {
				sm.statusInfo.Connected = sm.client.IsConnected()
			} else {
				sm.statusInfo.Connected = false
			}
			sm.uiHandler.SetStatus(sm.statusInfo)
			if prevStatus != sm.statusInfo.Connected {
				if sm.statusInfo.Connected {
					sm.uiHandler.PrintText("connected")
				} else {
					sm.uiHandler.PrintText("disconnected")
				}
			}
		}
	}

	fmt.Fprintln(sm.uiHandler.GetWriter(), "closing the receiver")
	if sm.client != nil {
		sm.client.Disconnect()
	}
	return nil
}

func (sm *SessionManager) setCurrentReceiver(id string) {
	sm.receiverLock.Lock()
	sm.currentReceiver = id
	sm.receiverLock.Unlock()
	sm.uiHandler.NewScreen(sm.getMessages(id))
	if id == STATUSSUFFIX {
		// seen, locally only: the people who posted aren't told
		sm.db.MarkChatRead(id)
		sm.uiHandler.SetChats(sm.db.GetChatIds())
	}
	if strings.HasSuffix(id, "@"+types.NewsletterServer) {
		go sm.fetchChannel(id, 50)
	}
}

// queues a status refresh; never blocks (the manager goroutine itself sends
// these while it is also the one draining the channel)
func (sm *SessionManager) sendStatus(connected bool) {
	select {
	case sm.StatusChannel <- StatusMsg{connected, nil}:
	default:
	}
}

func (sm *SessionManager) receiver() string {
	sm.receiverLock.RLock()
	defer sm.receiverLock.RUnlock()
	return sm.currentReceiver
}

// SelectChat switches the displayed chat. It never blocks the caller (the UI
// thread) and when called in quick succession only the last chat is rendered.
func (sm *SessionManager) SelectChat(id string) {
	sm.receiverLock.Lock()
	sm.currentReceiver = id
	sm.selectGen++
	gen := sm.selectGen
	sm.receiverLock.Unlock()
	go func() {
		defer recoverPanic(sm, "select")
		msgs := sm.getMessages(id)
		sm.receiverLock.RLock()
		stale := gen != sm.selectGen
		sm.receiverLock.RUnlock()
		if !stale {
			sm.uiHandler.NewScreen(msgs)
		}
		// few messages known: fetch older ones from the phone, once per
		// chat and session (the result arrives as a history sync event)
		if id != "" && len(msgs) > 0 && len(msgs) < config.Config.General.BacklogMsgQuantity {
			sm.historyLock.Lock()
			done := sm.historyRequested[id]
			sm.historyRequested[id] = true
			sm.historyLock.Unlock()
			if !done {
				sm.requestHistory(id)
			}
		}
	}()
}

// asks the phone for messages older than the oldest one stored for chatID;
// the answer comes in asynchronously as an ON_DEMAND history sync
func (sm *SessionManager) requestHistory(chatID string) error {
	client := sm.client
	if client == nil || !client.IsConnected() {
		return errors.New("not connected to WhatsApp")
	}
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return fmt.Errorf("invalid JID: %v", err)
	}
	oldest, ok := sm.db.GetOldestMessage(chatID)
	if !ok {
		return errors.New("no message in this chat yet to request history from")
	}
	senderJID := types.EmptyJID
	if oldest.SenderId != "" {
		if parsed, perr := types.ParseJID(oldest.SenderId); perr == nil {
			senderJID = parsed
		}
	}
	req := client.BuildHistorySyncRequest(&types.MessageInfo{
		MessageSource: types.MessageSource{
			Chat:     jid,
			Sender:   senderJID,
			IsFromMe: oldest.FromMe,
			IsGroup:  strings.Contains(chatID, GROUPSUFFIX),
		},
		ID:        types.MessageID(oldest.Id),
		Timestamp: time.Unix(int64(oldest.Timestamp), 0),
	}, config.Config.General.BacklogMsgQuantity)
	if _, err = client.SendPeerMessage(context.Background(), req); err != nil {
		return fmt.Errorf("failed to request message history: %v", err)
	}
	// the phone answers with a history sync, or never
	sm.busy.pulse("backlog", 20*time.Second)
	return nil
}

// logs a panic instead of taking down the whole app
func recoverPanic(sm *SessionManager, where string) {
	if rec := recover(); rec != nil {
		msg := fmt.Sprintf("%s panic in %s: %v\n%s\n", time.Now().Format(time.RFC3339), where, rec, debug.Stack())
		if f, err := os.OpenFile(config.GetCrashLogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
			f.WriteString(msg)
			f.Close()
		}
		if sm != nil && sm.uiHandler != nil {
			sm.uiHandler.PrintText(fmt.Sprintf("internal error in %s: %v (see %s)", where, rec, config.GetCrashLogPath()))
		}
	}
}

func (sm *SessionManager) getConnection() (*whatsmeow.Client, error) {
	if sm.client == nil {
		dbPath := config.GetSessionFilePath() + ".db"
		container, err := sqlstore.New(context.Background(), "sqlite3", "file:"+dbPath+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=10000&_synchronous=NORMAL", waLog.Noop)
		if err != nil {
			return nil, fmt.Errorf("failed to connect to database: %v", err)
		}
		deviceStore, err := container.GetFirstDevice(context.Background())
		if err != nil {
			return nil, fmt.Errorf("failed to get device: %v", err)
		}
		// only used when linking a new device: ask the phone for the full
		// history (like WhatsApp Desktop) instead of the last few messages
		store.DeviceProps.RequireFullSync = proto.Bool(true)
		if days := config.Config.General.HistorySyncDays; days > 0 && store.DeviceProps.HistorySyncConfig != nil {
			store.DeviceProps.HistorySyncConfig.FullSyncDaysLimit = proto.Uint32(uint32(days))
		}
		client := whatsmeow.NewClient(deviceStore, waLog.Noop)
		client.AddEventHandler(sm.eventHandler.Handle)
		sm.client = client
		sm.container = container
	}
	return sm.client, nil
}

func (sm *SessionManager) login() error {
	if old := sm.client; old != nil && old.IsConnected() {
		old.Disconnect()
	}
	sm.client = nil
	client, err := sm.getConnection()
	if err != nil {
		return fmt.Errorf("failed to create WhatsApp connection: %v", err)
	}
	return sm.loginWithConnection(client)
}

func (sm *SessionManager) loginWithConnection(client *whatsmeow.Client) error {
	sm.uiHandler.PrintText("connecting..")
	sm.busy.start("connect")
	defer sm.busy.stop("connect")
	if client.IsConnected() {
		client.Disconnect()
		sm.sendStatus(false)
		time.Sleep(500 * time.Millisecond)
	}

	if client.Store.ID == nil {
		return sm.loginWithQRCode(client)
	}

	if err := client.Connect(); err != nil {
		if errors.Is(err, whatsmeow.ErrNotConnected) || errors.Is(err, whatsmeow.ErrNotLoggedIn) {
			sm.uiHandler.PrintText("Session expired, need to scan QR code again")
			if delErr := client.Store.Delete(context.Background()); delErr != nil {
				return fmt.Errorf("failed to clear expired session: %v", delErr)
			}
			sm.client = nil
			client, err = sm.getConnection()
			if err != nil {
				return fmt.Errorf("failed to create new connection: %v", err)
			}
			return sm.loginWithQRCode(client)
		}
		return fmt.Errorf("connection failed: %v", err)
	}

	sm.uiHandler.PrintText("Session restored successfully")
	sm.sendStatus(true)
	go sm.loadRecentChats()
	return nil
}

func (sm *SessionManager) loginWithQRCode(client *whatsmeow.Client) error {
	sm.busy.stop("connect") // waiting for the scan, not loading
	sm.uiHandler.PrintText("Please scan the QR code with your phone")
	qrChan, err := client.GetQRChannel(context.Background())
	if err != nil {
		return fmt.Errorf("failed to initialize QR channel: %v", err)
	}
	if err = client.Connect(); err != nil {
		return fmt.Errorf("error connecting to WhatsApp: %v", err)
	}

	for evt := range qrChan {
		switch evt.Event {
		case "code":
			terminal := qrcode.New()
			terminal.SetOutput(tview.ANSIWriter(sm.uiHandler.GetWriter()))
			terminal.Get(evt.Code).Print()
		case "success":
			sm.uiHandler.PrintText("Successfully logged in!")
			sm.sendStatus(true)
			go sm.loadRecentChats()
			return nil
		default:
			sm.uiHandler.PrintText("QR event: " + evt.Event)
		}
	}
	return errors.New("QR code channel closed without success")
}

func (sm *SessionManager) loadRecentChats() {
	if sm.client == nil || !sm.client.IsConnected() {
		sm.uiHandler.PrintError(errors.New("not connected to WhatsApp"))
		return
	}

	contacts := sm.loadContacts()
	addedChats := 0

	{
		{
			for jid, contact := range contacts {
				if jid.Server != types.DefaultUserServer {
					continue
				}
				name := contact.FullName
				if name == "" {
					name = contact.PushName
				}
				if name == "" {
					name = jid.User
				}
				sm.db.AddChat(Chat{
					Id:      jid.String(),
					IsGroup: false,
					Name:    name,
				})
				addedChats++
			}
		}
	}

	sm.loadChannels()

	groups, err := sm.client.GetJoinedGroups(context.Background())
	if err == nil {
		for _, group := range groups {
			parent := ""
			if !group.LinkedParentJID.IsEmpty() {
				parent = group.LinkedParentJID.String()
			}
			sm.db.SetChatCommunity(group.JID.String(), group.IsParent, parent)
			sm.db.AddChat(Chat{
				Id:          group.JID.String(),
				IsGroup:     true,
				Name:        group.Name,
				IsCommunity: group.IsParent,
				Parent:      parent,
			})
			addedChats++
		}
	}

	sm.uiHandler.SetChats(sm.db.GetChatIds())
	if addedChats > 0 {
		sm.uiHandler.PrintText(fmt.Sprintf("Loaded %d chats", addedChats))
	}
}

func (sm *SessionManager) loadContacts() map[types.JID]types.ContactInfo {
	if sm.client == nil || sm.client.Store == nil || sm.client.Store.Contacts == nil {
		return nil
	}

	contacts, err := sm.client.Store.Contacts.GetAllContacts(context.Background())
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("failed to load contacts: %v", err))
		return nil
	}

	contactCount := 0
	for jid, contact := range contacts {
		name := contact.FullName
		if name == "" {
			name = contact.PushName
		}
		if name == "" {
			name = jid.User
		}
		id := jid.String()
		if jid.Server == types.HiddenUserServer {
			if pn := sm.canonical(jid); pn != jid {
				if _, dup := contacts[pn]; dup {
					continue // the phone-number entry wins
				}
				id = pn.String()
			}
		}
		sm.db.AddContact(Contact{
			Id:    id,
			Name:  name,
			Short: contact.PushName,
		})
		contactCount++
	}
	// names may have changed since the messages were stored
	if contactCount > 0 && sm.db.RefreshContactNames() {
		sm.refreshNames()
	}
	if contactCount > 0 {
		sm.uiHandler.PrintText(fmt.Sprintf("Loaded %d contacts", contactCount))
	}
	return contacts
}

func (sm *SessionManager) getChatName(jid types.JID) string {
	if sm.client != nil && sm.client.Store != nil && sm.client.Store.Contacts != nil {
		contact, err := sm.client.Store.Contacts.GetContact(context.Background(), jid)
		if err == nil && contact.Found {
			if contact.FullName != "" {
				return contact.FullName
			}
			if contact.PushName != "" {
				return contact.PushName
			}
		}
	}
	return sm.db.GetIdName(jid.String())
}

func (sm *SessionManager) disconnect() error {
	if sm.client != nil && sm.client.IsConnected() {
		sm.client.Disconnect()
		sm.sendStatus(false)
	}
	sm.busy.stop("connect") // on purpose: not loading
	return nil
}

func (sm *SessionManager) logout() error {
	if sm.client == nil {
		sm.sendStatus(false)
		sm.uiHandler.PrintText("Already logged out")
		return nil
	}

	if sm.client.Store != nil && sm.client.Store.ID != nil {
		if err := sm.client.Logout(context.Background()); err != nil && !errors.Is(err, whatsmeow.ErrNotConnected) {
			sm.uiHandler.PrintText("Warning: Couldn't fully log out: " + err.Error())
		}
	}
	sm.client = nil
	sm.container = nil
	sm.sendStatus(false)
	sm.uiHandler.PrintText("Successfully logged out")
	return nil
}

func (sm *SessionManager) execCommand(command Command) {
	switch command.Name {
	default:
		sm.uiHandler.PrintText("[" + config.Config.Colors.Negative + "]Unknown command: [-]" + command.Name)
	case "backlog":
		sm.loadBacklog()
	case "login", "connect":
		err := sm.login()
		if err != nil {
			sm.uiHandler.PrintError(fmt.Errorf("WhatsApp connection failed: %v", err))
			sm.uiHandler.PrintText("Try using /reset to completely reset the connection")
		} else {
			sm.uiHandler.PrintText("Successfully connected to WhatsApp")
		}
	case "reset":
		sm.resetSession()
	case "disconnect":
		sm.uiHandler.PrintError(sm.disconnect())
	case "logout":
		sm.uiHandler.PrintError(sm.logout())
	case "send":
		if checkParam(command.Params, 2) {
			sm.sendText(command.Params[0], strings.Join(command.Params[1:], " "))
		} else {
			sm.printCommandUsage("send", "[chat-id[] [message text[]")
		}
	case "reply":
		if checkParam(command.Params, 3) {
			sm.sendReply(command.Params[0], command.Params[1], strings.Join(command.Params[2:], " "))
		} else {
			sm.printCommandUsage("reply", "[chat-id[] [message-id[] [text[]")
		}
	case "select":
		if checkParam(command.Params, 1) {
			sm.setCurrentReceiver(command.Params[0])
		} else {
			sm.printCommandUsage("select", "[chat-id[]")
		}
	case "read":
		sm.markCurrentChatRead()
	case "info":
		if checkParam(command.Params, 1) {
			sm.uiHandler.PrintText(sm.db.GetMessageInfo(command.Params[0]))
		} else {
			sm.printCommandUsage("info", "[message-id[]")
		}
	case "download":
		sm.downloadCommand(command.Params, false, false)
	case "open":
		sm.downloadCommand(command.Params, true, false)
	case "show":
		sm.downloadCommand(command.Params, true, true)
	case "url":
		sm.openMessageURL(command.Params)
	case "upload":
		sm.sendMediaCommand(command.Params, MessageKindDocument)
	case "sendimage":
		sm.sendMediaCommand(command.Params, MessageKindImage)
	case "sendvideo":
		sm.sendMediaCommand(command.Params, MessageKindVideo)
	case "sendaudio":
		sm.sendMediaCommand(command.Params, MessageKindAudio)
	case "revoke":
		sm.revokeMessage(command.Params)
	case "react":
		sm.sendReaction(command.Params)
	case "fetchsticker":
		sm.fetchSticker(command.Params)
	case "leave":
		sm.leaveCurrentGroup()
	case "create":
		sm.createGroup(command.Params)
	case "add":
		sm.updateCurrentGroupParticipants(command.Params, whatsmeow.ParticipantChangeAdd, "add", "added new members")
	case "remove":
		sm.updateCurrentGroupParticipants(command.Params, whatsmeow.ParticipantChangeRemove, "remove", "removed members")
	case "admin":
		sm.updateCurrentGroupParticipants(command.Params, whatsmeow.ParticipantChangePromote, "admin", "promoted members")
	case "removeadmin":
		sm.updateCurrentGroupParticipants(command.Params, whatsmeow.ParticipantChangeDemote, "removeadmin", "demoted members")
	case "subject":
		sm.updateCurrentGroupSubject(command.Params)
	case "colorlist":
		out := ""
		for idx := range tcell.ColorNames {
			out += "[" + idx + "]" + idx + "[-]\n"
		}
		sm.uiHandler.PrintText(out)
	case "more":
		sm.loadBacklog()
	}
}

func (sm *SessionManager) loadBacklog() {
	if sm.receiver() == "" {
		sm.printCommandUsage("backlog", "-> only works in a chat")
		return
	}
	if sm.client == nil || !sm.client.IsConnected() {
		sm.uiHandler.PrintError(errors.New("not connected to WhatsApp"))
		return
	}

	if strings.HasSuffix(sm.receiver(), "@"+types.NewsletterServer) {
		// channels have no history sync: ask the channel for more posts
		have := len(sm.db.GetMessages(sm.receiver()))
		go sm.fetchChannel(sm.receiver(), have+config.Config.General.BacklogMsgQuantity)
		return
	}
	existingMessages := sm.db.GetMessages(sm.receiver())
	sm.uiHandler.PrintText("Retrieving message history...")

	if err := sm.requestHistory(sm.receiver()); err != nil {
		sm.uiHandler.PrintError(err)
		sm.uiHandler.NewScreen(existingMessages)
		return
	}

	deadline := time.Now().Add(5 * time.Second)
	for len(sm.db.GetMessages(sm.receiver())) == len(existingMessages) && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
	}

	if len(sm.db.GetMessages(sm.receiver())) == len(existingMessages) {
		sm.uiHandler.PrintText("Requested older messages from WhatsApp. Waiting for sync response.")
	}

	updated := sm.db.GetMessages(sm.receiver())
	if len(updated) > len(existingMessages) {
		sm.uiHandler.PrintText(fmt.Sprintf("Loaded %d additional messages", len(updated)-len(existingMessages)))
	} else {
		sm.uiHandler.PrintText("No additional messages found. WhatsApp may limit history access.")
	}
	sm.uiHandler.NewScreen(updated)
}

func (sm *SessionManager) resetSession() {
	if sm.client != nil {
		if sm.client.IsConnected() {
			sm.client.Disconnect()
		}
		if sm.client.Store != nil {
			if err := sm.client.Store.Delete(context.Background()); err != nil {
				sm.uiHandler.PrintText("Warning: Couldn't remove session: " + err.Error())
			}
		}
	}

	sm.client = nil
	sm.container = nil
	dbPath := config.GetSessionFilePath() + ".db"
	if err := os.Remove(dbPath); err != nil && !os.IsNotExist(err) {
		sm.uiHandler.PrintText("Warning: Couldn't remove database file: " + err.Error())
	}
	sm.sendStatus(false)
	sm.uiHandler.PrintText("Session reset. Use /connect to reconnect with a new QR code.")
}

func (sm *SessionManager) markCurrentChatRead() {
	if sm.receiver() == "" {
		sm.printCommandUsage("read", "-> only works in a chat")
		return
	}
	if sm.client == nil || !sm.client.IsConnected() {
		sm.uiHandler.PrintError(errors.New("not connected to WhatsApp"))
		return
	}

	chatJID, err := types.ParseJID(sm.receiver())
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("invalid JID: %v", err))
		return
	}

	unreadMessages := sm.db.MarkChatRead(sm.receiver())
	if len(unreadMessages) > 0 {
		sm.uiHandler.NewScreen(sm.getMessages(sm.receiver())) // drops the unread rule
	}
	if len(unreadMessages) == 0 {
		sm.uiHandler.SetChats(sm.db.GetChatIds())
		sm.uiHandler.PrintText("No unread messages in current chat")
		return
	}

	type senderBatch struct {
		sender    types.JID
		ids       []types.MessageID
		timestamp time.Time
	}
	batches := make(map[string]*senderBatch)
	for _, msg := range unreadMessages {
		sender := chatJID
		if strings.Contains(sm.receiver(), GROUPSUFFIX) && msg.SenderId != "" {
			sender, err = types.ParseJID(msg.SenderId)
			if err != nil {
				continue
			}
		}
		key := sender.String()
		if _, ok := batches[key]; !ok {
			batches[key] = &senderBatch{sender: sender}
		}
		batches[key].ids = append(batches[key].ids, types.MessageID(msg.Id))
		ts := time.Unix(int64(msg.Timestamp), 0)
		if ts.After(batches[key].timestamp) {
			batches[key].timestamp = ts
		}
	}

	for _, batch := range batches {
		if batch.timestamp.IsZero() {
			batch.timestamp = time.Now()
		}
		if err := sm.client.MarkRead(context.Background(), batch.ids, batch.timestamp, chatJID, batch.sender); err != nil {
			sm.uiHandler.PrintError(fmt.Errorf("failed to mark messages as read: %v", err))
		}
	}

	sm.uiHandler.SetChats(sm.db.GetChatIds())
}

func (sm *SessionManager) downloadCommand(params []string, preview, show bool) {
	if !checkParam(params, 1) {
		name := "download"
		if preview && !show {
			name = "open"
		} else if show {
			name = "show"
		}
		sm.printCommandUsage(name, "[message-id[]")
		return
	}

	msg, ok := sm.db.GetMessage(params[0])
	if !ok {
		sm.uiHandler.PrintError(errors.New("message not found"))
		return
	}
	if show && msg.Kind != MessageKindImage {
		sm.uiHandler.PrintError(errors.New("show only works for image messages"))
		return
	}

	path, err := sm.downloadMessage(msg, preview)
	if err != nil {
		sm.uiHandler.PrintError(err)
		return
	}
	if show {
		sm.uiHandler.PrintFile(path)
		return
	}
	if preview {
		// audio plays in the background instead of in whatever app owns the file type
		if msg.Kind == MessageKindAudio || strings.HasPrefix(msg.MimeType, "audio/") {
			sm.uiHandler.PlayAudio(msg, path)
		} else {
			sm.uiHandler.OpenFile(path)
		}
		return
	}
	sm.uiHandler.PrintText("[::d] -> " + path + "[::-]")
}

func (sm *SessionManager) openMessageURL(params []string) {
	if !checkParam(params, 1) {
		sm.printCommandUsage("url", "[message-id[]")
		return
	}
	msg, ok := sm.db.GetMessage(params[0])
	if !ok {
		sm.uiHandler.PrintError(errors.New("message not found"))
		return
	}
	url := urlPattern.FindString(msg.Text)
	if url == "" {
		sm.uiHandler.PrintText("No URL found in message")
		return
	}
	sm.uiHandler.OpenFile(url)
}

func (sm *SessionManager) sendMediaCommand(params []string, kind MessageKind) {
	if sm.receiver() == "" {
		sm.printCommandUsage(commandNameForKind(kind), "-> only works in a chat")
		return
	}
	if !checkParam(params, 1) {
		sm.printCommandUsage(commandNameForKind(kind), "/path/to/file")
		return
	}
	path := strings.Join(params, " ")
	sm.uiHandler.PrintError(sm.sendMedia(sm.receiver(), path, kind))
}

// react <message-id> [emoji]: reacts to a message; no emoji removes yours
func (sm *SessionManager) sendReaction(params []string) {
	if !checkParam(params, 1) {
		sm.printCommandUsage("react", "[message-id[] [emoji[]")
		return
	}
	client := sm.client
	if client == nil || !client.IsConnected() {
		sm.uiHandler.PrintError(errors.New("not connected to WhatsApp"))
		return
	}
	msg, ok := sm.db.GetMessage(params[0])
	if !ok {
		sm.uiHandler.PrintError(errors.New("message not found"))
		return
	}
	emoji := strings.TrimSpace(strings.Join(params[1:], " "))
	chat, err := types.ParseJID(msg.ChatId)
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("invalid chat JID: %v", err))
		return
	}
	var sender types.JID
	if msg.FromMe {
		if client.Store != nil && client.Store.ID != nil {
			sender = client.Store.ID.ToNonAD()
		}
	} else if msg.SenderId != "" {
		if j, perr := types.ParseJID(msg.SenderId); perr == nil {
			sender = j.ToNonAD()
		}
	} else {
		sender = chat
	}
	sm.lastSent = time.Now()
	if _, err = client.SendMessage(context.Background(), chat, client.BuildReaction(chat, sender, types.MessageID(msg.Id), emoji)); err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("failed to send reaction: %v", err))
		return
	}
	if c := sm.db.SetReaction(msg.Id, "me", emoji); c != "" && c == sm.receiver() {
		sm.uiHandler.NewScreen(sm.getMessages(c))
	}
}

// StickerPath is where a sticker message's image is kept once downloaded.
func StickerPath(id string) string {
	return filepath.Join(config.GetStickerDir(), filepath.Base(id)+".webp")
}

var stickerFailed sync.Map // ids that could not be downloaded (don't retry)

// fetchsticker <message-id>: downloads a sticker for display
func (sm *SessionManager) fetchSticker(params []string) {
	if len(params) == 0 {
		return
	}
	id := params[0]
	if _, failed := stickerFailed.Load(id); failed {
		return
	}
	path := StickerPath(id)
	if _, err := os.Stat(path); err == nil {
		return
	}
	if sm.client == nil || !sm.client.IsConnected() {
		return // tried again the next time the chat is drawn
	}
	msg, ok := sm.db.GetMessage(id)
	if !ok {
		return
	}
	media, err := downloadableFromMessage(msg)
	if err != nil {
		stickerFailed.Store(id, true)
		return
	}
	sm.busy.start("sticker:" + id)
	data, err := sm.client.Download(context.Background(), media)
	sm.busy.stop("sticker:" + id)
	if err != nil {
		stickerFailed.Store(id, true) // usually expired media
		return
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	if os.WriteFile(path, data, 0o644) == nil {
		sm.uiHandler.StickerReady(msg.ChatId)
	}
}

func (sm *SessionManager) revokeMessage(params []string) {
	if !checkParam(params, 1) {
		sm.printCommandUsage("revoke", "[message-id[]")
		return
	}
	if sm.client == nil || !sm.client.IsConnected() {
		sm.uiHandler.PrintError(errors.New("not connected to WhatsApp"))
		return
	}

	msg, ok := sm.db.GetMessage(params[0])
	if !ok {
		sm.uiHandler.PrintError(errors.New("message not found"))
		return
	}
	chatJID, err := types.ParseJID(msg.ChatId)
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("invalid chat JID: %v", err))
		return
	}
	if _, err = sm.client.RevokeMessage(context.Background(), chatJID, types.MessageID(msg.Id)); err != nil {
		sm.uiHandler.PrintError(err)
		return
	}
	sm.db.MarkMessageRevoked(msg.Id)
	if sm.receiver() == msg.ChatId {
		sm.uiHandler.NewScreen(sm.getMessages(msg.ChatId))
	}
	sm.uiHandler.PrintText("revoked: " + msg.Id)
}

func (sm *SessionManager) leaveCurrentGroup() {
	groupJID, err := sm.currentGroupJID()
	if err != nil {
		sm.uiHandler.PrintError(err)
		return
	}
	if err = sm.client.LeaveGroup(context.Background(), groupJID); err != nil {
		sm.uiHandler.PrintError(err)
		return
	}
	sm.uiHandler.PrintText("left group " + groupJID.String())
}

func (sm *SessionManager) createGroup(params []string) {
	if !checkParam(params, 1) {
		sm.printCommandUsage("create", "[user-id[] [user-id[] New Group Subject")
		sm.printCommandUsage("create", "New Group Subject")
		return
	}

	participants := make([]types.JID, 0)
	idx := 0
	for idx < len(params) && strings.Contains(params[idx], CONTACTSUFFIX) {
		participant, err := types.ParseJID(params[idx])
		if err != nil {
			sm.uiHandler.PrintError(fmt.Errorf("invalid user id %q: %v", params[idx], err))
			return
		}
		participants = append(participants, participant)
		idx++
	}

	name := strings.Join(params[idx:], " ")
	if name == "" {
		name = strings.Join(params, " ")
		participants = nil
	}

	groupInfo, err := sm.client.CreateGroup(context.Background(), whatsmeow.ReqCreateGroup{
		Name:         name,
		Participants: participants,
	})
	if err != nil {
		sm.uiHandler.PrintError(err)
		return
	}

	sm.db.AddChat(Chat{
		Id:          groupInfo.JID.String(),
		IsGroup:     true,
		Name:        groupInfo.Name,
		LastMessage: time.Now().Unix(),
	})
	sm.uiHandler.SetChats(sm.db.GetChatIds())
	sm.uiHandler.PrintText("created new group " + groupInfo.JID.String())
}

func (sm *SessionManager) updateCurrentGroupParticipants(params []string, action whatsmeow.ParticipantChange, command, success string) {
	groupJID, err := sm.currentGroupJID()
	if err != nil {
		sm.uiHandler.PrintError(err)
		return
	}
	if !checkParam(params, 1) {
		sm.printCommandUsage(command, "[user-id[]")
		return
	}

	participants := make([]types.JID, 0, len(params))
	for _, raw := range params {
		jid, err := types.ParseJID(raw)
		if err != nil {
			sm.uiHandler.PrintError(fmt.Errorf("invalid user id %q: %v", raw, err))
			return
		}
		participants = append(participants, jid)
	}

	if _, err = sm.client.UpdateGroupParticipants(context.Background(), groupJID, participants, action); err != nil {
		sm.uiHandler.PrintError(err)
		return
	}
	sm.uiHandler.PrintText(success + " for " + groupJID.String())
}

func (sm *SessionManager) updateCurrentGroupSubject(params []string) {
	groupJID, err := sm.currentGroupJID()
	if err != nil {
		sm.uiHandler.PrintError(err)
		return
	}
	if !checkParam(params, 1) {
		sm.printCommandUsage("subject", "new-subject -> in group chat")
		return
	}

	name := strings.Join(params, " ")
	if err = sm.client.SetGroupName(context.Background(), groupJID, name); err != nil {
		sm.uiHandler.PrintError(err)
		return
	}

	sm.db.AddChat(Chat{
		Id:      groupJID.String(),
		IsGroup: true,
		Name:    name,
	})
	sm.uiHandler.SetChats(sm.db.GetChatIds())
	sm.uiHandler.PrintText("updated subject for " + groupJID.String())
}

func (sm *SessionManager) currentGroupJID() (types.JID, error) {
	if sm.receiver() == "" || !strings.Contains(sm.receiver(), GROUPSUFFIX) {
		return types.JID{}, errors.New("not a group")
	}
	return types.ParseJID(sm.receiver())
}

func (sm *SessionManager) printCommandUsage(command, usage string) {
	sm.uiHandler.PrintText("[" + config.Config.Colors.Negative + "]Usage:[-] " + command + " " + usage)
}

func checkParam(arr []string, length int) bool {
	return arr != nil && len(arr) >= length
}

func (sm *SessionManager) getMessages(wid string) []Message {
	return sm.db.GetMessages(wid)
}

func (sm *SessionManager) sendText(wid, text string) {
	if sm.client == nil || !sm.client.IsConnected() {
		sm.uiHandler.PrintError(errors.New("not connected to WhatsApp"))
		return
	}

	if wid == STATUSSUFFIX {
		sm.uiHandler.PrintError(errors.New("select a status and press r to reply to it (posting statuses isn't supported)"))
		return
	}
	receiver, err := types.ParseJID(wid)
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("invalid JID: %v", err))
		return
	}

	raw := &waProto.Message{Conversation: proto.String(text)}
	sm.lastSent = time.Now()
	resp, err := sm.client.SendMessage(context.Background(), receiver, raw)
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("failed to send message: %v", err))
		return
	}

	newMsg := sm.outgoingMessageFromSendResponse(resp, wid, raw, MessageKindText, text, "", "")
	sm.db.AddMessage(newMsg, false)
	if sm.receiver() == wid {
		sm.uiHandler.NewMessage(newMsg)
	}
	sm.uiHandler.SetChats(sm.db.GetChatIds())
}

// sends text as a reply quoting quotedID
func (sm *SessionManager) sendReply(chatID, quotedID, text string) {
	client := sm.client
	if client == nil || !client.IsConnected() {
		sm.uiHandler.PrintError(errors.New("not connected to WhatsApp"))
		return
	}
	quoted, ok := sm.db.GetMessage(quotedID)
	if !ok {
		sm.uiHandler.PrintError(errors.New("the message you are replying to is not stored"))
		return
	}
	// a reply to a status goes to the poster's own chat
	fromStatus := quoted.ChatId == STATUSSUFFIX
	if fromStatus {
		if quoted.FromMe || quoted.ContactId == "" {
			sm.uiHandler.PrintError(errors.New("you can only reply to other people's statuses"))
			return
		}
		chatID = quoted.ContactId
	}
	receiver, err := types.ParseJID(chatID)
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("invalid JID: %v", err))
		return
	}
	participant := chatID
	if quoted.FromMe {
		if client.Store != nil && client.Store.ID != nil {
			participant = client.Store.ID.ToNonAD().String()
		}
	} else if quoted.SenderId != "" {
		if j, perr := types.ParseJID(quoted.SenderId); perr == nil {
			participant = j.ToNonAD().String()
		}
	}
	raw := &waProto.Message{ExtendedTextMessage: &waProto.ExtendedTextMessage{
		Text: proto.String(text),
		ContextInfo: &waProto.ContextInfo{
			StanzaID:      proto.String(quotedID),
			Participant:   proto.String(participant),
			QuotedMessage: quoted.Proto(),
		},
	}}
	if fromStatus {
		raw.ExtendedTextMessage.ContextInfo.RemoteJID = proto.String(STATUSSUFFIX)
	}
	sm.lastSent = time.Now()
	resp, err := client.SendMessage(context.Background(), receiver, raw)
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("failed to send reply: %v", err))
		return
	}
	newMsg := sm.outgoingMessageFromSendResponse(resp, chatID, raw, MessageKindText, text, "", "")
	newMsg.QuotedId, newMsg.QuotedSender, newMsg.QuotedText = quotedID, participant, quoted.Text
	newMsg.QuotedName = "You"
	if !quoted.FromMe {
		newMsg.QuotedName = quoted.DisplayName()
	}
	if fromStatus {
		newMsg.QuotedName = "status"
	}
	sm.db.AddMessage(newMsg, false)
	if sm.receiver() == chatID {
		sm.uiHandler.NewMessage(newMsg)
	} else if fromStatus {
		sm.uiHandler.PrintText("replied in " + sm.db.GetIdName(chatID) + "'s chat")
	}
	sm.uiHandler.SetChats(sm.db.GetChatIds())
}

func (sm *SessionManager) sendMedia(chatID, path string, kind MessageKind) error {
	if sm.client == nil || !sm.client.IsConnected() {
		return errors.New("not connected to WhatsApp")
	}

	data, mimeType, fileName, err := readUploadFile(path)
	if err != nil {
		return err
	}

	receiver, err := types.ParseJID(chatID)
	if err != nil {
		return fmt.Errorf("invalid JID: %v", err)
	}

	uploadResp, err := sm.client.Upload(context.Background(), data, uploadMediaType(kind))
	if err != nil {
		return fmt.Errorf("failed to upload file: %v", err)
	}

	fileLength := uploadResp.FileLength
	raw := &waProto.Message{}
	switch kind {
	case MessageKindImage:
		raw.ImageMessage = &waProto.ImageMessage{
			Mimetype:      proto.String(mimeType),
			URL:           &uploadResp.URL,
			DirectPath:    &uploadResp.DirectPath,
			MediaKey:      uploadResp.MediaKey,
			FileEncSHA256: uploadResp.FileEncSHA256,
			FileSHA256:    uploadResp.FileSHA256,
			FileLength:    &fileLength,
		}
	case MessageKindVideo:
		raw.VideoMessage = &waProto.VideoMessage{
			Mimetype:      proto.String(mimeType),
			URL:           &uploadResp.URL,
			DirectPath:    &uploadResp.DirectPath,
			MediaKey:      uploadResp.MediaKey,
			FileEncSHA256: uploadResp.FileEncSHA256,
			FileSHA256:    uploadResp.FileSHA256,
			FileLength:    &fileLength,
		}
	case MessageKindAudio:
		raw.AudioMessage = &waProto.AudioMessage{
			Mimetype:      proto.String(mimeType),
			URL:           &uploadResp.URL,
			DirectPath:    &uploadResp.DirectPath,
			MediaKey:      uploadResp.MediaKey,
			FileEncSHA256: uploadResp.FileEncSHA256,
			FileSHA256:    uploadResp.FileSHA256,
			FileLength:    &fileLength,
			PTT:           proto.Bool(false),
		}
	case MessageKindDocument:
		raw.DocumentMessage = &waProto.DocumentMessage{
			Mimetype:      proto.String(mimeType),
			Title:         proto.String(fileName),
			FileName:      proto.String(fileName),
			URL:           &uploadResp.URL,
			DirectPath:    &uploadResp.DirectPath,
			MediaKey:      uploadResp.MediaKey,
			FileEncSHA256: uploadResp.FileEncSHA256,
			FileSHA256:    uploadResp.FileSHA256,
			FileLength:    &fileLength,
		}
	default:
		return errors.New("unsupported media type")
	}

	sm.lastSent = time.Now()
	resp, err := sm.client.SendMessage(context.Background(), receiver, raw)
	if err != nil {
		return fmt.Errorf("failed to send media message: %v", err)
	}

	text := mediaDisplayText(kind, fileName, "")
	newMsg := sm.outgoingMessageFromSendResponse(resp, chatID, raw, kind, text, mimeType, fileName)
	sm.db.AddMessage(newMsg, false)
	if sm.receiver() == chatID {
		sm.uiHandler.NewMessage(newMsg)
	}
	sm.uiHandler.SetChats(sm.db.GetChatIds())
	return nil
}

func (sm *SessionManager) outgoingMessageFromSendResponse(resp whatsmeow.SendResponse, chatID string, raw *waProto.Message, kind MessageKind, text, mimeType, fileName string) Message {
	selfID := ""
	if sm.client != nil && sm.client.Store != nil && sm.client.Store.ID != nil {
		selfID = sm.client.Store.ID.String()
	}

	contactID := chatID
	if strings.Contains(chatID, GROUPSUFFIX) {
		contactID = selfID
	}

	return Message{
		Id:           string(resp.ID),
		ChatId:       chatID,
		SenderId:     selfID,
		ContactId:    contactID,
		ContactName:  sm.db.GetIdName(contactID),
		ContactShort: sm.db.GetIdShort(contactID),
		Timestamp:    uint64(resp.Timestamp.Unix()),
		FromMe:       true,
		Text:         text,
		Kind:         kind,
		MimeType:     mimeType,
		FileName:     fileName,
		RawData:      PackProto(raw),
		Status:       StatusSent,
	}
}

func notify(title, message string) error {
	if !config.Config.General.EnableNotifications {
		return nil
	} else if config.Config.General.UseTerminalBell {
		_, err := fmt.Printf("\a")
		return err
	}
	return beeep.Notify(title, message, "")
}

type eventHandler struct {
	sm *SessionManager
}

// debugLog appends a line to $WHATSCLI_DEBUG (if set)
func debugLog(format string, args ...interface{}) {
	path := os.Getenv("WHATSCLI_DEBUG")
	if path == "" {
		return
	}
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
		fmt.Fprintf(f, time.Now().Format("15:04:05.000")+" "+format+"\n", args...)
		f.Close()
	}
}

func (eh *eventHandler) Handle(evt interface{}) {
	defer recoverPanic(eh.sm, "event handler")
	if hs, ok := evt.(*events.HistorySync); ok && hs.Data != nil {
		total := 0
		per := []int{}
		for _, c := range hs.Data.GetConversations() {
			total += len(c.GetMessages())
			per = append(per, len(c.GetMessages()))
		}
		if len(per) > 15 {
			per = per[:15]
		}
		withCount, unread := 0, 0
		for _, c := range hs.Data.GetConversations() {
			if c.UnreadCount != nil {
				withCount++
			}
			if c.GetUnreadCount() > 0 || c.GetMarkedAsUnread() {
				unread++
			}
		}
		debugLog("HistorySync type=%v chunk=%d progress=%d convs=%d msgs=%d unreadCountSet=%d unread=%d perConv=%v", hs.Data.GetSyncType(), hs.Data.GetChunkOrder(), hs.Data.GetProgress(), len(hs.Data.GetConversations()), total, withCount, unread, per)
	} else {
		debugLog("event %T", evt)
	}
	switch v := evt.(type) {
	case *events.Message:
		eh.handleLiveMessage(v)
	case *events.HistorySync:
		eh.handleHistorySync(v)
	case *events.Receipt:
		debugLog("receipt type=%q fromMe=%v chat=%s canonical=%s sender=%s msgSender=%s ids=%d t=%s",
			v.Type, v.IsFromMe, v.Chat, eh.sm.canonical(v.Chat), v.Sender, v.MessageSender, len(v.MessageIDs), v.Timestamp.Format(time.RFC3339))
		eh.handleReceipt(v)
	case *events.Contact:
		eh.contactChanged(v.JID)
	case *events.PushName:
		eh.contactChanged(v.JID)
	case *events.BusinessName:
		eh.contactChanged(v.JID)
	case *events.GroupInfo:
		if v.Name != nil && eh.sm.db.SetChatName(v.JID.String(), v.Name.Name) {
			eh.sm.refreshNames()
		}
	case *events.MarkChatAsRead:
		// read (or marked unread) on another device
		chat := eh.sm.canonical(v.JID).String()
		debugLog("mark-chat-as-read jid=%s canonical=%s read=%v fullSync=%v", v.JID, chat, v.Action.GetRead(), v.FromFullSync)
		if v.Action.GetRead() {
			eh.sm.db.MarkChatRead(chat)
		} else {
			eh.sm.db.MarkChatUnread(chat)
		}
		eh.sm.uiHandler.SetChats(eh.sm.db.GetChatIds())
		if chat == eh.sm.receiver() {
			eh.sm.uiHandler.NewScreen(eh.sm.getMessages(chat))
		}
	case *events.OfflineSyncPreview:
		// the missed messages follow; OfflineSyncCompleted ends it
		eh.sm.busy.pulse("offline", 2*time.Minute)
		debugLog("offline sync preview: total=%d messages=%d receipts=%d notifications=%d", v.Total, v.Messages, v.Receipts, v.Notifications)
	case *events.OfflineSyncCompleted:
		eh.sm.busy.stop("offline")
	case *events.Connected:
		eh.sm.busy.stop("connect")
		eh.sm.sendStatus(true)
	case *events.Disconnected:
		eh.sm.busy.start("connect") // whatsmeow reconnects by itself
		eh.sm.sendStatus(false)
	case *events.LoggedOut:
		eh.sm.busy.stop("connect")
		eh.sm.sendStatus(false)
		eh.sm.uiHandler.PrintText("Logged out: " + fmt.Sprintf("%v", v.Reason))
	}
}

func (eh *eventHandler) handleLiveMessage(evt *events.Message) {
	msg, action, ok := eh.normalizeEventMessage(evt)
	if !ok {
		return
	}

	switch action {
	case "revoke":
		if eh.sm.db.MarkMessageRevoked(msg.Id) && eh.sm.receiver() == msg.ChatId {
			eh.sm.uiHandler.NewScreen(eh.sm.getMessages(msg.ChatId))
		}
		eh.sm.uiHandler.SetChats(eh.sm.db.GetChatIds())
		return
	case "reaction":
		chat := eh.sm.db.SetReaction(msg.Id, msg.SenderId, msg.Text)
		if chat != "" && chat == eh.sm.receiver() {
			eh.sm.uiHandler.NewScreen(eh.sm.getMessages(chat))
		}
		return
	case "ignore":
		return
	}

	// statuses stay new while the feed is open; opening it again marks them seen
	markUnread := !msg.FromMe && (msg.ChatId != eh.sm.receiver() || msg.ChatId == STATUSSUFFIX)
	isNew := eh.sm.db.AddMessage(msg, markUnread)
	if msg.ChatId == eh.sm.receiver() {
		if isNew {
			eh.sm.uiHandler.NewMessage(msg)
		} else {
			eh.sm.uiHandler.NewScreen(eh.sm.getMessages(msg.ChatId))
		}
	} else if markUnread && msg.ChatId != STATUSSUFFIX && msg.Timestamp > uint64(time.Now().Unix()-30) {
		if err := notify(msg.DisplayName(), msg.Text); err != nil {
			eh.sm.uiHandler.PrintError(err)
		}
	}
	eh.sm.uiHandler.SetChats(eh.sm.db.GetChatIds())
}

// receipts move your messages to delivered / read. A read or played receipt
// from yourself means you read the chat on another device (your phone):
// "read" when your read receipts are on, "read-self" when they are off
func (eh *eventHandler) handleReceipt(evt *events.Receipt) {
	var status MessageStatus
	switch evt.Type {
	case types.ReceiptTypeDelivered:
		status = StatusDelivered
	case types.ReceiptTypeRead, types.ReceiptTypePlayed:
		if evt.IsFromMe {
			eh.readElsewhere(evt)
			return
		}
		status = StatusRead
		if evt.Type == types.ReceiptTypePlayed {
			status = StatusPlayed
		}
	case types.ReceiptTypeReadSelf, types.ReceiptTypePlayedSelf:
		eh.readElsewhere(evt)
		return
	default:
		return
	}
	ids := make([]string, len(evt.MessageIDs))
	for i, id := range evt.MessageIDs {
		ids[i] = string(id)
	}
	current := eh.sm.receiver()
	for _, chat := range eh.sm.db.SetMessageStatus(ids, status) {
		if chat == current {
			eh.sm.uiHandler.NewScreen(eh.sm.getMessages(chat))
		}
	}
}

// you read a chat on another device: its messages up to then are read
func (eh *eventHandler) readElsewhere(evt *events.Receipt) {
	chat := eh.sm.canonical(evt.Chat).String()
	debugLog("read elsewhere: chat=%s type=%s ids=%d t=%s", chat, evt.Type, len(evt.MessageIDs), evt.Timestamp.Format(time.RFC3339))
	if chat == STATUSSUFFIX {
		eh.sm.db.MarkChatRead(chat)
	} else {
		ids := make([]string, len(evt.MessageIDs))
		for i, id := range evt.MessageIDs {
			ids[i] = string(id)
		}
		if !eh.sm.db.MarkChatReadUntil(chat, ids, uint64(evt.Timestamp.Unix())) {
			debugLog("read elsewhere: nothing to clear in %s (known chat: %v)", chat, eh.sm.db.HasChat(chat))
			return
		}
	}
	eh.sm.uiHandler.SetChats(eh.sm.db.GetChatIds())
	if chat == eh.sm.receiver() {
		eh.sm.uiHandler.NewScreen(eh.sm.getMessages(chat))
	}
}

func (eh *eventHandler) handleHistorySync(evt *events.HistorySync) {
	// chunks come in bursts with no end marker: busy until they stop coming
	eh.sm.busy.pulse("history", 8*time.Second)
	eh.sm.busy.stop("backlog")
	if evt == nil || evt.Data == nil {
		return
	}

	for _, conv := range evt.Data.GetConversations() {
		chatID := conv.GetID()
		if chatID == "" {
			chatID = conv.GetNewJID()
		}
		if chatID == "" {
			continue
		}

		chatJID, err := types.ParseJID(chatID)
		if err != nil {
			continue
		}
		chatID = eh.sm.canonical(chatJID).String() // chatJID stays as sent, for parsing

		chatName := conv.GetName()
		if chatName == "" {
			chatName = conv.GetDisplayName()
		}
		if chatName == "" {
			chatName = eh.sm.getChatName(chatJID)
		}

		lastMessage := int64(conv.GetLastMsgTimestamp())
		if lastMessage == 0 {
			lastMessage = int64(conv.GetConversationTimestamp())
		}
		eh.sm.db.AddChat(Chat{
			Id:          chatID,
			IsGroup:     chatJID.Server == types.GroupServer,
			Name:        chatName,
			Unread:      int(conv.GetUnreadCount()),
			LastMessage: lastMessage,
		})

		for _, histMsg := range conv.GetMessages() {
			webMsg := histMsg.GetMessage()
			if webMsg == nil {
				continue
			}
			parsed, err := eh.sm.client.ParseWebMessage(chatJID, webMsg)
			if err != nil {
				continue
			}
			msg, action, ok := eh.normalizeEventMessage(parsed)
			if ok && action == "reaction" {
				eh.sm.db.SetReaction(msg.Id, msg.SenderId, msg.Text)
				continue
			}
			if !ok || action != "" {
				continue
			}
			// reactions to this message, as the phone knows them
			for _, r := range webMsg.GetReactions() {
				if r.GetText() == "" || r.GetKey() == nil {
					continue
				}
				who := "me"
				if !r.GetKey().GetFromMe() {
					who = r.GetKey().GetParticipant()
					if who == "" {
						who = r.GetKey().GetRemoteJID()
					}
					if j, err := types.ParseJID(who); err == nil {
						who = eh.sm.canonical(j.ToNonAD()).String()
					}
				}
				if msg.Reactions == nil {
					msg.Reactions = map[string]string{}
				}
				msg.Reactions[who] = r.GetText()
			}
			if st := MessageStatus(webMsg.GetStatus()); msg.FromMe && st >= StatusSent {
				msg.Status = st
			}
			eh.sm.db.AddMessage(msg, false)
		}
		eh.sm.db.UpdateChatUnread(chatID, int(conv.GetUnreadCount()))
	}

	eh.sm.uiHandler.SetChats(eh.sm.db.GetChatIds())
	if eh.sm.receiver() != "" {
		eh.sm.uiHandler.NewScreen(eh.sm.getMessages(eh.sm.receiver()))
	}
}

func (eh *eventHandler) normalizeEventMessage(evt *events.Message) (Message, string, bool) {
	if evt == nil || evt.Message == nil {
		return Message{}, "ignore", false
	}

	if protocol := evt.Message.GetProtocolMessage(); protocol != nil {
		if protocol.GetType() == waProto.ProtocolMessage_REVOKE && protocol.GetKey() != nil {
			return Message{
				Id:     protocol.GetKey().GetID(),
				ChatId: eh.sm.canonical(evt.Info.Chat).String(),
			}, "revoke", true
		}
		return Message{}, "ignore", false
	}
	if r := evt.Message.GetReactionMessage(); r != nil && r.GetKey() != nil {
		who := "me"
		if !evt.Info.IsFromMe {
			who = eh.sm.canonical(evt.Info.Sender.ToNonAD()).String()
		}
		return Message{
			Id:       r.GetKey().GetID(), // the message reacted to
			ChatId:   eh.sm.canonical(evt.Info.Chat).String(),
			Text:     r.GetText(), // empty: reaction removed
			SenderId: who,
		}, "reaction", true
	}

	msg, ok := eh.messageFromInfo(evt.Info, evt.Message)
	return msg, "", ok
}

func (eh *eventHandler) messageFromInfo(info types.MessageInfo, raw *waProto.Message) (Message, bool) {
	msg, ok := eh.messageFromInfoBase(info, raw)
	if !ok {
		return msg, ok
	}
	if ctx := contextInfoOf(raw); ctx != nil && ctx.GetStanzaID() != "" {
		msg.QuotedId = ctx.GetStanzaID()
		msg.QuotedSender = eh.sm.canonicalID(ctx.GetParticipant())
		msg.QuotedText = quotedText(ctx.GetQuotedMessage())
		msg.QuotedName = eh.sm.displayName(ctx.GetParticipant())
	}
	return msg, true
}

// the ContextInfo (reply, forward info) of whichever message type this is
func contextInfoOf(raw *waProto.Message) *waProto.ContextInfo {
	switch {
	case raw.GetExtendedTextMessage() != nil:
		return raw.GetExtendedTextMessage().GetContextInfo()
	case raw.GetImageMessage() != nil:
		return raw.GetImageMessage().GetContextInfo()
	case raw.GetVideoMessage() != nil:
		return raw.GetVideoMessage().GetContextInfo()
	case raw.GetAudioMessage() != nil:
		return raw.GetAudioMessage().GetContextInfo()
	case raw.GetDocumentMessage() != nil:
		return raw.GetDocumentMessage().GetContextInfo()
	case raw.GetStickerMessage() != nil:
		return raw.GetStickerMessage().GetContextInfo()
	}
	return nil
}

// short text for a quoted message
func quotedText(q *waProto.Message) string {
	switch {
	case q == nil:
		return ""
	case q.GetConversation() != "":
		return q.GetConversation()
	case q.GetExtendedTextMessage() != nil:
		return q.GetExtendedTextMessage().GetText()
	case q.GetImageMessage() != nil:
		return mediaDisplayText(MessageKindImage, "", q.GetImageMessage().GetCaption())
	case q.GetVideoMessage() != nil:
		return mediaDisplayText(MessageKindVideo, "", q.GetVideoMessage().GetCaption())
	case q.GetAudioMessage() != nil:
		return mediaDisplayText(MessageKindAudio, "", "")
	case q.GetDocumentMessage() != nil:
		return mediaDisplayText(MessageKindDocument, q.GetDocumentMessage().GetFileName(), "")
	case q.GetStickerMessage() != nil:
		return mediaDisplayText(MessageKindSticker, "", "")
	}
	return ""
}

// "You" for your own account, else the contact's name as the chat list shows it
func (sm *SessionManager) displayName(jidStr string) string {
	if jidStr == "" {
		return ""
	}
	jid, err := types.ParseJID(jidStr)
	if err != nil {
		return jidStr
	}
	if c := sm.client; c != nil && c.Store != nil {
		if (c.Store.ID != nil && c.Store.ID.User == jid.User) || (!c.Store.LID.IsEmpty() && c.Store.LID.User == jid.User) {
			return "You"
		}
	}
	return sm.eventHandler.getContactName(jid)
}

func (eh *eventHandler) messageFromInfoBase(info types.MessageInfo, raw *waProto.Message) (Message, bool) {
	if raw == nil {
		return Message{}, false
	}

	chatID := eh.sm.canonical(info.Chat).String()
	if info.Chat.IsEmpty() || chatID == "" {
		return Message{}, false
	}

	contactID, contactName, contactShort := eh.contactForMessage(info)
	msg := Message{
		Id:           string(info.ID),
		ChatId:       chatID,
		SenderId:     eh.sm.canonical(info.Sender).String(),
		ContactId:    contactID,
		ContactName:  contactName,
		ContactShort: contactShort,
		Timestamp:    uint64(info.Timestamp.Unix()),
		FromMe:       info.IsFromMe,
		RawData:      PackProto(raw),
	}

	switch {
	case raw.GetConversation() != "":
		msg.Kind = MessageKindText
		msg.Text = raw.GetConversation()
		return msg, true
	case raw.GetExtendedTextMessage() != nil:
		ext := raw.GetExtendedTextMessage()
		msg.Kind = MessageKindText
		msg.Text = ext.GetText()
		msg.Forwarded = ext.GetContextInfo().GetIsForwarded()
		return msg, true
	case raw.GetImageMessage() != nil:
		image := raw.GetImageMessage()
		msg.Kind = MessageKindImage
		msg.MimeType = image.GetMimetype()
		msg.Text = mediaDisplayText(MessageKindImage, "", image.GetCaption())
		msg.Forwarded = image.GetContextInfo().GetIsForwarded()
		return msg, true
	case raw.GetVideoMessage() != nil:
		video := raw.GetVideoMessage()
		msg.Kind = MessageKindVideo
		msg.MimeType = video.GetMimetype()
		msg.Text = mediaDisplayText(MessageKindVideo, "", video.GetCaption())
		msg.Forwarded = video.GetContextInfo().GetIsForwarded()
		return msg, true
	case raw.GetAudioMessage() != nil:
		audio := raw.GetAudioMessage()
		msg.Kind = MessageKindAudio
		msg.MimeType = audio.GetMimetype()
		msg.Text = mediaDisplayText(MessageKindAudio, "", "")
		msg.Forwarded = audio.GetContextInfo().GetIsForwarded()
		return msg, true
	case raw.GetStickerMessage() != nil:
		st := raw.GetStickerMessage()
		msg.Kind = MessageKindSticker
		msg.MimeType = st.GetMimetype()
		msg.Text = mediaDisplayText(MessageKindSticker, "", "")
		msg.Forwarded = st.GetContextInfo().GetIsForwarded()
		return msg, true
	case raw.GetDocumentMessage() != nil:
		doc := raw.GetDocumentMessage()
		msg.Kind = MessageKindDocument
		msg.MimeType = doc.GetMimetype()
		msg.FileName = doc.GetFileName()
		msg.Text = mediaDisplayText(MessageKindDocument, doc.GetFileName(), doc.GetCaption())
		msg.Forwarded = doc.GetContextInfo().GetIsForwarded()
		return msg, true
	default:
		return Message{}, false
	}
}

func (eh *eventHandler) contactForMessage(info types.MessageInfo) (string, string, string) {
	if info.IsGroup {
		sender := eh.sm.canonical(info.Sender)
		return sender.String(), eh.getContactName(sender), eh.getContactShort(sender)
	}
	chat := eh.sm.canonical(info.Chat)
	id := chat.String()
	return id, eh.getContactName(chat), eh.getContactShort(chat)
}

// resolves (and caches) a contact; the SQL store is only hit once per jid,
// not once per message
func (eh *eventHandler) cachedContact(jid types.JID) Contact {
	id := jid.String()
	if c, ok := eh.sm.db.GetContact(id); ok {
		return c
	}
	c := Contact{Id: id}
	if eh.sm.client != nil && eh.sm.client.Store != nil && eh.sm.client.Store.Contacts != nil {
		info, err := eh.sm.client.Store.Contacts.GetContact(context.Background(), jid)
		if err == nil && info.Found {
			c.Short = info.PushName
			c.Name = info.FullName
			if c.Name == "" {
				c.Name = info.PushName
			}
		}
	}
	if c.Name == "" {
		c.Name = strings.TrimSuffix(strings.TrimSuffix(id, CONTACTSUFFIX), GROUPSUFFIX)
	}
	eh.sm.db.AddContact(c)
	return c
}

func (eh *eventHandler) getContactName(jid types.JID) string {
	return eh.cachedContact(jid).Name
}

func (eh *eventHandler) getContactShort(jid types.JID) string {
	c := eh.cachedContact(jid)
	if c.Short != "" {
		return c.Short
	}
	return c.Name
}

func (sm *SessionManager) downloadMessage(msg Message, preview bool) (string, error) {
	downloadable, err := downloadableFromMessage(msg)
	if err != nil {
		return "", err
	}

	baseDir := config.Config.General.DownloadPath
	if preview {
		baseDir = config.Config.General.PreviewPath
	}
	if err = os.MkdirAll(baseDir, 0o755); err != nil {
		return "", err
	}

	fileName := downloadFileName(msg)
	fullPath := filepath.Join(baseDir, fileName)
	if _, err = os.Stat(fullPath); err == nil {
		return fullPath, nil // already downloaded: works offline too
	}
	if sm.client == nil || !sm.client.IsConnected() {
		return "", errors.New("not connected to WhatsApp")
	}

	sm.busy.start("download:" + msg.Id)
	data, err := sm.client.Download(context.Background(), downloadable)
	sm.busy.stop("download:" + msg.Id)
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(fullPath, data, 0o644); err != nil {
		return "", err
	}
	return fullPath, nil
}

func downloadableFromMessage(msg Message) (whatsmeow.DownloadableMessage, error) {
	raw := msg.Proto()
	if raw == nil {
		return nil, errors.New("This is not a downloadable message")
	}
	switch msg.Kind {
	case MessageKindImage:
		if media := raw.GetImageMessage(); media != nil {
			return media, nil
		}
	case MessageKindVideo:
		if media := raw.GetVideoMessage(); media != nil {
			return media, nil
		}
	case MessageKindAudio:
		if media := raw.GetAudioMessage(); media != nil {
			return media, nil
		}
	case MessageKindDocument:
		if media := raw.GetDocumentMessage(); media != nil {
			return media, nil
		}
	case MessageKindSticker:
		if media := raw.GetStickerMessage(); media != nil {
			return media, nil
		}
	}
	return nil, errors.New("This is not a downloadable message")
}

func readUploadFile(path string) ([]byte, string, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", "", err
	}
	fileName := filepath.Base(path)
	mimeType := detectMimeType(path, data)
	return data, mimeType, fileName, nil
}

func detectMimeType(path string, data []byte) string {
	if len(data) == 0 {
		if extType := mime.TypeByExtension(filepath.Ext(path)); extType != "" {
			return stripMimeParams(extType)
		}
		return "application/octet-stream"
	}
	sample := data
	if len(sample) > 512 {
		sample = sample[:512]
	}
	detected := stripMimeParams(http.DetectContentType(sample))
	if extType := mime.TypeByExtension(filepath.Ext(path)); extType != "" {
		extType = stripMimeParams(extType)
		if detected == "application/octet-stream" || strings.HasPrefix(extType, "audio/") || strings.HasPrefix(extType, "video/") {
			return extType
		}
	}
	return detected
}

func stripMimeParams(value string) string {
	if idx := strings.Index(value, ";"); idx >= 0 {
		return value[:idx]
	}
	return value
}

// Go lists a type's extensions alphabetically, which gives JPEGs ".jfif" (a
// type macOS can't open) and MP4s ".m4v"; these are the usual ones
var preferredExt = map[string]string{
	"image/jpeg":      ".jpg",
	"video/mp4":       ".mp4",
	"video/quicktime": ".mov",
	"audio/ogg":       ".ogg",
	"audio/mpeg":      ".mp3",
	"audio/mp4":       ".m4a",
}

func downloadFileName(msg Message) string {
	if msg.FileName != "" {
		safeName := path.Base(strings.ReplaceAll(msg.FileName, "\\", "/"))
		if safeName != "" && safeName != "." && safeName != ".." {
			return safeName
		}
	}
	ext := ""
	if e, ok := preferredExt[strings.TrimSpace(strings.Split(msg.MimeType, ";")[0])]; ok {
		ext = e
	} else if msg.MimeType != "" {
		if exts, err := mime.ExtensionsByType(msg.MimeType); err == nil && len(exts) > 0 {
			ext = exts[0]
		}
	}
	return msg.Id + ext
}

func uploadMediaType(kind MessageKind) whatsmeow.MediaType {
	switch kind {
	case MessageKindImage:
		return whatsmeow.MediaImage
	case MessageKindVideo:
		return whatsmeow.MediaVideo
	case MessageKindAudio:
		return whatsmeow.MediaAudio
	default:
		return whatsmeow.MediaDocument
	}
}

func commandNameForKind(kind MessageKind) string {
	switch kind {
	case MessageKindImage:
		return "sendimage"
	case MessageKindVideo:
		return "sendvideo"
	case MessageKindAudio:
		return "sendaudio"
	default:
		return "upload"
	}
}

func mediaDisplayText(kind MessageKind, fileName, caption string) string {
	label := "[FILE]"
	switch kind {
	case MessageKindImage:
		label = "[IMAGE]"
	case MessageKindVideo:
		label = "[VIDEO]"
	case MessageKindAudio:
		label = "[AUDIO]"
	case MessageKindDocument:
		label = "[DOCUMENT]"
	case MessageKindSticker:
		label = "[STICKER]"
	}
	parts := []string{label}
	if fileName != "" && kind == MessageKindDocument {
		parts = append(parts, fileName)
	}
	if caption != "" {
		parts = append(parts, caption)
	}
	return strings.Join(parts, " ")
}

// re-reads a contact whose name changed (renamed in your address book, or a
// new push name) and updates the chat list and messages
func (eh *eventHandler) contactChanged(jid types.JID) {
	jid = jid.ToNonAD()
	id := eh.sm.canonical(jid).String()
	c := Contact{Id: id}
	if eh.sm.client != nil && eh.sm.client.Store != nil && eh.sm.client.Store.Contacts != nil {
		info, err := eh.sm.client.Store.Contacts.GetContact(context.Background(), jid)
		if err == nil && info.Found {
			c.Short = info.PushName
			c.Name = info.FullName
			if c.Name == "" {
				c.Name = info.FirstName
			}
			if c.Name == "" {
				c.Name = info.PushName
			}
			if c.Name == "" {
				c.Name = info.BusinessName
			}
		}
	}
	if c.Name == "" {
		c.Name = jid.User
	}
	eh.sm.db.SetContact(c)
	if eh.sm.db.RefreshContactNames(id) {
		eh.sm.refreshNames()
	}
}

// redraws the chat list and the open chat after names changed; many renames
// can arrive at once (a full contact sync), so it is batched
var namesRedraw sync.Mutex
var namesRedrawPending bool

func (sm *SessionManager) refreshNames() {
	namesRedraw.Lock()
	defer namesRedraw.Unlock()
	if namesRedrawPending {
		return
	}
	namesRedrawPending = true
	time.AfterFunc(300*time.Millisecond, func() {
		namesRedraw.Lock()
		namesRedrawPending = false
		namesRedraw.Unlock()
		sm.uiHandler.SetChats(sm.db.GetChatIds())
		if r := sm.receiver(); r != "" {
			sm.uiHandler.NewScreen(sm.getMessages(r))
		}
	})
}

// channels (newsletters) you follow: their names, so the list doesn't show
// their numeric ids
func (sm *SessionManager) loadChannels() {
	list, err := sm.client.GetSubscribedNewsletters(context.Background())
	if err != nil {
		debugLog("channels: %v", err)
		return
	}
	changed := false
	for _, n := range list {
		if n == nil || n.ThreadMeta.Name.Text == "" {
			continue
		}
		id, name := n.ID.String(), n.ThreadMeta.Name.Text
		sm.db.SetContact(Contact{Id: id, Name: name, Short: name})
		sm.db.AddChat(Chat{Id: id, Name: name})
		sm.db.SetChatName(id, name)
		changed = sm.db.RefreshContactNames(id) || changed
	}
	sm.uiHandler.SetChats(sm.db.GetChatIds())
	if changed {
		sm.refreshNames()
	}
}

// channels have no history sync: their latest posts are fetched directly
func (sm *SessionManager) fetchChannel(id string, count int) {
	if sm.client == nil || !sm.client.IsConnected() {
		return
	}
	jid, err := types.ParseJID(id)
	if err != nil {
		return
	}
	if count > 100 {
		count = 100
	}
	posts, err := sm.client.GetNewsletterMessages(context.Background(), jid, &whatsmeow.GetNewsletterMessagesParams{Count: count})
	if err != nil {
		sm.uiHandler.PrintError(fmt.Errorf("couldn't load the channel: %v", err))
		return
	}
	added := 0
	for _, p := range posts {
		if p == nil || p.Message == nil {
			continue
		}
		info := types.MessageInfo{
			MessageSource: types.MessageSource{Chat: jid, Sender: jid},
			ID:            p.MessageID,
			ServerID:      p.MessageServerID,
			Timestamp:     p.Timestamp,
		}
		msg, ok := sm.eventHandler.messageFromInfo(info, p.Message)
		if !ok {
			continue
		}
		if sm.db.AddMessage(msg, false) {
			added++
		}
	}
	if added > 0 && sm.receiver() == id {
		sm.uiHandler.NewScreen(sm.getMessages(id))
	}
	sm.uiHandler.SetChats(sm.db.GetChatIds())
}
