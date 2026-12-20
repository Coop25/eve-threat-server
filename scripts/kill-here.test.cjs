// Tests for kills in a live system (kill_here) and losses to CONCORD.
const test = require("node:test");
const assert = require("node:assert");
const vm = require("node:vm");
const { loadApp } = require("./app-source.cjs");

const app = loadApp();
const NOW = Date.parse("2026-12-20T12:00:00Z");
const SYS = 30002813;
const SETTINGS = { window: "90d", high_threat_kills: 3, high_threat_ganks: 1 };

function row(over = {}) {
  return { key: "bob", character_id: 1, name: "Bob", resolved: true, kills: 0, ganks: 0, last_kill: null, hunter: false, ganker: false, score: 0, level: "low", reasons: [], zkill_url: "https://zkillboard.com/character/1/", ...over };
}

function kill(id, over = {}) {
  return {
    killmail_id: id, time: "2026-12-20T11:58:00Z", victim_name: "Dorn <Vask>", ship_name: "Vexor", value: 1,
    killers: [{ character_id: 2, name: "Amy" }, { character_id: 3 }], killer_count: 5, zkill_url: "https://zkillboard.com/kill/" + id + "/", ...over,
  };
}

function card(level, over = {}) {
  return {
    system_id: SYS, system_name: "Tama", security: 0.3, space: "lowsec", rows: [row()], unresolved: [], scan: { id: 1, created_at: "2026-12-20T11:55:00Z" },
    result: { verdict: { level, headline: "Looks quiet", driving: [], reasons: [] }, groups: [] }, ...over,
  };
}

// liveApp has one card and the page wiring stubbed; beeps are counted.
function liveApp(c, sound) {
  const ctx = loadApp({ setTimeout: () => 1, clearTimeout() {} });
  const state = vm.runInContext("state", ctx);
  let beeps = 0;
  ctx.beep = () => { beeps++; };
  ctx.renderAll = () => {};
  state.settings = { alert_sound: sound };
  state.cards.set(SYS, c);
  const send = (k, quiet) => ctx.onKillHereEvent(JSON.stringify({ system_id: SYS, kill: k, quiet: Boolean(quiet) }));
  return { ctx, state, send, beeps: () => beeps };
}

test("a kill in a live system goes on the card, flashes and beeps once", () => {
  const { state, send, beeps } = liveApp(card("quiet"), true);
  send(kill(5));
  assert.deepStrictEqual(Array.from(state.cards.get(SYS).kills_here, (k) => k.killmail_id), [5]);
  assert.ok(state.alerts.has(SYS));
  assert.strictEqual(beeps(), 1);
  send(kill(5));
  assert.strictEqual(beeps(), 1, "the same kill alerts once");
});

test("with the sound off it still flashes; blues alone do neither", () => {
  const off = liveApp(card("quiet"), false);
  off.send(kill(5));
  assert.ok(off.state.alerts.has(SYS));
  assert.strictEqual(off.beeps(), 0);
  const blue = liveApp(card("quiet"), true);
  blue.send(kill(5), true);
  assert.strictEqual(blue.state.cards.get(SYS).kills_here.length, 1);
  assert.ok(!blue.state.alerts.has(SYS));
  assert.strictEqual(blue.beeps(), 0);
});

test("a kill alert outlives the re-score of a quiet system, until it is opened", () => {
  const { ctx, state, send } = liveApp(card("quiet"), true);
  send(kill(5));
  ctx.onCardDoneEvent(JSON.stringify({ system_id: SYS, verdict: { level: "quiet", headline: "h", driving: [], reasons: [] }, groups: [], unresolved: [], raised: false }));
  assert.ok(state.alerts.has(SYS));
  ctx.selectSystem(SYS);
  assert.ok(!state.alerts.has(SYS) && !state.alertKills.has(SYS));
});

test("the killers' own rows raising the card to danger do not alert again; others do", () => {
  const rows = (r) => JSON.stringify({ system_id: SYS, rows: [r], verdict: { level: "danger", headline: "h", driving: [], reasons: [] }, groups: [], scored: 2, total: 2, raised: true });
  const a = liveApp(card("quiet"), true);
  a.send(kill(5));
  a.ctx.onCardRowsEvent(rows(row({ key: "amy", character_id: 2, name: "Amy", level: "high" })));
  assert.strictEqual(a.beeps(), 1);
  assert.ok(a.state.alertKills.has(SYS), "the corner still names the kill");
  const b = liveApp(card("quiet"), true);
  b.send(kill(5));
  b.ctx.onCardRowsEvent(rows(row({ level: "high" })));
  assert.strictEqual(b.beeps(), 2);
  // Amy took part in an older kill, not in the one alerting.
  const c = liveApp(card("quiet"), true);
  c.send(kill(5));
  c.send(kill(6, { time: "2026-12-20T11:59:00Z", killers: [{ character_id: 1, name: "Bob" }] }));
  c.ctx.onCardRowsEvent(rows(row({ key: "amy", character_id: 2, name: "Amy", level: "high" })));
  assert.strictEqual(c.beeps(), 3);
});

test("a kill told just after its killers raised the card takes that alert over silently", () => {
  const amy = row({ key: "amy", character_id: 2, name: "Amy", level: "high" });
  const alertedAgo = (ms, killers, rose = amy) => {
    const a = liveApp(card("quiet", { rows: [rose === amy ? row() : amy] }), true);
    a.ctx.onCardRowsEvent(JSON.stringify({ system_id: SYS, rows: [rose], verdict: { level: "danger", headline: "h", driving: [], reasons: [] }, groups: [], scored: 2, total: 2, raised: true }));
    assert.strictEqual(a.beeps(), 1);
    a.state.alerts.set(SYS, Date.now() - ms);
    a.send(kill(5, { time: new Date(Date.now() - 30000).toISOString(), ...(killers ? { killers } : {}) }));
    assert.ok(a.state.alertKills.has(SYS));
    return a.beeps() - 1;
  };
  assert.strictEqual(alertedAgo(2000), 0);
  assert.strictEqual(alertedAgo(20000), 1, "an older alert");
  assert.strictEqual(alertedAgo(2000, [{ character_id: 9 }]), 1, "somebody else's kill");
  assert.strictEqual(alertedAgo(2000, null, row({ level: "high" })), 1, "Bob set the alert off; Amy, High all along, killed");
});

test("a danger alert that goes leaves nothing behind", () => {
  const { ctx, state } = liveApp(card("quiet"), true);
  ctx.onCardRowsEvent(JSON.stringify({ system_id: SYS, rows: [row({ level: "high" })], verdict: { level: "danger", headline: "h", driving: [], reasons: [] }, groups: [], scored: 1, total: 1, raised: true }));
  assert.strictEqual(state.alertRows.size, 1);
  ctx.dropDangerAlert(SYS);
  assert.strictEqual(state.alerts.size + state.alertRows.size, 0);
});

test("killers in a running scan's batch do not repeat the kill's alert", () => {
  const a = liveApp(card("quiet", { scanning: true, firstSight: true }), true);
  a.send(kill(5));
  a.ctx.onCardRowsEvent(JSON.stringify({ system_id: SYS, rows: [row({ key: "amy", character_id: 2, name: "Amy", level: "high" })], verdict: { level: "danger", headline: "h", driving: [], reasons: [] }, groups: [], scored: 1, total: 2, raised: false }));
  assert.strictEqual(a.beeps(), 1);
});

test("a kill in a system that is not shown is ignored", () => {
  const { ctx, state } = liveApp(card("quiet"), true);
  ctx.onKillHereEvent(JSON.stringify({ system_id: 9, kill: kill(5), quiet: false }));
  assert.strictEqual(state.alerts.size, 0);
});

test("a kill told before the system's first card alerts when that card opens", () => {
  for (const [on, ev] of [["onCardStartEvent", {}], ["onCardEvent", { raised: false }]]) {
    const { ctx, state, send, beeps } = liveApp(card("quiet"), true);
    state.cards.clear();
    send(kill(5));
    assert.strictEqual(beeps(), 0);
    const open = () => ctx[on](JSON.stringify({ system_id: SYS, card: card("quiet", { kills_here: [kill(5)], total: 1 }), scan: { id: 1 }, ...ev }));
    open();
    assert.strictEqual(beeps(), 1, on);
    assert.ok(state.alertKills.has(SYS));
    open();
    assert.strictEqual(beeps(), 1, on + ": once");
  }
});

test("several early kills: the newest listed one alerts, whatever the order", () => {
  const { ctx, state, send, beeps } = liveApp(card("quiet"), true);
  state.cards.clear();
  send(kill(6));
  send(kill(4)); // too old for the card's list
  ctx.onCardStartEvent(JSON.stringify({ system_id: SYS, card: card("quiet", { kills_here: [kill(6)], total: 1 }), scan: { id: 1 } }));
  assert.strictEqual(beeps(), 1);
  assert.strictEqual(state.alertKills.get(SYS).killmail_id, 6);
});

test("the next scan's card starts without killers who were not in a scan", () => {
  const prev = card("quiet", { rows: [row(), row({ key: "amy", character_id: 2, name: "Amy", seen: true })] });
  const next = app.applyStart(prev, { card: { system_id: SYS, total: 1, left: [] }, scan: { id: 2 } });
  assert.deepStrictEqual(Array.from(next.rows, (r) => r.key), ["bob"]);
});

test("the card keeps its newest 5 kills", () => {
  let c = card("quiet");
  for (let i = 1; i <= 7; i++) c = app.applyKillHere(c, kill(i, { time: new Date(NOW - (8 - i) * 60000).toISOString() }));
  assert.deepStrictEqual(Array.from(c.kills_here, (k) => k.killmail_id), [7, 6, 5, 4, 3]);
});

test("the corner alert and the notification name the kill", () => {
  const html = app.renderDangerAlerts([{ ...card("quiet"), alert_kill: kill(5) }]);
  assert.ok(html.includes("Kill in") && html.includes("Vexor destroyed") && html.includes("by Amy +4"), html);
  const n = app.notificationText({ ...card("quiet"), alert_kill: kill(5) }, "kill");
  assert.strictEqual(n.title, "Tama · KILL");
  assert.strictEqual(n.body, "Vexor destroyed by Amy +4");
});

test("killers are tagged and shown even when low threat is hidden", () => {
  const c = card("quiet", { rows: [row(), row({ key: "amy", character_id: 2, name: "Amy" })], kills_here: [kill(5)] });
  const html = app.renderDetail(c, { now: NOW, showLow: false, settings: SETTINGS, raised: new Map() });
  assert.ok(html.includes("note-kill") && html.includes("Dorn &lt;Vask&gt;") && html.includes("https://zkillboard.com/kill/5/"), html);
  assert.ok(html.includes('data-row="2"') && !html.includes('data-row="1"'), "Amy shows, Bob does not");
  assert.strictEqual((html.match(/>killed here<\/span>/g) || []).length, 1);
  assert.ok(html.includes("+1 more low-threat capsuleer"), html);
});

test("killers come first within their level", () => {
  const rows = [row({ score: 20 }), row({ key: "amy", character_id: 2, name: "Amy" }), row({ key: "cy", character_id: 4, name: "Cy", level: "high", score: 80 })];
  const html = app.renderDetail(card("danger", { rows, kills_here: [kill(5)] }), { now: NOW, showLow: true, settings: SETTINGS, raised: new Map() });
  assert.deepStrictEqual([...html.matchAll(/data-row="(\d)"/g)].map((m) => m[1]), ["4", "2", "1"]);
});

test("the CONCORD tag counts losses, and not for blues", () => {
  const html = app.renderRow(row({ concord_losses: 9, concord_no_kill: 4 }), undefined, SETTINGS);
  assert.ok(html.includes(">CONCORD &times;9</span>"), html);
  assert.ok(html.includes("90d window"), html);
  assert.ok(!app.renderRow(row(), undefined, SETTINGS).includes("tag-concord"));
  assert.ok(!app.renderRow(row({ concord_losses: 9, standing: { standing: "blue" } }), undefined, SETTINGS).includes("tag-concord"));
});

test("the breakdown lists losses to CONCORD with what they paid for", () => {
  const loss = { killmail_id: 8, time: "2026-12-20T09:00:00Z", system_name: "Uedama", security: 0.5, space: "highsec", ship_name: "Catalyst", value: 9400000, zkill_url: "https://zkillboard.com/kill/8/", kill_ship_name: "", kill_url: "" };
  const html = app.kbConcord({ losses: 3, no_kill: 1, list: [loss, { ...loss, killmail_id: 9, kill_ship_name: "Retriever", kill_url: "https://zkillboard.com/kill/7/" }] }, 90, NOW);
  assert.ok(html.includes("3 ships in 90d"), html);
  assert.ok(html.includes("2 right after a kill of theirs, 1 with no kill found"), html);
  assert.ok(html.includes("no kill found</span>") && html.includes("Retriever") && html.includes("kill/7/"), html);
  assert.ok(html.includes("Showing newest 2 of 3."), html);
  assert.strictEqual(app.kbConcord({ losses: 0, no_kill: 0, list: [] }, 90, NOW), "");
  assert.strictEqual(app.kbConcord(undefined, 90, NOW), "");
});
