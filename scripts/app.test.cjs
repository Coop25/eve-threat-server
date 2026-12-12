const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const { loadApp } = require("./app-source.cjs");

const app = loadApp();

// card builds a scan.Card-shaped object with sensible defaults.
function card(over = {}) {
  return {
    system_id: 30002813,
    system_name: "Tama",
    security: 0.3,
    space: "lowsec",
    result: { pilots: [], verdict: { level: "quiet", headline: "No known threats", driving: [], reasons: [], coverage_warning: "" }, groups: [] },
    rows: [],
    unresolved: [],
    scan: { submitted_by: "u1", submitted_by_name: "Alice", scanner_character: "", created_at: "2026-12-11T10:00:00Z" },
    ...over,
  };
}

function row(over = {}) {
  return {
    character_id: 1, name: "Bob Hunter", resolved: true, kills: 23, ganks: 0, last_kill: "2026-12-09T10:00:00Z",
    hunter: true, ganker: false, score: 80, level: "high", reasons: [],
    corp_name: "Hunters Inc", alliance_name: "Big Alliance",
    zkill_url: "https://zkillboard.com/character/1/",
    corp_zkill_url: "https://zkillboard.com/corporation/2/",
    alliance_zkill_url: "https://zkillboard.com/alliance/3/",
    ...over,
  };
}

function withVerdict(level, over = {}) {
  const c = card(over);
  c.result.verdict = { ...c.result.verdict, level, ...(over.verdict || {}) };
  return c;
}

test("renderCard escapes pilot names (<script>)", () => {
  const html = app.renderCard(card({
    rows: [row({ name: "<script>alert(1)</script>", corp_name: '"><img src=x onerror=1>' })],
    unresolved: ["<b>nobody</b>"],
  }));
  assert.ok(!html.includes("<script>"), html);
  assert.ok(!html.includes("<img"), html);
  assert.ok(!html.includes("<b>nobody"), html);
  assert.ok(html.includes("&lt;script&gt;alert(1)&lt;/script&gt;"));
});

test("renderCard escapes server strings in the verdict and header", () => {
  const c = withVerdict("danger", { system_name: "<i>Sys</i>" });
  c.result.verdict.headline = "<u>bad</u>";
  c.result.verdict.reasons = ["<s>why</s>"];
  c.scan.scanner_character = "<em>me</em>";
  const html = app.renderCard(c);
  for (const tag of ["<i>", "<u>", "<s>", "<em>"]) assert.ok(!html.includes(tag), tag + " in " + html);
});

test("renderCard shows coverage warning", () => {
  const warning = "Kill history for 2 days in this window is incomplete.";
  const html = app.renderCard(withVerdict("unknown", { verdict: { coverage_warning: warning } }));
  assert.ok(html.includes(warning));
  assert.ok(!app.renderCard(card()).includes('class="coverage"'));
});

test("renderCard links pilot/corp/alliance to zkill", () => {
  const html = app.renderCard(card({ rows: [row()] }));
  for (const url of ["character/1/", "corporation/2/", "alliance/3/"]) {
    assert.ok(html.includes(`href="https://zkillboard.com/${url}"`), url);
  }
  assert.ok(html.includes('rel="noopener noreferrer"') && html.includes('target="_blank"'));
  // Only zKillboard URLs become links.
  const evil = app.renderCard(card({ rows: [row({ zkill_url: "javascript:alert(1)" })] }));
  assert.ok(!evil.includes("javascript:"));
});

test("renderCard header, unknown system and unresolved pilots", () => {
  const now = Date.parse("2026-12-11T10:00:12Z");
  const html = app.renderCard(card(), { now, meId: "u1" });
  assert.ok(html.includes("Tama") && html.includes("0.3 lowsec"));
  assert.ok(html.includes("scanned by you") && html.includes("12s ago"));
  const other = app.renderCard(card(), { now });
  assert.ok(other.includes("scanned by Alice"));

  const unknown = app.renderCard(card({ system_id: 0, system_name: "", space: "unknown", security: 0 }));
  assert.ok(unknown.includes("Unknown system"));

  const un = app.renderCard(card({ rows: [row({ resolved: false, name: "Ghost", level: "unknown", zkill_url: "" })], unresolved: ["Ghost"] }));
  assert.ok(un.includes("Unresolved") && un.includes("Ghost"));
});

test("renderCard verdict banner has a text label for every level", () => {
  const labels = { danger: "DANGER", caution: "CAUTION", quiet: "QUIET", unknown: "UNKNOWN" };
  for (const [level, label] of Object.entries(labels)) {
    const html = app.renderCard(withVerdict(level));
    assert.ok(html.includes(`verdict-${level}`) && html.includes(`>${label}<`), level);
  }
});

test("renderCard flashes driving rows only when the card was raised", () => {
  const c = withVerdict("danger", { rows: [row(), row({ character_id: 9, name: "Other", level: "low" })] });
  c.result.verdict.driving = [1];
  assert.ok(!app.renderCard(c).includes("flash"));
  c.flash = true;
  const html = app.renderCard(c);
  assert.strictEqual(html.match(/class="row-[a-z]+ flash"/g).length, 1);
});

test("tabTitle picks worst verdict across cards", () => {
  const danger = withVerdict("danger", { rows: [row(), row({ character_id: 2, name: "B" })] });
  danger.result.verdict.driving = [1, 2];
  assert.strictEqual(app.tabTitle([withVerdict("quiet", { system_name: "Jita" }), danger]), "⚠ 2 HIGH · Tama");
  assert.strictEqual(app.tabTitle([withVerdict("quiet", { system_name: "Jita" }), withVerdict("caution")]), "Caution · Tama");
  assert.strictEqual(app.tabTitle([withVerdict("quiet")]), "Quiet · Tama");
  // Unknown is not safe: it outranks quiet.
  assert.strictEqual(app.tabTitle([withVerdict("quiet", { system_name: "Jita" }), withVerdict("unknown")]), "Unknown · Tama");
  assert.strictEqual(app.tabTitle([]), "eve-threat-server");
});

test("shouldAlert only on new or raised danger with sound on", () => {
  const on = { alert_sound: true };
  const off = { alert_sound: false };
  const danger = withVerdict("danger");
  const caution = withVerdict("caution");
  assert.strictEqual(app.shouldAlert({ card: danger, isNew: true }, on), true);
  assert.strictEqual(app.shouldAlert({ card: danger, raised: true }, on), true);
  assert.strictEqual(app.shouldAlert({ card: danger, isNew: true }, off), false);
  assert.strictEqual(app.shouldAlert({ card: danger }, on), false); // an unchanged re-send
  assert.strictEqual(app.shouldAlert({ card: caution, isNew: true, raised: true }, on), false);
  assert.strictEqual(app.shouldAlert({ card: danger, isNew: true }, null), false);
});

test("sortCards newest first", () => {
  const at = (id, created_at) => card({ system_id: id, scan: { created_at } });
  const input = [at(1, "2026-12-11T10:00:00Z"), at(2, "2026-12-11T10:05:00Z"), card({ system_id: 3, scan: null }), at(4, "2026-12-11T10:02:00Z")];
  const before = input.map((c) => c.system_id);
  assert.deepStrictEqual(app.sortCards(input).map((c) => c.system_id), [2, 4, 1, 3]);
  assert.deepStrictEqual(input.map((c) => c.system_id), before, "input is not mutated");
});

test("sessionLabel always says which session", () => {
  assert.strictEqual(app.sessionLabel({ shared: false }), "Personal session");
  assert.strictEqual(app.sessionLabel({ shared: true, owner_name: "Zed", member_count: 3 }), "Channel (owner: Zed) · 3 members");
  assert.strictEqual(app.sessionLabel({ shared: true, is_owner: true, owner_name: "Zed", member_count: 1 }), "Channel (owner: Zed (you)) · 1 member");
});

test("formatAge", () => {
  const now = Date.parse("2026-12-11T12:00:00Z");
  assert.strictEqual(app.formatAge("2026-12-11T11:59:48Z", now), "12s ago");
  assert.strictEqual(app.formatAge("2026-12-11T11:57:00Z", now), "3m ago");
  assert.strictEqual(app.formatAge("2026-12-11T09:00:00Z", now), "3h ago");
  assert.strictEqual(app.formatAge("2026-12-09T12:00:00Z", now), "2d ago");
  assert.strictEqual(app.formatAge(null, now), "never");
});

test("the page has no inline handlers and loads no inline scripts", () => {
  const html = fs.readFileSync(path.join(__dirname, "..", "static", "index.html"), "utf8");
  assert.ok(!/\son[a-z]+\s*=/i.test(html), "inline event handler in index.html");
  assert.ok(!/<script(?![^>]*\bsrc=)[^>]*>/i.test(html), "inline script in index.html");
});

// floatStub is an element with a fixed size whose style records left/top.
function floatStub(w, h) {
  return { offsetWidth: w, offsetHeight: h, style: {} };
}

test("positionFloating goes below when there is no room above and clamps left", () => {
  const ctx = loadApp({ window: { innerWidth: 1000, innerHeight: 800 } });
  const el = floatStub(260, 80);
  ctx.positionFloating(el, { left: 10, top: 20, bottom: 40, width: 20 });
  assert.strictEqual(el.style.top, "48px");
  assert.strictEqual(el.style.left, "8px");
});

test("positionFloating sits above and centred on the anchor when it fits", () => {
  const ctx = loadApp({ window: { innerWidth: 1000, innerHeight: 800 } });
  const el = floatStub(260, 80);
  ctx.positionFloating(el, { left: 400, top: 300, bottom: 320, width: 20 });
  assert.strictEqual(el.style.top, "212px"); // 300 - 8 - 80
  assert.strictEqual(el.style.left, "280px"); // 410 - 130
});

test("positionFloating stays 8 px inside the right and bottom edges", () => {
  const ctx = loadApp({ window: { innerWidth: 1000, innerHeight: 800 } });
  const el = floatStub(260, 80);
  ctx.positionFloating(el, { left: 980, top: 40, bottom: 780, width: 20 });
  assert.strictEqual(el.style.left, "732px"); // 1000 - 260 - 8
  assert.strictEqual(el.style.top, "712px"); // 800 - 80 - 8
});

// buttonStub records click listeners so a test can click it.
function buttonStub(label) {
  const handlers = [];
  return {
    textContent: label,
    dataset: {},
    addEventListener(type, fn) { if (type === "click") handlers.push(fn); },
    click() { for (const fn of handlers) fn({ preventDefault() {} }); },
  };
}

// fakeTimers replaces setTimeout/clearTimeout with a manual clock.
function fakeTimers() {
  let now = 0;
  let seq = 0;
  const pending = new Map();
  return {
    setTimeout(fn, ms) { seq++; pending.set(seq, { fn, at: now + ms }); return seq; },
    clearTimeout(id) { pending.delete(id); },
    advance(ms) {
      now += ms;
      for (const [id, t] of [...pending]) if (t.at <= now) { pending.delete(id); t.fn(); }
    },
  };
}

test("confirmButton asks once, then confirms on the second click", () => {
  const timers = fakeTimers();
  const ctx = loadApp({ setTimeout: timers.setTimeout, clearTimeout: timers.clearTimeout });
  const btn = buttonStub("End channel");
  let confirmed = 0;
  ctx.confirmButton(btn, "Click again to end", () => confirmed++);
  btn.click();
  assert.strictEqual(confirmed, 0);
  assert.strictEqual(btn.textContent, "Click again to end");
  assert.strictEqual(btn.dataset.confirming, "true");
  btn.click();
  assert.strictEqual(confirmed, 1);
  assert.strictEqual(btn.textContent, "End channel");
  assert.strictEqual(btn.dataset.confirming, undefined);
});

test("confirmButton resets after 3 seconds without a second click", () => {
  const timers = fakeTimers();
  const ctx = loadApp({ setTimeout: timers.setTimeout, clearTimeout: timers.clearTimeout });
  const btn = buttonStub("End channel");
  let confirmed = 0;
  ctx.confirmButton(btn, "Click again to end", () => confirmed++);
  btn.click();
  timers.advance(2999);
  assert.strictEqual(btn.textContent, "Click again to end");
  timers.advance(1);
  assert.strictEqual(btn.textContent, "End channel");
  btn.click();
  assert.strictEqual(confirmed, 0, "the first click after a reset only asks again");
});
