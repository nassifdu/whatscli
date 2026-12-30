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
	"time"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
)

// Images are previewed in the chat from the small JPEG thumbnail every image
// message carries (nothing is downloaded), fitted into a fixed box of
// ui.image_width columns by ui.image_height rows and drawn with half blocks
// like stickers. o still opens the full image.
//
// With Kitty graphics the box shows the photo itself: the thumbnail first,
// the full one once the session manager has fetched it.

var imageCache sync.Map // id+box -> *stickerPixels

func imageArt(msg *messages.Message, maxWidth int) string {
	ui := config.Config.Ui
	if !ui.Images || ui.ImageWidth <= 0 || ui.ImageHeight <= 0 {
		return ""
	}
	boxW, boxH := ui.ImageWidth, ui.ImageHeight*2 // pixels
	if boxW > maxWidth {
		boxW = maxWidth
	}
	if boxW < 8 {
		return ""
	}
	if kitty.on {
		return kittyPhoto(msg, boxW, ui.ImageHeight)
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
	raw := msg.Proto()
	thumb := raw.GetImageMessage().GetJPEGThumbnail()
	if len(thumb) == 0 {
		thumb = raw.GetVideoMessage().GetJPEGThumbnail() // the status feed previews videos too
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

func kittyPhoto(msg *messages.Message, cols, rows int) string {
	raw := msg.Proto()
	photo := raw.GetImageMessage()
	thumb := photo.GetJPEGThumbnail()
	if photo == nil {
		thumb = raw.GetVideoMessage().GetJPEGThumbnail()
	}
	path := messages.PhotoPath(msg.Id)
	_, err := os.Stat(path)
	have := photo != nil && err == nil
	if photo != nil && !have && !photo.GetViewOnce() {
		sessionManager.FetchPhoto(msg.Id, msg.ChatId)
	}
	if !have && len(thumb) == 0 {
		return "" // its label, until the photo is there
	}
	w, h := int(photo.GetWidth()), int(photo.GetHeight())
	if w == 0 || h == 0 {
		size, _, err := image.DecodeConfig(bytes.NewReader(thumb))
		if err != nil && have {
			size, err = imageFileSize(path)
		}
		if err != nil {
			return ""
		}
		w, h = size.Width, size.Height
	}
	cols, rows = kitty.box(w, h, cols, rows)
	return kitty.art(fmt.Sprintf("%s@%dx%d", msg.Id, cols, rows), cols, rows, msg.FromMe, func() (image.Image, error) {
		if photo != nil {
			if img, err := decodeFile(path); err == nil {
				now := time.Now()
				os.Chtimes(path, now, now) // the cache drops the ones not shown for longest
				return img, nil
			}
		}
		img, _, err := image.Decode(bytes.NewReader(thumb))
		return img, err
	})
}

func imageFileSize(path string) (image.Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.Config{}, err
	}
	defer f.Close()
	size, _, err := image.DecodeConfig(f)
	return size, err
}

func decodeFile(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, err
}

// a downloaded image as big as the message pane allows, with Kitty graphics;
// "" when they are off or it can't be decoded
func kittyFileArt(path string) string {
	if !kitty.on {
		return ""
	}
	size, err := imageFileSize(path)
	if err != nil {
		return ""
	}
	_, _, w, h := textView.GetInnerRect()
	cols, rows := kitty.box(size.Width, size.Height, w-2, h-2)
	return kitty.art(fmt.Sprintf("file:%s@%dx%d", path, cols, rows), cols, rows, false, func() (image.Image, error) {
		return decodeFile(path)
	})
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
	img, err := decodeFile(path)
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
