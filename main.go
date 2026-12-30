package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// set at build time: -ldflags "-X main.VERSION=v1.2.0"
var VERSION string = "dev"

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

// message being reacted to (nil when not reacting)
var reactTo *messages.Message

// WhatsApp's quick reactions, on keys 1-6 while reacting
var quickReactions = []string{"👍", "❤️", "😂", "😮", "😢", "🙏"}

// chats in list order; rebuildingChats mutes the list's changed callback
var chatItems []messages.Chat
var rebuildingChats bool
var lastStatus messages.SessionStatus
var renderWidth int

// the screen as last drawn, for reading what a click landed on
var lastScreen tcell.Screen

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
	if reactTo != nil {
		var q []string
		for i, e := range quickReactions {
			q = append(q, fg(t.Accent)+fmt.Sprint(i+1)+"[-] "+clean(e))
		}
		inputMeta.SetText(fg(t.Accent) + "☺ [-]" + fg(t.Muted) + "react  " + strings.Join(q, "  ") +
			"  ·  or type an emoji, enter sends (empty removes yours)  ·  esc cancels[-]")
		return
	}
	if replyTo != nil {
		name := senderName(replyTo)
		if replyTo.FromMe {
			name = "yourself"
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
	for _, tv := range []*tview.TextView{headerTabs, headerName, footerLeft, footerRight, textView} {
		tv.SetBackgroundColor(bg)
		tv.SetTextColor(col(t.Fg))
	}
	rule.SetBackgroundColor(bg)
	headerRule.SetBackgroundColor(bg)
	headerBox.SetBackgroundColor(bg)
	root.SetBackgroundColor(bg)

	chatList.SetBackgroundColor(bg)
	chatList.SetMainTextStyle(base)
	chatList.SetSecondaryTextStyle(base.Foreground(col(t.Muted)))
	chatList.SetSelectedStyle(base) // the open chat's row is tinted instead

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
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v", "version":
			fmt.Println("whatscli", VERSION)
			return
		case "--help", "-h", "help":
			fmt.Println("whatscli " + VERSION + ": WhatsApp in the terminal. Run it without arguments, then type /help.")
			return
		}
	}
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

	activeTab = tabByName(config.Config.Ui.Tab)
	makeHeader()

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
		if reactTo != nil && key == tcell.KeyRune && textInput.GetText() == "" &&
			event.Rune() >= '1' && event.Rune() <= rune('0'+len(quickReactions)) {
			sendReaction(quickReactions[event.Rune()-'1'])
			return nil
		}
		if key == tcell.KeyEscape {
			if reactTo != nil {
				reactTo = nil
				textInput.SetText("", true)
				updateInputMeta()
				return nil
			}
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
		AddItem(headerBox, 2, 0, false).
		AddItem(body, 0, 1, false).
		AddItem(inputRow, 4, 0, true).
		AddItem(footer, 1, 0, false)

	styleWidgets()
	PrintHelp()

	// re-wrap the messages when the window width changes
	app.SetAfterDrawFunc(func(screen tcell.Screen) {
		lastScreen = screen
		tintSelectedChat(screen)
		layout := kitty.setup(screen)
		kitty.afterDraw(screen, textView)
		_, _, w, _ := textView.GetInnerRect()
		if w > 0 && (w != renderWidth || layout) {
			renderWidth = w
			if currentReceiver.Id != "" {
				renderScreen(curRegions, hiddenCount)
				requestDraw()
			}
		}
	})

	app.SetRoot(root, true)
	// mouse: click a chat to open it, click a message to select it, double-click
	// to open/play it, wheel to scroll. Hold Option (or Shift) to select text
	// with the terminal; /mouse turns it off
	app.EnableMouse(mouseEnabled)
	setupMouse()
	setupTabMouse()
	app.SetFocus(textInput)
	if err := sessionManager.StartManager(); err != nil {
		PrintError(err)
	}
	LoadShortcuts()
	app.Run()
	stopAudio()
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
		if rebuildingChats || chatQuietMove || index < 0 || index >= len(chatItems) {
			return
		}
		if chatItems[index].Id != currentReceiver.Id {
			SetDisplayedChat(chatItems[index])
		}
	})
	// enter or a click on the highlighted chat (e.g. the first one at start)
	// enter opens the highlighted chat and goes back to typing
	chatList.SetSelectedFunc(func(index int, _ string, _ string, _ rune) {
		if index >= 0 && index < len(chatItems) && chatItems[index].Id != currentReceiver.Id {
			SetDisplayedChat(chatItems[index])
		}
		app.SetFocus(textInput)
	})
	return chatList
}

// list entry for a chat: name, status dot, unread badge / muted preview
// line. The open chat is shown by a tinted row (tintSelectedChat), so
// selected no longer changes the text.
func chatItemText(c messages.Chat, selected bool) (string, string) {
	t := config.T
	name := chatName(c)
	main := "  "
	if c.Unread > 0 {
		main += "[::b]" + tview.Escape(name) + "[::B]"
	} else {
		main += tview.Escape(name)
	}
	if c.HasStatus {
		main += " " + fg(t.Ok) + "●[-]"
	}
	if c.Id == messages.STATUSSUFFIX {
		// the feed: a green count of unseen statuses and who posted them
		if c.Unread > 0 {
			main += " " + fg(t.Ok) + "●" + fmt.Sprint(c.Unread) + "[-]"
		}
		sec := "no new updates"
		if len(c.StatusFrom) > 0 {
			sec = strings.Join(c.StatusFrom, ", ")
		}
		return main, "  " + tview.Escape(clean(sec))
	}
	if c.Unread > 0 {
		main += " " + fg(t.Unread) + "●" + fmt.Sprint(c.Unread) + "[-]"
	}
	return main, "  " + chatPreview(c)
}

// paints the open chat's two list rows with the panel colour (tview's list
// can only colour the first line of an item)
func tintSelectedChat(screen tcell.Screen) {
	if chatList == nil || currentReceiver.Id == "" {
		return
	}
	idx := -1
	for i, c := range chatItems {
		if c.Id == currentReceiver.Id {
			idx = i
			break
		}
	}
	offset, _ := chatList.GetOffset()
	if idx < offset {
		return
	}
	x0, y0, w, h := chatList.GetInnerRect()
	// the list's side padding is part of the row too
	x0, w = x0-1, w+2
	bg := panelColor()
	for row := 0; row < 2; row++ {
		y := y0 + (idx-offset)*2 + row
		if y >= y0+h {
			return
		}
		for x := x0; x < x0+w; x++ {
			r, comb, st, cw := screen.GetContent(x, y)
			screen.SetContent(x, y, r, comb, st.Background(bg))
			if cw == 2 {
				x++
			}
		}
	}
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

// toggles between the chat list and the input
func handleFocusContacts(ev *tcell.EventKey) *tcell.EventKey {
	ResetMsgSelection()
	if chatList.HasFocus() {
		app.SetFocus(textInput)
	} else {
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
		if currentReceiver.Id == "" || chatTab(currentReceiver) != activeTab {
			idx := chatList.GetCurrentItem()
			if idx >= 0 && idx < len(chatItems) {
				SetDisplayedChat(chatItems[idx])
			}
			return nil
		}
		syncListToOpenChat()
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
	stopAudio()
	select {
	case sessionManager.CommandChannel <- messages.Command{"disconnect", nil}:
	default:
	}
	kitty.clear()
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

// starts a reaction to the selected message
func handleMessageReact(ev *tcell.EventKey) *tcell.EventKey {
	hls := textView.GetHighlights()
	if len(hls) == 0 {
		return nil
	}
	for i := range curRegions {
		if curRegions[i].Id == hls[0] {
			m := curRegions[i]
			reactTo = &m
		}
	}
	replyTo = nil
	ResetMsgSelection()
	app.SetFocus(textInput)
	textInput.SetText("", true)
	updateInputMeta()
	return nil
}

// sends emoji as your reaction to reactTo ("" removes it) and leaves react mode
func sendReaction(emoji string) {
	if reactTo == nil {
		return
	}
	params := []string{reactTo.Id}
	if emoji != "" {
		params = append(params, emoji)
	}
	sessionManager.CommandChannel <- messages.Command{Name: "react", Params: params}
	reactTo = nil
	textInput.SetText("", true)
	updateInputMeta()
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
	if config.Config.Keymap.NextTab != "" {
		if err := keyBindings.Set(config.Config.Keymap.NextTab, handleNextTab); err != nil {
			PrintErrorMsg("next_tab:", err)
		}
	}
	if config.Config.Keymap.PrevTab != "" {
		if err := keyBindings.Set(config.Config.Keymap.PrevTab, handlePrevTab); err != nil {
			PrintErrorMsg("prev_tab:", err)
		}
	}
	if config.Config.Keymap.Redraw != "" {
		if err := keyBindings.Set(config.Config.Keymap.Redraw, func(ev *tcell.EventKey) *tcell.EventKey {
			syncScreen()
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
	if config.Config.Keymap.MessageSpeed != "" {
		if err := keysMessages.Set(config.Config.Keymap.MessageSpeed, func(ev *tcell.EventKey) *tcell.EventKey {
			cycleAudioSpeed()
			if hls := textView.GetHighlights(); len(hls) > 0 {
				inputMeta.SetText(selectionHints(hls[0]))
			}
			return nil
		}); err != nil {
			PrintErrorMsg("message_speed:", err)
		}
	}
	if config.Config.Keymap.MessageReact != "" {
		if err := keysMessages.Set(config.Config.Keymap.MessageReact, handleMessageReact); err != nil {
			PrintErrorMsg("message_react:", err)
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
	chatList.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev = handleChatListTabKeys(ev); ev == nil {
			return nil
		}
		return keysChatPanel.Capture(ev)
	})
}

// prints help to chat view
func PrintHelp() {
	var hb strings.Builder
	out := func(t string) { hb.WriteString(t) }
	defer func() { printCallout(hb.String(), config.T.Subtle) }()
	k := config.Config.Keymap
	cmd := config.Config.General.CmdPrefix
	out(helpSection("Keys", []helpRow{
		{keyLabel(k.NextChat) + " / " + keyLabel(k.PrevChat), "next / previous chat"},
		{keyLabel(k.NextTab), "next tab (Contacts, Groups, Channels, Status)"},
		{"1-4, ← →", "switch tabs from the chat list"},
		{"enter", "send"},
		{newLineKeys(), "new line"},
		{"↑ ↓", "move in the input"},
		{"shift+↑ ↓, pgup/pgdn", "scroll the chat"},
		{keyLabel(k.CommandBacklog), "load older messages"},
		{keyLabel(k.CommandRead), "mark the chat read (sends blue ticks)"},
		{keyLabel(k.FocusChats), "chat list ↔ input (enter or esc in the list: back to typing)"},
		{keyLabel(k.FocusMessages), "select a message (reply, open, …)"},
		{keyLabel(k.Redraw), "redraw the screen"},
		{keyLabel(k.CommandQuit), "quit"},
	}))
	out(helpSection("Selected message", []helpRow{
		{"↑ ↓  j k", "move"},
		{k.MessageOpen, "open attachment, play/stop audio"},
		{k.MessageSpeed, "voice note speed (1×, 1.5×, 2×)"},
		{k.MessageDownload, "download attachment"},
		{k.MessageShow, "show image"},
		{k.MessageUrl, "open link"},
		{k.MessageReply, "reply"},
		{k.MessageReact, "react (1-6 quick picks, or any emoji)"},
		{k.MessageInfo, "info"},
		{k.MessageRevoke, "delete for everyone"},
		{"esc", "back to the input"},
	}))
	if mouseEnabled {
		out(helpSection("Mouse", []helpRow{
			{"click", "open a chat or tab, select a message"},
			{"double-click", "open attachment, play/stop audio"},
			{"click a waveform", "play from there"},
			{"wheel", "scroll"},
			{selectKey() + "+drag", "select text"},
		}))
	}
	out("\n  " + fg(config.T.Accent) + cmd + "commands[-]" + fg(config.T.Muted) + " all commands  ·  " + fg(config.T.Accent) + "[-]" + fg(config.T.Accent) + cmd + "themes[-]" + fg(config.T.Muted) + " " + config.T.Name + "[-]\n")
	out("  " + fg(config.T.Muted) + tview.Escape(config.GetConfigFilePath()) + "[-]\n")
}

func PrintCommands() {
	var hb strings.Builder
	out := func(t string) { hb.WriteString(t) }
	defer func() { printCallout(hb.String(), config.T.Subtle) }()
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
		{c + "read", "mark as read, sending blue ticks  " + keyLabel(k.CommandRead)},
		{c + "upload <path>", "send a file"},
		{c + "sendimage <path>", "send an image"},
		{c + "sendvideo <path>", "send a video"},
		{c + "sendaudio <path>", "send audio"},
		{c + "stop", "stop the playing audio"},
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
		{c + "stickers", "draw stickers in the chat, or just label them"},
		{c + "images", "draw image previews in the chat, or just label them"},
		{c + "mouse", "toggle mouse (" + selectKey() + "+drag selects text while it is on)"},
	}))
	out("\n" + fg(config.T.Muted) + "  " + keyLabel(k.Copyuser) + " copies a user id, " + keyLabel(k.Pasteuser) + " pastes it[-]\n")
}

// called when text is entered by the user
func EnterCommand(key tcell.Key) {
	if reactTo != nil {
		sendReaction(strings.TrimSpace(sndTxt))
		return
	}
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
		_, validStyle := config.ReceiptStyles[name]
		if name != "off" && !validStyle {
			var b strings.Builder
			cur := config.Config.Ui.Receipts
			if _, ok := config.ReceiptStyles[cur]; !ok {
				cur = "off"
			}
			for _, n := range config.ReceiptStyleNames() {
				mark := "  "
				if n == cur {
					mark = fg(config.T.Accent) + "› [-]"
				}
				if n == "off" {
					b.WriteString(mark + n + "  " + fg(config.T.Muted) + "hidden[-]\n")
					continue
				}
				set := config.ReceiptStyles[n]
				b.WriteString(mark + n + "  " + fg(config.T.Muted) + set[0] + " sent  " + set[1] + " delivered  [-]" +
					fg(config.T.Accent) + set[2] + "[-]" + fg(config.T.Muted) + " read[-]\n")
			}
			printCallout(b.String()+fg(config.T.Muted)+cmdPrefix+"receipts <name>[-]", config.T.Subtle)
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
		config.Config.Ui.Mouse = mouseEnabled
		app.EnableMouse(mouseEnabled)
		if mouseEnabled {
			PrintText("mouse on: click a chat or message, double-click plays/opens, wheel scrolls; hold Option to select text")
		} else {
			PrintText("mouse off: select and copy text with the terminal")
		}
		textInput.SetText("", true)
		if err := config.SaveUi("mouse", fmt.Sprint(mouseEnabled)); err != nil {
			PrintError(fmt.Errorf("not saved: %v", err))
		}
		return
	}
	if sndTxt == cmdPrefix+"images" {
		config.Config.Ui.Images = !config.Config.Ui.Images
		textInput.SetText("", true)
		if currentReceiver.Id != "" && len(curRegions) > 0 {
			renderScreen(curRegions, hiddenCount)
		}
		if config.Config.Ui.Images {
			PrintText("image previews are drawn in the chat")
		} else {
			PrintText("images show as ▣ image")
		}
		if err := config.SaveUi("images", fmt.Sprint(config.Config.Ui.Images)); err != nil {
			PrintError(fmt.Errorf("not saved: %v", err))
		}
		return
	}
	if sndTxt == cmdPrefix+"stickers" {
		config.Config.Ui.Stickers = !config.Config.Ui.Stickers
		textInput.SetText("", true)
		if currentReceiver.Id != "" && len(curRegions) > 0 {
			renderScreen(curRegions, hiddenCount)
		}
		if config.Config.Ui.Stickers {
			PrintText("stickers are drawn in the chat")
		} else {
			PrintText("stickers show as ◇ sticker")
		}
		if err := config.SaveUi("stickers", fmt.Sprint(config.Config.Ui.Stickers)); err != nil {
			PrintError(fmt.Errorf("not saved: %v", err))
		}
		return
	}
	if sndTxt == cmdPrefix+"stop" {
		textInput.SetText("", true)
		if stopAudio() {
			PrintText("■ stopped")
			updateFooter()
		} else {
			PrintText("nothing is playing")
		}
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
	printCallout(fg(config.T.Muted)+txt+"[-]", config.T.Subtle)
}

// whether the last thing written to the message view was a callout, so the
// next one joins it instead of starting a new block
var lastCallout bool
var calloutLock sync.Mutex

func printCallout(text, bar string) {
	width := renderWidth
	if width <= 0 {
		width = 80
	}
	calloutLock.Lock()
	gap := !lastCallout
	lastCallout = true
	calloutLock.Unlock()
	body := callout(text, bar, width)
	if gap {
		body = "\n" + body
	}
	out(body)
}

// called whenever chat content is written, so the next callout starts fresh
func endCallout() {
	calloutLock.Lock()
	lastCallout = false
	calloutLock.Unlock()
}

// prints an error to the TextView
func PrintError(err error) {
	if err == nil {
		return
	}
	printCallout(errorLine(tview.Escape(err.Error())), config.T.Err)
}

// prints an error to the TextView
func PrintErrorMsg(text string, err error) {
	if err == nil {
		return
	}
	printCallout(errorLine(text+" "+tview.Escape(err.Error())), config.T.Err)
}

// prints an image attachment to the TextView (by message id)
func PrintImage(path string) {
	if art := kittyFileArt(path); art != "" {
		endCallout()
		out("\n" + art + "\n")
		textView.ScrollToEnd()
		return
	}
	var err error
	cmdParts := strings.Fields(config.Config.General.ShowCommand)
	if len(cmdParts) == 0 || !commandExists(cmdParts[0]) {
		// no (or no installed) show_command: draw it ourselves
		if art, err := fullImageArt(path); err == nil {
			endCallout()
			out("\n" + art + "\n")
			textView.ScrollToEnd()
		} else {
			PrintError(err)
		}
		return
	}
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
			endCallout()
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
	var hints []string
	if s := audioStatus(); s != "" {
		hints = append(hints, s, hint(cmd+"stop", ""))
	}
	footerLeft.SetText(joinHints(append(hints,
		hint("tab", "chats"),
		hint(keyLabel(k.NextTab), "tabs"),
		hint("⇧↑↓", "scroll"),
		hint(keyLabel(k.CommandBacklog), "history"),
		hint(cmd+"help", ""),
	)...))
	t := config.T
	state := fg(t.Err) + "●[-] " + fg(t.Muted) + "offline[-]"
	if lastStatus.Connected {
		state = fg(t.Ok) + "●[-] " + fg(t.Muted) + "online[-]"
	}
	footerRight.SetText(state + fg(t.Subtle) + "  ·  [-]" + fg(t.Muted) + t.Name + "[-]")
}

// sets the current chat, loads text from storage to TextView
func SetDisplayedChat(wid messages.Chat) {
	prevId := currentReceiver.Id
	if wid.Id == messages.STATUSSUFFIX {
		statusNewIds = map[string]bool{} // what's new is decided afresh each time
	}
	currentReceiver = wid
	replyTo = nil
	tabLast[chatTab(wid)] = wid.Id
	if t := chatTab(wid); t != activeTab && wid.Id != "" {
		activeTab = t
		rebuildChatList(false)
	}
	syncScreen() // repaint fully: clears anything a wide character left behind
	textView.Highlight()
	textView.Clear()
	endCallout()
	updateHeader()
	name := chatName(wid)
	if wid.Id == messages.STATUSSUFFIX {
		k := config.Config.Keymap
		textInput.SetPlaceholder(keyLabel(k.FocusMessages) + " selects a status, " + k.MessageReply + " replies to it")
	} else {
		textInput.SetPlaceholder("Message " + name + "…")
	}
	updateInputMeta()
	markChatSelected(prevId, wid.Id)
	sessionManager.SelectChat(currentReceiver.Id)
}

// refreshes the old and new open chat's list entries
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

// the line each message on screen starts on, as of the last renderScreen
var messageRows map[string]int

// draws the open chat again after an image arrived, which can change the
// height of messages: whoever is reading further up stays at the same message
func rerenderInPlace() {
	row, _ := textView.GetScrollOffset()
	end := atBottom() && currentReceiver.Id != messages.STATUSSUFFIX
	top, topRow := "", -1
	for id, r := range messageRows {
		if r <= row && r > topRow {
			top, topRow = id, r
		}
	}
	renderScreen(curRegions, hiddenCount)
	if end || len(textView.GetHighlights()) > 0 {
		return
	}
	if r, ok := messageRows[top]; ok {
		row += r - topRow
	}
	textView.ScrollTo(row, 0)
}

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
	if currentReceiver.Id == messages.STATUSSUFFIX {
		feed, shown := renderStatusFeed(msgs, width)
		b.WriteString(feed)
		msgs = shown
	} else {
		b.WriteString(renderMessages(msgs, width))
	}
	sel := textView.GetHighlights()
	textView.Clear()
	endCallout()
	textView.SetText(b.String())
	messageRows = regionRows(b.String())
	// keep a selected message selected (and in view) across redraws
	if len(sel) > 0 {
		textView.Highlight(sel...)
		textView.ScrollToHighlight()
	} else if currentReceiver.Id == messages.STATUSSUFFIX {
		textView.ScrollToBeginning() // the feed reads top down, new first
	} else {
		textView.ScrollToEnd()
	}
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
		if currentReceiver.Id == messages.STATUSSUFFIX {
			renderScreen(curRegions, hiddenCount) // the feed is grouped, not appended to
			return
		}
		follow := atBottom()
		endCallout()
		out(renderMessage(prev, &msg, width))
		if follow {
			textView.ScrollToEnd()
		}
	})
}

func (u UiHandler) NewScreen(all []messages.Message) {
	go app.QueueUpdateDraw(func() {
		msgs, hidden, row, keep := screenWindow(all)
		all = nil
		if len(msgs) == 0 {
			textView.Clear()
			endCallout()
			curRegions = nil
			if currentReceiver.Id == "" {
				PrintHelp()
			} else {
				PrintText("no messages yet  ·  " + keyLabel(config.Config.Keymap.CommandBacklog) + " asks your phone for older ones")
			}
			return
		}
		renderScreen(msgs, hidden)
		if keep && len(textView.GetHighlights()) == 0 {
			textView.ScrollTo(row, 0)
		}
	})
}

// whether the message view shows its last line
func atBottom() bool {
	row, _ := textView.GetScrollOffset()
	return row+textViewHeight() >= textView.GetWrappedLineCount()
}

// picks which messages of a chat to draw (UI goroutine only). Big groups can
// hold thousands of messages: only the latest ones are drawn so switching
// chats stays instant. When the chat on screen is redrawn (a receipt, a
// reaction, synced history, a new message) while scrolled up, the drawing
// starts at the same message as before and keep says to restore row, so the
// view doesn't move.
func screenWindow(all []messages.Message) (msgs []messages.Message, hidden, row int, keep bool) {
	if max := config.Config.General.MaxDisplayMessages; max > 0 && len(all) > max {
		hidden = len(all) - max
	}
	if len(all) > 0 && len(curRegions) > 0 && curRegions[0].ChatId == all[0].ChatId && !atBottom() {
		first := curRegions[0].Id
		for i := range all {
			if all[i].Id == first {
				hidden, keep = i, true
				row, _ = textView.GetScrollOffset()
				break
			}
		}
	}
	// a copy, so the whole chat handed in can be freed
	msgs = append([]messages.Message(nil), all[hidden:]...)
	return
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
		// the status feed is pinned to the top
		for i, c := range ids {
			if c.Id == messages.STATUSSUFFIX && i > 0 {
				pinned := append([]messages.Chat{c}, ids[:i]...)
				ids = append(pinned, ids[i+1:]...)
				break
			}
		}
		allChats = ids
		for _, c := range ids {
			// refresh the open chat (name, unread count)
			if c.Id == currentReceiver.Id {
				currentReceiver = c
			}
		}
		rebuildChatList(true)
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
	if quickLook(path) {
		return
	}
	open.Run(path)
}

// on macOS videos open in QuickTime Player instead of the TV app (Quick
// Look's qlmanage crashes on videos on current macOS)
func quickLook(path string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".mov", ".3gp":
	default:
		return false
	}
	return exec.Command("open", "-a", "QuickTime Player", path).Run() == nil
}

// redraws the open chat once newly downloaded stickers are in (batched)
var stickerRedraw sync.Mutex
var stickerRedrawPending bool

func (u UiHandler) StickerReady(chatId string) {
	stickerRedraw.Lock()
	if stickerRedrawPending {
		stickerRedraw.Unlock()
		return
	}
	stickerRedrawPending = true
	stickerRedraw.Unlock()
	time.AfterFunc(300*time.Millisecond, func() {
		stickerRedraw.Lock()
		stickerRedrawPending = false
		stickerRedraw.Unlock()
		app.QueueUpdateDraw(func() {
			// stickers of the open chat; others are drawn when it opens
			if len(curRegions) > 0 {
				rerenderInPlace()
			}
		})
	})
}

// a photo was fetched: sharpen its preview, or draw it if there was none
func (u UiHandler) PhotoReady(id, chatId string) {
	go app.QueueUpdateDraw(func() {
		if !kitty.refresh(id + "@") {
			u.StickerReady(chatId)
		}
	})
}

func (u UiHandler) PlayAudio(msg messages.Message, path string) {
	playMessageAudio(msg, path)
}

func (u UiHandler) SetStatus(status messages.SessionStatus) {
	go app.QueueUpdateDraw(func() {
		UpdateStatusBar(status)
	})
}

func (u UiHandler) GetWriter() io.Writer {
	endCallout() // raw output (the QR code) follows
	return textView
}

// the modifier that makes the terminal select text despite the mouse capture
func selectKey() string {
	if runtime.GOOS == "darwin" {
		return "option"
	}
	return "shift"
}

// keys that add a new line in the input (Alt+Enter is fullscreen in
// Windows Terminal)
func newLineKeys() string {
	switch runtime.GOOS {
	case "darwin":
		return "option+enter, ctrl+j"
	case "windows":
		return "ctrl+j"
	}
	return "alt+enter, ctrl+j"
}
