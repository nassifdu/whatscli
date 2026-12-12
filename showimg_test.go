package main

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rivo/tview"
)

func TestFullImageArt(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	path := filepath.Join(t.TempDir(), "p.jfif") // the extension shouldn't matter
	f, _ := os.Create(path)
	jpeg.Encode(f, img, nil)
	f.Close()

	textView = tview.NewTextView()
	textView.SetRect(0, 0, 40, 20)
	art, err := fullImageArt(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(art, "\n")
	if len(lines) > 18 || !strings.Contains(art, "▀") {
		t.Fatalf("unexpected art: %d lines", len(lines))
	}
}
