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

test("what was never chosen follows the width, so a rotated tablet drops the phone defaults", () => {
  const load = (stored) => loadApp({ localStorage: { getItem: (k) => (k === "tilesCollapsed" ? stored : null) } });
  const ctx = load(null);
  for (const phone of [true, false]) {
    ctx.window = media(phone);
    assert.strictEqual(ctx.tilesCollapsed(), phone);
    assert.strictEqual(ctx.showsLow(), !phone);
  }
  for (const phone of [true, false]) {
    for (const stored of ["", "1"]) {
      const c = load(stored);
      c.window = media(phone);
      assert.strictEqual(c.tilesCollapsed(), stored === "1", "a saved choice wins");
    }
  }
});

test("no systems is only known once the stream has settled", () => {
  assert.strictEqual(app.knownEmpty(0, 0, 0, 1000), false, "never opened: still loading");
  assert.strictEqual(app.knownEmpty(0, 0, 2000, 1000), false, "still settling");
  assert.strictEqual(app.knownEmpty(0, 0, 900, 1000), true);
  assert.strictEqual(app.knownEmpty(1, 0, 900, 1000), false);
  assert.strictEqual(app.knownEmpty(0, 1, 900, 1000), false, "a scan is running");
});

test("the paste box counts as in use with text in either field or focus inside", () => {
  assert.strictEqual(app.scanInUse("", " ", false), false);
  assert.strictEqual(app.scanInUse("Bob", "", false), true);
  assert.strictEqual(app.scanInUse("", "Jita", false), true);
  assert.strictEqual(app.scanInUse("", "", true), true);
});

test("showing the low threats does not move the page", () => {
  const ctx = loadApp();
  let opts;
  ctx.renderDetailArea = () => {};
  ctx.document.getElementById = (id) => (id === "low-tg" ? { focus: (o) => { opts = o; } } : null);
  ctx.setShowLow(true);
  assert.strictEqual(opts && opts.preventScroll, true);
});

test("the phone bar clears the notch and the breakdown cards leave kiosk mode alone", () => {
  const css = read("styles.css");
  const phone = css.slice(css.indexOf("PHONE, INTEL FIRST"));
  assert.ok(/\.phone-bar \{[^}]*safe-area-inset-top/.test(phone));
  for (const line of phone.split("\n")) if (/^\s*\.kb/.test(line)) assert.fail("not scoped: " + line);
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

test("a submitted scan never wipes what was typed for the next one", async () => {
  const run = async (during) => {
    const els = {};
    const el = (id) => (els[id] ||= { value: "", blur() { this.blurred = true; } });
    const ctx = loadApp({ window: media(true), document: { body: { dataset: {} }, getElementById: el, querySelectorAll: () => [], addEventListener() {} } });
    ctx.notify = ctx.applyScanFold = () => {};
    ctx.api = async () => during(el);
    el("paste").value = "Bob";
    el("system").value = "Tama";
    await ctx.submitScan();
    return els;
  };
  const same = await run(() => {});
  assert.deepStrictEqual([same.paste.value, same.system.value, same.paste.blurred], ["", "", true]);
  const sys = await run((el) => { el("system").value = "Jita"; });
  assert.deepStrictEqual([sys.paste.value, sys.system.value, sys.system.blurred], ["", "Jita", undefined]);
  const paste = await run((el) => { el("paste").value = "Ann"; });
  assert.deepStrictEqual([paste.paste.value, paste.paste.blurred], ["Ann", undefined]);
});

test("a long name wraps instead of covering the badge, and the picked hot system stays in view", () => {
  const css = read("styles.css");
  assert.ok(/\.tbl-wrap td\.c-name \{[^}]*min-width: 0;[^}]*overflow-wrap: anywhere/.test(css));
  assert.ok(/\.kf-hot-sys\[aria-pressed="true"\] \{[^}]*position: sticky; left: 0; right: 0;[^}]*max-width: 60%/.test(css));
});

test("no page uses an id twice (a repeated id made Ganks only read the tile, not the checkbox)", () => {
  for (const f of ["index.html", "map.html", "kills.html", "profile.html", "admin.html"]) {
    const ids = [...read(f).matchAll(/\sid="([^"]+)"/g)].map((m) => m[1]);
    assert.deepStrictEqual(ids.filter((id, i) => ids.indexOf(id) !== i), [], f);
  }
  assert.ok(/<input type="checkbox" id="kf-ganks">/.test(read("kills.html")));
});

test("on a phone a watched kill's colour runs down the card, not beside the time", () => {
  const css = read("styles.css");
  const cards = css.slice(css.indexOf(".kf-table tr.kf-row {"));
  assert.ok(/\.kf-row:is\(\.kf-gank, \.kf-watch\) td:first-child \{ box-shadow: none; \}/.test(cards));
  for (const l of ["high", "caution"]) assert.ok(new RegExp("\\.kf-row\\.kf-watch-" + l + " \\{ box-shadow: inset 3px").test(cards), l);
});
