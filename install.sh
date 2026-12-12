#!/usr/bin/env bash
# Installs (or updates) whatscli on macOS or Linux.
#
#   curl -fsSL https://raw.githubusercontent.com/nassifdu/whatscli/miasma-and-fixes/install.sh | bash
#
# It downloads the latest release build for your system. With no release
# for it (or WHATSCLI_BUILD=1) it builds from source instead, which needs
# git, Go and a C compiler. Run from a checkout (./install.sh) it builds that
# checkout. Settings, all optional:
#   BIN_DIR          where the binary goes (default ~/.local/bin)
#   WHATSCLI_BUILD   1: always build from source
#   WHATSCLI_SRC     where the source is kept (default ~/.local/share/whatscli/src)
#   WHATSCLI_REPO    GitHub repository (default nassifdu/whatscli)
#   WHATSCLI_BRANCH  branch to build
set -euo pipefail

REPO=${WHATSCLI_REPO:-nassifdu/whatscli}
BRANCH=${WHATSCLI_BRANCH:-miasma-and-fixes}
SRC=${WHATSCLI_SRC:-$HOME/.local/share/whatscli/src}
BIN_DIR=${BIN_DIR:-$HOME/.local/bin}
GO_MIN=1.26

say() { printf '\033[1m%s\033[0m\n' "$*"; }
fail() { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }
has() { command -v "$1" >/dev/null 2>&1; }

case "$(uname -s)" in
  Darwin) os=mac asset_os=macos ;;
  Linux) os=linux asset_os=linux ;;
  *) fail "this script is for macOS and Linux; on Windows use install.ps1 (see the README)" ;;
esac
case "$(uname -m)" in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) arch="" ;;
esac

# tells what else to do once whatscli is in place
finish() {
  say "Installed $("$BIN_DIR/whatscli" --version 2>/dev/null || echo whatscli) to $BIN_DIR/whatscli"
  case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *)
      shell_rc="~/.profile"
      case "${SHELL:-}" in
        */zsh) shell_rc="~/.zshrc" ;;
        */bash) shell_rc="~/.bashrc" ;;
      esac
      echo
      echo "$BIN_DIR is not on your PATH. Add it with:"
      echo "  echo 'export PATH=\"$BIN_DIR:\$PATH\"' >> $shell_rc"
      ;;
  esac
  # optional programs that make media work better
  extras=()
  has ffplay || has mpv || extras+=("ffmpeg or mpv: play voice notes and audio (with speed and seeking)")
  has ffmpeg || extras+=("ffmpeg: draw stickers in the chat")
  if [ ${#extras[@]} -gt 0 ]; then
    echo
    echo "Optional, not installed:"
    for e in "${extras[@]}"; do echo "  - $e"; done
    if [ "$os" = mac ]; then echo "  brew install ffmpeg"; fi
  fi
  echo
  echo "Run 'whatscli' and scan the QR code with WhatsApp on your phone (Settings > Linked devices)."
  echo "Run this script again to update."
  exit 0
}

# a checkout of whatscli next to this script: build that
here=""
if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
  here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
  if ! { [ -f "$here/go.mod" ] && grep -q '^module github.com/normen/whatscli' "$here/go.mod"; }; then
    here=""
  fi
fi

# the release build, when there is one for this system
if [ -z "$here" ] && [ "${WHATSCLI_BUILD:-}" != 1 ] && [ -n "$arch" ]; then
  url="https://github.com/$REPO/releases/latest/download/whatscli-$asset_os-$arch.tar.gz"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  if curl -fsSL "$url" -o "$tmp/whatscli.tar.gz" 2>/dev/null; then
    say "Downloaded the latest release"
    tar -xzf "$tmp/whatscli.tar.gz" -C "$tmp"
    mkdir -p "$BIN_DIR"
    chmod +x "$tmp/whatscli"
    # moved over the old one, not written into it: a running whatscli keeps its file
    mv -f "$tmp/whatscli" "$BIN_DIR/whatscli"
    finish
  fi
  say "No release build for $asset_os-$arch yet, building from source"
fi

hint() {
  case "$os:$1" in
    mac:go) echo "brew install go   (or https://go.dev/dl/)" ;;
    mac:cc) echo "xcode-select --install" ;;
    mac:git) echo "xcode-select --install" ;;
    linux:go) echo "https://go.dev/dl/ (distribution packages are often too old)" ;;
    linux:cc) echo "sudo apt install build-essential   (or your distribution's gcc package)" ;;
    linux:git) echo "sudo apt install git   (or your distribution's git package)" ;;
  esac
}

# what's needed to build: git, Go 1.26+, a C compiler (for SQLite)
missing=0
for tool in git go cc; do
  if ! has "$tool"; then
    printf 'missing %s: %s\n' "$tool" "$(hint "$tool")" >&2
    missing=1
  fi
done
[ "$missing" = 0 ] || fail "install the tools above, then run this again"

go_version=$(go env GOVERSION | sed 's/^go//')
if [ "$(printf '%s\n%s\n' "$GO_MIN" "$go_version" | sort -V | head -n1)" != "$GO_MIN" ]; then
  fail "Go $go_version is too old, whatscli needs $GO_MIN or newer: $(hint go)"
fi

if [ -n "$here" ]; then
  SRC=$here
  say "Building the checkout in $SRC"
elif [ -d "$SRC/.git" ]; then
  say "Updating $SRC"
  git -C "$SRC" fetch --quiet origin "$BRANCH"
  git -C "$SRC" checkout --quiet "$BRANCH"
  git -C "$SRC" merge --quiet --ff-only "origin/$BRANCH" ||
    fail "$SRC has local changes that conflict; update it by hand or remove it"
else
  say "Downloading the source to $SRC"
  mkdir -p "$(dirname "$SRC")"
  git clone --quiet --depth 1 --branch "$BRANCH" "https://github.com/$REPO.git" "$SRC"
fi

say "Building (the first build takes a minute or two)"
mkdir -p "$BIN_DIR"
version=$(git -C "$SRC" describe --tags --always 2>/dev/null || echo dev)
# -s -w drop debug symbols: a third smaller. Built beside the old binary and
# moved over it, so a running whatscli keeps its file.
(cd "$SRC" && CGO_ENABLED=1 go build -trimpath -ldflags "-s -w -X main.VERSION=$version" -o "$BIN_DIR/.whatscli.new" .)
mv -f "$BIN_DIR/.whatscli.new" "$BIN_DIR/whatscli"
finish
