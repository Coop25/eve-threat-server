# Phone layout: intel first

Date: 2026-12-20. Status: approved in conversation.

## Intent

On a phone the site is for a quick "is it safe?" check while the PC sends the
scans. The 2026-12-18 phone layout stacked the desktop blocks, so controls came
first and the intel last. This puts the intel first and folds the controls away.

## Goals (phone width only, ≤760px)

- **Scan:** the channel is one line (name, members, live state); a tap shows
  members, invite, leave and end. "+ Scan" opens the paste box. With no live
  systems the paste box starts open.
- **Capsuleers:** each is a card with its threat badge always visible and no
  sideways scrolling. Low threats start hidden behind "Show 41 low".
- **Map:** one row: search, Live/History, "Filters". The rest opens from Filters.
- **Kills:** a compact stats line, then the feed. Charts start folded.
- **Breakdown:** covers the whole screen including the tab bar; losses are cards.

## Non-goals and anti-goals

- Profile, Admin, APIs, scoring and data do not change.
- iPad and desktop must look and behave exactly as before. Kiosk mode too.
- A fold must never hide a problem: the live/offline state stays visible.

## Approaches

1. **Rework the existing pages at phone width** (picked): one codebase.
2. Separate mobile pages: two sets of renderers that drift apart.
3. Spacing tweaks only: does not fix the order or the sideways table.

## Left to the builder

Exact sizes and wording, within the existing visual language. Tests in the
`scripts/*.test.cjs` style; layouts checked by screenshot in the preview server.
