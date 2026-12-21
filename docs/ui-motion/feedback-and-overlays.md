# UI Motion — Feedback, Overlays, Loading & Progress

> Scope: `frontend/src/components/Toasts.tsx`, `CommandPalette.tsx`,
> `AddCloudModal.tsx`, `MountsPage.tsx`, `MountDialog.tsx`, `VideoPlayer.tsx`,
> `SettingsPage.tsx` (danger zone), `Modal.tsx`, `Dialogs.tsx`,
> `ContextMenu.tsx`, `TransfersPanel.tsx`, `ActivityBar.tsx`, `Toolbar.tsx`,
> `FileItems.tsx` / `FilesView.tsx` / `Inspector.tsx` (pin/favorite surfaces),
> `frontend/src/state/store.tsx` (toasts, transfers, uploading), and all of
> `frontend/src/styles/*.css`.
> Stack constraint honoured throughout: Wails v3 + React 18, hand-rolled CSS
> design tokens, no Tailwind, no Motion library, `lucide-react` icons. Every
> sketch below is plain CSS custom properties / keyframes + small React state.
> No new dependency is proposed.

## 0. Baseline inventory (evidence for everything below)

### 0.1 Existing keyframes — complete list (16)

| Keyframe | Defined | Effect |
|---|---|---|
| `spin` | `tokens.css:612-616` | `rotate(360deg)`, used via `.spin` (`tokens.css:608-610`) on `<Loader2>` everywhere |
| `fadeIn` | `tokens.css:618-625` | opacity 0→1; overlays, palette, lightbox, drop overlay |
| `modalIn` | `tokens.css:627-636` | opacity + `translateY(10px) scale(0.975)` → none; modal, boot card, context menu |
| `paletteIn` | `tokens.css:638-647` | opacity + `translateY(-8px) scale(0.985)` → none |
| `toastIn` | `tokens.css:649-658` | opacity + `translateY(10px) scale(0.96)` → none |
| `viewIn` | `tokens.css:660-669` | opacity + `translateY(4px)`; page scroll, mount cards, selection bar |
| `inspectorIn` | `tokens.css:671-680` | opacity + `translateX(10px)` |
| `popIn` | `tokens.css:682-691` | `scale(0.6)→1`; **only** `.select-mark` (`files.css:405`) |
| `shimmer` | `tokens.css:693-700` | `background-position` sweep; `.sk` skeletons (`files.css:790`) |
| `pulseDot` | `tokens.css:702-710` | box-shadow ring; mount status dot, video demo dot |
| `bootBar` | `tokens.css:788-795` | indeterminate bar sweep; boot bar + `.upload-strip-bar` (`files.css:244`) |
| `activityPulse` | `activity.css:93-106` | expanding ring on live activity glyph |
| `activityShimmer` | `activity.css:216-220` | `translateX(-100%→100%)` sheen on progress bars |
| `videoKenBurns` | `activity.css:1010-1017` | demo art slow zoom |
| `blobA` / `blobB` | `shell.css:106,115` | ambient desktop backdrop blobs (out of scope) |

Dominant easing is `cubic-bezier(0.2, 0.8, 0.2, 1)` (modal/palette/toast/context
menu) and `ease` (select-mark, view). There is **no spring/overshoot token**
except the toggle thumb (`tokens.css:1174`).

### 0.2 Structural gaps that recur below

1. **No exit animations anywhere.** Every overlay is mount-only and unmounts
   instantly on a conditional render: palette `if (!paletteOpen) return null`
   (`CommandPalette.tsx:114`), toasts `if (!toasts.length) return null`
   (`Toasts.tsx:14`), `Modal` has no closing state (`Modal.tsx:12-26`, portal
   returned unconditionally while mounted), context menu
   `if (!contextMenu) return null` (`ContextMenu.tsx:94`). Reversibility
   (enter/exit symmetry) is therefore absent by construction.
2. **No origin awareness.** `modalIn` / `paletteIn` / `toastIn` all transform
   from the element's own centre (no `transform-origin` is set anywhere except
   `.video-demo-art`, `activity.css:1003`). Triggers do not pass geometry:
   `openModal` stores only `{type, …}` (`store.tsx:708-712`), `Modal` props
   carry no anchor (`Modal.tsx:12-26`).
3. **Substitution instead of continuity** in wizard steps, video strategy
   switches, mount/unmount and delete (details per pattern).
4. **Reduced motion is already handled globally**: `tokens.css:1470-1479`
   collapses all animation/transition durations to `0.001ms`, plus targeted
   resets for activity/video (`activity.css:1515-1530`). Any new motion must
   simply not opt out of this — no extra `@media` block needed if it reuses
   the shared keyframe/transition vocabulary.
5. **Numbers already use `font-variant-numeric: tabular-nums`** in the hot
   spots (`activity.css:114,250,421,653,742`; `pages.css:721,833`), and byte
   values are formatted centrally (`lib/format.ts:4,124` —
   `formatBytes`/`formatSpeed`, imported by every surface below). This makes
   an odometer (§12) feasible without layout jitter work.

### 0.3 Loading inventory — spinner vs skeleton today

- **Skeleton (`.sk` + `shimmer`)**: file/favorite/recent lists only.
  `FilesSkeleton`/`RowsSkeleton` (`FileItems.tsx:311-355`), CSS
  `files.css:780-851`, used when `loading` in `FilesView.tsx:618-619`
  (files) and `:719-720` (favorites). A 230 ms minimum nav delay
  (`store.tsx:93`, `MIN_NAV_DELAY`) suppresses skeleton flash and is applied
  in `fetchListing` (`store.tsx:404-410`).
- **Spinner (`.spin` on `Loader2`)**: everything else — every busy submit
  button (AddCloud `AddCloudModal.tsx:469`, MountDialog `:242`, Dialogs
  `:112,241,343,445`, Settings clear-cache `:615,624,633`, TransfersPanel
  clear `:406`), toolbar search/upload/mount icons (`Toolbar.tsx:259,358,380`),
  palette search (`CommandPalette.tsx:330,348`), sidebar (`Sidebar.tsx:207`),
  upload strip (`FilesView.tsx:600`), video buffering (`VideoPlayer.tsx:435`).
- **Determinate progress**: real bars with `width` transition + shimmer exist
  only in the transfers surfaces — `TransfersPanel.tsx:222-236` +
  `activity.css:685-732` (`width 800ms linear` + `activityShimmer`), and the
  activity bar (`ActivityBar.tsx:107-116`, `activity.css:178-214`, `900ms
  linear`). Fed by 1 s polling (`store.tsx:1339-1361`).
- **Indeterminate bar**: boot bar and upload strip only (`bootBar`).
- **No loading state at all**: `MountsPage` (mount/unmount are fire-and-forget,
  `store.tsx:1049-1079`), `SettingsPage` stats area (early return renders an
  empty page, `SettingsPage.tsx:300`).

---

## 1. Feedback buttons

### 1.1 `toggle-squash` — press squashes, releases with intent

- **Verdict: Partial.** `.btn:active` does `translateY(0.5px) scale(0.992)`
  (`tokens.css:839-841`) — a press dip, but 0.8% is barely perceptible and
  there is no release overshoot. The one true squash-and-settle in the app is
  the switch thumb: `transition: transform 180ms cubic-bezier(0.3,0.9,0.3,1.1)`
  (`tokens.css:1174`) on `.toggle-thumb` (`:1165-1183`). Icon buttons — the
  actual toggle surfaces for favorite/pin (Inspector star
  `Inspector.tsx:183-192`, pin quick-action `FileItems.tsx:143-156`, toolbar
  star `Toolbar.tsx:291-306`) — have **no transform transition at all**:
  `.icon-btn` transitions only `background/color/box-shadow`
  (`tokens.css:979`), and `.seg-btn` likewise (`tokens.css:1036`). Star
  state changes are instant fill swaps (`fill={… ? 'currentColor' : 'none'}`).
- **Applicability: High.** Pin/favorite/selection toggles are the most
  repeated micro-interactions in the app and currently give zero tactile
  read-back at the point of touch (feedback arrives later, via toast —
  `store.tsx:809-867`).
- **Sketch (S):** one shared token + two rules, no JSX change except a class
  already present (`is-starred`, `is-on`, `is-active`):
  ```css
  :root { --ease-pop: cubic-bezier(0.34, 1.56, 0.64, 1); } /* settle, not bounce-loop */
  .icon-btn, .seg-btn { transition: background 140ms ease, color 140ms ease,
    box-shadow 140ms ease, transform 160ms var(--ease-pop); }
  .icon-btn:active:not(:disabled) { transform: scale(0.9); }
  .icon-btn.is-starred svg, .quick-btn.is-on svg { animation: popIn 220ms var(--ease-pop); }
  ```
  `popIn` already exists (`tokens.css:682-691`) and is proven on
  `.select-mark` (`files.css:405`); re-triggering it on state flip needs the
  icon keyed by state (`key={String(file.favorite)}`) — one line per surface.
  Reduced-motion: global collapse (`tokens.css:1470-1479`) already neuters it.
- **Priority: P1 · Effort: S.**

### 1.2 `hold-to-confirm` — press-and-hold fills, then fires

- **Verdict: Absent.** The destructive flows are click-to-open + click-to-fire:
  Settings danger zone button just opens the modal
  (`SettingsPage.tsx:766-768`); the uninstall dialog gates on a checkbox
  (`Dialogs.tsx:425-438`, `.check-row`/`.check-box` in `overlays.css:993-1047`)
  and then a normal click button disabled until checked
  (`Dialogs.tsx:444-447`). Delete is a plain modal confirm
  (`Dialogs.tsx:342-345`). No pointer-hold, timer, or fill-progress exists
  anywhere in `frontend/src`.
- **Applicability: Medium.** The uninstall action is irreversible and
  app-wiping (`Dialogs.tsx:369-375` → `store.tsx:1158-1201`), so a deliberate
  hold on the *final* button is a genuine fit. But the existing checkbox
  carries legalistic clarity ("I understand that offline files, accounts and
  credentials will be removed…", `Dialogs.tsx:435-437`) that a hold does not
  replace — hold must be an *additional* gate after the checkbox, not a
  substitute. For routine Delete (`Dialogs.tsx:254-350`) a hold would be
  friction without proportional risk (modal already confirms).
- **Sketch (M):** keep the checkbox; make the final button hold-to-confirm
  with a fill driven by a CSS custom property and a rAF/pointer timer:
  ```css
  .btn--hold { position: relative; overflow: hidden; }
  .btn--hold::after { content:""; position:absolute; inset:0; background:rgba(255,255,255,.22);
    transform-origin:left; transform:scaleX(var(--hold,0)); }
  ```
  ```tsx
  const HOLD_MS = 900; // pointerdown → rAF loop sets --hold 0→1; pointerup/leave resets;
                       // onComplete → submit(). Keyboard: keydown Space/Enter starts,
                       // keyup cancels; :focus-visible ring stays. aria-describedby announces "press and hold".
  ```
  Cancel-on-release makes it reversible mid-gesture (principle: reversibility).
  Under `prefers-reduced-motion` the *fill* still works (it is state, not
  motion) — keep the duration, drop any scale.
- **Priority: P2 · Effort: M.** Only for `UninstallDialog`'s final button;
  explicitly not for Delete.

### 1.3 `magnetic-button` — button attracted to cursor

- **Verdict: Absent.** No `mousemove` transform exists on any button; `.btn`
  transitions are colour/shadow/press only (`tokens.css:835-837`).
- **Applicability: None.** SkyFiles is a dense desktop file manager (Wails
  window, precise grid/list targeting, 28-32px icon buttons —
  `tokens.css:991-1001`). Magnetic pull would fight click precision and
  platform conventions on all three skins. Recorded here so the pattern is
  consciously rejected, not missed.
- **Sketch:** none recommended.
- **Priority: P3 (reject) · Effort: L if attempted.**

### 1.4 `liquid-heart` — favorite bursts/blobs (mapped to the star)

- **Verdict: Absent (nearest analogue: instant star fill).** Favorite toggles
  swap `fill` instantly: Inspector (`Inspector.tsx:191`), toolbar
  (`Toolbar.tsx:305`), context menu (`ContextMenu.tsx:191`), selection bar
  (`FilesView.tsx:166`). A filled star also appears as a static mark
  (`FileItems.tsx:178,247`). No scale, particle, or blob morph.
- **Applicability: Medium** — but only in its reduced form (pop + fill sweep),
  bundled with §1.1/§1.8. Particle bursts would be off-brand for a pro tool
  and noisy under rapid multi-select starring (`store.tsx:826-846` stars many
  files at once).
- **Sketch (S):** reuse the §1.1 `popIn` retrigger on the star svg; optionally
  sweep `fill-opacity` 0→1 over 180ms via CSS on `.is-starred svg path` —
  lucide renders `fill="currentColor"` as an attribute, so a CSS-only sweep
  needs the attribute removed and `fill` set in CSS. Keep it to the pop.
- **Priority: P2 · Effort: S** (folded into §1.1; do not build particles).

### 1.5 `button-to-progress` — button morphs into its own progress bar, then back

- **Verdict: Partial — the pieces exist but are disconnected.**
  - Submit buttons *substitute* content: icon swaps to a spinning `Loader2`
    and the label swaps (`AddCloudModal.tsx:467-476` — `Plus/ExternalLink` →
    spin + `busyLabel` "Waiting for sign-in…"/"Adding cloud…",
    `:223`; same pattern `MountDialog.tsx:241-244`, `Dialogs.tsx:111-114,
    240-243, 342-345, 444-447`, Settings clear-cache `SettingsPage.tsx:615,624,633`).
    The button box never changes; nothing fills.
  - Upload has **three unconnected signals**: the toolbar Upload button only
    swaps its icon to spin (`Toolbar.tsx:358-359`); a separate full-width
    strip appears in the files view with an indeterminate `bootBar`
    (`FilesView.tsx:598-606`, `files.css:215-245`); and the store exposes only
    a boolean `uploading` (`store.tsx:345,942,963`) — while the *same* upload,
    once registered as a transfer record, gets a real determinate bar in the
    panel/activity bar (`TransfersPanel.tsx:235`, `activity.css:696-702`).
    The user's eye must jump button → strip → activity bar.
  - OAuth is the worst case: "Waiting for sign-in…" (`AddCloudModal.tsx:223`)
    sits in the submit button with no indication of elapsed state while the
    browser round-trip happens.
- **Applicability: High.** This is the single most visible "continuity over
  substitution" violation in the feedback scope, and the determinate
  machinery (transfer records, `progressPct`) already exists to feed it.
- **Sketch (M indeterminate-first, L for true determinate):**
  ```css
  .btn--progress { position:relative; overflow:hidden; }
  .btn--progress .btn-fill { position:absolute; inset:0; width:var(--pct,0%);
    background:color-mix(in srgb, #fff 22%, transparent); transition:width 300ms linear; }
  .btn--progress.is-indeterminate .btn-fill { width:40%; animation:bootBar 1.1s ease-in-out infinite; }
  ```
  1. Add `is-progress` + `<span class="btn-fill"/>` to the busy submit buttons
     (AddCloud `:467`, MountDialog `:241`, Dialogs submits) — label/icon swap
     stays, but the fill animates *inside the same box* and the button no
     longer just greys out (`tokens.css:874-878`).
  2. Toolbar Upload (`Toolbar.tsx:350-360`): drive `--pct` from the matching
     active upload transfer (`transfers` from store, `progressPct` logic at
     `TransfersPanel.tsx:55-58`) when present; fall back to indeterminate
     while only `uploading===true`. On completion, §1.8 check-draw replaces
     the fill for ~600ms, then the button restores (morph back, not swap).
     True determinate upload % requires the API layer to surface per-file
     progress into `uploadToCurrent` (`store.tsx:927-965`) — flag as the L
     portion; the morph itself is M with the transfer record as source.
- **Priority: P1 · Effort: M** (indeterminate morph + transfer-sourced fill).

### 1.6 `checkmark-draw` — circle closes, tick draws itself

- **Verdict: Absent as a drawn stroke; Present only as instant icon swaps.**
  Success is communicated by lucide glyphs appearing in one frame:
  `CheckCircle2` toast icon (`Toasts.tsx:5-10,21-23`), completed transfer
  (`TransfersPanel.tsx:182-183`), idle activity badge
  (`ActivityBar.tsx:144`), pinned state swapping `Pin`→`CheckCircle2`
  (`Inspector.tsx:253`), uninstall checkbox tick conditional-render
  (`Dialogs.tsx:432-434`, styled `overlays.css:1039-1042`). No SVG
  `stroke-dasharray` animation exists in any CSS file.
- **Applicability: High** for the three named moments: pin completed
  (`store.tsx:848-900`), favorite added (`:809-846`), upload complete
  (`:927-965`). Today all three are felt only via a toast arriving after a
  `refreshAll()` round-trip (`store.tsx:813,856,949`) — the control itself
  never confirms. A 300-400ms self-draw on the control closes the loop at
  the point of action.
- **Sketch (S–M):** one tiny inline-SVG component, no dependency (lucide
  icons are stroke-based but not animatable per-path via CSS classes):
  ```tsx
  // DrawCheck: circle + polyline, triggered by .is-done on mount (key remount)
  <svg className="draw-check" viewBox="0 0 24 24" aria-hidden="true">
    <circle cx="12" cy="12" r="10"/><polyline points="8,12.5 11,15.5 16,9"/>
  </svg>
  ```
  ```css
  .draw-check circle { fill:none; stroke:currentColor; stroke-width:2;
    stroke-dasharray:63; stroke-dashoffset:63; animation:drawCircle 320ms ease forwards; }
  .draw-check polyline { fill:none; stroke:currentColor; stroke-width:2.4; stroke-linecap:round;
    stroke-dasharray:16; stroke-dashoffset:16; animation:drawTick 200ms ease 240ms forwards; }
  ```
  Mount points, in order: (1) Inspector pin action replaces `CheckCircle2`
  (`Inspector.tsx:253`) for pinned state *transition only* — render the
  static lucide icon for the steady state, the draw version keyed on the
  flip; (2) toolbar Upload button success beat (§1.5); (3) success toast icon
  (`Toasts.tsx:21-23`) — keyed by toast `id` it replays per toast. Keep
  steady-state rendering identical to today to avoid churn.
- **Priority: P1 · Effort: S** (component) **+ S per mount point.**

---

## 2. Overlays

### 2.1 `origin-aware-menu/popover` — surface grows from its trigger

- **Verdict: Partial (context menu is close; dialogs/palette are not).**
  - Context menu: positioned at the cursor and clamped to the viewport
    (`ContextMenu.tsx:76-92`, style at `:258`), animated with `modalIn`
    130ms (`overlays.css:1286-1293`). But `modalIn` scales from centre
    (`tokens.css:627-636`) with no `transform-origin` tied to the click
    point, so it *appears* at the cursor rather than *growing from* it.
  - Everything else is centre-screen: `.overlay` flex-centres the modal
    (`overlays.css:5-17`), `.modal` uses `modalIn` 210ms (`:34`), palette is
    top-centred with `paletteIn` (`overlays.css:1053-1081`). No trigger
    geometry reaches any of them (see §0.2.2).
  - The quick-actions "…" button already computes its target's bounding rect
    (`FileItems.tsx:163-166`) — proof the pattern is feasible locally; it
    just isn't used as an animation origin.
- **Applicability: High for the context menu; Medium for dialogs; Low for
  the palette** (keyboard-invoked `Ctrl/Cmd+K`, `CommandPalette.tsx:68-75` —
  there is no pointer origin; a slight downward settle from top centre is
  correct already).
- **Sketch (S for menu, M for dialogs):**
  ```css
  .ctx-menu { transform-origin: var(--ox, 12px) var(--oy, 12px); animation: popFrom 150ms cubic-bezier(0.2,0.8,0.2,1); }
  @keyframes popFrom { from { opacity:0; transform:scale(0.92); } to { opacity:1; transform:none; } }
  ```
  In `ContextMenu.tsx`'s existing `useLayoutEffect` (`:76-92`), after clamping,
  set `--ox/--oy` = click point relative to the final menu rect (accounting
  for the flip-up case at `:89`). Zero new state plumbing.
  For dialogs (optional, second step): `openModal` callers that have a rect
  (row "…", MountsPage buttons `MountsPage.tsx:181-183,194-199`) store it in
  the modal state (`store.tsx:72-80` union already carries payloads); `Modal`
  sets `--ox/--oy` from it before paint. Centre-origin `modalIn` remains the
  fallback when no rect was supplied. Do **not** attempt origin for
  `AddCloudModal` opened from the palette (`CommandPalette.tsx:184-191`) —
  palette closes first (`:120-123`), origin is meaningless.
- **Priority: P1 · Effort: S (context menu) / M (dialogs, optional).**

### 2.2 `search-expand` — search field grows on focus/typing

- **Verdict: Partial.** The toolbar search is a fixed-width field
  (`shell.css:892-907`, `flex: 0 1 236px`, width 236px) that only recolours
  on `:focus-within` / `.is-active` (`shell.css:914-933`) — no width, flex, or
  layout change. Width *shrinks* at breakpoints (`shell.css:1064-1112`) but
  never grows interactively. The command palette is a full overlay search
  (`CommandPalette.tsx:301-393`), not an expansion of the toolbar field.
- **Applicability: Medium.** The toolbar search is always visible (not an
  icon), so classic "icon expands" does not apply; but growing the field on
  focus gives the typing target more room exactly when needed, and the
  width contract is already breakpoint-aware (see sketch guard).
- **Sketch (S):** CSS-only, reusing the existing class hooks
  (`Toolbar.tsx:258` `tb-search is-active`, icon swap at `:259`):
  ```css
  .tb-search { transition: flex-basis 220ms cubic-bezier(0.2,0.8,0.2,1), width 220ms cubic-bezier(0.2,0.8,0.2,1),
    border-color 150ms ease, box-shadow 150ms ease, background 150ms ease; }
  .tb-search:focus-within { flex-basis: 320px; width: 320px; }
  @media (max-width: 1260px) { .tb-search:focus-within { flex-basis: 260px; width: 260px; } }
  @media (max-width: 1020px) { .tb-search:focus-within { flex-basis: 200px; width: 200px; } }
  ```
  (mirroring the shrink steps at `shell.css:1064-1112` so narrow windows
  don't overflow the toolbar actions at `Toolbar.tsx:289-383`).
- **Priority: P2 · Effort: S.**

### 2.3 `dark-mode-wipe` — circular clip-path reveal from the toggle

- **Verdict: Absent.** Theme is a token swap: `toggleTheme`
  (`store.tsx:1146-1150`) → `setTheme` (`:1140-1144`) → `data-theme` set on
  `<html>` (`:365-371`). Every surface recolours in the same frame; there is
  no `clip-path` anywhere in `frontend/src`. (A `grep clip-path` returns no
  hits; the only `transform-origin` in the codebase is the video demo art.)
  Entry points: Settings segmented control (`SettingsPage.tsx:356-372`),
  palette action (`CommandPalette.tsx:192-200` — which closes the palette
  before firing, `execute` at `:120-123`, destroying any origin).
- **Applicability: Low–Medium.** It is the pattern most likely to be asked
  for and the least valuable here: a full-window circular reveal forces a
  repaint of every glass `backdrop-filter` surface (`tokens.css` glass
  tiers, `overlays.css:32-33,1078-1079`) mid-clip, which is visibly janky in
  WebKit/WebView2. These are also settings toggles, not a delight moment.
- **Sketch — only if pursued (L, gated):** capture the click point in the
  Settings `seg-btn` onClick (`SettingsPage.tsx:365`), set `--wipe-x/--wipe-y`
  on `<html>`, then flip `data-theme` inside a `document.startViewTransition`
  (feature-detected; unsupported WebViews fall back to today's instant swap):
  ```css
  ::view-transition-old(root) { animation: none; }
  ::view-transition-new(root) { clip-path: circle(0% at var(--wipe-x) var(--wipe-y));
    animation: wipeIn 480ms cubic-bezier(0.2,0.8,0.2,1) forwards; }
  @keyframes wipeIn { to { clip-path: circle(150% at var(--wipe-x) var(--wipe-y)); } }
  ```
  Recommended cheaper substitute: crossfade only the desktop wallpaper layer
  (`.desktop-backdrop`, `tokens.css:716-721`) over 250ms while tokens swap —
  90% of the perceived smoothness, none of the snapshot cost.
- **Priority: P3 · Effort: L.** Defer; wallpaper crossfade is the P2 variant.

### 2.4 `toast-stack` — notifications compress into a pile, expand on hover

- **Verdict: Partial→Absent for the pile behaviour.** What exists: a centred
  bottom column (`overlays.css:1355-1367`, `flex-direction: column-reverse`),
  each toast entering with `toastIn` (`:1382`), capped hard at 4 by the store
  (`store.tsx:382`, `prev.slice(-3)`), auto-expiring after 4600ms
  (`store.tsx:383-385`), manually dismissible (`Toasts.tsx:28-36`). What does
  not exist: any compression of older toasts, any scale/offset hierarchy,
  any hover expansion, any "+n more" affordance, any exit animation, any
  pause-on-hover of the timer. Bursts (e.g. pinning 5 files fires one toast;
  but copy+download+pin in quick succession) simply stack full-height cards
  and shove the pile upward.
- **Applicability: High.** Toasts are the app's primary success/error voice
  (every mutation in `store.tsx` ends in `pushToast`/`toastError`), and
  operations like multi-pin (`:869-900`) or clear-cache (`:1104-1121`) are
  exactly the bursts that produce piles.
- **Sketch (M):** keep the store contract; change only presentation in
  `Toasts.tsx` + `overlays.css`:
  1. Render order already newest-last in DOM with `column-reverse` — the
     newest toast sits at the bottom (closest to the thumbzone edge). Mark
     index from the *end* of the array: `data-depth={n-1-i}`.
  2. Collapsed state (CSS only):
     ```css
     .toasts:not(:hover):not(:focus-within) { gap: 0; }
     .toasts:not(:hover):not(:focus-within) .toast[data-depth="1"] { transform: translateY(-6px) scale(0.96); opacity:.85; }
     .toasts:not(:hover):not(:focus-within) .toast[data-depth="2"] { transform: translateY(-12px) scale(0.92); opacity:.7; }
     .toasts:not(:hover):not(:focus-within) .toast[data-depth="3"] { transform: translateY(-18px) scale(0.88); opacity:.55; }
     .toast { transition: transform 220ms cubic-bezier(0.2,0.8,0.2,1), opacity 220ms ease; }
     ```
     Depth ≥1 toasts get `pointer-events:none` while collapsed (only the top
     card is interactive — matches the pile metaphor and prevents fat-finger
     dismissals of hidden cards).
  3. Container `:hover` / `:focus-within` restores natural layout (gap,
     `transform:none`, `pointer-events:auto`) — keyboard users tabbing to a
     close button (`Toasts.tsx:28-36`) force expansion via `:focus-within`,
     so nothing becomes unreachable.
  4. Pause expiry while hovered/focused: track `hovered` in `Toasts.tsx`,
     and have the store's timer respect a `paused` flag — minimal store
     change: store `expiresAt` on the toast (`store.tsx:65-70`) instead of a
     bare `setTimeout`, recompute on pause. (Alternative zero-store-change
     v1: skip the pause; note it as follow-up.)
  5. Exit: give dismissal the reverse of `toastIn` (opacity + `translateY(6px)
     scale(0.97)`, 160ms) via a `leaving` class + deferred removal in
     `dismissToast` — same helper can later serve `Modal`/palette (§0.2.1).
- **Priority: P1 · Effort: M** (CSS pile + focus expansion; timer-pause is
  the optional tail).

### 2.5 Wizard & dialog continuity (cross-cutting; feeds §2.1)

Not a catalogue pattern, but the scope explicitly asks for wizard/OAuth
transitions, and this is where "continuity over substitution" currently
fails hardest after §1.5:

- **Verdict: Partial.** Step indicator exists and animates
  (`.wizard-seg` background transition 240ms, `overlays.css:226-243`;
  markup `AddCloudModal.tsx:247-250`), and provider cards lift on hover
  (`overlays.css:267,274-279`). But step bodies *swap*: step 1 ↔ step 2 is a
  conditional render (`AddCloudModal.tsx:252` vs `:295-479`) with no
  directional slide/fade; picking a provider (`pickProvider` `:170-178`) and
  going back (`goBack` `:180-185`) are instant cuts. Focus moves on a 60ms
  timer (`:156-162`) — good a11y, but the visual cut and the focus jump are
  unconnected. The OAuth aside (`:307-320`) and BYO-client note (`:417-431`)
  appear/disappear with the same cut.
- **Applicability: High.** "Pick provider → configure" is the app's first-run
  moment; a 12px directional slide makes Back/Next legible as *navigation*
  rather than replacement.
- **Sketch (S):** track `dir` (−1/1) in the existing `pickProvider`/`goBack`
  handlers; key the body wrapper by `step` so it remounts and replays:
  ```tsx
  <div key={step} className={cx('wizard-step', dir === 1 ? 'is-fwd' : 'is-back')}>…</div>
  ```
  ```css
  .wizard-step.is-fwd  { animation: wizardIn 200ms cubic-bezier(0.2,0.8,0.2,1); }
  .wizard-step.is-back { animation: wizardInBack 200ms cubic-bezier(0.2,0.8,0.2,1); }
  @keyframes wizardIn     { from { opacity:0; transform:translateX(14px); } }
  @keyframes wizardInBack { from { opacity:0; transform:translateX(-14px); } }
  ```
  Both bodies already live in the same `.modal` box, so heights animate via
  the modal's existing `max-height`/flex layout without extra measurement.
- **Priority: P1 · Effort: S.**

### 2.6 `tab-pill-glide` — segmented highlight slides instead of swapping

- **Verdict: Absent.** Every segmented control recolours the active button
  in place: `.seg-btn.is-active` (`tokens.css:1043-1048`), used for theme
  (`SettingsPage.tsx:356-372`), skin (`:390-402`), video engine
  (`:430-450`), toolbar grid/list (`Toolbar.tsx:310-331`), and transfer
  history filters (`TransfersPanel.tsx:465-477`, styled
  `activity.css:525-531`). No moving pill element exists.
- **Applicability: High (Settings/toolbar), Medium (filters).** These
  controls are clicked constantly; a gliding pill is the cheapest perceived
  quality win in the catalogue. The `seg-control--full/wide` variants
  (`tokens.css:1060-1073`) flex buttons, so the pill must be measured, not
  percentage-based.
- **Sketch (M):** extract one `SegControl` within existing files (no new
  dep): container `position:relative`, an absolutely-positioned
  `.seg-pill` rendered behind the buttons; a `ResizeObserver` + active-change
  effect sets `transform: translateX(offLeft) ; width: offWidth` with
  `transition: transform 240ms cubic-bezier(0.3,1.2,0.4,1), width 240ms …`.
  Buttons become transparent-background when a pill is present (keep
  `.is-active` for text colour/`aria-pressed`). First adopt on the theme
  control (`SettingsPage.tsx:356-372`), then video engine, then transport
  the component to toolbar + filters. Guard: recompute on window resize and
  on `skin` change (radius/font metrics differ per platform token block).
- **Priority: P2 · Effort: M.**

---

## 3. Loading

### 3.1 `skeleton-handoff` — shimmering placeholder resolves into content in the same box

- **Verdict: Present for file lists; Absent everywhere else.**
  - Present: `.sk` shimmer blocks (`files.css:780-791`) composed into
    `FilesSkeleton` grid/list (`FileItems.tsx:311-338`) and `RowsSkeleton`
    (`:340-355`), swapped in when `loading` under the *same* scroll container
    (`FilesView.tsx:618-619`, favorites `:719-720`). Handoff is a hard swap
    (skeleton unmounts, content mounts with `viewIn`) — same box, no shared
    crossfade, mitigated by `MIN_NAV_DELAY` (`store.tsx:93`).
  - Absent: palette file search shows a spinner row, not shimmer rows
    (`CommandPalette.tsx:328-332`, plus the 11px spinner at `:348`; the
    group's `loading` flag at `:266` is computed but never rendered as
    placeholder rows). Video buffering is a full-stage spinner over black
    (`VideoPlayer.tsx:433-438`, `activity.css:1166-1185`) — the poster/
    thumbnail that already exists behind demo playback (`Thumbnail` at
    `VideoPlayer.tsx:382-384`) is not used as the handoff surface for real
    streams. `MountDialog` suggestion fetch shows plain text in the target
    box ("Choosing the best target…", `MountDialog.tsx:215-218`) with no
    shimmer. Settings has no skeleton at all (`SettingsPage.tsx:300` renders
    an empty page until settings+stats arrive).
- **Applicability: High** for palette search rows and video poster; **Medium**
  for MountDialog/Settings (short, single-box loads).
- **Sketch (S–M per surface):**
  1. Palette: while `fileSearching && fileItems.length===0` render 3
     `.skeleton-row`/.sk-line placeholders inside the existing Files group
     (`CommandPalette.tsx:263-267`) instead of the bare spinner; keep the
     11px spinner at `:348` as the "still searching" dot once stale rows are
     on screen (stale-while-revalidate is already the behaviour — hits stay
     visible during later keystrokes, `:265`).
  2. Video: keep the thumbnail/poster mounted under the loading veil
     (`.video-loading` at `activity.css:1166-1181` becomes translucent
     instead of `rgba(4,9,18,0.5)` + blur), and fade the `<video>` in:
     `.video-el { opacity:0; transition:opacity 240ms ease; }`
     `.video-player:not(.is-loading) .video-el { opacity:1; }` driven by the
     existing `loading` state (`VideoPlayer.tsx:121,404-409`). Strategy
     switches (transcode reload `seekTo` `:232-241`, fallback `:322-335`)
     then *crossfade* instead of cutting to black + spinner. This is the
     highest-value handoff in the app: a seek currently blanks the frame.
  3. List handoff polish (S): add `animation: fadeIn 160ms ease` to
     `.file-grid`/`.skeleton-list` containers (`files.css:793,825`) so the
     swap reads as a resolve, not a cut — the keyframe exists.
  4. MountDialog target box (S): `.target-box code` gets `.sk sk-line`-style
     shimmer while `!suggestion` (`MountDialog.tsx:217`) — box already has the
     right dimensions (`overlays.css:767-777`).
- **Priority: P1 (video poster handoff, palette rows) · P2 (list fade,
  MountDialog) · Effort: S each, M total.**

### 3.2 Spinner policy (companion to §3.1)

The inventory (§0.3) shows spinners are the default for *button-busy* (correct
— keep, now with §1.5 fill) and for *placeholders* (should become skeletons
per §3.1). One inconsistency to fix while there: `Toolbar` Mount button spins
on *navigation* loading (`Toolbar.tsx:380`, driven by global `loading`
`store.tsx:314`), conflating "folder loading" with "mount busy" — after §1.5
the mount button should only progress on real mount work; until then, drop
the spinner from that button (the files skeleton already signals loading).

---

## 4. Progress & numbers

### 4.1 `number-odometer` — digits roll into place

- **Verdict: Absent.** All live numbers are text-node swaps on each 1s poll
  (`store.tsx:1339-1361`): activity speeds (`ActivityBar.tsx:129-137`), transfer
  percent/bytes/speed/ETA (`TransfersPanel.tsx:206-245`), summary line
  (`:381-386`), cache usage value + legend (`SettingsPage.tsx:481-483,516`).
  Widths accompanying them *do* animate (usage segments `pages.css:774`
  `width 380ms`; transfer bars `activity.css:701` `width 800ms linear`), so
  bars glide while digits teleport — the two halves of the same widget move
  differently. `tabular-nums` is already set at all these sites (§0.2.5), so
  digit *widths* never jitter; only the *values* jump.
- **Applicability: Medium.** Bandwidth values update every second by design;
  rolling every digit every second is motion noise. The wins are the
  *occasional* big changes: cache total after clear (`SettingsPage.tsx:482`,
  fed by `store.tsx:1104-1121`), active-transfer count badge
  (`ActivityBar.tsx:139-145`, `TransfersPanel.tsx:426`), pending bytes
  (`:428`).
- **Sketch (M):** a `RollingNumber` span-pair component:
  - Visual: per-digit columns `0-9` in a clipped `overflow:hidden` track,
    `transform: translateY(-n em)` with `transition: transform 420ms
    cubic-bezier(0.2,0.8,0.2,1)`, digits keyed by string position.
  - Must handle `formatBytes` unit changes (`1.5 MB` → `248 KB`,
    `lib/format.ts:4-26`) by re-keying the whole string when digit-count or
    unit changes (fade/slide the string instead of rolling a mismatched
    column count).
  - Accessibility: visual columns `aria-hidden="true"`; a sibling `.sr-only`
    span carries the plain formatted value (the existing `aria-label`s, e.g.
    `ActivityBar.tsx:129`, stay authoritative).
  - Reduced motion: global duration collapse makes digits snap — acceptable;
    optionally render plain text under the media query via CSS.
  Adopt only for: Settings cache total + legend values, activity badge count,
  pending bytes. Explicitly **not** for per-second speeds/percents.
- **Priority: P2 · Effort: M.**

### 4.2 `text-decode` — letters scramble then resolve

- **Verdict: Absent.** Dynamic text swaps instantly: wizard step titles
  (`AddCloudModal.tsx:219-241`), mount target path on suggestion resolve
  (`MountDialog.tsx:215-218`), video engine chip (`VideoPlayer.tsx:427-430`
  + fallback badge `:426`), palette empty-state query echo
  (`CommandPalette.tsx:338`).
- **Applicability: Low.** Scramble effects hurt scannability, screen-reader
  output, and non-Latin text; the mount path is the only candidate (a
  "resolving…" moment), and §3.1.4's shimmer already covers it better.
- **Sketch:** none recommended. If a future brand moment wants it, confine
  to the boot card title (`tokens.css:757-763`) — never to data text.
- **Priority: P3 (reject for data surfaces) · Effort: S if ever scoped.**

---

## 5. Remaining catalogue patterns (scope-checked, quickly)

### 5.1 `velocity-tilt` — surface tilts with pointer velocity
- **Verdict: Absent.** Nearest motion is hover lift: mount cards
  `translateY(-1px)` (`pages.css:53-57`), provider cards (`overlays.css:278`),
  video demo Ken Burns (`activity.css:1010-1017`, time-based, not pointer).
  **Applicability: None** — data-dense cards over text; tilt degrades target
  acquisition. **P3/reject · L.**

### 5.2 `drag-lift` — dragged item lifts off the surface
- **Verdict: Partial.** Drag-over feedback exists as a fade-in overlay +
  dashed target card (`files.css:909-959`, driven by `FilesView.tsx:655-669`),
  but the dragged files themselves are OS/browser-native drag images — no
  lift, shadow, or scale is applied by the app. **Applicability: Low** (native
  drag ghost is platform-owned in a Wails webview). If custom drag images are
  ever introduced, apply `filter: drop-shadow + scale(1.02)` to the ghost via
  `dragstart`/`setDragImage`. **P3 · M.**

### 5.3 `avatar-fan-out` — stacked avatars spread on hover
- **Verdict: Partial (static stack, no fan).** Overlapping provider tiles
  already exist for "all clouds": mount cards (`MountsPage.tsx:36-42`,
  `pages.css:82-91`, `-13px` overlap) and the mount dialog scope select
  (`MountDialog.tsx:131-139`, `overlays.css:602-620`, `-7px` overlap). No
  hover spread or per-tile lift. **Applicability: Low** — the stacks are
  20-42px informational glyphs (`mount-icon-tile` `pages.css:72-87`), not
  interactive avatars; a fan would imply clickability they don't have.
  CSS-only nicety if wanted: `.mount-icon--stack:hover .mount-icon-tile {
  margin-left:-5px }` with `transition: margin 180ms ease` on the tile.
  **P3 · S.**

### 5.4 `swipe-actions` — swipe reveals actions
- **Verdict: Absent.** Actions surface via hover quick-buttons
  (`FileItems.tsx:115-170`, `.card-quick` `files.css:494ff`) and the context
  menu (`ContextMenu.tsx`). No touch/pointer swipe handlers exist in scope.
  **Applicability: None/Low** for a pointer-first desktop app; the hover
  quick-bar is the established equivalent. **P3/reject · L.**

### 5.5 `carousel-depth` — cards slide with 3D depth
- **Verdict: Not-applicable.** No carousel exists; lightbox art is a single
  centred stage (`overlays.css:1568-1576`), the video stage a fixed 16/9 box
  (`activity.css:978-997`). Nothing to apply to. **P3/NA.**

### 5.6 `delete-collapse` — removed item collapses its space away
- **Verdict: Absent.** Deletion is modal-confirm → API loop → `refreshAll()`
  → instant disappearance (`Dialogs.tsx:271-282`, `store.tsx:1022-1041`);
  unmount likewise (`store.tsx:1066-1079`, card simply leaves
  `MountsPage.tsx:204-206`). Row heights never animate; content below jumps
  up a full row (the same class of jolt as §4.1's teleporting numbers).
  **Applicability: High for file rows + mount cards** — the grid jumping is
  felt on every delete/unmount. **Sketch (M):** add a `leaving` set to the
  store (ids being removed); after the API succeeds but before `refreshAll`
  replaces the list, mark the row/card `is-leaving`:
  ```css
  .file-row.is-leaving, .mount-card.is-leaving { animation: collapseOut 200ms ease forwards; }
  @keyframes collapseOut { to { opacity:0; transform:scale(0.97); padding-top:0; padding-bottom:0;
    margin-top:0; margin-bottom:0; height:0; } }
  ```
  (`height` animation on grid cards needs `overflow:hidden` — `.file-card`
  already clips thumbnails; verify per-surface.) Remove from the set when the
  refreshed list lands. Failure path must clear `leaving` (item reappears —
  acceptable and honest). Pair with scale-out so reduced-motion users (global
  collapse) still get a 1-frame fade.
  **Priority: P2 · Effort: M.**

---

## 6. Recommended sequencing

1. **P1 batch (feedback you can feel at the control):** toggle-squash (§1.1),
   button-to-progress indeterminate + transfer fill (§1.5), checkmark-draw
   (§1.6), origin-aware context menu (§2.1), toast pile (§2.4), wizard slide
   (§2.5), skeleton-handoff for video + palette (§3.1). All share the existing
   easing vocabulary and the global reduced-motion collapse; none needs API
   changes except the optional determinate upload fill.
2. **P2 batch:** search-expand (§2.2), hold-to-confirm on uninstall only
   (§1.2), tab-pill-glide (§2.6), number-odometer for occasional-change
   numbers (§4.1), delete-collapse (§5.6), wallpaper crossfade in place of
   dark-mode-wipe (§2.3).
3. **Rejected/deferred:** magnetic-button (§1.3), velocity-tilt (§5.1),
   swipe-actions (§5.4), carousel-depth (§5.5), text-decode on data (§4.2),
   full dark-mode-wipe via view transitions (§2.3).

A shared prerequisite for several P1 items is a generic **exit-animation
helper** (§0.2.1): a `leaving` state + timeout in `Modal`, palette, context
menu and toast dismissal, reversing `modalIn`/`paletteIn`/`toastIn` over
120-180ms. Build it once, reuse four times.

## 7. Summary table

| # | Pattern | Verdict | Applicability | Priority | Effort | First file(s) |
|---|---|---|---|---|---|---|
| 1 | toggle-squash | Partial | High | P1 | S | `tokens.css:839-841,979,1036,1174`; `Inspector.tsx:183-192` |
| 2 | hold-to-confirm | Absent | Medium (uninstall only) | P2 | M | `Dialogs.tsx:425-447`; `SettingsPage.tsx:766-768` |
| 3 | magnetic-button | Absent | None — reject | P3 | L | `tokens.css:835-837` |
| 4 | tab-pill-glide | Absent | High | P2 | M | `tokens.css:1043-1048`; `SettingsPage.tsx:356-372` |
| 5 | skeleton-handoff | Present (lists) / Absent (video, palette) | High | P1 | S–M | `files.css:780-791`; `FileItems.tsx:311-355`; `VideoPlayer.tsx:433-438`; `CommandPalette.tsx:328-348` |
| 6 | button-to-progress | Partial | High | P1 | M | `Toolbar.tsx:358`; `FilesView.tsx:598-606`; `AddCloudModal.tsx:467-476`; `activity.css:696-702` |
| 7 | origin-aware-menu/popover | Partial | High (menu) / Medium (dialogs) | P1 | S (menu) / M (dialogs) | `ContextMenu.tsx:76-92,258`; `overlays.css:34,1292`; `Modal.tsx:12-26` |
| 8 | search-expand | Partial | Medium | P2 | S | `shell.css:892-933,1064-1112`; `Toolbar.tsx:258-287` |
| 9 | velocity-tilt | Absent | None — reject | P3 | L | `pages.css:53-57` (hover lift only) |
| 10 | liquid-heart (≈ star pop) | Absent | Medium (reduced form) | P2 | S | `Inspector.tsx:191`; `Toolbar.tsx:305`; folded into #1 |
| 11 | dark-mode-wipe | Absent | Low–Medium | P3 (crossfade P2) | L | `store.tsx:1146-1150,365-371`; `SettingsPage.tsx:356-372` |
| 12 | number-odometer | Absent | Medium (occasional-change numbers) | P2 | M | `ActivityBar.tsx:129-145`; `SettingsPage.tsx:481-483,516`; `lib/format.ts:4,124` |
| 13 | text-decode | Absent | Low — reject for data | P3 | S | `AddCloudModal.tsx:219-241`; `MountDialog.tsx:215-218` |
| 14 | drag-lift | Partial | Low | P3 | M | `files.css:909-959`; `FilesView.tsx:655-669` |
| 15 | avatar-fan-out | Partial (static stack) | Low | P3 | S | `MountsPage.tsx:36-42`; `pages.css:82-91`; `MountDialog.tsx:131-139` |
| 16 | toast-stack (pile) | Partial → Absent (no pile) | High | P1 | M | `Toasts.tsx:12-42`; `overlays.css:1355-1383`; `store.tsx:377-386` |
| 17 | swipe-actions | Absent | None/Low | P3 | L | hover equivalent: `FileItems.tsx:115-170` |
| 18 | checkmark-draw | Absent (instant swaps only) | High | P1 | S | `Toasts.tsx:21-23`; `Inspector.tsx:253`; `TransfersPanel.tsx:182-183` |
| 19 | carousel-depth | Not-applicable | None | P3 | — | no carousel; `overlays.css:1568-1576` |
| 20 | delete-collapse | Absent | High (rows/cards) | P2 | M | `store.tsx:1022-1041,1066-1079`; `MountsPage.tsx:204-206` |
| — | Wizard step slide (continuity) | Partial | High | P1 | S | `AddCloudModal.tsx:170-185,252,295`; `overlays.css:226-243` |
| — | Exit animations (prerequisite) | Absent | High | P1 | M (shared helper) | `Modal.tsx:12-26`; `CommandPalette.tsx:114`; `Toasts.tsx:14`; `ContextMenu.tsx:94` |
