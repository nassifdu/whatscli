package main

import (
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// the blinking i must keep its width, or the tabs beside it would shift
func TestWordmarkIKeepsWidth(t *testing.T) {
	defer func() { busyBlink = false }()
	for _, blink := range []bool{false, true} {
		busyBlink = blink
		i := wordmarkI()
		if uniseg.StringWidth(i) != 1 || runewidth.StringWidth(i) != 1 {
			t.Fatalf("%q is not one column wide", i)
		}
	}
	busyBlink = true
	if wordmarkI() != "ı" {
		t.Fatal("blinking off should drop the dot")
	}
}
