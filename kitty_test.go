package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

func testKitty(t *testing.T, w io.Writer) {
	old := kitty
	kitty = newKittyStore()
	kitty.on, kitty.cellW, kitty.cellH, kitty.w = true, 10, 20, w
	kitty.async = func(f func()) { f() }
	kitty.queue = func(f func()) { f() }
	t.Cleanup(func() { kitty = old })
}

func TestKittyWanted(t *testing.T) {
	for _, c := range []struct {
		mode string
		env  map[string]string
		want bool
	}{
		{"auto", map[string]string{"TERM_PROGRAM": "ghostty"}, true},
		{"auto", map[string]string{"TERM": "xterm-ghostty"}, true},
		{"auto", map[string]string{"TERM": "xterm-kitty"}, true},
		{"auto", map[string]string{"TERM": "tmux-256color", "TERM_PROGRAM": "ghostty", "TMUX": "x"}, false},
		{"auto", map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"}, false},
		{"", map[string]string{"TERM": "xterm-ghostty"}, true},
		{"blocks", map[string]string{"TERM": "xterm-ghostty"}, false},
		{"kitty", map[string]string{"TERM": "xterm-256color"}, true},
	} {
		if got := kittyWanted(c.mode, func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%q %v: got %v", c.mode, c.env, got)
		}
	}
}

func TestKittyMarksAreOneColumn(t *testing.T) {
	for _, m := range kittyMarks {
		s := string([]rune{kittyCell, kittyMarks[0], m})
		if uniseg.StringWidth(s) != 1 || runewidth.StringWidth(s) != 1 || uniseg.GraphemeClusterCount(s) != 1 {
			t.Errorf("mark %x: not one column", m)
		}
	}
}

func TestKittyBox(t *testing.T) {
	testKitty(t, io.Discard)
	for _, c := range [][6]int{ // image w,h, box cols,rows -> cols,rows
		{1000, 1000, 32, 12, 24, 12},
		{1600, 400, 32, 12, 32, 4},
		{10, 5000, 32, 12, 1, 12},
		{0, 0, 32, 12, 0, 0},
	} {
		if w, h := kitty.box(c[0], c[1], c[2], c[3]); w != c[4] || h != c[5] {
			t.Errorf("%v: got %dx%d", c, w, h)
		}
	}
}

// the escape carries the whole PNG in chunks the protocol allows
func TestKittyTransmit(t *testing.T) {
	data := bytes.Repeat([]byte{1, 2, 3, 4, 5}, 3000)
	out := string(kittyTransmit(77, 24, 12, data))
	var payload string
	parts := regexp.MustCompile(`\x1b_G([^;]*);([^\x1b]*)\x1b\\`).FindAllStringSubmatch(out, -1)
	for i, p := range parts {
		if len(p[2]) > 4096 || strings.Contains(p[1], "m=1") != (i < len(parts)-1) {
			t.Fatalf("bad chunk %d: %s (%d bytes)", i, p[1], len(p[2]))
		}
		payload += p[2]
	}
	for _, k := range []string{"a=T", "U=1", "i=77", "c=24", "r=12", "f=100", "q=2"} {
		if !strings.Contains(parts[0][1], k) {
			t.Errorf("missing %s in %s", k, parts[0][1])
		}
	}
	if got, _ := base64.StdEncoding.DecodeString(payload); !bytes.Equal(got, data) {
		t.Error("payload differs")
	}
}

func testView(text string) (*tview.TextView, tcell.SimulationScreen) {
	s := tcell.NewSimulationScreen("UTF-8")
	s.Init()
	s.SetSize(20, 6)
	tv := tview.NewTextView().SetDynamicColors(true).SetRegions(true)
	tv.SetBorderPadding(0, 0, 2, 1)
	tv.SetRect(0, 0, 20, 6)
	tv.SetText(text)
	tv.Draw(s)
	return tv, s
}

func solid() (image.Image, error) { return image.NewNRGBA(image.Rect(0, 0, 8, 8)), nil }

func TestKittySendsOnlyVisibleImagesOnce(t *testing.T) {
	var w bytes.Buffer
	testKitty(t, &w)
	a := kitty.art("a", 4, 2, false, solid)
	b := kitty.art("b", 4, 2, false, solid)
	tv, s := testView(a + "\n\n\n\n\n\n\n" + b)
	kitty.afterDraw(s, tv)
	if n := strings.Count(w.String(), "a=T"); n != 1 {
		t.Fatalf("sent %d images, want the visible one", n)
	}
	kitty.afterDraw(s, tv)
	if n := strings.Count(w.String(), "a=T"); n != 1 {
		t.Fatal("sent again without need")
	}
	kitty.reset() // the terminal was cleared
	kitty.afterDraw(s, tv)
	if n := strings.Count(w.String(), "a=T"); n != 2 {
		t.Fatal("not sent again after a reset")
	}
	kitty.refresh("a") // the sharp photo arrived
	kitty.afterDraw(s, tv)
	if n := strings.Count(w.String(), "a=T"); n != 3 {
		t.Fatal("not sent again after a refresh")
	}
}

func TestKittyBrokenImageFallsBack(t *testing.T) {
	testKitty(t, io.Discard)
	redrawn := 0
	kitty.redraw = func() { redrawn++ }
	bad := func() (image.Image, error) { return nil, errors.New("corrupt") }
	tv, s := testView(kitty.art("x", 4, 2, false, bad))
	kitty.afterDraw(s, tv)
	if redrawn != 1 || kitty.art("x", 4, 2, false, bad) != "" {
		t.Error("a broken image should be redrawn as its label")
	}
	kitty.refresh("x")
	if kitty.art("x", 4, 2, false, solid) == "" {
		t.Error("a refreshed image should be tried again")
	}
}

func TestKittyEvictsOldImages(t *testing.T) {
	var w bytes.Buffer
	testKitty(t, &w)
	for i := 0; i < kittyMaxSent+3; i++ {
		tv, s := testView(kitty.art(strings.Repeat("k", i+1), 2, 1, false, solid))
		kitty.afterDraw(s, tv)
	}
	if n := strings.Count(w.String(), "a=d,d=I"); n < 2 {
		t.Errorf("deleted %d images", n)
	}
}

// tview shows a selection by swapping colours, which would point the cells at
// another image
func TestKittySelectionKeepsImage(t *testing.T) {
	testKitty(t, io.Discard)
	art := kitty.art("a", 4, 2, false, solid)
	tv, s := testView(`["m"]` + art + `[""]`)
	_, _, before, _ := s.GetContent(2, 1)
	tv.Highlight("m")
	tv.Draw(s)
	kitty.afterDraw(s, tv)
	r, _, after, _ := s.GetContent(2, 1)
	bf, _, _ := before.Decompose()
	af, _, _ := after.Decompose()
	if r != kittyCell || af != bf {
		t.Errorf("image colour %v became %v", bf, af)
	}
	if r, _, _, _ := s.GetContent(1, 1); r != '▎' {
		t.Errorf("no selection mark, got %q", r)
	}
}

func TestEncodeImageIsPNG(t *testing.T) {
	m := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	b, err := encodePNG(m)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width != 5 || c.Height != 3 {
		t.Error(c, err)
	}
}

func TestRegionRows(t *testing.T) {
	r := regionRows("x\n[\"a\"]one[\"\"]\ntwo\n[red] [\"b\"]three\nfour[\"\"]\n")
	if r["a"] != 1 || r["b"] != 3 || len(r) != 2 {
		t.Error(r)
	}
}

// your own messages are padded to the full width on a tinted panel
func TestKittySelectionKeepsPanel(t *testing.T) {
	testKitty(t, io.Discard)
	old := config.T
	config.T.Panel, config.T.Me = "#2a2a2a", "#c0b060"
	defer func() { config.T = old }()
	art := strings.Split(kitty.art("a", 4, 2, true, solid), "\n")
	tv, s := testView(blockLine(true, `["m"]`+art[0], 17) + blockLine(true, art[1]+`[""]`, 17))
	want := map[int]tcell.Style{}
	for _, x := range []int{2, 4, 9, 15} {
		_, _, want[x], _ = s.GetContent(x, 1)
	}
	tv.Highlight("m")
	tv.Draw(s)
	kitty.afterDraw(s, tv)
	for x, st := range want {
		if _, _, got, _ := s.GetContent(x, 1); got != st {
			t.Errorf("column %d changed: %v, was %v", x, got, st)
		}
	}
}

// a selected photo stays selected, and marked, when the chat is redrawn
func TestKittySelectionSurvivesRedraw(t *testing.T) {
	testKitty(t, io.Discard)
	oldChat, oldWidth, oldView := currentReceiver, renderWidth, textView
	defer func() { currentReceiver, renderWidth, textView, curRegions = oldChat, oldWidth, oldView, nil }()
	var jpg bytes.Buffer
	jpeg.Encode(&jpg, image.NewNRGBA(image.Rect(0, 0, 40, 30)), nil)
	raw := messages.PackProto(&waE2E.Message{VideoMessage: &waE2E.VideoMessage{JPEGThumbnail: jpg.Bytes()}})
	msgs := []messages.Message{{Id: "v", ChatId: "c", FromMe: true, Kind: messages.MessageKindImage, Timestamp: 1, RawData: raw}}
	currentReceiver = messages.Chat{Id: "c"}
	s := tcell.NewSimulationScreen("UTF-8")
	s.Init()
	s.SetSize(60, 30)
	textView = tview.NewTextView().SetDynamicColors(true).SetRegions(true).SetWordWrap(true)
	textView.SetBorderPadding(0, 0, 2, 1)
	textView.SetRect(0, 0, 60, 30)
	marks := func() (n int) {
		textView.Draw(s)
		kitty.afterDraw(s, textView)
		for y := 0; y < 30; y++ {
			for x := 0; x < 60; x++ {
				if r, _, _, _ := s.GetContent(x, y); r == '▎' {
					n++
				}
			}
		}
		return
	}
	renderWidth = 57
	renderScreen(msgs, 0)
	textView.Highlight("v")
	before := marks()
	s.Clear()
	renderScreen(msgs, 0)
	if after := marks(); before == 0 || after != before {
		t.Errorf("%d marked rows, %d after a redraw", before, after)
	}
}
