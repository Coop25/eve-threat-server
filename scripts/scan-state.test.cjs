const test = require("node:test");
const assert = require("node:assert");
const vm = require("node:vm");
const { loadApp } = require("./app-source.cjs");

const app = loadApp();

function card(id, level, created, rows = []) {
  return { system_id: id, system_name: "S" + id, result: { verdict: { level } }, rows, scan: { created_at: created, expires_at: "" } };
}
const r = (id, level) => ({ character_id: id, level });
const obj = (m) => Object.fromEntries(m);

test("ranks live in scan-state.js and are declared once", () => {
  assert.deepStrictEqual({ ...vm.runInContext("LEVEL_RANK", app) }, { low: 0, unknown: 1, caution: 2, high: 3 });
  assert.deepStrictEqual({ ...vm.runInContext("VERDICT_RANK", app) }, { quiet: 0, unknown: 1, caution: 2, danger: 3 });
});

test("sortSystems orders by verdict, then newest, then id; does not mutate", () => {
  const cards = [
    card(5, "quiet", "2026-12-11T10:05:00Z"),
    card(4, "unknown", "2026-12-11T10:04:00Z"),
    card(3, "caution", "2026-12-11T10:09:00Z"),
    card(2, "danger", "2026-12-11T10:01:00Z"),
    card(1, "caution", "2026-12-11T10:10:00Z"),
    card(0, "caution", "2026-12-11T10:10:00Z"),
  ];
  const copy = cards.slice();
  assert.deepStrictEqual(app.sortSystems(cards).map((c) => c.system_id), [2, 0, 1, 3, 4, 5]);
  assert.deepStrictEqual(cards, copy);
});

test("pickSelected", () => {
  const cards = [card(30002813, "quiet", "2026-12-11T10:00:00Z"), card(7, "danger", "2026-12-11T10:00:00Z")];
  assert.strictEqual(app.pickSelected(cards, 30002813), 30002813);
  assert.strictEqual(app.pickSelected(cards, 99), 7);
  assert.strictEqual(app.pickSelected(cards, null), 7);
  assert.strictEqual(app.pickSelected([], 5), null);
});

test("trackRaised", () => {
  const mem = new Map();
  const t1 = "2026-12-11T10:00:00Z";
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "caution", t1, [r(7, "caution"), r(8, "low")]))), {});
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t1, [r(7, "high"), r(8, "unknown")]))), { 7: "caution", 8: "low" });
  // still high on another re-score of the same scan: stays raised
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t1, [r(7, "high"), r(8, "unknown")]))), { 7: "caution", 8: "low" });
  // memory survives a fresh call (stream reopen)
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t1, [r(7, "high")]))), { 7: "caution", 8: "low" });
  // new scan: dropped, comparison starts over
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", "2026-12-11T10:30:00Z", [r(7, "high")]))), {});
});

test("trackRaised ignores drops and new rows", () => {
  const mem = new Map();
  const t = "2026-12-11T10:00:00Z";
  app.trackRaised(mem, card(1, "danger", t, [r(7, "high")]));
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "caution", t, [r(7, "caution"), r(9, "high")]))), {});
});

test("trackRaised keeps systems separate", () => {
  const mem = new Map();
  const t = "2026-12-11T10:00:00Z";
  app.trackRaised(mem, card(1, "caution", t, [r(7, "caution")]));
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(2, "danger", t, [r(7, "high")]))), {});
});

test("moreBelowCount", () => {
  assert.strictEqual(app.moreBelowCount([10, 30, 50, 70], 40), 2);
  assert.strictEqual(app.moreBelowCount([], 40), 0);
});

test("zkillSystemURL", () => {
  assert.strictEqual(app.zkillSystemURL(30002813), "https://zkillboard.com/system/30002813/");
  assert.strictEqual(app.zkillSystemURL(0), "");
});

test("expiresIn", () => {
  const now = Date.parse("2026-12-11T10:00:00Z");
  assert.strictEqual(app.expiresIn("2026-12-11T10:29:00Z", now), "29m");
  assert.strictEqual(app.expiresIn("2026-12-11T10:00:45Z", now), "45s");
  assert.strictEqual(app.expiresIn("2026-12-11T09:59:59Z", now), "expired");
});

test("trackRaised compares a new scan against earlier scans' levels", () => {
  const mem = new Map();
  app.trackRaised(mem, card(1, "caution", "2026-12-11T10:00:00Z", [r(7, "caution")]));
  const t2 = "2026-12-11T10:30:00Z";
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t2, [r(7, "high")]))), { 7: "caution" });
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t2, [r(7, "high")]))), { 7: "caution" });
});

test("trackRaised remembers levels of capsuleers missing from a card", () => {
  const mem = new Map();
  const t = "2026-12-11T10:00:00Z";
  app.trackRaised(mem, card(1, "caution", t, [r(7, "low"), r(8, "low")]));
  app.trackRaised(mem, card(1, "caution", t, [r(8, "low")]));
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t, [r(7, "high"), r(8, "low")]))), { 7: "low" });
});

test("trackRaised returns a copy", () => {
  const mem = new Map();
  const t = "2026-12-11T10:00:00Z";
  app.trackRaised(mem, card(1, "caution", t, [r(7, "low")]));
  const got = app.trackRaised(mem, card(1, "danger", t, [r(7, "high")]));
  app.trackRaised(mem, card(1, "danger", t, [r(7, "high"), r(8, "low")]));
  app.trackRaised(mem, card(1, "danger", t, [r(7, "high"), r(8, "high")]));
  assert.deepStrictEqual(obj(got), { 7: "low" });
});

test("rebaseRaised: levels that move after a scoring change are not raised", () => {
  const mem = new Map();
  const t = "2026-12-11T10:00:00Z";
  app.trackRaised(mem, card(1, "caution", t, [r(7, "caution"), r(8, "low")]));
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t, [r(7, "high"), r(8, "low")]))), { 7: "caution" });
  // A list or settings change rescored the card: 8 goes up, but not because
  // of anything they did. Tags already earned stay.
  app.rebaseRaised(mem);
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t, [r(7, "high"), r(8, "caution")]))), { 7: "caution" });
  // After the rebase, tracking resumes as usual.
  assert.deepStrictEqual(obj(app.trackRaised(mem, card(1, "danger", t, [r(7, "high"), r(8, "high")]))), { 7: "caution", 8: "caution" });
});
