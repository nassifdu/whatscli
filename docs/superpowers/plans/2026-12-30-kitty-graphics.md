# Kitty graphics: plan

Spec: ../specs/2026-12-30-kitty-graphics-design.md. Each task is test-first; `go test ./...` passes after each.

1. `kitty.go`: detection, placeholder text, transmit/delete escapes, and a store that sends only images visible
   on screen (found in the after-draw pass), prepares them off the UI goroutine and evicts the oldest.
2. `messages/photos.go`: photo queue (newest first, two workers, drops other chats' photos) and the capped cache.
3. `image.go`, `sticker.go`, `PrintImage`: use Kitty when active, otherwise the old path unchanged.
4. After-draw pass: undo the highlight's colour swap on image cells and mark the selection beside them.
5. Redraws when a photo arrives keep the scroll position.
6. README, a check in real Ghostty, install.

Watch for: full repaints wiping the terminal's images, a chat bigger than the cache cap (no refetch loop),
missing thumbnails, expired media, corrupt files.
