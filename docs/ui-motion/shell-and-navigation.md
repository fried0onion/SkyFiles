# UI Motion — Shell & Navigation

Scope read: `frontend/src/components/Toolbar.tsx`, `Sidebar.tsx`, `ActivityBar.tsx`,
`Inspector.tsx`, `SettingsPage.tsx`, `frontend/src/App.tsx`,
`frontend/src/lib/platform.ts`, `frontend/src/styles/shell.css`,
`frontend/src/styles/tokens.css`. Where a scoped component's styles actually
live in another stylesheet (Inspector in `files.css`, ActivityBar in
`activity.css`, toasts/menus in `overlays.css`, settings meters in `pages.css`),
that stylesheet is cited too — the component cannot be judged without it.
Theme/skin switching logic lives in `frontend/src/state/store.tsx`
(`setTheme`/`previewSkin`/`toggleTransparency`); `platform.ts` itself only holds
labels, persisted prefs, and query-param sync (`frontend/src/lib/platform.ts:3-13,87-99`).

Stack constraints honoured by every sketch below: Wails v3 + React 18, hand-rolled
CSS tokens, no Tailwind, no Motion library, `lucide-react` icons. All sketches are
CSS/`requestAnimationFrame`-only unless stated.

---

## 1. Existing motion inventory (what patterns can extend)

There are **no named easing tokens** (no `--ease-*` variables anywhere). Easings are
repeated inline literals. The recurring ones:

| Token / literal | Where | Used for |
|---|---|---|
| `cubic-bezier(0.2, 0.8, 0.2, 1)` ("easeOutQuint-ish") | `tokens.css:754` (boot card); width transitions `shell.css:554`, `pages.css:774`; entrance keyframes `tokens.css:627-636,638-647,649-658,671-680`; overlays `overlays.css:34,1080,1292,1382` | Entrances (modal, palette, toast, inspector, context menu), meter/usage-seg **width** (380 ms) |
| `cubic-bezier(0.3, 0.9, 0.3, 1.1)` (slight overshoot — the only "spring-like" curve in the codebase) | `tokens.css:1174` | Toggle thumb `transform 180ms` only |
| `150ms ease` (dominant) | Buttons `tokens.css:835-836`, seg buttons `tokens.css:1036`, nav items `shell.css:220`, search `shell.css:906`, inputs `tokens.css:1206` | Colour/shadow/state fades everywhere |
| `220ms ease` | `shell.css:140` (sidebar bg), `shell.css:685` (toolbar bg) | Chrome background on theme change only |
| `900ms linear` | `activity.css:183` (activity bar fill), `activity.css:701` (transfer rows) | Determinate transfer bars |
| `180ms ease` + `rotate(180deg)` | `activity.css:320,328-331` | ActivityBar chevron |

Keyframes already in `tokens.css` and reusable: `spin` (`:612-616`, 0.9s linear
infinite — every `Loader2`), `fadeIn` (`:618-625`), `modalIn` (`:627-636`,
`translateY(10px) scale(0.975)`), `paletteIn` (`:638-647`), `toastIn`
(`:649-658`), `viewIn` (`:660-669`), `inspectorIn` (`:671-680`,
`translateX(10px)` + fade), `popIn` (`:682-691`, `scale(0.6)→1`), `shimmer`
(`:693-700`), `pulseDot` (`:702-710`), `bootBar` (`:788-795`, indeterminate bar).

Structural observations that matter for almost every pattern:

- **Entrance-only, no exits.** Inspector, menus, toasts, modals all mount with an
  entrance keyframe and unmount instantly (see §20, §16). "Reversibility" is the
  single biggest gap vs the catalog principles.
- **No origin awareness.** `grep` finds exactly one `transform-origin` in the whole
  frontend (`activity.css:1003`, a video-player element). Menus/popovers scale from
  centre by default.
- **No FLIP, no View Transitions, no pointer-velocity code** in any scoped file
  (`clip-path`, `startViewTransition`, `getBoundingClientRect`-driven layout
  animation: zero hits in shell components). The only `getBoundingClientRect`
  uses are in `FileItems.tsx:164,269` (file rows, out of scope here).
- **Digits already use `font-variant-numeric: tabular-nums`** in nav counts
  (`shell.css:256`), cache-mini (`shell.css:531`), activity summary/speeds
  (`activity.css:114,250`) — the odometer foundation (§12) is laid.
- **Reduced motion is genuinely handled, globally:**
  `tokens.css:1470-1479` forces `animation/transition-duration: 0.001ms !important`
  under `prefers-reduced-motion`, echoed in `activity.css:1515-1528`. Settings even
  tells the user so (`SettingsPage.tsx:414`). Caveat for new work: this kills CSS
  transitions/animations but **not** WAAPI (`element.animate()`) or rAF-driven
  transforms — any JS-driven pattern below must check `matchMedia` itself.
- **Width transitions already exist where it counts:** sidebar cache meter segments
  (`shell.css:550-555`), settings usage segments (`pages.css:770-775`), activity
  bars (`activity.css:178-184`) all animate `width` on the same 380 ms curve.
  Patterns 4, 6, 8, 20 can reuse this exact idiom.

---

## 2. Per-pattern analysis

### 1. toggle-squash — knob stretches, lands round

- **Verdict: Partial.** A real switch exists (`Toggle` in
  `frontend/src/components/SettingsPage.tsx:34-58`, used for transparency `:381`,
  thumbnails `:592-596`, start-at-login/tray `:661-676`). Its thumb is a fixed
  18×18px circle (`frontend/src/styles/tokens.css:1165-1175`) that translates
  17px with the overshoot curve `cubic-bezier(0.3, 0.9, 0.3, 1.1)` (`tokens.css:1174,1181-1183`).
  Overshoot gives a hint of settle, but the knob never stretches/squashes — width
  and `scaleX` are never touched. Secondary toggles are worse: the dev
  Glass/Solid button (`frontend/src/components/Sidebar.tsx:288-297`) and the
  Toolbar inspector/star toggles (`Toolbar.tsx:334-345,291-306`) only swap colour
  (`.is-on` `shell.css:1000-1004`, `.is-starred` `tokens.css:1008-1010`).
- **Applicability: High.** Toggles are flipped constantly in Settings; this is the
  textbook surface for the pattern and macOS/Windows both squash native switches.
- **Sketch (S, CSS-only):**
  ```css
  .toggle-thumb { transition: transform 180ms cubic-bezier(0.3,0.9,0.3,1.1), width 120ms ease; }
  .toggle:active .toggle-thumb { width: 24px; }            /* stretch toward travel */
  .toggle.is-on:active .toggle-thumb { transform: translateX(11px); transform-origin: right; }
  ```
  Track is 40×23px (`tokens.css:1156-1157`) so a 24px stretched thumb at 2.5px inset
  fits; on release the existing overshoot lands it round. No markup change.
- **Priority/effort: P2 / S.**

### 2. hold-to-confirm — press fills, early release drains

- **Verdict: Absent (in shell).** No pointer-hold logic anywhere in scope.
  Destructive shell actions are plain clicks: "Clear all" fires immediately
  (`SettingsPage.tsx:626-634` → `runClear:324-329`), and true destruction routes
  through a confirm modal instead (uninstall button `SettingsPage.tsx:766-768`
  opens the `uninstall` modal; the modal's final button is a normal click,
  `frontend/src/components/Dialogs.tsx:444`).
- **Applicability: Medium.** The pattern earns its place where one click = loss
  with no dialog. In SkyFiles the genuinely dangerous flows (delete, uninstall)
  already have modal confirmation, which is stronger than hold-to-confirm.
  The one shell action that qualifies is *Clear cached files / Clear all*
  (`SettingsPage.tsx:617-634`) — recoverable but annoying, currently guarded only
  by `disabled`.
- **Sketch (M):** pointerdown starts a rAF/CSS `--hold` fill on the button
  (`::before` scaled by progress, 700 ms); pointerup/leave before 100% drains it
  back (the reversibility is the point); keyboard parity via `keydown`/`keyup`
  holding Space/Enter; `aria-describedby` announcing "hold to confirm";
  under reduced motion or for keyboard-only users, fall back to the existing
  click→modal path. Do **not** apply to Uninstall — keep its modal.
- **Priority/effort: P3 / M** (a11y + touch + keyboard parity make it bigger than it looks).

### 3. magnetic-button — leans toward cursor

- **Verdict: Absent.** No `pointermove`/`mousemove` handlers in any scoped
  component; the only transform feedback on buttons is `:active` press
  (`tokens.css:839-841`, `scale(0.992)`) and hover brightness (`tokens.css:866-868`).
- **Applicability: Low.** This is a dense desktop utility with a 32–34px toolbar
  (`shell.css:995-998`). Magnetic pull on *Mount* (`Toolbar.tsx:374-382`) or icon
  buttons would fight hit-precision and native-platform expectations across all
  three skins.
- **Sketch (if ever):** only on the primary Mount button, `pointermove` →
  `translate(max 3px)` toward cursor, spring back on leave, guarded by
  `(pointer: fine)` and reduced-motion. Effort M for near-zero benefit on a
  file-manager shell.
- **Priority/effort: P3 / M — recommend defer/reject.**

### 4. tab-pill-glide — leading edge first, trailing catches up

- **Verdict: Partial (colour swap only).** Segmented controls are everywhere:
  Toolbar view toggle (`Toolbar.tsx:309-332`), Sidebar skin/theme dev controls
  (`Sidebar.tsx:257-298`), Settings theme/skin/video-engine
  (`SettingsPage.tsx:356-372,390-402,430-449`), and Inspector tabs
  (`Inspector.tsx:519-548`, styled `files.css:1417-1444`). Every one of them flips
  `background`/`color`/`box-shadow` on `.is-active` over 150ms
  (`tokens.css:1036,1043-1048`; `files.css:1432,1439-1444`). There is **no moving
  pill element** — no absolutely-positioned indicator, no `offsetLeft`/`width`
  measurement, no stretch. The active segment teleports its fill.
- **Applicability: High.** This is the most-repeated control in the shell (5+
  instances, incl. the Inspector's Details/Activity/Transfers tabs which users
  hit constantly). It is also the pattern the catalog's "continuity over
  substitution" principle describes best.
- **Sketch (M, one shared component):** add a `SegPill` indicator span inside each
  `.seg-control`/`.inspector-tabs` (both already `position`able inline-flex
  containers, `tokens.css:1014-1022`, `files.css:1417-1423`). Measure the active
  button (`offsetLeft`/`offsetWidth`, re-measure on resize via `ResizeObserver`),
  position the pill with `transform: translateX()` + `width`, and get the
  leading/trailing behaviour for free by transitioning transform at the existing
  `cubic-bezier(0.2,0.8,0.2,1)` (≈180ms) and width ~60ms later — or key it off
  direction (index delta) with `transform-origin` on the leading edge so the pill
  stretches toward the target then settles. Reuse `--seg-active-bg`/`--seg-active`
  tokens so all 3 skins × dark/light keep working. Inspector tabs need the same
  treatment (they duplicate the seg styling rather than sharing it).
- **Priority/effort: P1 / M.** Highest leverage-per-line in this document.

### 5. skeleton-handoff — shimmer reveals content in same box

- **Verdict: Partial in app, Absent in shell.** The files area has real skeletons
  (`.sk` shimmer `files.css:780-791` on the shared `shimmer` keyframe
  `tokens.css:693-700`; `FilesSkeleton`/`RowsSkeleton` in
  `frontend/src/components/FileItems.tsx:311-352`). The shell has none:
  - Settings renders a **blank page** while loading: `if (!settings || !stats) return <div className="page-scroll" />;` (`SettingsPage.tsx:300`).
  - Sidebar clouds pop straight from "No clouds connected yet." (`Sidebar.tsx:154-156`) to rows (`:157-185`) — no placeholder geometry.
  - Boot is substitution, not handoff: `if (!booted) return <BootSplash />` (`App.tsx:87`) swaps the whole tree; the splash's indeterminate `bootBar` (`tokens.css:770-795`) never morphs into content.
  - Inspector preview appears at full size with no shimmer phase (`Inspector.tsx:63-84`; the 16/9 box is `files.css:1458-1468`).
- **Applicability: High.** Settings-blank and sidebar-pop are visible on every cold start; the shimmer tokens and `.sk` class already exist to copy.
- **Sketch (S):** reuse `.sk` in identical geometry — 3 cloud-row skeletons at
  31px (`shell.css:335-349`) in Sidebar while `accounts` is unloaded; a
  usage-card skeleton (value line + bar) for `SettingsPage.tsx:300`; keep the
  Inspector preview box (already a flat `--hover` fill) shimmering until the
  thumbnail resolves. Cross-fade with the existing `fadeIn` (140ms) instead of
  swapping boxes. Add `aria-busy` on the containers.
- **Priority/effort: P1 / S.**

### 6. button-to-progress — button morphs to progress bar and back

- **Verdict: Partial.** Three shell buttons already swap their icon for a spinner
  while busy, keeping the same box: Mount-all (`Sidebar.tsx:70-78,193-214`,
  spinner at `:207`), Toolbar Upload/Mount (`Toolbar.tsx:358,380`), Settings
  clear-cache buttons (`SettingsPage.tsx:615,624,633` via `busyKind:291,324-329`).
  But there is no morph: the label never leaves, width can jitter when the icon
  swaps, and no progress fill exists on the button itself. Determinate progress
  lives elsewhere (ActivityBar lines, `ActivityBar.tsx:107-116`).
- **Applicability: High.** Mount-all (FUSE mounts are slow), Upload, and the three
  cache-clear actions are the shell's long-running operations, and each already
  has a busy state to hook into.
- **Sketch (M):** keep the fixed-height `.btn` box (`tokens.css:822-837`) and add:
  a `::after` fill driven by a `--progress` custom property (set from React where
  a percentage exists; indeterminate → reuse the `bootBar`/`activityShimmer`
  sweep, `tokens.css:788-795` / `activity.css:194-220`), label+icon cross-fading
  to spinner+`%` via opacity (existing 150ms fades). Width-driven fills can copy
  the meter idiom (`shell.css:554`). On completion, hand off to §18's check.
  Plumbing determinate % into Mount-all is the only non-CSS work.
- **Priority/effort: P1 / M** (S if done indeterminate-only).

### 7. origin-aware-menu — grows from trigger

- **Verdict: Partial.** The one true menu in scope, the context menu, is
  *positioned* at the cursor and clamped to the viewport
  (`frontend/src/components/ContextMenu.tsx:76-92,258`) but animates with the
  generic centred `modalIn` (`overlays.css:1292` → `tokens.css:627-636`:
  `translateY(10px) scale(0.975)`), and nothing sets `transform-origin` (grep:
  one `transform-origin` in the whole frontend, unrelated). Modals and the
  command palette likewise scale from centre (`overlays.css:34,1080`).
  The Toolbar/Sidebar themselves contain no dropdowns — every action opens a
  centred modal (e.g. Mount `Toolbar.tsx:374-382`).
- **Applicability: Medium.** For the context menu it's a cheap, correct-feeling
  win (menu grows from the click point, flipped when clamped at edges). For
  centred modals, centred origin is platform convention — leave those.
- **Sketch (S):** in `ContextMenu`'s existing `useLayoutEffect` (`:76-92`, where
  `left`/`top` are already computed), also set
  `style={{ transformOrigin: "${contextMenu.x - pos.left}px ${contextMenu.y - pos.top}px" }}`
  on `.ctx-menu`. The existing `modalIn` scale then emanates from the click.
  Apply the same one-liner to any future popover anchored to a Toolbar/Sidebar
  trigger (`Mount`, `PanelRight`).
- **Priority/effort: P2 / S.**

### 8. search-expand — icon unrolls into field

- **Verdict: Partial (recolour only).** Search is a permanently-visible 236px
  field (`Toolbar.tsx:258-287`; `shell.css:892-907`). Becoming "active"
  (`searchActive`/`focus-within`) only recolours border/background/ring and the
  icon (`shell.css:914-933`); the clear-×/⌘K-kbd swap is an instant conditional
  render (`Toolbar.tsx:280-286`). The width is fixed (140px min) and shrinks
  only at breakpoints (`shell.css:1064-1112`); `transition` on `.tb-search`
  covers colours, not width (`shell.css:906`). Esc clears + blurs
  (`Toolbar.tsx:266-272`).
- **Applicability: Medium.** Finder-style always-visible search is right for a
  file manager, and ⌘K/⌘F already exist (`App.tsx:54-65`). But at ≤1020px the
  toolbar is cramped (Upload label hidden, `shell.css:1100-1107`) and a focused
  search that wants more typing room is a genuine affordance.
- **Sketch (S):** add `width/flex-basis` to the `.tb-search` transition (220ms,
  existing curve) and widen on `:focus-within` only — e.g. 236→300px, capped so
  Toolbar actions never wrap; breadcrumbs already ellipsize
  (`shell.css:864-868`). Origin is centre here (the field sits mid-toolbar);
  growing symmetrically is fine and avoids pushing the Mount button.
- **Priority/effort: P3 / S.**

### 9. velocity-tilt — swing with drag velocity

- **Verdict: Absent.** No drag/velocity handling exists in any scoped component
  (no pointer handlers at all in Toolbar/Sidebar/Inspector/SettingsPage).
  The nearest transform is the ActivityBar chevron rotating 180° over 180ms
  (`ActivityBar.tsx:146-148`; `activity.css:320,328-331`).
- **Applicability: None.** The shell is a fixed CSS grid
  (`shell.css:18-44`: `sidebar-w` / `inspector-w` tokens, `tokens.css:30-32`);
  nothing in it is draggable, so there is no velocity to read and nothing to tilt.
- **Sketch:** none now. If a draggable inspector splitter is ever built (§20),
  cap tilt at ~1° on the splitter handle driven by pointer velocity, with
  reduced-motion disabling it.
- **Priority/effort: P3 / L — skip.**

### 10. liquid-heart — fills / sloshes / settles

- **Verdict: Not-applicable (literal) / Absent.** There is no heart or like
  control in the shell. The analogue is the favourite star: Toolbar
  (`Toolbar.tsx:291-306`) and Inspector (`Inspector.tsx:183-192`) toggle `fill`
  between `none`/`currentColor` instantly; CSS only recolours
  (`.is-starred`, `tokens.css:1008-1010`).
- **Applicability: Low.** A 17px star in a dense native-feeling toolbar is the
  wrong place for liquid slosh; the three platform skins aim at OS conventions.
- **Sketch (only the essence, if wanted):** on toggle, replay the existing
  `popIn` keyframe (`tokens.css:682-691`) on the star icon (key by
  `favorite` state) plus a 150ms fill fade. S-sized, P3.
- **Priority/effort: P3 / S — optional garnish.**

### 11. dark-mode-wipe — theme spreads from toggle like ink

- **Verdict: Absent.** Theme/skin/transparency changes are instant attribute
  swaps: the store sets `data-platform`/`data-theme`/`data-transparency` on
  `<html>` in an effect (`frontend/src/state/store.tsx:365-371`, resolved theme
  at `:351-352`) and `setTheme`/`previewSkin`/`toggleTransparency` just change
  state (`store.tsx:1134-1156`). Skin/theme selectors are segmented controls
  (`SettingsPage.tsx:356-402`, `Sidebar.tsx:257-298`) whose buttons pass no
  click coordinates anywhere. No `clip-path`, no View Transitions
  (`document.startViewTransition`: zero hits). Surfaces that do transition
  (`background 220ms ease`, `shell.css:140,685`) can't soften the swap much:
  the wallpaper is now a new `--wall` gradient stack (`shell.css:57-60`), and
  `background-image` doesn't interpolate.
- **Applicability: High.** Appearance is a headline Settings section, and the
  platform-skin switcher (dev preview) is the most dramatic change in the app —
  exactly where a wipe would shine. Note there is no persistent sun/moon toggle
  in the shell: `toggleTheme` exists (`store.tsx:1146-1150`) but is only surfaced
  in the command palette (`CommandPalette.tsx:198-199`), so the wipe origin would
  be the segmented control in Settings / dev panel.
- **Sketch (M, progressive enhancement):** feature-detect
  `document.startViewTransition`; capture the click point in the seg-button
  handler, pass it as an optional origin to `setTheme`, and wrap the state change:
  ```css
  ::view-transition-new(root) { clip-path: circle(0 at var(--wipe-x) var(--wipe-y)); animation: wipe 480ms ease-out forwards; }
  @keyframes wipe { to { clip-path: circle(150vmax at var(--wipe-x) var(--wipe-y)); } }
  ```
  Fallback (older WebView — WebKitGTK/WebView2 variance is real) is today's
  instant swap; gate the pseudo-element rules behind
  `@media (prefers-reduced-motion: no-preference)` since WAAPI/view-transition
  animations are **not** covered by the global kill-switch in `tokens.css:1470-1479`.
- **Priority/effort: P2 / M.** High wow, but renderer-support risk puts it after §4/§20.

### 12. number-odometer — digits roll

- **Verdict: Absent (foundation present).** Every number in the shell swaps
  instantly: ActivityBar speeds `formatSpeed(...)` (`ActivityBar.tsx:129-137`),
  live badge count (`:139-145`); Sidebar cache total
  (`Sidebar.tsx:238-240`), nav counts (`:109-111,132-136`); Settings usage value
  (`SettingsPage.tsx:481-483`), legend values (`:516`), inline stats (`:685-693`).
  What exists is `font-variant-numeric: tabular-nums` (`shell.css:256,531`;
  `activity.css:114,250`) — digits don't jitter, but nothing rolls.
- **Applicability: High for slow numbers, wrong for fast ones.** Cache totals and
  counts change on user action and would benefit; ActivityBar speeds refresh
  every poll tick — rolling digits there would be churn, not feedback.
- **Sketch (M):** a small `Odometer` component rendering per-digit columns
  (0–9 strip, `translateY` on the existing 380ms curve from `shell.css:554`) used
  only for Sidebar cache-mini (`Sidebar.tsx:238-240`) and Settings usage value/
  legend (`SettingsPage.tsx:481-483,516`). Must handle unit changes
  (KB→MB→GB length changes) by re-keying columns; keep tabular-nums + `aria-label`
  with the plain formatted string so screen readers never see digit soup.
  Explicitly exclude ActivityBar speeds.
- **Priority/effort: P2 / M.**

### 13. text-decode — letters scramble then resolve

- **Verdict: Absent.** Page titles swap instantly (`Toolbar.tsx:251-255`),
  breadcrumb labels render plainly (`Toolbar.tsx:230-250`), the boot brand is
  static (`App.tsx:24-26`). No scramble code exists in scope.
- **Applicability: Low.** Decode-on-navigation is garnish that taxes repeated
  navigation (the common case here), localisation, and screen readers.
- **Sketch (only candidate):** the boot splash title (`App.tsx:25`) resolving
  once over ~450ms with the full string in `aria-label`, skipped under
  reduced-motion (JS check required — see §1 caveat). Everything else: skip.
- **Priority/effort: P3 / S — recommend skip except possibly boot.**

### 14. drag-lift — card lifts, shadow grows, list parts

- **Verdict: Absent.** Nothing in the shell is draggable: nav/cloud rows are
  buttons with hover backgrounds (`Sidebar.tsx:100-113,161-182`;
  `shell.css:220,348`), panes are fixed-width grid tracks (`shell.css:23,30-32`
  tokens). (Drag-*over* upload feedback exists in `FilesView.tsx:479-528`, out
  of this scope.)
- **Applicability: None** for the shell as laid out. List-parting presumes a
  reorderable list; the cloud/nav lists are navigational, not reorderable.
- **Sketch:** none. Revisit only if cloud reordering or a pane splitter ships.
- **Priority/effort: P3 / L — skip.**

### 15. avatar-fan-out — stack spreads on hover

- **Verdict: Partial (static).** There are no avatar stacks in the shell: clouds
  are full rows with a 22px provider dot (`Sidebar.tsx:169-174`;
  `shell.css:366-373`), and the brand row is a single logo (`Sidebar.tsx:86-92`).
  The closest object is the Inspector multi-selection preview: up to 3 tiles
  fanned at ±38px / ±7° (`Inspector.tsx:416-422`; `files.css:1939-1971`) — but
  the fan is **fixed**: `.multi-tile` has no transition and no `:hover` state.
- **Applicability: Low.** Only the Inspector multi-preview qualifies, and it's a
  detail most users glimpse briefly.
- **Sketch (S, CSS-only):** add `transition: transform 220ms cubic-bezier(0.2,0.8,0.2,1)`
  to `.multi-tile` (`files.css:1945-1955`) and spread the outer tiles on
  `.multi-stack:hover`/`:focus-within` (e.g. ±38px→±58px, ±7°→±10°), inside the
  existing fixed 116px container (`files.css:1939-1943`).
- **Priority/effort: P3 / S.**

### 16. toast-stack — compress into pile, expand

- **Verdict: Absent (pile behaviour).** Toasts render as a plain
  `flex-direction: column-reverse` stack, capped at 4 by the store
  (`store.tsx:382` keeps `slice(-3)` + new; auto-dismiss at 4600ms `:383-385`),
  each entering with `toastIn` (`overlays.css:1355-1383` → `tokens.css:649-658`).
  There is no compression, no hover-expand, and — like the inspector — **no exit
  animation**: expiry/dismiss unmounts instantly (`Toasts.tsx:14-41`).
  Toasts are mounted by the shell (`App.tsx:130`).
- **Applicability: Medium.** Toasts fire on routine info/lock/error paths
  (e.g. every blocked upload, `Toolbar.tsx:130,138,146`), so 3–4 stacked cards
  covering bottom-centre is a real recurring sight. But errors must never be
  hidden inside a compressed pile.
- **Sketch (M):** when count > 2, add `.is-stacked` to `.toasts`: older toasts
  get `scale(0.96)` + negative overlap margin with `transition: transform 220ms,
  margin 220ms` (existing curve), newest full-size; `.toasts:hover`/`:focus-within`
  expands back to the current 8px gap. Never compress `.toast--error`. Pair with
  a simple exit (opacity/translate 150ms via a leaving class before removal) —
  that alone is worth more than the pile.
- **Priority/effort: P3 / M** (exit animation alone: P2/S).

### 17. swipe-actions — row slides, actions stretch in

- **Verdict: Absent.** No swipe/pointer-drag handlers on any shell row; sidebar
  rows are click targets (`Sidebar.tsx:100-113,161-182`), Inspector actions are
  a static grid (`Inspector.tsx:228-260,446-465`).
- **Applicability: None.** SkyFiles is a desktop Wails app (mouse + keyboard,
  native window chrome `Toolbar.tsx:159-204`); a 240px sidebar
  (`tokens.css:30`) has no room for swipe-revealed actions, and horizontal pans
  would fight the sidebar's own scroll (`shell.css:190-198`).
- **Sketch:** none for the shell. (If file rows ever want this, that's the
  FilesView scope, not shell/navigation.)
- **Priority/effort: P3 / L — skip.**

### 18. checkmark-draw — circle closes, tick draws

- **Verdict: Partial (icon swap only).** Completion states swap in a stock lucide
  icon instantly: Mount-all `HardDriveDownload → Check` (`Sidebar.tsx:206-213`,
  recoloured by `.is-mounted svg`, `shell.css:458-468`), Inspector pin
  `Pin → CheckCircle2` (`Inspector.tsx:253`), ActivityBar badge →
  `CheckCircle2` (`ActivityBar.tsx:144`). No `stroke-dashoffset` draw exists;
  the generic `popIn` keyframe (`tokens.css:682-691`) is the closest available
  approximation and isn't applied here.
- **Applicability: Medium.** Mount-all finishing and pin-offline are the shell's
  two "done" moments; a drawn tick is apt feedback and cheap.
- **Sketch (S):** for Mount-all only, replace the lucide `Check` with a tiny
  inline SVG (circle + polyline) whose dashoffset animates when `.is-mounted`
  lands (300ms, existing curve) — lucide's componentised paths make per-path
  dash lengths fiddly, hence inline SVG here and only here. Elsewhere, applying
  `popIn` to the swapped icon is a one-line approximation.
- **Priority/effort: P2 / S.**

### 19. carousel-depth — side cards shrink/blur

- **Verdict: Not-applicable / Absent.** The shell has no carousel: views swap
  wholesale (`App.tsx:113-123`), the Inspector multi-tile stack is static (§15),
  and no scroll-snap/depth treatment exists in scope.
- **Applicability: None.** No surface to apply it to without inventing a feature.
- **Sketch:** none.
- **Priority/effort: P3 / — skip.**

### 20. delete-collapse — row folds, list closes gap (shell analogue: pane collapse)

- **Verdict: Partial → the shell's worst continuity gap is here.** No deletable
  rows exist in the shell (clouds can be added, `Sidebar.tsx:142-151,188-191`,
  but not removed from the sidebar; cache-clearing just re-renders numbers —
  the bars *do* animate, `pages.css:770-775`). The direct analogue is the
  **Inspector pane**: it mounts with `inspectorIn` (200ms slide+fade,
  `files.css:1399` → `tokens.css:671-680`) but unmounts instantly —
  `App.tsx:125` renders `{showInspector ? <Inspector /> : null}` and
  `Inspector.tsx:511` early-returns `null` when closed. Closing therefore
  teleports the main panel wider with no reverse motion, violating both
  "continuity over substitution" and "reversibility". The Toolbar toggle that
  drives it (`Toolbar.tsx:334-345`) only changes colour (`shell.css:1000-1004`).
- **Applicability: High.** The inspector is toggled constantly (Toolbar button,
  ActivityBar, Sidebar Transfers shortcut `Sidebar.tsx:115-137`,
  `ActivityBar.tsx:51-61`); today every close is a jarring layout jump. The same
  treatment would serve any future cloud-row removal in `Sidebar.tsx:153-186`.
- **Sketch (M):** keep the pane mounted and animate the box, mirroring the
  entrance:
  ```css
  .inspector { width: var(--inspector-w); transition: width 240ms cubic-bezier(0.2,0.8,0.2,1), opacity 180ms ease; }
  .inspector.is-closed { width: 0; opacity: 0; visibility: hidden; transition-delay: 0s, 0s, 240ms; }
  ```
  i.e. remove the early returns (`Inspector.tsx:511`, `App.tsx:125` gate on a
  class instead), add `inert`/`aria-hidden` when closed, and mind the macOS
  floating-pane margins (`files.css:1402-1406`, workspace gap `shell.css:1016-1025`)
  so the pane collapses into the gap rather than jumping. Inner content keeps
  using `inspectorIn` on open.
- **Priority/effort: P1 / M.**

---

## 3. Cross-cutting notes

- **Reversibility is the systemic theme.** Inspector (§20), toasts (§16), menus
  (§7), and modals all enter with keyframes and exit by unmount. Fixing exits for
  inspector + toasts + context menu covers most of the catalog's "reversibility"
  principle with one repeated technique (keep mounted, transition to a closed
  class, unmount after `transitionend`/timeout).
- **Name the curve once.** Introducing `--ease-out: cubic-bezier(0.2,0.8,0.2,1)`
  and `--ease-spring: cubic-bezier(0.3,0.9,0.3,1.1)` in `tokens.css` (replacing
  the ~10 inline literals) is a prerequisite-quality cleanup for §4/§6/§20 — S
  effort, zero visual change, and it gives every sketch above a shared vocabulary.
- **Reduced motion:** the global kill-switch (`tokens.css:1470-1479`) covers all
  CSS sketches above automatically. The only JS-driven candidates (§11 view
  transitions, §12 odometer, §2 hold) must check
  `matchMedia('(prefers-reduced-motion: reduce)')` themselves.
- **Three skins multiply everything.** Any pill/wipe work must be verified
  against `data-platform` radii (`tokens.css:18-79`) and `--seg-active-bg`
  differences between light/dark (`tokens.css:101,139`) — another reason to route
  §4 through tokens rather than hard-coding colours.

---

## 4. Summary table

| # | Pattern | Verdict | Applicability | Priority | Effort |
|---|---|---|---|---|---|
| 1 | toggle-squash | Partial | High | P2 | S |
| 2 | hold-to-confirm | Absent | Medium | P3 | M |
| 3 | magnetic-button | Absent | Low | P3 | M |
| 4 | tab-pill-glide | Partial | High | P1 | M |
| 5 | skeleton-handoff | Partial (app) / Absent (shell) | High | P1 | S |
| 6 | button-to-progress | Partial | High | P1 | M |
| 7 | origin-aware-menu | Partial | Medium | P2 | S |
| 8 | search-expand | Partial | Medium | P3 | S |
| 9 | velocity-tilt | Absent | None | P3 | L (skip) |
| 10 | liquid-heart | Absent (N/A literal) | Low | P3 | S |
| 11 | dark-mode-wipe | Absent | High | P2 | M |
| 12 | number-odometer | Absent | High (slow numbers) | P2 | M |
| 13 | text-decode | Absent | Low | P3 | S (skip) |
| 14 | drag-lift | Absent | None | P3 | L (skip) |
| 15 | avatar-fan-out | Partial (static) | Low | P3 | S |
| 16 | toast-stack | Absent | Medium | P3 (exit anim: P2) | M (S for exit) |
| 17 | swipe-actions | Absent | None | P3 | L (skip) |
| 18 | checkmark-draw | Partial | Medium | P2 | S |
| 19 | carousel-depth | Not-applicable | None | P3 | — (skip) |
| 20 | delete-collapse (pane) | Partial | High | P1 | M |

**Recommended order:** §4 tab-pill-glide + §20 inspector collapse (the two
continuity fixes) → §5 skeletons + §6 button-to-progress (feedback on load/busy)
→ §1/§7/§18 small CSS wins → §11/§12 if renderer behaviour verifies → defer or
reject §3, §9, §13, §14, §17, §19 for this shell.
