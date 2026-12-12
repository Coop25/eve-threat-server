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

// ---------- scan render functions (scan-render.js) ----------

const SETTINGS = { window: "90d", space_filter: "all", high_threat_kills: 3, high_threat_ganks: 1, alert_sound: false };

function detailOpts(over = {}) {
  return { now: Date.parse("2026-12-11T10:00:12Z"), showLow: true, raised: new Map(), settings: SETTINGS, ...over };
}

test("renderRow escapes names, corp and alliance", () => {
  const html = app.renderRow(row({
    name: "<script>a</script>", corp_name: "<script>b</script>", alliance_name: "<script>c</script>",
    reasons: ["<script>d</script>"],
  }), "caution", SETTINGS);
  assert.ok(!html.includes("<script"), html);
  assert.ok(html.includes("&lt;script&gt;a"));
  assert.ok(html.includes("&lt;script&gt;b"));
  assert.ok(html.includes("&lt;script&gt;c"));
});

test("renderRow links by ID in a new tab", () => {
  const html = app.renderRow(row(), undefined, SETTINGS);
  assert.ok(html.includes('href="https://zkillboard.com/character/1/"'), html);
  assert.ok(html.includes('href="https://zkillboard.com/corporation/2/"'));
  assert.ok(html.includes('href="https://zkillboard.com/alliance/3/"'));
  const anchors = html.match(/<a [^>]*>/g) || [];
  assert.ok(anchors.length >= 3);
  for (const a of anchors) assert.ok(a.includes('target="_blank"') && a.includes('rel="noopener"'), a);
  // Only zKillboard URLs become links.
  const evil = app.renderRow(row({ zkill_url: "javascript:alert(1)" }), undefined, SETTINGS);
  assert.ok(!evil.includes("javascript:"));
});

test("renderRow puts hunter tag next to the name and the level badge alone in the last cell", () => {
  const html = app.renderRow(row(), undefined, SETTINGS);
  assert.ok(!html.includes("<br"));
  const cells = html.split("<td").slice(1);
  assert.strictEqual(cells.length, 6);
  assert.ok(cells[0].includes("Bob Hunter") && cells[0].includes('class="tag tag-hunter"'), cells[0]);
  const last = cells[5];
  assert.ok(/^><span class="lvl lvl-high"[^>]*>HIGH<\/span><\/td><\/tr>$/.test(last), last);
});

test("renderRow shows Raised with the previous level in its tooltip", () => {
  const html = app.renderRow(row(), "caution", SETTINGS, { systemName: "Tama" });
  assert.ok(html.includes('class="row-high raised"'), html);
  const m = html.match(/<span class="raised-tag" data-tip="([^"]*)" tabindex="0">/);
  assert.ok(m, html);
  assert.ok(m[1].includes("CAUTION") && m[1].includes("HIGH") && m[1].includes("Tama"), m[1]);
  assert.ok(!app.renderRow(row(), undefined, SETTINGS).includes("raised"));
});

test("tagTip hunter uses hunting_kills and the user's threshold", () => {
  const tip = app.tagTip("hunter", row({ hunting_kills: 5 }), { window: "90d", high_threat_kills: 3 });
  assert.ok(tip.includes("5 hunting kills"), tip);
  assert.ok(tip.includes("90d") && tip.includes("3"), tip);
  const g = app.tagTip("ganker", row({ name: "<i>x</i>", ganks: 2 }), { window: "30d", high_threat_ganks: 1 });
  assert.ok(g.includes("2 highsec ganks") && g.includes("30d") && !g.includes("<i>"), g);
});

test("levelTip shows score, meaning and escaped reasons", () => {
  const tip = app.levelTip(row({ score: 82, reasons: ["<b>41 kills</b>"] }));
  assert.ok(tip.includes("HIGH") && tip.includes("82") && tip.includes("/100"), tip);
  assert.ok(tip.includes("&lt;b&gt;41 kills") && !tip.includes("<b>41"), tip);
});

test("renderDetail links the system to zKillboard", () => {
  const html = app.renderDetail(withVerdict("danger", { rows: [row()] }), detailOpts());
  assert.ok(html.includes('href="https://zkillboard.com/system/30002813/" target="_blank" rel="noopener"'), html);
  assert.ok(html.includes("Tama"));
});

test("renderDetail unknown system has no system link", () => {
  const html = app.renderDetail(card({ system_id: 0, system_name: "", space: "unknown", security: 0 }), detailOpts());
  assert.ok(html.includes("Unknown system"));
  assert.ok(!html.includes("zkillboard.com/system/"), html);
});

test("renderDetail escapes server strings and shows notes", () => {
  const c = withVerdict("danger", { system_name: "<i>Sys</i>", rows: [row()], unresolved: ["<u>Ghost</u>"] });
  c.result.verdict.headline = "<s>bad</s>";
  c.result.verdict.reasons = ["Bob Hunter: <em>why</em>"];
  c.result.verdict.driving = [1];
  c.result.verdict.coverage_warning = "<q>holes</q>";
  c.scan.scanner_character = "<b>me</b>";
  const html = app.renderDetail(c, detailOpts());
  for (const tag of ["<i>", "<s>", "<em>", "<q>", "<u>", "<b>me"]) assert.ok(!html.includes(tag), tag);
  assert.ok(html.includes("Not found, not safe") && html.includes("&lt;u&gt;Ghost"));
  assert.ok(html.includes("&lt;q&gt;holes"));
  assert.ok(html.includes("Driving:") && html.includes('href="https://zkillboard.com/character/1/"'));
});

test("renderDetail with showLow false hides low rows and offers +N more", () => {
  const rows = [row(), row({ character_id: 5, name: "Low One", level: "low", hunter: false }), row({ character_id: 6, name: "Low Two", level: "low", hunter: false })];
  const shown = app.renderDetail(withVerdict("danger", { rows }), detailOpts());
  assert.ok(shown.includes("Low One") && shown.includes('id="low-tg" checked'));
  assert.ok(shown.includes("Show low threat (2)"));
  const hidden = app.renderDetail(withVerdict("danger", { rows }), detailOpts({ showLow: false }));
  assert.ok(!hidden.includes("Low One") && !hidden.includes("Low Two"), hidden);
  assert.ok(hidden.includes("+2 more") && hidden.includes('id="more-low"'), hidden);
  assert.ok(!hidden.includes('id="low-tg" checked'));
});

test("renderDetail renders 300 rows on one line each", () => {
  const rows = [];
  for (let i = 1; i <= 300; i++) rows.push(row({ character_id: i, name: "P" + i, level: i % 3 ? "low" : "caution", score: i % 50, hunter: false }));
  const html = app.renderDetail(withVerdict("caution", { rows }), detailOpts());
  assert.ok(!html.includes("<br"));
  assert.strictEqual((html.match(/<tr class="row-/g) || []).length, 300);
  assert.ok(html.includes('<div class="tbl-frame"><div class="tbl-wrap" id="tbl-wrap">'));
  assert.ok(html.includes('<button type="button" class="below" id="below" hidden tabindex="-1"></button></div>'));
  // Sorted by level rank then score: every caution row comes before every low row.
  const order = [...html.matchAll(/<tr class="row-([a-z]+)/g)].map((m) => m[1]);
  assert.strictEqual(order.lastIndexOf("caution") < order.indexOf("low"), true);
});

test("renderDetail marks raised rows from the raised map", () => {
  const html = app.renderDetail(withVerdict("danger", { rows: [row()] }), detailOpts({ raised: new Map([[1, "low"]]) }));
  assert.ok(html.includes("row-high raised") && html.includes("Raised"));
});

test("renderTile marks the selected tile and shows the verdict word", () => {
  const c = withVerdict("danger", { rows: [row()] });
  c.result.verdict.driving = [1];
  c.result.verdict.headline = "1 known hunter in local";
  const html = app.renderTile(c, { selected: true, meId: "u1", now: Date.parse("2026-12-11T10:00:12Z") });
  assert.ok(html.startsWith('<li><button type="button" class="tile v-danger" data-system="30002813" aria-current="true">'), html);
  assert.ok(html.includes(">DANGER<"));
  assert.ok(html.includes('class="sec sec-low"') && html.includes("0.3") && html.includes("lowsec"));
  assert.ok(html.includes("Driving") && html.includes("Bob Hunter"));
  assert.ok(html.includes("by <b>you</b>") && html.includes("12s ago"));
  assert.ok(html.includes("1 capsuleer"));
  assert.ok(app.renderTile(c, { selected: false }).includes('aria-current="false"'));
});

test("renderTile for unknown-only system says \"unknown\"", () => {
  const c = withVerdict("unknown", {
    rows: [row({ character_id: 0, name: "Ghost", resolved: false, level: "unknown", hunter: false }), row({ character_id: 7, name: "Nobody", level: "unknown", hunter: false })],
  });
  const html = app.renderTile(c, { selected: false });
  assert.ok(html.includes(">UNKNOWN<"));
  assert.ok(html.includes("2 capsuleers, 2 unknown"), html);
  const quiet = app.renderTile(withVerdict("quiet", { rows: [row({ level: "low", hunter: false })] }), { selected: false });
  assert.ok(quiet.includes("1 capsuleer, all low threat"), quiet);
});

test("renderTile security bands", () => {
  const band = (security, space) => app.renderTile(card({ security, space }), { selected: false }).match(/class="sec (sec-[a-z]+)"/)[1];
  assert.strictEqual(band(0.9, "highsec"), "sec-hi");
  assert.strictEqual(band(0.65, "highsec"), "sec-hi");
  assert.strictEqual(band(0.5, "highsec"), "sec-mid");
  assert.strictEqual(band(0.3, "lowsec"), "sec-low");
  assert.strictEqual(band(-0.4, "nullsec"), "sec-null");
  assert.strictEqual(band(-1, "wormhole"), "sec-wh");
});

test("every level badge carries its word", () => {
  const words = { high: "HIGH", caution: "CAUTION", low: "LOW", unknown: "UNKNOWN" };
  for (const [level, word] of Object.entries(words)) {
    const html = app.renderRow(row({ level, hunter: false }), undefined, SETTINGS);
    assert.ok(new RegExp(`class="lvl lvl-${level}"[^>]*>${word}</span>`).test(html), level);
  }
  const verdicts = { danger: "DANGER", caution: "CAUTION", quiet: "QUIET", unknown: "UNKNOWN" };
  for (const [level, word] of Object.entries(verdicts)) {
    assert.ok(app.renderTile(withVerdict(level), { selected: false }).includes(`>${word}<`), level);
    assert.ok(app.renderDetail(withVerdict(level), detailOpts()).includes(`>${word}<`), level);
  }
});

test("renderSystemsEmpty and renderEmptyDetail", () => {
  assert.ok(app.renderSystemsEmpty().includes("No live systems yet. Paste local or scan from the desktop app."));
  assert.ok(typeof app.renderEmptyDetail() === "string" && app.renderEmptyDetail().length > 0);
});
