// Arrivals, departures, arrival alerts and desktop notifications.
const test = require("node:test");
const assert = require("node:assert");
const { loadApp } = require("./app-source.cjs");

const app = loadApp();

function row(over = {}) {
  return {
    character_id: 1, name: "Bob Hunter", resolved: true, kills: 3, ganks: 0, last_kill: null,
    hunter: false, ganker: false, score: 10, level: "low", reasons: [], zkill_url: "", ...over,
  };
}
function card(over = {}) {
  return {
    system_id: 30002813, system_name: "Tama", security: 0.3, space: "lowsec",
    result: { verdict: { level: "danger", headline: "h", driving: [], reasons: [], coverage_warning: "" } },
    rows: [], unresolved: [], scan: { id: 7, created_at: "2026-12-11T10:00:00Z" }, ...over,
  };
}
const opts = { now: Date.parse("2026-12-11T10:00:12Z"), showLow: true, raised: new Map(), settings: {} };

test("arrivedSet is lower-case and empty unless compared", () => {
  assert.deepStrictEqual([...app.arrivedSet(card({ compared: true, arrived: ["Bob Hunter", "AMY"] }))], ["bob hunter", "amy"]);
  assert.strictEqual(app.arrivedSet(card({ compared: false, arrived: ["Bob"] })).size, 0);
  assert.strictEqual(app.arrivedSet(card({ compared: true })).size, 0);
});

test("renderDetail tags arrived rows NEW, case-insensitively, and no others", () => {
  const c = card({ compared: true, arrived: ["bob hunter"], rows: [row(), row({ character_id: 2, name: "Amy" })] });
  const html = app.renderDetail(c, opts);
  assert.strictEqual((html.match(/tag-new/g) || []).length, 1);
  assert.match(html, /Bob Hunter<\/a>|Bob Hunter<\/span><span class="tag tag-new"/);
  const notCompared = app.renderDetail(card({ compared: false, arrived: ["Bob Hunter"], rows: [row()] }), opts);
  assert.doesNotMatch(notCompared, /tag-new/);
});

test("new rows sort first within a level, never above a higher level", () => {
  const arrived = new Set(["new low"]);
  const rows = [
    row({ name: "Old High", level: "high", score: 90 }),
    row({ name: "Old Low", level: "low", score: 50 }),
    row({ name: "New Low", level: "low", score: 1 }),
  ];
  const sorted = rows.slice().sort((a, b) => app.compareRows(a, b, arrived)).map((r) => r.name);
  assert.deepStrictEqual(sorted, ["Old High", "New Low", "Old Low"]);
});

test("renderLeft links known IDs on zKillboard in a new tab and escapes names", () => {
  const html = app.renderLeft(card({ compared: true, left: [
    { name: "Bob", character_id: 1 }, { name: "<b>x</b>", character_id: 0 }, { name: "Amy", character_id: 2 },
  ] }));
  assert.match(html, /Left local/);
  assert.match(html, /href="https:\/\/zkillboard\.com\/character\/1\/" target="_blank" rel="noopener"/);
  assert.match(html, /&lt;b&gt;x&lt;\/b&gt;/);
  assert.doesNotMatch(html, /character\/0\//);
  assert.strictEqual(app.renderLeft(card({ compared: true, left: [] })), "");
  assert.strictEqual(app.renderLeft(card({ compared: false, left: [{ name: "Bob", character_id: 1 }] })), "");
});

test("renderLeft shows 8 names and +N for a crowd, all names in the title", () => {
  const left = Array.from({ length: 200 }, (_, i) => ({ name: "C" + i, character_id: i + 1 }));
  const html = app.renderLeft(card({ compared: true, left }));
  assert.strictEqual((html.match(/zkillboard\.com\/character/g) || []).length, 8);
  assert.match(html, /\+192/);
  assert.match(html, /title="[^"]*C199/);
});

test("renderDetail includes the left line", () => {
  const html = app.renderDetail(card({ compared: true, left: [{ name: "Gone Guy", character_id: 5 }] }), opts);
  assert.match(html, /Left local[\s\S]*Gone Guy/);
});

test("renderTile shows churn only when compared and non-zero", () => {
  const t = (over) => app.renderTile(card(over), { selected: false, now: opts.now });
  const both = t({ compared: true, arrived: ["A", "B"], left: [{ name: "C", character_id: 0 }] });
  assert.match(both, /class="churn"/);
  assert.match(both, /\+2/);
  assert.match(both, /−1/);
  const onlyIn = t({ compared: true, arrived: ["A"] });
  assert.match(onlyIn, /\+1/);
  assert.doesNotMatch(onlyIn, /−/);
  assert.doesNotMatch(t({ compared: true }), /class="churn"/);
  assert.doesNotMatch(t({ compared: false, arrived: ["A"] }), /class="churn"/);
});

// --- dangerous arrival alerts -------------------------------------------------
const vm = require("node:vm");

function streamApp() {
  const ctx = loadApp({ setTimeout: () => 0, clearTimeout() {} });
  ctx.renderAll = () => {};
  let beeps = 0;
  ctx.beep = () => { beeps++; };
  const state = vm.runInContext("state", ctx);
  state.settings = { alert_sound: true };
  return { ctx, state, beeps: () => beeps };
}
const ev = (c, over = {}) => JSON.stringify({ system_id: c.system_id, card: c, scan: c.scan, ...over });
const high = (name, id) => row({ name, character_id: id, level: "high", hunter: true });

test("alertReason: danger, raised, arrival, or nothing", () => {
  const d = card({ rows: [high("Bob", 1)] });
  assert.strictEqual(app.alertReason({ card: d, isNew: true }), "danger");
  assert.strictEqual(app.alertReason({ card: d, raised: true }), "raised");
  assert.strictEqual(app.alertReason({ card: d, arrival: true }), "arrival");
  assert.strictEqual(app.alertReason({ card: d }), "");
  const caution = card({ result: { verdict: { level: "caution" } } });
  assert.strictEqual(app.alertReason({ card: caution, isNew: true }), "");
  assert.strictEqual(app.alertReason({ card: caution, arrival: true }), "arrival", "an arrival alerts whatever the verdict");
});

test("dangerousArrivals lists arrived High rows of a compared card", () => {
  const c = card({ compared: true, arrived: ["bob", "Amy"], rows: [high("Bob", 1), row({ name: "Amy", level: "caution" }), high("Old", 3)] });
  assert.deepStrictEqual(app.dangerousArrivals(c).map((r) => r.name), ["Bob"]);
  assert.strictEqual(app.dangerousArrivals({ ...c, compared: false }).length, 0);
});

test("a High arrival in a system already at danger alerts once per scan", () => {
  const { ctx, state, beeps } = streamApp();
  const first = card({ rows: [high("Old", 3)], scan: { id: 1, created_at: "2026-12-11T10:00:00Z" } });
  ctx.onCardEvent(ev(first));
  assert.strictEqual(beeps(), 1, "new danger system");
  const second = card({ compared: true, arrived: ["Bob"], rows: [high("Old", 3), high("Bob", 1)], scan: { id: 2, created_at: "2026-12-11T10:01:00Z" } });
  ctx.onCardEvent(ev(second));
  assert.strictEqual(beeps(), 2, "dangerous arrival alerts though the system was already danger");
  assert.ok(state.alerts.has(30002813), "corner alert");
  ctx.onCardEvent(ev(second));
  assert.strictEqual(beeps(), 2, "a re-score of the same scan does not alert again");
  ctx.onStreamOpen();
  ctx.onCardEvent(ev(second)); // the reopened stream's first burst
  state.settleUntil = 0; // settled
  ctx.onCardEvent(ev(second)); // a later re-score of the same scan
  assert.strictEqual(beeps(), 2, "a resend after reconnect does not alert again");
});

test("a High arrival in a batch alerts once per scan, also across a reconnect snapshot", () => {
  const { ctx, state, beeps } = streamApp();
  ctx.onCardEvent(ev(card({ rows: [high("Old", 3)], scan: { id: 1 } })));
  assert.strictEqual(beeps(), 1, "new danger system");
  const start = { system_id: 30002813, card: { system_id: 30002813, system_name: "Tama", compared: true, arrived: ["Bob", "Cy"], left: [], total: 3, scanning: true }, scan: { id: 2 } };
  const batch = (rows, scored) => JSON.stringify({ system_id: 30002813, rows: rows.map((r) => ({ key: r.name.toLowerCase(), ...r })), verdict: { level: "danger", driving: [] }, groups: [], scored, total: 3, raised: false });
  ctx.onCardStartEvent(JSON.stringify(start));
  ctx.onCardRowsEvent(batch([high("Bob", 1)], 1));
  assert.strictEqual(beeps(), 2, "a dangerous arrival alerts though the system was already danger");
  ctx.onCardRowsEvent(batch([high("Bob", 1)], 1));
  assert.strictEqual(beeps(), 2, "the same capsuleer re-sent does not alert again");
  ctx.onStreamOpen();
  ctx.onCardEvent(ev(card({ compared: true, arrived: ["Bob", "Cy"], rows: [high("Old", 3), high("Bob", 1)], scan: { id: 2 } })));
  state.settleUntil = 0;
  ctx.onCardEvent(ev(card({ compared: true, arrived: ["Bob", "Cy"], rows: [high("Old", 3), high("Bob", 1)], scan: { id: 2 } })));
  assert.strictEqual(beeps(), 2, "a snapshot of the same scan after a reconnect does not alert again");
  ctx.onCardStartEvent(JSON.stringify(start));
  ctx.onCardRowsEvent(batch([high("Bob", 1)], 1));
  assert.strictEqual(beeps(), 2, "nor its card_start and rows again");
  ctx.onCardRowsEvent(batch([high("Cy", 4)], 2));
  assert.strictEqual(beeps(), 3, "another dangerous arrival of the same scan does");
});

test("a first-scan batch that is both new danger and an arrival alerts once; the arrival never again", () => {
  const { ctx, beeps } = streamApp();
  const start = { system_id: 5, card: { system_id: 5, system_name: "P", compared: true, arrived: ["Bob"], left: [], total: 2, scanning: true }, scan: { id: 9 } };
  const batch = (rows, scored) => JSON.stringify({ system_id: 5, rows: rows.map((r) => ({ key: r.name.toLowerCase(), ...r })), verdict: { level: "danger", driving: [] }, groups: [], scored, total: 2, raised: false });
  ctx.onCardStartEvent(JSON.stringify(start));
  ctx.onCardRowsEvent(batch([high("Bob", 1)], 1));
  assert.strictEqual(beeps(), 1);
  ctx.onCardRowsEvent(batch([high("Bob", 1), row({ name: "Amy", character_id: 2 })], 2));
  assert.strictEqual(beeps(), 1, "Bob re-sent in a later batch (e.g. a fleet regrouping) is not an arrival again");
});

test("a Caution arrival does not alert; the settle window mutes arrivals", () => {
  const { ctx, state, beeps } = streamApp();
  ctx.onCardEvent(ev(card({ rows: [high("Old", 3)], scan: { id: 1 } })));
  const base = beeps();
  ctx.onCardEvent(ev(card({ compared: true, arrived: ["Amy"], rows: [high("Old", 3), row({ name: "Amy", level: "caution" })], scan: { id: 2 } })));
  assert.strictEqual(beeps(), base, "caution arrival is quiet");
  state.settleUntil = Date.now() + 60000;
  ctx.onCardEvent(ev(card({ compared: true, arrived: ["Bob"], rows: [high("Bob", 1)], scan: { id: 3 } })));
  assert.strictEqual(beeps(), base, "settling after a (re)open");
});

test("sound stays off when alert_sound is off", () => {
  const { ctx, state, beeps } = streamApp();
  state.settings = { alert_sound: false };
  ctx.onCardEvent(ev(card({ rows: [high("Old", 3)], scan: { id: 1 } })));
  ctx.onCardEvent(ev(card({ compared: true, arrived: ["Bob"], rows: [high("Bob", 1)], scan: { id: 2 } })));
  assert.strictEqual(beeps(), 0);
});

// --- desktop notifications ------------------------------------------------------
function notifyApp({ hidden = true, focused = false, permission = "granted", enabled = true, api = true } = {}) {
  const store = new Map(enabled ? [["ets.notify", "1"]] : []);
  const made = [];
  class FakeNotification {
    constructor(title, opts) { this.title = title; this.opts = opts; this.closed = false; made.push(this); }
    close() { this.closed = true; }
    static requestPermission() { return Promise.resolve(FakeNotification.answer); }
  }
  FakeNotification.permission = permission;
  FakeNotification.answer = "granted";
  const overrides = {
    setTimeout: () => 0, clearTimeout() {},
    localStorage: { getItem: (k) => (store.has(k) ? store.get(k) : null), setItem: (k, v) => store.set(k, String(v)), removeItem: (k) => store.delete(k) },
    document: { hidden, hasFocus: () => focused, body: { dataset: {} }, getElementById: () => null, querySelectorAll: () => [], addEventListener() {} },
    window: { focus() {} },
  };
  if (api) overrides.Notification = FakeNotification;
  const ctx = loadApp(overrides);
  ctx.renderAll = () => {};
  ctx.beep = () => {};
  return { ctx, made, store, FakeNotification, state: vm.runInContext("state", ctx) };
}

test("notificationText names dangerous arrivals, else the drivers, at most 3", () => {
  const arr = card({ compared: true, arrived: ["Bob Hunter", "Amy"], rows: [high("Bob Hunter", 1), high("Amy", 2), high("Old", 3)] });
  assert.deepStrictEqual({ ...app.notificationText(arr, "arrival") }, { title: "Tama · DANGER", body: "Bob Hunter (new), Amy (new)", tag: "ets-system-30002813" });
  const rows = [1, 2, 3, 4, 5].map((i) => high("C" + i, i));
  const d = card({ rows, result: { verdict: { level: "danger", headline: "Hunters in local", driving: [1, 2, 3, 4, 5] } } });
  assert.strictEqual(app.notificationText(d, "danger").body, "C1, C2, C3 +2");
  const none = card({ result: { verdict: { level: "danger", headline: "Gankers about", driving: [] } } });
  assert.strictEqual(app.notificationText(none, "raised").body, "Gankers about");
});

test("maybeNotify fires only when enabled, granted and the page is not in view", () => {
  const c = card({ rows: [high("Bob", 1)], result: { verdict: { level: "danger", headline: "h", driving: [1] } } });
  let t = notifyApp();
  assert.ok(t.ctx.maybeNotify(c, "danger"));
  assert.strictEqual(t.made.length, 1);
  assert.strictEqual(t.made[0].title, "Tama · DANGER");
  assert.strictEqual(t.made[0].opts.tag, "ets-system-30002813");
  for (const opt of [{ hidden: false, focused: true }, { permission: "denied" }, { enabled: false }, { api: false }]) {
    t = notifyApp(opt);
    assert.strictEqual(t.ctx.maybeNotify(c, "danger"), null, JSON.stringify(opt));
    assert.strictEqual(t.made.length, 0, JSON.stringify(opt));
  }
  t = notifyApp({ hidden: false, focused: false });
  assert.ok(t.ctx.maybeNotify(c, "danger"), "a visible but unfocused window (game in front) still notifies");
  assert.strictEqual(notifyApp().ctx.maybeNotify(c, ""), null, "no reason, no notification");
});

test("toggleNotify asks for permission and reverts when refused", async () => {
  let t = notifyApp({ enabled: false, permission: "default" });
  assert.strictEqual(await t.ctx.toggleNotify(true), true);
  assert.strictEqual(t.store.get("ets.notify"), "1");
  t = notifyApp({ enabled: false, permission: "default" });
  t.FakeNotification.answer = "denied";
  assert.strictEqual(await t.ctx.toggleNotify(true), false);
  assert.ok(!t.store.get("ets.notify"));
  t = notifyApp({ enabled: true });
  assert.strictEqual(await t.ctx.toggleNotify(false), false);
  assert.ok(!t.store.get("ets.notify"));
  t = notifyApp({ enabled: false, api: false });
  assert.strictEqual(await t.ctx.toggleNotify(true), false, "no API, stays off");
});

test("a card event notifies with sound off, and the corner alert follows", () => {
  const t = notifyApp();
  t.state.settings = { alert_sound: false };
  t.ctx.onCardEvent(ev(card({ rows: [high("Old", 3)], scan: { id: 1 } })));
  assert.strictEqual(t.made.length, 1, "new danger card notifies");
  assert.ok(t.state.alerts.has(30002813));
  t.ctx.onCardEvent(ev(card({ compared: true, arrived: ["Bob"], rows: [high("Old", 3), high("Bob", 1)], scan: { id: 2 } })));
  assert.strictEqual(t.made.length, 2);
  assert.strictEqual(t.made[1].opts.body, "Bob (new)");
});

test("the notification switch is outside the saved settings", () => {
  const fs = require("node:fs");
  const html = fs.readFileSync(require("node:path").resolve(__dirname, "../static/index.html"), "utf8");
  assert.match(html, /id="notify"/);
  assert.match(html, /Desktop notifications/);
});

test("a newer notification for the same system pops up again (renotify)", () => {
  const t = notifyApp();
  const c = card({ rows: [high("Bob", 1)], result: { verdict: { level: "danger", headline: "h", driving: [1] } } });
  t.ctx.maybeNotify(c, "danger");
  assert.strictEqual(t.made[0].opts.renotify, true);
});

test("a revoked notification permission stops corner alerts with sound off", () => {
  const t = notifyApp({ permission: "denied" }); // switch still "1" in storage
  t.state.settings = { alert_sound: false };
  t.ctx.onCardEvent(ev(card({ rows: [high("Old", 3)], scan: { id: 1 } })));
  assert.strictEqual(t.made.length, 0);
  assert.ok(!t.state.alerts.has(30002813), "no corner alert: nothing would tell the person");
  assert.strictEqual(notifyApp({ permission: "denied" }).ctx.notifyActive(), false);
  assert.strictEqual(notifyApp({ api: false }).ctx.notifyActive(), false);
  assert.strictEqual(notifyApp().ctx.notifyActive(), true);
});

test("the sound switch says dangerous arrivals and kills sound too", () => {
  const fs = require("node:fs");
  const html = fs.readFileSync(require("node:path").resolve(__dirname, "../static/index.html"), "utf8");
  assert.match(html, /id="sound"[^\n]*Sound on danger, dangerous arrivals and kills<\/label>/);
});
