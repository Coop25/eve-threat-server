# UI redesign: Layout B "Split"

Date: 2026-12-12. Status: draft for approval.
Mockups (clickable, sample data): https://claude.ai/artifact/Uu7QNf9h9XHEt3mQKL61hE
(tabs: Scan (B), Profile, Admin; A and C are the rejected directions).
The mockup sources are the reference for look and behavior; this document says
what to build and where the mockups are not literal.

## Why

The owner's complaints about the current UI (`static/index.html`,
`styles.css`, `app.js`, `profile.*`, `admin.*`):

- It does not use the page: content is capped at 80rem, one card per row.
- The paste box is a fixed bar glued to the bottom and covers 11rem of page.
- After a scan it is hard to read: CAUTION is a solid saturated yellow slab,
  freshly raised rows flash bright yellow with black text.
- Sharing looks broken: the invite link is shown once, right after Share.
  `/api/sessions/current` never returns it, the Share button disappears once
  shared, so after a reload or a page that was already open nobody can get the
  link again. There is no "invite" control.
- "Window and filters" is a clunky disclosure; nobody knows what "Hunter
  kills" means.

Users are EVE players watching this on a second monitor, often a square one
(about 1080 px wide), glancing between the game and the page. They need the
verdict at a glance, then who drives it, then the full local list.

## Goals

- A full-height, full-width app layout on every screen from phone to 1920+.
- Readable severity everywhere: danger red, caution amber, quiet green, unknown
  grey, expressed as edges, tints and outlined badges, never as a solid yellow
  slab; HIGH stays a solid red badge.
- An always-available Invite control with the link and Copy, for anyone in a
  channel, surviving reloads.
- Scoring settings directly in the sidebar, compact, each explained by a small
  "?" tooltip.
- Profile and Admin restyled to match.

## Non-goals

- No change to scoring rules, verdict logic, ingest, auth or permissions.
- No new pages, no scan history, no light theme (the app stays dark-only, as
  today: `color-scheme: dark`).
- No frontend framework or build step: plain HTML, CSS and `// @ts-check` JS
  served from `static/` as now.

## Anti-goals (would make this a failure even if it works)

- The sidebar scrolling in normal use, or the paste box being squeezed.
- Anything off-screen without a hint (table rows below the fold, systems off to
  the side).
- Tooltips or popovers clipped by a column.
- Color as the only carrier of severity (every level also has a word).

## Approaches considered

Three layouts were mocked with the same sample channel:

- **A, Board:** paste box as the first tile, system cards in a 3/2/1 column
  grid. Fills a wide screen, but cards of different heights leave gaps and the
  composer takes a card slot.
- **B, Split (chosen):** fixed sidebar (session, paste, scoring), a live-systems
  column, and a detail area for the selected system with the full capsuleer
  table. One system's detail at a time, but verdict and table get the most
  room and the controls never move.
- **C, Overview:** threat strip plus one combined table for every system, rail
  on the right. Best fleet overview, but a busy channel becomes a long table
  and reasons hide in group header rows.

The owner chose B and refined it over about fifteen rounds; everything below
is the refined B.

## Wording rules

- EVE characters are **capsuleers**, never "pilots", in all UI text.
- Every zKillboard link opens in a new tab (`target="_blank"
  rel="noopener"`) and links by ID: `https://zkillboard.com/{character|corporation|alliance|system}/{id}/`.
  The server already builds the character, corporation and alliance URLs
  (`scan.Row.ZkillURL` and friends); the system link is new and built from
  `card.system_id` client-side.

## Visual system

From the mockup's `:root` tokens (copy them): near-black blue-grey panels,
1 px hairlines, square corners (no rounded cards), cyan accent (`#52c4e2`) for
interactive and "you" things, semantic danger/caution/quiet/unknown colors each
with an edge, tint and text variant. Fonts: Barlow Semi Condensed (UI), Barlow
Condensed (display: system names, verdict word), JetBrains Mono (paste box,
links, IDs). Numbers use tabular figures. Visible focus ring on everything
interactive; `prefers-reduced-motion` turns animation off.

**Fonts are self-hosted** (my call): the woff2 files go into `static/` and
`static/embed.go` gains `*.woff2`, so the app makes no third-party requests and
works on a LAN without internet. All three families are SIL OFL.

## Scan page (`/`)

Three regions in a CSS grid filling the viewport height.

### Sidebar (left, 320 px; 300 px below 1500 px wide)

Does not scroll in normal use. From top:

1. **Brand + nav:** "Local Threat" mark, links Profile, Admin (Admin only with
   `can_manage_users`).
2. **Session block.**
   - Personal: "Just you", "Scans are visible only to you", primary button
     **Share as channel** with one line explaining it.
   - Channel: "{owner}'s channel", "You own this channel · N members" (or
     "Owner: X · N members" for others), member chips, primary button
     **Invite to channel** that reveals the link with **Copy** inline, then
     **Leave** and, for the owner, **End channel** (two-click confirm in the
     page, no `window.confirm`). Live / Reconnecting status in the block
     header.
   - Member chips (owner only; the server only sends names to the owner):
     at most **three rows**. If they don't fit, the last chip on row three is
     **+N more**, with N recomputed so it never wraps to a fourth row.
     Clicking it keeps the box the same three-row height but makes it scroll,
     showing everyone plus a **Show less** chip. Non-owners see only the
     count.
3. **Scan local.** Header with a green "Desktop app" indicator. The textarea
   grows to take all remaining sidebar height (min about 90 px); below it the
   optional System field with autocomplete and the **Scan** button, then the
   hint "Ctrl + Enter to scan" and where the scan goes ("Shared to channel" /
   "Personal").
4. **Scoring** (saved per user, a change rescores every card, as today):
   - Window: segmented 7d / 30d / 90d / 1y, with "?".
   - Space: segmented All / HS / LS / NS / WH, with "?".
   - Also count kills of: toggle chips Structures, Deployables, "Shuttles &
     rookie ships" (the padding setting), with "?".
   - Who counts as a threat: `HUNTER [3] hunting kills ?` and
     `GANKER [1] highsec ganks ?`, number inputs without spinner arrows.
   - Alert: switch "Sound on new danger".
   Tooltip texts are in the mockup (`b.html`, `tip-*` ids).
5. **Footer:** "Signed in as {name} (Discord)" and Sign out.

If the window is too short for all of it (under about 760 px of height), the
sidebar scrolls as a fallback rather than cutting anything off. The scan box
never shrinks below its own content.

### Live systems column (middle, 360 px; 300 px below 1500 px)

- Header "LIVE SYSTEMS {n}", "worst first", and a collapse button.
- One tile per system, worst verdict first (danger, caution, unknown, quiet),
  then newest scan first: colored left edge, system name, security (colored by
  band), space, verdict badge, headline, "Driving …" names, a thin pilot-mix
  bar (high/caution/unknown/low proportions), "by {who} · {age}" and the count.
  The selected tile is outlined. Clicking a tile selects it.
- **Collapsed** (remembered in `localStorage`): the column shrinks to about
  78 px of narrow tiles showing name and verdict badge only.

### Detail area (right, fills the rest)

For the selected system (default: the worst one; keep the selection while it
exists, else fall back to the worst):

1. Header: system name as a link to its zKillboard system page (new tab, an
   external-link icon on hover), security, space, scanned by, age, count,
   window, expires in.
2. Verdict banner: big verdict word in its color, headline, **Driving:** chips
   (tinted in the verdict color, link to each capsuleer), then the reason
   bullets.
3. Count strip: four equal cells HIGH / CAUTION / UNKNOWN / LOW with the mix
   bar as the strip's bottom edge (2x2 on phones).
4. Notes, tight to the strip: coverage warning (amber), "Not found, not safe"
   unresolved names (red outline).
5. "CAPSULEERS {n} in local, worst first" and a **Show low threat (n)** switch
   (on by default).
6. **Capsuleer table** filling the remaining height and scrolling inside itself
   with a sticky header. One line per capsuleer:
   - Capsuleer: name (zKill link) + small `hunter` / `ganker` tags + `▲ Raised`
     tag when it went up on this scan.
   - Corp / Alliance on one line, "Corp [TICKER] · Alliance", ellipsis when too
     long, full text on hover; each part links to zKill.
   - Kills, Ganks (zero dimmed), Last kill (red when recent, "none in window"
     italic), Threat badge.
   - Row accents: red/amber/grey left inset for HIGH/CAUTION/UNKNOWN; a raised
     row gets a red tint that settles (no yellow flash).
   - When rows are below the fold, a subtle bottom fade with "▾ N more below";
     clicking it scrolls most of a page. Gone at the bottom.
7. **Rich tooltips** (one shared fixed-position element, on hover and keyboard
   focus, never clipped) on:
   - Threat badge: level, "threat score {score}/100", what the level means, the
     capsuleer's reasons (server `reasons`).
   - `hunter` / `ganker`: their count against the user's setting and a
     one-line definition.
   - `▲ Raised`: "{name} went from {previous} to {current} on this scan of
     {system}" and their newest kill.

### Narrow layouts

- **≤ 1180 px** (square monitors): sidebar stays left; live systems become
  **one horizontal row** of fixed-width (260 px) tiles above the detail. The
  row scrolls sideways; the mouse wheel scrolls it while it has room to move;
  edge fades appear only on the side that has more. Collapsing turns the tiles
  into compact square chips (edge color, name, security, badge) in the same
  one-line scroller. Clicking a partly hidden chip scrolls it into view.
- **≤ 760 px** (phones): one column, normal page scroll: sidebar, then the
  system row (tiles about 80 vw), then detail; the table scrolls sideways in
  its own box if needed (min width about 560 px).

## Profile page (`/profile`)

As in `profile.html` mockup: top bar with tabs Scan · Profile · Admin, user and
Sign out. Two columns on wide screens (one under 900 px):

- Left: **Account** (avatar initial, name, "Signed in with Discord",
  permission chips, Sign out); **Desktop app endpoint** (read-only URL + Copy,
  three short setup steps).
- Right: **Desktop tokens**: create form, the one-time secret panel ("Copy your
  new token now. You won't see this again." + Copy + Done), table Name /
  Created / Last used / Revoke (Revoke confirms in the page).
- The current "Filter defaults" section is **removed** (decided): scoring
  lives in the scan sidebar. A short note with a link to the scan page
  replaces it.

## Admin page (`/admin`)

As in `admin.html` mockup:

- **Data health first:** an overall summary bar (worst state, one-line
  headline, refresh time), an alert line per problem, then status tiles: Live
  feed, Backfill (progress bar), Coverage gaps, Label match, Enrichment queue,
  each with a colored edge and a status chip. Data from `GET /api/admin/health`
  as today, refreshed every 30 s as today. Thresholds for warning states are
  the ones `admin.js` already uses; keep them.
- **Users** table (wide): user with avatar, name, Discord ID, super-admin and
  "you" badges; Look up and Manage users switches (super-admins show "Managed
  in the server configuration"); Last active; token chips with revoke; Remove.
- Side column: **Add a user** (Discord ID with help text, the two
  permissions as switches) and **Open channels** (owner, members, started, End).
- All confirmations happen in the page, not `window.confirm`.

## Server changes

1. **Invite link survives reloads.** `GET /api/sessions/current` adds
   `share_url` when the session is a shared channel, built exactly like
   `handleShare` does. Sent to **every member**, not only the owner (my call:
   any member may invite; the link only admits users who already have lookup
   access). Tests in `handlers_sessions` cover owner, member and personal.
2. **Card expiry time.** The detail header shows "expires in", but `CardTTL`
   lives only on the server. Card events gain `expires_at` (the scan's
   `created_at` + `CardTTL`) so the client can show and tick it (my call;
   alternative was dropping the field).
3. **Hunting kill count.** `threat.PilotScore` gains `hunting_kills` (the
   `hunts` count `pilot.go` already computes) so the hunter tooltip can say
   "{n} hunting kills (you flag at {setting})". Hash/serialization tests
   updated.

No database migration. No config, env or CLI change.

### Per-capsuleer "raised" is computed in the browser (my call)

The server only says a system's verdict went up (`Event.Raised`, which keeps
driving the alert sound). The `▲ Raised` tag is worked out client-side:

- The page keeps, per system, the last level it saw for each `character_id`
  in a map that is **not** cleared when the stream reopens (settings change or
  reconnect), unlike `state.cards`.
- When a card arrives, a capsuleer is *raised* if their level ranks higher
  than the remembered one, using the existing `LEVEL_RANK`
  (low < unknown < caution < high). A rise caused by a re-score after a new
  kill counts too; it is still the current scan's picture.
- The tag and its "from" level stay on that row until a card with a different
  scan (`scan.created_at` changes) arrives for the system; the red row tint
  fades after a few seconds as specified above.
- Capsuleers first seen in a card are never raised. After a full page reload
  nothing is raised until the next change (acceptable).

This avoids hub changes and survives stream reopens, which a server-side
per-page diff would not.

### "Desktop app" indicator (my call)

The Scan local header shows the desktop app's state from data that already
exists: green "Desktop app" when one of the user's tokens was used in the last
10 minutes (`GET /api/tokens`, `last_used_at`, re-checked every minute),
otherwise a grey "No desktop app" linking to Profile. Not a live connection
status.

## Behavior kept from today

SSE stream and reconnect logic, settle window before alerts, alert beep, tab
title from the worst verdict, age ticking, system autocomplete, Ctrl+Enter,
scan submit, leave/end/share flows, `api()` and 401/403 handling in
`common.js`. The pure render helpers move into the new structure but keep
being pure and tested by `scripts/app.test.cjs`.

## Testing

- `node --test scripts/*.test.cjs`: update and extend for the new pure
  functions (tile ordering, member chip overflow count, tooltip text
  builders, zKill system URL, "more below" count, raised detection across
  re-scores, new scans and stream reopens).
- `go test ./...` for the three server changes.
- Manual check in a browser at 1920, 1280, 1078 (square) and 400 px wide,
  and at about 760 px tall: no horizontal page scroll, sidebar not scrolling
  at normal heights, tooltips never clipped, chips scroll with the wheel.

## Left to the builder

- File split of `app.js` (e.g. keep `app.js` for wiring, add a module for
  rendering) as long as every file starts with `// @ts-check` and pure
  functions stay testable through `scripts/app-source.cjs`.
- Exact pixel values where the mockup and this document disagree: follow the
  mockup.
- Mockup-only controls are not built: the ribbon, "Preview 14 members",
  "Preview personal session", sample data.

## Release

Nothing breaks for whoever runs it and the project is pre-1.0, so per the
versioning rules this is a PATCH bump: v0.1.4 to **v0.1.5** when released.
