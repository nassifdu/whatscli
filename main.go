package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"codeberg.org/tslocum/cbind"
	"github.com/gdamore/tcell/v2"
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
	"github.com/skratchdot/open-golang/open"
	"github.com/zyedidia/clipboard"
)

var VERSION string = "v1.1.6"

var sndTxt string = ""
var currentReceiver messages.Chat = messages.Chat{}
var curRegions []messages.Message

var textView *tview.TextView
var chatList *tview.List
var textInput *tview.TextArea
var root *tview.Flex
var header *tview.TextView
var footerLeft *tview.TextView
var footerRight *tview.TextView
var rule *tview.Box

// the OpenCode-style input: accent bar + tinted panel + a meta line
var inputRow, inputCol *tview.Flex
var inputBar, inputPadL, inputPadR, inputPadTop, inputPadBottom *tview.Box
var inputMeta *tview.TextView

// message being replied to (nil when not replying)
var replyTo *messages.Message

// chats in list order; rebuildingChats mutes the list's changed callback
var chatItems []messages.Chat
var rebuildingChats bool
var lastStatus messages.SessionStatus
var renderWidth int

var app *tview.Application

var sessionManager *messages.SessionManager

var keyBindings *cbind.Configuration

var uiHandler messages.UiMessageHandler
var mouseEnabled = config.Config.Ui.Mouse

// resizes the input row to fit the (wrapped) text, between 1 and 6 lines
func resizeInput() {
	_, _, width, _ := textInput.GetInnerRect()
	if width <= 0 {
		return
	}
	lines := 0
	for _, line := range strings.Split(textInput.GetText(), "\n") {
		lines += wrappedLines(line, width)
	}
	height := lines
	if height < 1 {
		height = 1
	}
	if height > maxInputLines {
		height = maxInputLines
	}
	inputCol.ResizeItem(textInput, height, 0)
	root.ResizeItem(inputRow, height+3, 0)
	// the text area keeps the scroll offset it had at its old height, which
	// hides the first lines and leaves empty space below: clamp it
	row, _ := textInput.GetOffset()
	maxRow := lines - height
	if maxRow < 0 {
		maxRow = 0
	}
	if row > maxRow {
		textInput.SetOffset(maxRow, 0)
	}
}

// tint of the input panel (falls back to the background)
func panelColor() tcell.Color {
	if config.T.Panel != "" {
		return col(config.T.Panel)
	}
	if config.T.Surface != "" {
		return col(config.T.Surface)
	}
	return col(config.T.Bg)
}

// the line under the input: what you are writing to, or the reply target
func updateInputMeta() {
	if inputMeta == nil {
		return
	}
	t := config.T
	if replyTo != nil {
		name := clean(replyTo.ContactShort)
		if replyTo.FromMe {
			name = "yourself"
		} else if !hasLetter(name) {
			name = clean(replyTo.ContactName)
		}
		quote := clean(strings.Join(strings.Fields(stripMediaPrefix(replyTo.Text)), " "))
		inputMeta.SetText(fg(t.Accent) + "↪ [-]" + fg(t.Muted) + "replying to [-]" +
			fg(senderColor(replyTo.ContactId)) + tview.Escape(name) + "[-]" + fg(t.Muted) + "  " +
			tview.Escape(truncate(quote, 50)) + "  ·  esc cancels[-]")
		return
	}
	if currentReceiver.Id == "" {
		inputMeta.SetText(fg(t.Muted) + "no chat open  ·  tab picks one[-]")
		return
	}
	out := fg(t.Accent) + tview.Escape(chatName(currentReceiver)) + "[-]"
	if sub := chatSubtitle(currentReceiver); sub != "" {
		out += fg(t.Subtle) + " · [-]" + fg(t.Muted) + sub + "[-]"
	}
	inputMeta.SetText(out)
}

const maxInputLines = 6

// counts the screen rows a line takes when word-wrapped to width (the cursor
// needs one extra cell at the end of a full row)
func wrappedLines(line string, width int) int {
	rows, cur := 1, 0
	for i, word := range strings.Split(line, " ") {
		w := uniseg.StringWidth(word)
		if i > 0 {
			w++ // the space before the word
		}
		if cur+w > width && cur > 0 {
			rows++
			w = uniseg.StringWidth(word)
			cur = 0
		}
		for w > width { // a word longer than the row is broken
			rows++
			w -= width
		}
		cur += w
	}
	if cur >= width {
		rows++
	}
	return rows
}

// appends to the message view. tview v0.42 turns a newline at the very
// start of a write into a space once the view has been drawn (no blank line,
// odd indent), so such writes get a leading space first.
func out(text string) {
	if strings.HasPrefix(text, "\n") {
		text = " " + text
	}
	fmt.Fprint(textView, text)
}

// resolves a colour name or #rrggbb hex value from the config
func col(name string) tcell.Color {
	return tcell.GetColor(name)
}

// applies the configured colours to tview's global default styles so that
// every widget (tree selection, input field, scrollbars..) follows the theme
func applyTheme() {
	t := config.T
	tview.Styles.PrimitiveBackgroundColor = col(t.Bg)
	tview.Styles.ContrastBackgroundColor = col(t.Surface)
	tview.Styles.MoreContrastBackgroundColor = col(t.Surface)
	tview.Styles.BorderColor = col(t.Subtle)
	tview.Styles.TitleColor = col(t.Accent)
	tview.Styles.GraphicsColor = col(t.Subtle)
	tview.Styles.PrimaryTextColor = col(t.Fg)
	tview.Styles.SecondaryTextColor = col(t.Accent)
	tview.Styles.TertiaryTextColor = col(t.Ok)
	tview.Styles.InverseTextColor = col(t.Bg)
	tview.Styles.ContrastSecondaryTextColor = col(t.Fg)

	// rounded single-line borders, also when focused (tview defaults to double)
	b := &tview.Borders
	b.TopLeft, b.TopRight, b.BottomLeft, b.BottomRight = '╭', '╮', '╰', '╯'
	b.TopLeftFocus, b.TopRightFocus, b.BottomLeftFocus, b.BottomRightFocus = '╭', '╮', '╰', '╯'
	b.Horizontal, b.Vertical = '─', '│'
	b.HorizontalFocus, b.VerticalFocus = '─', '│'

	if chatList != nil {
		styleWidgets()
	}
}

// (re)applies the theme to every widget; used at start and by /theme
func styleWidgets() {
	t := config.T
	bg := col(t.Bg)
	base := tcell.StyleDefault.Background(bg).Foreground(col(t.Fg))
	for _, tv := range []*tview.TextView{header, footerLeft, footerRight, textView} {
		tv.SetBackgroundColor(bg)
		tv.SetTextColor(col(t.Fg))
	}
	rule.SetBackgroundColor(bg)
	root.SetBackgroundColor(bg)

	chatList.SetBackgroundColor(bg)
	chatList.SetMainTextStyle(base)
	chatList.SetSecondaryTextStyle(base.Foreground(col(t.Muted)))
	chatList.SetSelectedStyle(base.Foreground(col(t.Accent)).Bold(true))

	panel := panelColor()
	textInput.SetBackgroundColor(panel)
	textInput.SetTextStyle(tcell.StyleDefault.Background(panel).Foreground(col(t.Fg)))
	textInput.SetPlaceholderStyle(tcell.StyleDefault.Background(panel).Foreground(col(t.Muted)))
	for _, b := range []*tview.Box{inputBar, inputPadL, inputPadR, inputPadTop, inputPadBottom} {
		b.SetBackgroundColor(panel)
	}
	inputMeta.SetBackgroundColor(panel)
	inputMeta.SetTextColor(col(t.Muted))
	inputRow.SetBackgroundColor(panel)
	inputCol.SetBackgroundColor(panel)
	updateHeader()
	updateFooter()
	updateInputMeta()
}

// writes a panic and its stack to the crash log
func logCrash(where string, rec interface{}) {
	msg := fmt.Sprintf("%s panic in %s: %v\n%s\n", time.Now().Format(time.RFC3339), where, rec, debug.Stack())
	if f, err := os.OpenFile(config.GetCrashLogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
		f.WriteString(msg)
		f.Close()
	}
}

// coalesces many redraw requests (every text write asks for one) into one
var drawPending bool
var drawLock sync.Mutex

func requestDraw() {
	drawLock.Lock()
	if drawPending {
		drawLock.Unlock()
		return
	}
	drawPending = true
	drawLock.Unlock()
	time.AfterFunc(30*time.Millisecond, func() {
		drawLock.Lock()
		drawPending = false
		drawLock.Unlock()
		app.QueueUpdateDraw(func() {})
	})
}

func main() {
	config.InitConfig()
	applyTheme()
	defer func() {
		// restore the terminal and keep the stack if the UI ever panics
		if rec := recover(); rec != nil {
			if app != nil {
				app.Stop()
			}
			logCrash("ui", rec)
			fmt.Fprintf(os.Stderr, "whatscli crashed: %v\nDetails written to %s\n", rec, config.GetCrashLogPath())
			os.Exit(1)
		}
	}()
	uiHandler = UiHandler{}
	sessionManager = &messages.SessionManager{}
	sessionManager.Init(uiHandler)

	app = tview.NewApplication()

	header = tview.NewTextView().SetDynamicColors(true).SetScrollable(false).SetWrap(false)
	header.SetBorderPadding(0, 0, 1, 1)

	textView = tview.NewTextView().
		SetDynamicColors(true).
		SetRegions(true).
		SetWordWrap(true).
		SetChangedFunc(requestDraw)
	textView.SetBorderPadding(0, 0, 2, 1)

	// a thin vertical rule between the chat list and the messages
	rule = tview.NewBox()
	rule.SetDrawFunc(func(screen tcell.Screen, x, y, w, h int) (int, int, int, int) {
		st := tcell.StyleDefault.Background(col(config.T.Bg)).Foreground(col(config.T.Subtle))
		for i := 0; i < h; i++ {
			screen.SetContent(x, y+i, '│', nil, st)
		}
		return x, y, w, h
	})

	textInput = tview.NewTextArea()
	textInput.SetWrap(true)
	textInput.SetPlaceholder("Pick a chat with tab, or type " + config.Config.General.CmdPrefix + "help")
	textInput.SetFocusFunc(requestDraw)
	textInput.SetBlurFunc(requestDraw)
	textInput.SetChangedFunc(func() {
		sndTxt = textInput.GetText()
		resizeInput()
	})
	textInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		key, mods := event.Key(), event.Modifiers()
		// Enter sends, Alt+Enter / Ctrl+J add a new line
		if key == tcell.KeyEnter && mods&tcell.ModAlt == 0 {
			EnterCommand(tcell.KeyEnter)
			return nil
		}
		if key == tcell.KeyEnter || key == tcell.KeyCtrlJ {
			return tcell.NewEventKey(tcell.KeyEnter, '\n', tcell.ModNone)
		}
		if key == tcell.KeyEscape {
			if replyTo != nil { // first esc cancels the reply, the next clears
				replyTo = nil
				updateInputMeta()
				return nil
			}
			textInput.SetText("", true)
			return nil
		}
		// Shift+Up/Down scroll the chat history; plain Up/Down move in the input
		if (key == tcell.KeyUp || key == tcell.KeyDown) && mods&tcell.ModShift != 0 {
			offset, _ := textView.GetScrollOffset()
			if key == tcell.KeyUp {
				offset -= 3
			} else {
				offset += 3
			}
			textView.ScrollTo(offset, 0)
			return nil
		}
		if key == tcell.KeyPgDn || key == tcell.KeyPgUp {
			offset, _ := textView.GetScrollOffset()
			if key == tcell.KeyPgUp {
				offset -= 10
			} else {
				offset += 10
			}
			textView.ScrollTo(offset, 0)
			return nil
		}
		return event
	})

	footerLeft = tview.NewTextView().SetDynamicColors(true).SetScrollable(false).SetWrap(false)
	footerLeft.SetBorderPadding(0, 0, 1, 0)
	footerRight = tview.NewTextView().SetDynamicColors(true).SetScrollable(false).
		SetTextAlign(tview.AlignRight)
	footerRight.SetBorderPadding(0, 0, 0, 1)

	body := tview.NewFlex().
		AddItem(makeChatList(), config.Config.Ui.ChatSidebarWidth, 0, false).
		AddItem(rule, 1, 0, false).
		AddItem(textView, 0, 1, false)
	footer := tview.NewFlex().
		AddItem(footerLeft, 0, 1, false).
		AddItem(footerRight, 26, 0, false)
	// input panel: ┃ bar, padding, text + meta line, padding
	inputBar = tview.NewBox()
	inputBar.SetDrawFunc(func(screen tcell.Screen, x, y, w, h int) (int, int, int, int) {
		c := config.T.Subtle
		if textInput.HasFocus() {
			c = config.T.Accent
		}
		st := tcell.StyleDefault.Background(panelColor()).Foreground(col(c))
		for i := 0; i < h; i++ {
			screen.SetContent(x, y+i, '┃', nil, st)
		}
		return x, y, w, h
	})
	inputPadL, inputPadR = tview.NewBox(), tview.NewBox()
	inputPadTop, inputPadBottom = tview.NewBox(), tview.NewBox()
	inputMeta = tview.NewTextView().SetDynamicColors(true).SetScrollable(false).SetWrap(false)
	inputCol = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(inputPadTop, 1, 0, false).
		AddItem(textInput, 1, 0, true).
		AddItem(inputMeta, 1, 0, false).
		AddItem(inputPadBottom, 1, 0, false)
	inputRow = tview.NewFlex().
		AddItem(inputBar, 1, 0, false).
		AddItem(inputPadL, 2, 0, false).
		AddItem(inputCol, 0, 1, true).
		AddItem(inputPadR, 2, 0, false)

	root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(header, 1, 0, false).
		AddItem(body, 0, 1, false).
		AddItem(inputRow, 4, 0, true).
		AddItem(footer, 1, 0, false)

	styleWidgets()
	PrintHelp()

	// re-wrap the messages when the window width changes
	app.SetAfterDrawFunc(func(screen tcell.Screen) {
		_, _, w, _ := textView.GetInnerRect()
		if w > 0 && w != renderWidth {
			renderWidth = w
			if currentReceiver.Id != "" {
				renderScreen(curRegions, hiddenCount)
				requestDraw()
			}
		}
	})

	app.SetRoot(root, true)
	// mouse capture stops the terminal from selecting/copying text, so it is
	// off by default (toggle with /mouse or ui.mouse in the config)
	app.EnableMouse(config.Config.Ui.Mouse)
	app.SetFocus(textInput)
	if err := sessionManager.StartManager(); err != nil {
		PrintError(err)
	}
	LoadShortcuts()
	app.Run()
	sessionManager.Close()
}

// creates the TreeView for chats
func makeChatList() *tview.List {
	chatList = tview.NewList().
		ShowSecondaryText(true).
		SetHighlightFullLine(false).
		SetWrapAround(false).
		SetSelectedFocusOnly(false)
	chatList.SetUseStyleTags(true, true)
	chatList.SetBorderPadding(0, 0, 1, 1)
	chatList.SetChangedFunc(func(index int, _ string, _ string, _ rune) {
		if rebuildingChats || index < 0 || index >= len(chatItems) {
			return
		}
		SetDisplayedChat(chatItems[index])
	})
	return chatList
}

// list entry for a chat: marker, name, unread badge / muted preview line
func chatItemText(c messages.Chat, selected bool) (string, string) {
	t := config.T
	name := chatName(c)
	main := "  "
	if selected {
		main = fg(t.Accent) + "› [-]"
	}
	if c.Unread > 0 {
		main += "[::b]" + tview.Escape(name) + "[::B] " + fg(t.Unread) + "●" + fmt.Sprint(c.Unread) + "[-]"
	} else {
		main += tview.Escape(name)
	}
	return main, "  " + chatPreview(c)
}

func handleFocusMessage(ev *tcell.EventKey) *tcell.EventKey {
	if !textView.HasFocus() {
		app.SetFocus(textView)
		if curRegions != nil && len(curRegions) > 0 {
			textView.Highlight(curRegions[len(curRegions)-1].Id)
		}
	}
	return nil
}

func handleFocusInput(ev *tcell.EventKey) *tcell.EventKey {
	ResetMsgSelection()
	if !textInput.HasFocus() {
		app.SetFocus(textInput)
	}
	return nil
}

func handleFocusContacts(ev *tcell.EventKey) *tcell.EventKey {
	ResetMsgSelection()
	if !chatList.HasFocus() {
		app.SetFocus(chatList)
	}
	return nil
}

// moves the chat selection without taking focus from the input
func handleChatMove(key tcell.Key) func(ev *tcell.EventKey) *tcell.EventKey {
	return func(ev *tcell.EventKey) *tcell.EventKey {
		if len(chatItems) == 0 {
			return nil
		}
		// nothing open yet: open the highlighted (first) chat instead of skipping it
		if currentReceiver.Id == "" {
			idx := chatList.GetCurrentItem()
			if idx >= 0 && idx < len(chatItems) {
				SetDisplayedChat(chatItems[idx])
			}
			return nil
		}
		if handler := chatList.InputHandler(); handler != nil {
			handler(tcell.NewEventKey(key, 0, tcell.ModNone), func(p tview.Primitive) {})
		}
		return nil
	}
}

func handleSwitchPanels(ev *tcell.EventKey) *tcell.EventKey {
	ResetMsgSelection()
	if !textInput.HasFocus() {
		app.SetFocus(textInput)
	} else {
		app.SetFocus(chatList)
	}
	return nil
}

func handleCommand(command string) func(ev *tcell.EventKey) *tcell.EventKey {
	return func(ev *tcell.EventKey) *tcell.EventKey {
		sessionManager.CommandChannel <- messages.Command{command, nil}
		return nil
	}
}

func handleCopyUser(ev *tcell.EventKey) *tcell.EventKey {
	if hls := textView.GetHighlights(); len(hls) > 0 {
		for _, val := range curRegions {
			if val.Id == hls[0] {
				clipboard.WriteAll(val.ContactId, "clipboard")
				PrintText("copied id of " + val.ContactName + " to clipboard")
			}
		}
		ResetMsgSelection()
	} else if currentReceiver.Id != "" {
		clipboard.WriteAll(currentReceiver.Id, "clipboard")
		PrintText("copied id of " + currentReceiver.Name + " to clipboard")
	}
	return nil
}

func handlePasteUser(ev *tcell.EventKey) *tcell.EventKey {
	if clip, err := safeReadClipboard(); err == nil {
		textInput.SetText(textInput.GetText()+" "+clip, true)
	} else {
		PrintError(err)
	}
	return nil
}

func safeReadClipboard() (clip string, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("clipboard paste is unavailable: %v", rec)
		}
	}()
	return clipboard.ReadAll("clipboard")
}

func quitApp() {
	select {
	case sessionManager.CommandChannel <- messages.Command{"disconnect", nil}:
	default:
	}
	app.Stop()
}

func handleQuit(ev *tcell.EventKey) *tcell.EventKey {
	quitApp()
	return nil
}

func handleHelp(ev *tcell.EventKey) *tcell.EventKey {
	PrintHelp()
	return nil
}

func handleMessageCommand(command string) func(ev *tcell.EventKey) *tcell.EventKey {
	return func(ev *tcell.EventKey) *tcell.EventKey {
		hls := textView.GetHighlights()
		if len(hls) > 0 {
			sessionManager.CommandChannel <- messages.Command{command, []string{hls[0]}}
			ResetMsgSelection()
			app.SetFocus(textInput)
		}
		return nil
	}
}

// starts a reply to the selected message
func handleMessageReply(ev *tcell.EventKey) *tcell.EventKey {
	hls := textView.GetHighlights()
	if len(hls) == 0 {
		return nil
	}
	for i := range curRegions {
		if curRegions[i].Id == hls[0] {
			m := curRegions[i]
			replyTo = &m
		}
	}
	ResetMsgSelection()
	app.SetFocus(textInput)
	updateInputMeta()
	return nil
}

func handleMessagesMove(amount int) func(ev *tcell.EventKey) *tcell.EventKey {
	return func(ev *tcell.EventKey) *tcell.EventKey {
		if curRegions == nil || len(curRegions) == 0 {
			return nil
		}
		hls := textView.GetHighlights()
		if len(hls) > 0 {
			newId := GetOffsetMsgId(hls[0], amount)
			if newId != "" {
				textView.Highlight(newId)
			}
		} else {
			if amount < 0 {
				textView.Highlight(curRegions[0].Id)
			} else {
				textView.Highlight(curRegions[len(curRegions)-1].Id)
			}
		}
		textView.ScrollToHighlight()
		return nil
	}
}

func handleChatPanelUp(ev *tcell.EventKey) *tcell.EventKey {
	return ev
}

func handleChatPanelDown(ev *tcell.EventKey) *tcell.EventKey {
	return ev
}

func handleMessagesLast(ev *tcell.EventKey) *tcell.EventKey {
	if curRegions == nil || len(curRegions) == 0 {
		return nil
	}
	textView.Highlight(curRegions[len(curRegions)-1].Id)
	textView.ScrollToHighlight()
	return nil
}

func handleMessagesFirst(ev *tcell.EventKey) *tcell.EventKey {
	if curRegions == nil || len(curRegions) == 0 {
		return nil
	}
	textView.Highlight(curRegions[0].Id)
	textView.ScrollToHighlight()
	return nil
}

func handleExitMessages(ev *tcell.EventKey) *tcell.EventKey {
	if curRegions == nil || len(curRegions) == 0 {
		return nil
	}
	ResetMsgSelection()
	app.SetFocus(textInput)
	return nil
}

// load the key map
func LoadShortcuts() {
	// global bindings for app
	keyBindings = cbind.NewConfiguration()
	if err := keyBindings.Set(config.Config.Keymap.FocusMessages, handleFocusMessage); err != nil {
		PrintErrorMsg("focus_messages:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.FocusInput, handleFocusInput); err != nil {
		PrintErrorMsg("focus_input:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.FocusChats, handleFocusContacts); err != nil {
		PrintErrorMsg("focus_contacts:", err)
	}
	if config.Config.Keymap.SwitchPanels != "" {
		if err := keyBindings.Set(config.Config.Keymap.SwitchPanels, handleSwitchPanels); err != nil {
			PrintErrorMsg("switch_panels:", err)
		}
	}
	if config.Config.Keymap.NextChat != "" {
		if err := keyBindings.Set(config.Config.Keymap.NextChat, handleChatMove(tcell.KeyDown)); err != nil {
			PrintErrorMsg("next_chat:", err)
		}
	}
	if config.Config.Keymap.PrevChat != "" {
		if err := keyBindings.Set(config.Config.Keymap.PrevChat, handleChatMove(tcell.KeyUp)); err != nil {
			PrintErrorMsg("prev_chat:", err)
		}
	}
	if err := keyBindings.Set(config.Config.Keymap.CommandRead, handleCommand("read")); err != nil {
		PrintErrorMsg("command_read:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.Copyuser, handleCopyUser); err != nil {
		PrintErrorMsg("copyuser:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.Pasteuser, handlePasteUser); err != nil {
		PrintErrorMsg("pasteuser:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.CommandBacklog, handleCommand("backlog")); err != nil {
		PrintErrorMsg("command_backlog:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.CommandConnect, handleCommand("login")); err != nil {
		PrintErrorMsg("command_connect:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.CommandQuit, handleQuit); err != nil {
		PrintErrorMsg("command_quit:", err)
	}
	if err := keyBindings.Set(config.Config.Keymap.CommandHelp, handleHelp); err != nil {
		PrintErrorMsg("command_help:", err)
	}
	if config.Config.Keymap.Redraw != "" {
		if err := keyBindings.Set(config.Config.Keymap.Redraw, func(ev *tcell.EventKey) *tcell.EventKey {
			app.Sync()
			return nil
		}); err != nil {
			PrintErrorMsg("redraw:", err)
		}
	}
	app.SetInputCapture(keyBindings.Capture)
	// bindings for chat message text view
	keysMessages := cbind.NewConfiguration()
	if err := keysMessages.Set(config.Config.Keymap.MessageDownload, handleMessageCommand("download")); err != nil {
		PrintErrorMsg("message_download:", err)
	}
	if err := keysMessages.Set(config.Config.Keymap.MessageOpen, handleMessageCommand("open")); err != nil {
		PrintErrorMsg("message_open:", err)
	}
	if err := keysMessages.Set(config.Config.Keymap.Copyuser, handleCopyUser); err != nil {
		PrintErrorMsg("copyuser:", err)
	}
	if err := keysMessages.Set(config.Config.Keymap.Pasteuser, handlePasteUser); err != nil {
		PrintErrorMsg("pasteuser:", err)
	}
	if err := keysMessages.Set(config.Config.Keymap.MessageShow, handleMessageCommand("show")); err != nil {
		PrintErrorMsg("message_show:", err)
	}
	if err := keysMessages.Set(config.Config.Keymap.MessageUrl, handleMessageCommand("url")); err != nil {
		PrintErrorMsg("message_url:", err)
	}
	if err := keysMessages.Set(config.Config.Keymap.MessageInfo, handleMessageCommand("info")); err != nil {
		PrintErrorMsg("message_info:", err)
	}
	if err := keysMessages.Set(config.Config.Keymap.MessageRevoke, handleMessageCommand("revoke")); err != nil {
		PrintErrorMsg("message_revoke:", err)
	}
	if config.Config.Keymap.MessageReply != "" {
		if err := keysMessages.Set(config.Config.Keymap.MessageReply, handleMessageReply); err != nil {
			PrintErrorMsg("message_reply:", err)
		}
	}
	keysMessages.SetKey(tcell.ModNone, tcell.KeyEscape, handleExitMessages)
	keysMessages.SetKey(tcell.ModNone, tcell.KeyUp, handleMessagesMove(-1))
	keysMessages.SetKey(tcell.ModNone, tcell.KeyDown, handleMessagesMove(1))
	keysMessages.SetKey(tcell.ModNone, tcell.KeyPgUp, handleMessagesMove(-10))
	keysMessages.SetKey(tcell.ModNone, tcell.KeyPgDn, handleMessagesMove(10))
	keysMessages.SetRune(tcell.ModNone, 'k', handleMessagesMove(-1))
	keysMessages.SetRune(tcell.ModNone, 'j', handleMessagesMove(1))
	keysMessages.SetRune(tcell.ModNone, 'g', handleMessagesFirst)
	keysMessages.SetRune(tcell.ModNone, 'G', handleMessagesLast)
	keysMessages.SetRune(tcell.ModCtrl, 'u', handleMessagesMove(-10))
	keysMessages.SetRune(tcell.ModCtrl, 'd', handleMessagesMove(10))
	textView.SetInputCapture(keysMessages.Capture)
	keysChatPanel := cbind.NewConfiguration()
	keysChatPanel.SetRune(tcell.ModCtrl, 'u', handleChatPanelUp)
	keysChatPanel.SetRune(tcell.ModCtrl, 'd', handleChatPanelDown)
	chatList.SetInputCapture(keysChatPanel.Capture)
}

// prints help to chat view
func PrintHelp() {
	k := config.Config.Keymap
	cmd := config.Config.General.CmdPrefix
	out(helpSection("Keys", []helpRow{
		{keyLabel(k.NextChat) + " / " + keyLabel(k.PrevChat), "next / previous chat"},
		{"enter", "send"},
		{"option+enter, ctrl+j", "new line"},
		{"↑ ↓", "move in the input"},
		{"shift+↑ ↓, pgup/pgdn", "scroll the chat"},
		{keyLabel(k.CommandBacklog), "load older messages"},
		{keyLabel(k.FocusChats), "focus the chat list"},
		{keyLabel(k.FocusMessages), "select a message (reply, open, …)"},
		{keyLabel(k.Redraw), "redraw the screen"},
		{keyLabel(k.CommandQuit), "quit"},
	}))
	out(helpSection("Selected message", []helpRow{
		{"↑ ↓  j k", "move"},
		{k.MessageOpen, "open attachment"},
		{k.MessageDownload, "download attachment"},
		{k.MessageShow, "show image"},
		{k.MessageUrl, "open link"},
		{k.MessageReply, "reply"},
		{k.MessageInfo, "info"},
		{k.MessageRevoke, "delete for everyone"},
		{"esc", "back to the input"},
	}))
	out("\n  " + fg(config.T.Accent) + cmd + "commands[-]" + fg(config.T.Muted) + " all commands  ·  " + fg(config.T.Accent) + "[-]" + fg(config.T.Accent) + cmd + "themes[-]" + fg(config.T.Muted) + " " + config.T.Name + "[-]\n")
	out("  " + fg(config.T.Muted) + tview.Escape(config.GetConfigFilePath()) + "[-]\n")
}

func PrintCommands() {
	c := config.Config.General.CmdPrefix
	k := config.Config.Keymap
	out(helpSection("Session", []helpRow{
		{c + "connect", "(re)connect  " + keyLabel(k.CommandConnect)},
		{c + "disconnect", "close the connection"},
		{c + "logout", "unlink this device"},
		{c + "reset", "remove the stored session and reconnect"},
		{c + "quit", "exit  " + keyLabel(k.CommandQuit)},
	}))
	out(helpSection("Chat", []helpRow{
		{c + "backlog", "load " + fmt.Sprint(config.Config.General.BacklogMsgQuantity) + " older messages  " + keyLabel(k.CommandBacklog)},
		{c + "read", "mark as read  " + keyLabel(k.CommandRead)},
		{c + "upload <path>", "send a file"},
		{c + "sendimage <path>", "send an image"},
		{c + "sendvideo <path>", "send a video"},
		{c + "sendaudio <path>", "send audio"},
	}))
	out(helpSection("Groups", []helpRow{
		{c + "create <ids…> <subject>", "new group"},
		{c + "subject <text>", "rename"},
		{c + "add / remove <id>", "members"},
		{c + "admin / removeadmin <id>", "admins"},
		{c + "leave", "leave the group"},
	}))
	out(helpSection("Look", []helpRow{
		{c + "theme <name>", strings.Join(config.ThemeNames(), ", ")},
		{c + "receipts <name>", strings.Join(config.ReceiptStyleNames(), ", ")},
		{c + "mouse", "toggle mouse (off = select text with the terminal)"},
	}))
	out("\n" + fg(config.T.Muted) + "  " + keyLabel(k.Copyuser) + " copies a user id, " + keyLabel(k.Pasteuser) + " pastes it[-]\n")
}

// called when text is entered by the user
func EnterCommand(key tcell.Key) {
	if sndTxt == "" {
		return
	}
	if key == tcell.KeyEsc {
		textInput.SetText("", true)
		return
	}
	cmdPrefix := config.Config.General.CmdPrefix
	if sndTxt == cmdPrefix+"help" {
		PrintHelp()
		textInput.SetText("", true)
		return
	}
	if sndTxt == cmdPrefix+"commands" {
		PrintCommands()
		textInput.SetText("", true)
		return
	}
	if sndTxt == cmdPrefix+"quit" {
		quitApp()
		return
	}
	if sndTxt == cmdPrefix+"themes" || sndTxt == cmdPrefix+"theme" {
		names := config.ThemeNames()
		for i, n := range names {
			if n == config.T.Name {
				names[i] = fg(config.T.Accent) + "› " + n + "[-]"
			}
		}
		PrintText("themes: " + strings.Join(names, fg(config.T.Muted)+", [-]") + fg(config.T.Muted) + "  ·  " + cmdPrefix + "theme <name>[-]")
		textInput.SetText("", true)
		return
	}
	if strings.HasPrefix(sndTxt, cmdPrefix+"theme ") {
		name := strings.TrimSpace(strings.TrimPrefix(sndTxt, cmdPrefix+"theme "))
		textInput.SetText("", true)
		if !config.ApplyTheme(name) {
			PrintError(fmt.Errorf("unknown theme %q, try %stheme", name, cmdPrefix))
			config.ApplyTheme(config.Config.Ui.Theme)
			return
		}
		config.Config.Ui.Theme = config.T.Name
		applyTheme()
		// re-render everything that has colours baked in
		markChatSelected("", currentReceiver.Id)
		for i, c := range chatItems {
			main, sec := chatItemText(c, c.Id == currentReceiver.Id)
			chatList.SetItemText(i, main, sec)
		}
		if currentReceiver.Id != "" && len(curRegions) > 0 {
			renderScreen(curRegions, hiddenCount)
		} else {
			textView.Clear()
			PrintHelp()
		}
		if err := config.SaveTheme(config.T.Name); err != nil {
			PrintError(fmt.Errorf("theme not saved: %v", err))
		} else {
			PrintText("theme " + config.T.Name + " saved")
		}
		return
	}
	if sndTxt == cmdPrefix+"receipts" || strings.HasPrefix(sndTxt, cmdPrefix+"receipts ") {
		name := strings.TrimSpace(strings.TrimPrefix(sndTxt, cmdPrefix+"receipts"))
		textInput.SetText("", true)
		if _, ok := config.ReceiptStyles[name]; !ok {
			var b strings.Builder
			for _, n := range config.ReceiptStyleNames() {
				set := config.ReceiptStyles[n]
				mark := "  "
				if n == config.Config.Ui.Receipts {
					mark = fg(config.T.Accent) + "› [-]"
				}
				b.WriteString(mark + n + "  " + fg(config.T.Muted) + set[0] + " sent  " + set[1] + " delivered  [-]" +
					fg(config.T.Accent) + set[2] + "[-]" + fg(config.T.Muted) + " read[-]\n")
			}
			out("\n" + b.String() + fg(config.T.Muted) + "  " + cmdPrefix + "receipts <name>[-]\n")
			return
		}
		config.Config.Ui.Receipts = name
		if currentReceiver.Id != "" && len(curRegions) > 0 {
			renderScreen(curRegions, hiddenCount)
		}
		if err := config.SaveUi("receipts", name); err != nil {
			PrintError(fmt.Errorf("not saved: %v", err))
		}
		return
	}
	if sndTxt == cmdPrefix+"mouse" {
		mouseEnabled = !mouseEnabled
		app.EnableMouse(mouseEnabled)
		if mouseEnabled {
			PrintText("mouse on: click/scroll work, hold Option/Shift to select text")
		} else {
			PrintText("mouse off: select and copy text with the terminal")
		}
		textInput.SetText("", true)
		return
	}
	if strings.HasPrefix(sndTxt, cmdPrefix) {
		cmd := strings.TrimPrefix(sndTxt, cmdPrefix)
		var params []string
		if strings.Index(cmd, " ") >= 0 {
			cmdParts := strings.Split(cmd, " ")
			cmd = cmdParts[0]
			params = cmdParts[1:]
		}
		sessionManager.CommandChannel <- messages.Command{cmd, params}
		textInput.SetText("", true)
		return
	}
	if currentReceiver.Id == "" {
		PrintText("no receiver")
		textInput.SetText("", true)
		return
	}
	// no command, send as message (or as a reply)
	msg := messages.Command{
		Name:   "send",
		Params: []string{currentReceiver.Id, sndTxt},
	}
	if replyTo != nil {
		msg = messages.Command{Name: "reply", Params: []string{currentReceiver.Id, replyTo.Id, sndTxt}}
		replyTo = nil
		updateInputMeta()
	}
	sessionManager.CommandChannel <- msg
	textInput.SetText("", true)
}

// get the next message id to select (highlighted + offset)
func GetOffsetMsgId(curId string, offset int) string {
	if curRegions == nil || len(curRegions) == 0 {
		return ""
	}
	for idx, val := range curRegions {
		if val.Id == curId {
			arrPos := idx + offset
			if len(curRegions) > arrPos && arrPos >= 0 {
				return curRegions[arrPos].Id
			}
		}
	}
	if offset > 0 {
		return curRegions[0].Id
	} else {
		return curRegions[len(curRegions)-1].Id
	}
}

// resets the selection in the textView and scrolls it down
func ResetMsgSelection() {
	if len(textView.GetHighlights()) > 0 {
		textView.Highlight("")
	}
	textView.ScrollToEnd()
}

// prints text to the TextView
func PrintText(txt string) {
	out(fmt.Sprintln(systemLine(txt)))
}

// prints an error to the TextView
func PrintError(err error) {
	if err == nil {
		return
	}
	out(fmt.Sprintln(errorLine(tview.Escape(err.Error()))))
}

// prints an error to the TextView
func PrintErrorMsg(text string, err error) {
	if err == nil {
		return
	}
	out(fmt.Sprintln(errorLine(text + " " + tview.Escape(err.Error()))))
}

// prints an image attachment to the TextView (by message id)
func PrintImage(path string) {
	var err error
	cmdParts := strings.Split(config.Config.General.ShowCommand, " ")
	cmdParts = append(cmdParts, path)
	var cmd *exec.Cmd
	size := len(cmdParts)
	if size > 1 {
		cmd = exec.Command(cmdParts[0], cmdParts[1:]...)
	} else if size > 0 {
		cmd = exec.Command(cmdParts[0])
	}
	var stdout io.ReadCloser
	if stdout, err = cmd.StdoutPipe(); err == nil {
		if err = cmd.Start(); err == nil {
			reader := bufio.NewReader(stdout)
			io.Copy(tview.ANSIWriter(textView), reader)
			return
		}
	}
	PrintError(err)
}

// updates the status bar
func UpdateStatusBar(statusInfo messages.SessionStatus) {
	lastStatus = statusInfo
	updateFooter()
}

func updateFooter() {
	if footerLeft == nil {
		return
	}
	k := config.Config.Keymap
	cmd := config.Config.General.CmdPrefix
	footerLeft.SetText(joinHints(
		hint("tab", "chats"),
		hint("⇧↑↓", "scroll"),
		hint(keyLabel(k.CommandBacklog), "history"),
		hint(cmd+"help", ""),
	))
	t := config.T
	state := fg(t.Err) + "●[-] " + fg(t.Muted) + "offline[-]"
	if lastStatus.Connected {
		state = fg(t.Ok) + "●[-] " + fg(t.Muted) + "online[-]"
	}
	footerRight.SetText(state + fg(t.Subtle) + "  ·  [-]" + fg(t.Muted) + t.Name + "[-]")
}

func updateHeader() {
	if header == nil {
		return
	}
	t := config.T
	out := fg(t.Accent) + "[::b]W H A T S C L I[::B][-]"
	if currentReceiver.Id != "" {
		name := chatName(currentReceiver)
		out += fg(t.Subtle) + "  ·  [-]" + fg(t.Fg) + "[::b]" + tview.Escape(name) + "[::B][-]"
		if sub := chatSubtitle(currentReceiver); sub != "" {
			out += "  " + fg(t.Muted) + sub + "[-]"
		}
	}
	header.SetText(out)
}

// sets the current chat, loads text from storage to TextView
func SetDisplayedChat(wid messages.Chat) {
	prevId := currentReceiver.Id
	currentReceiver = wid
	replyTo = nil
	app.Sync() // repaint fully: clears anything a wide character left behind
	textView.Clear()
	updateHeader()
	name := chatName(wid)
	textInput.SetPlaceholder("Message " + name + "…")
	updateInputMeta()
	markChatSelected(prevId, wid.Id)
	sessionManager.SelectChat(currentReceiver.Id)
}

// moves the › marker in the chat list
func markChatSelected(prevId, newId string) {
	for i, c := range chatItems {
		if c.Id == prevId || c.Id == newId {
			main, sec := chatItemText(c, c.Id == newId)
			chatList.SetItemText(i, main, sec)
		}
	}
}

// get a string representation of all messages for chat
// number of older messages left out of the current screen
var hiddenCount int

// draws the given messages into the message view (UI goroutine only)
func renderScreen(msgs []messages.Message, hidden int) {
	width := renderWidth
	if width <= 0 {
		_, _, width, _ = textView.GetInnerRect()
	}
	if width <= 0 {
		width = 80
	}
	var b strings.Builder
	if hidden > 0 {
		b.WriteString(systemLine(fmt.Sprintf("%d older messages not shown", hidden)) + "\n")
	}
	b.WriteString(renderMessages(msgs, width))
	textView.Clear()
	textView.SetText(b.String())
	textView.ScrollToEnd()
	curRegions = msgs
	hiddenCount = hidden
}

// create a formatted string with regions based on message ID from a text message
// TODO: optimize, use Sprintf etc

type UiHandler struct{}

func (u UiHandler) NewMessage(msg messages.Message) {
	go app.QueueUpdateDraw(func() {
		var prev *messages.Message
		if len(curRegions) > 0 {
			prev = &curRegions[len(curRegions)-1]
		}
		width := renderWidth
		if width <= 0 {
			width = 80
		}
		curRegions = append(curRegions, msg)
		out(renderMessage(prev, &msg, width))
		textView.ScrollToEnd()
	})
}

func (u UiHandler) NewScreen(msgs []messages.Message) {
	// big groups can hold thousands of messages: only render the latest ones
	// (the rest stays stored) so switching chats stays instant
	hidden := 0
	if max := config.Config.General.MaxDisplayMessages; max > 0 && len(msgs) > max {
		hidden = len(msgs) - max
		msgs = msgs[hidden:]
	}
	go app.QueueUpdateDraw(func() {
		if len(msgs) == 0 {
			textView.Clear()
			curRegions = nil
			if currentReceiver.Id == "" {
				PrintHelp()
			} else {
				PrintText("no messages yet  ·  " + keyLabel(config.Config.Keymap.CommandBacklog) + " asks your phone for older ones")
			}
			return
		}
		renderScreen(msgs, hidden)
	})
}

// loads the chat data from storage to the TreeView
func (u UiHandler) SetChats(ids []messages.Chat) {
	// rebuilding the tree is expensive and history sync fires this for every
	// batch: only keep the latest list and rebuild at most every 200ms
	chatsLock.Lock()
	pendingChats = ids
	if chatsScheduled {
		chatsLock.Unlock()
		return
	}
	chatsScheduled = true
	chatsLock.Unlock()
	time.AfterFunc(200*time.Millisecond, func() {
		chatsLock.Lock()
		latest := pendingChats
		chatsScheduled = false
		chatsLock.Unlock()
		u.applyChats(latest)
	})
}

var chatsLock sync.Mutex
var pendingChats []messages.Chat
var chatsScheduled bool

func (u UiHandler) applyChats(ids []messages.Chat) {
	go app.QueueUpdateDraw(func() {
		rebuildingChats = true
		defer func() { rebuildingChats = false }()
		chatItems = ids
		chatList.Clear()
		sel := -1
		for i, c := range ids {
			// refresh the open chat (name, unread count)
			if c.Id == currentReceiver.Id {
				currentReceiver = c
				sel = i
			}
			main, sec := chatItemText(c, c.Id == currentReceiver.Id)
			chatList.AddItem(main, sec, 0, nil)
		}
		if sel >= 0 {
			chatList.SetCurrentItem(sel)
		}
		updateHeader()
	})
}

func (u UiHandler) PrintError(err error) {
	PrintError(err)
}

func (u UiHandler) PrintText(msg string) {
	PrintText(msg)
}

func (u UiHandler) PrintFile(path string) {
	go app.QueueUpdateDraw(func() {
		PrintImage(path)
	})
}

func (u UiHandler) OpenFile(path string) {
	open.Run(path)
}

func (u UiHandler) SetStatus(status messages.SessionStatus) {
	go app.QueueUpdateDraw(func() {
		UpdateStatusBar(status)
	})
}

func (u UiHandler) GetWriter() io.Writer {
	return textView
}
