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
  assert.strictEqual(app.alertReason({ card: card({ partial: true }), isNew: true, arrival: true }), "");
  const caution = card({ result: { verdict: { level: "caution" } } });
  assert.strictEqual(app.alertReason({ card: caution, isNew: true }), "");
  assert.strictEqual(app.alertReason({ card: caution, arrival: true }), "arrival", "an arrival alerts whatever the verdict");
});

test("dangerousArrivals lists arrived High rows of a compared final card", () => {
  const c = card({ compared: true, arrived: ["bob", "Amy"], rows: [high("Bob", 1), row({ name: "Amy", level: "caution" }), high("Old", 3)] });
  assert.deepStrictEqual(app.dangerousArrivals(c).map((r) => r.name), ["Bob"]);
  assert.strictEqual(app.dangerousArrivals({ ...c, partial: true }).length, 0);
  assert.strictEqual(app.dangerousArrivals({ ...c, compared: false }).length, 0);
});

test("a High arrival in a system already at danger alerts once per scan", () => {
  const { ctx, state, beeps } = streamApp();
  const first = card({ rows: [high("Old", 3)], scan: { id: 1, created_at: "2026-12-11T10:00:00Z" } });
  ctx.onCardEvent(ev(first));
  assert.strictEqual(beeps(), 1, "new danger system");
  const second = card({ compared: true, arrived: ["Bob"], rows: [high("Old", 3), high("Bob", 1)], scan: { id: 2, created_at: "2026-12-11T10:01:00Z" } });
  ctx.onCardEvent(ev({ ...second, partial: true }));
  assert.strictEqual(beeps(), 1, "partial card waits");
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
