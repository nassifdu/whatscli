package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
)

// Stickers are drawn in the chat with half blocks: every cell shows two
// pixels (▀ in the top one's colour on the bottom one's), so a sticker
// ui.sticker_size columns wide is that many pixels square. ffmpeg decodes
// them (static and animated WebP; the first frame of an animation).

type stickerPixels struct {
	size int    // the sticker size it was decoded for
	w, h int    // pixels
	rgba []byte // w*h*4, nil when it could not be decoded
}

var stickerCache sync.Map     // id -> *stickerPixels
var stickerDecoding sync.Map  // id -> true while ffmpeg runs
var stickerRequested sync.Map // id -> time the download was asked for
var stickerSem = make(chan struct{}, 2)

// the sticker as tagged half-block lines, or "" while it is not available
// (the caller then shows the ◇ sticker label)
func stickerArt(msg *messages.Message, maxWidth int) string {
	size := config.Config.Ui.StickerSize
	if !config.Config.Ui.Stickers || size <= 0 {
		return ""
	}
	if size > maxWidth {
		size = maxWidth - maxWidth%2
	}
	if size < 8 {
		return ""
	}
	if v, ok := stickerCache.Load(msg.Id); ok && !kitty.on {
		px := v.(*stickerPixels)
		if px.rgba == nil {
			return ""
		}
		if px.size == size {
			return halfBlocks(px, msg.FromMe)
		}
	}
	path := messages.StickerPath(msg.Id)
	if _, err := os.Stat(path); err != nil {
		// not downloaded yet: ask the session manager (again after a minute,
		// in case it was offline)
		if t, ok := stickerRequested.Load(msg.Id); !ok || time.Since(t.(time.Time)) > time.Minute {
			stickerRequested.Store(msg.Id, time.Now())
			id := msg.Id
			go func() {
				sessionManager.CommandChannel <- messages.Command{Name: "fetchsticker", Params: []string{id}}
			}()
		}
		return ""
	}
	if kitty.on {
		cols, rows := kitty.box(1, 1, size, size/2)
		px := min(512, cols*kitty.cellW) // stickers are 512 pixels square
		return kitty.art(fmt.Sprintf("%s@%dx%d", msg.Id, cols, rows), cols, rows, msg.FromMe, func() (image.Image, error) {
			if p := decodeSticker(path, px); p.rgba != nil {
				return p.image(), nil
			}
			return nil, errors.New("can't decode this sticker")
		})
	}
	if _, busy := stickerDecoding.LoadOrStore(msg.Id, true); !busy {
		id, chat := msg.Id, msg.ChatId
		go func() {
			stickerSem <- struct{}{}
			px := decodeSticker(path, size)
			<-stickerSem
			stickerCache.Store(id, px)
			stickerDecoding.Delete(id)
			UiHandler{}.StickerReady(chat)
		}()
	}
	return ""
}

func decodeSticker(path string, size int) *stickerPixels {
	px := &stickerPixels{size: size, w: size, h: size}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return px
	}
	// premultiplying the alpha before scaling keeps transparent pixels'
	// (black) colour from darkening the sticker's edges
	vf := fmt.Sprintf("format=rgba,premultiply=inplace=1,"+
		"scale=%d:%d:flags=area:force_original_aspect_ratio=decrease,unpremultiply=inplace=1,"+
		"pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=0x00000000,format=rgba", size, size, size, size)
	var out bytes.Buffer
	cmd := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", path, "-frames:v", "1", "-vf", vf,
		"-f", "rawvideo", "-pix_fmt", "rgba", "-")
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.Len() < size*size*4 {
		return px
	}
	px.rgba = out.Bytes()[:size*size*4]
	return px
}

func halfBlocks(px *stickerPixels, mine bool) string {
	// transparent pixels show what is behind the message
	bg := "-"
	if mine && config.T.Panel != "" {
		bg = config.Tag(config.T.Panel)
	}
	at := func(x, y int) (string, bool) {
		if y >= px.h {
			return "", false
		}
		i := (y*px.w + x) * 4
		if px.rgba[i+3] < 100 {
			return "", false
		}
		return fmt.Sprintf("#%02x%02x%02x", px.rgba[i], px.rgba[i+1], px.rgba[i+2]), true
	}
	var b strings.Builder
	for y := 0; y < px.h; y += 2 {
		if y > 0 {
			b.WriteString("\n")
		}
		for x := 0; x < px.w; x++ {
			top, t := at(x, y)
			bot, o := at(x, y+1)
			switch {
			case t && o:
				b.WriteString("[" + top + ":" + bot + "]▀")
			case t:
				b.WriteString("[" + top + ":" + bg + "]▀")
			case o:
				b.WriteString("[" + bot + ":" + bg + "]▄")
			default:
				b.WriteString("[:" + bg + "] ")
			}
		}
		b.WriteString("[-:" + bg + "]")
	}
	return b.String()
}
