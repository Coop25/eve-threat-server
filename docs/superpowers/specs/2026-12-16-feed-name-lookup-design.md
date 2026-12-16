# Feed Name Lookup: Design

## Intent

The Kills feed and the map popups name a kill's capsuleer, corporation and
alliance only from the server's caches, so new capsuleers show as
"capsuleer #id". The owner wants every name filled in: cached on this server,
looked up on ESI only the first time an ID is seen, without risking ESI's
limits. Victims and attackers both, so the capsuleer cache also serves scans.
Approved 2026-12-16; this reverses the "no new ESI lookups" anti-goal of the
kill feed design.

## What ESI allows (checked 2026-12-16)

- `POST /universe/names/` and `POST /characters/affiliation/` answer with only
  the old error-limit headers (`X-ESI-Error-Limit-Remain`/`-Reset`), not the
  new `X-Ratelimit-*` bucket headers, so successful calls are not counted.
  Errors are: past 100 a window, ESI answers 420 on every route, scans included.
- ESI says the bucket limits are spreading to more routes (429 with
  `Retry-After`, 2 tokens per 2xx, 5 per 4xx).
- `/universe/names/` takes up to 1000 IDs of any category, but one ID it does
  not know fails the whole call with 404 ("Ensure all IDs are valid").

## Goals

- Every live feed kill: the victim's and every attacker's character,
  corporation and alliance IDs are looked up in the caches; the missing ones
  are resolved in one `/universe/names/` call and saved.
- Kills are held at most about 2 seconds to gather a batch; then they are
  named and published as before.
- One bad ID costs a few errors once: a 404 splits the batch and retries the
  halves down to the bad ID, which is skipped for a day.
- When ESI is limiting (error budget low, 420, 429, a bucket nearly empty),
  lookups are skipped and kills go out with cached names; nothing waits.
- Admin health shows the lookups: calls, names saved, bad IDs, skips, last
  error.

## Non-goals

- Naming the year of stored kills (only live kills from now on).
- Looking names up inside page requests (`/api/kills/today` stays cache-only;
  the live lookups fill the cache it reads).

## Approach

- `esi.Client`: handle 420/429 (pause until `Retry-After`, else the error
  window reset, else 60 s), honour `X-Ratelimit-Remaining` when a route sends
  it (pause a minute when nearly empty), and say whether it is paused so
  callers can skip instead of waiting. New `ResolveIDs` returns name and
  category per ID plus the invalid IDs, splitting on 404.
- `esi.FeedNames.Fill(ctx, kms)`: collects IDs, checks `characters` and
  `entities`, resolves the misses, saves characters (with the corporation and
  alliance from the kill, checked at the kill's time, only if not cached:
  never overwriting fresher data) and corp/alliance names.
- `killfeed.Feed` takes an optional filler and a gather window; `Run` gathers,
  fills (5 s timeout, errors logged), then names and publishes.

Rejected: publishing first and re-sending named kills later (rows and popups
would change under the reader, and twice the stream traffic); looking up per
kill with no gathering (more calls for the same names).

## Side effects

- The capsuleer cache grows by the attackers and victims of every kill. The
  affiliation refresh checks a fixed batch per wave, so its ESI traffic is
  unchanged; its "stale" count on Admin will grow. Kills keep active
  capsuleers' affiliations fresh as they arrive.
