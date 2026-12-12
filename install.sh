#!/usr/bin/env bash
# Installs (or updates) whatscli by building it from source.
#
#   curl -fsSL https://raw.githubusercontent.com/nassifdu/whatscli/miasma-and-fixes/install.sh | bash
#
# Run from a checkout (./install.sh) it builds that checkout instead.
# Settings, all optional:
#   BIN_DIR          where the binary goes (default ~/.local/bin)
#   WHATSCLI_SRC     where the source is kept (default ~/.local/share/whatscli/src)
#   WHATSCLI_REPO    git URL to build from
#   WHATSCLI_BRANCH  branch to build
set -euo pipefail

REPO=${WHATSCLI_REPO:-https://github.com/nassifdu/whatscli.git}
BRANCH=${WHATSCLI_BRANCH:-miasma-and-fixes}
SRC=${WHATSCLI_SRC:-$HOME/.local/share/whatscli/src}
BIN_DIR=${BIN_DIR:-$HOME/.local/bin}
GO_MIN=1.26

say() { printf '\033[1m%s\033[0m\n' "$*"; }
fail() { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }
has() { command -v "$1" >/dev/null 2>&1; }

case "$(uname -s)" in
  Darwin) os=mac ;;
  Linux) os=linux ;;
  *) fail "only macOS and Linux are supported by this script; build with 'go build' elsewhere" ;;
esac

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

# a checkout of whatscli next to this script: build that
here=""
if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
  here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
fi
if [ -n "$here" ] && [ -f "$here/go.mod" ] && grep -q '^module github.com/normen/whatscli' "$here/go.mod"; then
  SRC=$here
  say "Building the checkout in $SRC"
elif [ -d "$SRC/.git" ]; then
  say "Updating $SRC"
  git -C "$SRC" fetch --quiet origin "$BRANCH"
  git -C "$SRC" checkout --quiet "$BRANCH"
  git -C "$SRC" merge --quiet --ff-only "origin/$BRANCH" ||
    fail "$SRC has local changes that conflict; update it by hand or remove it"
else
  say "Downloading whatscli to $SRC"
  mkdir -p "$(dirname "$SRC")"
  git clone --quiet --depth 1 --branch "$BRANCH" "$REPO" "$SRC"
fi

say "Building (the first build takes a minute or two)"
mkdir -p "$BIN_DIR"
# -s -w drop debug symbols: a third smaller
(cd "$SRC" && CGO_ENABLED=1 go build -trimpath -ldflags "-s -w" -o "$BIN_DIR/whatscli" .)
say "Installed $BIN_DIR/whatscli"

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
  [ "$os" = mac ] && echo "  brew install ffmpeg"
fi

echo
echo "Run 'whatscli' and scan the QR code with WhatsApp on your phone (Settings > Linked devices)."
echo "Run this script again to update."
