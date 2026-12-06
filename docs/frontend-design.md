# Loomarr Client Platform — Architecture & Design System

**Status:** P3.5 shared system complete; Shield and Web parity migration active under #970 · companion to [`design.md`](design.md)
**Precedence:** the subsystem docs under [`design/`](design/README.md) are authoritative for *behavior* (endpoints, flows, auth, phases). This doc is authoritative for *how the frontend looks and is built*. Conflicts → the design docs win on what, this doc wins on how; fix the loser in the same PR.
**Language policy (main doc §14) applies:** the web implementation compiles to static assets embedded in the Go binary; Expo and React Native are the approved client build/runtime exception and do not add an application backend.

## 0. Refinement authority and migration state

The maintainer has authorized cross-platform consolidation of the current
design system based on **Tamagui Core**, Expo, and `react-native-tvos`. Loomarr's existing Test Card
identity is the visual foundation: its chroma bar, calibrated broadcast palette, Geist typography,
and broadcast-console character are preserved. The complete target interfaces, acceptance evidence,
delivery sequence, and retirement contract live in
[`project/plans/shared-client-platform.md`](../project/plans/shared-client-platform.md).

The sections below describe the **shipping legacy implementation** until each surface migrates. They
remain binding for code that still uses Compose and are parity evidence. New shared design work follows the
migration plan and these precedence rules:

1. Loomarr owns the semantic interfaces; application code does not depend directly on Tamagui.
2. A migration is an implementation translation, not a refinement. Shield preserves the accepted
   Kotlin/Compose presentation through its React Native replacement; Web preserves the current Web
   presentation. Before implementation,
   every migrated surface records a parity inventory against that client's shipping references.
   Existing content, actions, states, and recovery paths remain present unless the maintainer
   explicitly approves an exception.
3. Product rules, deterministic states, artwork treatment, and appropriate visual primitives are
   shared; navigation, focus, safe-area/overscan, DOM semantics, and player transport sit behind
   platform seams.
4. Existing behavior, accessibility, authorization, pairing, and playout guarantees survive every
   migration PR. Shield supports the accepted signed sideload plus a Google Play Internal test from
   the same React Native source. A clean reinstall and fresh pairing remain acceptable between the
   ephemeral-key sideload and the separately signed Play installation; cross-channel update
   continuity is not promised.
   A clean Play install discovers local Loomarr servers and makes selection remote-friendly; manual
   URL entry is a troubleshooting fallback, never the normal onboarding path or a build instruction.
5. P3.5 shared-interface publication is complete. The 2026-09-03 maintainer decision authorizes the
   full Shield and Web parity migrations; other production native clients remain later work.
6. The accepted React Native Shield surface is releasable and the Compose implementation is
   retired. The current Web surface remains releasable until its parity gates pass, then its legacy
   implementation is retired rather than maintained indefinitely.

Brand identity and product iconography follow the consolidation contract as well. The canonical
Loomarr chroma bar, wordmark, lockups, favicon, launcher icons, TV banner, and store artwork are generated
from one shared vector definition and reviewed together in Storybook. Product glyphs use one shared
outlined family behind a Loomarr-owned interface with named sizes, stroke, state, and accessibility
rules. Pairing surfaces use the canonical chroma-and-Geist lockup, while the QR code carries the
contained Loomarr mark inside a high-contrast protected centre area and sufficient error correction
for reliable scanning. Paired native shells expose a confirmed **Disconnect this device** action;
the server revokes the current device before secure local state is cleared, and a failed revocation
remains retryable. A platform asset or one-off icon is not a new source of design truth.

---

## 1. Legacy design concept: Test Card

This section records the implemented visual system that forms the basis of the refined target.
A *test card* is the color-bars calibration image broadcasters
transmitted to prove the picture was true — the original pixel-perfect contract between a station
and every screen tuned to it. The current frontend used that metaphor for a broadcast-console
aesthetic whose correctness is enforced by the Playwright visual suite.

**Aesthetic direction:** a modern, dark broadcast console — calm surfaces, precise data, mono-set channel numbers — with retro-TV warmth used as *seasoning, not sauce*. Loomarr's product soul is era-matched: Saturday-morning cartoons with period cereal ads. The UI should feel like the master control room that makes that possible: professional first, nostalgic in the margins.

**Rules that keep it tasteful:**
- CRT/scanline/static flourishes appear **only** at entry moments: the login screen, the setup wizard, and the player's tune-in loader (#2789). Never on resting pages (the Guide's empty state included), data, tables, or forms.
- All flourishes are disabled under `prefers-reduced-motion` **and** in visual-test mode (determinism, §5).
- Nostalgia lives mostly in **microcopy** ("Dead air — create your first channel", "You're on the air") and in the `onair`/channel-number idiom, not in texture overlays.

---

## 2. Design tokens

Tokens are the single source of truth. **No raw color/size literals outside the token layer** — a hex code in a component is a review-blocking defect.

### 2.1 Color — the Test Card palette

Dark is Loomarr's default presentation on first load and fresh install across web, mobile, and TV.
The operating system's current appearance does not silently select a different initial Loomarr
theme. A person's explicit saved choice may select light or system-following mode, and the refined
system ships a first-class light theme across web and native. Components consume semantic surface,
content, border, focus, and scrim roles rather than assuming a dark ground. The chroma bar and its
calibrated broadcast accents do not change between modes; supporting neutrals and contrast pairings
do. Both themes are rendered and contrast-checked in Storybook.

**Static scale (neutrals — "the set"):**

| Token | Hex | Use |
| --- | --- | --- |
| `static-950` (bg) | `#0B0C0E` | App background |
| `static-900` (surface) | `#131519` | Cards, panels |
| `static-800` (surface-2) | `#1B1E24` | Nested/hover surfaces |
| `static-700` (border) | `#2A2E37` | Hairlines, dividers |
| `static-400` (muted) | `#8B93A3` | Secondary text, placeholders |
| `static-100` (text) | `#E7EAF0` | Body text |
| `static-0` | `#FFFFFF` | High-emphasis text |

**Broadcast accents (from the bars):**

| Token | Hex | Meaning / use | Contrast notes |
| --- | --- | --- | --- |
| `signal` (amber) | `#FFB020` | **Focus, the primary action, and brand moments only** (#1909): the focus ring, the one solid primary action per view, the colour bars, the tuner lock and display numerals (direct-tune digits, the pairing code). Selection (the current page, pressed toggles, checked boxes, the tuned channel), now-airing, elapsed progress and channel numbers at rest are neutral. A focused filled action keeps its fill and adds a 3px foreground ring outside a gap, because an amber border cannot show on an amber fill | 10.7:1 on bg — AA everywhere; 8.8:1 on its tint |
| `onair` (red) | `#E5484D` | Live/actively-streaming indicators; destructive actions | 5.0:1 on bg; **on its tint use `onair-300`** |
| `onair-300` | `#E85A5F` | Badge/pill text on the onair tint | 5.0:1 on tint (computed with margin) |
| `suggest` (magenta) | `#D6409F` | **The AI color**: intent input focus, generation progress, proposal accents | 4.75:1 on bg; **on its tint use `suggest-300`** |
| `suggest-300` | `#DC5BAC` | Badge/pill text on the suggest tint | 5.0:1 on tint |
| `tune` (cyan) | `#4CC9E8` | Links, informational states, in-progress "tuning" | 10.1:1 on bg; 7.9:1 on tint |
| `lock` (green) | `#3DD68C` | Success, checklist pass, "signal locked" | 10.4:1 on bg; 8.2:1 on tint |
| `caution` (yellow) | `#F5D90A` | Warnings, drift flags, conflicts | 10.8:1 on its tint; dark text on solid fills |

**Tints are alpha washes, not fixed hexes** (adopted from the Claude Design prototype): a tint is `color-mix(in srgb, <accent> N%, transparent)` layered over the surface, with standard steps N ∈ {8, 12, 15, 30, 40}. One formula replaces six tint tokens and yields a consistent ramp per accent.

⚠ **The steps split into two jobs, and only one is contrast-gated.** Steps 8/12/15 are TEXT BACKGROUNDS — a badge or pill with accent copy on it — and the badge rule below governs them; the CI check validates each accent's `on` stop against the **15%** composite. Steps 30/40 are **fills only**: a pod segment, a progress bar, a block in the guide grid. Accent text does not clear AA on them (the `Design/Palette` page renders every step and shows exactly where the ramps fail), so putting a label on a `-30`/`-40` fill is out of contract. This was an unstated assumption until the palette page made the whole ramp visible — the rule had always been written as though 15% were the only step that existed.

**The badge/tint rule (learned the hard way, twice):** 11px badge text *is small text under WCAG* — the 4.5:1 bar applies regardless of how label-like it feels. On the composited 15% tints the base stops fail (onair 4.02:1, suggest 3.86:1); the `-300` stops pass with margin (`#E85A5F` → 4.54, `#DC5BAC` → 4.65). Every `accent-on-tint` pairing is machine-verified against the *composited* tint color; the token generator (§2.5) recomputes these ratios in CI, so a palette or alpha edit that breaks a pairing fails the build.

Additional statics from the prototype: **`signal-400` `#FFC14D`** (hover/active amber, 11.3:1 on card) and **`static-500` `#5A6170`** — 2.94:1 on cards, therefore restricted to **disabled states and decorative glyphs only**; any text carrying information uses `static-400` muted or better.

Semantic aliases map onto these (`primary`→signal, `destructive`→onair, `success`→lock, `warning`→caution, `info`→tune). The lifecycle states (§ main doc §4) map: `wanted`/`requested` static-400 · `downloading` tune · `available` lock · `unavailable` static-400 strikethrough · drift caution.

**Decade tints (The Cross, #4722).** Eight soft tints, one per decade, that reuse none of the accents above, so a decade is never read as live, a link, a warning or focus. They also draw a Library title's stand-in cover (#4860). They are theme-paired:

| Decade | Dark theme | Light theme |
| --- | --- | --- |
| 1950s | `#E6CFA8` | `#7A6644` |
| 1960s | `#F0A8B8` | `#AB4764` |
| 1970s | `#C9E08A` | `#606F32` |
| 1980s | `#B9A6F2` | `#7851CA` |
| 1990s | `#9DB4F5` | `#4561C7` |
| 2000s | `#8FD3C8` | `#4A706B` |
| 2010s | `#EDB29E` | `#96533C` |
| 2020s | `#D8B0E4` | `#84508F` |
| Neutral (breaks) | `#8B93A3` | `#515866` |

- **Where they go.** The watched channel's numeral, the By decade headings and a Library stand-in cover take them; every other channel number is plain. A channel with no single decade, or a decade outside the eight, takes neutral, which is also the colour of a break.
- **Stand-in covers (#4860).** A Library title with no artwork draws a cover: the title in the body face on a dark wash of its decade's tint (`coverWash`), with the year alone at the foot in that decade's dark tint under a hairline; the caption under the poster says the kind. No year means no foot. A year outside the eight decades, or none, takes the neutral wash. A narrow poster (a collection's pile) and a phone's tiles take the smaller title. A cover stands in for artwork, so it is the same in both themes. Title and year clear 4.5:1 on every wash, checked in CI. A thumbnail too small for words is the wash alone.
- **Contrast.** Each clears 4.5:1 (the headings are 12px, so small text) on its own theme's canvas, raised and elevated (nested and hover) surfaces, checked in CI.
- **On the selection fill** (`surface.focus`). A By decade heading (12px, small text) is never drawn on it. The watched channel's numeral (large text) may be: each theme's eight tints clear 3:1 there, checked in CI.
- **Always-dark watching chrome** (the player's chrome over the picture) takes the dark set in both themes, as the player chrome tokens do.
- The 1950s light value is less saturated than amber's light text stop (`#795000`). Amber stays focus and typed digits, red stays live, cyan stays the break's "Back in n min".
- **Beside the shipped rule.** The shipped player and Guide fill a channel's number block with the three-decade era colour (§9.2) and draw it nowhere else. The Cross changes this when it ships; until then both token sets exist.

The tokens in `web/packages/design-system/src/tokens` are the source of truth; hex above is for human reference.

### 2.2 Typography

- **Geist** (UI) + **Geist Mono** (data) — one family pair, OFL-licensed, **self-hosted from the embed** (satisfies the main doc's offline rule *and* makes visual tests deterministic — no CDN font swaps).
- Mono is a design signature, not a garnish: **channel numbers, EPG times, state badges, external ids, durations** are always mono. If it came from a machine, it's set in mono.
- Scale: 12 / 13 / 14 (body) / 16 / 20 / 24 / 32, line-height 1.5 body · 1.2 headings. Channel-number display style: mono 24–32, tabular numerals.
- **One size per role on web** (#1817, decided 2026-10-13): page title 24/600 (entity headers
  such as the channel header included); focused-flow title 32/600 (pairing); status line and
  section 20/600; subsection 14/600; eyebrow 11 mono (`Caption`); item title 14/600 on cards and
  14/500 on rows; body 14 (16 in a focused flow); meta 12; data 12–13 mono; badge 11 mono. Nothing
  renders under 11px, content stays at 12px or above, and new code takes its size from the
  `--text-*` scale rather than an arbitrary `text-[Npx]`.

- **Display roles (#2147):** the app draws a few sizes once each, 2px or more from every role above,
  and they are named roles at the size they have, not snapped onto the scale: `monogram` (a channel's
  letters on its art, 30/36, 600, tracked 0.08em), `numeral` (the info header's channel number, 30/30),
  `pairCode` (the code typed to pair a device, 32/42.67, tracked 0.3em), `microBadge` (a thumbnail's
  timecode, 9/13.5), `footnote` (fine print, 11/16.5, muted), and the tuner's `stationName` (28/42, 600,
  tracked 0.01em) and `stationTag` (17.36/26.04, 500, tracked 0.16em), which are fluid on the web:
  `clamp(18px, 2.8vw, 28px)` and 0.62 of it. A role's letter spacing is in em (`roleLetterSpacing`), and
  `Text`'s `leading="none"` sets a line height of 1 for a glyph whose box is its own height. `Design/Typography`
  shows each at its real values.
- **Lower third roles (#4728):** `thirdNumeral` (mono, 500, tracked -0.02em) and `thirdTitle` (600,
  tracked -0.01em) vary by density: 64/64 and 34/38 at pointer (full screen), 44/44 and 22/25 at touch
  (an upright phone), 52/52 and 30/34 on a television. A desktop window takes `thirdNumeralWindow`
  56/56 and `thirdTitleWindow` 28/31, and a phone on its side `thirdNumeralSide` 40/40 with the touch
  title; these three are the same at every density.

### 2.3 Space, radius, elevation

- 4px grid (`space-1`=4 … `space-8`=32). Density: comfortable default; tables use compact row height (40px).
- Half steps off the grid, recorded at their own size because the app already uses them for tight spacing inside controls and chips: `0.5`=2, `1.5`=6, `1.75`=7, `2.5`=10. The design-system `Stack` takes any step as its `gap`, keyed as Tailwind keys it (`gap-1.5` → `gap="1.5"`), so a hand-rolled layout moves onto it without rounding. `rowGap` and `columnGap` take the same steps per axis (`gap-x-4 gap-y-1.5` → `columnGap="4" rowGap="1.5"`). `direction`, `align`, `justify` and the gaps also take `{ base, sm, md, lg }` at the design system's breakpoints (`breakpoints`: 640, 768, 1024), so `flex-col sm:flex-row` is `direction={{ base: "column", sm: "row" }}`; `hidden` takes the same object and draws `display: none` (out of the accessibility tree too), so `hidden md:flex` is `hidden={{ base: true, md: false }}` and `flex md:hidden` is `hidden={{ base: false, md: true }}`; and `render="form"` types a form's own attributes (`noValidate`, `onSubmit`). Defined once in `spaceSteps` (`@loomarr/design-system` tokens); the web theme emits only the grid as `--spacing-N`.
- `Grid` is equal columns where `Stack` is one line: `columns` takes a count or `{ base, sm, md, lg }` (`grid-cols-1 sm:grid-cols-2` → `columns={{ base: 1, sm: 2 }}`), `gap`, `rowGap` and `columnGap` take the same steps as `Stack`, and a `GridItem` with `span` (a count, `"full"`, or the same breakpoint object) covers several columns (`sm:col-span-2` → `span={{ base: 1, sm: "full" }}`). On the web it is a CSS grid of `minmax(0, 1fr)` tracks, so `render="ul"` or `"dl"` keeps its structure; native lays the same cells out as rows of flex items. Columns of unequal width are a list of tracks, which can also change with the breakpoints: `grid-cols-[auto_1fr]` is `columns={["auto", "1fr"]}`, `md:grid-cols-[17rem_1fr]` is `columns={{ base: 1, md: ["17rem", "1fr"] }}`. A track is `auto`, a share (`1fr`, `1.5fr`), a fixed size (`110px`, `7rem`) or `minmax(…)`, drawn as written, so a bare `1fr` grows to fit wide content as Tailwind's does and `minmax(0,1fr)` does not. A `GridItem` takes `from` (a 1-based column, responsive) to start mid-row: `col-[2/-1]` is `from={2} span="full"`, and `sm:col-[2/-1]` over a one-column base is `from={{ base: 1, sm: 2 }}`. Native sizes each cell from its track; `from` is web only. A grid that switches to flex by container width (`@md:flex`) is not a Grid.
- `Text` with `as` draws the Tamagui text-style props `textAlign`, `textDecorationLine`, `fontVariant`, `numberOfLines` (1 truncates with an ellipsis, N clamps to N lines), `overflowWrap`, `wordBreak` and `cursor` as inline style on its element, so `text-center`, `underline`, `tabular-nums`, `truncate` and `break-words` need no `className`.
- ⚠ Whether a `Stack` shrinks as a flex item follows the Stack around it. In a **column** it does not (`flexShrink` 0, as in React Native): a Stack that shrank there collapsed below its content in a height-capped column (the import skeleton, the people roster header, filler sources, the settings cards and coverage all hit it). In a **row** it does (1), so a text cell wraps or truncates beside its neighbours (a truncating cell still wants `minWidth={0}`). A Stack with no Stack above it shrinks (1), as a `<div>` does. An explicit `flexShrink` always wins, so a `flexBasis="0%" flexGrow={1}` child of a column that must give way (a scrolling region, a `min-h-0 flex-1` section) sets `flexShrink={1}`. "Around it" is the nearest Stack above in the tree through a React context, however many elements sit between: a `<div>`, `Card` or `Surface` does not reset it, so a Stack inside a flex container that is not a Stack, under a Stack of the other direction, sets `flexShrink` itself. A responsive `direction` counts as the one in force at the current width, so `{ base: "column", sm: "row" }` makes its children's default 0 below `sm` and 1 from it.
- Radius: `sm` 4 (inputs, badges) · `md` 8 (cards, buttons) · `lg` 12 (dialogs, hero surfaces).
- Elevation in dark UIs is **borders first, shadows second**: surface + `static-700` hairline; one soft shadow token reserved for overlays (dialogs, popovers, ⌘K).
- **Non-text contrast (WCAG 1.4.11):** the `static-700` hairline is 1.3–1.4:1 — fine for *decorative* dividers and card outlines (the surface fill does the identifying), but **no control may be identified by that hairline alone.** Controls get a fill difference + the focus ring; where a border is genuinely the boundary (e.g. an unfocused outline input), use **`border-control` `#666970`** — computed ≥3:1 on the page, on cards, and on the `static-800` muted/hover surface (3.04:1, the tightest).

### 2.4 Motion

- Interaction tokens remain `fast` 120ms · `base` 200ms, ease-out. Nothing interactive animates
  longer than 300ms except the suggester's generation shimmer. The one-time launch identity is a
  documented exception based on the supplied power-on mock: 340ms chroma segments at 40ms stagger
  and a 400ms word/tagline settle. The mock's broad broadcast roll is intentionally omitted after
  visual review because it cheapened the otherwise restrained identity motion.
- **Three kinds of movement only (#2789):** the tune, sheets sliding in from their edge over 200ms,
  and 120ms opacity fades. Hover, focus and press change colour or border, never position or size:
  no scale, lift, nudge or bounce. `web/scripts/motion-rule.test.mjs` fails on a transform
  transition anywhere else; its allowlist names the tune, the sheets and the launch identity.
  **One exception (maintainer, 2026-11-21):** a Library poster grows to 104% under the pointer
  over 200ms, ease-out, so a household sees it opens. Pointer hover only: focus keeps the amber
  ring, press changes nothing, and reduced motion drops the growth.
- `prefers-reduced-motion` is honored globally (single CSS gate) and force-enabled in visual-test mode.
- Signature moments (used sparingly): checklist items "lock in" (static→clear, 200ms) during onboarding; a channel card's `onair` dot fades in when its first reconcile completes.
- Loading has four named jobs: compact inline activity, content skeleton, determinate progress, and
  signal acquisition. Preserve and refine the current tuner loader's gray-to-amber meter lock as the
  branded playback treatment; replace local `Loader2` decisions with the shared activity interface.
  A wait longer than three seconds must expose stage, elapsed time, or other useful progress context.

### 2.5 Token pipeline and migration

`web/packages/design-system/src/tokens` is the one palette and token source for every app and
package. Its semantic themes and the brand contract name every color; the web's CSS theme
(`src/tokens/web-theme.ts`, entry point `@loomarr/design-system/web-theme`) derives its raw palette,
type scale, space, radius and motion from them, so a hex lives in one place.

`make fe-tokens` renders that theme to `web/packages/design-system/generated/theme.css` (`:root`
custom properties, imported by the web app as `@loomarr/design-system/theme.css`). CI fails if the
committed file drifts from the tokens (`make fe-tokens-verify`; diff must be empty). This is the same
committed-artifact discipline as `api/openapi.yaml`. The contrast tests in
`packages/design-system/tests/web-theme.test.ts` gate every on-tint pairing.

A token does not graduate into the semantic interface merely because the web theme has it: the
visual review classifies it as keep, redesign, adapt, or retire. The custom properties serve the
web app's plain stylesheet (`apps/web/src/styles.css`: the element reset, keyframes and data-attribute
hooks) and a few inline styles; design-system components read their Tamagui theme instead.

---

## 3. Legacy component library — three layers

**Layer 0 — tokens** (§2).
**Layer 1 — primitives:** the design system, `@loomarr/design-system` (`Action`, `Field`, `CompactSelect`, `Combobox`, `Details`, `Dialog`, `Disclosure`, `InlineAction`, `Grid`, `MediaTile`, `Stack`, `Table`, `Text`, `TextLink`, `Surface`…) with `@loomarr/ui` above it, shared with native and TV. The app's old shadcn copy-ins (`components/ui`) are gone (#2147 Wave 4); a missing primitive is built in the design system with its stories first, never re-added to the app. Its web adapters keep **Base UI** (`@base-ui/react`) underneath the dialog, menu, toggle and tooltip for focus management and a11y; the app itself never imports it. ⚠ Base UI's Tooltip is **visual-only by design** (no `role="tooltip"`, no `aria-describedby`), so a tooltip whose content is information rather than a restatement of the trigger's label must declare its own description — see `FieldHelp` and design §14.
**Layer 2 — Loomarr components:** the actual product library, in `apps/web/src/components/loomarr/`. **Pages compose Layer-2 components.** Every Layer-2 component: typed props (named variants, not ad-hoc class strings) from the orval client where applicable, a co-located Storybook story (§5) enumerating all states, and renders RFC 7807 errors through the shared `ErrorState`/field-error patterns — never raw JSON.

### Signature components (the vocabulary of the app)

| Component | Purpose | States to register |
| --- | --- | --- |
| `AppShell` | Nav rail + ⌘K + quiet server-version identity above the account footer + user menu. The compact rail exposes the full identity accessibly; admins link to System → About, while members are not sent into admin-only Settings. | member / admin / mobile-web collapsed |
| `PageHeader` | A page's single semantic title, optional explanatory copy, and optional page-level actions/status. Owns the page-edge gutter, divider, and responsive action stacking. | title only · title + description · with actions |
| `StateBadge` | Provisioning lifecycle chip (mono) | wanted · requested · downloading · available · unavailable · drift |
| `OnAirIndicator` | The red dot with a pulse (pulse ≤ reduced-motion) | off · live · reconciling |
| `IntentInput` | The hero — NL intent with `suggest` magenta focus ring + template chips | empty · focused · template-filled · submitting |
| `GenerationProgress` | SSE-driven suggester steps | searching · reasoning · scoring · done · failed |
| `ProposalReview` | Lineup + acquisitions with rationale, confidence, alternates; edit-via-search | draft · submitted · approved · denied · partially-edited |
| `PodTimeline` | A break visualized: bumper→ads→bumper with era/audience chips | matched · fallback-widened · bumper-card-only |
| `ClipCard` | Filler clip w/ kind/era/audience/category chips | tagged · untagged · ai-suggested-tags |
| `ChecklistItem` | Wizard/Settings check row | pending · running · pass · fail(+hint+doc-link) |
| `ApprovalQueueItem` | Admin queue row with one-click approve/deny | pending · approving · denied |
| `SearchCommand` | ⌘K palette over `/v1/search` scopes + channels + help | idle · results(in-library flag) · empty |
| `EmptyState` / `ErrorState` | Mandatory for every list / RFC7807 renderer | per-surface copy variants |

---

## 4. Target shared-client architecture

### 4.1 Workspace layout (pnpm, inside `web/` during migration)

```text
web/
  packages/api/            # orval output: wire models and query functions
  packages/core/           # validation, SSE, formatters, platform-neutral domain logic
  packages/fixtures/       # deterministic domain scenarios shared by stories and tests
  packages/test-support/   # test-only: renderUi and the atomic-CSS readers for universal packages
  packages/design-system/  # semantic tokens, Tamagui config, fonts, icons, primitives
  packages/ui/             # shared product and viewer modules
  packages/ui-tv/          # D-pad focus, overscan, remote, and TV guide adapters
  packages/player/         # shared playback state interface + platform adapters
  apps/web/                # Vite delivery adapter; embedded in the Go binary
  apps/mobile/             # Expo Router; iOS and Android touch clients
  apps/tv/                 # Expo + react-native-tvos; Android TV and Apple TV clients
```

The directory remains named `web/` through parity migration to avoid coupling a workspace move to
the UI proof. A later rename is allowed only as an isolated mechanical change. Packages follow
[`web/packages/README.md`](../web/packages/README.md): root files are the interface, nested source is
private implementation, tests use the interface, and the graph is acyclic.

### 4.2 The sharing decision (explicit)

**Share product implementation where behavior and information hierarchy are the same; adapt the
interaction and platform mechanics that genuinely differ.**

| Shared implementation | Adapter-owned implementation |
| --- | --- |
| semantic tokens, themes, type roles, artwork, metadata, actions | font loading, safe area, overscan, DOM-only semantics |
| `packages/api`, `packages/core`, and deterministic fixtures | cookie/CSRF browser transport vs paired-device native transport |
| Guide shaping and time-axis math; player/overlay state machines | TanStack Router vs Expo Router; hls.js vs native playback |
| product component source where semantics match | pointer/keyboard, touch/gesture, D-pad/focus and remote events |
| story state contracts and fixture data | platform renderers, interaction tests, and visual baselines |

**Superseded decision, retained as migration history:** the original system rejected Tamagui and
react-native-web in favor of Tailwind/shadcn on web and a future NativeWind/React Native Reusables
client with no shared component implementation. That decision no longer governs new work. Tamagui
Core is the candidate implementation behind Loomarr-owned modules; NativeWind and Gluestack are not
parallel styling authorities. The full Tamagui UI theme is not adopted.

The candidate framework does not define the seam. Production applications import Loomarr packages,
not Tamagui. This keeps a rejected spike recoverable and makes replacing the implementation local.

### 4.3 Forms & state

- **TanStack Form + zod**, the zod schema passed straight to the form as a **Standard Schema** validator — no resolver adapter. Zod schemas live in `packages/core` so mobile reuses validation verbatim, and `@tanstack/form-core` lets it reuse the form logic too. (Not shadcn's `<Form>`: that wrapper is react-hook-form-bound, and Loomarr's fields are the design system's `Field`, so there was nothing to inherit.)
- **No global state library.** TanStack Query owns server state (SSE-invalidated, main doc §12); local UI state is React state. Introducing zustand/jotai requires updating this doc first.

### 4.4 Route payloads are bounded

File-route code splitting only helps when a route's imports stay behind that route boundary. Production
code imports the nearest component or domain barrel (`@/components/loomarr/dashboard`,
`@/filler/filler-page`), never an app-wide barrel such as `@/components/loomarr`, `@/channels`,
`@/filler`, or `@/settings`. The same rule
applies to workspace packages: runtime code imports a tag/model subpath from `@loomarr/api` and a
single module from `@loomarr/core`, while their package roots remain the complete public catalogs for
tests and tooling. Using a catalog barrel in the running app lets the bundler merge unrelated screens
back into one eagerly preloaded chunk.

The production build enforces both sides of this contract: no JavaScript chunk may exceed 500 KiB, and
the entry script plus its module preloads may not exceed 1 MiB uncompressed. The first bound keeps one
heavy screen from becoming a parse cliff; the second catches a nominally split build that still downloads
the whole app before authentication or route selection.

The frontend lint gate also reads every production TypeScript import and rejects those catalog roots,
including type-only imports. That stricter source rule keeps the interface obvious in editors and prevents
a later value import from silently changing a type-only dependency into an eager runtime dependency. Tests
and stories may use the complete catalogs because they are tooling entrypoints rather than route payloads.

The embedded production server negotiates gzip for HTML, JavaScript, CSS, and other compressible static
formats. It prepares those representations once when its handler is constructed, not on every request;
the route budget above remains uncompressed so compression cannot hide parse and evaluation regressions.
The document also starts the initial `/v1/auth/me` read while that entry graph is downloading. The shared
API transport adopts that exact response once, preserving the route guard's error handling without putting
the session round trip after JavaScript evaluation or issuing a duplicate request.

---

## 5. Component workshop + pixel-perfect testing (Storybook + Playwright)

The component library lives in **Storybook** — the workshop for building and reviewing modules in
isolation. Story states and fixtures are shared; web and on-device Storybooks render the appropriate
adapters. Playwright remains the deterministic web renderer, while emulator/device captures and
interaction tests prove native behavior. **A browser rendering of React Native code is not TV
evidence.**

**Why Storybook over a hand-rolled `/__gallery`:** stories are the industry-standard component contract (CSF), they double as the dev workshop (controls, autodocs, the a11y panel), and they carry to the future mobile app (§4.2) via `@storybook/react-native`. The mechanics below preserve **every guarantee** of the earlier registry plan — offline, deterministic, committed baselines, 100%-coverage-enforced. **Chromatic is rejected on the record:** it is a hosted SaaS visual-diff service that would send our UI off-box and break the offline/self-hosted rule (§2.2, main doc §16); visual regression stays self-hosted Playwright against the offline `storybook-static` build.

### 5.1 Stories are the contract
- **Co-located CSF stories** — every Layer-2 component has a `*.stories.tsx` beside it (folder-per-component), and every Layer-1 design-system piece has its workshop stories under `apps/web/src/design-system/`, enumerating **every registered state**. Storybook 10 (`@storybook/react-vite`) indexes them; the built `storybook-static/` is the offline gallery. **A component without a story fails the build** — a coverage test enumerates the component barrels against the story index (the successor to "unregistered components are a lint error").

  ⚠ **Layer 1 is in scope.** Primitives are restyled **through the token layer** (§2.5), so a palette or alpha edit moves all of them at once — and with no primitive stories, neither the gallery nor the visual suite would show it. The tokens are precisely the thing most likely to change and least likely to be noticed, which makes the primitives the *last* place to skip coverage. A primitive's story enumerates its variants (every `Action` variant and tone, every `Badge` tone), because those variants are what the token edit moves.

### 5.1a The library is browsable, not just complete

Coverage says every component *has* a story. It says nothing about whether a person can **find** one — and past ~30 components a flat alphabetical list stops being a gallery and becomes a lookup table you have to already know the answer to.

- **Stories are grouped by what a component is for**, not by where its file sits: `Design/*` (the system itself — palette, tokens, type, spacing), `Primitives/*` (Layer 1), then Layer 2 split by domain (`Channels/*`, `Guide/*`, `Filler/*`, `Setup/*`, `Shell/*`, `Feedback/*`). The folder layout stays flat and co-located; only the story `title` carries the grouping, so nothing moves on disk.
- **The design system documents itself in the workshop.** `Design/Palette` renders every accent with its hex, its tint ramp, and its **measured** contrast ratios — read from the design-system web theme tokens, never retyped, so the page cannot drift from what the build enforces (§2.5). `Design/Tokens` lists the full set; `Design/Typography` and `Design/Spacing` show the scales. The rules in §2 stop being prose only a maintainer has read and become the first thing anyone opening Storybook sees.
- **The `Design/*` pages are ordinary CSF stories, not MDX.** MDX would need `@storybook/addon-docs` (a new dependency, §14) to render prose that sits *beside* the values; a story renders the values themselves — it type-checks against the web theme tokens, gets a visual baseline like every other story, and cannot drift from the generated stylesheet. Explanation rides along as rendered copy in the page. Executable documentation over described documentation, and no new dependency to justify.

### 5.1c Layer 2 must not re-implement Layer 1

§4.1 says primitives are restyled only through tokens and Layer 2 composes them. Nothing enforced the second half, and an audit found Layer 2 quietly growing its own primitives:

| Duplicated pattern | Where | Should be |
| --- | --- | --- |
| Small tinted chip, mono/uppercase | `Badge` (L1) **and** `StateBadge` (L2), each with its own `cva` and its own tint classes | `StateBadge` composes `Badge` |
| `font-mono text-[10px] uppercase tracking-…` caption | **21 occurrences across 11 components** | a `Caption` primitive |
| Status dot (`size-2 rounded-full`, pulse when live) | `GenerationProgress`, `GuideGrid`, `OnAirIndicator` | a `StatusDot` primitive |
| 15 Layer-2 components import **no** primitive at all | — | audited case by case; a leaf like `TunerLoader` legitimately owns its markup, a card-shaped one does not |

**Why this matters more than tidiness.** The badge/tint contrast rule (§2.1) — the one learned the hard way, twice — is now encoded in `Badge` *and* `StateBadge` independently. Fix a stop in one and the other stays wrong, and **the contrast gate cannot tell**: it verifies token *pairings*, not which components consume them. Every duplicated pattern is a second place a design rule has to be remembered rather than inherited.

**The rule:** a visual pattern appearing in three or more Layer-2 components is a Layer-1 primitive, and Layer 2 composes it. Extraction is not a refactor to schedule later — the duplicate is the bug, because it is where the next contrast regression will land.

### 5.1b Story args come from `packages/fixtures`

§4.2 lists **"Storybook story *contracts* (CSF states) + `packages/fixtures` args"** as SHARED across web and the future mobile app: a component's states are defined once and each platform renders them. A story that hand-rolls DOMAIN data is not portable — it is a web-only literal the native Storybook cannot reuse.

**The rule:** any arg representing domain data (a channel, a clip, a proposal, a guide row, a title) comes from `@loomarr/fixtures`. Presentational args stay inline — a `size="lg"`, an `open` boolean, a `state` enum, a name-and-number pair are not domain data, and pushing them into a shared package would bloat it with values no other platform benefits from.

This is also what keeps the visual suite honest: fixtures are deterministic by construction (§4.2 — no `Date.now`, no randomness), while an inline literal invites a live clock straight into a snapshot.

**Audit result: the library already complies.** Eight stories import fixtures and the rest pass presentational args only — no story constructs a DTO inline. An earlier draft of this section reported "38 of 46 stories hand-roll their args", which was a miscount: it subtracted the fixture importers from the total and assumed the remainder were all domain data. Recorded because the wrong number nearly bought a 38-file migration that the codebase did not need.
- **`make fe-visual`** builds `storybook-static` on the host, then runs Playwright **inside the pinned official Playwright Docker image** (the reference rasterizer, §5.2) over every story at **two viewports** (1280×800 desktop, 390×844 mobile-web) with `maxDiffPixelRatio: 0.001`. The committed baselines are the `*-linux.png` that image produces; **the only sanctioned update path is the Visual baselines workflow**, which runs `make fe-visual-update` (same image) on a CI runner and commits only the changed PNGs to the PR ([Testing](contributing/testing.md#updating-visual-baselines)), and baseline diffs are reviewed as images in the PR. The container reuses the host's JS-only `node_modules` and the browsers baked into the image — no in-container install, so a dev's native binaries are untouched.
- **Interactive story setup must finish successfully before a baseline is evidence.** The gallery waits for Storybook's render phase and accepts only `finished`; `errored` and `aborted` fail the test before pixels or axe are evaluated. Capturing the component's pre-interaction fallback after a broken `play()` function is a false-green baseline, not graceful degradation.
- **`make storybook`** runs the dev workshop; **`make storybook-build`** produces the static gallery.
- Page-level snapshots cover key screens (each wizard step, Channels, Suggest workspace, Settings) with a shared `mask()` helper for dynamic regions.

### 5.2 Determinism kit (what makes pixel-perfect honest)
- **`make fe-visual` and CI both run in the official Playwright Docker image** — one rasterizer, one font stack — against the static `storybook-static` build (no dev server, no HMR). macOS/GPU rendering is *not* the reference and is expected to drift; the image is. Launch flags pin the rest: `--disable-gpu` (software GL), `--force-color-profile=srgb`, `--disable-lcd-text` (grayscale, non-subpixel text AA).
- Self-hosted Geist (§2.2), loaded in `.storybook/preview`; each test waits for the story to render, then awaits `document.fonts.ready`.
- Visual-test mode: Playwright forces `prefers-reduced-motion: reduce`, and each test injects `animation: none` before the shot — reduced-motion only *fast-forwards* (`duration: 0.001ms`), which leaves an **infinite** spinner frozen at a random frame; `animation: none` freezes it at its initial state. Snapshots target the **component element** (`#storybook-root`), not the centered page, whose fractional margins shift text AA run-to-run.
- A rare residual sub-pixel AA jitter is de-flaked by **test retries** — a real visual diff (or an a11y violation) reproduces and still fails every attempt, so retries never mask a regression.
- **Injected fixed clock** (all times render from a frozen date) and shared `packages/fixtures` data — the same "test card" fixtures the web and future mobile stories use; no `Date.now`/random.

### 5.3 Accessibility gate
- **a11y is enforced from both sides:** `@storybook/addon-a11y` (axe-core) surfaces violations live in the workshop as you author, and the CI gate runs **`@axe-core/playwright`** over every story in `storybook-static` — the *same* Playwright pass as the visual suite, so pixels and axe share one browser layer. Zero serious/critical violations, WCAG AA contrast — this exact class of failure is what the gate exists to catch.
- **Contrast is enforced twice:** the token generator (§2.5) recomputes every published fg/bg pairing at build time and fails CI on regression; axe verifies the rendered result.
- **Live regions:** SSE-driven state changes that matter to a person — a channel flipping ON AIR, a checklist item locking, a proposal completing — are announced via a single polite `aria-live` announcer (never one per component; a chorus of live regions is its own accessibility bug).
- **Badges:** stylized uppercase mono text pairs with a sentence-case `aria-label` ("On air", "Backfilling 4 of 7") so screen readers speak words, not letter-spaced shouting.
- **Forced colors:** one story smoke pass under `forced-colors: active` (Windows High Contrast) — layouts must survive; the CRT flourishes must vanish.

These suites join **phase 13's gate** in the main doc's build plan.

---

## 6. UX standards ("sensible elements")

### Onboarding — welcoming, on-theme
- Voice: warm broadcast metaphor without cosplay. "Let's get you on the air." Checklist items *lock in* (`lock` green) as each signal is acquired; the webhook handshake shows a live "listening…" state that flips on receipt.
- **Failures never blame.** Every red check = plain-language cause + the exact fix + a deep link into the embedded docs (backend contract, main doc §13). No stack traces in the wizard, ever.
- Resume-safe: the wizard reflects `GET /v1/setup/status` truth, so a browser refresh loses nothing.
- The finale is the payoff: the guided first channel ends with its channel flipping to **ON AIR** — the product's promise, demonstrated in the first ten minutes.

### Config that makes sense
- Settings opens on a searchable task home. Ordinary destinations are grouped by setup, access and
  devices, this server, troubleshooting, and Filler; **Advanced settings** is the raw-key escape
  hatch (config-design §5). Persistent Settings and System tab matrices are not used.
- Per-key provenance: env-pinned fields render locked with a "set via environment" chip; everything else is editable with configure → validate → save (main doc §13/§15). No inputs that look editable but aren't.
- The re-runnable connection checklist is embedded at the top of Connections — Settings *is* the troubleshooting console.
- Destructive actions live in an isolated danger zone with typed confirmation (`onair` styling).

### People — scan first, manage in context
- The route title is **People**. Its primary surface is a searchable roster with role and status filters; identity, authentication source, role, request usage, and enabled state remain scannable without opening a record.
- Selecting a person opens a right-edge detail sheet on desktop and a full-width overlay on narrow screens. Focus is trapped while it is open, Escape and the close control dismiss it, and focus returns to the selected roster item.
- Access, request policy, active sessions, local-password reset, and account status live in the detail sheet. Each edit persists immediately through its existing endpoint; there is no page-level Save action.
- Self-demotion and self-disable remain unavailable. Password controls appear only for Loomarr-local credentials, and account disablement is isolated in the sheet's danger zone.
- Search and filters operate on the loaded roster and expose an explicit no-results state. The mobile roster uses compact cards rather than a horizontally scrolling desktop table.
- Media-server import is a focused dialog launched from the page header. It keeps imported accounts visible but unavailable for selection, distinguishes server-disabled and server-admin accounts, and searches or filters only the loaded candidate set. Select/clear-all affects only the visible importable results and never silently selects a hidden account.
- The import dialog previews the initial Loomarr role (a media-server admin initially becomes a Loomarr admin) and explains the credential lifecycle: Emby/Jellyfin validates the supplied password, then Loomarr stores only a non-reversible Argon2id verifier after successful sign-in and refreshes it after later provider sign-ins so outage access remains available. Sync is an explicit operation for identities already imported; it never provisions an unselected account.
- When no media server is configured, the import action opens a useful explanation with a direct route to Connections settings rather than becoming a dead or failing control. Import and sync success refresh the roster; failed operations retain the selection and render their RFC 7807 problem details.
- Local-account creation is a focused dialog launched from the page header, not a permanent panel below the roster. It is the direct fallback for someone without a media-server account or invitation path: the administrator supplies a username and password, Loomarr stores only its Argon2id verifier, and Loomarr owns later password reset. Member is the default role; creating an administrator requires an explicit choice.
- The local-account dialog trims usernames and rejects an empty username or a password shorter than eight characters before sending its existing generated request. RFC 7807 problem details remain visible in the dialog. Success clears every field, restores the member default, closes the dialog, and refreshes the roster; Cancel, Escape, and the close control clear the password and return focus to the header action. The dialog is full-width within the mobile gutter and keeps its actions reachable without horizontal overflow.
- An imported person's detail keeps password reset unavailable because Loomarr cannot change the provider's password. Its copy distinguishes provider ownership from offline readiness: Emby/Jellyfin owns password changes, while successful provider sign-ins create or refresh Loomarr's non-reversible Argon2id verifier for outage login.
- **Invite person** is a focused admin dialog beside Create local account and Import. It chooses a
  reserved local username or one exact importable Library account, previews the selected Loomarr role
  (member by default; administrator explicit), and accepts an optional contact email. Creation does
  not activate a person. Its ready state names the identity, role, and expiry and offers Copy link,
  Show QR, Send email when configured, Regenerate, and Revoke without making email a prerequisite.
- The roster and detail sheet compose Invitation lifecycle with the latest email outcome: Pending,
  Email delivered, Email failed (with retry), Redeemed, Expired, or Revoked. Delivery failure never
  removes the Invitation and always preserves QR/copy fallback. Closing or cancelling clears the
  plaintext grant from component state; it never enters local/session storage, a query key, telemetry,
  error copy, stories, or fixtures.
- Invitation QR uses the same design-system presentation as device pairing, including a labelled
  copy alternative and scan guidance, but its language always says **person invitation** and never
  device pairing. Regeneration replaces the rendered matrix and announces the change; focus stays on
  the initiating control rather than jumping to the image.
- `/join` is a public focused route with no application chrome. It removes the bearer from visible
  URL/history into memory before rendering, shows reserved identity, role, credential path, and
  expiry, and requires an explicit Join action. Local redemption collects and confirms a password;
  imported redemption collects the Library password and authenticates the exact reserved account.
  Refresh after URL cleanup intentionally cannot recover the bearer and shows a safe restart state.
  Invalid, expired, revoked, already-used, and concurrent-loser grants share non-enumerating copy.
- `/forgot-password` and `/reset-password` use the same focused shell. The request confirmation is
  identical regardless of eligibility; the reset route follows the same bearer cleanup and explicit
  submission rules as `/join`. Imported-person copy directs password changes to Emby/Jellyfin only
  after an authenticated person views their own credential details, never from the public response.

### Empty, error, loading
- **Every list has an empty state with exactly one next action.** "Dead air — create your first channel." · "No clips yet — drop files in the filler folder or point MeTube at a playlist." · "Queue's clear — nothing awaiting approval."
- Errors: RFC 7807 `title` in a toast (sonner) for mutations, inline field errors via TanStack Form for forms; retry offered only where the operation is idempotent.
- Loading: **skeletons, not spinners**, for anything list-shaped; the word "Tuning…" is reserved for suggester generation. SSE keeps surfaces live so loading states are rare after first paint.

### Responsive posture
- Desktop remains the primary administrative surface, while mobile web and the Expo client provide
  first-class read, approve, Guide, and Watch journeys. TV is watching-first rather than a scaled
  desktop admin UI. Shared information hierarchy does not imply identical density or navigation.
- TV layouts use logical units and fill both 1920x1080 and 3840x2160 output. Overscan/safe-area
  padding lives inside an edge-to-edge surface and never produces an outer frame.
- **One page-edge contract.** Every top-level route begins with `PageHeader`; nested route navigation may precede it, but may not restyle it. The header owns the 24px horizontal gutter, 16px vertical gutter, bottom rule, one `<h1>`, bounded explanatory copy, and page-level actions/status. At mobile widths those actions stack below the copy so the title never collapses into a narrow text column. Entity-detail and focused workflow headers may add domain identity, but keep the same gutter and title scale.
- **Content width is picked by task, from six named tiers** (#1817, decided 2026-10-13). A route
  sets its tier's width from the table below as a design-system `maxWidth`, and never picks a width
  off the table. Every capped tier is centred. The gutter is 24px, and 16px below `sm` where a
  surface has adopted it (the Guide's create panel); other routes keep 24px.

  | Tier | Width | For | Routes |
  | --- | --- | --- | --- |
  | `browse` | full | a time grid you scan across | Guide |
  | `overview` | 1120 | a page of several sections and grids | Home |
  | `detail` | 896 | one entity, tabbed, mixed forms and lists | channel detail, the Watch player included |
  | `reading` | 768 | a single-column queue or list | Requests, request detail |
  | `form` | 672 | a form or an inline workflow | Account, the Guide's create panel |
  | `focused` | 512 | one task with no chrome competing | Pair |

  Settings (1024) is outside the tiers and left as it is.
- **Card or row** (#1817, decided 2026-10-13). A *card* has a picture slot (artwork or the
  code-drawn `ArtworkFallback`) and the whole item is one destination; it sits in a grid. A
  *decision card* is one item the viewer must decide on, with several actions and consequence text
  (Requests' Needs you). A *row* is a scannable item of one kind with at most one progress readout
  or one trailing action, inside a `ListGroup` (Requests' In progress and Done, Home's lists). A
  *panel* holds a form or a group of rows and is never a link. The same entity takes the same shape
  at the same density.
- **Two card families for lists** (#2765; exceptions decided 2026-11-09, #3413). A list item with a
  picture is a `PictureCard`; one without is a `RowCard` (a round lead, the title, one metadata line,
  one action). The Home wall tile and the guide row are the two named exceptions: each is its own
  layout, not a variant of either family. A row card keeps at least 180px for its title beside the
  action; a row with less room puts the action on a line of its own, on the trailing edge (#3429).
- **Generic widgets live in the design system.** `ListGroup`, `ListRow`, `PanelRow`, `RowCard` and
  the card parts come from `@loomarr/design-system/rows`; `SearchField` and `YearField` from
  `@loomarr/design-system/fields`. `PictureCard` is product-shaped and stays in `@loomarr/ui`.
- **One navigation treatment per level.** `AppShell` owns primary navigation and `NavTabs` owns every route-level tab bar, including nested Settings pages. Pages do not hand-build a third active-state treatment.

---

## 7. Deliverables & integration with the build plan

- **Shared-client migration P0-P8:** the authoritative sequence and adoption evidence are in
  [`project/plans/shared-client-platform.md`](../project/plans/shared-client-platform.md).
  The 2026-09-03 maintainer decision authorizes Shield and Web parity migration under #970. Web
  route cohorts may run while physical Shield acceptance is pending once shared interfaces are
  stable; visual refinements and the other native clients remain later work.

- **Phase 1** (main doc; also add the `web/packages` layout to its repo-layout block): `web/` workspace skeleton + `packages/tokens` with generators + self-hosted fonts + the `fe-tokens` make target.
- **Phase 13**: everything else here. **Gate additions:** story coverage = 100% of **Layer-1 primitives AND Layer-2 components** (each has a co-located `*.stories.tsx`); visual baselines committed for all stories at both viewports; axe clean (`addon-a11y` `test: 'error'`); `fe-visual` green in the Playwright Docker image.
- **Library-health gate** (§5.1a, §5.1b), enforced by the same coverage test rather than by review habit:
  - every Layer-1 primitive has a story enumerating its variants;
  - every story `title` carries a group prefix — a bare `Loomarr/<Name>` fails, so the sidebar cannot silently flatten again as the library grows;
  - the `Design/*` pages exist and read their values from the **generated** token artifacts (a hand-typed hex in a swatch is the drift §2.5 exists to prevent);
  - a story whose args contain domain data imports them from `@loomarr/fixtures`.

  **Written as a gate on purpose.** Every finding in §5.1a/§5.1c was a rule the library outgrew, not a rule anyone broke: 46 components under one flat namespace, nine primitives with no story coverage, `StateBadge` forking `Badge`, 21 hand-rolled captions across three off-scale sizes. None of that was visible to a gate, so none of it surfaced until someone went looking — and the one finding that turned out to be a miscount (§5.1b) is itself the argument for gates over audits: a number nobody can re-derive is a number that will be wrong. A convention that only lives in prose decays at exactly the rate the library grows.
- **Makefile additions:** `fe-tokens`, `storybook`, `storybook-build`, `fe-visual`, `fe-visual-update` (join the AGENTS.md command contract).
- This doc is a **seed doc**: incorporate as `docs/frontend-design.md` during phase 14; the palette table also feeds the docs site's own styling.
- **Visual reference (authoritative for look):** the Claude Design prototypes ship in-repo at `design/loomarr-prototype-desktop.dc.html` and `design/loomarr-prototype-mobile.dc.html` — recreate them pixel-perfectly per the handoff README (match visual output, not internal structure). Two reconciliation deltas apply on top of the prototypes: badge text on tints uses the `-300` stops (the prototypes predate the contrast calibration), and `static-500` text is demoted to disabled/decorative. Gallery baselines (§5) are judged against the prototypes-plus-deltas.

## 8. The Image primitive (formerly `design.md` §22's frontend contract)

The image service is described in [`design/images.md`](design/images.md). One Layer-1 `Image`
primitive consumes it; no surface hand-writes an `<img>` against the service. Beyond
`<picture>`/`srcset`, three properties are required:

- **Explicit `width` and `height`**, so browsers derive `aspect-ratio` and layout shift is zero. The
  API returns real dimensions and each role has a fixed aspect.
- **A `priority` mode.** Lazy-loading the LCP image is the most common self-inflicted image
  regression. `priority` means eager loading, high fetch priority and **no async decoding**; the
  default is lazy, async and low priority. The first row of any poster grid is `priority`.
- **A built-in error fallback**, because `logo` values can be operator-pasted URLs.

Ship explicit `sizes`; do not use `sizes="auto"`, which Safari does not support in any version.
Revisit when Interop 2026 lands it.

**A resource that stores a URL carries the record beside it.** `Image` takes the whole image record
(dimensions, ThumbHash, srcsets), not a hash. `ChannelDTO` has `logo` (the URL, unchanged) and an
optional `logoImage` present only when the logo resolves to one of this instance's images.

- **Enrichment, never replacement.** A pasted external logo is supported, has no `logoImage`, and
  renders as a plain `<img>`.
- **The URL-to-record lookup validates.** The field is operator-writable, so only a full
  64-character lowercase hex hash is looked up; anything else is an external URL. Extracting "the
  segment after `/v1/images/`" without validation forwards traversal.
- **Resolve the page's distinct hashes before mapping rows**, never inside the per-row mapper (an
  N+1). A failed lookup is an absent record, never an error, so a channel still renders when its
  image row is gone.

## 9. Player chrome — one design for every player

Every Loomarr video player — web Watch, the phone apps, Android TV and Apple TV — wears the same
chrome (maintainer, 2026-10-29, #2088). On 2026-11-09 the maintainer chose variant **J** (#3449): the
calmer band of variant G with four changes, replacing variant H (#2768), which the player was first
built from. The mock of record is [`design/watch-player/`](../design/watch-player/README.md): every
state on desktop, television, and an iPhone held upright and on its side. This section is the rules
that mock follows; where they disagree, the mock wins and this text is fixed.

**Decided next (maintainer, 2026-11-27): The Cross.** A critique of the shipped Home, Guide and Watch
found one idea drawn six ways and a band that talks over the picture. The design that replaces
variant J is [`design/watch/`](../design/watch/README.md): Loomarr opens on the picture, a channel
column and the film strip meet at a lower third set as type, the Guide becomes a view of the same
screen, and the band, the on-screen channel keys and the white Play key go. It is not built. This
section describes variant J, which ships, and each build PR amends it for the part it changes.

**One channel lineup (#4725).** Channel order, groups, find, flip neighbours, the landing channel
and the last channel come from one framework-free model, `@loomarr/core/channel-lineup`. The order
is channel number and it does not wrap on screen, while flipping past the last playable channel
reaches the first. A channel that is not playable is never flipped to or landed on. The last
channel is the one just left: when it cannot be played, Last channel does nothing rather than
going to an older one. The Cross's group tabs and find are the target, not shipped; the shipped
surfaces keep their own group labels and display order.

The player is **channel-first and feels like live TV, not a streaming app**: a channel number, a
band that says what is on, a film strip of what is on next (where there is room for it), and a small
remote. It has no glass, and nothing in it needs to be discovered by hovering.

**Where it is built.** The chrome is shared design-system code in `@loomarr/ui` (the
`watching-surface` family: `PlayerChrome`, and `WatchingSurface` around it on a television), with
focus and remote navigation in `@loomarr/ui-tv`. Each app supplies only its player adapter
(`@loomarr/player`) and its input mapping. No platform keeps its own player chrome; the web-only
`VideoPlayer` controls are replaced, not restyled alongside.

### 9.1 Layers

The chrome is four layers over the picture, back to front:

1. **Picture.** Nothing is drawn on it but the bottom scrim, the channel's own watermark (burned in by
   playout), subtitles, and, during a channel change, the readout.
2. **The band**, bottom left: identity and what is on (§9.2).
3. **The control cluster**, bottom right: the keys with a smaller row of utilities directly over them,
   and Leave, a back arrow in the top left corner (§9.3).
4. **The transient layer**: what a key opens (§9.5). On desktop and television it is a menu in the
   control cluster, over the keys; on a phone it is a sheet. Playback details is a panel at the upper
   left, and Info is the on-air programme's card opened in full.

**Flat.** The chrome is solid surfaces, hairlines and **one bottom-up scrim**, the only soft edge. No
glass, backdrop blur, drop or inset shadows, gradients (other than the scrim) or bevels. Surfaces come
from the dark theme's tokens (`surface.raised` for the band, menus, cards and sheets,
`surface.elevated` for keys, `surface.focus` for an open key, `border.decorative` for hairlines) through
the `playerChrome` tokens; never raw `rgb()` values in components. Over moving video, text that sits directly on the picture gets a solid ink backing
(`rgba(11, 12, 14, 0.94)`), which is what keeps it legible over any frame. This replaces the earlier
glass elevation exception; §2.3's "borders first" holds for the player too.

#### The watching screen of The Cross (target, not shipped yet; #4731)

The layers above ship unchanged. The Cross's watching screen, `WatchScreen` in `@loomarr/ui`, is
built beside them, driven by one framework-free model, `@loomarr/core/watch-screen`, and no route
draws it yet. It takes the layout as a prop: the desktop at full screen (`full`, the list over the
picture) and the desktop window (`window`, the list beside the picture and the film strip under it;
§9.7) are built. A television and a phone come in #4736 and #4738. Switching between `window` and
`full` keeps the picture playing, the watched channel, the list's group and its scroll position.

- **What it draws, back to front.** The picture (a slot), the tune's static and bars (§9.4), the
  scrims, the lower third at the crossing and the quiet row under it (§9.2, §9.3), the first-run
  hint at the top, the channel list down the leading edge while it is open (§9.5) with the watched
  channel pinned in it drawn as the lower third, then a menu or a cover (slots: their contents are
  the shipped ones).
- **The scrims are the screen's, and nothing has a box.** One foot scrim across the full width,
  strongest at the bottom edge and fading to nothing a little under half way up, on which the lower
  third and the quiet row both stand; and, only while the list is open, one side scrim down the
  leading edge, wide enough for the list and fading out past it. The lower third and the quiet row
  draw no ink of their own here.
- **Flipping tunes; the list looks.** Up and Down on the bare picture tune at once and show only
  the lower third; they never open the list. A flip steps through the rows the list shows for the
  group in play: number order for All and Favourites, with the watched channel a stop in its number
  place even when it is not in the group, and decade then number for By decade. It wraps at the ends
  and passes channels that cannot be played; from Recent it steps through every channel in number
  order. Channels opens the list, which owns the keys until it closes; opening it and moving through
  it never tunes. OK or a click tunes.
- **Only the bare picture goes quiet**, and only where the picture fills the screen (full screen, a
  television, a phone on its side); in a window and on an upright phone nothing covers the picture
  and nothing rests. After 5 seconds with nothing open, no control holding keyboard or remote focus,
  no pointer on the controls, not paused and no digits pending, the lower third, the quiet row and
  the hint rest. Focus a pointer gave holds nothing. A key or pointer movement wakes the screen, and
  the key that wakes it also does its job. Nothing that holds keyboard focus, the pointer or an open
  layer goes quiet on a timer. Whenever the lower third is not drawn (the list takes its place, or
  the channel leaves the lineup), what the pointer and focus held on it is let go; a pointer resting
  on the quiet row holds on. A lower third drawn again under a still pointer holds the screen awake. A
  list that a key closes gives focus back to the Channels control that opened it; a pointer that
  closes it leaves focus alone.
- **Digits tune direct.** Typed digits (as many as the longest channel number has) replace the
  numeral, commit on Enter or 1.6 seconds after the last, and Esc cancels them. A number with no
  channel says so and tunes nothing. Digits already due commit before any later event. Up or Down
  while digits are typed flips, and the digits are dropped.
- **Pause.** Space or a click on the picture pauses and resumes; resuming plays on behind live by the
  time paused, and Go live returns to live. Nothing pauses while tuning in or under a cover. Any tune
  returns to live: it ends a pause and the time behind. A double click on the picture is full screen
  alone: it goes back to the playback before the first of its two clicks, however far apart they
  were, so the picture plays on afterwards and the clicks add nothing behind live. The player really
  was paused between the two clicks; that is under a second, and the screen counts it as nothing on
  purpose. With the list open over the picture, a click on the picture closes the list instead; in a
  window the list is no layer, and a click on the picture pauses.
- **A press away from an open menu** closes it and does nothing else, unless the control opens a menu
  itself: then it switches to its own menu, or closes its own. A change of layout closes any menu and
  the list over the picture; in a window the list is always up.
- **Back goes one step**: a menu's inner page back to the menu, a menu closed, typed digits cancelled,
  then the list's own steps (find closed, the tabs back to the list, the list closed); on the bare
  picture Esc leaves full screen. In a window the list never closes: its last step, and Esc from
  anywhere else in the window, returns focus to the picture.
- **A tune from outside** reaches the model as a `tuned` event; a caller never sends one to echo its
  own tune request, and an echo of the channel on screen changes nothing.
- **The first-run hint** shows until the first channel change and then not again in that session; the
  caller says whether it was seen before. It hides while the list is open over the picture and rests
  with the controls; in a window it sits at the foot of the list's column.
- **Last channel** is the channel just left. When the lineup says it cannot be played, `L` tunes
  nothing and the screen says why.
- **One amber ring** at any moment, on the quiet row, the lower third's Go live or the list's cursor;
  the list's rows, tabs and buttons are `RingedPressable`, so a mouse click leaves no keyboard ring.
  The quiet row's controls and Go live take no focus from a pointer, so a key pressed after a click
  is the picture's key. With the list open, the cursor's fill stays visible on the pinned channel.
- **One pointer rule for the foot.** The lower third and the quiet row are one region that the
  screen owns: a pointer press anywhere in it takes focus off whichever of their controls holds it
  (the list, a menu and a cover are outside it). In a window the same rule holds for every region of
  chrome the screen draws beside the picture: the list's header, the line under the picture with the
  quiet row, the film strip and the facts.
- **One rule for handing focus on.** Focus moves by itself because a control went away or a layer
  closed only after a key or a remote; after a pointer press it stays on the page. One note of the
  last input, kept for the whole page, decides; a menu a key closes gives focus back to its control.
- **Find** announces the result under its cursor through a polite live region: the search field has
  no `aria-activedescendant`, so the result cannot be carried by the field itself.
- **The model asks; the caller does.** It emits requests (tune this channel, pause, resume, go live,
  open the Guide, toggle full screen, mute, open this menu, show this message) and performs none. Time
  arrives with each event, and the model names the next time it wants to be read, as the tune does.

### 9.2 The band

- **Channel block.** `CH` over the number in mono, on the channel's decade colour (amber without one):
  96 px wide on desktop and television, 56 px on a phone, with 12 px outer corners. It is the only
  place a channel's own colour may be wider than a hairline (§9.6). Where the band has a film strip,
  the block stops at the header rows and the strip runs beneath it.
- **The band** beside it, on `surface.raised` with a hairline and 12 px outer corners, at most 960 px
  wide. It has no colour-bar edge at rest; the bars appear only while tuning (§9.4).
  1. The channel's name (strong, sentence case) on the left. On the right, Live (red dot and word) and
     the clock (mono, the AM/PM smaller). Behind live, a **Go live** key in the live colour replaces
     Live, with `n min behind` before it on desktop.
  2. **Now**, a small plain label in a fixed gutter (40 px desktop, 36 px phone), then the programme's
     title, always typed, and its episode line. On desktop the row ends with `n min left`. In a break,
     the title of the programme that comes back and `Back in n min` in the break colour. When the row
     is tight the episode line gives way first, then the title; the text column is
     `minmax(0, 1fr)`, so a long name never pushes out of the band.
  3. **Desktop and television: the film strip** is the band's foot, the full width of the band, under
     the channel block too. It is the timeline of the programme on air and what follows: each
     programme's still (its fanart, or a drawn stand-in), breaks spot by spot, a white playhead and,
     behind live, the live mark. The block on air carries no name, because the row above has just said
     it. It stands in for the progress line and the Next row, and is there whenever the band is: there
     is nothing to discover. Pointing at a block (desktop) or moving remote focus to it (television)
     opens that block's **preview card**, 12 px clear of the band: the fanart, with the title's logo on
     it when there is one (sized by area, over a flat ink wash), the name, `Starts`/`Until` and the
     time, the facts (episode, rating, genres) and two lines of synopsis.
  4. **Without a strip: the progress line and Next.** One white line over the programme's own time
     slot on a faint track, start and stop clocks at its ends (behind live, a red tick marks live).
     Then **Next** in the same gutter, the start time in mono and the next programme's name.
- **A phone's band is one row** (#4132, maintainer, 2026-11-14, option B): the full band arriving on
  every tune overwhelmed a phone's screen. Held either way, beside the 56 px block: the title (strong,
  one line) over `Channel · n min left` (secondary). In a break the second line is `Back in n min` in
  the break colour; with nothing scheduled the channel's name is the first line and "Nothing
  scheduled" the second. No Live mark, clock, episode line, progress line or Next: being live is what a
  channel is, so only **Go live**, at the row's right end, appears, and only when behind. The episode,
  the slot's times and what follows are in Info, and the film strip in More. The station-ID card keeps
  the fuller band.
- **Titles are typed, never a logo, in the band** (maintainer, 2026-11-09, reversing the band half of
  #2773): a logo brings its own colours beside the channel block, its detail turns to fuss at band size,
  it breaks the baseline the row shares, and only some titles have one. Logos go where they have room
  and their own art behind them: the preview card's hero, the cold start's hold and the station ident,
  always sized by area.
- **Nothing scheduled.** The band keeps the channel's name and says "Nothing scheduled", with no Now,
  Next or strip.
- **One identity at a time.** While the band is up it names the channel and nothing else does. The big
  readout (the number in amber mono, the name under it) belongs to a channel change: it is up while
  flipping (when the channel cards have replaced the band), while digits are typed, and for a moment
  after a tune made with the controls hidden. It is never beside the band. A typed number no channel
  has reads "No such channel" on a solid ink plate.
- **Flipping channels.** The band gives way to a row of channel cards. Each card has a picture of its
  own (the programme's fanart, or a flat stand-in) with the number block on it and the words under it;
  the card being aimed at is at full strength and the rest sit back. Every flip tunes at once (§9.4),
  so the card lit is the channel now playing, and it reads "Watching now". The cards come up with the
  first flip and go 1.2 s after the last; the readout names the channel meanwhile, and the utilities
  and Leave step away. On a television the keys step away as well, since the remote is what flips, and
  the cards have the whole width. Five cards on desktop and television, three on a phone.
- **Station ID.** After a settled tune with the controls hidden, the band is replaced by the ident card
  on the programme's backdrop, heavily dimmed, and clears after five seconds.
- **The film strip of The Cross (target, not shipped yet; #4730).** The band's strip above ships
  unchanged. The new parts, `FilmStrip` and `ProgrammeFacts` in `@loomarr/ui`, are built beside it and
  no screen draws them yet. The strip is one part in two places: under the picture in a desktop window,
  and as the tuned channel's row in the Guide on every device. There is no strip over the picture and
  none opened by tapping a row on a phone.
  - **Two sizing rules.** A Guide row is true to the shared clock: a block is as wide as its share of
    the window, and a focused or pointed block's ring and hit area are at least 44 px across without
    changing that width. The strip under the picture is not a clock: a block's width follows its length
    between a minimum and a maximum (150 and 330 px), so each has room for its still and two lines, and
    the strip runs off its trailing edge with a fade.
  - **One Tab stop.** Left and Right move between blocks, Home and End go to the first and last, and
    focus stops at the ends. Breaks are not stops.
  - **What is on now** carries its artwork with the aired part dimmed and a playhead, white over
    artwork. Behind live,
    the live mark stands at now and the playhead where the viewer is.
  - **A run of one series** is one block that names the series and how many episodes. Adjacent
    airings of one series are a run, with or without a break between them; one episode split by a
    break counts once. The count is derived in the client from those airings, so a run that touches the
    first or last programme supplied may go on and shows its title with no count.
  - **A later programme** shows its start time. **A programme that has ended** is dimmed and carries
    no time. **A break** is a thin tick, never a block, including a break inside a run.
  - **With artwork** the time and name sit under each still (or inside it, on ink, where the strip is a
    Guide row). **A library with no artwork** draws flat tones with the words inside each block.
  - **Rings.** A pointer over a block draws a plain ring; the amber ring is for keyboard and remote
    focus alone. Every block is reachable by keyboard and is named with its title and time.
  - **A later programme's facts**, pointed at or focused, are type: title, episode, rating, genres, a
    synopsis of a few lines, and `Starts` or `Until` with the time. Over the picture they stand on a
    solid ink plate; on an upright phone they show under the Guide.
  - **A message** shows when it is raised, as a short line on an ink plate: OK on a later programme on a
    television says when it starts.
- **The lower third of The Cross (target, not shipped yet; #4728).** The band and the station ident
  above ship unchanged. The new parts, `LowerThird` and `FirstRunHint` in `@loomarr/ui`, are built
  beside them and no screen draws them yet. The lower third takes its data as props and fetches
  nothing.
  - **Type, with no box.** The channel's number as a numeral, the title (two lines at most; one on an
    upright phone), a meta line (a decorative red live dot, the channel, the episode, the rating and
    `n min left`), and a **Next** line with the start time. The rating reads here, with the
    programme's facts; an upright phone's line is short and leaves it to those facts.
  - **Only the watched channel's numeral takes its decade tint** (§2.1). A decade with no tint takes
    the neutral one.
  - **Sizes**, numeral and title: 64 and 34 px full screen, 56 and 28 px in a window, 52 and 30 px on
    a television, 44 and 22 px on an upright phone (§2.2's lower third roles). A phone on its side
    takes 40 and 22 px, the landscape column of `design/watch/mock.html`.
  - **Tuning in** names the channel as the title over `Tuning in… Starting the channel`, in the place
    the lower third stays.
  - **In a break:** the programme that comes back, and `Back in n min` in the break's cyan.
  - **Paused** says `Paused` in the meta line. **Behind live** says `n s behind live`, or
    `n min behind` from a minute on; everywhere but a television **Go live** leads the line as a
    control, so it is never the part cut off.
  - **Nothing scheduled:** the channel's name over `Nothing scheduled`, with no Next.
  - **Typing a number:** the digits replace the numeral, amber and underlined, over the channel they
    name and `press Enter, or wait`, or `No such channel`.
  - **An upright phone** has Pause and More at its trailing edge, under the thumb.
  - **Over the picture** (full screen, a television, a phone on its side) it is dark in both themes
    and stands on a left scrim as wide as what stands on it. Beside the picture (a window, an upright
    phone) it follows the theme. The scrim is a gradient on every platform (the design system's
    `Scrim`): CSS on the web, SVG on a phone or television, never a solid box.
  - **One spoken summary**: channel number and name, what is on and how long is left. The numeral is
    not read on its own, and nothing around the summary is labelled, so the channel is read once.
  - **Minutes are never 0**: part of a minute counts as one. Seconds behind live count only what has
    fully passed.
  - **When Go live leaves from under the focus**, focus goes to Pause where the lower third has one,
    and otherwise to the head of the quiet row.
  - **The first-run hint** is its own part, one line per device, and the screen decides when it goes.
    Window: `Click a channel to change it, or press Up and Down`. Full screen: `Up and Down change
    channel. Channels shows them all. Guide shows later today`. Television: `Up Down change channel ·
    OK pause · Left Right controls · Back Home`. Upright phone: `Tap a channel to change it`. A phone
    on its side has none.

### 9.3 The control cluster and Leave

- **Keys**, in one row beside the band (centred below it on an upright phone): **Last channel** (a
  swap glyph over the channel number, then a hairline; only when there is a channel to return to),
  **Channel down**, **Play / Pause**, **Channel up**, **Volume** (desktop only), **More**. Keys are
  solid `surface.elevated` squares with a hairline and 12 px corners: 56 px on desktop, 48 px on a
  phone. Play is the one filled key and it is **white** (80 px wide on desktop, 64 px on a phone), with
  the ink glyph. A key whose menu is open is a tone lighter (`surface.focus`, a `textSecondary` edge)
  and says it is expanded. **Legends** show under a key only while it is pointed at or focused.
- **Utilities**: a smaller row of icon-only keys (40 px on desktop, 44 px on a phone, 10 px corners)
  directly over the main keys, sharing their right edge. Desktop: **Subtitles, Audio, Fullscreen**. An
  iPhone has no fullscreen to toggle (you turn the phone): **Subtitles, Audio, AirPlay, Picture in
  picture**. The picture's top right corner holds only the watermark: utilities float there no more
  (maintainer, 2026-11-09: a row under the watermark "looks strange just hovering there, not grounded
  to anything").
- **Leave** is a back arrow in the **top left corner** of the screen, the utilities' size and style
  ("I'm used to clicking the top left of the screen to exit watch"). The rating badge sits beside it.
  A television has no such key: Back leaves.
- **Upright phone.** Nothing covers the picture. The utilities and Leave are a toolbar under the
  Dynamic Island, in the black above the picture: the back arrow and rating on the left, the utilities
  on the right. The band and keys are in the black below the picture, always shown.
- **Casting (iPhone).** While the picture plays on an AirPlay video receiver, the AirPlay key's glyph
  takes the signal amber, as an active tool's does, and a **casting card** fills the picture area: the
  centred 16:9 strip on an upright phone, the whole screen on its side with its content lifted clear of
  the band. The card sits on the chrome's canvas surface, which covers the black video layer, and
  reads at full strength (no scrim over it). In a centred column it holds the AirPlay glyph (28 px,
  `textSecondary`), **Playing on** the receiver (**your TV** until the player can read its name),
  *Your phone is the remote*, and a 44 px **Disconnect** button drawn like the unmute pill. Disconnect
  opens the system's route list with the phone in it: like the AirPlay key it only draws its face, and
  Apple's route picker lies clear over it and takes the tap, because iOS gives an app no call to leave
  an AirPlay route; choosing "iPhone" there brings the picture back. The reason: the picture is on
  the TV, so the phone's picture area says where it went and gives the way back. The band, the channel keys, Pause and More keep working,
  so the phone stays the TV's remote, and the watermark's clearance is unchanged. Android and the web
  never show it. (Maintainer, 2026-11-14, #4131.)
- **Television.** Four keys only, **Last channel, Subtitles, Audio, More** (56 px), with no utilities
  row: Channel up and down, Play/Pause, Volume and Back are the remote's own buttons, and there is no
  fullscreen. With six keys the band was squeezed until the title read "F.". While flipping channels
  the keys go and the channel cards take the whole row.
- **Shortcuts** (when focus is not in a control that owns them): arrow up / down tune, digits tune
  direct, `L` last channel, `C` subtitles, `A` audio, `I` Playback details, `M` mute, `F`
  fullscreen, `Esc` closes the top layer and then leaves. Tooltips name them.
- **The Cross's shortcuts (target, not shipped yet; #4731)**, on a desktop, when focus is not in a
  control or field that owns the key. The shipped shortcuts above stay until the route moves.

  | Key | Does |
  | --- | --- |
  | Up, Down | Tune the previous or next channel of the group in play; in the open list, move its cursor |
  | Digits | Tune direct: Enter commits, or 1.6 seconds after the last digit; Esc cancels |
  | Space | Pause and resume |
  | `/` | Open the list with find |
  | `G` | The Guide |
  | `L` | Last channel, when it can still be played; otherwise a message says why |
  | `C`, `A` | Subtitles, Audio |
  | `M` | Mute and unmute |
  | `F` | Full screen on and off, from anywhere: in a menu and with the list open too |
  | `End` | **Go live** when behind live (decided 2026-11-28: the live edge is the end of what has aired). Go live's tooltip names it |
  | `?` | The shortcuts sheet |
  | `Esc` | Close the top layer, one step at a time; on the bare picture, leave full screen |

  Inside the quiet row, Home and End stay the toolbar's own (§9.3).
- **Auto-hide** after three seconds; the cluster stays while something in it is open.
- **The quiet row of The Cross (target, not shipped yet; #4728).** The keys, utilities and Leave
  above ship unchanged. The new part, `QuietRow` in `@loomarr/ui`, is built beside them and no screen
  draws it yet. It reports presses and opens nothing itself.
  - **One row.** Over the picture it leads with two controls that carry their words, **Channels** and
    **Guide**, then a divider, then icons:

    | Device | Icons, in order |
    | --- | --- |
    | Desktop, full screen | Pause, Subtitles, Audio, Volume, Full screen, More |
    | Television | Pause, Subtitles, Audio, More; **Go live** leads the whole row while behind live and not paused |
    | Phone on its side | Pause, Subtitles, Audio, AirPlay, More |
    | Desktop, in a window | Pause, Subtitles, Audio, Volume, Full screen, More |
    | Upright phone | Subtitles, Audio, AirPlay (Pause and More sit by the lower third) |

    A window and an upright phone draw neither named control: the list is already in view.
  - **Channels** reads `Channels: <group>` when a group other than All is on, and shows as on while
    the list is open. A control whose menu is open shows as on too.
  - **Tooltips** name every icon, with its key on a desktop (Space, C, A, M, F). A television's names
    it with no key.
  - **A toolbar:** one Tab stop, Left and Right move between controls and stop at the ends, Home and
    End go to the first and last. A television's remote reaches every control.
  - **Rings.** Keyboard and remote focus draws the amber ring on exactly one control; a pointer over a
    control draws a plain ring, and none while the keyboard holds a ring elsewhere. A mouse click
    leaves no amber ring: clicking the control that holds one takes it away until the next key press.
    The design system's `useRingFocus` decides the ring; `RingTarget` is the pressable that carries
    it for a face the caller draws, and `RingedPressable` is `RingTarget` with a fixed flat face.
  - **When Go live leaves from under the focus**, as it does once pressed on a television, focus moves
    to Channels.
  - Touch controls are at least 44 px. Over the picture the row is dark in both themes, on a foot
    scrim.

### 9.4 The tune

- The tune only dresses a wait that already exists; it never adds one.
- **Warm flip** (the next channel is already streaming; the default): about 340 ms and quiet. The
  picture alone dips once (the chrome stays at full strength), the seven bars run once along the
  band's top edge and are gone, and the number updates in the channel block. No static, no full-screen
  bars. Rapid flips re-target.
- **Cold start** (the first tune, or a channel that must spin up): the full signature, paced by the real
  wait: the held picture drains, brief static thins as the programme's backdrop comes up under it, the
  seven bars sweep the frame, the number lands very large in ink on the bars; a wait of 1.5 s or more
  folds the bars into a band across the middle with the backdrop dimmed above and below and "Tuning
  in…"; when the picture is ready the bars collapse onto the band's top edge, the number lands in the
  amber block, and the band unfolds. The length comes from playback readiness, never a timer. A wait of
  960 ms or less is the warm flip.
- **Reduced motion** replaces the sweep and flight with a plain crossfade.
- Motion follows §2.4: 200 ms sheets, 120 ms fades, colour-only hover and focus; the tune is the one
  other movement.

**The Cross's tune (target, not shipped).** The rules above describe the shipped players. This is the
tune The Cross builds ([`design/watch/README.md`](../design/watch/README.md) item 9); the shared timing
model (`@loomarr/core/tune`) and the part that draws it (`TuneStatic`, `TuneBars` in `@loomarr/ui`)
exist and no player drives them. The tune is static and the seven bars along the crossing: no
full-screen colour-bar band, no centred readout, no station-ident card, and no sound of its own (the
web's Channel-change sound switch decides that).

- **Changing channel** (the next channel is already streaming): about 150 ms of static, fading away so
  the picture is clear 220 ms after the flip, inside the 340 ms a flip takes. The seven bars run once
  along the crossing in those 340 ms. It adds no waiting time.
- **Tuning in** (the first tune, or a channel that must spin up): the held picture is drained and under
  static for exactly as long as the real wait. The bars wait in grey and lock to colour when the
  picture arrives. "Tuning in…" belongs to the lower third.
- **Fast flipping**: a flip that arrives while the picture is still covered turns the cover into one
  low wash, uncovered once, 220 ms after the last flip, so the pictures between never show.
- **Between channels that are already streaming, never more than three covers in a second, and never
  a late uncover.** Such a flip that lands after the cover has cleared but within 334 ms of the moment
  it went up draws no static: its picture shows bare, because another cover so soon would flash too
  fast, and holding one up would hide a picture that is ready.
- **The ceiling does not apply to a tune-in.** Its cover lasts exactly as long as its wait, however
  soon it follows another cover: without it the previous channel's frozen picture would look like the
  new one.
- **A run of the bars finishes.** A flip that lands while the bars are running does not restart them;
  a flip after they have finished runs them again, whether its picture is covered or bare.
- **A tune-in can end without a picture** (playback failed, the channel went off air): the cover
  clears and the bars do not lock. Only the current flip's picture or failure ends it.
- **The static is dim**: fine grey snow over a darkened picture, never a white flash.
- **Reduced motion**: a plain crossfade of the darkened picture, no static and no running bars. The
  grey and locked bars of a tune-in still show, still.

### 9.5 What the keys open

- **Where it opens.** On desktop and television, Subtitles, Audio, More and Volume open a **menu in the
  control cluster**, over the keys, 280 px wide, beside the key that opened it; the rest of the chrome
  stays where it is and the picture stays whole. On a television the amber focus ring is on a row and
  Back closes the menu. An **upright phone** opens a **sheet from the bottom**, as tall as what it
  holds, so the picture stays visible above it and the toolbar stays. A **landscape phone** opens the
  right-hand sheet, clear of the safe areas. **Channels** is a sheet everywhere. A television's sheets
  have no close key: Back closes them. One thing is open at a time.
- **More** lists only what has no key of its own: Channels, Info, Picture (with its current setting),
  Playback details, and Picture in picture on desktop; Start over and Go live join when behind. A
  phone's More also holds the schedule (the film strip), since its band has none. **Picture** is More's
  second page, with a way back in its heading.
- **Subtitles**: Off, then each language the airing has, a hearing-impaired track as "English, with
  sounds" (described as for the deaf and hard of hearing). **Audio**: the channel's languages with the
  airing one marked; read-only while a channel has one rendition, with the line "The channel's
  language. An admin sets it on the channel's page."; then, on web, the Channel-change sound switch
  (the phone and TV apps have no channel-change sound, so their Audio ends at the line).
  **Picture**: Auto (with what it is playing, `Auto · 1080p`), then each quality. A track is named by
  its language, never by a raw title. The selected row has a check.
- **Volume** (desktop): a level bar in the menu's place; it also shows for a moment when the level
  changes by wheel or key.
- **Playback details** is the one place technical terms are allowed: mono values for resolution,
  video codec (named: `H.264 High 4.1`), audio (`AAC stereo`), HDR, bitrate, buffer ahead, dropped
  frames, behind live, server and session, with **Copy details**. On desktop and television it is a
  panel at the upper left, under the back arrow, clear of the band and keys, and the one thing that
  can stay open while the controls hide; on a television it is two columns wide and has no Copy key.
  On a phone it is a sheet.
- **Info** is the on-air programme's preview card opened in full on desktop and television, with the
  whole synopsis; it does not repeat Next or time left, which the strip and band beside it say. On a
  phone it is a sheet.
- **On the picture.** Subtitles are centred and lifted clear of the band while the controls are up; a
  television's line is short (about 32 characters). The first play in a web session is muted, with a
  **Click (Tap) to unmute** pill at the top centre, clear of both corners, or just under the picture
  on an upright phone.
- **Covers.** Off air, not started, the server unreachable and the stream stopped are covers over the
  picture, with a **white** Retry where there is one.

#### The channel list (The Cross, target, not shipped yet; #4729)

It replaces the shipped Channels sheet once the build lands. One list for every device, for looking:
moving through it never tunes. Choosing a row (OK, Enter, a click or a tap) tunes it and leaves the
list open; choosing the channel you are watching closes it. Back and Esc go one step: out of find,
then off the tabs back to the list, then closed. Nothing closes it on a timer.

- **Rows** are channel number, name, what is on now and the minutes left, or "in a break". At least
  44 px on touch, no text under 12 px, never faded. The wheel scrolls and never changes channel.
- **The watched channel is always listed**, whatever the group, and pinned: its slot (drawn as the
  lower third) stays in view at both ends of the scroll. There is room above the first row and below
  the last so any channel can rest where the caller puts it, and scrolling stops at the list's ends.
  The pinned slot relies on sticky positioning on the web; on native it is moved by the scroll
  position, which is untried. Every group is in number order (Favourites too, whatever order they were starred in) except Recent,
  newest first, and By decade, by decade then number. A watched channel outside Favourites takes its
  place by number; one outside Recent or By decade leads.
- **Words.** An empty group says "Channels you watch collect here." (Recent), "No favourites yet."
  or "No channels have a decade yet.", the last two with "Show all channels".
- **Tabs** are Favourites, All, Recent, By decade; By decade is headed by its decades, each heading
  in its decade's tint and never on the selection fill. Find is at the head of the tabs
  ([`design/web-ui.md`](design/web-ui.md)).
- **Keys.** The cursor starts on the watched channel. Up from the first row reaches the tabs; Left
  and Right move between tabs; OK chooses one and the cursor stays on it, so Left and Right can go on
  stepping; Down returns to the list on the watched channel. In the list, Left and Right change the
  group directly, and Home and End go to the first and last row.
- **Find.** Focus and its ring stay in the query while Up and Down move the cursor over the rows,
  from the moment find opens. The row it rests on takes the selected fill, not a second amber ring,
  as a combobox's highlighted option does. Left, Right, Home and End move the caret. Enter or a click on a result tunes it, closes find and leaves the list
  open with the cursor on the new channel; choosing the watched channel only closes find.
- **Focus** is one amber ring, on the cursor's row, the pinned channel or a tab. A pointer draws a
  plain highlight, which goes when the list scrolls or changes under it, and is not drawn while a
  press there would not count. In a desktop window a pointer resting on a row is "looking" at it, which ends as
  soon as it leaves or the list scrolls. After a click the list re-centres, so a further click or tap
  counts only after the pointer has moved about 14 px or, on touch, after a short gap. Only keyboard
  focus scrolls a row into view.
- **A television rests on whole rows.** At rest the list shows only whole rows: the pinned channel
  rests a whole number of rows below the tabs, and the list's box ends a whole number of rows below
  the pinned channel, so neither the tabs nor the screen's edge cuts a row. A decade heading is the
  height of a row there. Moving away from rest may cut a row at the bottom, as scrolling does.

#### The Guide as a view (The Cross, target, not shipped yet; #4735)

The Guide is a view of the watching screen: every channel's day on one clock, with the picture still
playing, docked in a corner. This part is built beside the shipped Guide and is wired to no route.

- **Layout.** A desktop window shows three hours and a television two, with the header on one line
  beside a small picture so that eight channels fit at 960 by 540. An upright phone is a time view
  too: one channel's day per row, its number and name on the line above, and a later programme's
  facts under the rows.
- **Header.** With the cursor on what is playing, it is the lower third's content for the watched
  channel. Otherwise it says "Looking at <channel>" with the programme's title, time and facts. A
  television says either in its one line, with the group tabs under it: the lower third is too tall
  for eight channels. The docked picture keeps its own caption, "Playing 7 Coast 90s": looking is not playing.
- **Rows.** One per channel in the group's order, number and name leading, on one shared clock. The
  watched channel's row is the film strip in row layout at full height; the others are compact. What
  is on now carries its artwork with the aired part dimmed, a later programme its start time, an
  ended one is dimmed with no time, a break is a thin tick, and a run of one series is one block with
  its episode count (none where the span's edge cuts it). By decade is headed by its decades, each in
  its decade's tone and never on a selection fill. The playhead may cross the words of a programme
  with less than 24 minutes left, and a break tick inside a run may cross the run's words: both are
  thin, and moving the words would leave too little of them.
- **Cursor.** One amber ring, on a programme or a group tab; a pointer draws a plain ring. The Guide
  opens on what is on now on the watched channel. Up and Down keep the time of day and land only on a
  drawn programme that has not ended, taking the next one drawn where a channel is in a break. Left
  and Right move along the row; past either edge the span moves by an hour. Up from the first row
  reaches the group tabs, as in the channel list.
  Amber is only on a control the keys or a remote hold: a cursor a pointer set, or one left behind
  when focus moves to a tab or Earlier, draws the plain ring.
- **A programme that ends.** The cursor never rests on an ended programme. When the one under it
  ends it moves to what is on now on that channel, or the next drawn in a break: the one time it
  moves by itself. An outside tune that takes its row out of the group puts it on the watched
  channel's row.
- **Focus.** When the focused control leaves the screen, focus goes to the cursor's block after a
  key, and to the Guide itself after a pointer, so keys still reach it.
- **The clock.** Hours and half hours are the viewer's: the caller gives the start of the present
  hour, so a zone 30 or 45 minutes off reads whole hours.
- **Choosing.** OK or Enter on what is on now tunes that channel and stays in the Guide, or returns to
  the picture on the watched channel. On a later programme it says "<title> starts at <time>. <OK or
  Enter> on what is on now watches <channel>". A click on a row's channel tunes; a click on a later
  programme shows its facts. Back returns to the picture, from the tabs to the rows first. Only
  keyboard focus scrolls.
- **Other days.** Earlier and Later (and Left and Right past the edge) page by an hour for as long as
  the schedule read holds, never before the present hour. Once the ruler reaches another day it names
  it ("Tomorrow", else the weekday). The last page the schedule holds says "The schedule ends at
  <time>".
- **Loading and empty.** Before the schedule arrives: "Loading channels", "Reading the latest channel
  schedule." A group with no channels keeps its tabs and says the channel list's words ("No
  favourites yet.", "Channels you watch collect here.", "No channels have a decade yet.") with "Show
  all channels". A channel with nothing in the span says "Nothing scheduled" across its row.

### 9.6 Amber discipline, type and the watermark

- **Amber** is the channel block (or its decade colour) and focus rings, nothing else. The play key,
  progress, the film strip's playhead, volume, open keys and active states are white; Retry inside the
  player is white too. Live stays red; a break is the break colour.
- **Type.** Geist in sentence case throughout; "Now" and "Next" are small plain labels, not boxed
  chips. Mono is for channel numbers, clocks and Playback details' values. The channel is named once
  at a time.
- **The channel watermark.** Playout burns each channel's watermark into the video (default top right,
  6 % of the picture tall, 5 % inset, 40 % opacity), so the player cannot move it. The player reads the
  watermark's corner, computes the 16:9 picture's rectangle (letterboxed as the video really is), and
  steps only the chrome in that corner clear of it (#2772, #3397): top right, the readout; top left,
  the back arrow and rating; bottom left, the band; bottom right, the control cluster. Nothing else
  moves. When the box is already clear (an upright phone, where the picture is a strip mid-screen)
  nothing moves.

### 9.7 Per platform

| | Desktop (pointer) | Phone on its side | Phone upright | Television (remote) |
| --- | --- | --- | --- | --- |
| Band | Film strip as its foot; preview card on pointing | One row: title over channel and minutes left | The same one row, below the picture, always shown | Film strip; preview card on focus |
| Keys | Last, Channel down, Play, Channel up, Volume, More (56 px) | The same without Volume (48 px) | The same, centred below the band | Last, Subtitles, Audio, More (56 px) |
| Utilities | Subtitles, Audio, Fullscreen, over the keys | Subtitles, Audio, AirPlay (amber while casting), Picture in picture (iPhone), over the keys | The same, a toolbar above the picture | None: the remote's buttons |
| Leave | Back arrow, top left | Back arrow, top left | Back arrow, toolbar left | Back |
| Opens as | Cluster menu | Right-hand sheet | Bottom sheet | Cluster menu |

- **Phones** respect the safe areas: clear of the Dynamic Island, the home indicator and, on its side,
  both ends of the screen.
- **Television** (Apple TV and Android TV share one layout, drawn at 960 × 540): 5 % clear at every
  edge, no pointer, an amber focus ring that moves with the remote. When the controls come up, focus
  starts on the film strip's on-air block; Left and Right move it along the strip and on to the keys,
  and moving to another block opens its card. OK on a block opens the Guide, as OK on the bare picture
  does; the strip does not seek on a television (Start over is in More). Up/Down and the Channel keys
  tune, as before ([`playback-clients.md`](design/playback-clients.md#android-tv)). A typed number's
  readout names the channel it reaches and counts down to its auto-tune (#1659 N4). The controls
  clear five seconds after the last key. There is no hint line: J draws none.
- **Not drawn yet:** an iPad, an Android phone (until it is, it follows the iPhone layout without
  AirPlay), and what the remote's left and right do while the chrome is hidden.

#### The Cross in a desktop window (target, not shipped yet; #4732)

The table above is the shipped chrome. The Cross's watching screen (§9.1) draws a desktop window as
`layout="window"`: nothing covers the picture, both arms are always up, and nothing rests.

- **The arrangement** is two columns, 28 px from the top, 48 px from the sides and 32 px from the
  foot, 48 px apart. The leading column, 400 px wide, holds the list's header (the back control,
  named, then the Guide control; under them the group tabs and find) and, under it, the channel list
  to the foot. The trailing column holds the picture at the top, the largest 16:9 box that fits,
  standing on a line with the label ("Today on Coast 90s") and the quiet row's icons (§9.3: Pause,
  Subtitles, Audio, Volume, Full screen, More; Go live leads them while behind live, since the
  pinned lower third takes no focus); under the line the film strip of the channel shown (§9.2,
  `strip` layout), and under that its programme's facts. Numeral and title are 56 and 28 px.
- **The crossing** is level with the top of the strip: the watched channel is pinned in the list as
  the lower third there, and the tune's seven bars run along the top of that pinned lower third. The
  static covers the picture alone. The first-run hint sits at the foot of the list's column; a menu
  stands over the quiet row; Playback details stays a panel over the upper left.
- **A pointer looks before it tunes.** A pointer resting on another channel's row (about 140 ms)
  looks at it: the strip shows that channel's day, the facts its programme on now, and the label
  reads "Looking at 9 Movie Matinee · still playing 7 Coast 90s · click to tune". Looking ends the
  moment the pointer leaves the row, the list scrolls, or a tune happens. A click on a row tunes;
  after it the list re-centres, and the pointer must move about 14 px before it looks at or tunes
  anything. Pointing at a programme in the strip shows its facts in place of the one on now.
  Pointing is not focus: a plain highlight or a plain ring, never amber.
- **Keys in a window.** Up and Down on the bare picture flip, as everywhere. With keyboard focus on
  a row, Up and Down walk the rows without tuning and Enter tunes. Left and Right on the bare
  picture take focus into the strip, onto the programme after or before the one on now, and move
  along it from there (the strip is one Tab stop). Esc returns focus to the picture. The wheel
  scrolls the list and never flips.
- **The strip's words.** Under the picture the words always stand under the block, with or without
  artwork, so a break's tick and the playhead never cross them; a Guide row keeps its words inside.
  Scrolled along from its start, the strip's leading edge fades as its trailing edge does, so it
  never cuts words hard; at rest it starts sharp.
  The screen hands the strip every airing the caller has for the channel's day, wider than the strip
  draws, so a series run at either edge keeps its episode count; a run cut where the caller's own
  airings stop shows none.
- **Switching arrangements.** `F`, the Full screen control and a double click on the picture ask
  for full screen; the caller swaps the layout prop. The picture keeps playing, and the watched
  channel, the list's group and its scroll position are kept; any menu closes, and so does looking.
  The screen owns one picture layer, its first, holding the picture slot and the tune's static.
  Every arrangement says where that layer stands (the whole screen, the measured 16:9 box, the top
  of the stack) and draws its chrome around and over it, never a picture of its own, so no change
  of arrangement mounts the player again.
- **A narrow window** (narrower than 900 px, measured on the screen itself, not the browser; before
  the screen is measured the browser's window is the first guess, so a narrow one never draws the
  columns first) stacks
  the same parts as an upright phone does: the picture across the full width at 16:9, the lower
  third with the quiet row's icons on the line under it, then the list's header and the whole list,
  one scrollable list with the watched channel pinned in it as a row marked "watching". There is no
  strip and no facts. 900 px is where the columns stop fitting: the 400 px list, the 48 px gap and
  the 96 px of margins leave the picture 356 px across (200 px high), and any narrower it would be
  smaller than the list beside it. The back control and the Guide are 44 px targets there, a
  finger's, since a phone's browser gets the stack; in the columns they are 36 px. Crossing the
  breakpoint draws the list anew, so find closes with it, as a change of layout closes the list's
  other layers. The phone's own Guide is not drawn here.
