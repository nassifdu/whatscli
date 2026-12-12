package main

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
)

// plays audio attachments in the background (no window, no browser):
// one clip at a time; opening the playing clip again stops it. The message
// itself shows the progress (see audioBody), so nothing is printed.

var audioLock sync.Mutex
var audioCmd *exec.Cmd
var audioPath string
var audioMsg messages.Message // the message playing
var audioFrom float64         // seconds into the clip where this run started
var audioStarted time.Time
var audioSpeed = 1.0

var audioSpeeds = []float64{1, 1.5, 2}

// share of a clip to start at, for a message clicked before it was playing
var pendingSeek = map[string]float64{}

// the player to run: general.audio_command if set, else the first one found
func audioPlayer() ([]string, error) {
	if c := strings.TrimSpace(config.Config.General.AudioCommand); c != "" {
		return strings.Fields(c), nil
	}
	// afplay (macOS) is last: it stops ogg/opus voice notes after a second or two
	candidates := [][]string{
		{"mpv", "--no-video", "--really-quiet"},
		{"ffplay", "-nodisp", "-autoexit", "-loglevel", "quiet"},
		{"paplay"},
		{"aplay", "-q"},
	}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, []string{"afplay"})
	}
	for _, c := range candidates {
		if _, err := exec.LookPath(c[0]); err == nil {
			return c, nil
		}
	}
	return nil, errors.New("no audio player found: install mpv or ffmpeg, or set audio_command under [general]")
}

// stops playback; reports whether anything was playing
func stopAudio() bool {
	audioLock.Lock()
	defer audioLock.Unlock()
	playing := audioCmd != nil
	stopAudioLocked()
	if playing {
		go refreshAudioAsync()
	}
	return playing
}

// extra player arguments to start at from seconds at the given speed;
// seeks is false for players that cannot start mid-clip
func playerArgs(player string, from, speed float64) (args []string, seeks bool) {
	switch filepath.Base(player) {
	case "ffplay":
		if from > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.2f", from))
		}
		if speed != 1 {
			args = append(args, "-af", fmt.Sprintf("atempo=%g", speed))
		}
		return args, true
	case "mpv":
		return []string{fmt.Sprintf("--start=%.2f", from), fmt.Sprintf("--speed=%g", speed)}, true
	case "afplay":
		if speed != 1 {
			args = []string{"-r", fmt.Sprintf("%g", speed)}
		}
	}
	return args, false
}

// length of a voice note in seconds (0 when WhatsApp did not say)
func audioDuration(msg messages.Message) float64 {
	return float64(msg.RawMessage.GetAudioMessage().GetSeconds())
}

// plays msg's clip from the start, or from where it was clicked; opening
// the clip that is playing stops it
func playMessageAudio(msg messages.Message, path string) {
	audioLock.Lock()
	frac, seek := pendingSeek[msg.Id]
	delete(pendingSeek, msg.Id)
	if !seek && audioCmd != nil && audioMsg.Id == msg.Id {
		stopAudioLocked()
		audioLock.Unlock()
		refreshAudioAsync()
		return
	}
	err := startAudioLocked(msg, path, frac*audioDuration(msg))
	audioLock.Unlock()
	if err != nil {
		PrintError(err)
	}
	refreshAudioAsync()
}

func startAudioLocked(msg messages.Message, path string, from float64) error {
	stopAudioLocked()
	player, err := audioPlayer()
	if err != nil {
		return err
	}
	extra, seeks := playerArgs(player[0], from, audioSpeed)
	if !seeks {
		from = 0
	}
	args := append(append(append([]string{}, player[1:]...), extra...), path)
	cmd := exec.Command(player[0], args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil // keep the player off the terminal
	if err := cmd.Start(); err != nil {
		return err
	}
	audioCmd, audioPath, audioMsg = cmd, path, msg
	audioFrom, audioStarted = from, time.Now()
	go func() {
		err := cmd.Wait()
		audioLock.Lock()
		ended := audioCmd == cmd // not stopped or replaced by us
		if ended {
			audioCmd, audioPath = nil, ""
		}
		audioLock.Unlock()
		if ended {
			refreshAudioAsync()
			if err == nil {
				playNextVoiceNote(msg)
			}
		}
	}()
	go tickAudio(cmd)
	return nil
}

// redraws the playing message whenever its progress moves a column or a second
func tickAudio(cmd *exec.Cmd) {
	last := -1
	for {
		time.Sleep(200 * time.Millisecond)
		audioLock.Lock()
		if audioCmd != cmd {
			audioLock.Unlock()
			return
		}
		pos, dur := audioPosLocked()
		audioLock.Unlock()
		key := int(pos) * 1000
		if dur > 0 {
			key += int(pos / dur * 64)
		}
		if key != last {
			last = key
			refreshAudioAsync()
		}
	}
}

func audioPosLocked() (pos, dur float64) {
	dur = audioDuration(audioMsg)
	pos = audioFrom + time.Since(audioStarted).Seconds()*audioSpeed
	if dur > 0 && pos > dur {
		pos = dur
	}
	return pos, dur
}

// where the clip of message id is, if it is the one playing
func audioPosition(id string) (pos float64, playing bool) {
	audioLock.Lock()
	defer audioLock.Unlock()
	if audioCmd == nil || audioMsg.Id != id {
		return 0, false
	}
	pos, _ = audioPosLocked()
	return pos, true
}

// jumps to a share of msg's clip: restarts it there if it is playing,
// otherwise opens it (downloading it if needed) and starts there
func seekAudio(msg messages.Message, frac float64) {
	audioLock.Lock()
	if audioCmd != nil && audioMsg.Id == msg.Id {
		err := startAudioLocked(audioMsg, audioPath, frac*audioDuration(msg))
		audioLock.Unlock()
		if err != nil {
			PrintError(err)
		}
		refreshAudioAsync()
		return
	}
	pendingSeek[msg.Id] = frac
	audioLock.Unlock()
	go func() { sessionManager.CommandChannel <- messages.Command{Name: "open", Params: []string{msg.Id}} }()
}

// 1x -> 1.5x -> 2x; a clip that is playing carries on from where it is
func cycleAudioSpeed() {
	audioLock.Lock()
	next := audioSpeeds[0]
	for i, s := range audioSpeeds {
		if s == audioSpeed && i+1 < len(audioSpeeds) {
			next = audioSpeeds[i+1]
		}
	}
	var err error
	if audioCmd != nil {
		pos, _ := audioPosLocked()
		audioSpeed = next
		err = startAudioLocked(audioMsg, audioPath, pos)
	} else {
		audioSpeed = next
	}
	audioLock.Unlock()
	if err != nil {
		PrintError(err)
	}
	refreshAudioAsync()
}

func speedLabel() string {
	return strings.TrimSuffix(fmt.Sprintf("%.1f", audioSpeed), ".0") + "×"
}

// after a voice note ends, the one right after it in the open chat plays,
// as on the phone
func playNextVoiceNote(done messages.Message) {
	if app == nil {
		return
	}
	go app.QueueUpdate(func() {
		if currentReceiver.Id != done.ChatId {
			return
		}
		for i := range curRegions {
			if curRegions[i].Id != done.Id || i+1 >= len(curRegions) {
				continue
			}
			next := curRegions[i+1]
			if next.Kind == messages.MessageKindAudio && next.RawMessage.GetAudioMessage().GetPTT() {
				go func() { sessionManager.CommandChannel <- messages.Command{Name: "open", Params: []string{next.Id}} }()
			}
			return
		}
	})
}

// re-renders the open chat (keeping the scroll position) and the footer
func refreshAudioAsync() {
	if app == nil {
		return
	}
	go app.QueueUpdateDraw(func() {
		updateFooter()
		if currentReceiver.Id == "" || len(curRegions) == 0 {
			return
		}
		row, _ := textView.GetScrollOffset()
		atEnd := row+textViewHeight() >= textView.GetOriginalLineCount()
		renderScreen(curRegions, hiddenCount)
		if !atEnd || len(textView.GetHighlights()) > 0 {
			textView.ScrollTo(row, 0)
		}
	})
}

func textViewHeight() int {
	_, _, _, h := textView.GetInnerRect()
	return h
}

// "▶ Leo · 0:08 / 0:23 · 1.5×" for the footer while a clip plays
func audioStatus() string {
	audioLock.Lock()
	if audioCmd == nil {
		audioLock.Unlock()
		return ""
	}
	msg := audioMsg
	pos, dur := audioPosLocked()
	audioLock.Unlock()
	t := config.T
	who := "You"
	if !msg.FromMe {
		who = senderName(&msg)
	}
	s := fg(t.Accent) + "▶[-] " + fg(t.Muted) + tview.Escape(clean(who)) + " · " + clock(pos)
	if dur > 0 {
		s += " / " + clock(dur)
	}
	if audioSpeed != 1 {
		s += " · " + speedLabel()
	}
	return s + "[-]"
}

func clock(sec float64) string {
	n := int(sec)
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

func stopAudioLocked() {
	if audioCmd != nil && audioCmd.Process != nil {
		audioCmd.Process.Kill()
	}
	audioCmd, audioPath = nil, ""
}

func audioPlaying() bool {
	audioLock.Lock()
	defer audioLock.Unlock()
	return audioCmd != nil
}

func updateFooterAsync() {
	if app == nil {
		return
	}
	go app.QueueUpdateDraw(updateFooter)
}
