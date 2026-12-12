# whatscli

> **This is a fork of [normen/whatscli](https://github.com/normen/whatscli)** with the following changes:
>
> - Rebuilt against the latest `whatsmeow`, which fixes the `err-client-outdated` login error
> - Chats are split into Contacts, Groups, Channels and Status tabs in the header, under a wordmark in the theme's green. Ctrl+T cycles them (`next_tab` / `prev_tab` under `[keymap]`); 1-4 or ←/→ switch them from the chat list, or click one. Communities count as groups, broadcast lists as contacts. The tab you were on is remembered (`tab` under `[ui]`); `brand` under `[colors]` changes the wordmark colour
> - Redesigned UI in the style of agent CLIs like OpenCode: no boxes, the terminal's own (transparent) background, grouped messages with day separators, your messages in tinted panels with an accent bar, chat list with previews and unread badges, a panel input with the chat (or reply) shown under it, and a key-hint footer
> - Optional delivery receipts next to your messages (sent, delivered, read), off by default; pick a style with `/receipts <name>` (`off`, `circles`, `checks`, `dots`, `arrows`, `ticks`)
> - Replies: select a message with Ctrl+W, press `r`, type and send (Esc cancels); quoted replies show the quoted line. Delete-for-everyone moved to `x`
> - Fixes rows shifting and stray characters left by emoji with a variation selector (and Ctrl+L redraws the screen); command output no longer loses its blank line or indent
> - Themes: `miasma` (default), `catppuccin`, `everforest`, `gruvbox`, `nord`, `rose-pine`, `tokyo-night` and `terminal` (follows your terminal's ANSI colours). Pick one with `/theme <name>` (saved) or `theme` under `[ui]`; `transparent = false` paints the theme's background; any `[colors]` key overrides the theme
> - Message history is saved locally (`messages.db` in the config folder) instead of being lost on exit; opening a chat with few messages fetches older ones from the phone automatically; new device links request the full history (`history_sync_days`, default 365)
> - Multi-line input box (Option+Enter or Ctrl+J for a new line, Up/Down move within it); Tab / Shift+Tab switch chats; Shift+Up/Down scroll history
> - Mouse support, on by default: click a chat to open it, click a message to select it (its keys show under the input), double-click to open an attachment or play a voice note, scroll with the wheel. Hold Option (macOS) or Shift to select text with the terminal; `/mouse` turns it off (saved)
> - Emoji reactions: shown under the message they react to (yours in the accent colour). Select a message and press `e`, then `1`-`6` for 👍 ❤️ 😂 😮 😢 🙏 or type any emoji and press Enter (Enter on nothing removes yours)
> - Stickers are drawn in the chat with half-block characters (`sticker_size` columns wide under `[ui]`, 24 by default, 0 for just a label); ffmpeg decodes them, animated ones show their first frame
> - Replies: the quoted line and the reply are joined with │ and └
> - Help, command output and errors appear in callouts with a thin bar on the left, separate from messages
> - On macOS, videos open in QuickTime Player instead of the TV app
> - Voice notes show their waveform (in braille) and length; while one plays the played part fills in and the time counts up, and the next voice note in the chat plays after it. Click anywhere on a waveform to play from there; `>` on a selected voice note cycles 1×, 1.5× and 2× (`message_speed` under `[keymap]`; seeking and speed need ffplay or mpv)
> - Audio and voice notes play in the background (`o` or double-click; again to stop, or `/stop`) with mpv, ffplay, paplay/aplay or afplay, whichever is installed first, instead of opening another app. Set `audio_command` under `[general]` to pick a player. Downloaded attachments open without a connection
> - Much faster loading: cached contact lookups, batched redraws and chat-list rebuilds, SQLite WAL
> - Opening big groups no longer freezes the UI: chat switching is non-blocking and only the latest 500 messages render (`max_display_messages` under `[general]`)
> - Panics are caught and written to `crash.log` in the config folder; reconnecting no longer leaves a stale connection running
>
> Build from source with `go build -o whatscli .` (the upstream release binaries are not built from this fork).

A command line interface for WhatsApp, based on [go-whatsmeow](https://github.com/tulir/whatsmeow) and [tview](https://github.com/rivo/tview)

![whatscli-screenshot](/doc/screenshot.png?raw=true "WhatsCLI 0.6.5")

## Features

Things that work.

- Sending and receiving WhatsApp messages in a command line app
- Connects through the Web App API without a browser
- Uses QR code for simple setup
- Allows downloading and opening image/video/audio/document attachments
- Allows sending images, video, audio and documents
- Allows color customization
- Allows basic group management
- Supports desktop notifications
- Binaries for Windows, Mac, Linux and RaspBerry Pi

### Caveats

Heres some things you might expect to work that don't. Plus some other things I should mention.

- Message history depends on what WhatsApp syncs to companion devices and may require `/backlog`
- No automation of messages, no sending of messages through shell commands
- Meta obviously doesn't endorse or like these kinds of apps and they're likely to break when WhatsApp changes stuff in their web app

## Similar Apps

Similar but more features:
- [Nchat](https://github.com/d99kris/nchat)

## Installation

How to get it running and how to use it

### Latest Release

Always fresh, always up to date.

- Download a release
- Put the binary in your PATH (optional)
- Run with `whatscli` (or double-click)
- Scan the QR code with WhatsApp on your phone (resize shell or change font size to see whole code)

### Package Managers

Some ways to install via package managers are supported but the installed version might be out of date.

#### MacOS (homebrew)

- `brew install normen/tap/whatscli`

#### Arch Linux (AUR)

- `https://aur.archlinux.org/packages/whatscli/`

## Usage

Most information, all commands and key bindings are availabe through the in-app help, simply type `/help` and/or `/commands`.

### Login

When starting up, whatscli will immediately try to connect to the WhatsApp server to log in. Keep your phone ready to scan the appearing QR code in WhatsApp on your Phone. If you don't manage to scan the code quick enough just restart the application. If you can not see the whole QR code, reduce the font size of your terminal or increase the window size.

After scanning the QR code the chats should be populated. After you have done this once, whatscli will be able to log into WhatsApp automatically on start. To log out of WhapsApp completely type `/logout`.

### Messaging / Commands

Select a chat on the left and start typing in the input field at the bottom to send messages. Switch between the chat list and the input fiel with `<Tab>`.

For issuing commands the same input field is used. By default commands are prefixed with `/`. You can for example use the `/sendimage /path/to/file.jpg` command to send images, see `/help` for more commands.

When paths are given for commands you don't need to surround the path in quotes, even if it contains spaces. Also don't prefix spaces with backslashes (as the copy-paste function of MacOS does for example).

### Messages

When pressing `Ctrl-w` (default mapping) you enter "message selection mode" which allows selecting a single message and performing operations on them. For example pressing `o` while a message is selected allows opening any attachments through an external application.

#### Status

Statuses from the last 24 hours are in the **Status** entry pinned to the top of the chat list (a green count shows how many you haven't seen; contacts with one get a green dot). It opens a feed, new ones first. Select a status with `Ctrl-w`, then `o` opens it and `r` replies in that person's chat. Viewing statuses doesn't tell the people who posted them.

#### Read receipts

Opening a chat does not mark it as read, so nobody sees blue ticks until you choose to: press `Ctrl-n` (default mapping) or type `/read` to mark the open chat read. Chats you read on your phone clear here too.

#### Image display

You can display images in whatscli using external programs that convert the image to UTF characters. I found that `jp2a` works well for jpeg images, it is available through package managers on most systems. However the "image quality" leaves a lot to be desired. The [PIXterm](https://github.com/eliukblau/pixterm) app allows displaying true-color versions of the images which are quite recognizable already.

If the configured program isn't installed, `s` draws the image itself in colour blocks. To configure the used command and its parameters edit the `show_command` parameter in `whatscli.config`, see `/help` for the config file location.

#### Copy-Pasting User IDs

Some commands such as the `/add` and `/remove` require a "user id" as their input. You can copy the user ID of a selected chat or a selected message to the clipboard with `Ctrl-c` (default mapping) and easily append them to the current input using `Ctrl-v`.

### Notifications

The app supports basic desktop notifications through the `gen2brain/beeep` library, to enable it set `enable_notifications = true` in `whatscli.config`. Set `use_terminal_bell = true` to ring your terminal's bell instead of sending a desktop notification.

### Configuration

Most key bindings, colors and other options can be configured in the `whatscli.config` file, the `/help` command shows its location.

## Development

This app started as my first attempt at writing something in go. Some areas that are marked with `TODO` can still be improved but work mostly. If you want to contribute features or improve the code thats great, send a PR and we can discuss.

### Building

Using a recent version of go, building should be straightforward. Either use `go build`, `go run` etc. or use the included Makefile.

### Structure Overview

The `main.go` contains most UI elements which are based around a tview app running on the main routine. It uses a keymap configuration based on the tslocum/cbind library. Apart from that it mostly manages the selection of messages in the current chat as well as displaying the messages and chat list that the session manager sends.

The `messages/session_manager.go` runs a separate go routine to receive messages from the `go-whatsmeow` library which in turn runs the websocket connection to the WhatsApp server. The session manager receives the messages from `go-whatsmeow` and the commands from the UI via channels that it drains on its main routine. It then updates the UI accordingly using the `UiMessageHandler` interface. This ensures "thread safe" management of the connection and data while both UI and network connection run separately.

Session manager is designed "object like", the MessageDatabase in `messages/storage.go` is similar and somewhat linked to the session manager. In theory the session manager could be run multiple times (multiple accounts) or a different implementation of a session manager could connect to a different service like e.g. Telegram.

In `messages/messages.go` most interfaces and data structures for communication are kept.

The `config/settings.go` keeps a singleton `Config` struct with the config that is loaded via the gopkg.in/ini.v1 library when the app starts. This makes it easy to quickly add new configuration items with default values that can be used across the app.

## License

This software is released under MIT license. Remember that this gives you all freedom except for slapping your name on it.
