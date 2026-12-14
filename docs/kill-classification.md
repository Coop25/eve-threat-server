# How to classify an EVE Online kill: gank, anti-gank, hunting, PvP

This guide explains how to decide what kind of kill a killmail is, from the
point of view of one capsuleer who was **on the attacker side**. It is the
same method the EVE threat server uses for its kill breakdown, written so a
person or an AI can apply it by hand to any killmail.

The order matters: **ask the questions in the order below and stop at the
first "yes"**. That answer is the kill's category. A kill gets exactly one
category.

---

## 1. What you need for each kill

From the killmail (ESI: `GET https://esi.evetech.net/latest/killmails/{killmail_id}/{hash}/`):

- `killmail_time` (UTC)
- `solar_system_id`, and that system's security status (ESI `/universe/systems/{id}/`)
- the victim: `character_id`, `ship_type_id`, and the ship's group ID (ESI `/universe/types/{type_id}/` gives `group_id`)
- the attackers: how many there are, and for the capsuleer you are judging, their `ship_type_id` and its group ID

From zKillboard (the `zkb.labels` list on a kill):

- `ganked`: zKillboard adds this when CONCORD killed one of the attackers right after the kill
- gang size labels: `solo`, `#:1`, `#:2+`, `#:5+`, `#:10+`, `#:25+`, `#:50+`, `#:100+`, `#:1000+`

For the two pod checks and the anti-gank pod check you also need **the
judged capsuleer's other kills from around the same time** (the 5 minutes
before the pod kill).

---

## 2. Definitions

### Space

Use the system's security status:

| Space | Rule |
|---|---|
| Wormhole | system ID from 31000000 to 31999999 |
| Highsec | security ≥ 0.45 (shows as 0.5 or higher in game) |
| Lowsec | security from 0.05 to below 0.45 (0.1 to 0.4 in game) |
| Nullsec | security below 0.05 |

### Gang size

Use zKillboard's labels first:

1. If the kill has the `solo` label, it is **solo**.
2. Otherwise take the largest `#:` label:
   - `#:1` means **solo**
   - `#:2+` or `#:5+` means a **small gang (2-9)**
   - `#:10+` or `#:25+` means a **gang of 10-49**
   - `#:50+`, `#:100+` or `#:1000+` means a **fleet (50+)**
3. With no labels, count the attackers on the killmail: 1 is solo, 2-9 a
   small gang, 10-49 a gang of 10-49, 50+ a fleet.
4. If the size cannot be told at all, treat it as **10-49**. That way it is
   neither hunting nor discounted as a fleet.

### Ship lists (EVE type and group IDs)

| List | Ships | IDs |
|---|---|---|
| **Gank hulls** | Catalyst, Talos, Tornado, and every Attack Battlecruiser | types 16240, 4308, 4310; group 1201 |
| **Gank ships as victims** (anti-gank only) | the gank hulls above, plus the Thrasher | as above, plus type 16242 |
| **PvE ships** (typical gank and hunting targets) | Mining Barge, Exhumer, Hauler, Freighter, Blockade Runner, Deep Space Transport, Expedition Frigate | groups 463, 543, 28, 513, 1202, 380, 1283 |
| **Hunter hulls** | Covert Ops, Stealth Bomber, Force Recon Ship, Strategic Cruiser, Heavy Interdiction Cruiser, Interdictor | groups 830, 834, 833, 963, 894, 541 |
| **Pod** | Capsule, every variant | group 29 |

The Thrasher only counts as a gank ship when it is the **victim**. A
capsuleer flying a Thrasher is not treated as ganking, because Thrashers are
flown for many other things.

### Did CONCORD respond?

A killmail never shows CONCORD on the victim's mail, even in a gank. When
CONCORD responds, the **ganker's own ship** dies on a separate killmail a
few minutes later, with CONCORD (corporation ID `1000125`) among its
attackers.

So a highsec kill was a gank when **one of its attackers lost a ship to
CONCORD within 10 minutes after the kill**. There are two ways to find out:

- **Easy way:** the kill has zKillboard's `ganked` label. zKillboard does
  the matching.
- **By hand** (for example, kills with no zKillboard labels): for each
  player attacker, look for a killmail where that character is the victim,
  a CONCORD attacker is on it, and it happened from 0 to 10 minutes after
  the kill. That killmail can fall on the next UTC day, so check across
  midnight too.

If none of the attackers died to CONCORD, CONCORD did not respond.

---

## 3. The questions, in order

Stop at the first **yes**.

### Q1. Did CONCORD respond? → **Gank**

Yes if the kill is in highsec and CONCORD killed one of its attackers (the
`ganked` label, or the check above). The attack was illegal: the attackers
accepted losing their ships to kill the victim.

### Q2. A highsec kill flown in a gank hull? → **Gank-ship kill**

Yes if the kill is in highsec and **the judged capsuleer** flew a Catalyst,
Talos, Tornado or any attack battlecruiser. These ships are built for
ganking, even when this one kill drew no CONCORD response.

### Q3. A fleet fight of 50+ capsuleers? → **Fleet fight**

Yes if the gang size is a fleet (50+). One capsuleer in a big fleet barely
counts toward their personal threat.

### Q4. A PvE ship killed solo or in a small gang? → **Hunting (PvE ship)**

Yes if the victim flew a PvE ship (miner, hauler, freighter, transport,
expedition frigate) **and** the gang was solo or a small gang (2-9). This
is someone picking off ratters, miners and haulers.

### Q5. Flew a hunter hull? → **Hunting (hunter hull)**

Yes if the judged capsuleer flew a covert ops, stealth bomber, force recon,
strategic cruiser, heavy interdictor or interdictor. These ships exist to
find, catch and kill.

### Q6. A pod killed on its own, outside highsec? → **Pod kill**

Yes if all of these are true:

- the victim was a pod
- the kill is **not** in highsec
- the gang was solo or a small gang (2-9)
- the judged capsuleer did **not** kill this same character's ship in the
  5 minutes before

Killing a pod that is not part of a ship kill finishes the player off: it
costs them their implants and sends them home.

### Q7. The pod of a ship they had just killed? → **Pod after its ship**

Yes if the victim was a pod, the kill is **not** in highsec, and the judged
capsuleer killed this same character's ship at most 5 minutes before. The
pod is part of that earlier kill, not a separate one.

(A highsec pod goes on to the next questions.)

### Q8. Shot a ganker in highsec? → **Anti-gank**

Yes if the kill is in highsec and either:

- the victim flew a **gank ship**: Catalyst, Talos, Tornado, any attack
  battlecruiser, or a Thrasher; or
- the victim was a **pod**, and the judged capsuleer had killed that same
  character's gank ship in highsec at most 5 minutes before (and that kill
  was not itself a gank).

A ganker becomes a criminal the moment they open fire, so anyone may shoot
them without CONCORD stepping in. These are the people who shoot gankers,
not the gankers themselves.

### Q9. Any other highsec kill → **Legal highsec kill**

Any highsec kill that reaches this question is one where CONCORD did not
respond, so the victim must have been legal to shoot: a war target, a
suspect or criminal, a duel, or a kill right.

Killmails carry no war, suspect, criminal or duel flag, so this is
**inferred from CONCORD staying away**. It is not proven.

### Q10. Everything else → **PvP**

A kill outside highsec that none of the questions above caught. It usually
means one of:

- a fight against a combat ship, in no hunter hull (ordinary PvP, not
  hunting)
- a PvE ship killed by a gang of 10-49: too many for hunting
- a pod killed on its own by a gang of 10-49: too many for hunting

---

## 4. Does it count toward a threat?

When you score how dangerous a capsuleer is, these kills **count**:

| Counts toward | Kills |
|---|---|
| **Ganker** | Gank (Q1), Gank-ship kill (Q2) |
| **Hunter** | Hunting PvE ship (Q4); Hunting hunter hull (Q5) unless the gang was a fleet of 50+; Pod kill (Q6) |

Everything else does **not** count: fleet fights, pods after their ship,
anti-gank, legal highsec kills and plain PvP. They show a capsuleer fights,
but not that they hunt or gank.

A kill from the last 48 hours near where you are is worth more attention
on its own, unless it was a fleet fight.

### Optional filters

The threat server can leave kills out before asking any question, by its
settings:

- older than a time window (90 days by default)
- not in a chosen kind of space
- structure kills (victim category 65)
- deployable kills (victim category 22)
- "padding": shuttles and corvettes/rookie ships (groups 31 and 237),
  which zKillboard labels `padding`

All of these are kept by default.

---

## 5. Worked examples

**A Catalyst kills a Retriever in a 0.7 system, and the kill is labelled
`ganked`.**
Q1: yes. **Gank.**

**A Tornado kills a freighter in 0.5, with no `ganked` label.**
Q1: no. Q2: yes, highsec in a Tornado. **Gank-ship kill.**

**A capsuleer in a Brutix kills a Tornado in 0.8.**
Q1 and Q2: no (the Brutix is not a gank hull). Q3-Q7: no. Q8: the victim
flew a Tornado in highsec. **Anti-gank.**

**The same capsuleer then kills that Tornado pilot's pod 1 minute later.**
Q6 and Q7 don't apply (highsec). Q8: a pod of a ganker whose ship they just
killed. **Anti-gank.**

**A Sabre kills a Prospect solo in lowsec.**
Q4: the Prospect is an expedition frigate (PvE ship), killed solo.
**Hunting (PvE ship).** The Sabre is also a hunter hull, but Q4 came first.

**Three capsuleers in Rifters kill a Rupture in 0.6, with no `ganked`
label.**
Q1-Q8: no. Q9: a highsec kill without a CONCORD response. **Legal highsec
kill** (probably a war target or a suspect).

**A gang of 30 kills a Mackinaw in nullsec.**
Q3: not a fleet (30 < 50). Q4: a PvE ship, but 30 is too many for hunting.
Q5: say they flew battleships, so no. Q6-Q9: no. **PvP** (a PvE ship killed
by a gang too big to count as hunting).

**A solo Heron kills a pod in nullsec, with no kill of that capsuleer's
ship just before.**
Q6: yes. **Pod kill.**

---

## 6. Prompt for another AI

Paste this with the guide:

> Using the rules in this guide, classify each kill below for the capsuleer
> named X (they are one of the attackers). For each kill, go through the
> questions Q1 to Q10 in order, say yes or no to each with the evidence
> from the killmail, stop at the first yes, and give the category. Then say
> whether it counts toward Ganker or Hunter. If you cannot tell whether
> CONCORD responded (no `ganked` label and no way to look up the attackers'
> losses), say so instead of guessing.
