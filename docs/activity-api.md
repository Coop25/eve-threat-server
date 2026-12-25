# Kill activity API

Ask an eve-threat-server for the kills of the last 7 days in up to 200 EVE
Online solar systems, wormholes included. It is one read-only HTTP call with a
token, made for tools such as wormhole chain mappers.

- **Address:** `https://<server>/api/v1/systems/activity`. The server's Profile
  page shows the full address. Use it exactly as shown and append nothing.
- **This page, raw, for tools:**
  `https://raw.githubusercontent.com/Coop25/eve-threat-server/master/docs/activity-api.md`

This page is all you need. `threat.example.com` and `$ETS_ACTIVITY_TOKEN` below
are placeholders.

## Rules you must follow

People decide where to fly from this data. A wrong "quiet" can get someone
killed.

1. **Never report "quiet" unless all of these hold:** `coverage.complete` and
   `coverage.live` are `true`, the system's `known` is `true`, the answer is
   [fresh](#what-fresh-means), and it has no kills for the system. When it has
   no kills and any of the others fails, the system is **unknown**.
2. **Never hide kills you know of.** When a fresh answer has kills for a known
   system, show them, even if `complete` or `live` is `false`. Say "at least N"
   then: some may be missing.
3. **Never say nothing is happening now.** At most, say "no recent kills
   reported", under the conditions [below](#which-claim-needs-what). A kill can
   reach this server late, or never be published.
4. **No answer means unknown, not safe.** That covers every error status, a
   timeout, and an answer you cannot read or that is not
   [a full answer to your request](#check-every-answer).
5. **Show unknown as unknown.** Do not draw it as zero, as green or as an empty
   space.
6. **Never call a system safe.** This data only counts published kills. It does
   not see who is there.
7. **Keep the token on a server.** Never put it in a browser, a desktop app you
   hand out, a log or a repository.
8. **Follow `Retry-After`.** Send nothing until that many seconds have passed, or
   a day if it asks for more.
9. **Ignore fields you do not know.** New ones may be added.

### What "fresh" means

An answer is fresh for **2 minutes from the moment you sent the request**,
measured on your own clock. After that it is stale, and every system in it is
unknown until you have a new answer. Do not compare `generated_at` with your
clock: the two clocks can differ.

If you pass results on to browsers or a voice bot, they must go stale there too:
send the seconds that are left with each one.

### Check every answer

Many JSON libraries turn a missing field into `false`, `0` or an empty list, and
a cut or wrong answer then looks like "quiet". Treat the **whole answer** as no
answer, so every system in it as unknown, unless:

- `generated_at`, `coverage.complete`, `coverage.live` and `coverage.caught_up_at`
  are there, and `window_hours` is `168`. `caught_up_at` may be `null`, but not
  while `live` is `true`;
- each system has every field in the table under
  [Each entry of `systems`](#each-entry-of-systems): all three windows with `ships`
  and `pods`, all seven categories, all four gang sizes, 24 hours, both lists, and
  `last_kill_at`. Only `last_kill_at` may be `null`, and it may not be missing;
- the systems are exactly the ones you asked for: none missing, none twice, and
  none you did not ask for. A second, empty entry could otherwise replace one
  with kills.

### Which claim needs what

"Complete", "live", "known" and "fresh" below are the conditions above.

| You want to say | Needed |
|---|---|
| No kills reported in the last 7 days ("quiet") | complete, live, known, fresh, and no kills: `last_kill_at` is `null`, every number in `kills` and `categories` is 0, and `recent_kills` is empty |
| No kills reported in the last hour | complete, live, known, fresh, and `last_kill_at` is `null` or more than 1 hour before `generated_at` |
| Nothing is happening now | never. Say "no recent kills reported", which needs complete, live, known, fresh, and `last_kill_at` `null` or more than 15 minutes before `generated_at` |
| N kills in the last 7 days ("active") | complete, live, known, fresh, and at least one kill |
| At least N kills in the last 7 days ("active, at least N") | known, fresh, and at least one kill, but not complete or not live |
| Anything else | say "unknown" |

Why 15 minutes: the newest 7 are a blind spot. `live` lets the server be 5
minutes behind the feed, and an answer is used for 2 more. A last kill only a
little older than that can be part of a fight that is still going on.

`complete` is never `true` while `live` is `false`. Check both anyway.

For the last hour and for recent kills, use `last_kill_at`, not `kills`: `kills`
leaves out destroyed structures.

## Get a token

The token belongs to a person with an account on the server.

1. The server's owner, or an admin who can manage users, switches on **Kill
   activity** for that person on the **Admin** page.
2. That person opens **Profile**. Under **Tokens**, they enter a name, **untick
   Send scans**, **tick Read kill activity**, and create the token.
3. They copy the token, which is shown once, and the **Kill activity endpoint**
   address.

One token serves a whole group: your server holds it, and everyone who uses your
tool sees the data. Revoking the token cuts them all off at once. So does
switching the permission off or removing the person's account.

Treat the token as opaque text. Do not check its prefix or length.

## Request

```http
POST /api/v1/systems/activity
Authorization: Bearer <token>
Content-Type: application/json

{"systems": [31000123, 31000124], "window_hours": 168}
```

| Field | Type | Required | Meaning |
|---|---|---|---|
| `systems` | array of integers | yes | 1 to 200 EVE solar system IDs, each from 1 to 2147483647. Repeats count toward the 200. Names are not accepted. |
| `window_hours` | integer | no | Only `168` (7 days) is accepted. Leave it out or send `168`. `null` counts as left out. |

- The body is one JSON object of at most 8 KiB (8,192 bytes). Nothing but white
  space may follow it, and any other field is refused.
- Call from a server. The API has no cross-origin access for browsers.

## Response

`200` with JSON. This example has one system with kills and one without:

<!-- example-response -->
```json
{
  "generated_at": "2026-12-23T20:00:00Z",
  "window_hours": 168,
  "coverage": {
    "complete": true,
    "live": true,
    "caught_up_at": "2026-12-23T19:58:30Z"
  },
  "systems": [
    {
      "system_id": 31000123,
      "known": true,
      "kills": {
        "last_1h": {"ships": 1, "pods": 1},
        "last_24h": {"ships": 2, "pods": 1},
        "last_7d": {"ships": 3, "pods": 1}
      },
      "categories": {
        "hunter": 1,
        "pve_victim": 1,
        "fleet": 0,
        "gank": 0,
        "structure": 0,
        "other": 1,
        "unclassified": 0
      },
      "gang_sizes": {"solo": 1, "small": 2, "medium": 0, "large": 0},
      "last_kill_at": "2026-12-23T19:31:50Z",
      "kills_by_hour": [0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0],
      "top_attacker_ships": [
        {"kind": "ship_group", "id": 834, "name": "Stealth Bomber", "count": 2},
        {"kind": "ship_group", "id": 358, "name": "Heavy Assault Cruiser", "count": 1}
      ],
      "recent_kills": [
        {
          "killmail_id": 100000003,
          "at": "2026-12-23T19:31:12Z",
          "victim_ship_type_id": 11192,
          "victim_ship_name": "Buzzard",
          "attacker_count": 2,
          "attacker_corp_id": 98000001,
          "attacker_alliance_id": 0,
          "category": "hunter"
        },
        {
          "killmail_id": 100000002,
          "at": "2026-12-23T08:05:40Z",
          "victim_ship_type_id": 17480,
          "victim_ship_name": "Procurer",
          "attacker_count": 1,
          "attacker_corp_id": 98000001,
          "attacker_alliance_id": 0,
          "category": "pve_victim"
        },
        {
          "killmail_id": 100000001,
          "at": "2026-12-19T19:44:03Z",
          "victim_ship_type_id": 587,
          "victim_ship_name": "Rifter",
          "attacker_count": 5,
          "attacker_corp_id": 98000002,
          "attacker_alliance_id": 99000001,
          "category": "other"
        }
      ]
    },
    {
      "system_id": 31000124,
      "known": true,
      "kills": {
        "last_1h": {"ships": 0, "pods": 0},
        "last_24h": {"ships": 0, "pods": 0},
        "last_7d": {"ships": 0, "pods": 0}
      },
      "categories": {
        "hunter": 0,
        "pve_victim": 0,
        "fleet": 0,
        "gank": 0,
        "structure": 0,
        "other": 0,
        "unclassified": 0
      },
      "gang_sizes": {"solo": 0, "small": 0, "medium": 0, "large": 0},
      "last_kill_at": null,
      "kills_by_hour": [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0],
      "top_attacker_ships": [],
      "recent_kills": []
    }
  ]
}
```
<!-- /example-response -->

Every field is always present. Only `caught_up_at` and `last_kill_at` can be
`null`. Lists can be empty (`[]`) but are never `null`. Times are UTC, RFC 3339,
in whole seconds.

### Top level

| Field | Type | Null or empty | Meaning |
|---|---|---|---|
| `generated_at` | time | no | When the server read the data. All windows end here. |
| `window_hours` | integer | no | Always `168`. |
| `coverage` | object | no | Whether kills may be missing. It applies to every system in the answer. |
| `systems` | array | no | One entry for each system you asked for, in your order, including those without kills. A repeated ID is listed once, where it came first. |

### `coverage`

| Field | Type | Null or empty | Meaning |
|---|---|---|---|
| `complete` | boolean | no | `false` when kills from any part of the 7 days may be missing, or when `live` is `false`. |
| `live` | boolean | no | `true` when the server had read everything in the live kill feed at some moment in the last 5 minutes, and the feed is not switched off or blocked. If the feed ever skips a kill file, `live` can stay `true` for a while, usually under an hour, before the server notices. |
| `caught_up_at` | time | `null` before the first time | That moment. Kills after it may not be here yet. It can be set while `live` is `false`. |

Coverage is about kills that zKillboard published. A kill nobody published is
never counted, whatever `coverage` says.

### Each entry of `systems`

Three kinds of kill are never counted: kills by NPCs alone, kills labelled
`padding` (mostly shuttles and corvettes), and destroyed deployables. A "quiet"
system can have had those.

| Field | Type | Null or empty | Meaning |
|---|---|---|---|
| `system_id` | integer | no | The ID you asked for. |
| `known` | boolean | no | `false` when the server does not know this system ID. Its zeros mean nothing: treat it as unknown. |
| `kills.last_1h`, `kills.last_24h`, `kills.last_7d` | object | no | Kills in that time before `generated_at`. Each window includes the shorter ones. |
| `….ships` | integer | no | Ships destroyed, pods left out. Structures of every kind are left out too: they are only in `categories`. Something whose type the server does not know yet counts here. |
| `….pods` | integer | no | Pods (capsules) destroyed. |
| `categories` | object of integers | no | The 7 days' kills by [category](#categories), pods left out. The seven add up to ships plus structures. |
| `gang_sizes` | object of integers | no | The same kills by how many capsuleers attacked: `solo` 1, `small` 2 to 5, `medium` 6 to 15, `large` 16 or more. NPCs are not counted. A kill with no capsuleer recorded is in none of them. |
| `last_kill_at` | time | `null` when there were none in the 7 days | The newest kill, pods and structures included. |
| `kills_by_hour` | array of 24 integers | never empty | The 7 days' kills by UTC hour of the day: index 0 is 00:00 to 00:59. Pods left out. It is a daily pattern, not the last 24 hours. |
| `top_attacker_ships` | array, at most 5 | can be `[]` | Ship groups flown by attacking capsuleers, most kills first, then by name. |
| `recent_kills` | array, at most 5 | can be `[]` | The newest kills, newest first. Pods left out. |

`last_kill_at` and `at` can be up to about a minute **after** `generated_at`,
when a kill's clock is slightly ahead. Treat a negative age as 0.

### Each entry of `top_attacker_ships`

| Field | Type | Null or empty | Meaning |
|---|---|---|---|
| `kind` | string | no | Always `"ship_group"`. |
| `id` | integer | no | EVE ship group ID. |
| `name` | string | no | The group's name, in English. |
| `count` | integer | no | How many kills had at least one capsuleer flying one. It counts kills, not attackers, so one kill can count in several groups. |

Pod kills are left out here. So are attackers in pods, in structures, in anything
else that is not a ship, and in types the server does not know.

### Each entry of `recent_kills`

| Field | Type | Null or empty | Meaning |
|---|---|---|---|
| `killmail_id` | integer (64-bit) | no | EVE killmail ID. The kill's page is `https://zkillboard.com/kill/<killmail_id>/`. |
| `at` | time | no | When it happened. |
| `victim_ship_type_id` | integer | no | EVE type ID of what was destroyed. |
| `victim_ship_name` | string | `""` when the server does not know the type | Its name, in English. |
| `attacker_count` | integer | no | All attackers on the killmail, NPCs included. |
| `attacker_corp_id` | integer (64-bit) | `0` when an NPC had the final blow | Corporation of the capsuleer with the final blow. |
| `attacker_alliance_id` | integer (64-bit) | `0` when an NPC had it, or there is no alliance | Alliance of the same capsuleer. |
| `category` | string | no | One of the categories below. |

### Categories

Each kill gets one category: the **first** row that fits.

| Order | Category | When |
|---|---|---|
| 1 | `unclassified` | The server does not know the victim's ship type yet. It counts as a ship. |
| 2 | `structure` | The victim is a structure: a citadel or other Upwell structure, a customs office, part of a starbase (POS), or a sovereignty structure. |
| 3 | `gank` | The kill is labelled a suicide gank (`ganked`, as on zKillboard). |
| 4 | `fleet` | 50 or more attackers. |
| 5 | `other` | In highsec, the victim flew a typical gank ship: Catalyst, Thrasher or an Attack Battlecruiser. |
| 6 | `pve_victim` | At most 9 attackers, and the victim flew a Mining Barge, Exhumer, Expedition Frigate, Hauler, Blockade Runner, Deep Space Transport or Freighter. |
| 7 | `hunter` | At least one capsuleer attacked in a Covert Ops, Stealth Bomber, Force Recon Ship, Strategic Cruiser, Interdictor or Heavy Interdiction Cruiser. |
| 8 | `other` | Everything else. |

Attacker counts in this table include NPCs. An old kill can change category when
better data about it arrives. Handle a category you do not know as `other`.

## Statuses

Errors from the API are JSON: `{"error": "<message>"}`. Decide by status, not by
message. After every status but `200`, the systems you asked for are
**unknown**.

| Status | `error` | Meaning | What to do | Retry? |
|---|---|---|---|---|
| `200` | | An answer. | Check `coverage` and `known` before you use it. | |
| `400` | `invalid request body` | Not valid JSON, an unknown field, a value of the wrong type (such as an ID in quotes or with a fraction), something after the object, or a number too big for 64 bits. | Fix the request. | No |
| `401` | `missing or invalid token` | The token is missing, wrong or revoked. | Tell the operator: they need a new token. [Ask every 10 minutes at most](#after-401-or-403). | After a person has acted |
| `403` | `this token cannot read kill activity` | The token was made without that permission. | Tell the operator: they need a new token, with Read kill activity ticked. Ask every 10 minutes at most. | After a person has acted |
| `403` | `this account may not read kill activity` | The owner's permission is off. | Tell the operator. The same token works again if an admin switches it back on. Ask every 10 minutes at most. | After a person has acted |
| `403` | `this account no longer has access` | The token's owner lost access to the server. | Tell the operator. Ask every 10 minutes at most. | After a person has acted |
| `413` | `request body too large` | Over 8 KiB. | Send fewer systems. | No |
| `415` | `content type must be application/json` | Wrong or missing `Content-Type`. | Fix the header. | No |
| `422` | `systems must list 1 to 200 system IDs` | None, or more than 200. | Split the list. | No |
| `422` | `system IDs must be between 1 and 2147483647` | An ID is outside that range. | Drop that ID. | No |
| `422` | `window_hours must be 168` | Another window. | Send `168` or leave it out. | No |
| `429` | `too many requests; slow down` | Over the rate limit. | Wait `Retry-After` seconds. | Yes |
| `500` | `failed to load kill activity` | A server or database error. | Wait 30 seconds. | Yes |
| `503` | `took too long; try again` | The 4-second limit ran out. | Wait `Retry-After` seconds (5). | Yes |
| `503` | `static data has not loaded yet; try again` | The server is new and still loading its system and ship data. | Wait `Retry-After` seconds (5). | Yes |
| `503` | `token check unavailable` | The server could not check the token. It says nothing about the token itself. | Wait `Retry-After` seconds (5). | Yes |

A proxy in front of the server can answer too, with `502`, `504` or `52x`, and
the server itself with `404` or `405`. Those bodies may be HTML or plain text.
`404` or `405` means the address or method is wrong, or the server is too old to
have this API. A plain-text `403` that says `cross-origin request` means the
call came from a browser: make it from your server. A `3xx` is an error: do not
follow it, since that could send the token elsewhere.

### After 401 or 403

Only a person can fix these. Tell the operator once, show every system as
unknown, and ask again **at most once every 10 minutes**, so that the tool
recovers by itself when an admin switches a permission back on. A revoked token
never works again.

## Polling

- **Poll from your own server and share the answer.** Do not let each user's
  browser or app cause its own request.
- **One request at a time for each token owner.** The server runs one read per
  owner, and 2 in total. A second one waits, and gets `503` if its turn does not
  come in time. More tokens on the same account do not help.
- **Keep each system's answer for 60 seconds.** Then ask only for systems whose
  answer is older than that, or that are new to you.
- **Split lists over 200.** Send the parts one after another, not together.
- **Rate limit:** for each token, 5 requests in quick succession, then 1 per
  second. One request per second never hits it.
- **Time limit:** the server gives itself 4 seconds. Give up after 5.
- **When a refresh fails, the systems in it are unknown at once.** Do not keep
  showing "quiet" from the answer before.

## Examples

### curl

```sh
curl -sS -i --max-time 5 "https://threat.example.com/api/v1/systems/activity" \
  -H "Authorization: Bearer $ETS_ACTIVITY_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"systems": [31000123, 31000124], "window_hours": 168}'
```

`-i` shows the status and `Retry-After`. Leave out `-L`, so curl follows no
redirects.

### Go

A complete client. It needs Go 1.21 or later and only the standard library. Save
it as `killactivity/killactivity.go` in your module.

It applies the rules on this page: `Quiet` only when every condition holds,
`Active` or `AtLeast` when there are kills, and `Unknown` for everything else.

```go
// Package killactivity reads kills by solar system from an eve-threat-server.
package killactivity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	windowHours = 168
	maxSystems  = 200 // in one request

	timeout    = 5 * time.Second  // for one request; the server stops at 4
	pace       = time.Second      // from one request to the next
	refreshAge = time.Minute      // a younger answer is not asked for again
	freshFor   = 2 * time.Minute  // an older answer says nothing
	maxWait    = 24 * time.Hour   // however long the server asks to wait
	personWait = 10 * time.Minute // the token, address or request is wrong: a person has to act

	maxAnswer = 4 << 20 // bytes read of an answer
	maxError  = 4 << 10 // bytes read of an error
)

// State is what may be said about a system.
type State int

const (
	Unknown State = iota // never show this as quiet or safe
	Quiet                // no kills reported in the last 7 days
	Active               // kills reported in the last 7 days
	AtLeast              // the same, but more may be missing: say "at least"
)

// Answer is the server's answer.
type Answer struct {
	GeneratedAt time.Time `json:"generated_at"`
	WindowHours int       `json:"window_hours"`
	Coverage    Coverage  `json:"coverage"`
	Systems     []System  `json:"systems"`
}

// Coverage says whether kills may be missing.
type Coverage struct {
	Complete   bool       `json:"complete"`
	Live       bool       `json:"live"`
	CaughtUpAt *time.Time `json:"caught_up_at"`
}

// System is the kills in one system.
type System struct {
	SystemID int32 `json:"system_id"`
	Known    bool  `json:"known"`
	Kills    struct {
		Last1h  Count `json:"last_1h"`
		Last24h Count `json:"last_24h"`
		Last7d  Count `json:"last_7d"`
	} `json:"kills"`
	Categories struct {
		Hunter       int `json:"hunter"`
		PvEVictim    int `json:"pve_victim"`
		Fleet        int `json:"fleet"`
		Gank         int `json:"gank"`
		Structure    int `json:"structure"`
		Other        int `json:"other"`
		Unclassified int `json:"unclassified"`
	} `json:"categories"`
	GangSizes struct {
		Solo   int `json:"solo"`
		Small  int `json:"small"`
		Medium int `json:"medium"`
		Large  int `json:"large"`
	} `json:"gang_sizes"`
	LastKillAt       *time.Time   `json:"last_kill_at"`
	KillsByHour      []int        `json:"kills_by_hour"`
	TopAttackerShips []TopShip    `json:"top_attacker_ships"`
	RecentKills      []RecentKill `json:"recent_kills"`
}

// Count is ships and pods destroyed. Structures are neither.
type Count struct {
	Ships int `json:"ships"`
	Pods  int `json:"pods"`
}

// TopShip is a ship group attackers flew, and on how many kills.
type TopShip struct {
	Kind  string `json:"kind"`
	ID    int32  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// RecentKill is one of a system's newest kills.
type RecentKill struct {
	KillmailID         int64     `json:"killmail_id"`
	At                 time.Time `json:"at"`
	VictimShipTypeID   int32     `json:"victim_ship_type_id"`
	VictimShipName     string    `json:"victim_ship_name"`
	AttackerCount      int       `json:"attacker_count"`
	AttackerCorpID     int64     `json:"attacker_corp_id"`
	AttackerAllianceID int64     `json:"attacker_alliance_id"`
	Category           string    `json:"category"`
}

// Error is any status but 200. On 401 and 403 a person has to act.
//
// Message is whatever answered: a proxy could repeat the request in it, token
// included. So Error leaves it out. Do not log it.
type Error struct {
	Status  int
	Message string // may be empty
}

func (e *Error) Error() string { return fmt.Sprintf("kill activity: status %d", e.Status) }

// These say what went wrong without the cause, which can quote what was
// received. To find the cause, send the request with curl.
var (
	errTimeout  = errors.New("kill activity: no answer in time")
	errNoAnswer = errors.New("kill activity: could not connect, or the answer broke off")
)

func transportError(err error) error {
	var e net.Error
	if errors.As(err, &e) && e.Timeout() {
		return errTimeout
	}
	return errNoAnswer
}

// Entry is what the client holds on one system.
type Entry struct {
	System      System
	Coverage    Coverage
	GeneratedAt time.Time

	asked time.Time // when the request was sent, on this machine's clock
}

// State says what may be said about the system now. Without a fresh answer that
// knows the system it is Unknown, and so is one without kills that is not
// complete and live.
func (e Entry) State() State {
	covered := e.Coverage.Complete && e.Coverage.Live
	switch {
	case e.age() > freshFor || !e.System.Known:
		return Unknown
	case e.System.hasKills() && covered:
		return Active
	case e.System.hasKills():
		return AtLeast
	case covered:
		return Quiet
	default:
		return Unknown
	}
}

// hasKills reports whether anything in the entry speaks of a kill. Structures
// are not in Kills.
func (s System) hasKills() bool {
	var none System
	return s.LastKillAt != nil || s.Kills != none.Kills || s.Categories != none.Categories || s.GangSizes != none.GangSizes ||
		len(s.RecentKills) > 0 || len(s.TopAttackerShips) > 0 ||
		slices.ContainsFunc(s.KillsByHour, func(n int) bool { return n != 0 })
}

// FreshFor is how long the entry can still be used. Send it along with
// anything you pass on. It is not positive once the entry is stale.
func (e Entry) FreshFor() time.Duration { return freshFor - e.age() }

// age goes by both clocks: one can stop while the machine sleeps, the other can
// be set back.
func (e Entry) age() time.Duration {
	now := time.Now()
	return max(now.Sub(e.asked), now.Round(0).Sub(e.asked.Round(0)))
}

// Client asks for kills and remembers the answers. Make one per token and share
// it; it is safe for concurrent use.
type Client struct {
	url, token string
	http       *http.Client

	turn chan struct{} // held by the one Update that may send
	// Only the holder of turn uses these.
	nextSend    time.Time
	pausedUntil time.Time
	pausedBy    error

	mu      sync.Mutex
	entries map[int32]Entry
}

// New takes the full address from the server's Profile page, and a token.
func New(address, token string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, errors.New("kill activity: the address is not a URL")
	}
	host := u.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && local)) {
		return nil, errors.New("kill activity: the address must be a full https URL")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("kill activity: no token")
	}
	return &Client{
		url: address, token: token,
		http: &http.Client{
			Timeout: timeout,
			// A redirect could take the token to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		turn:    make(chan struct{}, 1),
		entries: map[int32]Entry{},
	}, nil
}

// String and GoString keep the token out of logs, %#v included.
func (c *Client) String() string   { return "kill activity client" }
func (c *Client) GoString() string { return c.String() }

// Quiet reports whether no kills were reported in the system in the last 7
// days. False can also mean active or unknown: State tells which.
func (c *Client) Quiet(system int32) bool { return c.State(system) == Quiet }

// State is what may be said about a system now.
func (c *Client) State(system int32) State { return c.Get(system).State() }

// Get returns the system's entry, for showing counts, or an empty one when
// there is no fresh answer. Check its State first: while that is AtLeast, more
// kills may be missing, and while it is Unknown the numbers mean nothing. Do
// not change the entry's slices.
func (c *Client) Get(system int32) Entry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[system]; e.age() <= freshFor {
		return e
	}
	return Entry{}
}

// Update asks for the systems that have no answer younger than a minute. Call
// it about every 15 seconds with every system you need, and again when a new one
// appears. After an error, ctx ending included, the systems it could not refresh
// are Unknown. Calling again is the retry: until the server's Retry-After has
// passed, Update returns an error without sending anything.
func (c *Client) Update(ctx context.Context, systems []int32) error {
	select {
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		c.forget(c.due(systems))
		return ctx.Err()
	}
	due := c.due(systems)
	for len(due) > 0 {
		batch := due[:min(len(due), maxSystems)]
		if err := c.fetch(ctx, batch); err != nil {
			c.forget(due)
			return err
		}
		due = due[len(batch):]
	}
	return nil
}

// due returns the systems to ask for, each once. An ID that is not positive
// would fail the whole request, so it is left out and stays Unknown.
func (c *Client) due(systems []int32) []int32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var due []int32
	seen := map[int32]bool{}
	for _, id := range systems {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		if e, ok := c.entries[id]; !ok || e.age() >= refreshAge {
			due = append(due, id)
		}
	}
	return due
}

func (c *Client) forget(systems []int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range systems {
		delete(c.entries, id)
	}
}

// fetch asks for at most maxSystems systems and stores the answer.
func (c *Client) fetch(ctx context.Context, systems []int32) error {
	if wait := time.Until(c.pausedUntil); wait > 0 {
		return fmt.Errorf("waiting %s: %w", wait.Round(time.Second), c.pausedBy)
	}
	select {
	case <-time.After(time.Until(c.nextSend)):
	case <-ctx.Done():
		return ctx.Err()
	}

	body, err := json.Marshal(map[string]any{"systems": systems, "window_hours": windowHours})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")

	asked := time.Now()
	c.nextSend = asked.Add(pace)
	answer, wait, err := c.send(req, systems)
	if err != nil {
		// A caller giving up is no reason to wait, unless the server had answered.
		var status *Error
		if errors.As(err, &status) || ctx.Err() == nil {
			c.pausedUntil, c.pausedBy = time.Now().Add(wait), err
		}
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.entries, func(_ int32, e Entry) bool { return e.age() > freshFor })
	for _, s := range answer.Systems {
		c.entries[s.SystemID] = Entry{System: s, Coverage: answer.Coverage, GeneratedAt: answer.GeneratedAt, asked: asked}
	}
	return nil
}

// send returns the answer, or an error and how long to wait after it.
func (c *Client) send(req *http.Request, systems []int32) (Answer, time.Duration, error) {
	const wait = 5 * time.Second
	resp, err := c.http.Do(req)
	if err != nil {
		return Answer{}, wait, transportError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var body struct {
			Error string `json:"error"`
		}
		// A proxy's error may not be JSON; the status is enough then.
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxError))
		_ = json.Unmarshal(raw, &body)
		return Answer{}, retryAfter(resp), &Error{Status: resp.StatusCode, Message: body.Error}
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return Answer{}, wait, transportError(err)
	}
	answer, err := readAnswer(raw, systems)
	if err != nil {
		return Answer{}, wait, fmt.Errorf("kill activity: unusable answer: %w", err)
	}
	return answer, 0, nil
}

// readAnswer decodes the answer to a request for the systems. A field left out
// would decode as false, zero or nothing, and could pass for "quiet", so an
// answer that lacks one, or is not about exactly these systems, is refused whole.
func readAnswer(raw []byte, systems []int32) (Answer, error) {
	type counts map[string]json.RawMessage // Answer checks the types; new fields can be anything
	var has struct {
		Coverage struct {
			Complete   *bool           `json:"complete"`
			Live       *bool           `json:"live"`
			CaughtUpAt json.RawMessage `json:"caught_up_at"` // may be null, not missing
		} `json:"coverage"`
		Systems []struct {
			SystemID *int32 `json:"system_id"`
			Known    *bool  `json:"known"`
			Kills    struct {
				Last1h  counts `json:"last_1h"`
				Last24h counts `json:"last_24h"`
				Last7d  counts `json:"last_7d"`
			} `json:"kills"`
			Categories       counts            `json:"categories"`
			GangSizes        counts            `json:"gang_sizes"`
			LastKillAt       json.RawMessage   `json:"last_kill_at"` // null is an answer, nothing is not
			KillsByHour      []*int            `json:"kills_by_hour"`
			TopAttackerShips []json.RawMessage `json:"top_attacker_ships"`
			RecentKills      []json.RawMessage `json:"recent_kills"`
		} `json:"systems"`
	}
	var answer Answer
	if json.Unmarshal(raw, &has) != nil || json.Unmarshal(raw, &answer) != nil {
		return Answer{}, errors.New("not the JSON expected") // the cause can quote the answer
	}
	lacks := func(c counts, keys ...string) bool {
		return slices.ContainsFunc(keys, func(key string) bool { return c[key] == nil || string(c[key]) == "null" })
	}
	if answer.GeneratedAt.IsZero() || answer.WindowHours != windowHours ||
		has.Coverage.Complete == nil || has.Coverage.Live == nil || has.Coverage.CaughtUpAt == nil {
		return Answer{}, errors.New("a field is missing")
	}
	if answer.Coverage.Live && answer.Coverage.CaughtUpAt == nil {
		return Answer{}, errors.New("live, but never caught up")
	}
	asked := map[int32]bool{}
	for _, id := range systems {
		asked[id] = true
	}
	for _, s := range has.Systems {
		if s.SystemID == nil || s.Known == nil || s.LastKillAt == nil || s.TopAttackerShips == nil || s.RecentKills == nil ||
			lacks(s.Kills.Last1h, "ships", "pods") || lacks(s.Kills.Last24h, "ships", "pods") || lacks(s.Kills.Last7d, "ships", "pods") ||
			lacks(s.Categories, "hunter", "pve_victim", "fleet", "gank", "structure", "other", "unclassified") ||
			lacks(s.GangSizes, "solo", "small", "medium", "large") ||
			len(s.KillsByHour) != 24 || slices.Contains(s.KillsByHour, nil) {
			return Answer{}, errors.New("a field is missing")
		}
		if !asked[*s.SystemID] {
			return Answer{}, errors.New("a system is repeated or was not asked for")
		}
		delete(asked, *s.SystemID)
	}
	if len(asked) > 0 {
		return Answer{}, errors.New("a system is missing")
	}
	return answer, nil
}

// retryAfter is how long to wait after an error status: what the server asks,
// up to maxWait. After 401 and 403 it is never less than personWait.
func retryAfter(resp *http.Response) time.Duration {
	wait := askedWait(resp.Header.Get("Retry-After"))
	switch status := resp.StatusCode; {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return max(wait, personWait)
	case wait > 0:
		return wait
	case status == http.StatusTooManyRequests || status >= 500:
		return 30 * time.Second
	default:
		return personWait
	}
}

// askedWait reads a Retry-After header: seconds or a date, at most maxWait. It
// is 0 when there is none to follow.
func askedWait(header string) time.Duration {
	// A number too big to parse comes back as the biggest there is.
	if secs, err := strconv.ParseInt(header, 10, 64); (err == nil || errors.Is(err, strconv.ErrRange)) && secs > 0 {
		return time.Duration(min(secs, int64(maxWait/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil && time.Until(at) > 0 {
		return min(time.Until(at), maxWait)
	}
	return 0
}
```

Using it, with your own `chainSystems`, `alertOperator` and `show`. `show` gets
the time a text may stay up, and must change it to "unknown" by itself when that
has passed. Otherwise a loop that hangs leaves "no kills" on the screen.

```go
client, err := killactivity.New(os.Getenv("ETS_ACTIVITY_URL"), os.Getenv("ETS_ACTIVITY_TOKEN"))
if err != nil {
	log.Fatal(err)
}
for {
	systems := chainSystems()
	if err := client.Update(ctx, systems); err != nil {
		log.Print(err) // never holds anything the other side sent
		var e *killactivity.Error
		if errors.As(err, &e) && (e.Status == 401 || e.Status == 403) {
			alertOperator(e) // comes back every round: tell them once
		}
	}
	for _, id := range systems {
		entry := client.Get(id)
		s, left := entry.System, entry.FreshFor()
		counts := fmt.Sprintf("%d ships, %d pods, %d structures",
			s.Kills.Last7d.Ships, s.Kills.Last7d.Pods, s.Categories.Structure)
		switch entry.State() {
		case killactivity.Quiet:
			show(id, "no kills reported in 7 days", left)
		case killactivity.Active:
			show(id, "in 7 days: "+counts, left)
		case killactivity.AtLeast:
			show(id, "in 7 days, at least: "+counts+" (some may be missing)", left)
		default:
			show(id, "unknown", 0)
		}
	}
	select {
	case <-time.After(15 * time.Second):
	case <-ctx.Done():
		return
	}
}
```

- Call `Update` every 15 seconds. It sends only what is due, so each system is
  asked for about once a minute.
- After `401` or `403` the client sends nothing for 10 minutes, then tries once
  more. A new token needs a new client.
- `State` can change to `Unknown` just because time passed. Ask it each time you
  show or say something. When you must pass a result on, send `entry.FreshFor()`
  with it.

## Changes from the Scanning Buddy proposal

If you wrote code against the proposal "Kill data for Scanning Buddy":

- `coverage` is new, and so is `known` on each system. You must check both.
- `categories` has a new key, `unclassified`.
- `fleet` means 50 or more attackers.
- Systems without kills are listed, with zeros and `last_kill_at: null`.
- There is no `top_attackers` and no `top_victims`. `top_attacker_ships` lists
  ship groups.
- The only window is 168 hours.
- A token needs the Read kill activity permission. Tokens made for the desktop
  app do not have it.

## Checklist for an AI agent doing the integration

1. Read [Rules you must follow](#rules-you-must-follow) and
   [Which claim needs what](#which-claim-needs-what). They outrank anything the
   tool's current design suggests.
2. Find where the tool's **server** keeps its secrets. Add the address and the
   token there as two settings. Do not write a real token into code, tests or
   documentation.
3. If the tool is in Go, copy the client above. Otherwise write one that does
   the same: 5-second timeout, no redirects, capped bodies,
   [every answer checked](#check-every-answer), one request at a time, one second
   between requests, `Retry-After`, 60-second cache, 2-minute freshness.
4. Poll from one place on the server, for all users together.
5. Give the user interface four states: quiet, active, active with "at least",
   and unknown. Make unknown look different from quiet. For an unknown system,
   voice callouts say nothing, or "unknown", never "quiet".
6. Send each state to browsers with the number of seconds it stays fresh, so that
   an open page falls back to unknown when updates stop.
7. On `401` and `403`, tell the operator once and ask again every 10 minutes at
   most.
8. Test against a fake server on `127.0.0.1`, never the real one:

| Case | The fake server sends | Expect |
|---|---|---|
| Complete and quiet | the example above, second system | quiet |
| Complete with kills | the example above, first system | active |
| Incomplete, no kills | `complete: false`, `live: true`, second system | unknown |
| Not live, no kills | `complete: false`, `live: false`, second system | unknown |
| Incomplete, with kills | `complete: false`, `live: true`, first system | active, at least 3 ships and 1 pod |
| Not live, with kills | `complete: false`, `live: false`, first system | active, at least 3 ships and 1 pod |
| Unknown system | `known: false`, `complete: true`, with and without kills | unknown |
| Only a structure destroyed | `last_kill_at` set, `categories.structure: 1`, `kills` all 0 | active |
| Contradiction | the second system, but one category, gang size or hour is 1, or `recent_kills` or `top_attacker_ships` has an entry | not quiet |
| Stale | a quiet answer, then 2 minutes without a new one | unknown |
| Echo | `502` whose `error` repeats the `Authorization` header | unknown, and the token is not in the log |
| `401` | `{"error": "missing or invalid token"}` | unknown, operator told once, nothing sent for 10 minutes |
| `403` | `{"error": "this account may not read kill activity"}` | unknown, operator told once, nothing sent for 10 minutes |
| `403` with a short wait | `403` with `Retry-After: 1` | unknown, nothing sent for 10 minutes |
| `429` | `Retry-After: 1` | unknown, nothing sent for 1 second, then it recovers |
| `503` | `Retry-After: 5` | unknown, nothing sent for 5 seconds, then it recovers |
| Far `Retry-After` | `503` with `99999999999999999999`, or a date years away | unknown, nothing sent for a day |
| Timeout | no answer for 6 seconds | unknown after 5 seconds |
| Broken answer | `200` with HTML or cut-off JSON | unknown |
| New fields | the example with an extra text field in every object | the same as without them |
| Missing field | a quiet answer without one field, each in turn: `generated_at`, `complete`, `live`, `caught_up_at`, and every field of a system, a window's `ships`, one category, one gang size and one hour included | unknown |
| System missing | two asked for, one in the answer | both unknown |
| System twice | the first system, then the same ID again without kills | unknown, not quiet |
| System not asked for | the systems asked for and one more | all unknown |
| Redirect | `302` to another host | unknown, and the other host gets no request |
| Over 200 systems | an answer for each request | 450 systems make 3 requests, never two at once |
| No more updates | a quiet answer, then your update loop hangs | the page shows unknown after 2 minutes |
| Failure after quiet | a quiet answer, then `503` on the refresh | unknown at once |

9. Search the tool's logs and web pages for the token. It must not be there.
