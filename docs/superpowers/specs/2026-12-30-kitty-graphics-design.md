# Kitty graphics: design (approved 2026-12-30)

**Why:** photos, stickers and status previews should be real pixels in Ghostty, not half blocks.

- **Approaches:** (picked) Unicode placeholders, images tied to text cells, so scrolling, clipping and popups keep working;
  placement at fixed screen positions, repainted on every scroll; Sixel, which Ghostty lacks.
- **Setting:** `[ui] graphics = auto | kitty | blocks`. Auto means Kitty in Ghostty and Kitty, half blocks elsewhere and in tmux.
- **Size and position** stay as they are. Transparent sticker edges show the message tint. Animated stickers stay on their first frame.
- **Photos** of the loaded part of the open chat download automatically, two at a time, into a size-capped cache.
  The thumbnail (or label) shows first. Photos that can't be fetched keep it. Only in Kitty mode.
- **`s`** draws the full photo at pane size with Kitty; `show_command`, then half blocks, are the fallback.
- **Selecting** a message leaves its image intact.
- **Not doing:** animation, video download, Sixel.
