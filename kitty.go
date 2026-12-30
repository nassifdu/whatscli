package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/normen/whatscli/config"
	"github.com/rivo/tview"
)

// Real images through the Kitty graphics protocol (Ghostty, Kitty). An image
// is sent to the terminal once under a number and drawn wherever cells hold a
// placeholder character in the colour of that number, with marks for the row
// and column of the image they show. To tview they are ordinary text, so they
// scroll, clip and get covered like it.
//
// Only images on screen are sent: afterDraw finds their cells. They are
// decoded in the background and appear when ready. Everything here except the
// load functions runs on the UI goroutine.

const (
	kittyCell    = '\U0010EEEE'
	kittyFirstID = 0xF00001 // numbers double as 24-bit colours; none of the themes' start here
	kittyMaxSent = 64       // images kept in the terminal
)

type kittyImage struct {
	key        string
	id         int32
	cols, rows int
	load       func() (image.Image, error)
	want, sent int  // versions: sent != want means it has to be (re)sent
	held       bool // the terminal has some version of it
	busy       bool
	failed     bool
	seen       int // the draw it was last on screen
}

type kittyStore struct {
	on           bool
	cellW, cellH int // pixels
	w            io.Writer
	images       map[string]*kittyImage
	byID         map[int32]*kittyImage
	draws        int
	async        func(func()) // runs a load off the UI goroutine
	queue        func(func()) // back on the UI goroutine
	redraw       func()       // re-renders the chat (an image turned out broken)
}

var kitty = newKittyStore()

// set here: rendering uses kitty, so its initial value can't refer to it
func init() {
	kitty.redraw = func() { UiHandler{}.StickerReady("") }
}

func newKittyStore() *kittyStore {
	slots := make(chan struct{}, 3)
	return &kittyStore{
		cellW: 10, cellH: 20,
		images: map[string]*kittyImage{},
		byID:   map[int32]*kittyImage{},
		async: func(f func()) {
			go func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				f()
			}()
		},
		queue: func(f func()) { app.QueueUpdate(f) },
	}
}

// whether ui.graphics and the terminal call for Kitty graphics
func kittyWanted(mode string, env func(string) string) bool {
	switch mode {
	case "kitty":
		return true
	case "blocks":
		return false
	}
	term := env("TERM")
	if env("TMUX") != "" || strings.HasPrefix(term, "tmux") || strings.HasPrefix(term, "screen") {
		return false // tmux doesn't pass images through
	}
	return term == "xterm-ghostty" || term == "xterm-kitty" ||
		env("TERM_PROGRAM") == "ghostty" || env("KITTY_WINDOW_ID") != ""
}

// checks the terminal before each draw; true when images have to be laid out
// again (first draw, or the font size changed)
func (k *kittyStore) setup(screen tcell.Screen) bool {
	tty, ok := screen.Tty()
	// without 24-bit colour the image numbers would be rounded
	if !ok || screen.Colors() < 1<<24 || !kittyWanted(config.Config.Ui.Graphics, os.Getenv) {
		return false
	}
	first := !k.on
	k.on, k.w = true, tty
	if size, err := tty.WindowSize(); err == nil && size.Width > 0 && size.Height > 0 {
		if w, h := size.CellDimensions(); w > 0 && h > 0 && (w != k.cellW || h != k.cellH) {
			k.cellW, k.cellH = w, h
			k.clear()
			return true
		}
	}
	return first
}

// the cells a w x h pixel image takes, as big as fits in cols x rows
func (k *kittyStore) box(w, h, cols, rows int) (int, int) {
	if w <= 0 || h <= 0 || cols <= 0 || rows <= 0 {
		return 0, 0
	}
	scale := min(float64(cols*k.cellW)/float64(w), float64(rows*k.cellH)/float64(h))
	fit := func(px, cell, most int) int {
		return max(1, min(most, int(float64(px)*scale/float64(cell)+0.5)))
	}
	return fit(w, k.cellW, cols), fit(h, k.cellH, rows)
}

// the lines of placeholder cells for an image, or "" if it can't be drawn.
// key names the image at this size; load decodes it when it gets on screen
func (k *kittyStore) art(key string, cols, rows int, mine bool, load func() (image.Image, error)) string {
	cols, rows = min(cols, len(kittyMarks)), min(rows, len(kittyMarks))
	if cols <= 0 || rows <= 0 {
		return ""
	}
	im := k.images[key]
	if im == nil {
		im = &kittyImage{key: key, id: kittyFirstID + int32(len(k.images)), want: 1}
		k.images[key], k.byID[im.id] = im, im
	}
	im.cols, im.rows, im.load = cols, rows, load
	if im.failed {
		return ""
	}
	bg := "-"
	if mine && config.T.Panel != "" {
		bg = config.Tag(config.T.Panel)
	}
	var b strings.Builder
	for y := 0; y < rows; y++ {
		if y > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "[#%06x:%s]", im.id, bg)
		for x := 0; x < cols; x++ {
			b.WriteRune(kittyCell)
			b.WriteRune(kittyMarks[y])
			b.WriteRune(kittyMarks[x])
		}
		b.WriteString("[-:" + bg + "]")
	}
	return b.String()
}

// a better version of an image is there: send it the next time it is drawn.
// Reports whether any image with this key prefix is laid out
func (k *kittyStore) refresh(prefix string) bool {
	found := false
	for key, im := range k.images {
		if strings.HasPrefix(key, prefix) {
			found = found || !im.failed
			im.want++
			im.failed = false
		}
	}
	return found
}

// the terminal was cleared, which drops its images: send them again
func (k *kittyStore) reset() {
	for _, im := range k.images {
		im.want++
		im.held = false
	}
}

// removes our images from the terminal
func (k *kittyStore) clear() {
	for _, im := range k.images {
		k.drop(im)
	}
}

func (k *kittyStore) drop(im *kittyImage) {
	if im.held && k.w != nil {
		fmt.Fprintf(k.w, "\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", im.id)
	}
	im.held = false
	im.want++
}

// looks at what was just laid out on screen: sends the images that are
// visible and repairs their cells in a selected message
func (k *kittyStore) afterDraw(screen tcell.Screen, tv *tview.TextView) {
	if !k.on {
		return
	}
	k.draws++
	x0, y0, w, h := tv.GetInnerRect()
	for y := y0; y < y0+h; y++ {
		marked := false
		for x := x0; x < x0+w; x++ {
			r, marks, style, _ := screen.GetContent(x, y)
			if r != kittyCell {
				continue
			}
			fg, bg, _ := style.Decompose()
			im := k.byID[fg.Hex()]
			if im == nil {
				// tview shows a selection by swapping the colours: swap them
				// back and mark the row beside the image instead
				if im = k.byID[bg.Hex()]; im == nil {
					continue
				}
				if fg == tcell.ColorWhite || fg == tcell.ColorBlack { // its stand-in for the background
					fg = tv.GetBackgroundColor()
				}
				screen.SetContent(x, y, r, marks, style.Foreground(bg).Background(fg))
				if !marked && x > 0 {
					screen.SetContent(x-1, y, '▎', nil, tcell.StyleDefault.Foreground(col(config.T.Accent)).Background(fg))
				}
				marked = true
			}
			im.seen = k.draws
		}
		if marked {
			unswapRow(screen, tv, x0, y, w)
		}
	}
	held := 0
	for _, im := range k.images {
		if im.held {
			held++
		}
		if im.seen == k.draws && im.sent != im.want && !im.busy && !im.failed {
			k.prepare(im)
		}
	}
	for ; held > kittyMaxSent; held-- {
		var oldest *kittyImage
		for _, im := range k.images {
			if im.held && im.seen != k.draws && (oldest == nil || im.seen < oldest.seen) {
				oldest = im
			}
		}
		if oldest == nil {
			return
		}
		k.drop(oldest)
	}
}

// the rest of a selected image's row (your messages' bar and tinted padding)
// would show as a bright block: swap its colours back too
func unswapRow(screen tcell.Screen, tv *tview.TextView, x0, y, w int) {
	for x := x0; x < x0+w; x++ {
		r, marks, style, _ := screen.GetContent(x, y)
		fg, bg, _ := style.Decompose()
		if r == kittyCell || r == '▎' || bg == tv.GetBackgroundColor() || (config.T.Panel != "" && bg == col(config.T.Panel)) {
			continue
		}
		if fg == tcell.ColorWhite || fg == tcell.ColorBlack {
			fg = tv.GetBackgroundColor()
		}
		screen.SetContent(x, y, r, marks, style.Foreground(bg).Background(fg))
	}
}

func (k *kittyStore) prepare(im *kittyImage) {
	im.busy = true
	version, load, boxW, boxH := im.want, im.load, im.cols*k.cellW, im.rows*k.cellH
	k.async(func() {
		var data []byte
		img, err := load()
		if err == nil {
			data, err = encodePNG(shrink(img, boxW, boxH))
		}
		k.queue(func() {
			im.busy = false
			if err != nil {
				if im.want == version {
					im.failed = true
				}
				k.redraw()
				return
			}
			// one write, so tcell's own output can't land inside it
			k.w.Write(kittyTransmit(im.id, im.cols, im.rows, data))
			im.held, im.sent = true, version
			if im.sent != im.want {
				requestDraw()
			}
		})
	})
}

// scales an image down to the pixels it is shown at (never up)
func shrink(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	if b.Dx() <= w && b.Dy() <= h {
		return img
	}
	px := fitBox(img, min(w, b.Dx()), min(h, b.Dy()))
	return px.image()
}

func (px *stickerPixels) image() image.Image {
	return &image.NRGBA{Pix: px.rgba, Stride: px.w * 4, Rect: image.Rect(0, 0, px.w, px.h)}
}

func encodePNG(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	err := enc.Encode(&b, img)
	return b.Bytes(), err
}

// the escapes that send a PNG and tie it to placeholder cells
func kittyTransmit(id int32, cols, rows int, data []byte) []byte {
	const chunk = 4096
	s := base64.StdEncoding.EncodeToString(data)
	var b bytes.Buffer
	for first := true; first || s != ""; first = false {
		n := min(chunk, len(s))
		more := 0
		if n < len(s) {
			more = 1
		}
		if first {
			fmt.Fprintf(&b, "\x1b_Ga=T,U=1,i=%d,f=100,t=d,c=%d,r=%d,q=2,m=%d;", id, cols, rows, more)
		} else {
			fmt.Fprintf(&b, "\x1b_Gm=%d,q=2;", more)
		}
		b.WriteString(s[:n] + "\x1b\\")
		s = s[n:]
	}
	return b.Bytes()
}

// repaints the whole screen, which also drops the terminal's images
func syncScreen() {
	app.Sync()
	go app.QueueUpdateDraw(kitty.reset) // after the repaint queued above
}

var regionTag = regexp.MustCompile(`\["([^"\]]+)"\]`)

// the line each message starts on (rendered text is already wrapped)
func regionRows(text string) map[string]int {
	rows := map[string]int{}
	for i, line := range strings.Split(text, "\n") {
		for _, m := range regionTag.FindAllStringSubmatch(line, -1) {
			rows[m[1]] = i
		}
	}
	return rows
}
