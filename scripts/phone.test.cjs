// The phone layout (≤760px): intel first, controls folded away.
const test = require("node:test");
const assert = require("node:assert");
const { readFileSync } = require("node:fs");
const { resolve } = require("node:path");
const { loadApp, loadPage } = require("./app-source.cjs");

const app = loadApp();
const read = (f) => readFileSync(resolve(__dirname, "../static", f), "utf8");
const media = (matches) => ({ matchMedia: () => ({ matches }) });

test("isPhone follows the phone width, but never in kiosk mode or without matchMedia", () => {
  assert.strictEqual(app.isPhone(), false);
  assert.strictEqual(loadPage(["common.js"], { window: media(true) }).isPhone(), true);
  assert.strictEqual(loadPage(["common.js"], { window: media(false) }).isPhone(), false);
  const kiosk = loadPage(["common.js"], { window: media(true) });
  kiosk.document.documentElement = { classList: { contains: (c) => c === "kiosk" } };
  assert.strictEqual(kiosk.isPhone(), false);
});

test("the phone's one-line bar names the channel and its size, escaped", () => {
  assert.strictEqual(app.phoneBarLabel(null), "Loading session…");
  assert.strictEqual(app.phoneBarLabel({ shared: false }), "Personal session");
  assert.strictEqual(app.phoneBarLabel({ shared: true, owner_name: "<x>", member_count: 4 }),
    '<b>&lt;x&gt;&#39;s channel</b> <span class="pb-n">· 4</span>');
});

test("the paste box follows the tap, else opens with no systems, and never closes on typed text", () => {
  assert.strictEqual(app.scanFoldOpen(null, false, false), false);
  assert.strictEqual(app.scanFoldOpen(null, true, false), true, "no systems: opens by itself");
  assert.strictEqual(app.scanFoldOpen(false, true, false), false, "closed by a tap stays closed");
  assert.strictEqual(app.scanFoldOpen(true, false, false), true);
  assert.strictEqual(app.scanFoldOpen(null, false, true), true, "a system arriving keeps a half-typed paste open");
});

test("live systems start collapsed on a phone until the capsuleer chooses", () => {
  const load = (phone, stored) => loadApp({ window: media(phone), localStorage: { getItem: (k) => (k === "tilesCollapsed" ? stored : null) } }).readCollapsed();
  assert.strictEqual(load(true, null), true);
  assert.strictEqual(load(true, ""), false);
  assert.strictEqual(load(false, null), false);
  assert.strictEqual(load(false, "1"), true);
});

test("capsuleer cells say what their number is, for the phone's cards", () => {
  const row = { name: "Bob", character_id: 5, level: "high", kills: 1, ganks: 0, last_kill: "2026-12-11T10:00:00Z" };
  const html = app.renderRow(row, undefined, {});
  assert.ok(html.includes('class="num c-kills" data-unit="kill"'), html);
  assert.ok(html.includes('class="num zero c-ganks" data-unit="ganks"'), html);
  assert.ok(html.includes('<td class="c-last">') && html.includes('<td class="c-lvl">'), html);
});

test("the Filters button counts the kill filters that hide kills", () => {
  const k = loadPage(["common.js", "war.js", "kills.js"]);
  assert.strictEqual(k.kfFilterCount({ sort: "value", minM: 0, ganksOnly: false, watchOnly: false, sec: "all", sound: true }), 0);
  assert.strictEqual(k.kfFilterCount({ minM: 100, ganksOnly: true, watchOnly: true, sec: "low" }), 4);
});

test("charts start folded on a phone without touching the saved choice", () => {
  const k = loadPage(["common.js", "war.js", "kills.js"]);
  assert.strictEqual(k.kfChartsStart(true, true), false);
  assert.strictEqual(k.kfChartsStart(true, false), true);
  assert.strictEqual(k.kfChartsStart(false, false), false);
});

test("the pages carry the phone's fold buttons", () => {
  for (const id of ["phone-bar", "sess-fold", "phone-conn", "scan-fold"]) assert.ok(read("index.html").includes('id="' + id + '"'), id);
  assert.ok(/id="map-more"[^>]*aria-expanded="false"/.test(read("map.html")));
  assert.ok(/id="kf-more"[^>]*aria-expanded="false"/.test(read("kills.html")));
});
