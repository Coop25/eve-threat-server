# Kill breakdown: why a capsuleer is (not) a threat

Date: 2026-12-12. Status: approved by the owner ("yes build it after the
progress feature, cut a version").

## Why

A capsuleer with many kills shows LOW and it looks like a bug (example: an
anti-ganker in Jita, 19 kills, all on Tornados/Thrashers and their pods). The
page must say why, per kill, and link to the kills on zKillboard.

Killmails carry no criminal/suspect/war flag. Categories are inferred from the
data already stored, and the wording says so where it is an inference.

## Categories (one per kill, first match wins)

Order matters; the first that applies is the kill's category. "Counts" means
it feeds the threat level under the viewer's settings (same rules as
`internal/threat`, so the window can never disagree with the badge).

| Key | When | Counts | Explanation shown |
|---|---|---|---|
| `filtered` | dropped by the user's filters (window, space, structures, deployables, padding) | no | "Not counted by your settings (…which one…)" |
| `gank` | labelled `ganked` | yes (ganker) | "Gank: CONCORD responded" |
| `gank_hull` | highsec kill flown in a gank ship | yes (ganker) | "Highsec kill in a Catalyst/Talos/Tornado/attack battlecruiser" |
| `fleet` | 50+ attackers | barely (weight) | "Fleet fight (50+ capsuleers): barely counts" |
| `hunting_pve` | PvE victim, solo/small gang | yes (hunter) | "Hunting: killed a <victim group> solo/in a small gang" |
| `hunting_hull` | non-fleet kill in a hunter hull | yes (hunter) | "Hunting: flew a <hull group>" |
| `pod` | stand-alone pod outside highsec (`soloPod`) | yes (hunter) | "Killed a pod on its own: finishes the player" |
| `pod_followup` | pod right after own kill of that ship | no (part of the ship kill) | "Pod of a ship they had just killed: part of that kill" |
| `anti_gank` | highsec, victim flew a gank ship (gank hull type/group, or a Thrasher, type 16242) or was the pod of such a victim within 5 min of their own kill of that ship; other destroyers are not taken for gankers | no | "Shot a ganker: victim flew a gank ship in highsec (criminal, legal to shoot)" |
| `legal_highsec` | highsec, not a gank | no | "Legal highsec kill: the victim was shootable (war target, suspect, criminal, duel or kill right)" |
| `pvp` | anything else (combat ship outside highsec; a PvE ship or a lone pod killed by a gang of 10+ or of unknown size) | no | "PvP against a combat ship: not hunting" / "Killed a Mining Barge in a gang of 10+: too big to count as hunting" |

Recent + nearby (when Nearby > 0) is shown as an extra note on the kill
("2 jumps away, 3h ago: counts as a nearby kill") because it can raise a
capsuleer to CAUTION on its own.

## Server

- `internal/threat`: export a classifier that reuses `keep`, `classify`,
  `markSoloPods`, `gangOf` etc.:
  `ExplainKills(kills []KillFact, ctx Context, s Settings) []KillExplanation`
  with `{Index int; Category string; Counts bool; Note string}` in input order.
  Needs per kill: victim ship type (for gank-ship victims; add
  `VictimShipType int32` to `KillFact`), victim character ID (exists).
- `internal/scan`: `Service.KillBreakdown(ctx, characterID, systemID,
  settings) (Breakdown, error)`: loads the capsuleer's kills in the window
  (same query as cards, single character), builds KillFacts, classifies,
  returns the summary plus up to 200 newest kills:
  `{killmail_id, time, system_id, system_name, security, victim_ship_type,
  victim_ship_name, victim_group_name, attacker_ship_name, attackers,
  category, counts, explanation, note, zkill_url}` and summary
  `{kills, counted, level, hunter, ganker, by_category: [{category, label,
  count, counts}]}`. Ship/system names from the static data snapshot.
- `internal/web`: `GET /api/capsuleers/{id}/breakdown?system={id}` (lookup
  permission; uses the caller's saved settings; `system` optional for the
  nearby note). 400 for a bad id; 404 when the id is unknown to the cache;
  empty list when no kills.

## Page

- Clicking (or Enter/Space on) a row's threat badge opens a modal dialog
  (`role="dialog"`, `aria-modal`, focus trapped, Escape/×/backdrop close,
  focus returns to the badge). The rich tooltip stays on hover.
- Header: name (zKillboard link), corp/alliance, the level badge, and one
  sentence summary, e.g. "19 kills in 90d, none count as a threat: 18 legal
  highsec kills on gank ships and their pods (anti-ganking), 1 rookie ship."
- Category list with counts, counting ones first, "counts"/"doesn't count"
  chips, explanation per category.
- Kill table: time (age), system + security, victim ship, their ship,
  attackers, category chip, counts ✓/–, each row a link to
  `https://zkillboard.com/kill/{id}/` (new tab, noopener). "Showing newest
  200 of N" when capped.
- Loading and error states; works at phone width (table scrolls inside).
- Escape every server string.

## Tests

- threat: one test per category, in the table's order (a fleet gank is
  `gank`), plus `pod_followup`, anti-gank via a victim gank hull and via the
  ganker's pod, and that `counts` matches what `Evaluate` counted (a kill
  marked counting must change hunts/ganks/gank hulls).
- scan: breakdown of a fixture capsuleer; summary counts; cap at 200.
- web: endpoint auth, 400/404, JSON shape.
- page: modal open/close/focus, escaping, summary sentence, links.

## Notes for the builder

- Ship names: the `ship_types` table already stores `name`; expose it on the
  static snapshot (`Snapshot.ShipName(typeID) string`) the same way
  `ShipGroup` is loaded. Group names for the category text can come from
  `internal/threat/explain.go`'s `groupNames` (fall back to the ship's name).
- Kill query: reuse the attacker-kills query the card uses
  (`AttackerKillsSince`) for one character; the breakdown window is the
  viewer's saved settings window.
- Zkill links by ID, new tab: `https://zkillboard.com/kill/{killmail_id}/`.
- UI wording says "capsuleers", never "pilots".
