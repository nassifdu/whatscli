package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"sync"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
)

// Images are previewed in the chat from the small JPEG thumbnail every image
// message carries (nothing is downloaded), fitted into a fixed box of
// ui.image_width columns by ui.image_height rows and drawn with half blocks
// like stickers. o still opens the full image.

var imageCache sync.Map // id+box -> *stickerPixels

func imageArt(msg *messages.Message, maxWidth int) string {
	ui := config.Config.Ui
	if !ui.Images || ui.ImageWidth <= 0 || ui.ImageHeight <= 0 || msg.RawMessage == nil {
		return ""
	}
	boxW, boxH := ui.ImageWidth, ui.ImageHeight*2 // pixels
	if boxW > maxWidth {
		boxW = maxWidth
	}
	if boxW < 8 {
		return ""
	}
	key := fmt.Sprintf("%s@%dx%d", msg.Id, boxW, boxH)
	if v, ok := imageCache.Load(key); ok {
		px := v.(*stickerPixels)
		if px.rgba == nil {
			return ""
		}
		return halfBlocks(px, msg.FromMe)
	}
	px := &stickerPixels{}
	thumb := msg.RawMessage.GetImageMessage().GetJPEGThumbnail()
	if len(thumb) == 0 {
		thumb = msg.RawMessage.GetVideoMessage().GetJPEGThumbnail() // the status feed previews videos too
	}
	if len(thumb) > 0 {
		if img, _, err := image.Decode(bytes.NewReader(thumb)); err == nil {
			px = fitBox(img, boxW, boxH)
		}
	}
	imageCache.Store(key, px)
	if px.rgba == nil {
		return ""
	}
	return halfBlocks(px, msg.FromMe)
}

// scales img to fit in boxW x boxH pixels (keeping its shape) by averaging
// the source pixels under each target pixel, like the stickers' area filter
func fitBox(img image.Image, boxW, boxH int) *stickerPixels {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw == 0 || sh == 0 {
		return &stickerPixels{}
	}
	w, h := boxW, sh*boxW/sw
	if h > boxH {
		h, w = boxH, sw*boxH/sh
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	h += h % 2 // whole cells
	px := &stickerPixels{w: w, h: h, rgba: make([]byte, w*h*4)}
	for y := 0; y < h; y++ {
		y0, y1 := b.Min.Y+y*sh/h, b.Min.Y+(y+1)*sh/h
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < w; x++ {
			x0, x1 := b.Min.X+x*sw/w, b.Min.X+(x+1)*sw/w
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, n uint64
			for yy := y0; yy < y1 && yy < b.Max.Y; yy++ {
				for xx := x0; xx < x1 && xx < b.Max.X; xx++ {
					cr, cg, cb, _ := img.At(xx, yy).RGBA()
					r, g, bl, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), n+1
				}
			}
			i := (y*w + x) * 4
			if n > 0 {
				px.rgba[i], px.rgba[i+1], px.rgba[i+2], px.rgba[i+3] =
					byte(r/n>>8), byte(g/n>>8), byte(bl/n>>8), 255
			}
		}
	}
	return px
}

func commandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// draws a downloaded image as big as the message pane allows (s, when no
// show_command is installed)
func fullImageArt(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return "", fmt.Errorf("can't draw this image: %v", err)
	}
	_, _, w, h := textView.GetInnerRect()
	w, h = w-2, h-2
	if w < 8 || h < 4 {
		w, h = 64, 24
	}
	px := fitBox(img, w, h*2)
	return halfBlocks(px, false), nil
}
