// Kiosk mode, touch and phone tab bar helpers in static/common.js.
const test = require("node:test");
const assert = require("node:assert");
const { loadPage } = require("./app-source.cjs");

/** A common.js context; kiosk on when `kiosk` is true. */
function page(kiosk = false, overrides = {}) {
  const document = {
    body: { dataset: {} },
    documentElement: { classList: { contains: (c) => kiosk && c === "kiosk" } },
    getElementById: () => null,
    querySelectorAll: () => [],
    addEventListener() {},
  };
  return loadPage(["common.js"], { document, window: { location: {} }, URLSearchParams, ...overrides });
}

test("kioskFromSearch: present and not 0 means on", () => {
  const ctx = page();
  const cases = { "": false, "?kiosk": true, "?kiosk=": true, "?kiosk=1": true, "?kiosk=0": false, "?a=1&kiosk": true, "?kiosky=1": false };
  for (const [search, want] of Object.entries(cases)) assert.strictEqual(ctx.kioskFromSearch(search), want, search);
});

test("kioskURL adds or removes kiosk and keeps the rest", () => {
  const ctx = page();
  assert.strictEqual(ctx.kioskURL("/map", "?x=1", "#s", true), "/map?x=1&kiosk#s");
  assert.strictEqual(ctx.kioskURL("/map", "?kiosk&x=1", "", false), "/map?x=1");
  assert.strictEqual(ctx.kioskURL("/", "", "", false), "/");
  assert.strictEqual(ctx.kioskURL("/", "?kiosk=0", "", true), "/?kiosk");
  assert.strictEqual(ctx.kioskURL("/kills", "", "", true), "/kills?kiosk");
});

test("isKiosk is false without a documentElement", () => {
  const ctx = loadPage(["common.js"], { URLSearchParams });
  assert.strictEqual(ctx.isKiosk(), false);
});

test("accessLost outside kiosk redirects as today", () => {
  const ctx = page(false);
  ctx.accessLost(401);
  assert.strictEqual(ctx.window.location.href, "/auth/login");
  ctx.accessLost(403);
  assert.strictEqual(ctx.window.location.href, "/access-needed");
});

test("accessLost in kiosk shows the overlay and stays put", () => {
  const ctx = page(true);
  const shown = [];
  ctx.kioskOverlay = (k) => shown.push(k);
  ctx.accessLost(401);
  ctx.accessLost(403);
  assert.deepStrictEqual(shown, ["signed-out", "no-access"]);
  assert.strictEqual(ctx.window.location.href, undefined);
});

test("api 401 in kiosk shows the signed-out overlay and rejects", async () => {
  const ctx = page(true, { fetch: async () => ({ status: 401, ok: false, text: async () => "" }) });
  const shown = [];
  ctx.kioskOverlay = (k) => shown.push(k);
  await assert.rejects(ctx.api("/api/me"));
  assert.deepStrictEqual(shown, ["signed-out"]);
  assert.strictEqual(ctx.window.location.href, undefined);
});

test("requestWakeLock calls onFail when missing or refused, not when granted", async () => {
  const ctx = page();
  let fails = 0;
  const fail = () => fails++;
  await ctx.requestWakeLock({}, fail);
  assert.strictEqual(fails, 1);
  await ctx.requestWakeLock({ wakeLock: { request: () => Promise.reject(new Error("x")) } }, fail);
  assert.strictEqual(fails, 2);
  let asked = "";
  await ctx.requestWakeLock({ wakeLock: { request: async (t) => { asked = t; return {}; } } }, fail);
  assert.strictEqual(fails, 2);
  assert.strictEqual(asked, "screen");
});

test("kiosk-head.js sets the kiosk class only for an on value", () => {
  const vm = require("node:vm");
  const src = require("node:fs").readFileSync(require("node:path").join(__dirname, "..", "static", "kiosk-head.js"), "utf8");
  for (const [search, want] of [["?kiosk", true], ["?kiosk=0", false], ["", false], ["?x=1&kiosk=1", true]]) {
    const added = [];
    const ctx = { URLSearchParams, location: { search }, document: { documentElement: { classList: { add: (c) => added.push(c) } } } };
    vm.runInNewContext(src, ctx);
    assert.deepStrictEqual(added, want ? ["kiosk"] : [], search);
  }
});

// ---------- touch ----------

/** A fake element: `self` is what it matches itself, `inAction` puts it inside an action. */
function el({ self = [], inAction = false } = {}) {
  return {
    matches: (sel) => self.some((s) => sel.split(",").map((x) => x.trim()).includes(s)),
    closest: (sel) => (self.some((s) => sel.split(",").map((x) => x.trim()).includes(s)) || inAction ? {} : null),
  };
}

test("tipOnTap: plain tooltip text shows its tip", () => {
  assert.strictEqual(page().tipOnTap(el()), true);
});

test("tipOnTap: a breakdown badge does its action, no tip", () => {
  assert.strictEqual(page().tipOnTap(el({ self: ["[data-breakdown]"] })), false);
});

test("tipOnTap: a titled span inside a link follows the link", () => {
  assert.strictEqual(page().tipOnTap(el({ inAction: true })), false);
});

test("tipOnTap: the ? help button always shows its tip", () => {
  assert.strictEqual(page().tipOnTap(el({ self: [".tip-btn"], inAction: true })), true);
});

// ---------- phone tab bar ----------

test("tabBarHtml marks the current page and hides Admin from non-admins", () => {
  const html = page().tabBarHtml("map", false);
  assert.strictEqual((html.match(/<a /g) || []).length, 4);
  assert.match(html, /<a href="\/map" aria-current="page">Map<\/a>/);
  assert.ok(!html.includes("/admin"));
  assert.match(html, /^<nav class="tabbar" aria-label="Main">/);
});

test("tabBarHtml shows Admin to admins and marks Scan on the main page", () => {
  const html = page().tabBarHtml("main", true);
  assert.strictEqual((html.match(/<a /g) || []).length, 5);
  assert.match(html, /<a href="\/" aria-current="page">Scan<\/a>/);
  assert.match(html, /<a href="\/admin">Admin<\/a>/);
});
