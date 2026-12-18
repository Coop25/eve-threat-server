# How to classify an EVE Online kill: gank, anti-gank, hunting, PvP

This guide explains how to decide what kind of kill a killmail is, from the
point of view of one capsuleer who was **on the attacker side**. It is the
same method the EVE threat server uses for its kill breakdown, written so a
person or an AI can apply it by hand to any killmail. Every rule comes with
the reasoning behind it, so you can tell when a rule fits a kill and when
it might not.

**The point of all this** is to answer one question about a capsuleer who
just showed up in local: *how dangerous are they to me?* A kill history
says a lot, but only if you read each kill for what it was. A capsuleer
with 40 kills from big fleet fights is far less of a threat to a lone miner
than one with 5 solo kills on mining barges. That is why we sort kills into
categories instead of just counting them.

**The order matters: ask the questions in section 3 in order and stop at
the first "yes".** That answer is the kill's category, and a kill gets
exactly one. The order puts the strongest, most specific evidence first.
Section 3 explains why each question sits where it does.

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

For the pod checks and the anti-gank pod check, you also need **the judged
capsuleer's other kills from around the same time** (the 5 minutes before
the pod kill).

**Why judge from one capsuleer's side.** A killmail lists everyone who
damaged the victim. The same kill can mean different things for different
attackers: one flew a covert ops ship (a hunter), another flew a battleship
in the same gang. So you always classify "this kill, for this capsuleer",
using that capsuleer's own ship.

**Why zKillboard labels.** ESI gives the raw killmail but nothing about how
it fits with other kills. zKillboard has already matched kills to CONCORD
losses and sized the gang, and it puts the results in its labels. When the
labels are missing (for example, kills that only come from zKillboard's
daily archive files), you can work the same things out by hand, as
described below.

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

**Why space matters so much.** The rules of the game change with security,
and so does what a kill means:

- **Highsec** has CONCORD. Shooting someone without a legal reason gets
  your ship destroyed. So most kills there are either ganks (illegal,
  paid for with a ship) or legal kills (wars, suspects, duels). Hunting in
  the lowsec and nullsec sense barely exists.
- **Lowsec** has gate and station guns but no CONCORD. Attacking costs
  security status, but you keep your ship. Hunting and small-gang PvP are
  normal.
- **Nullsec and wormholes** have no rules at all. Anything can be shot.

**Why 0.45 and not 0.5.** The game rounds security to one decimal for
display. A system with a true security of 0.46 shows as 0.5, and it is a
highsec system with CONCORD. Using the true value with a 0.45 cut-off
matches what the game does. The same goes for 0.05 between lowsec and
nullsec.

**Why wormholes go by ID.** Wormhole systems have a security of -1.0, the
same as nullsec, so the number alone cannot tell them apart. Their IDs are
in their own range, so that is how to spot them.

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
4. If the size cannot be told at all, treat it as **10-49**.

**Why gang size matters.** It says how much of the kill is down to this one
capsuleer, and what kind of threat they are to you:

- **Solo or a small gang** means they find, catch and kill on their own or
  with a few friends. That is exactly what a lone miner or hauler has to
  fear.
- **A gang of 10-49** is a roaming gang or a home defense fleet. It is
  dangerous as a group, but one member's kill says little about them alone.
- **A fleet of 50+** is a fleet fight. Hundreds of capsuleers get on
  hundreds of killmails. One of those kills says almost nothing about one
  capsuleer.

**Why the `solo` label wins.** zKillboard gives `solo` only when exactly one
player and no NPCs were on the kill. It is the most exact label there is, so
it is checked first.

**Why the largest `#:` label.** These labels are buckets of the attacker
count. If there is more than one, the largest is the real size.

**Why an unknown size counts as 10-49.** It is the cautious middle. Treating
it as solo would turn unknown kills into "hunting" and overstate the
threat. Treating it as a fleet would wave them off as meaningless. A 10-49
kill neither counts as hunting nor gets discounted.

The attacker count on a killmail includes NPCs, so without labels the size
is a little rough.

### Ship lists (EVE type and group IDs)

| List | Ships | IDs |
|---|---|---|
| **Gank hulls** | Catalyst, Talos, Tornado, and every Attack Battlecruiser | types 16240, 4308, 4310; group 1201 |
| **Gank ships as victims** (anti-gank only) | the gank hulls above, plus the Thrasher | as above, plus type 16242 |
| **PvE ships** (typical gank and hunting targets) | Mining Barge, Exhumer, Hauler, Freighter, Blockade Runner, Deep Space Transport, Expedition Frigate | groups 463, 543, 28, 513, 1202, 380, 1283 |
| **Hunter hulls** | Covert Ops, Stealth Bomber, Force Recon Ship, Strategic Cruiser, Heavy Interdiction Cruiser, Interdictor | groups 830, 834, 833, 963, 894, 541 |
| **Pod** | Capsule, every variant | group 29 |

**Why these PvE ships.** They are the ships people fly to make ISK or move
goods, not to fight: mining barges and exhumers, haulers and freighters,
blockade runners and deep space transports, and expedition frigates (the
Prospect and Endurance, used for mining and exploring in dangerous space).
They have little or no way to fight back. Killing one solo or in a small
gang is not a fight. It is picking off a target. That is the core of what
"hunting" means here.

**Why these hunter hulls.** Each is built to find, catch or hold a target:

- **Covert Ops, Stealth Bombers, Force Recons, Strategic Cruisers** can
  cloak and fly through gates unseen, and most can light a covert
  cynosural field to bring a hidden fleet in. They scout and ambush.
- **Interdictors and Heavy Interdictors** throw warp disruption bubbles
  that stop ships warping away. They are how targets get caught.

Nobody flies these to mine. A kill in one means they were out looking for
someone. Strategic Cruisers can be fitted in other ways, but they still
count, because so many are fitted to cloak.

**Why the gank hulls.** See Q3, which goes into this in depth.

**Why the Thrasher is only a victim-side gank ship.** The Thrasher is a
common gank destroyer, but it is also flown for plenty of other things
(PvP, salvaging, new players). So flying one says little, and a Thrasher
**pilot** is never taken for a ganker. But a Thrasher that dies in highsec
is often a ganker caught by anti-gankers, so as a **victim** it counts as
a gank ship for the anti-gank check (Q2).

### Did CONCORD respond?

This is the most important check, and the one people ask about most. A
killmail has **no field that says "this was illegal"** and no flag for war,
suspect, criminal or duel. So the answer has to come from what CONCORD
did, and that leaves its own trace.

#### What happens in a gank

1. In highsec, shooting someone you have no legal reason to shoot makes you
   a criminal on the spot.
2. CONCORD warps in after a short delay: a few seconds in a 1.0 system, up
   to roughly 20 seconds in a 0.5 system. You cannot tank it or escape it;
   it destroys your ship.
3. Gankers know this. They bring enough damage to kill the victim **before**
   CONCORD lands, and they accept losing their own ships as the price.
4. If the victim dies, there is a killmail for the victim. Then each
   ganker's ship dies to CONCORD, and **each of those is a separate
   killmail**, where the ganker is the victim and CONCORD (corporation ID
   `1000125`) is the attacker.

CONCORD never shows up as an attacker on the **victim's** killmail. It
arrives after the damage is done, and it shoots the gankers, not the
victim. That is why you cannot answer this question from the victim's
killmail alone. You have to find the gankers' own losses.

(If CONCORD lands before the victim dies, the gank failed. Then there is no
victim killmail at all, only the gankers' losses, so there is nothing to
classify.)

#### The rule

A highsec kill was a gank when **at least one of its attackers lost a ship
to CONCORD between 0 and 10 minutes after the kill**.

- **Any one attacker is enough.** In a fleet gank, some gankers may warp
  off or be out of range when CONCORD arrives. One CONCORD loss already
  shows the attack was illegal.
- **Why 10 minutes.** The real gap is usually seconds to a minute. Ten
  minutes leaves room for killmail times being rounded or out of step,
  while staying short enough that an unrelated CONCORD loss is unlikely to
  be matched by mistake.
- **CONCORD only.** If faction police or a navy kill a capsuleer because
  their security status is too low (an outlaw), that is not CONCORD. Their
  corporation ID is not `1000125`, so it does not count.

#### Two ways to check

- **Easy way:** the kill has zKillboard's `ganked` label. zKillboard links
  the kill to the attacker's CONCORD loss for you.
- **By hand** (for kills with no zKillboard labels): for each player
  attacker, look for a killmail where that character is the **victim**,
  CONCORD is among the attackers, and the time is 0 to 10 minutes after
  the kill. That killmail can fall on the next UTC day (a gank at 23:55,
  CONCORD at 00:02), so check across midnight.

If no attacker died to CONCORD in that window, CONCORD did not respond.

#### When this can be wrong

- **The CONCORD loss is missing.** zKillboard only has killmails that
  someone shared with it. CONCORD losses almost always get there, but if
  one did not, a real gank looks like a legal kill.
- **An unrelated CONCORD loss in the window.** If an attacker did a second,
  separate illegal attack within 10 minutes and died to CONCORD for that,
  the first kill would be called a gank too. This is rare.
- **"No CONCORD" does not prove the kill was fair.** It only means it was
  legal under game rules: a war, a suspect or criminal flag, a duel, or a
  kill right. A wardec corp killing freighters is legal, but it is still
  predatory.

---

## 3. The questions, in order

Stop at the first **yes**.

**Why one category per kill, first match wins.** A kill can fit several
descriptions at once. A Tornado that kills a freighter in a 60-man fleet
is in a gank hull *and* in a fleet. Giving each kill exactly one category,
the most telling one, keeps the counts honest: no kill counts twice, and
the reason shown is the strongest one. The order below is the order of how
telling each piece of evidence is.

### Q1. Did CONCORD respond? → **Gank**

Yes if the kill is in highsec and CONCORD killed one of its attackers (the
`ganked` label, or the check in section 2).

**Confidence: high.** A CONCORD loss is a fact, whether zKillboard or you
found it. It can only be wrong in the rare case from section 2: an
attacker's CONCORD loss for some other attack in the same 10 minutes.

**Why it comes first.** It is the only check that **proves** something
about intent. The attackers knew they would lose their ships and attacked
anyway. Whatever else is true of the kill (the ship they flew, how many
there were, who the victim was), an illegal attack in highsec is the most
important fact about it.

This holds even if the victim was a ganker. If CONCORD answered, the attack
itself was illegal, so it is a gank, not anti-gank.

### Q2. Shot a ganker in highsec? → **Anti-gank**

Yes if the kill is in highsec and either:

- the victim flew a **gank ship**: Catalyst, Talos, Tornado, any attack
  battlecruiser, or a Thrasher; or
- the victim was a **pod**, and the judged capsuleer had killed that same
  character's gank ship in highsec at most 5 minutes before (and that kill
  was not itself a gank).

**Confidence: medium.** The victim's ship is a fact, but that they were
ganking is a strong guess: a gank ship can also die in a war or a duel.

**Why it is legal.** A ganker becomes a criminal the moment they open
fire. For a short time anyone may shoot them, and their pod, without
CONCORD stepping in. Anti-gankers wait for this moment, or shoot known
gankers who are flagged.

**Why it does not count as a threat.** Anti-gankers protect miners and
haulers, the very people this guide is meant to help. Shooting gankers is
the opposite of ganking.

**Why a victim in a gank ship is taken for a ganker.** A Catalyst or
Tornado dying in highsec without CONCORD involvement is very often a
ganker. It is not certain: someone can lose a Catalyst in a war or a duel.
But it is by far the most common reason.

**Why the pod rule.** A ganker's pod is usually killed right after their
ship. It belongs to the same anti-gank act.

**Why it comes second.** Right after CONCORD, before anything about the
attacker's ship or gang. Anti-gankers fly whatever kills gankers fastest:
Tornados and Catalysts (the same gank hulls the gankers use), and recons,
heavy interdictors or T3 cruisers to catch them (hunter hulls). If the ship
questions came first, an active anti-ganker would look like a ganker or a
hunter. Asking "was the victim a ganker?" first stops that. The CONCORD
check still comes before it: an attack CONCORD answered was illegal, even
on a ganker.

### Q3. A highsec kill flown in a gank hull? → **Gank-ship kill**

Yes if the kill is in highsec and **the judged capsuleer** flew a
Catalyst, Talos, Tornado or any attack battlecruiser.

**Confidence: medium.** The ship is a fact, but what they were doing in it
is a pattern with known exceptions.

**This is not "this person is a ganker".** It is a weaker hint, one step
below a confirmed gank.

#### Why these ships

CONCORD destroys a ganker's ship whatever they fly, so ganking comes down
to **the most damage in one volley for the least money**, with no tank at
all:

- **Catalyst:** a cheap destroyer with blasters. The standard ship for
  ganking miners and small haulers, usually in groups.
- **Tornado** (artillery) and **Talos** (blasters): attack battlecruisers.
  They carry battleship-sized guns on a fragile, fairly cheap hull. They
  are the standard ships for ganking expensive targets: freighters,
  officer-fit ships, faction battleships.
- **Every other attack battlecruiser** (the Oracle and Naga too): the same
  idea with other weapons.

In highsec you can only fight legally in a war, against a suspect or
criminal, in a duel, or with a kill right. These ships are poor at most of
that, because they die very fast. So a highsec kill in one of them very
often comes from ganking.

#### Why it counts even without a CONCORD response

- **The CONCORD check can miss** (see "When this can be wrong" in section
  2). This catches ganks whose CONCORD loss was not found.
- **Ganking under a war declaration** is legal, so CONCORD never comes, but
  the people doing it fly exactly these ships against exactly the same
  targets. To a miner or a hauler, they are just as dangerous.
- **It is the same behavior.** Someone who keeps killing things in highsec
  in Tornados and Catalysts is someone to watch, whether or not each kill
  was illegal.

#### Why kills on gankers never get here

Anti-gankers often fly the very same ships: a Tornado kills a Catalyst
just as fast as it kills a freighter. Kills on gankers were already
answered at Q2 (anti-gank), so only kills on other victims reach this
question.

#### Why it is weaker than a confirmed gank

There are still honest reasons to fly these ships in highsec: wars, duels,
shooting suspects. So:

- One gank-ship kill alone only raises a capsuleer to **caution**.
- It takes **two** gank-ship kills, or one confirmed gank, to call them a
  **Ganker** (see section 4).
- When scoring, a confirmed gank weighs 3× and a gank-ship kill 2×.

**Why it comes third.** After proof of an illegal attack (Q1), and once
kills on gankers are set aside (Q2), the ship built for illegal attacks is
the next strongest sign of ganking. It comes before
the fleet check because a gank-hull kill is still telling in a big group:
a 50-man freighter gank is a big group, but it is still a gank.

### Q4. A fleet fight of 50+ capsuleers? → **Fleet fight**

Yes if the gang size is a fleet (50+).

**Confidence: high** when the size comes from zKillboard's label,
**medium** when it was counted from the attackers (NPCs included), **low**
when it is unknown.

**Why.** In a fight of 50, 200 or 1,000 capsuleers, nearly everyone on the
field gets on nearly every killmail, often for a few points of damage. One
capsuleer's share of those kills tells you they were in a fleet, not that
they are dangerous to you on their own. A fleet kill still counts a tiny
bit (a tenth of a small-gang kill in the score), but never as hunting.

**Why it comes before hunting.** If a 60-man fleet kills a freighter, the
freighter is a PvE ship, but nobody in that fleet "hunted" it in the sense
this guide means. Asking the fleet question first stops fleet kills from
being counted as hunting.

### Q5. A PvE ship killed solo or in a small gang? → **Hunting (PvE ship)**

Yes if the victim flew a PvE ship (miner, hauler, freighter, transport,
expedition frigate) **and** the gang was solo or a small gang (2-9).

**Confidence: high** with zKillboard's size label (the victim's ship is a
fact), **medium** with a counted size, **low** with an unknown one.

**Why.** This is the clearest picture of a hunter: someone who goes out,
finds a ship that cannot fight back, and kills it with few or no friends.
It is exactly the threat a miner, ratter or hauler is trying to spot.

**Why only up to 9.** A gang of 10 or more catching a hauler is a roam or
a camp, and the kill says little about any one member. Those kills fall
through to PvP (Q10).

**This applies in highsec too.** A small gang killing a hauler or a
miner in highsec without a CONCORD response (a war, say) counts as
hunting. Legal or not, it is someone going after ships that cannot fight
back, which is exactly what this guide wants to flag.

**Why it comes before the hunter hull check.** Both count as hunting. The
victim is the more telling detail, so it gives the better explanation.

### Q6. Flew a hunter hull? → **Hunting (hunter hull)**

Yes if the judged capsuleer flew a covert ops, stealth bomber, force recon,
strategic cruiser, heavy interdictor or interdictor.

**Confidence: high**, since the ship is on the killmail. **Medium** for a
Strategic Cruiser, which is often, but not always, fitted to cloak.

**Why.** These ships exist to find, catch and hold targets (see the ship
lists in section 2). Whatever they killed, a capsuleer in one was out
looking for someone. A cloaky recon in your system is a threat even if its
last kill was a combat ship.

The fleet check (Q4) has already taken out fleet kills. An interdictor in a
200-man fleet bubbling a gate is not a hunter in this sense.

**Why a gang of 10-49 still counts.** Unlike Q5, the gang size is not
limited here, apart from fleets. The hull is the evidence: a capsuleer who
brings an interdictor or a cloaky recon to a 20-man roam is the one doing
the catching. A judgment call, but a deliberate one.

### Q7. A pod killed on its own, outside highsec? → **Pod kill**

Yes if all of these are true:

- the victim was a pod
- the kill is **not** in highsec
- the gang was solo or a small gang (2-9)
- the judged capsuleer did **not** kill this same character's ship in the
  5 minutes before

**Confidence: high** with zKillboard's size label, **medium** with a
counted size, **low** with an unknown one. It also relies on having the
capsuleer's other kills: if their kill on the ship is missing, a follow-up
pod looks like a pod on its own.

**Why it counts as hunting.** When a ship dies, its pilot is left in a pod
and usually warps away at once. Catching a pod takes speed, tackle and
intent. Killing one that is not the end of your own ship kill means you
caught someone in transit, or caught them fleeing someone else's kill. It
also costs the victim their implants and sends them back to their home
station. It is a deliberately predatory act.

**Why "not after their own ship kill".** Killing a ship and then its pod
is one act, not two. Without this rule, every ship kill followed by a pod
kill would count twice.

**Why not in highsec.** Podding in highsec is either part of a gank or a
legal kill, and Q1, Q2 and Q9 already cover those. Q7 is about hunting in
space where it is normal.

**Why only up to 9.** As with Q5: a large gang catching a pod says little
about one member.

### Q8. The pod of a ship they had just killed? → **Pod after its ship**

Yes if the victim was a pod, the kill is **not** in highsec, and the judged
capsuleer killed this same character's ship at most 5 minutes before.

**Confidence: high.** Both kills and their times are facts.

**Why.** This is the second half of a kill already counted. It is shown
separately so you can see why it does not add to the count.

**Why 5 minutes.** A pod is usually caught within seconds of its ship dying,
or not at all. Five minutes covers that with room to spare, while a pod
killed later is a separate catch.

(A highsec pod goes on to the next questions.)

### Q9. Any other highsec kill → **Legal highsec kill**

Any highsec kill that reaches this question is one where CONCORD did not
respond, so the victim must have been legal to shoot: a war target, a
suspect or criminal, a duel, or a kill right.

Killmails carry no war, suspect, criminal or duel flag, so this is
**inferred from CONCORD staying away**. It is not proven.

**Confidence: medium.** Legal by game rules is very likely, but it is
inferred from something missing (a CONCORD loss), and the actual reason
(war, suspect, duel, kill right) is unknown.

**Why it does not count as a threat.** Legal highsec kills are mostly wars
and suspect fights. They show someone fights, but not that they will attack
you out of nowhere. (An exception is a wardec corp ganking freighters
legally. Their gank hulls still count at Q3.)

### Q10. Everything else → **PvP**

A kill outside highsec that none of the questions above caught. It usually
means one of:

- a fight against a combat ship, in no hunter hull (ordinary PvP, not
  hunting)
- a PvE ship killed by a gang of 10-49: too many for hunting
- a pod killed on its own by a gang of 10-49: too many for hunting

**Confidence: high** when the gang size and space are known: none of the
threat signs applies. **Medium** or **low** when the gang size was counted
or is unknown, since a too-big gang is one of the reasons kills end up
here.

**Why it does not count as a threat.** Shooting combat ships is fighting,
not hunting: the victim could fight back. A capsuleer with many PvP kills
is clearly experienced, so treat them with respect, but their history does
not show they go after ships that cannot defend themselves.

---

## 4. Does it count toward a threat?

When you score how dangerous a capsuleer is, these kills **count**:

| Counts toward | Kills |
|---|---|
| **Ganker** | Gank (Q1), Gank-ship kill (Q3) |
| **Hunter** | Hunting PvE ship (Q5), Hunting hunter hull (Q6), Pod kill (Q7) |

Everything else does **not** count: fleet fights, pods after their ship,
anti-gank, legal highsec kills and plain PvP. They show a capsuleer fights,
but not that they hunt or gank.

### What it takes to be called a Ganker or a Hunter

Within the time window (90 days by default), a capsuleer is a **Ganker**
when either:

- they have at least **1 confirmed gank** (Q1). The server's "ganks for
  high threat" setting can raise this; 1 is the default. A confirmed gank
  is strong evidence on its own: they chose to lose a ship to kill
  someone.
- or they have at least **2 gank-ship kills** in highsec (Q3). One could be
  a war kill; two in ships built for ganking is a pattern.

A capsuleer is a **Hunter** when they have at least **3 hunting kills**
(Q5, Q6, Q7) by default. One or two could be luck; three is a habit.

### How it turns into a threat level

Which kind of threat matters depends on where **you** are:

- **In highsec**, gankers are the threat. A Ganker is **high**. Someone
  with a gank, a gank-ship kill, or enough hunting kills to be a Hunter is
  **caution**.
- **In lowsec, nullsec and wormholes**, hunters are the threat. A Hunter is
  **high**. Someone with any hunting kill, any gank, or enough gank-ship
  kills to be a Ganker is **caution**.
- Everyone else is **low**.

Inside each level, a score orders capsuleers by how much their kills weigh:

| What | Weight |
|---|---|
| A solo kill | 1.0 |
| A small-gang kill (2-9) | 0.8 |
| A kill in a gang of 10-49 | 0.4 |
| A fleet kill (50+) | 0.08 |
| When you are in highsec: a confirmed gank / a gank-ship kill | × 3 / × 2 |
| When you are elsewhere: a PvE ship victim / a hunter hull | × 2 / × 1.5 |
| A kill in the last 48 hours | × 2 |
| A kill within a set number of jumps of you (off by default) | × 1.5 |
| A kill in the same kind of space as you (highsec, lowsec, nullsec or J-space) | × 1.5 |

**Why recent kills weigh more.** Someone who killed a miner yesterday is
much more likely to be out hunting today than someone whose last kill was
two months ago.

**Why kills in your kind of space.** Someone who kills in lowsec is more
of a threat to you in lowsec than someone with the same kills in nullsec,
who is only passing through. It raises the score, never the level: a
nullsec hunter roaming into lowsec is still a hunter.

**Where they kill: the space tags.** A capsuleer gets a highsec, lowsec,
nullsec or J-space tag for each kind of space where they made at least 3
kills in the last 30 days (or the window, when it is shorter), and those
kills are at least a quarter of their kills in that time. Fleet kills (50+)
are left out: a blob's fights say little about where they hunt. When the
tag matches the space you are in, it is filled in, and the capsuleer gets a
reason such as "6 of 9 kills in the last 30 days were in lowsec, like this
system".

**Why nearby kills.** When turned on, a recent kill close to you, outside a
fleet fight, raises a capsuleer to caution on its own. They are active,
and they are near you.

### How sure is each answer: confidence

Every kill's category comes with a confidence, so you know how much to
lean on it. There are three levels:

| Level | Meaning |
|---|---|
| **High** | Decided by facts on the killmail (ships, space, gang size from zKillboard's labels) or a direct match (a CONCORD loss found). |
| **Medium** | Decided by a strong pattern with known exceptions, or by a gang size counted from the attackers. |
| **Low** | Decided with data missing: the system's security or the gang size is unknown. |

Each category starts at its own level:

| Category | Starts at | Why |
|---|---|---|
| Gank (Q1) | high | A CONCORD loss is proof the attack was illegal |
| Anti-gank (Q2) | medium | A gank ship dying in highsec is almost always a ganker, but not always |
| Gank-ship kill (Q3) | medium | Ships built for ganking are also flown in wars and duels |
| Fleet fight (Q4) | high | Gang size is on the killmail |
| Hunting PvE ship (Q5) | high | Victim's ship and gang size are on the killmail |
| Hunting hunter hull (Q6) | high (medium for a Strategic Cruiser) | The ship is a fact; T3 cruisers are not always fitted to cloak |
| Pod kill (Q7) | high | Pod and the capsuleer's other kills are facts |
| Pod after its ship (Q8) | high | Both kills and their times are facts |
| Legal highsec kill (Q9) | medium | Inferred from a missing CONCORD loss; the reason is unknown |
| PvP (Q10) | high | None of the threat signs apply |
| Left out by settings | high | Your own settings decide it |

Then it can only go **down**, never up:

- **Gang size.** For the categories whose answer rests on the gang size
  (fleet fight, hunting PvE ship, pod kill, PvP), a size counted from the
  attackers (which include NPCs) lowers it to **medium**, and an unknown
  size to **low**.
- **Space.** If the system's security is unknown, every category drops to
  **low**: none of the highsec questions can be answered properly.

The lowest one wins, and its reason is the one given.

**How to use it.** High-confidence kills you can take at face value.
Medium ones are almost always right, but worth a glance at the killmail if
the verdict depends on them, for example one anti-gank kill deciding
whether someone looks dangerous. Low ones are a best guess: check the kill
yourself.

The threat server shows this as a chip next to each kill's category, with
the reason inside "How we decided".

### Optional filters

The threat server can leave kills out before asking any question, by its
settings:

- older than a time window (90 days by default)
- not in a chosen kind of space
- structure kills (victim category 65)
- deployable kills (victim category 22)
- "padding": shuttles and corvettes/rookie ships (groups 31 and 237),
  which zKillboard labels `padding`

All of these are kept by default. **Why you might turn them off:**
structure and deployable kills are usually group operations, and padding
kills are cheap ships that some players farm to pad their killboard.

### Known limitations

- **Legal highsec kills are a guess.** See "When this can be wrong" in
  section 2.
- **A gank ship that dies in highsec is assumed to be a ganker.** Someone
  who loses a Catalyst in a war or a duel is counted as an anti-gank kill
  for whoever shot them.
- **Hunting counts in highsec too** (Q5 and Q6). A small war gang killing
  haulers in highsec is counted as hunting. That is deliberate: it is still
  someone going after ships that cannot fight back.
- **A hunter hull in a gang of 10-49 counts as hunting** (Q6). Only fleets
  of 50+ are left out. Also deliberate: the hull is the evidence.
- **Gang size is approximate** when there are no zKillboard labels. Then it
  comes from the attacker count on the killmail, which includes NPCs.
- **Only what is on zKillboard counts.** Kills nobody shared are invisible,
  so a capsuleer can be more dangerous than their history shows.

---

## 5. Worked examples

**A Catalyst kills a Retriever in a 0.7 system, and the kill is labelled
`ganked`.**
Q1: yes. **Gank**, high confidence. Counts toward Ganker; one of these
already makes them a Ganker.

**A Tornado kills a freighter in 0.5, with no `ganked` label.**
Q1: no. Q2: the freighter is not a gank ship, so no. Q3: yes, highsec in a
Tornado. **Gank-ship kill**, medium confidence. Counts toward Ganker; one
alone is caution.

**A capsuleer in a Brutix kills a Tornado in 0.8.**
Q1: no. Q2: the victim flew a Tornado in highsec. **Anti-gank**, medium
confidence. Does not count.

**A capsuleer in a Tornado kills a Catalyst in 0.6, with no `ganked`
label.**
Q1: no. Q2: the victim flew a Catalyst, a gank ship. **Anti-gank**, medium
confidence. Their own Tornado never comes into it, because Q2 comes before
Q3. Does not count.

**The same capsuleer then kills that Catalyst pilot's pod 1 minute later.**
Q1: no. Q2: the pod of a ganker they just killed. **Anti-gank.**

**A capsuleer in a Force Recon kills a Thrasher in Jita.**
Q1: no. Q2: the victim flew a Thrasher in highsec. **Anti-gank**, not
hunting, even though a recon is a hunter hull. Does not count.

**A Sabre kills a Prospect solo in lowsec, labelled `solo`.**
Q1-Q4: no. Q5: the Prospect is an expedition frigate (PvE ship), killed
solo. **Hunting (PvE ship)**, high confidence. The Sabre is also a hunter
hull, but Q5 came first. Counts toward Hunter.

**The same kill, but with no zKillboard labels and 3 attackers on the
killmail.**
Q5: three attackers is a small gang, so still **Hunting (PvE ship)**, but
**medium** confidence: one of the three might have been an NPC.

**Three capsuleers in Rifters kill a Rupture in 0.6, with no `ganked`
label.**
Q1-Q8: no. Q9: a highsec kill without a CONCORD response. **Legal highsec
kill**, medium confidence (probably a war target or a suspect). Does not
count.

**A gang of 30 kills a Mackinaw in nullsec.**
Q4: not a fleet (30 < 50). Q5: a PvE ship, but 30 is too many for hunting.
Q6: say they flew battleships, so no. Q7-Q9: no. **PvP** (a PvE ship killed
by a gang too big to count as hunting). Does not count.

**A solo Heron kills a pod in nullsec, with no kill of that capsuleer's
ship just before.**
Q7: yes. **Pod kill**, high confidence. Counts toward Hunter.

**A 300-man fleet kills a Titan; one member flew an Interdictor.**
Q4: a fleet. **Fleet fight**, even though the Interdictor is a hunter hull.
Counts for almost nothing.

---

## 6. Prompt for another AI

Paste this with the guide:

> Using the rules in this guide, classify each kill below for the capsuleer
> named X (they are one of the attackers). For each kill, go through the
> questions Q1 to Q10 in order, say yes or no to each with the evidence
> from the killmail, stop at the first yes, and give the category and its
> confidence (high, medium or low, with the reason, as in section 4). Then
> say whether it counts toward Ganker or Hunter, and at the end give X's threat
> level for the kind of space I am in (highsec, or lowsec/nullsec/wormhole)
> using section 4. If you cannot tell whether CONCORD responded (no
> `ganked` label and no way to look up the attackers' losses), say so
> instead of guessing.
