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

// ---------- tap on the scan page's rich tooltips (app.js wireRichTips) ----------

/** The scan page scripts with a document that records listeners, and a #ftip. */
function tipPage() {
  const { loadApp } = require("./app-source.cjs");
  const on = {};
  const classes = new Set();
  const ftip = { innerHTML: "", offsetWidth: 0, offsetHeight: 0, style: {}, classList: { add: (c) => classes.add(c), remove: (c) => classes.delete(c), contains: (c) => classes.has(c) } };
  class Element {}
  const document = {
    body: { dataset: {} },
    getElementById: (id) => (id === "ftip" ? ftip : null),
    querySelectorAll: () => [],
    addEventListener: (type, fn) => (on[type] = on[type] || []).push(fn),
  };
  const ctx = loadApp({ document, Element, URLSearchParams, window: { innerWidth: 1000, innerHeight: 800 } });
  ctx.wireRichTips();
  const fire = (type, e) => (on[type] || []).forEach((fn) => fn(e));
  /** A [data-tip] element; `action` makes it a breakdown badge. */
  const el = (action) => Object.assign(Object.create(Element.prototype), {
    dataset: { tip: "tip" },
    matches: () => false,
    closest: (sel) => (sel === "[data-tip]" || action ? el.self : null),
    setAttribute() {}, removeAttribute() {},
    getBoundingClientRect: () => ({ left: 0, top: 0, bottom: 0, width: 0 }),
  });
  const make = (action) => { const x = el(action); el.self = x; return x; };
  /** A finger tap fires pointerdown, then the compat mouseover and focusin, then click. */
  const tap = (t) => {
    fire("pointerdown", { pointerType: "touch", target: t });
    fire("mouseover", { target: t });
    fire("focusin", { target: t });
    fire("click", { target: t });
  };
  return { ctx, fire, make, tap, shown: () => classes.has("on") };
}

test("a finger tap on a tooltip shows it and keeps it up", () => {
  const p = tipPage();
  p.tap(p.make(false));
  assert.strictEqual(p.shown(), true);
});

test("a second tap on the same tooltip hides it", () => {
  const p = tipPage();
  const t = p.make(false);
  p.tap(t);
  p.tap(t);
  assert.strictEqual(p.shown(), false);
});

test("a finger tap on a breakdown badge shows no tooltip", () => {
  const p = tipPage();
  p.tap(p.make(true));
  assert.strictEqual(p.shown(), false);
});

test("a mouse still shows the tooltip on hover", () => {
  const p = tipPage();
  const t = p.make(true);
  p.fire("pointerdown", { pointerType: "mouse", target: t });
  p.fire("mouseover", { target: t });
  assert.strictEqual(p.shown(), true);
});

test("requestWakeLock reports the lock's release so it can be taken again", async () => {
  const ctx = page();
  const listeners = {};
  const sentinel = { addEventListener: (type, fn) => (listeners[type] = fn) };
  let released = 0;
  await ctx.requestWakeLock({ wakeLock: { request: async () => sentinel } }, () => {}, () => released++);
  assert.strictEqual(typeof listeners.release, "function");
  listeners.release();
  assert.strictEqual(released, 1);
});

// ---------- PR #54 review fixes ----------

test("enterKiosk switches the page in place: class, ?kiosk in the address, kiosk chrome", () => {
  const added = [];
  const replaced = [];
  const ctx = page(false, {
    window: { location: { pathname: "/map", search: "?x=1", hash: "" } },
    history: { replaceState: (_s, _t, url) => replaced.push(url) },
  });
  ctx.document.documentElement.classList.add = (c) => added.push(c);
  let inits = 0;
  ctx.initKiosk = () => inits++;
  ctx.enterKiosk();
  assert.deepStrictEqual(added, ["kiosk"]);
  assert.deepStrictEqual(replaced, ["/map?x=1&kiosk"]);
  assert.strictEqual(inits, 1);
  assert.strictEqual(ctx.window.location.href, undefined, "no navigation, so full screen survives");
});

test("wakeKeeper holds one lock: a second wake while one is held asks for nothing", async () => {
  const ctx = page();
  let asks = 0;
  const nav = { wakeLock: { request: async () => { asks++; return { addEventListener() {} }; } } };
  const wake = ctx.wakeKeeper(nav, () => {}, () => true, () => {});
  await wake();
  await wake();
  assert.strictEqual(asks, 1);
});

test("wakeKeeper asks again once after a release while visible, never twice", async () => {
  const ctx = page();
  let asks = 0;
  const sentinels = [];
  const nav = { wakeLock: { request: async () => { asks++; const s = { on: {}, addEventListener(t, fn) { this.on[t] = fn; } }; sentinels.push(s); return s; } } };
  const timers = [];
  const wake = ctx.wakeKeeper(nav, () => {}, () => true, (fn) => timers.push(fn));
  await wake();
  sentinels[0].on.release();
  await wake(); // the page came back at the same moment: visibilitychange
  assert.strictEqual(asks, 2);
  for (const fn of timers) await fn(); // the release timer finds a lock already held
  assert.strictEqual(asks, 2);
});

test("accessIsLost turns true once access is lost, so retry loops stop", () => {
  const ctx = page(true);
  ctx.kioskOverlay = () => {};
  assert.strictEqual(ctx.accessIsLost(), false);
  ctx.accessLost(401);
  assert.strictEqual(ctx.accessIsLost(), true);
});

test("a mouse moving again after a touch brings hover tooltips back", () => {
  const p = tipPage();
  const t = p.make(false);
  p.fire("pointerdown", { pointerType: "touch", target: t });
  p.fire("click", { target: t });
  p.fire("click", { target: t }); // closed again
  p.fire("pointermove", { pointerType: "mouse", target: t });
  p.fire("mouseover", { target: t });
  assert.strictEqual(p.shown(), true);
});

test("the stream retry loops stop once access is lost", () => {
  const fs = require("node:fs");
  const path = require("node:path");
  for (const f of ["app.js", "kills.js", "map.js"]) {
    const src = fs.readFileSync(path.join(__dirname, "..", "static", f), "utf8");
    assert.match(src, /if \(accessIsLost\(\)\) return;/, f);
  }
});
