# UI Motion — File Browsing & Menus

Analysis of SkyFiles file browsing and menu/dialog interactions against the
20-pattern high-craft motion catalog (toggle-squash, hold-to-confirm,
magnetic-button, tab-pill-glide, skeleton-handoff, button-to-progress,
origin-aware-menu, search-expand, velocity-tilt, liquid-heart,
dark-mode-wipe, number-odometer, text-decode, drag-lift, avatar-fan-out,
toast-stack, swipe-actions, checkmark-draw, carousel-depth, delete-collapse).

Scope inspected: `frontend/src/components/FilesView.tsx`,
`FileItems.tsx`, `ContextMenu.tsx`, `Dialogs.tsx`, `Thumbnail.tsx`,
`RecentView.tsx` (Recent lives outside `FilesView.tsx` today),
`frontend/src/state/store.tsx` (delete/rename/create/favorite/pin/download
flows), `frontend/src/styles/files.css`, `styles/overlays.css`,
`styles/tokens.css` (shared keyframes/controls), plus `Modal.tsx`,
`Toolbar.tsx`, and `api.ts` `fileKey` where a flow crosses those files.
All line references are to the working tree at time of writing.

Verdicts: **Present / Partial / Absent / Not-applicable**.
Applicability: **High / Medium / Low / None** for this desktop file manager.
Priority: **P1** (do next), **P2** ( worthwhile), **P3** (defer/reject unless
revisited). Effort: **S** (CSS-only or <½ day), **M** (small React state +
CSS), **L** (new mechanism or store/API change). No new dependencies are
proposed anywhere below; every sketch fits the existing hand-rolled CSS
tokens in `frontend/src/styles/` and React 18 state.

---

## Baseline: motion that already exists

SkyFiles already has a calm, enter-only motion system. Important context for
every verdict below:

| Mechanism | Evidence | Notes |
|---|---|---|
| Shared keyframes | `tokens.css:608-710` — `spin`, `fadeIn`, `modalIn`, `paletteIn`, `toastIn`, `viewIn`, `inspectorIn`, `popIn`, `shimmer`, `pulseDot`; `:788-795` `bootBar` | `modalIn` (`translateY(10px) scale(.975) → none`, `tokens.css:627-636`) is the house easing `cubic-bezier(0.2,0.8,0.2,1)` reused for modals, menus, sort dropdown |
| View entry | `.files-view { animation: viewIn 200ms }` `files.css:12`; cloud cards `viewIn 220ms both` `files.css:1005` | Replays when `FilesView` switches component (`FilesView.tsx:751-756`: Search/Folder/Root), **not** on folder→folder navigation inside `FolderView` (same mounted component) |
| Card hover | `.file-card` transition + `translateY(-1.5px)`, shadow up (`files.css:342-350`); `.cloud-card` `-2px` (`files.css:1017-1021`) | No `:active` press state on cards |
| Quick actions | `.card-quick` opacity/`translateY(-3px)→0` on hover/focus-within (`files.css:475-504`); `.row-more` opacity (`files.css:696-705`) | Hover analogue of swipe-actions (see #17) |
| Selection | `.select-mark` `popIn 160ms` (`files.css:392-406`); `.selection-bar` `viewIn 160ms` (`files.css:260`) | Enter-only; bar unmounts instantly when count → 0 (`FilesView.tsx:608`) |
| Skeletons | `.sk` shimmer (`files.css:780-791`, `tokens.css:693-700`); `FilesSkeleton`/`RowsSkeleton` (`FileItems.tsx:311-355`) | Used on folder nav, search, favorites, recent (see #5) |
| Overlays | `.overlay fadeIn`, `.modal modalIn 210ms` (`overlays.css:16,34`); `.ctx-menu modalIn 130ms` (`overlays.css:1292`); `.toasts toastIn 240ms` (`overlays.css:1382`); `.lightbox fadeIn 180ms` (`overlays.css:1471`) | **No exit animation anywhere** — `Modal` (`Modal.tsx:76-95`), `ContextMenu` (`ContextMenu.tsx:94`), and `Lightbox` (`Dialogs.tsx:515`) all unmount the instant state clears. No `is-leaving`/closing state or `onAnimationEnd` handling exists in components |
| Busy indicators | `Loader2.spin` icon swaps in dialog buttons; upload strip indeterminate `bootBar` (`files.css:238-245`) | See #6 |
| Reduced motion | Global kill-switch `tokens.css:1470-1479` (`animation/transition-duration: 0.001ms !important`) | Any new **CSS** transition/animation automatically respects it. New **JS-driven** motion (FLIP, odometer intervals, pointer tracking) would not — each such sketch below calls this out |
| Mutation model | **No optimistic updates.** Every mutation awaits the API, then `refreshAll()` silently refetches accounts/mounts/stats/favorites/recent + current listing (`store.tsx:467-509`, no `setLoading`), then re-renders from fresh arrays | Keys are stable (`fileKey = accountId:path`, `api.ts:481-483`), so React reuses DOM nodes for survivors — but nothing animates position changes, removals, or insertions. This is the root cause behind #20 and the rename/create verdicts |

Navigation loading is deliberate: `beginLocation` sets `loading=true`
(`store.tsx:448`) and `fetchListing` waits `MIN_NAV_DELAY = 230` ms
(`store.tsx:93,451`), so skeletons are guaranteed visible rather than flashing.

---

## Pattern-by-pattern findings

### 1. toggle-squash — press compresses, release springs back

- **Verdict: Partial.** `.btn:active` compresses (`translateY(.5px) scale(.992)`,
  `tokens.css:839-841`) and the settings toggle thumb overshoots with
  `cubic-bezier(0.3,0.9,0.3,1.1)` (`tokens.css:1165-1183`). But the controls
  actually used on file items have no press squash: `.icon-btn`
  (`tokens.css:970-980`, transition has no `transform`), `.quick-btn`
  (`files.css:506-514`), and file cards/rows (no `:active` rule). Toggle
  *state* changes (star/pin filled icons) swap instantly
  (`FileItems.tsx:146,166,177-179`; `store.tsx:809-824,848-867`).
- **Applicability: High.** Pin/favorite/selection are the most-touched
  toggles in this scope; a 100 ms squash is cheap tactile feedback.
- **Sketch:** add transform to existing transitions —
  `.icon-btn,.quick-btn{transition:…,transform 120ms ease}` and
  `:active:not(:disabled){transform:scale(.92)}` in `tokens.css`/`files.css`.
  For the star, wrap the icon in a span keyed by filled state so a
  scale-pop replays on change (see #10). Reduced motion already handled by
  the global kill-switch.
- **Priority: P2 · Effort: S.**

### 2. hold-to-confirm — destructive press fills; early release drains

- **Verdict: Absent.** Delete is the opposite model: menu/dialog click →
  `DeleteDialog` previews targets (`Dialogs.tsx:302-313`), warns on locked
  items (`Dialogs.tsx:318-330`) → single click on `btn-danger` submits
  (`Dialogs.tsx:271-282,342-345`). The nearest cousin is
  `UninstallDialog`'s checkbox gate (`Dialogs.tsx:425-438,444`), still a
  click, not a hold.
- **Applicability: Low (recommend against as primary delete mechanism).**
  Deletion here is cloud-side and irreversible, often multi-cloud and
  multi-item, with locked-file and folder-content consequences the dialog
  exists to communicate. A hold gesture hides that information, is
  undiscoverable, and needs a keyboard equivalent. This is a case where the
  catalog pattern conflicts with the safety model already in code.
- **Sketch (only if revisited):** keep the dialog; optionally require
  press-and-hold *inside* it on the danger button — CSS custom property
  `--hold` driven by pointerdown/up/pointercancel + `requestAnimationFrame`,
  draining (reversible) on release, with the current click as the
  keyboard/AT path. Do not put hold-to-delete on context-menu items or rows.
- **Priority: P3 · Effort: M. Recommend: do not adopt for delete.**

### 3. magnetic-button — control drifts toward the cursor

- **Verdict: Absent.** No `pointermove`/`mousemove` transform handlers exist
  in `frontend/src/components/` (only `VideoPlayer.tsx:287` fullscreen exit).
- **Applicability: Low.** This is a dense desktop file manager; magnetic
  drift fights pixel-precise targeting on 24–32 px icon buttons and reads as
  instability in a grid. At most, a marketing-style CTA (e.g. “Add cloud” in
  `FilesView.tsx:352-354`) could use it, with negligible user benefit.
- **Sketch (if ever):** single `pointermove` listener on the button writing
  `--mx/--my` (≤4 px) consumed by `transform: translate(var(--mx),var(--my))`,
  rAF-throttled, disabled for touch and `prefers-reduced-motion` in JS.
- **Priority: P3 · Effort: S. Recommend: skip.**

### 4. tab-pill-glide — active pill slides between tabs

- **Verdict: Partial.** Segmented controls swap the active background
  per-button with a 150 ms background transition — `.seg-btn.is-active`
  (`tokens.css:1014-1048`, used for grid/list toggle in the toolbar) and
  `.insp-tab.is-active` (`files.css:1417-1444`). There is no shared sliding
  indicator; nothing measures or moves a pill element.
- **Applicability: Medium-High.** Grid↔list and inspector tab switches are
  high-frequency; a gliding pill is the one place “physics easing” would be
  felt constantly rather than decoratively.
- **Sketch:** reusable `useSegThumb` hook in React: render an absolutely
  positioned `.seg-thumb` inside `.seg-control`/`.inspector-tabs`, measure
  the active button's `offsetLeft/offsetWidth` in `useLayoutEffect` (+ resize
  listener), translate via `transform` with the house easing; buttons become
  transparent and transition only `color`. Honors reduced motion via the
  global transition kill-switch. ~40 lines, no library.
- **Priority: P2 · Effort: M.**

### 5. skeleton-handoff — shimmer box resolves into real content

- **Verdict: Present for listings; Partial for thumbnails.**
  Folder nav renders `FilesSkeleton` while `loading` (`FilesView.tsx:618-619`,
  skeleton `FileItems.tsx:311-338`), search (`FilesView.tsx:260-261`),
  favorites (`FilesView.tsx:719-720`), recent `RowsSkeleton`
  (`RecentView.tsx:65-66`). Skeleton cards reuse the real `.file-grid`
  container and card chrome (`files.css:793-802`), so geometry carries over —
  with two gaps: (a) the swap is abrupt (skeleton count is fixed 8/6/7 vs.
  actual item count, and no crossfade — `.files-view`'s `viewIn` does not
  replay because `FolderView` stays mounted across folder changes);
  (b) real bitmap thumbnails pop in with no placeholder fade —
  `<img loading="lazy">` with no `onLoad` state (`Thumbnail.tsx:1483-1488`)
  over the flat `--hover` backdrop of `.file-thumb-wrap` (`files.css:363-371`).
  Procedural SVG thumbs are synchronous so they need no skeleton.
- **Applicability: High.** Folder navigation is the core loop; the 230 ms
  minimum delay (`store.tsx:93`) means the handoff is seen on *every* nav.
- **Sketch:** (1) give `.file-grid,.file-list` a mount animation
  (`contentIn`: opacity 0→1, `translateY(4px)→0`, 180 ms — the grid only
  mounts when the skeleton unmounts, so CSS alone replays it per navigation
  with zero React changes); optionally stagger via
  `animation-delay: calc(var(--i)*18ms)` capped, setting `--i` in
  `FileGrid`/`FileList`. (2) For bitmap thumbs: local `loaded` state in
  `Thumbnail`, `opacity` transition on `<img>`, and reuse the `.sk` shimmer
  gradient on `.thumb--bitmap` until load. No new deps.
- **Priority: P1 · Effort: S (grid fade) / S (thumb fade).**

### 6. button-to-progress — button morphs into its own progress

- **Verdict: Partial.** Dialog submit buttons already swap icon+label to a
  spinner (“Creating…/Renaming…/Deleting…”, `Dialogs.tsx:111-114,240-243,342-345`)
  — but width changes when the label swaps, there is no progress fill, and
  scope-external actions have nothing: the download quick-button
  (`FileItems.tsx:130-142`) triggers `downloadFile` (`store.tsx:791-807`)
  with no pending state (double-clickable), and context-menu actions close
  the menu instantly (`ContextMenu.tsx:278-283`) so pin/favorite/download
  run invisibly until the toast lands. Upload uses a separate strip with an
  indeterminate bar (`FilesView.tsx:598-606`, `files.css:238-245`), not a
  morph of the Upload buttons (`FilesView.tsx:630-638`).
- **Applicability: High.** Every mutation currently offers feedback only at
  the end (toast) or via a distant strip.
- **Sketch:** (1) CSS: `.btn.is-busy` with a stacked spinner/label grid so
  width is stable, plus an `::after` fill reusing the `bootBar` keyframes
  (`tokens.css:788-795`) for indeterminate progress. (2) Store: a
  `pendingKeys: Set<string>` (or reuse `uploading` pattern at
  `store.tsx:942,963`) set by `downloadFile`/`togglePin`/`toggleFavorite`,
  read by `FileCard`/`FileListRow` to set `is-busy`/disabled on the specific
  quick-btn and menu item. Small, localized change.
- **Priority: P1 · Effort: M (store pending set) / S (button CSS).**

### 7. origin-aware-menu — menu grows from its trigger

- **Verdict: Partial — position-aware, not origin-animated.** Placement is
  good: `ContextMenu` measures itself and clamps/flips at viewport edges
  (`ContextMenu.tsx:76-92`, hidden until measured at `:258`), and triggers
  pass real anchor points — right-click `clientX/Y` (`FileItems.tsx:94-98,231-235`),
  ellipsis buttons `r.right-8, r.bottom+6` (`FileItems.tsx:162-166,267-271`),
  sort dropdown CSS-anchored `top:calc(100% + 6px); right:0` (`files.css:148-155`).
  But all three animate with generic `modalIn` (`overlays.css:1292`,
  `files.css:154`) — `translateY(10px) scale(.975)` around the **center**
  (no `transform-origin` is set for menus anywhere in `files.css`/`overlays.css`),
  so a menu opened at the bottom-right still grows from its middle. Exit is
  instant unmount on selection/outside-click/Escape (`ContextMenu.tsx:60-74,278-283`).
  The sort dropdown additionally has no entry/exit coordination — it just
  unmounts on outside `mousedown` (`FilesView.tsx:50-64`).
- **Applicability: High.** Right-click menu is opened hundreds of times a
  day; origin growth is the single most “native” feel improvement available.
- **Sketch (minimal, two steps):** (1) In the existing clamp pass
  (`ContextMenu.tsx:86-91`) also compute `flipX/flipY` booleans and set
  `transformOrigin: ${flipY?'bottom':'top'} ${flipX?'right':'left'}` on the
  menu element; replace `.ctx-menu`'s animation with a dedicated
  `menuIn` keyframes (`scale(.96)→1`, `translateY(2px)→0`, 130 ms house
  easing). Same for `.sort-dropdown` (`transform-origin: top right`).
  (2) Optional exit: keep the last menu mounted 90 ms with a `menuOut`
  class before clearing `contextMenu` state — requires a `closing` state in
  `ContextMenu`, still no library. Pure CSS for step 1.
- **Priority: P1 · Effort: S (origin+enter) / M (exit).**

### 8. search-expand — input grows from icon to field

- **Verdict: Partial (outside `FilesView`, noted for completeness).** The
  search field lives in the toolbar (`Toolbar.tsx:258-287`): fixed 236 px,
  `flex: 0 1 236px` (`shell.css:892-907`), `.is-active`/`:focus-within` change
  only border/background (`shell.css:914-924`) — no width transition. Inside
  scope, `SearchView` (`FilesView.tsx:229-292`) swaps the whole view and its
  subtitle text changes instantly (`FilesView.tsx:235-239`).
- **Applicability: Medium.** A growing field is pleasant but the fixed field
  plus ⌘K palette (`CommandPalette.tsx:317`) already covers the workflow;
  expansion would push toolbar actions around.
- **Sketch:** add `flex-basis`/`width` to `.tb-search`'s transition and widen
  on `:focus-within`/`.is-active` (e.g. 236→320 px), keeping the clear-button
  (instant mount at `Toolbar.tsx:280-286`) fade-in via opacity. Coordinate
  with whoever owns `shell.css`/`Toolbar.tsx`.
- **Priority: P3 · Effort: S.**

### 9. velocity-tilt — card tilts with pointer velocity

- **Verdict: Absent.** Cards only lift on hover (`files.css:346-350`); the
  inspector preview grows a shadow (`files.css:1478-1480`) and its play badge
  scales (`files.css:1502-1505`). No pointer-tracked rotation anywhere.
- **Applicability: Low.** 178 px-minimum dense grid cards (`files.css:324`)
  are click targets first; velocity tilt adds rendering churn on every
  pointer pass and risks motion discomfort. The existing hover lift already
  supplies the depth cue.
- **Sketch (if trialed):** `pointermove` on `.file-card` writing `--rx/--ry`
  capped at ~4°, `perspective` on `.file-grid`, reset on leave; must
  JS-guard `prefers-reduced-motion` and touch pointers.
- **Priority: P3 · Effort: M. Recommend: defer.**

### 10. liquid-heart — favorite bursts with fluid scale

- **Verdict: Absent (as “star-pop”).** SkyFiles favorites use lucide `Star`,
  filled instantly via `fill="currentColor"` swap (`FileItems.tsx:177-179,247`,
  selection bar `FilesView.tsx:165-168`). No scale/burst keyframe exists.
- **Applicability: Medium.** Favoriting is a delightful micro-moment and the
  catalog's essence (toggle → elastic feedback) maps directly onto the star.
- **Sketch:** key the star icon by state (`key={String(file.favorite)}`) and
  animate the keyed element with a `starPop` keyframe (`scale 1→1.3→1`,
  220 ms, house easing) — mount animation replays only when the key flips.
  Apply in `FileCard`, `FileListRow`, and `SelectionBar`. CSS-only besides
  the key.
- **Priority: P2 · Effort: S.**

### 11. dark-mode-wipe — theme change wipes across the screen

- **Verdict: Absent.** `setTheme`/`toggleTheme` swap `data-theme` state
  instantly (`store.tsx:1140-1149`); there is no `startViewTransition`,
  `clip-path`, or circle-reveal anywhere in `frontend/src`.
- **Applicability: Low for this scope** (theme switching is global chrome,
  not file browsing); Medium globally.
- **Sketch:** if adopted globally, wrap `setTheme` in
  `document.startViewTransition` with a `clip-path: circle()` animation from
  the toggle point — requires verifying WebView support in the Wails build
  and JS `prefers-reduced-motion` guarding. Out of scope for files/menus.
- **Priority: P3 · Effort: M. Owner: shell/theme.**

### 12. number-odometer — digits roll to the new value

- **Verdict: Absent; groundwork exists.** Counts render as plain text:
  selection pill (`FilesView.tsx:144`, styled `files.css:271-283` with
  `tabular-nums`), footer counts (`FilesView.tsx:674-675,738`), folder
  subtitle (`FilesView.tsx:494-495`) — all swap instantly. `tabular-nums`
  is already set on pill/duration/size/time (`files.css:282,420,657,1367`).
- **Applicability: Medium-Low.** Rolling the selection count gives immediate
  confirmation during ⌘-click multi-select, the one number that changes
  rapidly in this scope.
- **Sketch:** honest minimal version — key the pill number by count and run
  a 160 ms `digitIn` (fade + `translateY(30%)→0`); a true column odometer
  (10-digit strip per digit) only for the pill, ~30 lines, no library.
  Footers/subtitles can share the key+fade treatment.
- **Priority: P2 (pill) / P3 (elsewhere) · Effort: S (fade) / M (odometer).**

### 13. text-decode — characters scramble into place

- **Verdict: Absent.** Titles/subtitles swap as instant textContent
  (`FilesView.tsx:235-239,491-495`); file names render plain
  (`FileItems.tsx:174-176,240-242`). No scramble/decode code exists.
- **Applicability: Low.** Decoding on every folder navigation or filter
  change taxes readability of the exact strings (names, paths, counts) this
  UI exists to show, and conflicts with screen-reader simplicity.
- **Sketch:** none recommended. If ever used, restrict to the search-query
  echo in `SearchView`'s subtitle, short duration, JS reduced-motion guard.
- **Priority: P3 · Effort: M. Recommend: skip.**

### 14. drag-lift — dragged item lifts, shadow grows, list parts

- **Verdict: Absent for internal items; Partial for incoming OS files.**
  Answer to the staged question: **yes, file dropping is native HTML5 DnD,
  and internal dragging does not exist at all.** `FileCard`/`FileListRow`
  expose only click/dblclick/contextmenu/keyboard handlers — no
  `draggable`, no `onDragStart` (`FileItems.tsx:83-100,221-237`); the only
  `draggable` in the codebase is `draggable={false}` on the thumbnail `<img>`
  (`Thumbnail.tsx:1486`). There is also no move/rename-by-drag operation in
  the store (mutations are create/rename/delete/upload only,
  `store.tsx:993-1041`). What exists is dropping OS files *into* a folder:
  `onDragEnter/Over/Leave/Drop` with a depth counter on `.files-scroll`
  (`FilesView.tsx:508-543`), `dataTransfer.types.includes('Files')` gate
  (`:508`), `dropEffect` copy/none (`:519`), and a dashed overlay that only
  `fadeIn`s (`files.css:909-922`) around a static card (`files.css:924-934`,
  fixed `--shadow-3`, no entry scale). The drag ghost is whatever the OS
  draws; nothing lifts and the grid never parts.
- **Applicability: High for drop-overlay polish; conditional for internal
  drag.** Internal drag-lift is meaningless without a move-between-folders
  feature/API behind it — that is feature work first, motion second.
- **Sketch:** (1) Incoming polish (now): animate `.drop-card` with existing
  `popIn` and pulse the overlay border via `pulseDot`-style keyframe — CSS
  only. (2) Internal drag (later, if move ships): HTML5 DnD can carry a
  custom drag image but cannot deliver smooth “list parts around it”; true
  lift/shadow/parting needs Pointer Events with a fixed-position ghost and
  FLIP on siblings — implementable without deps (~150 lines) but must
  coexist with text selection, scroll, and native file drop. Do **not** add
  a dnd library solely for motion. JS-driven → must check
  `prefers-reduced-motion` manually.
- **Priority: P1/S for (1); P2/L for (2), gated on a move feature.**

### 15. avatar-fan-out — clustered avatars fan open

- **Verdict: Partial analogue; Not-applicable literally.** There are no
  avatars in file views. The closest existing “fan” is the inspector
  multi-selection preview: up to three tiles statically rotated −7°/0°/+7°
  via `:nth-child` transforms (`files.css:1939-1971`) with **no transition** —
  tiles snap when the selection composition changes. (Overlapping-stack
  tiles for mounts exist at `overlays.css:602-620`, outside this scope.)
- **Applicability: Low.** Only the inspector multi-preview could benefit.
- **Sketch:** add `transition: transform 200ms` to `.multi-tile` so
  composition changes glide between fan positions; key tiles by `fileKey`
  to avoid remount snaps.
- **Priority: P3 · Effort: S.**

### 16. toast-stack — stacked notifications enter/exit as a pile

- **Verdict: Present (enter/cap), Partial (exit/depth).** Toasts enter with
  `toastIn 240ms` (`overlays.css:1382`, `tokens.css:649-658`), stack in a
  bottom-center `column-reverse` pile (`overlays.css:1355-1367`), capped at
  the newest 4 via `prev.slice(-3)` (`store.tsx:382`) and auto-dismissed
  after 4.6 s (`store.tsx:383-385`). Missing: exit animation (timeout simply
  filters the toast out of state — instant vanish), behind-toast
  scale/offset depth, and hover-pause. Every file mutation's only success
  feedback is one of these toasts, so this is felt constantly.
- **Applicability: High.**
- **Sketch:** (1) two-phase dismiss in the store: mark toast `leaving`,
  add `.toast.is-leaving{animation: toastOut 180ms forwards}` (reverse of
  `toastIn`), remove on `animationend`/timeout — store change is small
  (`store.tsx:379-386`). (2) Depth: `.toasts .toast:nth-child(n)` scale/blur
  ramp is fiddly with `column-reverse`; defer unless visually needed.
  Hover-pause needs timer refs — optional M.
- **Priority: P2 · Effort: M (exit) / S (CSS keyframe).**

### 17. swipe-actions — row slides to reveal stretched actions

- **Verdict: Absent; hover analogue Present.** No touch/pointer swipe
  handlers exist. The desktop analogue is well built: `.card-quick` slides
  down/fades in over the thumbnail on hover *and* `:focus-within`
  (`files.css:475-504`), `.row-more` fades in on row hover/focus/selection
  (`files.css:696-705`).
- **Applicability: Low-Medium.** SkyFiles is a pointer-first desktop app;
  swipe would fight row click/selection/dblclick semantics
  (`FileItems.tsx:92-93,229-230`) and needs a touch story first.
- **Sketch:** only if touch support arrives — pointer-drag `translateX` on
  `.file-row--item` revealing a trailing action cell, with click suppression
  past a threshold. Until then, invest in the existing analogue (e.g. also
  reveal `.card-quick` while `.is-selected`, as rows already do).
- **Priority: P3 · Effort: L. Recommend: defer.**

### 18. checkmark-draw — check strokes itself into existence

- **Verdict: Partial.** The selection check pops via `popIn` scale
  (`FileItems.tsx:103-107`, `files.css:392-406`, `tokens.css:682-691`) — a
  filled circle with a lucide `Check`, no stroke draw. Sort menu active
  check (`FilesView.tsx:98`) and uninstall checkbox check
  (`Dialogs.tsx:432-434`, `overlays.css:1016-1042`) simply appear (the
  checkbox transitions background/border only). No `stroke-dashoffset`
  animation exists in the stylesheets.
- **Applicability: Medium.** The select-mark is the primary “I picked this”
  feedback on every click; the uninstall confirm check is the safety gate.
- **Sketch:** replace the lucide `Check` inside `.select-mark` (and
  `.check-box`) with a tiny inline SVG path (`pathLength={1}`,
  `stroke-dasharray:1; stroke-dashoffset:1→0`, 160 ms) drawn over the
  existing `popIn` circle. ~10 lines, no deps, reduced-motion-safe via the
  global CSS switch.
- **Priority: P2 · Effort: S.**

### 19. carousel-depth — items slide with parallax depth

- **Verdict: Absent.** `Lightbox` shows exactly one file
  (`Dialogs.tsx:458-597`); there is no prev/next, no sibling list, and no
  keyboard arrows (Escape only, `Dialogs.tsx:499-506`; backdrop click
  `Dialogs.tsx:532-534`). The stage art is a fixed 16/9 box
  (`overlays.css:1568-1576`) that never translates.
- **Applicability: Medium.** Stepping through a folder's images/videos from
  the viewer is a standard file-manager expectation and a natural home for
  depth motion — but it is also new navigation behavior, not just animation.
- **Sketch (staged):** (1) minimal continuity — crossfade/scale the stage
  keyed by `fileKey` (see “Double-click continuity” below). (2) siblings:
  snapshot `orderedFiles` at open time in the store (`openLightbox`,
  `store.tsx:918-925` currently carries only the single file), add prev/next
  buttons + ArrowLeft/Right, and slide a track `translateX(-index*100%)`
  with neighbors at `scale(.96)`/dimmed for depth. Video/PDF/text branches
  (`Dialogs.tsx:558-593`) complicate a uniform track — restrict carousel to
  image branch first.
- **Priority: P2 (stage keyframe) / P3 (full carousel) · Effort: S / L.**

### 20. delete-collapse — item folds away, list closes the gap

- **Verdict: Absent.** End-to-end delete flow: `DeleteDialog` busy-spinner
  (`Dialogs.tsx:274-281,342-345`) → `deleteFiles` awaits each
  `api.deleteFile` **sequentially** (`store.tsx:1024-1026`) with the dialog
  still open and the grid untouched → `refreshAll()` (`store.tsx:1031,467-509`)
  → `setModal(null)` + clear selection + toast (`store.tsx:1032-1040`).
  Nothing is marked, folded, or faded: the dialog unmounts instantly
  (no exit, `Modal.tsx:76-95`), the deleted cards/rows vanish in the same
  frame the fresh listing lands, and survivors jump. The same
  await-then-refresh pattern governs rename (`store.tsx:1012-1020` — note
  the renamed card's `fileKey` changes because the path changes,
  `api.ts:481-483`, so it remounts with no enter animation since
  `.file-card` has none), create-folder (`store.tsx:993-1010`), and
  favorite/pin toggles (`store.tsx:809-824,848-867` — in Favorites view the
  un-starred item likewise blinks out after the round-trip).
- **Applicability: High.** This is the most visible missing motion in the
  scope: the one destructive action ends with a teleporting grid.
- **Sketch (no optimistic API change required):** two-phase delete in the
  store — before awaiting, add targets to an `exitingKeys` set; `FileCard`/
  `FileListRow` apply `.is-exiting` (`opacity:0; transform: scale(.96)`) —
  extend the existing `.file-card` transition (`files.css:342-343`) with
  `opacity`, and for rows animate `height:48px→0` + padding (row height is
  fixed at `files.css:602`) so the list genuinely folds; run the existing
  sequential API calls *during* the 180 ms fold; clear the set after
  `refreshAll`. Grid gap closes discretely after the fold rather than
  sliding (true FLIP gap animation is possible later via sibling transforms,
  but the fold-then-vanish already removes the teleport). Reuse the same
  `exitingKeys` mechanism for unfavorite-in-Favorites. A true undo toast
  would need an action slot in `pushToast` (`store.tsx:379-386` has none) —
  note as separate feature, not required for the collapse.
- **Priority: P1 · Effort: M.**

---

## Special-attention findings

### Delete flow: dialog vs hold-to-confirm vs collapse

Keep the dialog (locked-file guards at `Dialogs.tsx:263,318-330`, target
preview at `:302-313`, multi-cloud copy at `:267-269` are doing real safety
work a hold gesture cannot). The motion deficit is not the confirm step —
it is everything after the click: spinner-only button (#6), instant dialog
unmount (no exit anywhere), sequential awaits with a frozen grid, then a
teleporting refresh (#20). Best-value sequence: fold the rows/cards while
the existing sequential deletes run (P1/M), stable-width busy button with
progress fill (P1/S), and only much later consider a dialog exit
(`modalOut` 120 ms, deferred unmount in `Modal`).

### Context-menu origin

Placement logic is already origin-*aware* (measure-clamp-flip,
`ContextMenu.tsx:76-92`) — only the animation ignores the origin (center
`modalIn`, no `transform-origin`). The fix is correspondingly small: derive
flip flags in the existing clamp pass, set `transform-origin` inline, swap
`.ctx-menu`/`.sort-dropdown` to a dedicated `menuIn`. See #7. Note the menu
is deliberately rendered `visibility:hidden` until measured
(`ContextMenu.tsx:258`), so the enter animation starts from the correct
final position — no jump to correct.

### Drag lift/shadow

There is no internal drag to lift (see #14): own items cannot be dragged,
there is no move operation, and the only drag surface is OS→app file drop
onto `.files-scroll`. The existing drop overlay already has the right bones
(dashed accent grow-area, blocked state for locked folders,
`files.css:909-959`) — it just doesn't animate its card. Add `popIn` to
`.drop-card`; treat internal drag-lift as future feature work gated on a
move API, not as a motion patch.

### Loading skeletons when navigating folders

This is the most mature motion in scope: guaranteed minimum 230 ms display
(`store.tsx:93,451`), geometry-matching skeletons for grid/list/recent
(`FileItems.tsx:311-355`), and silent `refreshAll` for mutations so deletes
don't flash skeletons (`store.tsx:467-509`). The remaining gap is purely the
handoff frame: skeleton→content swap has no crossfade because the enter
animation lives on `.files-view`, which does not remount on
folder→folder navigation. One mount animation on `.file-grid`/`.file-list`
(plus the thumbnail `onLoad` fade) closes it — P1/S, see #5.

### Double-click open: card → lightbox continuity

- **Today:** `openItem` (`store.tsx:728-748`) selects the file, slides the
  inspector in (`inspectorIn`, `files.css:1399`), and sets
  `modal:{type:'lightbox'}`. The lightbox is a portal (`Dialogs.tsx:526-596`)
  that only `fadeIn`s (`overlays.css:1471`); its stage art is a freshly
  mounted `Thumbnail`/blob `<img>` (`Dialogs.tsx:574-593`), unrelated to the
  clicked card's thumbnail rect. Close (Escape/backdrop/button) unmounts
  instantly. Continuity verdict: **fade only — no morph, no shared element,
  no exit**.
- **Sketch (staged, no deps):** (1) S: give `.lightbox-art` the house
  `modalIn` (scale .975→1, 210 ms) so it at least grows from center instead
  of crossfading flat. (2) M/L, image branch only: capture the source
  `.thumb` rect via `data-file-key` (`FileItems.tsx:91`) before `setModal`,
  pass it through the modal payload, then on mount animate a fixed clone
  from that rect to the `.lightbox-art` rect (FLIP with
  `cubic-bezier(0.2,0.8,0.2,1)`, 240 ms), crossfading to the real stage at
  the end; reverse on close. Must JS-check `prefers-reduced-motion`, and
  video/PDF/text branches (`Dialogs.tsx:558-593`) should keep the simple
  fade. **Priority: P1/S for step 1; P2/L for the true morph.**

---

## Summary table

| # | Pattern | Verdict | Applicability | Priority | Effort | Smallest first step |
|---|---|---|---|---|---|---|
| 1 | toggle-squash | Partial | High | P2 | S | `:active` scale on `.icon-btn`/`.quick-btn` |
| 2 | hold-to-confirm | Absent | Low (against for delete) | P3 | M | Keep dialog; optional hold only inside it |
| 3 | magnetic-button | Absent | Low | P3 | S | Skip; at most ≤4 px on primary CTAs |
| 4 | tab-pill-glide | Partial | Medium-High | P2 | M | Measured `.seg-thumb` in seg controls/inspector tabs |
| 5 | skeleton-handoff | Present / Partial (thumbs) | High | P1 | S | Mount fade on `.file-grid/.file-list`; thumb `onLoad` fade |
| 6 | button-to-progress | Partial | High | P1 | M | Stable-width busy button + store `pendingKeys` |
| 7 | origin-aware-menu | Partial | High | P1 | S (enter) / M (exit) | `transform-origin` from existing clamp/flip pass; `menuIn` keyframe |
| 8 | search-expand | Partial (toolbar) | Medium | P3 | S | Width transition on `.tb-search:focus-within` (shell owner) |
| 9 | velocity-tilt | Absent | Low | P3 | M | Defer; hover lift already present |
| 10 | liquid-heart (star-pop) | Absent | Medium | P2 | S | Keyed star icon + `starPop` keyframe |
| 11 | dark-mode-wipe | Absent | Low (this scope) | P3 | M | Global `startViewTransition` — shell/theme owner |
| 12 | number-odometer | Absent | Medium-Low | P2/P3 | S/M | Key+`digitIn` fade on selection pill |
| 13 | text-decode | Absent | Low | P3 | M | Skip |
| 14 | drag-lift | Absent internal / Partial (OS drop) | High (drop polish) | P1 (drop) / P2 (internal) | S / L | `popIn` on `.drop-card`; internal drag gated on move API |
| 15 | avatar-fan-out | Partial analogue / N-A | Low | P3 | S | `transition: transform` on `.multi-tile` |
| 16 | toast-stack | Present / Partial (exit) | High | P2 | M | `toastOut` + leaving state in store |
| 17 | swipe-actions | Absent (hover analogue present) | Low-Medium | P3 | L | Defer; strengthen hover reveal |
| 18 | checkmark-draw | Partial | Medium | P2 | S | Inline SVG stroke-draw in `.select-mark`/`.check-box` |
| 19 | carousel-depth | Absent | Medium | P2/P3 | S/L | Stage keyframed fade first; sibling carousel later |
| 20 | delete-collapse | Absent | High | P1 | M | `exitingKeys` fold during existing sequential deletes |

### Recommended sequence for this scope

1. **P1 bundle (all S except where noted):** skeleton handoff fade (#5),
   menu `transform-origin` + `menuIn` (#7), drop-card pop (#14 drop half),
   lightbox-art center-grow. Pure CSS, no store changes, all automatically
   reduced-motion-safe.
2. **P1 bundle 2:** delete-collapse via `exitingKeys` (#20, M) and
   button-to-progress pending keys (#6, M) — the two store-touching items,
   both localized to `store.tsx` mutation functions + `FileItems` classes.
3. **P2 polish:** tab-pill-glide (#4), star-pop (#10), checkmark-draw (#18),
   toast exit (#16), selection-pill digit fade (#12), toggle-squash (#1),
   lightbox FLIP morph for images.
4. **Explicitly deferred/rejected:** hold-to-confirm for delete (#2 — safety
   regression), magnetic buttons (#3), velocity tilt (#9), text-decode (#13),
   swipe-actions until a touch story exists (#17), internal drag-lift until
   a move operation exists (#14 internal half), dark-mode wipe and
   search-expand via their shell owners (#8, #11).

Cross-cutting note for implementers: the global
`prefers-reduced-motion` kill-switch (`tokens.css:1470-1479`) covers every
CSS-only sketch above. The three JS-driven sketches — seg-thumb measuring
(#4, layout-only, safe), lightbox FLIP (#19/continuity), and any future
internal drag (#14) — must add an explicit
`matchMedia('(prefers-reduced-motion: reduce)')` guard in JS.
