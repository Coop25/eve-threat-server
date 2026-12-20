const test = require("node:test");
const assert = require("node:assert");
const { loadPage } = require("./app-source.cjs");

const k = loadPage(["common.js", "war.js", "kills.js"]);
const EVIL = "<img src=x onerror=alert(1)>";
const DAY = Date.parse("2026-12-15T00:00:00Z");
const NOW = DAY + 12 * 3600 * 1000 + 30 * 60 * 1000; // 12:30
const MIN = 60 * 1000;
// Arrays made inside the page's vm context are from another realm.
const plain = (v) => JSON.parse(JSON.stringify(v));

function kill(over = {}) {
  return {
    killmail_id: 1, time: new Date(NOW - MIN).toISOString(), system_id: 30000142, system_name: "Jita", system_security: 0.946, region_name: "The Forge",
    victim: { character_id: 7, character_name: "Vic", corporation_id: 8, corporation_name: "Corp", alliance_id: 9, alliance_name: "Ally", ship_type_id: 587, ship_name: "Rifter", ship_group: "Frigate" },
    total_value: 10e6, attacker_count: 3, labels: [], ganked: false, ...over,
  };
}

function today(over = {}) {
  const hours = Array.from({ length: 24 }, () => ({ kills: 0, isk: 0 }));
  hours[12] = { kills: 2, isk: 30e6 };
  return {
    day_start: new Date(DAY).toISOString(),
    totals: { kills: 2, ganks: 1, isk: 30e6 },
    hours,
    groups: [{ name: "Frigate", kills: 2 }],
    biggest: kill({ killmail_id: 2, total_value: 20e6 }),
    kills: [kill({ killmail_id: 2, total_value: 20e6, ganked: true, labels: ["ganked"] }), kill({ killmail_id: 1, time: new Date(NOW - 2 * MIN).toISOString() })],
    recent_since: new Date(NOW - 60 * MIN).toISOString(),
    recent: [
      { killmail_id: 1, time: new Date(NOW - 2 * MIN).toISOString(), total_value: 10e6, ganked: false, ship_group: "Frigate" },
      { killmail_id: 2, time: new Date(NOW - MIN).toISOString(), total_value: 20e6, ganked: true, ship_group: "Frigate" },
    ],
    ...over,
  };
}

function seeded() {
  const s = k.kfNewState();
  k.kfSeed(s, today(), NOW);
  return s;
}

test("seed copies totals, hours, groups and list", () => {
  const s = seeded();
  assert.strictEqual(s.dayStart, DAY);
  assert.deepStrictEqual({ ...s.totals }, { kills: 2, ganks: 1, isk: 30e6 });
  assert.strictEqual(s.hours[12].kills, 2);
  assert.strictEqual(s.groups.get("Frigate"), 2);
  assert.strictEqual(s.biggest.killmail_id, 2);
  assert.deepStrictEqual(plain(s.kills.map((x) => x.killmail_id)), [2, 1]);
  assert.ok(s.known.has(1) && s.known.has(2));
});

test("a new kill today counts everywhere", () => {
  const s = seeded();
  const r = k.kfApply(s, kill({ killmail_id: 3, total_value: 5e9, ganked: true, labels: ["ganked"], victim: { ...kill().victim, ship_group: "Cruiser" } }), NOW);
  assert.strictEqual(r, "new");
  assert.deepStrictEqual({ ...s.totals }, { kills: 3, ganks: 2, isk: 30e6 + 5e9 });
  assert.deepStrictEqual({ ...s.hours[12] }, { kills: 3, isk: 30e6 + 5e9 });
  assert.strictEqual(s.groups.get("Cruiser"), 1);
  assert.strictEqual(s.biggest.killmail_id, 3);
  assert.strictEqual(s.kills[0].killmail_id, 3);
});

test("a repeat delivery applies only the change", () => {
  const s = seeded();
  const r = k.kfApply(s, kill({ killmail_id: 1, time: new Date(NOW - 2 * MIN).toISOString(), total_value: 15e6, ganked: true, labels: ["ganked"] }), NOW);
  assert.strictEqual(r, "update");
  assert.deepStrictEqual({ ...s.totals }, { kills: 2, ganks: 2, isk: 35e6 });
  assert.deepStrictEqual({ ...s.hours[12] }, { kills: 2, isk: 35e6 });
  assert.strictEqual(s.kills.length, 2);
  assert.strictEqual(s.kills.find((x) => x.killmail_id === 1).total_value, 15e6);
  // the same again changes nothing
  k.kfApply(s, kill({ killmail_id: 1, time: new Date(NOW - 2 * MIN).toISOString(), total_value: 15e6, ganked: true, labels: ["ganked"] }), NOW);
  assert.deepStrictEqual({ ...s.totals }, { kills: 2, ganks: 2, isk: 35e6 });
});

test("a repeat that changes the ship group moves the count", () => {
  const s = seeded();
  k.kfApply(s, kill({ killmail_id: 1, time: new Date(NOW - 2 * MIN).toISOString(), victim: { ...kill().victim, ship_group: "Destroyer" } }), NOW);
  assert.strictEqual(s.groups.get("Frigate"), 1);
  assert.strictEqual(s.groups.get("Destroyer"), 1);
});

test("a kill from before today is listed but not counted", () => {
  const s = seeded();
  const r = k.kfApply(s, kill({ killmail_id: 9, time: new Date(DAY - MIN).toISOString(), total_value: 99e9 }), NOW);
  assert.strictEqual(r, "new");
  assert.strictEqual(s.totals.kills, 2);
  assert.strictEqual(s.biggest.killmail_id, 2);
  assert.ok(s.kills.some((x) => x.killmail_id === 9));
});

test("kills before the seed are buffered and applied once", () => {
  const s = k.kfNewState();
  assert.strictEqual(k.kfApply(s, kill({ killmail_id: 2, total_value: 20e6, ganked: true, labels: ["ganked"] }), NOW), "buffered");
  assert.strictEqual(k.kfApply(s, kill({ killmail_id: 5 }), NOW), "buffered");
  k.kfSeed(s, today(), NOW);
  // 2 was already in the server's counts; 5 is new
  assert.deepStrictEqual({ ...s.totals }, { kills: 3, ganks: 1, isk: 40e6 });
  assert.deepStrictEqual(plain(s.kills.map((x) => x.killmail_id).sort()), [1, 2, 5]);
});

test("reseed keeps live kills the server list lacks", () => {
  const s = seeded();
  k.kfApply(s, kill({ killmail_id: 7, time: new Date(NOW).toISOString() }), NOW);
  k.kfSeed(s, today(), NOW + MIN);
  assert.deepStrictEqual(plain(s.kills.map((x) => x.killmail_id)), [7, 2, 1]);
  assert.strictEqual(s.totals.kills, 2, "totals come from the server");
});

test("the list keeps the newest 500", () => {
  const s = seeded();
  for (let i = 0; i < 600; i++) k.kfApply(s, kill({ killmail_id: 1000 + i, time: new Date(NOW + i * 1000).toISOString() }), NOW);
  assert.strictEqual(s.kills.length, 500);
  assert.strictEqual(s.kills[0].killmail_id, 1599);
  assert.strictEqual(s.totals.kills, 602, "stats still count every kill");
});

test("lastHour sums known kills in the past hour", () => {
  const s = seeded();
  k.kfApply(s, kill({ killmail_id: 3, total_value: 1e9, time: new Date(NOW).toISOString() }), NOW);
  assert.deepStrictEqual({ ...k.kfLastHour(s, NOW) }, { kills: 3, isk: 1e9 + 30e6 });
  assert.deepStrictEqual({ ...k.kfLastHour(s, NOW + 59 * MIN + 30000) }, { kills: 1, isk: 1e9 });
});

test("topGroups sorts by count then name and names the unknown group", () => {
  const s = seeded();
  s.groups.set("", 5);
  s.groups.set("Cruiser", 2);
  assert.deepStrictEqual(plain(k.kfTopGroups(s, 2).map((g) => [g.name, g.kills])), [["Unknown", 5], ["Cruiser", 2]]);
});

test("secBand", () => {
  assert.strictEqual(k.kfSecBand(0.946), "high");
  assert.strictEqual(k.kfSecBand(0.45), "high");
  assert.strictEqual(k.kfSecBand(0.44), "low");
  assert.strictEqual(k.kfSecBand(0.01), "low");
  assert.strictEqual(k.kfSecBand(0), "null");
  assert.strictEqual(k.kfSecBand(-0.5), "null");
  assert.strictEqual(k.kfSecBand(undefined), "");
});

test("filter by min value, ganks and security", () => {
  const list = [
    kill({ killmail_id: 1, total_value: 5e6 }),
    kill({ killmail_id: 2, total_value: 50e6, ganked: true }),
    kill({ killmail_id: 3, total_value: 500e6, system_security: -0.2 }),
    kill({ killmail_id: 4, total_value: 500e6, system_security: undefined }),
  ];
  const ids = (s) => plain(k.kfFilter(list, { minM: 0, ganksOnly: false, sec: "all", ...s }).map((x) => x.killmail_id));
  assert.deepStrictEqual(ids({}), [1, 2, 3, 4]);
  assert.deepStrictEqual(ids({ minM: 10 }), [2, 3, 4]);
  assert.deepStrictEqual(ids({ ganksOnly: true }), [2]);
  assert.deepStrictEqual(ids({ sec: "null" }), [3]);
  assert.deepStrictEqual(ids({ sec: "high" }), [1, 2]);
});

test("sort by newest, value and attackers", () => {
  const list = [
    kill({ killmail_id: 1, time: "2026-12-15T10:00:00Z", total_value: 5, attacker_count: 9 }),
    kill({ killmail_id: 2, time: "2026-12-15T11:00:00Z", total_value: 50, attacker_count: 1 }),
    kill({ killmail_id: 3, time: "2026-12-15T09:00:00Z", total_value: 500, attacker_count: 4 }),
  ];
  const ids = (s) => plain(k.kfSort(list, s).map((x) => x.killmail_id));
  assert.deepStrictEqual(ids("newest"), [2, 1, 3]);
  assert.deepStrictEqual(ids("value"), [3, 2, 1]);
  assert.deepStrictEqual(ids("attackers"), [1, 3, 2]);
  assert.deepStrictEqual(list.map((x) => x.killmail_id), [1, 2, 3], "input untouched");
});

test("row escapes names and links zKill by id in a new tab", () => {
  const html = k.kfRow(kill({ victim: { ...kill().victim, character_name: EVIL, corporation_name: EVIL, alliance_name: EVIL, ship_name: EVIL }, system_name: EVIL }), -1);
  assert.ok(!html.includes("<img"), html);
  assert.ok(html.includes('href="https://zkillboard.com/kill/1/" target="_blank" rel="noopener"'));
  assert.ok(html.includes('href="https://zkillboard.com/character/7/"'));
  assert.ok(html.includes('href="https://zkillboard.com/corporation/8/"'));
  assert.ok(html.includes('href="https://zkillboard.com/alliance/9/"'));
  assert.ok(html.includes('href="https://zkillboard.com/system/30000142/"'));
});

test("row falls back to capsuleer #id and marks ganks and big kills", () => {
  const html = k.kfRow(kill({ total_value: 2e9, ganked: true, labels: ["ganked"], victim: { character_id: 55, corporation_id: 8, ship_type_id: 587 } }), -1);
  assert.ok(html.includes("capsuleer #55"), html);
  assert.ok(html.includes("corporation #8"), html);
  assert.ok(!html.includes("alliance"), html);
  assert.ok(html.includes("kf-gank"));
  assert.ok(html.includes("kf-huge"));
  assert.ok(!/pilot/i.test(html));
});

test("row shows the region under the system, escaped", () => {
  assert.match(k.kfRow(kill(), -1), /zkillboard\.com\/system\/30000142\/[^]*<div class="kf-sub">The Forge<\/div><\/td>/);
  assert.ok(!k.kfRow(kill({ region_name: EVIL }), -1).includes("<img"));
  assert.ok(!k.kfRow(kill({ region_name: undefined }), -1).includes('<div class="kf-sub"></div></td><td class="kf-who"'));
});

test("biggest-kill line names system, security and region", () => {
  assert.strictEqual(k.kfBigSub(kill({ time: "2026-12-15T14:22:09Z", attacker_count: 212 })), "Jita 0.9 · The Forge · 14:22 · 212 attackers");
  assert.strictEqual(k.kfBigSub(kill({ time: "2026-12-15T14:22:09Z", region_name: undefined, system_security: undefined, attacker_count: 1 })), "Jita · 14:22 · 1 attacker");
});

test("fresh rows carry a negative animation delay so re-renders don't restart the flash", () => {
  assert.ok(k.kfRow(kill(), 800).includes("animation-delay:-800ms"));
  assert.ok(!k.kfRow(kill(), -1).includes("kf-fresh"));
});

test("hour label and time format are UTC", () => {
  assert.strictEqual(k.kfHourOf("2026-12-15T13:59:59Z"), 13);
  assert.strictEqual(k.kfClock("2026-12-15T03:04:05Z"), "03:04:05");
});

test("settings keep the charts fold and sound switch", () => {
  const store = (v) => ({ getItem: () => JSON.stringify(v) });
  const def = k.kfLoadSettings(store({}));
  assert.strictEqual(def.chartsOpen, true);
  assert.strictEqual(def.sound, false);
  const set = k.kfLoadSettings(store({ chartsOpen: false, sound: true }));
  assert.strictEqual(set.chartsOpen, false);
  assert.strictEqual(set.sound, true);
  assert.strictEqual(k.kfLoadSettings(store({ chartsOpen: "x", sound: 0 })).chartsOpen, true);
});

test("the chime plays at most once in five seconds, and only for kills that match the filters", () => {
  const on = { minM: 0, ganksOnly: false, sec: "all", sound: true };
  assert.strictEqual(k.kfShouldDing(kill(), { ...on, sound: false }, 0, NOW), false);
  assert.strictEqual(k.kfShouldDing(kill(), on, 0, NOW), true);
  assert.strictEqual(k.kfShouldDing(kill(), on, NOW - 4999, NOW), false);
  assert.strictEqual(k.kfShouldDing(kill(), on, NOW - 5000, NOW), true);
  assert.strictEqual(k.kfShouldDing(kill({ total_value: 5e6 }), { ...on, minM: 10 }, 0, NOW), false);
  assert.strictEqual(k.kfShouldDing(kill(), { ...on, ganksOnly: true }, 0, NOW), false);
  assert.strictEqual(k.kfShouldDing(kill(), { ...on, sec: "null" }, 0, NOW), false);
});

const LISTS = {
  server: [
    { kind: "alliance", id: 900, name: "Bad Guys", standing: "watch", level: "high", note: "roams Uedama" },
    { kind: "corporation", id: 800, name: "Friends", standing: "blue" },
  ],
  personal: [
    { kind: "corporation", id: 800, name: "Friends", standing: "watch", level: "high" }, // server blue wins
    { kind: "character", id: 70, name: "Sneaky", standing: "watch", level: "caution", note: EVIL },
  ],
};

test("watch index: server entries win and blues are not watched", () => {
  const w = k.kfWatchIndex(LISTS);
  assert.deepStrictEqual(plain([...w.keys()].sort()), [70, 900]);
  assert.strictEqual(w.get(900).level, "high");
  assert.strictEqual(w.get(70).level, "caution");
  assert.strictEqual(k.kfWatchIndex(null).size, 0);
});

test("watch match covers the victim and the attackers", () => {
  const w = k.kfWatchIndex(LISTS);
  assert.strictEqual(k.kfWatchMatch(kill(), w), null);
  const asVictim = k.kfWatchMatch(kill({ victim: { ...kill().victim, alliance_id: 900 } }), w);
  assert.strictEqual(asVictim.level, "high");
  assert.strictEqual(asVictim.hits[0].side, "victim");
  const asAttacker = k.kfWatchMatch(kill({ attacker_ids: [5, 70, 800] }), w);
  assert.strictEqual(asAttacker.level, "caution");
  assert.strictEqual(asAttacker.hits.length, 1);
  assert.strictEqual(asAttacker.hits[0].side, "attacker");
  assert.strictEqual(k.kfWatchMatch(kill({ attacker_ids: [70, 900] }), w).level, "high");
  assert.strictEqual(k.kfWatchMatch(kill({ attacker_ids: [70] }), new Map()), null);
});

test("a watched kill's row is marked, and the note is escaped", () => {
  const w = k.kfWatchIndex(LISTS);
  const html = k.kfRow(kill({ attacker_ids: [70] }), -1, w);
  assert.match(html, /kf-watch-caution/);
  assert.match(html, /kf-lab-watch/);
  assert.match(html, /Attacker: Sneaky \(watched capsuleer/);
  assert.ok(!html.includes(EVIL));
  assert.doesNotMatch(k.kfRow(kill(), -1, w), /kf-watch/);
  assert.doesNotMatch(k.kfRow(kill(), -1), /kf-watch/);
});

test("row labels: chips only for labels the row doesn't already show", () => {
  const labels = ["tz:au", "cat:6", "#:2+", "solo", "pvp", "loc:lowsec", "isk:under1b", "fw:amarr"];
  const chips = (html) => [...html.matchAll(/class="kf-lab kf-lab-[^"]*" title="[^"]*">([^<]*)</g)].map((m) => m[1]);
  const html = k.kfRow(kill({ labels }), -1);
  assert.deepStrictEqual(chips(html), ["Solo", "FW Amarr"]);
  assert.match(html, /class="kf-lab kf-lab-solo" title="One capsuleer got the kill alone/);
  // The cell's tooltip explains every label, one per line, with its zKill name.
  assert.match(html, /title="AU TZ \(tz:au\): [^"]*\nShip \(cat:6\): [^"]*\n2\+ attackers \(#:2\+\): [^"]*\nSolo \(solo\): [^"]*\nPvP \(pvp\): [^"]*\nLowsec \(loc:lowsec\): [^"]*\n&lt; 1B ISK \(isk:under1b\): [^"]*\nFW Amarr \(fw:amarr\): [^"]*"/);
  // Without a known security the loc: label is the only security hint left.
  assert.deepStrictEqual(chips(k.kfRow(kill({ labels, system_security: undefined }), -1)), ["Solo", "Lowsec", "FW Amarr"]);
});

test("filters: watchlist only and one system", () => {
  const w = k.kfWatchIndex(LISTS);
  const f = { minM: 0, ganksOnly: false, sec: "all" };
  const kills = [kill({ killmail_id: 1, attacker_ids: [900] }), kill({ killmail_id: 2, system_id: 30002053 })];
  assert.deepStrictEqual(plain(k.kfFilter(kills, { ...f, watchOnly: true }, w).map((x) => x.killmail_id)), [1]);
  assert.deepStrictEqual(plain(k.kfFilter(kills, { ...f, system: 30002053 }, w).map((x) => x.killmail_id)), [2]);
  assert.strictEqual(k.kfFilter(kills, { ...f, watchOnly: true }).length, 0);
  const on = { ...f, sound: true, watchOnly: true };
  assert.strictEqual(k.kfShouldDing(kills[0], on, 0, NOW, w), true);
  assert.strictEqual(k.kfShouldDing(kills[1], on, 0, NOW, w), false);
});

test("hot systems: two or more kills in the last 15 minutes, busiest first", () => {
  const at = (m) => new Date(NOW - m * MIN).toISOString();
  const kills = [
    kill({ killmail_id: 1, time: at(1), system_id: 1, system_name: "A", total_value: 1e6 }),
    kill({ killmail_id: 2, time: at(2), system_id: 1, system_name: "A", total_value: 1e6 }),
    kill({ killmail_id: 3, time: at(3), system_id: 2, system_name: "B", total_value: 5e9 }),
    kill({ killmail_id: 4, time: at(4), system_id: 2, system_name: "B", total_value: 1e6 }),
    kill({ killmail_id: 5, time: at(5), system_id: 2, system_name: "B", total_value: 1e6 }),
    kill({ killmail_id: 6, time: at(6), system_id: 3, system_name: "C" }), // only one
    kill({ killmail_id: 7, time: at(20), system_id: 3, system_name: "C" }), // too old
  ];
  const hot = k.kfHotSystems(kills, NOW);
  assert.deepStrictEqual(plain(hot.map((h) => [h.system_id, h.kills])), [[2, 3], [1, 2]]);
  assert.strictEqual(hot[0].isk, 5e9 + 2e6);
  const html = k.kfHotHtml(hot, 1);
  assert.match(html, /data-sys="1" aria-pressed="true"/);
  assert.match(html, /data-sys="2" aria-pressed="false"/);
  assert.match(k.kfHotHtml([], 0), /Quiet/);
  assert.ok(!k.kfHotHtml([{ ...hot[0], system_name: EVIL }], 0).includes(EVIL));
});

test("kfInFeed keeps the feed to known space", () => {
  assert.strictEqual(k.kfInFeed(kill({ system_id: 30000142 })), true);
  assert.strictEqual(k.kfInFeed(kill({ system_id: 31000005 })), false);
  assert.strictEqual(k.kfInFeed(kill({ system_id: 31002604 })), false);
});

test("a tapped hour tip hides on a tap or scroll outside the chart", () => {
  const { loadPage } = require("./app-source.cjs");
  const on = {};
  const tip = { hidden: true, style: {} };
  const box = { addEventListener() {}, contains: (t) => t === "inside", getBoundingClientRect: () => ({ left: 0, top: 0, width: 300 }) };
  const ctx = loadPage(["common.js", "war.js", "kills.js"], {
    document: { body: { dataset: {} }, getElementById: (id) => (id === "kf-hours" ? box : id === "kf-hours-tip" ? tip : null), querySelectorAll: () => [], addEventListener: (t, fn) => (on[t] = on[t] || []).push(fn) },
  });
  ctx.kfWireHoursTip();
  tip.hidden = false;
  (on.pointerdown || []).forEach((fn) => fn({ target: "inside" }));
  assert.strictEqual(tip.hidden, false);
  (on.pointerdown || []).forEach((fn) => fn({ target: "outside" }));
  assert.strictEqual(tip.hidden, true);
  tip.hidden = false;
  (on.scroll || []).forEach((fn) => fn({ target: "page" }));
  assert.strictEqual(tip.hidden, true);
});

// ---------- war mode ----------

const TAMA = { id: 30002813, name: "Tama", security: 0.3 };
const KEDAMA = { id: 30002812, name: "Kedama", security: 0.3 };
const warOf = (systems, on = true) => ({ on, mainId: TAMA.id, jumps: 1, systems });
const tick = () => new Promise((r) => setImmediate(r));

test("kfInFeed keeps only the war systems, and never wormholes", () => {
  const ids = new Set([TAMA.id, 31000005]);
  assert.strictEqual(k.kfInFeed(kill()), true);
  assert.strictEqual(k.kfInFeed(kill(), null), true);
  assert.strictEqual(k.kfInFeed(kill(), ids), false);
  assert.strictEqual(k.kfInFeed(kill({ system_id: TAMA.id }), ids), true);
  assert.strictEqual(k.kfInFeed(kill({ system_id: 31000005 }), ids), false);
});

/** The page's state machine on stub elements, with fetches answered by hand. */
function warPage() {
  const els = {};
  const calls = [];
  let timers = 0;
  const el = (id) => (els[id] ||= {
    id, value: "", hidden: false, disabled: false, checked: false, innerHTML: "", textContent: "", className: "", clientWidth: 600,
    setAttribute() {}, addEventListener() {}, closest: () => null, getBoundingClientRect: () => ({ top: 0 }),
  });
  const ctx = loadPage(["common.js", "war.js", "kills.js"], {
    document: { body: { dataset: {} }, getElementById: el, querySelectorAll: () => [], addEventListener() {} },
    setTimeout: () => ++timers, clearTimeout() {}, requestAnimationFrame: (fn) => fn(),
    fetch: (url) => new Promise((resolve) => calls.push({
      url, answer: (body, status = 200) => resolve({ status, ok: status < 400, text: async () => JSON.stringify(body) }),
    })),
  });
  const kf = require("node:vm").runInContext("kf", ctx);
  const totals = () => calls.filter((c) => c.url.startsWith("/api/kills/today"));
  return { ctx, kf, el, totals, timers: () => timers };
}

/** Today's totals as the server sends them for n kills in Tama worth 5M each. */
function warToday(n) {
  const day = Math.floor(Date.now() / 86400000) * 86400000;
  return {
    day_start: new Date(day).toISOString(), totals: { kills: n, ganks: 0, isk: n * 5e6 },
    hours: [], groups: [], biggest: null, kills: [], recent_since: new Date(day).toISOString(), recent: [],
  };
}

test("a changed war area starts over with the server's totals for it", async () => {
  const p = warPage();
  p.ctx.kfSeed(p.kf.state, warToday(900), Date.now());
  p.kf.system = 30000142;
  const old = p.kf.state;
  p.ctx.kfSetWar(warOf([TAMA, KEDAMA]));
  assert.notStrictEqual(p.kf.state, old);
  assert.strictEqual(p.kf.state.seeded, false);
  assert.strictEqual(p.kf.system, 0);
  assert.strictEqual(p.totals().length, 1);
  assert.strictEqual(p.totals()[0].url, `/api/kills/today?systems=${KEDAMA.id},${TAMA.id}`);
  assert.strictEqual(p.el("kf-title").textContent, "War: Tama + 1 system, today");
  p.totals()[0].answer(warToday(3));
  await tick();
  assert.strictEqual(p.el("kf-kills").textContent, "3");
  // off again: all of New Eden
  p.ctx.kfSetWar(warOf([TAMA, KEDAMA], false));
  assert.strictEqual(p.totals()[1].url, "/api/kills/today");
  assert.strictEqual(p.el("kf-title").textContent, "Kill Feed");
});

test("the same area keeps the feed as it is", () => {
  const p = warPage();
  p.ctx.kfSetWar(warOf([TAMA, KEDAMA]));
  const state = p.kf.state;
  p.ctx.kfSetWar(warOf([KEDAMA, TAMA]));
  assert.strictEqual(p.kf.state, state);
  assert.strictEqual(p.totals().length, 1);
});

test("setting up a war before it has a main system changes nothing", () => {
  const p = warPage();
  const state = p.kf.state;
  p.ctx.kfSetWar({ on: true, mainId: 0, jumps: 1, systems: [] });
  assert.strictEqual(p.kf.state, state);
  assert.strictEqual(p.totals().length, 0);
  assert.strictEqual(p.el("kf-title").textContent, "Kill Feed");
});

test("an old area's late totals are ignored", async () => {
  const p = warPage();
  void p.ctx.kfLoadToday();
  p.ctx.kfSetWar(warOf([TAMA]));
  p.totals()[1].answer(warToday(3));
  await tick();
  p.totals()[0].answer(warToday(900));
  await tick();
  assert.strictEqual(p.kf.state.totals.kills, 3);
});

test("an old area's late failure neither complains nor retries", async () => {
  const p = warPage();
  void p.ctx.kfLoadToday();
  p.ctx.kfSetWar(warOf([TAMA]));
  const before = p.timers();
  p.totals()[0].answer({ error: "boom" }, 500);
  await tick();
  assert.strictEqual(p.timers(), before);
  assert.strictEqual(p.el("notice").textContent, "");
});

test("a war kill that lands before the totals counts once, others not at all", async () => {
  const p = warPage();
  p.ctx.kfSetWar(warOf([TAMA]));
  const at = new Date().toISOString();
  p.ctx.kfOnKill(kill({ killmail_id: 50, time: at, system_id: TAMA.id, total_value: 5e6 }));
  p.ctx.kfOnKill(kill({ killmail_id: 51, time: at, total_value: 5e6 })); // Jita
  p.totals()[0].answer(warToday(3));
  await tick();
  assert.strictEqual(p.kf.state.totals.kills, 4);
  assert.deepStrictEqual(plain(p.kf.state.kills.map((x) => x.killmail_id)), [50]);
});

test("until totals load, or when they can't, the tiles say nothing rather than 0", async () => {
  const p = warPage();
  p.ctx.kfSeed(p.kf.state, warToday(900), Date.now());
  p.ctx.kfRenderTiles();
  p.ctx.kfSetWar(warOf([TAMA]));
  p.totals()[0].answer({ error: "boom" }, 500);
  await tick();
  for (const id of ["kf-kills", "kf-isk", "kf-big", "kf-hour"]) assert.strictEqual(p.el(id).textContent, "\u2013", id);
  for (const id of ["kf-gank-total", "kf-avg", "kf-big-sub", "kf-hour-isk"]) assert.strictEqual(p.el(id).textContent, "", id);
});

test("charts and hot systems don't claim there are no kills while totals are missing", async () => {
  const p = warPage();
  p.ctx.kfSetWar(warOf([TAMA]));
  p.totals()[0].answer({ error: "boom" }, 500);
  await tick();
  assert.ok(p.el("kf-groups").innerHTML.includes("Loading"), p.el("kf-groups").innerHTML);
  assert.ok(p.el("kf-hot-list").innerHTML.includes("Loading"), p.el("kf-hot-list").innerHTML);
  void p.ctx.kfLoadToday();
  p.totals()[1].answer(warToday(0));
  await tick();
  assert.ok(p.el("kf-groups").innerHTML.includes("No losses yet today."));
  assert.ok(p.el("kf-hot-list").innerHTML.includes("Quiet"));
});

test("the hour tooltip says nothing until totals load", () => {
  const p = warPage();
  const on = {};
  p.el("kf-hours").addEventListener = (t, fn) => (on[t] = fn);
  p.ctx.kfWireHoursTip();
  const bar = { getAttribute: () => "3" };
  const over = () => on.pointermove({ target: { closest: () => bar }, clientX: 0, clientY: 0 });
  p.el("kf-hours-tip").style = {};
  over();
  assert.strictEqual(p.el("kf-hours-tip").hidden, true);
  p.ctx.kfSeed(p.kf.state, warToday(3), Date.now());
  over();
  assert.strictEqual(p.el("kf-hours-tip").hidden, false);
});
