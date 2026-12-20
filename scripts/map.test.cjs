const test = require("node:test");
const assert = require("node:assert");
const { loadPage } = require("./app-source.cjs");

const m = loadPage(["common.js", "war.js", "map.js"]);
const EVIL = "<img src=x onerror=alert(1)>";
const NOW = Date.parse("2026-12-15T12:00:00Z");
const HOUR = 3600 * 1000;
// Values made inside the page's vm context are from another realm.
const plain = (v) => JSON.parse(JSON.stringify(v));

function kill(over = {}) {
  return {
    killmail_id: 1, time: new Date(NOW - 60 * 1000).toISOString(), system_id: 30000142,
    victim: { character_id: 7, character_name: "Vic", corporation_id: 8, corporation_name: "Corp", alliance_id: 9, alliance_name: "Ally", ship_type_id: 587, ship_name: "Rifter" },
    total_value: 1234567890, attacker_count: 3, labels: ["ganked"], ganked: true, ...over,
  };
}

test("secColor bands", () => {
  const want = { 1.0: "#2c75e1", 0.9: "#399aeb", 0.8: "#4ecef8", 0.7: "#60dba3", 0.6: "#71e554", 0.5: "#f3fd82", 0.4: "#dc6d07", 0.3: "#ce440f", 0.2: "#bb1116", 0.1: "#722020", 0: "#8d3264" };
  for (const [sec, c] of Object.entries(want)) assert.strictEqual(m.secColor(Number(sec)), c, sec);
  assert.strictEqual(m.secColor(0.45), "#f3fd82"); // rounds to 0.5
  assert.strictEqual(m.secColor(0.04), "#722020"); // positive below 0.05 shows as 0.1
  assert.strictEqual(m.secColor(-0.7), "#8d3264");
  assert.strictEqual(m.secColor(0.96), "#2c75e1");
});

test("makeView fits systems with margin", () => {
  const systems = [{ x: 0, y: 0 }, { x: 100, y: 50 }];
  const v = m.makeView(systems, 1000, 500);
  for (const s of systems) {
    const [sx, sy] = m.toScreen(v, s.x, s.y);
    assert.ok(sx >= 50 - 1e-6 && sx <= 950 + 1e-6, "sx " + sx);
    assert.ok(sy >= 25 - 1e-6 && sy <= 475 + 1e-6, "sy " + sy);
  }
  assert.strictEqual(v.flipY, true);
  const [, top] = m.toScreen(v, 0, 50);
  const [, bottom] = m.toScreen(v, 0, 0);
  assert.ok(top < bottom, "flipY puts larger y higher on screen");
});

test("zoomAt keeps cursor point fixed", () => {
  const v = m.makeView([{ x: -10, y: -5 }, { x: 40, y: 80 }], 800, 600);
  for (const flipY of [true, false]) {
    const view = { ...v, flipY };
    const world = [12, 33];
    const [sx, sy] = m.toScreen(view, ...world);
    const z = m.zoomAt(view, sx, sy, 1.7);
    assert.ok(Math.abs(z.scale - view.scale * 1.7) < 1e-9);
    const [nx, ny] = m.toScreen(z, ...world);
    assert.ok(Math.abs(nx - sx) < 1e-6 && Math.abs(ny - sy) < 1e-6);
    const [ox, oy] = m.toScreen(z, 0, 0);
    const [px, py] = m.toScreen(view, 0, 0);
    assert.ok(Math.hypot(ox - px, oy - py) > 1, "other points move");
    assert.strictEqual(z.flipY, flipY);
  }
});

test("heatLevel log scales and weights ganks", () => {
  assert.strictEqual(m.heatLevel(0, 0), 0);
  assert.strictEqual(m.heatLevel(1, 0), 1);
  assert.strictEqual(m.heatLevel(3, 0), 2);
  assert.strictEqual(m.heatLevel(0, 1), m.heatLevel(2, 0));
  assert.strictEqual(m.heatLevel(1, 1), Math.log2(4));
  assert.ok(m.heatLevel(10, 0) < m.heatLevel(100, 0));
});

test("jumpsWithin stops at max and ignores unreachable", () => {
  const adj = m.buildAdjacency([[1, 2], [2, 3], [3, 4], [9, 10]]);
  assert.deepStrictEqual([...adj.get(2)].sort(), [1, 3]);
  const r = m.jumpsWithin(adj, 1, 2);
  assert.deepStrictEqual(JSON.parse(JSON.stringify([...r.entries()].sort((a, b) => a[0] - b[0]))), [[1, 0], [2, 1], [3, 2]]);
  assert.ok(!r.has(4) && !r.has(9));
  assert.strictEqual(m.jumpsWithin(adj, 777, 3).get(777), 0);
});

test("mergeKill dedupes and upgrades to gank", () => {
  const st = m.newHeatState();
  const plain = kill({ ganked: false, labels: [] });
  assert.deepStrictEqual({ ...m.mergeKill(st, plain, NOW) }, { isNew: true, becameGank: false });
  assert.deepStrictEqual({ ...m.mergeKill(st, plain, NOW) }, { isNew: false, becameGank: false });
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 1, ganks: 0 });
  assert.deepStrictEqual({ ...m.mergeKill(st, kill(), NOW) }, { isNew: false, becameGank: true });
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 1, ganks: 1 });
  assert.deepStrictEqual({ ...m.mergeKill(st, kill(), NOW) }, { isNew: false, becameGank: false });
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 1, ganks: 1 });
  // a brand new ganked kill counts both
  assert.strictEqual(m.mergeKill(st, kill({ killmail_id: 2 }), NOW).isNew, true);
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 2, ganks: 2 });
});

test("ageOut drops old live kills", () => {
  const st = m.newHeatState();
  m.seedHeat(st, { window: "1h", systems: [{ system_id: 5, kills: 4, ganks: 1 }] });
  m.mergeKill(st, kill({ killmail_id: 1, time: new Date(NOW - 10 * 60000).toISOString() }), NOW);
  m.mergeKill(st, kill({ killmail_id: 2, ganked: false, time: new Date(NOW - 50 * 60000).toISOString() }), NOW);
  m.ageOut(st, NOW + 20 * 60000, HOUR); // kill 2 is now 70 min old
  assert.ok(st.kills.has(1) && !st.kills.has(2));
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 1, ganks: 1 });
  m.ageOut(st, NOW + 2 * HOUR, HOUR);
  assert.ok(!st.counts.has(30000142), "empty system entry removed");
  assert.deepStrictEqual({ ...st.counts.get(5) }, { kills: 4, ganks: 1 }, "seeded counts survive");
});

test("seedHeat replaces counts", () => {
  const st = m.newHeatState();
  m.mergeKill(st, kill(), NOW);
  m.seedHeat(st, { systems: [{ system_id: 5, kills: 2, ganks: 0 }] });
  assert.strictEqual(st.counts.size, 1);
  assert.deepStrictEqual({ ...st.counts.get(5) }, { kills: 2, ganks: 0 });
});

test("isNotable modes", () => {
  const base = { window: "1h", mode: "notable", minValue: 100000000, nearSystem: null, nearJumps: 5 };
  const k = (o) => kill({ ganked: false, labels: [], total_value: 1, ...o });
  assert.strictEqual(m.isNotable(k({ ganked: true }), base, null), true);
  assert.strictEqual(m.isNotable(k({ total_value: 100000000 }), base, null), true);
  assert.strictEqual(m.isNotable(k({ total_value: 99999999 }), base, null), false);
  const near = new Map([[30000142, 2]]);
  assert.strictEqual(m.isNotable(k({}), base, near), true);
  assert.strictEqual(m.isNotable(k({ system_id: 1 }), base, near), false);
  assert.strictEqual(m.isNotable(k({}), { ...base, mode: "all" }, null), true);
  assert.strictEqual(m.isNotable(k({ ganked: true, total_value: 1e12 }), { ...base, mode: "off" }, near), false);
});

test("formatIsk", () => {
  assert.strictEqual(m.formatIsk(1.2e9), "1.2B");
  assert.strictEqual(m.formatIsk(340e6), "340M");
  assert.strictEqual(m.formatIsk(12500), "12.5k");
  assert.strictEqual(m.formatIsk(950), "950");
  assert.strictEqual(m.formatIsk(0), "0");
});

const sysById = new Map([[30000142, { id: 30000142, name: "Jita", security: 0.9459 }]]);

test("renderKillCard escapes names", () => {
  const k = kill({ victim: { character_id: 7, character_name: EVIL, corporation_id: 8, corporation_name: EVIL, alliance_id: 9, alliance_name: EVIL, ship_type_id: 587, ship_name: EVIL }, labels: [EVIL] });
  const html = m.renderKillCard(k, new Map([[30000142, { id: 30000142, name: EVIL, security: 0.5 }]]));
  assert.ok(!html.includes("<img"), html);
  assert.ok(html.includes("&lt;img"));
});

test("renderKillCard links by id in new tab", () => {
  const html = m.renderKillCard(kill(), sysById);
  for (const p of ["kill/1/", "character/7/", "corporation/8/", "alliance/9/", "system/30000142/"]) {
    assert.ok(html.includes(`href="https://zkillboard.com/${p}"`), p);
  }
  const links = html.match(/<a [^>]*>/g);
  assert.ok(links.length >= 5);
  for (const a of links) assert.ok(a.includes('target="_blank"') && a.includes('rel="noopener"'), a);
  assert.ok(html.includes("Rifter") && html.includes("Vic") && html.includes("Corp") && html.includes("Ally"));
  assert.ok(html.includes("Jita") && html.includes("0.9"));
  assert.ok(html.includes("1.2B"));
  assert.ok(html.includes("ganked"));
  assert.ok(!/pilot/i.test(html));
});

test("renderKillCard falls back for missing victim info", () => {
  const html = m.renderKillCard(kill({ victim: { ship_type_id: 587, character_id: 7 }, labels: [] }), new Map());
  assert.ok(html.includes("Type 587"));
  assert.ok(html.includes("Capsuleer 7"));
  assert.ok(html.includes("30000142"));
  const bare = m.renderKillCard(kill({ victim: {} }), new Map());
  assert.ok(!bare.includes("character/"));
});

test("renderKillCard names the region after the system", () => {
  const html = m.renderKillCard(kill({ region_name: "The Forge" }), sysById);
  assert.match(html, /system\/30000142\/[^]*0\.9<\/span> &middot; The Forge &middot; 3 attackers/);
  assert.ok(!m.renderKillCard(kill({ region_name: EVIL }), sysById).includes("<img"));
  assert.ok(!m.renderKillCard(kill(), sysById).includes("undefined"));
});

test("loadSettings defaults", () => {
  const defaults = { window: "1h", mode: "notable", minValue: 100000000, nearSystem: null, nearJumps: 5, showWormholes: true };
  assert.deepStrictEqual({ ...m.loadSettings({ getItem: () => null, setItem() {} }) }, defaults);
  assert.deepStrictEqual({ ...m.loadSettings({ getItem: () => "{not json", setItem() {} }) }, defaults);
  assert.deepStrictEqual({ ...m.loadSettings({ getItem: () => "null", setItem() {} }) }, defaults);
  const mem = {};
  const store = { getItem: (k) => (k in mem ? mem[k] : null), setItem: (k, v) => { mem[k] = v; } };
  m.saveSettings(store, { ...defaults, window: "6h", nearSystem: 30000142 });
  assert.ok("map-settings" in mem);
  const got = m.loadSettings(store);
  assert.strictEqual(got.window, "6h");
  assert.strictEqual(got.nearSystem, 30000142);
  assert.strictEqual(got.minValue, 100000000);
  mem["map-settings"] = JSON.stringify({ mode: "all" });
  assert.strictEqual(m.loadSettings(store).nearJumps, 5);
});

function recentOf(k, over = {}) {
  return { killmail_id: k.killmail_id, system_id: k.system_id, time: k.time, ganked: !!k.ganked, ...over };
}

test("seedHeat: a kill only in the server's recent list is a repeat, not new", () => {
  const st = m.newHeatState();
  const k = kill({ killmail_id: 7, ganked: false, labels: [] });
  m.seedHeat(st, { since: new Date(NOW - HOUR).toISOString(), recent_since: new Date(NOW - HOUR).toISOString(), systems: [{ system_id: 30000142, kills: 1, ganks: 0 }], recent: [recentOf(k)] }, NOW);
  assert.deepStrictEqual({ ...m.mergeKill(st, k, NOW) }, { isNew: false, becameGank: false });
  // the gank label arriving late is an upgrade of a counted kill
  assert.deepStrictEqual({ ...m.mergeKill(st, kill({ killmail_id: 7 }), NOW) }, { isNew: false, becameGank: true });
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 1, ganks: 1 });
  m.ageOut(st, NOW + 2 * HOUR, HOUR);
  assert.ok(!st.counts.has(30000142), "recent-seeded kills age out of the counts");
});

test("seedHeat: a live kill that arrived after the server query is counted, not lost", () => {
  const st = m.newHeatState();
  const late = kill({ killmail_id: 8, ganked: false, time: new Date(NOW - 30 * 1000).toISOString() });
  m.mergeKill(st, late, NOW);
  // the response was computed before kill 8 existed: counts and recent lack it
  m.seedHeat(st, { since: new Date(NOW - HOUR).toISOString(), recent_since: new Date(NOW - HOUR).toISOString(), systems: [{ system_id: 30000142, kills: 2, ganks: 0 }], recent: [] }, NOW);
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 3, ganks: 0 });
  assert.deepStrictEqual({ ...m.mergeKill(st, late, NOW) }, { isNew: false, becameGank: false });
  m.ageOut(st, NOW + 2 * HOUR, HOUR);
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 2, ganks: 0 });
});

test("seedHeat: a known kill older than the recent list but inside a long window is already counted", () => {
  const st = m.newHeatState();
  const old = kill({ killmail_id: 9, ganked: false, time: new Date(NOW - 3 * HOUR).toISOString() });
  m.mergeKill(st, old, NOW - 3 * HOUR);
  m.seedHeat(st, { since: new Date(NOW - 6 * HOUR).toISOString(), recent_since: new Date(NOW - HOUR).toISOString(), systems: [{ system_id: 30000142, kills: 5, ganks: 0 }], recent: [] }, NOW);
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 5, ganks: 0 });
  m.ageOut(st, NOW + 4 * HOUR, 6 * HOUR);
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 4, ganks: 0 });
});

test("seedHeat keeps ids so a redelivery is not double counted", () => {
  const st = m.newHeatState();
  const plain = kill({ killmail_id: 42, ganked: false, labels: [] });
  m.mergeKill(st, plain, NOW);
  m.seedHeat(st, { since: new Date(NOW - HOUR).toISOString(), systems: [{ system_id: 30000142, kills: 1, ganks: 0 }], recent: [recentOf(plain)] }, NOW);
  assert.deepStrictEqual({ ...m.mergeKill(st, plain, NOW) }, { isNew: false, becameGank: false });
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 1, ganks: 0 });
  assert.deepStrictEqual({ ...m.mergeKill(st, kill({ killmail_id: 42 }), NOW) }, { isNew: false, becameGank: true });
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 1, ganks: 1 });
});

test("seedHeat: kills older than the seed window are not subtracted", () => {
  const st = m.newHeatState();
  m.mergeKill(st, kill({ killmail_id: 1, ganked: false, time: new Date(NOW - 90 * 60000).toISOString() }), NOW);
  m.seedHeat(st, { since: new Date(NOW - HOUR).toISOString(), systems: [{ system_id: 30000142, kills: 3, ganks: 0 }] }, NOW);
  m.ageOut(st, NOW, HOUR);
  assert.ok(!st.kills.has(1));
  assert.deepStrictEqual({ ...st.counts.get(30000142) }, { kills: 3, ganks: 0 });
  m.mergeKill(st, kill({ killmail_id: 2, ganked: false, time: new Date(NOW - 90 * 60000).toISOString() }), NOW);
  m.seedHeat(st, { since: new Date(NOW - HOUR).toISOString(), systems: [] }, NOW + 25 * HOUR);
  assert.strictEqual(st.kills.size, 0, "pruned after 24h");
});

test("formatIsk promotes to the next unit at 1000", () => {
  assert.strictEqual(m.formatIsk(999999), "1M");
  assert.strictEqual(m.formatIsk(999.9e6), "1B");
  assert.strictEqual(m.formatIsk(999.4e6), "999M");
});

test("nearestSystem picks the closest dot within the radius", () => {
  const view = { scale: 1, ox: 0, oy: 0, flipY: false };
  const systems = [{ id: 1, x: 10, y: 10 }, { id: 2, x: 20, y: 10 }, { id: 3, x: 100, y: 100 }];
  assert.strictEqual(m.nearestSystem(view, systems, 14, 10, 8).id, 1);
  assert.strictEqual(m.nearestSystem(view, systems, 16, 11, 8).id, 2);
  assert.strictEqual(m.nearestSystem(view, systems, 60, 60, 8), null);
  assert.strictEqual(m.nearestSystem(view, systems, 108, 100, 8).id, 3, "exactly 8 px away still hits");
  const flipped = { scale: 2, ox: 0, oy: 300, flipY: true };
  assert.strictEqual(m.nearestSystem(flipped, systems, 200, 100, 8).id, 3, "uses the view projection");
  assert.strictEqual(m.nearestSystem(view, [], 0, 0, 8), null);
});

test("regionCentroids averages each region's systems", () => {
  const got = m.regionCentroids([
    { region_id: 1, x: 0, y: 0 }, { region_id: 1, x: 10, y: 20 }, { region_id: 2, x: -5, y: 7 },
  ]);
  assert.strictEqual(got.size, 2);
  assert.deepStrictEqual({ ...got.get(1) }, { x: 5, y: 10 });
  assert.deepStrictEqual({ ...got.get(2) }, { x: -5, y: 7 });
});

test("centerOn puts a world point in the middle of the screen", () => {
  for (const flipY of [true, false]) {
    const view = { scale: 3, ox: 17, oy: -40, flipY };
    const c = m.centerOn(view, 12, -9, 800, 600);
    const [sx, sy] = m.toScreen(c, 12, -9);
    assert.ok(Math.abs(sx - 400) < 1e-9 && Math.abs(sy - 300) < 1e-9, flipY + ": " + sx + "," + sy);
    assert.strictEqual(c.scale, 3);
    assert.strictEqual(c.flipY, flipY);
  }
});

test("heatWindowMs", () => {
  assert.strictEqual(m.heatWindowMs("1h"), HOUR);
  assert.strictEqual(m.heatWindowMs("6h"), 6 * HOUR);
  assert.strictEqual(m.heatWindowMs("24h"), 24 * HOUR);
  assert.strictEqual(m.heatWindowMs("bogus"), HOUR, "unknown falls back to 1h");
});

test("shouldPop: new notable pops, repeats pop only on a first-time upgrade", () => {
  const base = { mode: "notable", minValue: 100000000 };
  const k = (o) => kill({ ganked: false, total_value: 1000, ...o });
  const pop = (prev, cur, merge, settings = base, near = null) => m.shouldPop(prev, cur, settings, near, merge);
  const NEW = { isNew: true, becameGank: false };
  const REPEAT = { isNew: false, becameGank: false };
  const GANK = { isNew: false, becameGank: true };
  assert.strictEqual(pop(null, k({ total_value: 2e8 }), NEW), true, "new notable");
  assert.strictEqual(pop(null, k({}), NEW), false, "new non-notable");
  assert.strictEqual(pop(k({ total_value: 2e8 }), k({ total_value: 2e8 }), REPEAT), false, "repeat");
  assert.strictEqual(pop(k({}), k({ ganked: true }), GANK), true, "became gank, was not notable");
  assert.strictEqual(pop(k({ total_value: 2e8 }), k({ total_value: 2e8, ganked: true }), GANK), false, "became gank, was already notable");
  assert.strictEqual(pop(k({}), k({ ganked: true }), GANK, { ...base, mode: "off" }), false, "off");
  assert.strictEqual(pop(k({ system_id: 5 }), k({ system_id: 5, ganked: true }), GANK, base, new Map([[5, 1]])), false, "was near");
});

test("mergeKill remembers the first-seen value for shouldPop", () => {
  const st = m.newHeatState();
  m.mergeKill(st, kill({ killmail_id: 9, ganked: false, total_value: 77 }), NOW);
  assert.strictEqual(st.kills.get(9).value, 77);
});

test("placeLabels puts a label right of its dot when free", () => {
  const out = m.placeLabels([{ id: 1, x: 100, y: 100, w: 40, h: 12 }], [{ id: 1, x: 100, y: 100 }], 5, 2);
  assert.deepStrictEqual(JSON.parse(JSON.stringify(out)), [{ id: 1, x: 105, y: 100, align: "left" }]);
});

test("placeLabels moves a clashing label to a free side, in priority order", () => {
  // 2 sits just below 1: its right-hand spot overlaps 1's label, so it goes left.
  const items = [{ id: 1, x: 100, y: 100, w: 40, h: 12 }, { id: 2, x: 100, y: 108, w: 40, h: 12 }];
  const out = m.placeLabels(items, items, 5, 2);
  assert.strictEqual(out.length, 2);
  assert.deepStrictEqual({ ...out[0] }, { id: 1, x: 105, y: 100, align: "left" });
  assert.deepStrictEqual({ ...out[1] }, { id: 2, x: 95, y: 108, align: "right" });
});

test("placeLabels skips a label with no free spot", () => {
  // Six labels on one dot: right, left, above and below fill up; the rest are skipped.
  const items = [1, 2, 3, 4, 5, 6].map((id) => ({ id, x: 100, y: 100, w: 40, h: 12 }));
  const out = m.placeLabels(items, [], 7, 2); // gap > half a label height, as on the page
  assert.deepStrictEqual(Array.from(out, (p) => p.id), [1, 2, 3, 4]);
  assert.deepStrictEqual(Array.from(out, (p) => p.align), ["left", "right", "center", "center"]);
});

test("placeLabels keeps labels off other systems' dots but not their own", () => {
  const items = [{ id: 1, x: 100, y: 100, w: 40, h: 12 }];
  // a dot sits where the right-hand label would go
  const out = m.placeLabels(items, [{ id: 1, x: 100, y: 100 }, { id: 2, x: 120, y: 100 }], 5, 2);
  assert.deepStrictEqual({ ...out[0] }, { id: 1, x: 95, y: 100, align: "right" });
});

test("wormhole class labels and groups", () => {
  const want = { 1: ["C1", "1"], 6: ["C6", "6"], 12: ["Thera", "12"], 13: ["Shattered", "13"], 14: ["Drifter", "drifter"], 18: ["Drifter", "drifter"], 99: ["Class 99", "99"] };
  for (const [cls, [label, group]] of Object.entries(want)) {
    assert.strictEqual(m.whLabel(Number(cls)), label, cls);
    assert.strictEqual(m.whGroup(Number(cls)), group, cls);
  }
  assert.notStrictEqual(m.whColor(1), m.whColor(5));
  assert.strictEqual(m.whColor(14), m.whColor(17));
});

test("layoutWormholes places class blocks of region clouds right of known space", () => {
  const k1 = { id: 1, name: "A", x: 0, y: 0 };
  const k2 = { id: 2, name: "B", x: 300, y: 100 };
  const wh = [
    { id: 31000001, name: "J2", class: 1, region_id: 11000001, x: 0, y: 0 },
    { id: 31000002, name: "J1", class: 1, region_id: 11000001, x: 0, y: 0 },
    { id: 31000005, name: "J5", class: 1, region_id: 11000002, x: 0, y: 0 },
    { id: 31000003, name: "J3", class: 5, region_id: 11000020, x: 0, y: 0 },
    { id: 31000004, name: "J4", class: 14, region_id: 11000033, x: 0, y: 0 },
  ];
  const { headings, clouds } = m.layoutWormholes([k1, k2, ...wh]);
  assert.deepStrictEqual(plain(headings.map((h) => h.label)), ["C1", "C5", "Drifter"]);
  assert.deepStrictEqual(plain(clouds.map((c) => c.regionId)), [11000001, 11000002, 11000020, 11000033]);
  assert.strictEqual(clouds[0].color, m.whColor(1), "clouds keep the class colour");
  assert.strictEqual(clouds[2].color, m.whColor(5));
  assert.deepStrictEqual([k1.x, k1.y, k2.x, k2.y], [0, 0, 300, 100], "known space untouched");
  for (const s of wh) assert.ok(s.x > 300, s.name + " x " + s.x);
  const points = new Set(wh.map((s) => s.x + "," + s.y));
  assert.strictEqual(points.size, wh.length, "no two wormholes share a point");
  // every system lies inside its region's cloud
  const byRegion = new Map(clouds.map((c) => [c.regionId, c]));
  for (const s of wh) {
    const c = byRegion.get(s.region_id);
    assert.ok(Math.hypot(s.x - c.x, s.y - c.y) <= c.r, s.name + " outside its cloud");
  }
  // clouds do not overlap
  for (let i = 0; i < clouds.length; i++) {
    for (let j = i + 1; j < clouds.length; j++) {
      const a = clouds[i], b = clouds[j];
      assert.ok(Math.hypot(a.x - b.x, a.y - b.y) > a.r + b.r, a.regionId + " overlaps " + b.regionId);
    }
  }
  for (const h of headings) assert.ok(h.x > 300 && typeof h.color === "string");
  // the same input lays out the same way
  const again = wh.map((s) => ({ ...s }));
  m.layoutWormholes([k1, k2, ...again]);
  assert.deepStrictEqual(again.map((s) => [s.x, s.y]), wh.map((s) => [s.x, s.y]));
});

test("a big region cloud keeps its systems apart", () => {
  const k = [{ id: 1, name: "A", x: 0, y: 0 }, { id: 2, name: "B", x: 1800, y: 0 }];
  const wh = Array.from({ length: 120 }, (_, i) => ({ id: 31000000 + i, name: "J" + String(i).padStart(3, "0"), class: 3, region_id: 11000010, x: 0, y: 0 }));
  const { clouds } = m.layoutWormholes([...k, ...wh]);
  const cell = m.whCellSize([...k, ...wh]);
  let closest = Infinity;
  for (let i = 0; i < wh.length; i++) {
    for (let j = i + 1; j < wh.length; j++) closest = Math.min(closest, Math.hypot(wh[i].x - wh[j].x, wh[i].y - wh[j].y));
  }
  assert.ok(closest > 0.5 * cell, "closest pair " + closest / cell + " cells");
  assert.ok(clouds[0].r < 10 * cell, "radius " + clouds[0].r / cell + " cells");
});

test("layoutWormholes with no wormholes returns nothing", () => {
  const out = m.layoutWormholes([{ id: 1, name: "A", x: 0, y: 0 }]);
  assert.strictEqual(out.headings.length + out.clouds.length, 0);
});

test("renderKillCard shows the wormhole class, not security", () => {
  const k = kill({ system_id: 31000003 });
  const html = m.renderKillCard(k, new Map([[31000003, { id: 31000003, name: "J3", security: -0.99, class: 5 }]]));
  assert.ok(html.includes(">C5<"), html);
  assert.ok(!html.includes("-1.0"), html);
});

test("wormhole visibility, popups and Near", () => {
  const ks = { id: 1, class: undefined };
  const wh = { id: 31000001, class: 3 };
  assert.deepStrictEqual(plain(m.visibleSystems([ks, wh], true)), plain([ks, wh]));
  assert.deepStrictEqual(plain(m.visibleSystems([ks, wh], false)), plain([ks]));
  assert.strictEqual(m.shouldShowKill(wh, { showWormholes: false }), false);
  assert.strictEqual(m.shouldShowKill(wh, { showWormholes: true }), true);
  assert.strictEqual(m.shouldShowKill(ks, { showWormholes: false }), true);
  assert.strictEqual(m.nearCandidate(ks), true);
  assert.strictEqual(m.nearCandidate(wh), false);
  assert.strictEqual(m.loadSettings({ getItem: () => null }).showWormholes, true);
  assert.strictEqual(m.loadSettings({ getItem: () => '{"showWormholes":false}' }).showWormholes, false);
});

test("knownSpace leaves out wormholes", () => {
  assert.deepStrictEqual(plain(m.knownSpace([{ id: 1 }, { id: 2, class: 4 }])), [{ id: 1 }]);
});

test("findSystems: prefix matches first, then contains, capped", () => {
  const sys = ["Jita", "Perimeter", "Ajita", "jitaX", "Amarr", "Dodixie"].map((name, i) => ({ id: i + 1, name }));
  assert.deepStrictEqual(plain(m.findSystems(sys, "jita").map((s) => s.name)), ["Jita", "jitaX", "Ajita"]);
  assert.deepStrictEqual(plain(m.findSystems(sys, "  JITA ").map((s) => s.name)), ["Jita", "jitaX", "Ajita"]);
  assert.strictEqual(m.findSystems(sys, "").length, 0);
  assert.strictEqual(m.findSystems(sys, "   ").length, 0);
  assert.strictEqual(m.findSystems(sys, "zzz").length, 0);
  assert.strictEqual(m.findSystems(sys, "a", 2).length, 2);
  const many = Array.from({ length: 30 }, (_, i) => ({ id: i, name: "J1" + String(i).padStart(5, "0") }));
  assert.strictEqual(m.findSystems(many, "J1").length, 10);
});

test("findTarget turns wormholes on only when needed", () => {
  assert.strictEqual(m.findTarget({ class: 5 }, { showWormholes: false }).showWormholes, true);
  assert.strictEqual(m.findTarget({ class: 5 }, { showWormholes: true }).showWormholes, true);
  assert.strictEqual(m.findTarget({}, { showWormholes: false }).showWormholes, false);
});

const HIST = {
  from: "2026-12-01", to: "2026-12-03", step: "hour", start: "2026-12-01T00:00:00Z", steps: 72,
  systems: [{ system_id: 1, kills: 300, ganks: 10 }, { system_id: 2, kills: 3, ganks: 0 }],
  frames: Array.from({ length: 72 }, (_, i) => (i === 14 ? { s: [1, 2], k: [40, 1], g: [2, 0] } : { s: [], k: [], g: [] })),
};

test("historyPreset ranges end today", () => {
  assert.deepStrictEqual(plain(m.historyPreset("7d", "2026-12-16")), { from: "2026-12-10", to: "2026-12-16" });
  assert.deepStrictEqual(plain(m.historyPreset("30d", "2026-12-16")), { from: "2026-11-17", to: "2026-12-16" });
  assert.deepStrictEqual(plain(m.historyPreset("year", "2026-12-16")), { from: "2025-12-17", to: "2026-12-16" });
  assert.deepStrictEqual(plain(m.historyPreset("7d", "2026-03-02")), { from: "2026-02-24", to: "2026-03-02" });
});

test("frameCounts gives totals or one step", () => {
  const tot = m.frameCounts(HIST, -1);
  assert.deepStrictEqual(plain([...tot.entries()]), [[1, { kills: 300, ganks: 10 }], [2, { kills: 3, ganks: 0 }]]);
  const f = m.frameCounts(HIST, 14);
  assert.deepStrictEqual(plain(f.get(1)), { kills: 40, ganks: 2 });
  assert.strictEqual(m.frameCounts(HIST, 0).size, 0);
  assert.strictEqual(m.frameCounts({ systems: [], frames: [] }, -1).size, 0);
  assert.strictEqual(m.frameCounts(HIST, 999).size, 0);
});

test("historyScale caps the hottest system and keeps frames comparable", () => {
  const capped = m.historyScale(HIST, -1);
  assert.ok(Math.abs(m.heatLevel(300, 10) * capped - 8) < 1e-9);
  const frameScale = m.historyScale(HIST, 3);
  assert.strictEqual(frameScale, m.historyScale(HIST, 14), "one scale for every frame");
  assert.ok(m.heatLevel(40, 2) * frameScale <= 8 + 1e-9);
  assert.strictEqual(m.historyScale({ systems: [{ system_id: 1, kills: 2, ganks: 0 }], frames: [] }, -1), 1, "never scales up");
  assert.strictEqual(m.historyScale({ systems: [], frames: [] }, -1), 1);
});

test("stepLabel", () => {
  assert.strictEqual(m.stepLabel(HIST, -1), "Total 2026-12-01 – 2026-12-03");
  assert.strictEqual(m.stepLabel(HIST, 14), "2026-12-01 14:00 UTC");
  assert.strictEqual(m.stepLabel(HIST, 25), "2026-12-02 01:00 UTC");
  assert.strictEqual(m.stepLabel({ ...HIST, step: "day", start: "2026-11-01T00:00:00Z" }, 3), "2026-11-04");
  assert.strictEqual(m.stepLabel({ ...HIST, from: "2026-12-05", to: "2026-12-05" }, -1), "Total 2026-12-05");
});

test("historyFilterQuery splits corporations and alliances", () => {
  assert.strictEqual(m.historyFilterQuery([], true), "");
  const who = [{ id: 1, kind: "corporation" }, { id: 99, kind: "alliance" }, { id: 2, kind: "corporation" }];
  assert.strictEqual(m.historyFilterQuery(who, false), "&corp=1,2&alliance=99");
  assert.strictEqual(m.historyFilterQuery(who, true), "&corp=1,2&alliance=99&between=1");
  // between needs two or more
  assert.strictEqual(m.historyFilterQuery([{ id: 99, kind: "alliance" }], true), "&alliance=99");
  // unknown kinds and bad IDs are dropped
  assert.strictEqual(m.historyFilterQuery([{ id: 5, kind: "character" }, { id: "x", kind: "alliance" }], true), "");
});

test("whoOptions tells apart a corporation and an alliance with one name", () => {
  const opts = plain(m.whoOptions([
    { id: 1, name: "Goon", kind: "alliance" },
    { id: 2, name: "goon", kind: "corporation" },
    { id: 3, name: "Goonswarm Federation", kind: "alliance" },
  ]));
  assert.deepStrictEqual(opts.map((o) => o.value), ["Goon (alliance)", "goon (corporation)", "Goonswarm Federation"]);
  assert.deepStrictEqual(opts.map((o) => o.label), ["Alliance", "Corporation", "Alliance"]);
  assert.strictEqual(opts[2].entity.id, 3);
});

test("whCellSize is a fixed fraction of known space's width", () => {
  const k1 = { name: "A", x: 0, y: 0 }, k2 = { name: "B", x: 1800, y: 900 };
  assert.strictEqual(m.whCellSize([k1, k2, { name: "J1", class: 1, x: 5000, y: 0 }]), 10);
  assert.strictEqual(m.whCellSize([]), 1 / 180);
});

test("regionShape keeps a region's real shape, about a cell apart", () => {
  const cell = 10;
  // two clumps far apart (real units are huge), plus a far stray
  const list = [];
  for (let i = 0; i < 20; i++) list.push({ id: i + 1, x: 1e16 + (i % 5) * 1e14, y: 5e15 + Math.floor(i / 5) * 1e14 });
  for (let i = 0; i < 20; i++) list.push({ id: i + 21, x: 3e16 + (i % 5) * 1e14, y: 5e15 + Math.floor(i / 5) * 1e14 });
  list.push({ id: 99, x: 9e17, y: 5e15 });
  const pts = m.regionShape(list, cell);
  assert.strictEqual(pts.length, list.length);
  // the two clumps stay apart, left and right
  const left = pts.slice(0, 20), right = pts.slice(20, 40);
  const avg = (ps) => ps.reduce((a, p) => a + p[0], 0) / ps.length;
  assert.ok(avg(left) < avg(right) - 2 * cell, "clumps " + avg(left) + " " + avg(right));
  // no two systems on top of each other
  let closest = Infinity;
  for (let i = 0; i < pts.length; i++) for (let j = i + 1; j < pts.length; j++) closest = Math.min(closest, Math.hypot(pts[i][0] - pts[j][0], pts[i][1] - pts[j][1]));
  assert.ok(closest > 0.5 * cell, "closest " + closest);
  // the stray is pulled in
  const reach = Math.max(...pts.slice(0, 40).map((p) => Math.hypot(...p)));
  assert.ok(Math.hypot(...pts[40]) <= reach * 5, "stray " + Math.hypot(...pts[40]));
  // the same input, the same shape
  assert.deepStrictEqual(plain(m.regionShape(list, cell)), plain(pts));
});

test("regionShape falls back to a spiral without positions", () => {
  const list = [{ id: 1, x: 0, y: 0 }, { id: 2, x: 0, y: 0 }, { id: 3, x: 0, y: 0 }];
  const pts = m.regionShape(list, 10);
  assert.strictEqual(new Set(pts.map((p) => p.join())).size, 3);
  for (const p of pts) assert.ok(Math.hypot(...p) < 20);
});

test("layoutWormholes keeps a region split across class groups apart", () => {
  const k = [{ id: 1, name: "A", x: 0, y: 0 }, { id: 2, name: "B", x: 1800, y: 0 }];
  // region 11000001 is C5, but three of its systems carry their own class 13
  const wh = [];
  for (let i = 0; i < 5; i++) wh.push({ id: 31000000 + i, name: "J5" + i, class: 5, region_id: 11000001, x: 1e16 + i * 3e14, y: 2e16 + (i % 2) * 3e14 });
  for (let i = 0; i < 3; i++) wh.push({ id: 31000100 + i, name: "J13" + i, class: 13, region_id: 11000001, x: 5e16 + i * 3e14, y: 2e16 });
  const { headings, clouds } = m.layoutWormholes([...k, ...wh]);
  assert.deepStrictEqual(plain(headings.map((h) => h.label)), ["C5", "Shattered"]);
  assert.strictEqual(clouds.length, 2);
  for (const s of wh) assert.ok(Number.isFinite(s.x) && Number.isFinite(s.y), s.name);
  assert.strictEqual(new Set(wh.map((s) => s.x + "," + s.y)).size, wh.length);
});

test("regionShape keeps the shape when a few systems have no position", () => {
  const cell = 10;
  const list = [];
  for (let i = 0; i < 12; i++) list.push({ id: i + 1, x: 1e16 + (i % 4) * 1e15, y: 1e16 + Math.floor(i / 4) * 1e15 });
  list.push({ id: 50, x: 0, y: 0 }); // no position (Thera-like)
  const pts = m.regionShape(list, cell);
  // the positioned ones keep their grid: a row runs left to right
  assert.ok(pts[0][0] < pts[1][0] && pts[1][0] < pts[2][0] && pts[2][0] < pts[3][0], JSON.stringify(plain(pts.slice(0, 4))));
  let closest = Infinity;
  for (let i = 0; i < pts.length; i++) for (let j = i + 1; j < pts.length; j++) closest = Math.min(closest, Math.hypot(pts[i][0] - pts[j][0], pts[i][1] - pts[j][1]));
  assert.ok(closest >= 0.75 * 1.1 * cell * 0.99, "closest " + closest);
});

test("regionShape keeps far strays in order and apart", () => {
  const cell = 10;
  const list = [];
  for (let i = 0; i < 16; i++) list.push({ id: i + 1, x: (i % 4) * 1e15, y: Math.floor(i / 4) * 1e15 });
  for (let i = 0; i < 4; i++) list.push({ id: 100 + i, x: 1e18 * (i + 1), y: 0 }); // far, one direction
  const pts = m.regionShape(list, cell);
  const far = pts.slice(16).map((p) => p[0]);
  // pulled in close together, so nudging may swap neighbours, but the
  // farthest stays farther out than the nearest
  assert.ok(far[far.length - 1] > far[0], "order " + far);
  const body = Math.max(...pts.slice(0, 16).map((p) => Math.hypot(...p)));
  for (const x of far) assert.ok(x < 10 * body, "pulled in " + x);
  let closest = Infinity;
  for (let i = 0; i < pts.length; i++) for (let j = i + 1; j < pts.length; j++) closest = Math.min(closest, Math.hypot(pts[i][0] - pts[j][0], pts[i][1] - pts[j][1]));
  assert.ok(closest >= 0.75 * 1.1 * cell * 0.99, "closest " + closest);
});

test("glows covers wormholes with heat when they are shown", () => {
  const wh = { id: 31000001, class: 5 };
  const ks = { id: 30000142 };
  assert.strictEqual(m.glows(wh, 2, { showWormholes: true }), true);
  assert.strictEqual(m.glows(ks, 2, { showWormholes: false }), true);
  assert.strictEqual(m.glows(wh, 2, { showWormholes: false }), false);
  assert.strictEqual(m.glows(wh, 0, { showWormholes: true }), false);
  assert.strictEqual(m.glows(undefined, 2, { showWormholes: true }), false);
});

test("shelfPack fills rows up to the width and centres them", () => {
  const items = [3, 3, 3, 5].map((w) => ({ w, dx: -1, dy: -1 }));
  const out = plain(m.shelfPack(items, (it) => it.w, () => 2, 7));
  // rows [3, 3], [3], [5]: each centred on the widest (6)
  assert.deepStrictEqual(out, { w: 6, h: 6 });
  assert.deepStrictEqual(items.map((it) => [it.dx, it.dy]), [[0, 0], [3, 0], [1.5, 2], [0.5, 4]]);
  // an item wider than the row gets a row of its own
  const wide = [{ w: 10, dx: 0, dy: 0 }, { w: 2, dx: 0, dy: 0 }];
  assert.deepStrictEqual(plain(m.shelfPack(wide, (it) => it.w, () => 1, 4)), { w: 10, h: 2 });
  assert.strictEqual(wide[1].dx, 4, "centred under the wide one");
});

test("layoutWormholes blocks do not overlap and small ones leave room for headings", () => {
  const k = [{ id: 1, name: "A", x: 0, y: 0 }, { id: 2, name: "B", x: 1800, y: 900 }];
  const plan = { 1: [80, 90, 100], 2: [70, 75], 5: [95, 85, 90, 100], 12: [1], 13: [25], 14: [1] };
  const wh = [];
  let id = 31000000, rid = 11000000;
  for (const [cls, regions] of Object.entries(plan)) for (const n of regions) { rid++; for (let i = 0; i < n; i++) wh.push({ id: id++, name: "J" + id, class: Number(cls), region_id: rid, x: 0, y: 0 }); }
  const { headings, clouds } = m.layoutWormholes([...k, ...wh]);
  const cell = m.whCellSize([...k, ...wh]);
  for (let i = 0; i < clouds.length; i++) for (let j = i + 1; j < clouds.length; j++) {
    const a = clouds[i], b = clouds[j];
    assert.ok(Math.hypot(a.x - b.x, a.y - b.y) > a.r + b.r, a.regionId + " overlaps " + b.regionId);
  }
  // headings on one row are at least the minimum block width apart
  for (let i = 0; i < headings.length; i++) for (let j = i + 1; j < headings.length; j++) {
    const a = headings[i], b = headings[j];
    if (Math.abs(a.y - b.y) < 1e-6) assert.ok(Math.abs(a.x - b.x) >= 26 * cell - 1e-6, a.label + " / " + b.label);
  }
});

test("labelInfo gives zKill labels readable text and a description", () => {
  const text = (l) => m.labelInfo(l).text;
  assert.strictEqual(text("tz:au"), "AU TZ");
  assert.strictEqual(text("tz:usw"), "US West TZ");
  assert.strictEqual(text("cat:6"), "Ship");
  assert.strictEqual(text("cat:999"), "Category 999");
  assert.strictEqual(text("#:1"), "1 attacker");
  assert.strictEqual(text("#:100+"), "100+ attackers");
  assert.strictEqual(text("PVP"), "PvP");
  assert.strictEqual(text("loc:highsec"), "Highsec");
  assert.strictEqual(text("isk:under1b"), "< 1B ISK");
  assert.strictEqual(text("isk:10b+"), "10B+ ISK");
  assert.strictEqual(text("fw:amarr"), "FW Amarr");
  assert.strictEqual(text("ganked"), "Ganked");
  assert.strictEqual(text("weird"), "weird");
  assert.strictEqual(m.labelInfo("cat:46").desc, "The victim was an orbital (item category 46)");
  // Names on Object.prototype are not labels it knows.
  assert.strictEqual(text("constructor"), "constructor");
  assert.strictEqual(text("tz:constructor"), "CONSTRUCTOR TZ");
  for (const l of ["tz:eu", "cat:65", "#:5+", "npc", "solo", "padding", "awox", "loc:w-space", "weird"]) {
    assert.ok(m.labelInfo(l).desc.length > 0, l);
  }
});

test("kill card chips show readable labels with a tooltip", () => {
  const html = m.renderKillCard(kill({ labels: ["tz:au", "loc:highsec"] }), new Map());
  assert.match(html, /<span class="chip" title="Happened during AU prime time">AU TZ<\/span>/);
  assert.match(html, /<span class="chip" title="Happened in highsec \(0.5 to 1.0\)">Highsec<\/span>/);
});

test("clickRadius is larger for a finger than a mouse", () => {
  assert.strictEqual(m.clickRadius(false), 8);
  assert.strictEqual(m.clickRadius(true), 20);
});

// ---------- war mode ----------

test("warView shows every war system, between the whole map and a close-up", () => {
  const all = [{ x: 0, y: 0 }, { x: 1000, y: 600 }];
  const v = m.makeView(all, 1000, 600);
  const fit = v.scale;
  for (const war of [
    [{ x: 100, y: 100 }, { x: 140, y: 110 }, { x: 120, y: 90 }],
    [{ x: 0, y: 0 }, { x: 1000, y: 600 }], // as wide as the map
    [{ x: 500, y: 100 }, { x: 500, y: 500 }], // a line
    [{ x: 100, y: 100 }, { x: 100.001, y: 100 }], // all but touching
  ]) {
    const got = m.warView(v, war, 1000, 600, fit);
    assert.ok(got.scale >= fit && got.scale <= fit * 30, "scale " + got.scale / fit);
    for (const s of war) {
      const [sx, sy] = m.toScreen(got, s.x, s.y);
      assert.ok(sx >= 0 && sx <= 1000 && sy >= 0 && sy <= 600, `${s.x},${s.y} at ${sx},${sy}`);
    }
  }
});

test("warView centres a single system and leaves the view alone without any", () => {
  const v = m.makeView([{ x: 0, y: 0 }, { x: 1000, y: 600 }], 1000, 600);
  const [sx, sy] = m.toScreen(m.warView(v, [{ x: 250, y: 400 }], 1000, 600, v.scale), 250, 400);
  assert.ok(Math.abs(sx - 500) < 1e-6 && Math.abs(sy - 300) < 1e-6, `${sx},${sy}`);
  assert.strictEqual(m.warView(v, [], 1000, 600, v.scale), v);
});

test("warPopSettings pops every war kill unless popups are off", () => {
  const s = { mode: "notable", minValue: 1e8 };
  assert.strictEqual(m.warPopSettings(s, true).mode, "all");
  assert.strictEqual(s.mode, "notable");
  assert.strictEqual(m.warPopSettings({ ...s, mode: "off" }, true).mode, "off");
  assert.strictEqual(m.warPopSettings(s, false), s);
});

/** The map page with two known systems, Tama (war) and Jita, on stub elements. */
function warMap() {
  const els = {};
  const box = { width: 1000, height: 600 };
  const popped = [];
  const el = (id) => (els[id] ||= {
    id, value: "", hidden: false, checked: false, innerHTML: "", textContent: "", children: [], dataset: {},
    prepend(x) { popped.push(x); }, setAttribute() {}, addEventListener() {}, getBoundingClientRect: () => ({ ...box }),
  });
  const ctx = loadPage(["common.js", "war.js", "map.js"], {
    document: { body: { dataset: {} }, getElementById: el, querySelectorAll: () => [], addEventListener() {}, createElement: () => el("new" + Math.random()) },
    setTimeout: () => 0, clearTimeout() {}, clearInterval() {}, requestAnimationFrame: () => 1, performance: { now: () => 0 },
  });
  const state = require("node:vm").runInContext("mapState", ctx);
  ctx.sizeMapCanvas();
  ctx.initMapData({
    systems: [{ id: 30002813, name: "Tama", security: 0.3, region_id: 1, x: 10, y: 10 }, { id: 30000142, name: "Jita", security: 0.9, region_id: 1, x: 900, y: 500 }],
    regions: [], gates: [],
  });
  return { ctx, state, popped, box };
}
const TAMA_WAR = { on: true, mainId: 30002813, jumps: 0, systems: [{ id: 30002813, name: "Tama", security: 0.3 }] };

test("mapWarIds is only set for an active war on the Live map", () => {
  const p = warMap();
  assert.strictEqual(p.ctx.mapWarIds(), null);
  p.state.war = TAMA_WAR;
  assert.deepStrictEqual([...p.ctx.mapWarIds()], [30002813]);
  p.state.mode = "history";
  assert.strictEqual(p.ctx.mapWarIds(), null);
  p.state.mode = "live";
  p.state.war = { ...TAMA_WAR, on: false };
  assert.strictEqual(p.ctx.mapWarIds(), null);
  p.state.war = { on: true, mainId: 0, jumps: 1, systems: [] };
  assert.strictEqual(p.ctx.mapWarIds(), null);
});

test("in war mode only war kills ping and pop up, and all still count", () => {
  const p = warMap();
  p.ctx.setMapWar(TAMA_WAR);
  const at = new Date().toISOString();
  const cheap = { ganked: false, labels: [], total_value: 1, time: at };
  p.ctx.onMapKill(kill({ ...cheap, killmail_id: 1, system_id: 30000142, total_value: 9e12 }));
  assert.strictEqual(p.state.pings.length, 0);
  assert.strictEqual(p.popped.length, 0);
  p.ctx.onMapKill(kill({ ...cheap, killmail_id: 2, system_id: 30002813 }));
  assert.strictEqual(p.state.pings.length, 1);
  assert.strictEqual(p.popped.length, 1);
  assert.strictEqual(p.state.heat.counts.get(30000142).kills, 1);
  assert.strictEqual(p.state.settings.mode, "notable");
});

test("an open panel outside the war still gets its kills", () => {
  const p = warMap();
  p.ctx.setMapWar(TAMA_WAR);
  p.state.selected = p.state.sysById.get(30000142);
  p.ctx.onMapKill(kill({ killmail_id: 1, system_id: 30000142, time: new Date().toISOString() }));
  assert.strictEqual(p.state.panelKills.length, 1);
});

test("setMapWar flies to the war, drops outside pings, and refits when it ends", () => {
  const p = warMap();
  const whole = p.state.view.scale;
  p.ctx.addMapPing(30000142, false);
  p.ctx.addMapPing(30002813, false);
  p.ctx.setMapWar(TAMA_WAR);
  assert.ok(p.state.view.scale > whole);
  assert.deepStrictEqual(plain(p.state.pings.map((x) => x.systemId)), [30002813]);
  const view = p.state.view;
  p.ctx.setMapWar({ ...TAMA_WAR, jumps: 2 }); // the same area
  assert.strictEqual(p.state.view, view);
  p.ctx.setMapWar({ ...TAMA_WAR, on: false });
  assert.strictEqual(p.state.view.scale, whole);
});

test("a war set up in History leaves that view alone and shows once Live is back", () => {
  const p = warMap();
  p.state.hist.resp = { buckets: [] };
  p.state.mode = "history";
  const view = p.state.view;
  p.ctx.setMapWar(TAMA_WAR);
  assert.strictEqual(p.state.view, view);
  // opening the war bar takes height from the canvas
  p.box.height = 550;
  p.ctx.sizeMapCanvas();
  assert.ok(p.state.view.scale <= view.scale, "still the whole map");
  p.ctx.setMapMode("live");
  assert.ok(p.state.view.scale > view.scale);
});

test("a resized map keeps the war framed until the capsuleer moves it", () => {
  const p = warMap();
  const jita = { id: 30000142, name: "Jita", security: 0.9 };
  p.ctx.setMapWar({ ...TAMA_WAR, systems: [...TAMA_WAR.systems, jita] });
  const inside = () => p.state.systems.every((s) => {
    const [sx, sy] = p.ctx.toScreen(p.state.view, s.x, s.y);
    return sx >= 0 && sx <= p.box.width && sy >= 0 && sy <= p.box.height;
  });
  Object.assign(p.box, { width: 390, height: 300 });
  p.ctx.sizeMapCanvas();
  assert.ok(inside(), "framed after a resize");
  p.ctx.zoomMap(195, 150, 4);
  const scale = p.state.view.scale;
  Object.assign(p.box, { width: 400, height: 320 });
  p.ctx.sizeMapCanvas();
  assert.strictEqual(p.state.view.scale, scale);
});

const JITA_WAR = { on: true, mainId: 30000142, jumps: 0, systems: [{ id: 30000142, name: "Jita", security: 0.9 }] };

test("History shows the whole map, and Live frames the war again", () => {
  const p = warMap();
  const whole = p.state.view.scale;
  p.state.hist.resp = { buckets: [] };
  p.ctx.setMapWar(TAMA_WAR);
  const framed = p.state.view.scale;
  assert.ok(framed > whole);
  p.ctx.setMapMode("history");
  assert.strictEqual(p.state.view.scale, whole);
  p.ctx.setMapMode("live");
  assert.strictEqual(p.state.view.scale, framed);
});

test("a war changed in History drops the old area's pings once Live is back", () => {
  const p = warMap();
  p.state.hist.resp = { buckets: [] };
  p.ctx.setMapWar(TAMA_WAR);
  p.ctx.addMapPing(30002813, false);
  p.ctx.setMapMode("history");
  p.ctx.setMapWar(JITA_WAR);
  p.ctx.setMapMode("live");
  assert.strictEqual(p.state.pings.length, 0);
});

test("a new main system in the same area redraws the map", () => {
  const p = warMap();
  const both = [...TAMA_WAR.systems, ...JITA_WAR.systems];
  p.ctx.setMapWar({ ...TAMA_WAR, systems: both });
  p.state.layerDirty = false;
  p.ctx.setMapWar({ ...JITA_WAR, systems: both });
  assert.strictEqual(p.state.layerDirty, true);
});
