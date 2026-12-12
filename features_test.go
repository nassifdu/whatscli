package main

import (
	"github.com/gdamore/tcell/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
)

// every grapheme clean() leaves must have the same width for tview (uniseg)
// and tcell (go-runewidth), or the row shifts on screen
func TestCleanWidthsAgree(t *testing.T) {
	in := "Boa noite 💚💛🇧🇷! \u200c\xef\xbb\xbf\u200bESPALHE ⸻ word\u2060joiner 👍🏽 👨‍👩‍👧 ❤️ é 🇧"
	out := clean(in)
	g := uniseg.NewGraphemes(out)
	for g.Next() {
		if g.Width() != runewidth.RuneWidth(g.Runes()[0]) {
			t.Errorf("%q: uniseg %d, runewidth %d", g.Str(), g.Width(), runewidth.RuneWidth(g.Runes()[0]))
		}
	}
	for _, want := range []string{"BR!", "ESPALHE", "👍🏽", "👨‍👩‍👧", "é", " B"} {
		if !strings.Contains(out, want) {
			t.Errorf("clean(%q) = %q, missing %q", in, out, want)
		}
	}
}

var tagRe = regexp.MustCompile(`\[("[^"]*"|[a-zA-Z0-9#:\-_]*)\]`)

// text without tview tags
func plain(s string) string {
	return tagRe.ReplaceAllString(s, "")
}

func TestReplyAndReactions(t *testing.T) {
	config.ApplyTheme("miasma")
	msg := &messages.Message{Id: "m1", ContactShort: "Ana", Timestamp: 1000, Text: "first line of a reply that is long enough to wrap around",
		Kind: messages.MessageKindText, QuotedId: "q", QuotedName: "Bo", QuotedText: "the question",
		Reactions: map[string]string{"me": "❤️", "a@lid": "❤️", "b@lid": "😂"}}
	out := plain(renderMessage(nil, msg, 40))
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	var quote, first, cont, react int = -1, -1, -1, -1
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "│ Bo the question"):
			quote = i
		case strings.HasPrefix(l, "└ first line"):
			first = i
		case strings.HasPrefix(l, "  ") && first >= 0 && cont < 0:
			cont = i
		case strings.Contains(l, "❤ 2") && strings.Contains(l, "😂 1"):
			react = i
		}
	}
	if quote < 0 || first != quote+1 || cont != first+1 || react < 0 {
		t.Fatalf("bad reply layout (quote %d, first %d, cont %d, react %d):\n%s", quote, first, cont, react, out)
	}
}

func TestCalloutBarsEveryLine(t *testing.T) {
	config.ApplyTheme("miasma")
	out := plain(callout("title\n\nsome text that will certainly need to wrap at this width", config.T.Subtle, 24))
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if !strings.HasPrefix(l, "▎") {
			t.Errorf("line without bar: %q\n%s", l, out)
		}
		if uniseg.StringWidth(l) > 24 {
			t.Errorf("line wider than 24: %q", l)
		}
	}
}

func TestStickerHalfBlocks(t *testing.T) {
	config.ApplyTheme("miasma")
	px := &stickerPixels{size: 4, w: 4, h: 4, rgba: make([]byte, 4*4*4)}
	// top-left pixel opaque red, the one below it transparent
	copy(px.rgba[0:4], []byte{255, 0, 0, 255})
	art := halfBlocks(px, false)
	lines := strings.Split(art, "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 rows for 4px, got %d", len(lines))
	}
	if !strings.HasPrefix(lines[0], "[#ff0000:-]▀") {
		t.Errorf("first cell: %q", lines[0])
	}
	if w := tview.TaggedStringWidth(lines[0]); w != 4 {
		t.Errorf("row width %d, want 4", w)
	}
}

// uniseg v0.4.7 made every emoji with a skin tone a forced line break (the
// reaction count dropped to the next line, and "yes ✌🏿" got an extra blank
// line); third_party/uniseg carries the fix
func TestSkinToneDoesNotBreakLine(t *testing.T) {
	s := tcell.NewSimulationScreen("UTF-8")
	s.Init()
	s.SetSize(20, 3)
	tv := tview.NewTextView().SetWordWrap(true)
	tv.SetText("👍🏿 1 and ✌🏿 more")
	tv.SetRect(0, 0, 20, 3)
	tv.Draw(s)
	s.Show()
	cells, w, _ := s.GetContents()
	var second strings.Builder
	for x := 0; x < w; x++ {
		second.WriteString(string(cells[w+x].Runes))
	}
	if strings.TrimSpace(second.String()) != "" {
		t.Fatalf("line broke early, second row: %q", second.String())
	}
}

func TestSkinToneDroppedOnlyFromNarrowEmoji(t *testing.T) {
	if got := clean("yes ✌🏿 👍🏿"); got != "yes ✌ 👍🏿" {
		t.Fatalf("got %q", got)
	}
}

func TestReactionPills(t *testing.T) {
	config.ApplyTheme("miasma")
	m := &messages.Message{Id: "x", Reactions: map[string]string{"me": "👍", "a@lid": "😂"}}
	r := reactionsLine(m)
	if !strings.Contains(r, "[:"+config.T.Panel+"] ") || plain(r) != " 😂 1   👍 1 " && plain(r) != " 👍 1   😂 1 " {
		t.Fatalf("pills: %q -> %q", r, plain(r))
	}
}

func TestNarrowZWJSequenceSplit(t *testing.T) {
	for in, want := range map[string]string{
		"kkk ❤️‍\U0001F525❤️‍\U0001F525": "kkk ❤\U0001F525❤\U0001F525",
		"\U0001F468‍\U0001F469‍\U0001F467":                    "\U0001F468‍\U0001F469‍\U0001F467", // wide family stays joined
	} {
		got := clean(in)
		if got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
		if uniseg.StringWidth(got) != runewidth.StringWidth(got) {
			t.Errorf("%q: widths disagree", got)
		}
	}
}
