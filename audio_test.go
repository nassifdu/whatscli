package main

import (
	"strings"

	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
)

func TestToggleAudioPlaysInBackground(t *testing.T) {
	if _, err := audioPlayer(); err != nil {
		t.Skip(err)
	}
	// a stand-in player that just waits, so the test makes no sound
	dir := t.TempDir()
	player := filepath.Join(dir, "player")
	os.WriteFile(player, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755)
	config.Config.General.AudioCommand = player
	defer func() { config.Config.General.AudioCommand = "" }()
	textView = tview.NewTextView()
	clip := filepath.Join(dir, "a.oga")

	toggleAudio := func(path string) { playMessageAudio(messages.Message{Id: filepath.Base(path)}, path) }
	toggleAudio(clip)
	if !audioPlaying() {
		t.Fatal("not playing after the first toggle")
	}
	audioLock.Lock()
	cmd := audioCmd
	audioLock.Unlock()

	toggleAudio(clip) // same clip again: stops
	if audioPlaying() {
		t.Fatal("still playing after the second toggle")
	}
	done := make(chan struct{})
	go func() { cmd.Process.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("player process was not stopped")
	}

	toggleAudio(clip)
	toggleAudio(filepath.Join(dir, "b.oga")) // another clip replaces it
	audioLock.Lock()
	p := audioPath
	audioLock.Unlock()
	if p != filepath.Join(dir, "b.oga") {
		t.Fatalf("playing %q, want b.oga", p)
	}
	if !stopAudio() || audioPlaying() {
		t.Fatal("stopAudio did not stop")
	}
}

func TestAudioPlayerDefault(t *testing.T) {
	p, err := audioPlayer()
	if err != nil {
		t.Skip(err)
	}
	if _, err := exec.LookPath(p[0]); err != nil {
		t.Fatalf("picked a player that is not installed: %v", p)
	}
	t.Logf("player: %v", p)
}

func TestPlayerArgs(t *testing.T) {
	a, ok := playerArgs("/opt/homebrew/bin/ffplay", 7.5, 1.5)
	if !ok || strings.Join(a, " ") != "-ss 7.50 -af atempo=1.5" {
		t.Fatalf("ffplay: %v %v", a, ok)
	}
	if a, ok := playerArgs("ffplay", 0, 1); !ok || len(a) != 0 {
		t.Fatalf("ffplay plain: %v", a)
	}
	if _, ok := playerArgs("afplay", 3, 2); ok {
		t.Fatal("afplay cannot seek")
	}
}

func TestBrailleWave(t *testing.T) {
	w := make([]byte, 64)
	for i := range w {
		w[i] = byte(i * 100 / 63)
	}
	r := brailleWave(w, 32)
	if len(r) != 32 || r[0] != 0x2800+0x40+0x80 || r[31] != 0x2800+0x47+0xB8 {
		t.Fatalf("wave %q", string(r))
	}
	if flat := brailleWave(nil, 8); string(flat) != strings.Repeat("\u28c0", 8) {
		t.Fatalf("flat %q", string(flat))
	}
}

func TestAudioBodyShowsLengthAndProgress(t *testing.T) {
	msg := messages.Message{Id: "v1", Kind: messages.MessageKindAudio, RawData: messages.PackProto(&waProto.Message{
		AudioMessage: &waProto.AudioMessage{Seconds: proto.Uint32(23), PTT: proto.Bool(true), Waveform: make([]byte, 64)}})}
	plain := stripTags(audioBody(&msg, 80))
	if !strings.HasPrefix(plain, "▶  ") || !strings.HasSuffix(plain, "  0:23") {
		t.Fatalf("idle: %q", plain)
	}
	audioLock.Lock()
	audioCmd, audioMsg, audioFrom, audioStarted, audioSpeed = &exec.Cmd{}, msg, 8, time.Now(), 1.5
	audioLock.Unlock()
	playing := stripTags(audioBody(&msg, 80))
	audioLock.Lock()
	audioCmd, audioSpeed = nil, 1
	audioLock.Unlock()
	if !strings.HasPrefix(playing, "■  ") || !strings.HasSuffix(playing, "0:08 / 0:23  1.5×") {
		t.Fatalf("playing: %q", playing)
	}
}
