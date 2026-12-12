# whatscli

WhatsApp in your terminal. Read and send messages, play voice notes, see stickers, images and statuses, all from the command line, linked to your phone like WhatsApp Web.

This is a fork of [normen/whatscli](https://github.com/normen/whatscli), rebuilt on the current [whatsmeow](https://github.com/tulir/whatsmeow) with a new interface in the style of agent CLIs such as OpenCode. See [What's different from upstream](#whats-different-from-upstream).

## Install

On macOS or Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/nassifdu/whatscli/miasma-and-fixes/install.sh | bash
```

The script downloads the source, builds it and puts `whatscli` in `~/.local/bin`. Run it again to update. It needs:

- **Go 1.26 or newer**: `brew install go`, or [go.dev/dl](https://go.dev/dl/)
- **git and a C compiler** (for SQLite): on macOS `xcode-select --install`, on Debian/Ubuntu `sudo apt install git build-essential`

Optional, for media:

- **ffmpeg** plays voice notes and audio (with speed and seeking) and draws stickers. `mpv` works for audio too.
- **jp2a** for the `s` (show image) command; without it whatscli draws the image itself.

From a checkout, `./install.sh` builds that checkout, or build it yourself with `go build -ldflags "-s -w" -o ~/.local/bin/whatscli .`. The script also reads `BIN_DIR` (where the binary goes) and `WHATSCLI_SRC` (where the source is kept).

The upstream Homebrew and AUR packages install the original whatscli, not this fork.

## First run

Start `whatscli` and scan the QR code with WhatsApp on your phone: **Settings › Linked devices › Link a device**. If the code doesn't fit, make the window bigger or the font smaller. After that it logs in by itself; `/logout` unlinks it.

Your chats and the last year of history come over from the phone (`history_sync_days`). History is saved locally, so it's there offline and on the next start.

## Using it

The header has four tabs: **Contacts**, **Groups**, **Channels** and **Status**, each with a count of unread chats. Communities are under Groups, broadcast lists under Contacts. The chat list on the left shows the current tab's chats with a preview of the last message; the open chat is on the right, and you type at the bottom.

Type `/help` for the keys and `/commands` for everything else.

### Keys

| Key | Does |
| --- | --- |
| `tab` / `shift+tab` | next / previous chat |
| `ctrl+t` | next tab (`1`–`4` or `←` `→` while the chat list has focus) |
| `enter` | send |
| `option+enter`, `ctrl+j` | new line |
| `shift+↑` `↓`, `pgup` `pgdn` | scroll the chat |
| `ctrl+w` | select a message |
| `ctrl+e` | switch between the chat list and the input (`enter` or `esc` in the list also go back to typing) |
| `ctrl+b` | load older messages |
| `ctrl+n` | mark the chat read (sends blue ticks) |
| `ctrl+l` | redraw the screen |
| `ctrl+q` | quit |

With a message selected (`ctrl+w`, then `↑` `↓` or `j` `k`):

| Key | Does |
| --- | --- |
| `o` | open the attachment, play or stop audio |
| `s` | show an image |
| `d` | download the attachment |
| `u` | open the link |
| `r` | reply |
| `e` | react: `1`–`6` for 👍 ❤️ 😂 😮 😢 🙏, or type any emoji |
| `>` | voice note speed: 1×, 1.5×, 2× |
| `i` | message info |
| `x` | delete for everyone |
| `esc` | back to the input |

### Mouse

Click a tab or a chat to open it, click a message to select it, double-click to open an attachment or play audio, and scroll with the wheel. Click anywhere on a voice note's waveform to play from there. Hold Option (macOS) or Shift to select text with the terminal. `/mouse` turns the mouse off.

### Voice notes

Voice notes show their waveform and length. While one plays, the waveform fills in and the time counts up; when it ends, the next voice note in the chat plays. Audio plays in the background with ffplay, mpv, paplay/aplay or afplay, whichever is installed first (`audio_command` picks one). Seeking and speed need ffplay or mpv.

### Reading without blue ticks

Opening a chat doesn't mark it read, so nobody sees blue ticks until you press `ctrl+n` or type `/read`. Chats you read on your phone clear here too. Viewing statuses doesn't tell the people who posted them.

### Status

The Status tab shows the last 24 hours of statuses, newest first. Select one with `ctrl+w`; `o` opens it and `r` replies in that person's chat.

### Sending files

`/upload <path>`, `/sendimage <path>`, `/sendvideo <path>` and `/sendaudio <path>`. Paths don't need quotes or escaped spaces.

### Groups

`/create <ids…> <subject>`, `/subject <text>`, `/add` and `/remove <id>`, `/admin` and `/removeadmin <id>`, `/leave`. `ctrl+c` copies the id of the selected chat or message sender, and `ctrl+v` pastes it into the input.

## Configuration

Settings live in `whatscli.config`:

- macOS: `~/Library/Application Support/whatscli/whatscli.config`
- Linux: `~/.config/whatscli/whatscli.config`

`/help` shows the path. Some settings worth knowing:

| Setting | Section | What it does |
| --- | --- | --- |
| `theme` | `[ui]` | `miasma` (default), `catppuccin`, `everforest`, `gruvbox`, `nord`, `rose-pine`, `tokyo-night`, or `terminal` (your terminal's own colours). `/theme <name>` switches and saves |
| `transparent` | `[ui]` | keep the terminal's background (default on) |
| `receipts` | `[ui]` | marks next to your messages: `off`, `circles`, `checks`, `dots`, `arrows`, `ticks`. Also `/receipts <name>` |
| `chat_sidebar_width` | `[ui]` | width of the chat list |
| `stickers`, `images` | `[ui]` | draw them in the chat, or just label them (`/stickers`, `/images`) |
| `history_sync_days` | `[general]` | how much history a newly linked device asks for (365) |
| `audio_command` | `[general]` | the audio player to use |
| `enable_notifications` | `[general]` | desktop notifications; `use_terminal_bell` rings the bell instead |
| `[keymap]` | | every key above, e.g. `next_tab`, `message_speed` |
| `[colors]` | | override any theme colour, e.g. `brand` for the wordmark |

## Caveats

- WhatsApp decides how much history a linked device gets; `ctrl+b` asks the phone for more.
- Calls aren't supported.
- Meta doesn't endorse apps like this, and changes on WhatsApp's side can break it until whatsmeow catches up.

## What's different from upstream

- Rebuilt on the current whatsmeow, which fixes the `err-client-outdated` login error.
- New interface: no boxes, the terminal's background, tabs, messages grouped by sender with day separators, your messages in tinted panels, an input panel, a footer with key hints, and eight themes.
- History saved locally, with older messages fetched from the phone when a chat has few.
- Voice notes with waveforms, progress, click-to-seek, speed and auto-play; audio plays in the background.
- Stickers and images drawn in the chat; reactions; replies with quotes; delivery receipts; the status feed.
- Mouse support, a multi-line input, and much faster loading.
- Fixes for emoji that shifted rows, names that didn't match your contacts, duplicate chats for the same person, and chats read on the phone staying unread.
- Crashes are caught and written to `crash.log` in the config folder.

## Development

Build with `go build`, test with `go test ./...`.

- `main.go`: the tview layout, keys and commands. `tabs.go`, `render.go`, `audio.go`, `mouse.go`, `image.go`, `sticker.go` and `status.go` hold the features their names say.
- `messages/`: the session manager (the whatsmeow connection, run on its own goroutine and talking to the UI over channels), SQLite storage, and merging of LID and phone-number chats.
- `config/`: settings and themes.
- `third_party/uniseg`: a patched copy of rivo/uniseg, so skin-tone emoji don't force line breaks.

## License

MIT, like upstream.
