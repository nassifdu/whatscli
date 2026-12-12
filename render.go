package main

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/mattn/go-runewidth"
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
)

// Rendering in the style of agent CLIs: no boxes, one accent, muted
// secondary text, and messages grouped under the sender's name.

const groupGap = 5 * 60 // seconds between messages that still share a header

// fg returns an opening colour tag for a theme colour
func fg(c string) string {
	return "[" + config.Tag(c) + "]"
}

// stable colour per sender, picked from the theme's sender palette
func senderColor(id string) string {
	pal := config.T.Senders
	if len(pal) == 0 {
		return config.T.Accent2
	}
	h := fnv.New32a()
	h.Write([]byte(id))
	return pal[h.Sum32()%uint32(len(pal))]
}

func dayLabel(t time.Time) string {
	now := time.Now()
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return "Today"
	}
	yest := now.AddDate(0, 0, -1)
	if y, m, d := yest.Date(); y1 == y && m1 == m && d1 == d {
		return "Yesterday"
	}
	if y1 == y2 {
		return t.Format("Mon 2 Jan")
	}
	return t.Format("2 Jan 2006")
}

func sameDay(a, b uint64) bool {
	ta, tb := time.Unix(int64(a), 0), time.Unix(int64(b), 0)
	return ta.Format("2006-01-02") == tb.Format("2006-01-02")
}

// a centred dim rule with a label: ──────── Today ────────
func dayRule(label string, width int) string {
	return labelRule(label, width, config.T.Subtle, config.T.Muted)
}

// marks where the unread messages start, with the key that marks them read
func unreadRule(n int, width int) string {
	label := fmt.Sprintf("%d unread · %s", n, keyLabel(config.Config.Keymap.CommandRead))
	return labelRule(label, width, config.T.Unread, config.T.Unread)
}

func labelRule(label string, width int, ruleColor, labelColor string) string {
	label = " " + label + " "
	side := (width - uniseg.StringWidth(label)) / 2
	if side < 2 {
		side = 2
	}
	if side > 24 {
		side = 24
	}
	pad := strings.Repeat(" ", (width-2*side-uniseg.StringWidth(label))/2)
	if width-2*side-uniseg.StringWidth(label) < 0 {
		pad = ""
	}
	rule := strings.Repeat("─", side)
	return fg(ruleColor) + pad + rule + fg(labelColor) + label + fg(ruleColor) + rule + "[-]"
}

var mediaLabels = map[messages.MessageKind][2]string{
	messages.MessageKindImage:    {"▣", "image"},
	messages.MessageKindVideo:    {"▶", "video"},
	messages.MessageKindAudio:    {"♪", "audio"},
	messages.MessageKindDocument: {"▤", "document"},
	messages.MessageKindSticker:  {"◇", "sticker"},
}

// strips the "[IMAGE] " style prefix the session manager adds to media text
func stripMediaPrefix(text string) string {
	for _, p := range []string{"[IMAGE]", "[VIDEO]", "[AUDIO]", "[DOCUMENT]", "[STICKER]", "[FILE]"} {
		if strings.HasPrefix(text, p) {
			return strings.TrimSpace(strings.TrimPrefix(text, p))
		}
	}
	return text
}

// message body as tagged text (before wrapping)
func messageBody(msg *messages.Message) string {
	if m, ok := mediaLabels[msg.Kind]; ok {
		rest := tview.Escape(clean(stripMediaPrefix(msg.Text)))
		label := fg(config.T.Accent2) + m[0] + " " + m[1] + "[-]"
		if rest != "" {
			return label + "  " + rest
		}
		return label
	}
	if msg.Text == "[message revoked]" {
		return fg(config.T.Muted) + "[::i]message deleted[::I][-]"
	}
	return tview.Escape(clean(msg.Text))
}

// tview lays text out with uniseg's widths but tcell, which writes the cells,
// uses go-runewidth's. Where they disagree the terminal row shifts and leaves
// stray characters (a doubled │ next to the chat list). So:
//   - the emoji variation selector (U+FE0F, as in ❤️) is dropped
//   - flags (🇧🇷: 2 columns to tview and the terminal, 1 to tcell) become
//     their country letters, BR
//   - characters that are invisible on their own (zero-width space, word
//     joiner, BOM) go: terminals do not agree on drawing them
//   - anything else that disagrees (⸻) becomes a one-column stand-in
func clean(s string) string {
	s = strings.ReplaceAll(s, "\uFE0F", "")
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	var b strings.Builder
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		rs := g.Runes()
		if isRegional(rs[0]) {
			for _, r := range rs {
				if isRegional(r) {
					b.WriteRune('A' + (r - 0x1F1E6))
				}
			}
			continue
		}
		w := g.Width()
		if rs[0] == '\n' || rs[0] == '\t' {
			b.WriteString(g.Str())
			continue
		}
		if w == 0 {
			continue // invisible on its own (zero-width space, BOM, joiners): drop it
		}
		if w == 1 && len(rs) > 1 && strings.ContainsRune(g.Str(), '\u200D') {
			// ❤‍🔥 🏳‍🌈: joined emoji starting with a narrow character are one
			// column to tview and tcell but two in the terminal; unjoined,
			// their parts (❤🔥) measure the same everywhere
			b.WriteString(clean(strings.ReplaceAll(g.Str(), "\u200D", "")))
			continue
		}
		if w == 1 && hasSkinTone(rs) {
			// ✌🏿 ☝🏽 ✍🏾: one column to tview and tcell, but terminals draw
			// them as a two-column emoji; without the tone they stay narrow
			for _, r := range rs {
				if !isSkinTone(r) {
					b.WriteRune(r)
				}
			}
			continue
		}
		if w == runewidth.RuneWidth(rs[0]) {
			b.WriteString(g.Str())
			continue
		}
		switch {
		case unicode.Is(unicode.Pd, rs[0]):
			b.WriteString("—")
		default:
			b.WriteString("□")
		}
	}
	return b.String()
}

func isRegional(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

func isSkinTone(r rune) bool { return r >= 0x1F3FB && r <= 0x1F3FF }

func hasSkinTone(rs []rune) bool {
	for _, r := range rs {
		if isSkinTone(r) {
			return true
		}
	}
	return false
}

// cuts a plain string to at most w screen columns, adding … when cut
func truncate(s string, w int) string {
	if uniseg.StringWidth(s) <= w {
		return s
	}
	out, used := "", 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		cw := g.Width()
		if used+cw > w-1 {
			break
		}
		out += g.Str()
		used += cw
	}
	return out + "…"
}

func showReceipts() bool {
	_, ok := config.ReceiptStyles[config.Config.Ui.Receipts]
	return ok
}

// one-column delivery mark for your own messages
func statusMark(st messages.MessageStatus) string {
	t := config.T
	set, ok := config.ReceiptStyles[config.Config.Ui.Receipts]
	if !ok {
		set = config.ReceiptStyles["circles"]
	}
	switch st {
	case messages.StatusPending:
		return fg(t.Muted) + "◌[-]"
	case messages.StatusSent:
		return fg(t.Muted) + set[0] + "[-]"
	case messages.StatusDelivered:
		// checks only differ by colour, so delivered is brighter than sent
		if set[0] == set[1] {
			return fg(t.Fg) + set[1] + "[-]"
		}
		return fg(t.Muted) + set[1] + "[-]"
	case messages.StatusRead, messages.StatusPlayed:
		return fg(t.Accent) + set[2] + "[-]"
	}
	return " "
}

// background tag for your own message blocks ("" when the theme has none)
func panelBg() string {
	if config.T.Panel == "" {
		return ""
	}
	return "[:" + config.T.Panel + "]"
}

// one line of a message block: plain for others; for your own messages a
// tinted panel with an accent bar, padded to the full width
func blockLine(mine bool, content string, width int) string {
	if !mine {
		return content + "\n"
	}
	pad := width - 2 - tview.TaggedStringWidth(content)
	if pad < 0 {
		pad = 0
	}
	return panelBg() + fg(config.T.Me) + "┃[-] " + content + strings.Repeat(" ", pad) + "[-:-]\n"
}

// renders one message; prev is the message shown just before it (or nil)
func renderMessage(prev, msg *messages.Message, width int) string {
	return renderMessageAfter(prev, msg, width, "")
}

// rule, if set, goes above the message (after a day change's rule)
func renderMessageAfter(prev, msg *messages.Message, width int, rule string) string {
	var b strings.Builder
	t := config.T
	mine := msg.FromMe
	newDay := prev == nil || !sameDay(prev.Timestamp, msg.Timestamp)
	if newDay {
		if prev != nil {
			b.WriteString("\n")
		}
		b.WriteString(dayRule(dayLabel(time.Unix(int64(msg.Timestamp), 0)), width))
		b.WriteString("\n")
	}
	if rule != "" {
		if !newDay {
			b.WriteString("\n")
		}
		b.WriteString(rule + "\n")
	}
	newGroup := newDay || rule != "" || prev.FromMe != msg.FromMe || prev.ContactId != msg.ContactId ||
		msg.Timestamp > prev.Timestamp+groupGap
	stamp := time.Unix(int64(msg.Timestamp), 0).Format("15:04")
	if newGroup {
		b.WriteString("\n")
		if mine {
			b.WriteString(blockLine(true, fg(t.Me)+"[::b]You[::B][-] "+fg(t.Muted)+stamp+"[-]", width))
		} else {
			name := senderName(msg)
			b.WriteString(fg(senderColor(msg.ContactId)) + "[::b]" + tview.Escape(name) + "[::B][-] " + fg(t.Muted) + stamp + "[-]\n")
		}
	}
	receipts := mine && showReceipts()
	// your own messages: bar + space (plus 1-column delivery mark + space when
	// receipts are enabled); other people's start at the left edge under their name
	inner := width - 1
	ind := ""
	if mine {
		if receipts {
			inner = width - 5
			ind = "  "
		} else {
			inner = width - 3
		}
	}
	if inner < 10 {
		inner = 10
	}
	if msg.Forwarded {
		b.WriteString(blockLine(mine, ind+fg(t.Muted)+"[::i]↪ forwarded[::I][-]", width))
	}
	if msg.QuotedId != "" {
		name := clean(msg.QuotedName)
		if name == "" {
			name = "message"
		}
		quote := clean(strings.Join(strings.Fields(stripMediaPrefix(msg.QuotedText)), " "))
		room := inner - uniseg.StringWidth(name) - 3
		if room < 4 {
			room = 4
		}
		b.WriteString(blockLine(mine, ind+fg(t.Subtle)+"│[-] "+fg(senderColor(msg.QuotedSender))+tview.Escape(name)+"[-] "+
			fg(t.Muted)+"[::i]"+tview.Escape(truncate(quote, room))+"[::I][-]", width))
	}
	// a reply continues the quote: └ before its first line, its other lines
	// indented to match
	reply := msg.QuotedId != ""
	wrapAt := inner
	if reply {
		wrapAt -= 2
	}
	body := messageBody(msg)
	if msg.Kind == messages.MessageKindSticker {
		if art := stickerArt(msg, wrapAt); art != "" {
			body = art
		}
	}
	if msg.Kind == messages.MessageKindAudio {
		body = audioBody(msg, wrapAt)
	}
	if msg.Kind == messages.MessageKindImage {
		if art := imageArt(msg, wrapAt); art != "" {
			body = art
			if caption := tview.Escape(clean(stripMediaPrefix(msg.Text))); caption != "" {
				body += "\n" + caption
			}
		}
	}
	first := true
	paras := strings.Split(body, "\n")
	for i, para := range paras {
		lines := tview.WordWrap(para, wrapAt)
		if len(lines) == 0 {
			lines = []string{""}
		}
		for j, line := range lines {
			gutter := ind
			if receipts && first {
				gutter = statusMark(msg.Status) + " "
			}
			if reply {
				if first {
					gutter += fg(t.Subtle) + "└[-] "
				} else {
					gutter += "  "
				}
			}
			content := gutter + strings.TrimRight(line, " ")
			if first {
				content = gutter + `["` + msg.Id + `"]` + strings.TrimRight(line, " ")
			}
			last := i == len(paras)-1 && j == len(lines)-1
			if last {
				content += `[""]`
			}
			b.WriteString(blockLine(mine, content, width))
			first = false
		}
	}
	if r := reactionsLine(msg); r != "" {
		pad := ind
		if reply {
			pad += "  "
		}
		b.WriteString(blockLine(mine, pad+r, width))
	}
	return b.String()
}

// "👍 2  ❤ 1" under a message; counts you are part of are in the accent colour
func reactionsLine(msg *messages.Message) string {
	if len(msg.Reactions) == 0 {
		return ""
	}
	type group struct {
		emoji string
		n     int
		mine  bool
	}
	var groups []*group
	byEmoji := map[string]*group{}
	// stable order: by count, then emoji
	whos := make([]string, 0, len(msg.Reactions))
	for who := range msg.Reactions {
		whos = append(whos, who)
	}
	sort.Strings(whos)
	for _, who := range whos {
		e := clean(msg.Reactions[who])
		if e == "" {
			continue
		}
		g := byEmoji[e]
		if g == nil {
			g = &group{emoji: e}
			byEmoji[e] = g
			groups = append(groups, g)
		}
		g.n++
		g.mine = g.mine || who == "me"
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].n > groups[j].n })
	t := config.T
	// each reaction in a small tinted pill: the panel colour under other
	// people's messages, a step lighter on your own (which sit on the panel)
	pill, under := t.Panel, "-"
	if msg.FromMe {
		pill = t.Subtle
		if t.Panel != "" {
			under = config.Tag(t.Panel)
		}
	}
	if pill == "" {
		pill = t.Subtle
	}
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		c := t.Muted
		if g.mine {
			c = t.Accent
		}
		parts = append(parts, "[:"+config.Tag(pill)+"] "+tview.Escape(g.emoji)+" "+fg(c)+fmt.Sprint(g.n)+"[-] [:"+under+"]")
	}
	return strings.Join(parts, " ")
}

func renderMessages(msgs []messages.Message, width int) string {
	var b strings.Builder
	first, unread := -1, 0
	for i := range msgs {
		if msgs[i].Unread && !msgs[i].FromMe {
			if first < 0 {
				first = i
			}
			unread++
		}
	}
	for i := range msgs {
		var prev *messages.Message
		if i > 0 {
			prev = &msgs[i-1]
		}
		rule := ""
		if i == first {
			rule = unreadRule(unread, width)
		}
		b.WriteString(renderMessageAfter(prev, &msgs[i], width, rule))
	}
	return b.String()
}

// System output (help, command results, errors) goes in a callout: a thin
// bar down the left, unlike the heavy ┃ and tinted panel of your messages.
// Consecutive callouts join into one.
func callout(text, bar string, width int) string {
	if width <= 0 {
		width = 80
	}
	var b strings.Builder
	for _, line := range strings.Split(strings.Trim(text, "\n"), "\n") {
		wrapped := tview.WordWrap(line, width-2)
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		for _, w := range wrapped {
			b.WriteString(fg(bar) + "▎[-] " + strings.TrimRight(w, " ") + "\n")
		}
	}
	return b.String()
}

// a system line: · connecting…
func systemLine(txt string) string {
	return fg(config.T.Muted) + "· " + txt + "[-]"
}

func errorLine(txt string) string {
	return fg(config.T.Err) + "✗ " + txt + "[-]"
}

// help rows: key in accent, description muted, aligned
type helpRow struct{ key, desc string }

func helpSection(title string, rows []helpRow) string {
	var b strings.Builder
	b.WriteString("\n" + fg(config.T.Fg) + "[::b]" + title + "[::B][-]\n")
	w := 0
	for _, r := range rows {
		if l := uniseg.StringWidth(r.key); l > w {
			w = l
		}
	}
	for _, r := range rows {
		pad := strings.Repeat(" ", w-uniseg.StringWidth(r.key)+2)
		b.WriteString("  " + fg(config.T.Accent) + tview.Escape(r.key) + "[-]" + pad + fg(config.T.Muted) + tview.Escape(r.desc) + "[-]\n")
	}
	return b.String()
}

// key hint for the footer: key in accent, label muted
func hint(key, label string) string {
	return fg(config.T.Accent) + key + "[-] " + fg(config.T.Muted) + label + "[-]"
}

func joinHints(h ...string) string {
	return strings.Join(h, fg(config.T.Subtle)+"  ·  [-]")
}

// lower-cases cbind key names for display: "Ctrl+b" -> "^b"
func keyLabel(k string) string {
	if strings.HasPrefix(k, "Ctrl+") {
		return "^" + strings.ToLower(strings.TrimPrefix(k, "Ctrl+"))
	}
	return strings.ToLower(k)
}

func chatSubtitle(c messages.Chat) string {
	switch {
	case c.Id == messages.STATUSSUFFIX:
		return "last 24 hours"
	case strings.HasSuffix(c.Id, "@broadcast"):
		return "broadcast list"
	case c.IsGroup && c.IsCommunity:
		return "community"
	case c.IsGroup:
		return "group"
	case strings.HasSuffix(c.Id, "@newsletter"):
		return "channel"
	case strings.HasSuffix(c.Id, messages.CONTACTSUFFIX):
		return "+" + strings.TrimSuffix(c.Id, messages.CONTACTSUFFIX)
	}
	return "contact"
}

// names like "." or "~" say nothing: prefer the full name then
func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// display name for a chat; falls back to the id without its @server part
func chatName(c messages.Chat) string {
	if c.Id == messages.STATUSSUFFIX {
		return "Status"
	}
	if c.Name != "" && !strings.Contains(c.Name, "@") {
		return clean(c.Name)
	}
	id := c.Id
	if i := strings.Index(id, "@"); i >= 0 {
		id = id[:i]
	}
	if strings.HasSuffix(c.Id, messages.CONTACTSUFFIX) {
		return "+" + id
	}
	return id
}

// one-line preview of a chat's last message for the chat list
func chatPreview(c messages.Chat) string {
	if c.Preview == "" {
		return tview.Escape(chatSubtitle(c))
	}
	p := strings.Join(strings.Fields(clean(stripMediaPrefix(c.Preview))), " ")
	if p == "" { // media without a caption
		for _, m := range mediaLabels {
			if strings.HasPrefix(c.Preview, "["+strings.ToUpper(m[1])+"]") {
				p = m[0] + " " + m[1]
			}
		}
	}
	if c.PreviewFromMe {
		p = "you: " + p
	}
	return tview.Escape(p)
}

// "12345:26@lid" → "12345" (the user part of a JID, without device)
func bareID(s string) string {
	if i := strings.IndexAny(s, ":@"); i >= 0 {
		return s[:i]
	}
	return s
}

// a voice note: ▶, its waveform in braille (two of WhatsApp's points per
// column, four dot heights) and its length. While it plays the icon is ■,
// the played part of the waveform is in the accent colour and the time
// counts up. Audio files get a ♪ line with their name above.
func audioBody(msg *messages.Message, width int) string {
	t := config.T
	a := msg.RawMessage.GetAudioMessage()
	dur := float64(a.GetSeconds())
	pos, playing := audioPosition(msg.Id)
	tail := ""
	if dur > 0 {
		tail = clock(dur)
	}
	if playing {
		tail = fg(t.Accent) + clock(pos) + "[-]"
		if dur > 0 {
			tail += fg(t.Muted) + " / " + clock(dur) + "[-]"
		}
		if audioSpeed != 1 {
			tail += fg(t.Muted) + "  " + speedLabel() + "[-]"
		}
	} else {
		tail = fg(t.Muted) + tail + "[-]"
	}
	n := 32
	if room := width - 3 - 2 - 18; n > room {
		n = room
	}
	if n < 8 {
		n = 8
	}
	played := 0
	if playing && dur > 0 {
		played = int(float64(n)*pos/dur + 0.5)
	}
	icon := fg(t.Accent2) + "▶[-]"
	if playing {
		icon = fg(t.Accent) + "■[-]"
	}
	wave := brailleWave(a.GetWaveform(), n)
	line := icon + "  " + fg(t.Accent) + string(wave[:played]) + "[-]" + fg(t.Muted) + string(wave[played:]) + "[-]  " + tail
	if a != nil && !a.GetPTT() {
		name := msg.FileName
		if name == "" {
			name = "audio file"
		}
		return fg(t.Accent2) + "♪[-] " + tview.Escape(clean(name)) + "\n" + line
	}
	return line
}

// n braille columns from WhatsApp's waveform (values 0-100); a flat line
// when there is none
func brailleWave(w []byte, n int) []rune {
	left := [5]rune{0, 0x40, 0x44, 0x46, 0x47}
	right := [5]rune{0, 0x80, 0xA0, 0xB0, 0xB8}
	level := func(i int) int { // sample i of 2n
		if len(w) == 0 {
			return 1
		}
		a, b := i*len(w)/(2*n), (i+1)*len(w)/(2*n)
		if b <= a {
			b = a + 1
		}
		sum := 0
		for _, v := range w[a:b] {
			sum += int(v)
		}
		l := (sum*4/(b-a) + 50) / 100
		if l < 1 {
			l = 1
		}
		if l > 4 {
			l = 4
		}
		return l
	}
	out := make([]rune, n)
	for i := range out {
		out[i] = 0x2800 + left[level(2*i)] + right[level(2*i+1)]
	}
	return out
}
