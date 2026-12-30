# whatscli

Fork of normen/whatscli: a terminal WhatsApp client in Go on whatsmeow, with a tview/tcell UI.

## Working agreement

- **The user makes the visual choices.** For any UI change, first come up with ideas and alternatives, mock them up (a page the user can look at, using the real theme colours), and wait for a pick. Implement only after that.
- Keep the README's fork changelog up to date when behaviour or UI changes.

## Build and test

- Install: `go build -o ~/.local/bin/whatscli .` (or `./install.sh`, which is also what the README's `curl | bash` one-liner runs; keep it working on a fresh macOS/Linux machine)
- Test: `go test ./...`
- Config: `~/Library/Application Support/whatscli/whatscli.config` (adrg/xdg). Set `XDG_CONFIG_HOME` to a temp dir for isolated runs.
- Without a saved session the app blocks at the QR login, so the command loop does not run offline.

## Layout

- `main.go`: tview layout (header, chat list, rule, messages, input panel, footer), key handling, commands.
- `render.go`: text rendering for messages, chat names and subtitles, help callouts.
- `mouse.go`, `audio.go`, `image.go`, `sticker.go`, `status.go`: the features their names say.
- `kitty.go`: real images in Ghostty/Kitty. Images are placeholder text cells whose colour is the image's number; `afterDraw` sends the visible ones. `messages/photos.go` fetches the open chat's photos into a capped cache.
- `messages/`: session manager (whatsmeow), SQLite storage, LID to phone-number chat merging.
- `config/`: settings and themes. Colours come from `config.T` (Fg, Muted, Subtle, Accent, Accent2, Unread, Ok, Err, Panel); never hard-code colours.
- `third_party/uniseg`: patched rivo/uniseg, wired in with a go.mod replace.

## Gotchas

- `Message.RawData` (the packed WhatsApp proto) is nil for history loaded from disk and for messages already saved; always read it through `msg.Proto()`, which fetches it from SQLite. Saves keep the stored raw unless RawData is set (an empty, non-nil slice clears it). Messages are stored once, in `md.messages[chat]`, with `msgIndex` pointing at them: re-index a chat (`indexChatLocked`) after reordering it.

- tview calls a widget's SetMouseCapture before checking the event is inside it: every capture must check InRect.
- tview measures widths with uniseg, tcell with go-runewidth. Flags, standalone zero-width characters and some symbols disagree and shift rows. Pass display text through `clean()`.
- A full repaint clears the terminal's images: call `syncScreen()`, never `app.Sync()`.
- Chat kinds come from the JID: `@g.us` group (IsCommunity for communities), `@newsletter` channel, `@broadcast` broadcast list, `status@broadcast` the status feed, otherwise a contact.
