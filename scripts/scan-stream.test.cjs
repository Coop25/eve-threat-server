const test = require("node:test");
const assert = require("node:assert");
const { loadApp } = require("./app-source.cjs");

const app = loadApp();
const row = (name, level = "low") => ({ key: name.toLowerCase(), name, level });
const verdict = (level) => ({ level, headline: "", driving: [] });
const startEv = (over = {}) => ({
  system_id: 1,
  card: { system_id: 1, system_name: "S", arrived: [], left: [], total: 3, scanning: true, ...over },
  scan: { created_at: "2026-12-15T10:00:00Z" },
});
const shown = () => ({ system_id: 1, rows: [row("Ann"), row("Bob")], result: { verdict: verdict("caution"), groups: [1] }, scan: { created_at: "old" }, failed: "x" });

test("start on an empty system", () => {
  const c = app.applyStart(null, startEv());
  assert.deepStrictEqual([...c.rows], []);
  assert.strictEqual(c.result.verdict.level, "unknown");
  assert.strictEqual(c.scanning, true);
  assert.strictEqual(c.scored, 0);
  assert.strictEqual(c.total, 3);
  assert.strictEqual(c.scan.created_at, "2026-12-15T10:00:00Z");
});

test("start on a shown system drops left rows, keeps the rest and the verdict", () => {
  const prev = shown();
  const before = JSON.stringify(prev);
  const c = app.applyStart(prev, startEv({ left: [{ name: "ANN", character_id: 5 }], arrived: ["Cy"] }));
  assert.deepStrictEqual(c.rows.map((r) => r.name), ["Bob"]);
  assert.strictEqual(c.result.verdict.level, "caution");
  assert.strictEqual(c.scan.created_at, "2026-12-15T10:00:00Z");
  assert.strictEqual(c.failed, undefined);
  assert.deepStrictEqual([...c.arrived], ["Cy"]);
  assert.strictEqual(JSON.stringify(prev), before);
});

test("rows upsert by key, case irrelevant, and are idempotent", () => {
  const card = app.applyStart(shown(), startEv());
  const before = JSON.stringify(card);
  const ev = { rows: [{ key: "bob", name: "BOB", level: "high" }, row("Dee")], verdict: verdict("danger"), groups: [2], scored: 2, total: 4 };
  const a = app.applyRows(card, ev);
  assert.deepStrictEqual(a.rows.map((r) => r.name), ["Ann", "BOB", "Dee"]);
  assert.strictEqual(a.result.verdict.level, "danger");
  assert.deepStrictEqual([...a.result.groups], [2]);
  assert.strictEqual(a.scored, 2);
  assert.strictEqual(a.total, 4);
  assert.strictEqual(JSON.stringify(card), before);
  assert.deepStrictEqual(JSON.parse(JSON.stringify(app.applyRows(a, ev))), JSON.parse(JSON.stringify(a)));
});

test("done clears scanning; failed keeps rows", () => {
  const card = { ...shown(), scanning: true, scored: 1, total: 2 };
  const d = app.applyDone(card, { verdict: verdict("quiet"), groups: [], unresolved: ["zz"], watch: {}, hash: "h" });
  assert.strictEqual(d.scanning, false);
  assert.strictEqual(d.result.verdict.level, "quiet");
  assert.strictEqual(d.hash, "h");
  assert.deepStrictEqual([...d.unresolved], ["zz"]);
  const f = app.applyFailed(card, { reason: "name lookup at CCP failed" });
  assert.strictEqual(f.scanning, false);
  assert.strictEqual(f.failed, "name lookup at CCP failed");
  assert.strictEqual(f.rows.length, 2);
});

test("batchAlert", () => {
  const card = { arrived: ["Eve"], result: { verdict: verdict("caution") } };
  const seen = new Set();
  const high = { rows: [row("Eve", "high")], verdict: verdict("caution"), raised: false };
  assert.strictEqual(app.batchAlert(card, high, seen, false), "arrival");
  seen.add("eve");
  assert.strictEqual(app.batchAlert(card, high, seen, false), "");
  const dang = { rows: [], verdict: verdict("danger"), raised: false };
  assert.strictEqual(app.batchAlert(card, dang, seen, true), "danger");
  assert.strictEqual(app.batchAlert(card, dang, seen, false), "");
  const now = { arrived: [], result: { verdict: verdict("danger") } };
  assert.strictEqual(app.batchAlert(now, dang, seen, true), "");
  assert.strictEqual(app.batchAlert(now, { ...dang, raised: true }, seen, false), "raised");
  assert.strictEqual(app.batchAlert(card, { ...high, raised: true }, new Set(), false), "arrival");
});
