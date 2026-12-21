# UI motion analysis — conclusion

Applicability analysis of the high-craft UI transition catalog against
the SkyFiles frontend, produced by three parallel code audits. The
generic, cross-project philosophy and pattern catalog lives outside
this repo (`~/.opencode/docs/ui-design/`); this folder is the
SkyFiles-specific application plan.

| File | Scope |
|---|---|
| [shell-and-navigation.md](shell-and-navigation.md) | Toolbar, sidebar, activity bar, inspector tabs, theme/skin toggles, shell grid |
| [files-and-menus.md](files-and-menus.md) | File grid/list, selection, drag & drop, context menus, delete/rename flows, lightbox |
| [feedback-and-overlays.md](feedback-and-overlays.md) | Toasts, dialogs, command palette, wizard, video player, loading/progress states |

## Baseline (all three audits agree)

- Motion is **entrance-only**: a small keyframe vocabulary
  (`modalIn`, `viewIn`, `popIn`, `toastIn`, `inspectorIn`, shimmer)
  sharing one inline easing `cubic-bezier(0.2, 0.8, 0.2, 1)`. There are
  **no exit animations anywhere** — Modal, ContextMenu, Lightbox, and
  the Inspector all unmount instantly.
- No named easing/duration tokens; curves are inline literals.
  `tabular-nums` and a global `prefers-reduced-motion` kill-switch
  (`tokens.css`) already exist and should be kept.
- Skeletons exist and are geometry-aware, but content swaps in abruptly.
- Determinate progress exists only in Transfers/ActivityBar (1 s polling).

## Consolidated priorities

### P1 — do first (flagged independently by multiple audits)

1. **Shared exit-animation foundation.** Every overlay currently
   disappears in one frame. A small helper (keep-mounted exit phase in
   `Modal`/`ContextMenu`/`Lightbox`/inspector) unblocks origin-aware
   menus, delete collapse, and toast dismissal. *All three files.*
2. **Origin-aware context menu** (#7). Placement already measure-clamp-
   flips at the cursor; it just scales from center. Derive
   `transform-origin` in the existing clamp pass + a `menuIn` keyframe.
   *Files-and-menus, Feedback, Shell (P2 there).*
3. **Delete collapse** (#20) with optimistic fold during the existing
   async deletes (sequential awaits already in `store.tsx`), replacing
   the dialog → silent refresh → teleport grid flow. Hold-to-confirm
   (#2) is recommended **against** for file delete — the dialog's
   locked-file guards do real safety work.
4. **Button-to-progress morph** (#6). Upload currently has three
   disconnected signals (toolbar spinner, upload strip, transfer bar);
   dialog buttons swap to spinners and shift width.
5. **Tab pill glide** (#4). Five-plus segmented controls (inspector
   tabs, view toggles, skin/theme pickers) teleport their active fill;
   a single shared pill component fixes all of them.
6. **Skeleton handoff polish** (#5). Settings renders blank while
   loading; video stage blanks to a spinner on seek; thumbnails pop in
   with no fade. Skeleton geometry itself is already good.

### P2 — worthwhile, scoped

- Toggle squash on icon buttons / switch thumbs (#1) — the thumb curve
  exists; add stretch.
- Checkmark draw (#18) for pin/favorite/upload-complete/native mount
  success states (all instant icon swaps today).
- Odometer (#12) for *slow-changing* numbers only (cache total,
  badges) — explicitly not per-second bandwidth readouts.
- Search expand (#8) in the toolbar; wizard step slide in Add Cloud.
- Dark-mode **wallpaper crossfade** instead of a full clip-path wipe
  (glass surfaces repaint too expensively for a full-screen wipe).
- Toast pile compression (#16) above the current 4-card cap, with
  pause-on-hover timers and exit animation.
- Hold-to-confirm (#2) scoped to the uninstall final button only,
  keeping the existing checkbox guard.

### Rejected / deferred (all audits concur)

- Magnetic button (#3), velocity tilt (#9), swipe actions (#17),
  carousel depth (#19): no suitable surfaces in a fixed-grid desktop
  shell; gesture-only patterns also fail keyboard/mouse parity.
- Text decode (#13) on data text: illegible by design; hero-only.
- Liquid heart (#10): at most a star-fill analogue for Favorite.
- Drag lift (#14): internal item dragging does not exist (no move
  operation); revisit only if a move/reorder API lands. OS-file drop
  overlay polish is the scoped subset.
- Full dark-mode wipe (#11): wallpaper crossfade is the pragmatic form.

## Recommended sequence

1. Exit-animation foundation + origin-aware context menu (small, pervasive).
2. Tab pill glide shared component; checkmark-draw success states.
3. Delete collapse in file flows; button-to-progress for uploads.
4. Skeleton handoff fixes (Settings blank state, video seek, thumbnail fade).
5. P2 items as touched surfaces come up for other work.

All sketches in the three analyses are CSS/WAAPI-only against the
existing token system — no new animation dependency is required.
