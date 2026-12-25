const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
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
  assert.ok(/^ class="c-lvl"><button type="button" class="lvl lvl-high"[^>]*>HIGH<\/button><\/td><\/tr>$/.test(last), last);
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

test("tagTip hunter names the pod kills among the hunting kills", () => {
  const tip = app.tagTip("hunter", row({ hunting_kills: 6, pod_kills: 2 }), { window: "90d", high_threat_kills: 3 });
  assert.ok(tip.includes("6 hunting kills (incl. 2 pods)"), tip);
  assert.ok(tip.includes("a pod killed outside highsec"), tip);
  const none = app.tagTip("hunter", row({ hunting_kills: 4, pod_kills: 0 }), { window: "90d", high_threat_kills: 3 });
  assert.ok(none.includes("4 hunting kills") && !none.includes("incl."), none);
});

test("tagTip ganker names the attack battlecruiser kills when they flagged the capsuleer", () => {
  const settings = { window: "30d", high_threat_ganks: 1 };
  const hull = app.tagTip("ganker", row({ ganks: 0, gank_hull_kills: 2 }), settings);
  assert.ok(hull.includes("0 highsec ganks") && hull.includes("you flag at <b>1</b>"), hull);
  assert.ok(hull.includes("<b>2</b> kills in attack battlecruisers (2 flag a ganker)"), hull);
  const ganks = app.tagTip("ganker", row({ ganks: 3 }), settings);
  assert.ok(ganks.includes("3 highsec ganks") && !ganks.includes("attack battlecruisers ("), ganks);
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

test("slim banner: names open the breakdown, reasons and the count strip fold away", () => {
  const c = withVerdict("danger", {
    rows: [row({ character_id: 3, name: "Second" }), row({ name: "<b>Bob</b>" }), row({ character_id: 2, name: "Calm", level: "low" })],
    unresolved: ["Typo Name"],
    verdict: { headline: "Danger: gankers in local", driving: [1, 3], reasons: ["Second: 6 highsec kills"], coverage_warning: "History incomplete" },
  });
  const slim = app.renderDetail(c, detailOpts({ slim: true }));
  const banner = slim.slice(slim.indexOf('<section class="banner'), slim.indexOf("</section>"));
  assert.match(banner, /class="banner slim v-danger"/);
  assert.ok(banner.includes(">DANGER<") && banner.includes(">Gankers in local<"), banner);
  assert.match(banner, /<button type="button" class="drv" id="drv-1" data-breakdown="1" aria-haspopup="dialog">&lt;b&gt;Bob/);
  assert.ok(banner.indexOf('id="drv-1"') < banner.indexOf('id="drv-3"'), "worst first, the verdict's own order");
  assert.ok(!banner.includes("zkillboard.com"), banner);
  assert.match(banner, /<b>2<\/b> high/);
  assert.match(banner, /<b>1<\/b> low/);
  assert.ok(!/caution|unknown/i.test(banner), "zero counts are left out");
  assert.match(banner, /id="banner-toggle" aria-expanded="false"/);
  assert.ok(!slim.includes('class="reasons"') && !slim.includes('class="strip"'), slim);
  assert.ok(slim.includes("History incomplete") && slim.includes("Not found, not safe"), "warnings stay");

  const full = app.renderDetail(c, detailOpts());
  assert.match(full, /id="banner-toggle" aria-expanded="true"/);
  assert.ok(full.includes('class="reasons"') && full.includes('class="strip"') && full.includes("Danger: gankers in local"));
  assert.ok(!full.includes('id="drv-1"'), "the full banner keeps its zKillboard links");
});

test("slim banner of an unknown system still says unknown is not safe", () => {
  const html = app.renderDetail(withVerdict("unknown"), detailOpts({ slim: true }));
  assert.ok(html.includes("Unknown is not the same as safe."), html);
});

test("slimDefault: the remembered choice wins, else kiosk starts slim", () => {
  assert.strictEqual(app.slimDefault("1", false), true);
  assert.strictEqual(app.slimDefault("0", true), false);
  assert.strictEqual(app.slimDefault(null, true), true);
  assert.strictEqual(app.slimDefault(null, false), false);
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

test("renderDetail shows the label warning, escaped, after the coverage note", () => {
  const c = withVerdict("danger", { rows: [row()] });
  c.result.verdict.coverage_warning = "holes";
  c.result.verdict.label_warning = "Gank labels <b>estimated</b>";
  const html = app.renderDetail(c, detailOpts());
  assert.ok(html.includes('class="note note-labels"'));
  assert.ok(html.includes("Gank labels &lt;b&gt;estimated") && !html.includes("<b>estimated"));
  assert.ok(html.indexOf("note-cov") < html.indexOf("note-labels"));
  const none = app.renderDetail(withVerdict("danger", { rows: [row()] }), detailOpts());
  assert.ok(!none.includes("note-labels"));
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

test("renderTile gives the owner a remove button beside the tile, not inside it", () => {
  const c = withVerdict("danger", { rows: [row()] });
  const html = app.renderTile(c, { selected: false, removable: true });
  const tileEnd = html.indexOf("</button>");
  const x = html.indexOf('class="tile-remove"');
  assert.ok(x > tileEnd, html);
  assert.ok(html.includes('data-remove="30002813"') && html.includes('aria-label="Remove ' + app.systemName(c) + '"'), html);
  assert.ok(html.endsWith("</button></li>"));
  assert.ok(!app.renderTile(c, { selected: false }).includes("tile-remove"));
});

test("removeConfirmText says who loses the system", () => {
  assert.strictEqual(app.removeConfirmText("Jita", true), "Remove Jita from the board for everyone?");
  assert.strictEqual(app.removeConfirmText("Jita", false), "Remove Jita from your board?");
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
    assert.ok(new RegExp(`class="lvl lvl-${level}"[^>]*>${word}</(span|button)>`).test(html), level);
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

// ---------- scan sidebar (app.js / common.js) ----------

function ownerSession(over = {}) {
  return {
    session: "c1", shared: true, is_owner: true, owner_name: "coop25", member_count: 2,
    share_url: "https://threat.example.com/s/tok123",
    members: [{ user_id: "1", username: "coop25" }, { user_id: "2", username: "Halvard" }],
    ...over,
  };
}

test("renderSessionBlock personal offers Share as channel, no invite", () => {
  const html = app.renderSessionBlock({ session: "p1", shared: false, is_owner: true, members: [] }, "1");
  assert.ok(html.includes('id="share"'), html);
  assert.ok(html.includes("Share as channel"), html);
  assert.ok(html.includes("Just you"), html);
  assert.ok(!html.includes('id="invite"'), html);
  assert.ok(!html.includes('id="end"'), html);
});

test("renderSessionBlock owner shows members, invite link and End channel", () => {
  const html = app.renderSessionBlock(ownerSession(), "1");
  assert.ok(html.includes('id="invite"'), html);
  assert.ok(html.includes('id="end"'), html);
  assert.ok(html.includes('id="leave"'), html);
  assert.ok(html.includes('id="members"'), html);
  assert.ok(html.includes("Halvard"), html);
  assert.ok(html.includes("You own this channel"), html);
  assert.match(html, /<input[^>]*id="share-url"[^>]*value="https:\/\/threat\.example\.com\/s\/tok123"/);
  assert.match(html, /<input[^>]*id="share-url"[^>]*readonly/);
  assert.ok(html.includes('id="copy-share"'), html);
  assert.match(html, /id="invite-panel"[^>]*hidden/, "the invite panel starts closed");
});

test("renderSessionBlock member sees the owner and count, not the names, and cannot end", () => {
  const html = app.renderSessionBlock(ownerSession({ is_owner: false, owner_name: "Alice", member_count: 5, members: [] }), "2");
  assert.ok(html.includes('id="invite"'), html);
  assert.ok(html.includes('id="leave"'), html);
  assert.ok(!html.includes('id="end"'), html);
  assert.ok(!html.includes('id="members"'), html);
  assert.ok(!html.includes("Halvard"), html);
  assert.ok(html.includes("Owner: Alice"), html);
  assert.ok(html.includes("5</b> members"), html);
});

test("renderSessionBlock escapes owner and member names", () => {
  const owner = app.renderSessionBlock(ownerSession({
    owner_name: "<b>boss</b>",
    members: [{ user_id: "1", username: "<img src=x onerror=1>" }],
    share_url: '"><script>x</script>',
  }), "1");
  for (const raw of ["<b>boss", "<img", "<script"]) assert.ok(!owner.includes(raw), raw + " in " + owner);
  assert.ok(owner.includes("&lt;img src=x onerror=1&gt;"), owner);
  const member = app.renderSessionBlock(ownerSession({ is_owner: false, owner_name: "<i>Al</i>", members: [] }), "2");
  assert.ok(!member.includes("<i>"), member);
  assert.ok(member.includes("Owner: &lt;i&gt;Al&lt;/i&gt;"), member);
});

test("desktopState is on when a token was used in the last 10 minutes", () => {
  const now = Date.parse("2026-12-12T12:00:00Z");
  const at = (min) => new Date(now - min * 60000).toISOString();
  assert.strictEqual(app.desktopState([{ last_used_at: at(9) }], now), "on");
  assert.strictEqual(app.desktopState([{ last_used_at: at(11) }], now), "off");
  assert.strictEqual(app.desktopState([{ last_used_at: null }], now), "off");
  assert.strictEqual(app.desktopState([{ last_used_at: null }, { last_used_at: at(11) }, { last_used_at: at(2) }], now), "on");
  assert.strictEqual(app.desktopState([], now), "off");
  assert.strictEqual(app.desktopState(null, now), "off");
});

test("desktopState ignores tokens that cannot send scans: another tool uses those", () => {
  const now = Date.parse("2026-12-12T12:00:00Z");
  const last_used_at = new Date(now - 60000).toISOString();
  assert.strictEqual(app.desktopState([{ last_used_at, can_scan: false }], now), "off");
  assert.strictEqual(app.desktopState([{ last_used_at, can_scan: true }], now), "on");
  assert.strictEqual(app.desktopState([{ last_used_at, can_scan: false }, { last_used_at, can_scan: true }], now), "on");
});

// settingsDom is a stub page with the sidebar's radio groups, checkboxes and numbers.
function settingsDom() {
  const radio = (name, value) => ({ name, value, checked: false, type: "radio" });
  const radios = [
    ...["7d", "30d", "90d", "1y"].map((v) => radio("window", v)),
    ...["all", "highsec", "lowsec", "nullsec", "wormhole"].map((v) => radio("space", v)),
  ];
  const els = {
    structures: { checked: false }, deployables: { checked: false }, padding: { checked: false },
    kills: { value: "" }, ganks: { value: "" }, nearby: { value: "" }, sound: { checked: false },
  };
  return {
    body: { dataset: {} },
    addEventListener() {},
    getElementById: (id) => els[id] || null,
    querySelectorAll(sel) {
      const m = /^input\[name="([a-z_]+)"\]$/.exec(sel);
      return m ? radios.filter((r) => r.name === m[1]) : [];
    },
    radios,
  };
}

test("readSettingsForm and fillSettingsForm round-trip through radio groups", () => {
  const ctx = loadApp();
  const dom = settingsDom();
  ctx.document = dom;
  const s = {
    window: "30d", space_filter: "lowsec", include_structures: false, include_deployables: true, include_padding: false,
    high_threat_kills: 5, high_threat_ganks: 2, nearby_jumps: 3, alert_sound: true,
  };
  ctx.fillSettingsForm(s);
  assert.deepStrictEqual(dom.radios.filter((r) => r.checked).map((r) => r.name + "=" + r.value), ["window=30d", "space=lowsec"]);
  assert.deepStrictEqual(JSON.parse(JSON.stringify(ctx.readSettingsForm())), s);
  ctx.fillSettingsForm({ ...s, window: "1y", space_filter: "wormhole" });
  assert.deepStrictEqual(dom.radios.filter((r) => r.checked).map((r) => r.value), ["1y", "wormhole"]);
  // Settings saved before the nearby check existed read as 0 (off).
  const { nearby_jumps: _drop, ...old } = s;
  ctx.fillSettingsForm(old);
  assert.strictEqual(ctx.readSettingsForm().nearby_jumps, 0);
});

// ---------- tooltips, tiles and the detail (scan-render.js) ----------

// decodeAttr undoes the one escapeHtml pass an attribute value gets, like the
// browser does for el.dataset.tip.
function decodeAttr(s) {
  return s.replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
}

function dataTips(html) {
  return [...html.matchAll(/data-tip="([^"]*)"/g)].map((m) => decodeAttr(m[1]));
}

test("a decoded data-tip never carries markup from server strings", () => {
  const evil = "<script>alert(1)</script>";
  const r = row({ name: evil, ganker: true, ganks: 2, reasons: [evil], last_kill: "2026-12-11T09:00:00Z" });
  const html = app.renderRow(r, "low", SETTINGS, { systemName: evil, now: Date.parse("2026-12-11T10:00:12Z") });
  const tips = dataTips(html);
  assert.strictEqual(tips.length, 4, "hunter, ganker, raised and level tips");
  for (const tip of tips) {
    assert.ok(!tip.includes("<script"), tip);
    assert.ok(tip.includes("&lt;script&gt;"), tip);
  }
  const raised = app.raisedTip(r, "low", evil, Date.parse("2026-12-11T10:00:12Z"));
  assert.ok(!raised.includes("<script") && raised.includes("&lt;script&gt;alert(1)"), raised);
});

test("tagTip leaves out the window clause until settings load", () => {
  for (const settings of [null, undefined, {}]) {
    const h = app.tagTip("hunter", row({ hunting_kills: 4 }), settings);
    assert.ok(h.includes("4 hunting kills") && !h.includes("window") && !h.includes("you flag at"), h);
    const g = app.tagTip("ganker", row({ ganks: 1 }), settings);
    assert.ok(g.includes("1 highsec gank") && !g.includes("window") && !g.includes("you flag at"), g);
  }
  const full = app.tagTip("hunter", row({ hunting_kills: 4 }), SETTINGS);
  assert.ok(full.includes("in your 90d window (you flag at <b>3</b>)"), full);
});

test("renderDetail names the system in the Raised tooltip", () => {
  const html = app.renderDetail(withVerdict("danger", { rows: [row()] }), detailOpts({ raised: new Map([[1, "caution"]]) }));
  const tip = dataTips(html).find((t) => t.includes("Raised"));
  assert.ok(tip && tip.includes("on this scan of Tama"), tip);
});

test("renderDetail shows expires in only when the scan has expires_at, as a ticking time", () => {
  const none = app.renderDetail(card(), detailOpts());
  assert.ok(!none.includes("expires"), none);
  const c = card();
  c.scan.expires_at = "2026-12-11T10:05:12Z";
  const html = app.renderDetail(c, detailOpts());
  assert.ok(html.includes('expires in <time class="exp" data-expires="2026-12-11T10:05:12Z">5m</time>'), html);
});

test("renderTile is valid inside a button: spans, no divs, and the badge sits in the top line", () => {
  const html = app.renderTile(withVerdict("danger", { rows: [row()] }), { selected: false });
  assert.ok(!html.includes("<div"), html);
  assert.ok(html.includes('<span class="t-top">') && html.includes('<span class="t-head">') && html.includes('<span class="mix"'), html);
});

// ---------- live stream wiring (app.js) ----------

// streamApp loads the app with renderAll and timers stubbed out, and returns
// the vm context plus its top-level `state`.
function streamApp() {
  const ctx = loadApp({ setTimeout: () => 0, clearTimeout() {} });
  ctx.renderAll = () => {};
  const state = vm.runInContext("state", ctx);
  return { ctx, state };
}

function cardEv(c, over = {}) {
  return JSON.stringify({ system_id: c.system_id, card: c, scan: c.scan, ...over });
}

test("selection follows pickSelected after an expiry", () => {
  const { ctx, state } = streamApp();
  const danger = withVerdict("danger", { system_id: 1, system_name: "A", rows: [row()] });
  const quiet = withVerdict("quiet", { system_id: 2, system_name: "B" });
  const caution = withVerdict("caution", { system_id: 3, system_name: "C" });
  ctx.onCardEvent(cardEv(quiet));
  assert.strictEqual(state.selected, 2, "the only system is selected");
  ctx.onCardEvent(cardEv(danger));
  assert.strictEqual(state.selected, 2, "a worse system does not steal the selection");
  ctx.onCardEvent(cardEv(caution));
  ctx.onExpiredEvent(JSON.stringify({ system_id: 2 }));
  assert.strictEqual(state.selected, 1, "falls back to the worst system");
  ctx.onExpiredEvent(JSON.stringify({ system_id: 1 }));
  assert.strictEqual(state.selected, 3);
  ctx.onExpiredEvent(JSON.stringify({ system_id: 3 }));
  assert.strictEqual(state.selected, null);
  ctx.onExpiredEvent("not json");
  assert.strictEqual(state.selected, null);
});

test("a removed or expired system leaves no scanning tile behind", () => {
  const { ctx, state } = streamApp();
  ctx.onCardStartEvent(JSON.stringify({ system_id: 2, card: { system_id: 2, system_name: "B", total: 300, scanning: true }, scan: { submitted_by: "u1", created_at: "2026-12-11T10:00:00Z" } }));
  state.progress.set(2, { stage: "names", done: 100, total: 300, at: Date.now() });
  ctx.onExpiredEvent(JSON.stringify({ system_id: 2 }));
  assert.strictEqual(state.progress.has(2), false);
  assert.strictEqual(ctx.scanningTiles(), "");
});

test("raised memory survives a stream reopen", () => {
  const { ctx, state } = streamApp();
  const scan1 = { submitted_by: "u1", created_at: "2026-12-11T10:00:00Z" };
  const scan2 = { submitted_by: "u1", created_at: "2026-12-11T10:04:00Z" };
  ctx.onCardEvent(cardEv(withVerdict("caution", { rows: [row({ level: "caution" })], scan: scan1 })));
  assert.strictEqual(state.cards.get(30002813).raisedFrom.size, 0, "first sight is never raised");
  ctx.onStreamOpen();
  assert.strictEqual(state.cards.size, 0, "cards start over on reopen");
  // The server resends the live card first, then a new scan raises Bob.
  ctx.onCardEvent(cardEv(withVerdict("caution", { rows: [row({ level: "caution" })], scan: scan1 })));
  ctx.onCardEvent(cardEv(withVerdict("danger", { rows: [row({ level: "high" })], scan: scan2 }), { raised: true }));
  assert.strictEqual(JSON.stringify([...state.cards.get(30002813).raisedFrom]), JSON.stringify([[1, "caution"]]));
  ctx.onStreamOpen();
  ctx.onCardEvent(cardEv(withVerdict("danger", { rows: [row({ level: "high" })], scan: scan2 })));
  assert.strictEqual(JSON.stringify([...state.cards.get(30002813).raisedFrom]), JSON.stringify([[1, "caution"]]), "the same scan keeps its Raised tag after a reopen");
});

test("cards for unknown systems (system_id 0) do not break selection", () => {
  const { ctx, state } = streamApp();
  const a = withVerdict("unknown", { system_id: 0, system_name: "", space: "unknown", rows: [row({ character_id: 4, level: "unknown" })] });
  const b = withVerdict("caution", { system_id: 0, system_name: "", space: "unknown", rows: [row({ character_id: 5, level: "caution" })] });
  ctx.onCardEvent(cardEv(a));
  ctx.onCardEvent(cardEv(b));
  assert.strictEqual(state.cards.size, 1);
  assert.strictEqual(state.selected, 0);
  ctx.onExpiredEvent(JSON.stringify({ system_id: 0 }));
  assert.strictEqual(state.selected, null);
});

test("a picked system wins the selection back after a stream reopen; unpicked, the burst selects the worst", () => {
  const { ctx, state } = streamApp();
  const danger = withVerdict("danger", { system_id: 1, system_name: "A", rows: [row()] });
  const quiet = withVerdict("quiet", { system_id: 2, system_name: "B" });
  ctx.onStreamOpen();
  ctx.onCardEvent(cardEv(quiet));
  ctx.onCardEvent(cardEv(danger));
  assert.strictEqual(state.selected, 1, "the first burst ends on the worst system");
  assert.strictEqual(ctx.selectSystem(2), true);
  assert.strictEqual(state.selected, 2);
  assert.strictEqual(ctx.selectSystem(99), false, "a system that is not live cannot be picked");
  ctx.onStreamOpen();
  ctx.onCardEvent(cardEv(danger));
  assert.strictEqual(state.selected, 1);
  ctx.onCardEvent(cardEv(quiet));
  assert.strictEqual(state.selected, 2, "the picked system is selected again once it is back");
});

test("a picked system missing from a reopened stream does not pin the selection", () => {
  const { ctx, state } = streamApp();
  const mk = (id, level) => withVerdict(level, { system_id: id, system_name: "S" + id });
  ctx.onCardEvent(cardEv(mk(5, "quiet")));
  assert.strictEqual(ctx.selectSystem(5), true);
  ctx.onStreamOpen(); // e.g. joined another channel; system 5 is not in the new burst
  ctx.onCardEvent(cardEv(mk(1, "quiet")));
  ctx.onCardEvent(cardEv(mk(2, "danger")));
  assert.strictEqual(state.selected, 2, "the burst ends on the worst system");
  ctx.onSettled();
  assert.strictEqual(state.wanted, null, "a pick that did not come back is dropped when the burst settles");
  ctx.onCardEvent(cardEv(mk(5, "quiet")));
  assert.strictEqual(state.selected, 2, "a later return does not steal the selection");
});

test("the user's own scan takes the selection once, on its first card", () => {
  const { ctx, state } = streamApp();
  const scrolled = [];
  ctx.scrollToTile = (id) => { scrolled.push(id); return null; };
  state.me = { user: { id: "me" } };
  const mine = { id: 7, submitted_by: "me", created_at: "2026-12-11T10:00:00Z" };
  const theirs = { id: 8, submitted_by: "u2", created_at: "2026-12-11T10:00:00Z" };
  const danger = withVerdict("danger", { system_id: 1, system_name: "A", rows: [row()], scan: theirs });
  const quiet = (over = {}) => withVerdict("quiet", { system_id: 2, system_name: "B", scan: mine, ...over });
  ctx.onCardEvent(cardEv(danger));
  assert.strictEqual(state.selected, 1);
  ctx.onCardStartEvent(JSON.stringify({ system_id: 2, card: { system_id: 2, system_name: "B", total: 1, scanning: true }, scan: mine }));
  assert.strictEqual(state.selected, 2, "my scan takes the selection from a worse system on its card_start");
  assert.deepStrictEqual(scrolled, [2]);
  assert.strictEqual(ctx.selectSystem(1), true);
  ctx.onCardEvent(cardEv(quiet()));
  assert.strictEqual(state.selected, 1, "the same scan's later cards leave the user's pick alone");
  ctx.onCardEvent(cardEv(withVerdict("caution", { system_id: 3, system_name: "C", scan: { ...theirs, id: 9 } })));
  assert.strictEqual(state.selected, 1, "someone else's scan does not take it");
  ctx.onCardEvent(cardEv(quiet({ scan: { ...mine, id: 10 } })));
  assert.strictEqual(state.selected, 2, "my next scan of the system takes it again");
  assert.deepStrictEqual(scrolled, [2, 2]);
});

test("the user's own scans in a reopened stream's burst do not take the selection", () => {
  const { ctx, state } = streamApp();
  ctx.scrollToTile = () => null;
  state.me = { user: { id: "me" } };
  ctx.onStreamOpen();
  ctx.onCardEvent(cardEv(withVerdict("quiet", { system_id: 2, system_name: "B", scan: { id: 7, submitted_by: "me" } })));
  ctx.onCardEvent(cardEv(withVerdict("danger", { system_id: 1, system_name: "A", rows: [row()], scan: { id: 8, submitted_by: "u2" } })));
  assert.strictEqual(state.selected, 1, "the burst still ends on the worst system");
  assert.strictEqual(state.wanted, null);
});

test("the tooltip's aria-describedby is removed when it hides", () => {
  const ctx = loadApp();
  const attrs = {};
  const el = {
    dataset: { tip: "<p>x</p>" },
    setAttribute: (k, v) => { attrs[k] = v; },
    removeAttribute: (k) => { delete attrs[k]; },
    getBoundingClientRect: () => ({ left: 10, top: 100, bottom: 120, width: 20, height: 20 }),
  };
  const tip = { innerHTML: "", offsetWidth: 300, offsetHeight: 80, style: {}, classList: { add() {}, remove() {} } };
  ctx.document = { ...ctx.document, getElementById: (id) => (id === "ftip" ? tip : null) };
  ctx.window = { innerWidth: 1000, innerHeight: 800 };
  ctx.showTip(el);
  assert.strictEqual(attrs["aria-describedby"], "ftip");
  ctx.hideTip();
  assert.strictEqual(attrs["aria-describedby"], undefined);
});

test("the detail is not an aria-live region", () => {
  const html = fs.readFileSync(path.join(__dirname, "..", "static", "index.html"), "utf8");
  assert.ok(/<main class="col detail" id="detail">/.test(html), "detail without aria-live");
});

// tipApp loads the app with a stub #ftip and a focusable element whose rect the test moves.
function tipApp() {
  const ctx = loadApp();
  const tip = { innerHTML: "", offsetWidth: 100, offsetHeight: 40, style: {}, on: false };
  tip.classList = { add: () => { tip.on = true; }, remove: () => { tip.on = false; } };
  const el = {
    dataset: { tip: "<p>x</p>" }, rect: { left: 100, right: 120, top: 300, bottom: 320, width: 20, height: 20 },
    setAttribute() {}, removeAttribute() {},
    getBoundingClientRect() { return this.rect; },
  };
  const wrap = { contains: (n) => n === el, getBoundingClientRect: () => ({ left: 0, right: 800, top: 200, bottom: 600 }) };
  ctx.document = { ...ctx.document, activeElement: el, getElementById: (id) => (id === "ftip" ? tip : null) };
  ctx.window = { innerWidth: 1000, innerHeight: 800 };
  return { ctx, tip, el, wrap };
}

test("a scroll keeps the tooltip of a focused element and moves it along", () => {
  const { ctx, tip, el, wrap } = tipApp();
  ctx.showTip(el);
  assert.strictEqual(tip.top, undefined);
  el.rect = { left: 100, right: 120, top: 250, bottom: 270, width: 20, height: 20 };
  ctx.onTipScroll({ target: wrap });
  assert.strictEqual(tip.on, true, "the focus-induced scroll keeps the tooltip");
  assert.strictEqual(tip.style.top, 250 - 8 - 40 + "px", "it follows the element");
});

test("a scroll hides the tooltip once the focused element leaves its scroller", () => {
  const { ctx, tip, el, wrap } = tipApp();
  ctx.showTip(el);
  el.rect = { left: 100, right: 120, top: 170, bottom: 190, width: 20, height: 20 };
  ctx.onTipScroll({ target: wrap });
  assert.strictEqual(tip.on, false);
});

test("a scroll hides the tooltip of an element that only has the mouse", () => {
  const { ctx, tip, el, wrap } = tipApp();
  ctx.document.activeElement = null;
  ctx.showTip(el);
  ctx.onTipScroll({ target: wrap });
  assert.strictEqual(tip.on, false);
});

test("the tile row leaves the wheel alone on phones", () => {
  for (const phone of [false, true]) {
    const ul = { scrollWidth: 2000, clientWidth: 500, scrollLeft: 100 };
    const ctx = loadApp({ getComputedStyle: () => ({ flexDirection: "row" }) });
    ctx.window = { matchMedia: () => ({ matches: phone }) };
    ctx.document = { ...ctx.document, getElementById: (id) => (id === "tiles" ? ul : null) };
    let prevented = false;
    ctx.onTilesWheel({ currentTarget: ul, deltaX: 0, deltaY: 40, deltaMode: 0, preventDefault: () => { prevented = true; } });
    assert.strictEqual(prevented, !phone, phone ? "phone" : "desktop");
    assert.strictEqual(ul.scrollLeft, phone ? 100 : 140);
  }
});

test("membersShown keeps three rows and makes room for +N more", () => {
  // Two chips per row, five rows.
  const tops = [0, 0, 30, 30, 60, 60, 90, 90, 120, 120];
  assert.strictEqual(app.membersShown(tops, () => true), 6, "rows one to three when +N fits after them");
  const asked = [];
  assert.strictEqual(app.membersShown(tops, (k) => { asked.push(k); return k <= 5; }), 5, "one chip gives way to +N more");
  assert.deepStrictEqual(asked, [6, 5]);
  assert.strictEqual(app.membersShown([0, 0, 30, 60], () => false), 4, "three rows or fewer show everyone");
  assert.strictEqual(app.membersShown([0, 30, 60, 90], () => false), 0, "never below zero");
});

test("renderRow names its row for focus restore", () => {
  assert.ok(app.renderRow(row({ character_id: 7 }), undefined, SETTINGS).includes('data-row="7"'));
  assert.ok(app.renderRow(row({ character_id: 0, name: "<x>" }), undefined, SETTINGS).includes('data-row="&lt;x&gt;"'));
});

test("a rebuilt detail gets focus back on the same control of the same row", () => {
  const ctx = loadApp();
  const oldTr = { dataset: { row: "7" }, querySelectorAll: () => [] };
  const focused = { id: "", classList: { contains: (c) => c === "tag-ganker" }, closest: () => oldTr };
  const box = { contains: (n) => n === focused };
  ctx.document = { ...ctx.document, activeElement: focused };
  const key = ctx.detailFocusKey(box);
  assert.deepStrictEqual(JSON.parse(JSON.stringify(key)), { row: "7", control: "tag-ganker", org: -1 });
  let got = null;
  const fresh = { focus: (o) => { got = o; } };
  const newTr = { dataset: { row: "7" }, querySelector: (sel) => (sel === ".tag-ganker" ? fresh : null) };
  const other = { dataset: { row: "8" }, querySelector: () => { throw new Error("wrong row"); } };
  ctx.restoreDetailFocus({ querySelectorAll: () => [other, newTr] }, key);
  assert.ok(got && got.preventScroll === true, "focused without scrolling");
  ctx.document.activeElement = { id: "x" };
  assert.strictEqual(ctx.detailFocusKey(box), null, "focus outside the detail is left alone");
});

test("drivers without a zKillboard link are separate chips", () => {
  const c = withVerdict("danger", { rows: [row({ character_id: 1, name: "Alice", zkill_url: "" }), row({ character_id: 2, name: "Bob", zkill_url: "" })] });
  c.result.verdict.driving = [1, 2];
  const html = app.renderDetail(c, detailOpts());
  assert.ok(html.includes('<span class="drv">Alice</span><span class="drv">Bob</span>'), html);
});

test("avatarImg only shows Discord CDN images, escaped, with a size", () => {
  const ok = app.avatarImg("https://cdn.discordapp.com/avatars/1/abc.png", 48);
  assert.match(ok, /^<img class="av-img" src="https:\/\/cdn\.discordapp\.com\/avatars\/1\/abc\.png\?size=48"/);
  assert.match(ok, /referrerpolicy="no-referrer"/);
  assert.match(ok, /alt=""/);
  assert.strictEqual(app.avatarImg("https://evil.example/x.png"), "");
  assert.strictEqual(app.avatarImg("javascript:alert(1)"), "");
  assert.strictEqual(app.avatarImg(""), "");
  assert.strictEqual(app.avatarImg(undefined), "");
  assert.doesNotMatch(app.avatarImg('https://cdn.discordapp.com/a/"><script>.png'), /<script|"><script/);
});

test("member chips show the Discord avatar over the initials", () => {
  const html = app.memberChip({ user_id: "1", username: "Alice", avatar_url: "https://cdn.discordapp.com/avatars/1/abc.png" }, 0, "1");
  assert.match(html, /<span class="av av-0"[^>]*>AL<img class="av-img"/);
  const plain = app.memberChip({ user_id: "2", username: "Bob", avatar_url: "" }, 1, "1");
  assert.doesNotMatch(plain, /<img/);
});

// ---------- scan progress and streamed cards ----------

const SYS = 30002813;
function startEv(over = {}, scan = { id: 11, submitted_by: "u1", created_at: "2026-12-15T10:00:00Z" }) {
  return JSON.stringify({
    system_id: SYS,
    card: { system_id: SYS, system_name: "Tama", security: 0.3, space: "lowsec", compared: false, arrived: [], left: [], total: 3, scanning: true, ...over },
    scan,
  });
}
function rowsEv(rows, level, scored, over = {}) {
  return JSON.stringify({ system_id: SYS, rows, verdict: { level, headline: "h", driving: [], reasons: [] }, groups: [], scored, total: 3, raised: false, ...over });
}
function doneEv(level, over = {}) {
  return JSON.stringify({ system_id: SYS, verdict: { level, headline: "h", driving: [], reasons: [] }, groups: [], unresolved: [], watch: {}, hash: "x", raised: false, ...over });
}
const keyed = (over = {}) => row({ key: String(over.name || "Bob Hunter").toLowerCase(), ...over });

// soundApp is streamApp with the sound on and beeps counted.
function soundApp() {
  const { ctx, state } = streamApp();
  let beeps = 0;
  ctx.beep = () => { beeps++; };
  state.settings = { alert_sound: true };
  return { ctx, state, beeps: () => beeps };
}

test("progressText says what the scan is doing, with thousands separators", () => {
  assert.strictEqual(app.progressText({ stage: "names", done: 1500, total: 3120 }), "Looking up names 1,500 / 3,120");
  assert.strictEqual(app.progressText({ stage: "names", done: 0, total: 7 }), "Looking up names 0 / 7");
  assert.strictEqual(app.progressText({ stage: "scoring", done: 620, total: 1738 }), "Scoring 620 / 1,738");
});

test("renderTile shows a progress bar while its system is being scanned", () => {
  const c = withVerdict("quiet", { rows: [row({ level: "low", hunter: false })] });
  const html = app.renderTile(c, { selected: false, progress: { stage: "names", done: 1500, total: 3000 } });
  assert.ok(html.includes('class="prog"') && html.includes("width:50%"), html);
  assert.ok(html.includes("Looking up names 1,500 / 3,000"), html);
  assert.ok(!/<div/.test(html), "a tile is a button: spans only");
  const scoring = app.renderTile(c, { selected: false, progress: { stage: "scoring", done: 620, total: 1738 } });
  assert.ok(scoring.includes('class="prog"') && scoring.includes("width:36%") && scoring.includes("Scoring 620 / 1,738"), scoring);
  assert.ok(!app.renderTile(c, { selected: false }).includes('class="prog'), "no bar without progress");
});

test("renderScanningTile stands in for a system with no card yet", () => {
  const html = app.renderScanningTile(30002813, { stage: "names", done: 0, total: 3120, names: 3120 }, "<Tama>");
  assert.ok(html.includes("&lt;Tama&gt;") && !html.includes("<Tama>"), html);
  assert.ok(html.includes("Scanning 3,120 capsuleers…"), html);
  assert.ok(html.includes('data-system="30002813"') && html.includes('class="prog"'), html);
  assert.ok(html.includes(">SCANNING<"), "the badge is a word, not only a colour");
  const unnamed = app.renderScanningTile(0, { stage: "names", done: 0, total: 1, names: 1 }, "");
  assert.ok(unnamed.includes("Scanning…") && unnamed.includes("Scanning 1 capsuleer…"), unnamed);
});

test("renderDetail of a scanning card: progress on top, what is left to score under the rows", () => {
  const c = withVerdict("danger", { scanning: true, scored: 620, total: 1738, rows: [row()] });
  const html = app.renderDetail(c, detailOpts({ progress: { stage: "scoring", done: 620, total: 1738 } }));
  assert.ok(html.indexOf("d-prog") < html.indexOf("d-head") && html.includes("Scoring 620 / 1,738"), "progress line at the top");
  assert.ok(html.includes("… 620 scored, 1,118 to go"), html);
  assert.ok(html.indexOf("Bob Hunter") < html.indexOf("to go"), "the line is under the rows");
  const empty = app.renderDetail(withVerdict("unknown", { scanning: true, scored: 0, total: 3, rows: [] }), detailOpts());
  assert.ok(!empty.includes("Nobody in local"), "a scan with nothing scored yet is not an empty local");
  assert.ok(empty.includes("… 0 scored, 3 to go"), empty);
  const done = app.renderDetail(withVerdict("quiet"), detailOpts());
  assert.ok(!done.includes("d-prog") && !done.includes("to go"), "no progress or to-go line on a finished card");
});

test("a start then a danger batch beeps once and alerts; later batches and the done do not", () => {
  const { ctx, state, beeps } = soundApp();
  ctx.onCardStartEvent(startEv());
  assert.ok(state.cards.has(SYS), "the card opens on card_start");
  assert.strictEqual(state.cards.get(SYS).scanning, true);
  assert.strictEqual(beeps(), 0);
  ctx.onCardRowsEvent(rowsEv([keyed()], "danger", 1));
  assert.strictEqual(beeps(), 1, "the batch that makes it danger alerts at once");
  assert.ok(state.alerts.has(SYS), "corner alert");
  ctx.onCardRowsEvent(rowsEv([keyed({ name: "Cy", character_id: 2 })], "danger", 2));
  assert.strictEqual(beeps(), 1, "a following danger batch does not beep");
  ctx.onCardRowsEvent(rowsEv([keyed({ name: "Cy", character_id: 2 })], "danger", 2));
  ctx.onCardDoneEvent(doneEv("danger"));
  assert.strictEqual(beeps(), 1, "the done does not repeat the alert");
  assert.strictEqual(state.cards.get(SYS).rows.length, 2, "rows merged by key");
  assert.strictEqual(state.cards.get(SYS).scanning, false);
});

test("a danger batch in the start-up burst does not alert", () => {
  const { ctx, state, beeps } = soundApp();
  ctx.onStreamOpen();
  ctx.onCardStartEvent(startEv());
  ctx.onCardRowsEvent(rowsEv([keyed()], "danger", 1));
  assert.strictEqual(beeps(), 0);
  assert.strictEqual(state.alerts.size, 0);
});

test("a re-scan of a danger system keeps it danger and alerting until a calmer card_done", () => {
  const { ctx, state, beeps } = soundApp();
  ctx.onCardStartEvent(startEv());
  ctx.onCardRowsEvent(rowsEv([keyed()], "danger", 3));
  ctx.onCardDoneEvent(doneEv("danger"));
  assert.strictEqual(beeps(), 1);
  ctx.onCardStartEvent(startEv({ compared: true }, { id: 12, submitted_by: "u1", created_at: "2026-12-15T10:05:00Z" }));
  const c = state.cards.get(SYS);
  assert.strictEqual(c.result.verdict.level, "danger", "the tile stays danger while the new scan runs");
  assert.strictEqual(c.scanning, true);
  assert.strictEqual(c.rows.length, 1, "rows of capsuleers still there stay");
  assert.ok(state.alerts.has(SYS), "the alert is not cleared by the start");
  ctx.onCardRowsEvent(rowsEv([keyed({ level: "low", hunter: false })], "caution", 1));
  assert.ok(state.alerts.has(SYS), "nor mid-scan");
  ctx.onCardDoneEvent(doneEv("quiet"));
  assert.ok(!state.alerts.has(SYS), "a finished calmer verdict clears it");
  assert.strictEqual(beeps(), 1, "the re-scan was not new: no beep");
});

test("a re-scan's start hides the previous scan's unresolved names", () => {
  const { ctx, state } = streamApp();
  ctx.onCardStartEvent(startEv());
  ctx.onCardDoneEvent(doneEv("quiet", { unresolved: ["Typo Name"] }));
  assert.deepStrictEqual([...state.cards.get(SYS).unresolved], ["Typo Name"]);
  ctx.onCardStartEvent(startEv({}, { id: 12, created_at: "2026-12-15T10:05:00Z" }));
  assert.strictEqual(state.cards.get(SYS).unresolved.length, 0);
  assert.ok(!app.renderDetail(state.cards.get(SYS), detailOpts()).includes("Typo Name"));
});

test("scan_failed shows the stopped text in place of the bar and keeps the rows", () => {
  const { ctx, state } = streamApp();
  ctx.onCardStartEvent(startEv());
  ctx.onCardRowsEvent(rowsEv([keyed()], "danger", 1));
  assert.ok(state.progress.has(SYS));
  ctx.onScanFailedEvent(JSON.stringify({ system_id: SYS, reason: "name lookup at CCP failed" }));
  const c = state.cards.get(SYS);
  assert.strictEqual(c.rows.length, 1, "rows scored so far stay");
  assert.strictEqual(c.result.verdict.level, "danger", "the tile keeps its worst-so-far level");
  assert.ok(!state.progress.has(SYS), "no endless spinner");
  const tile = app.renderTile(c, { selected: false });
  assert.ok(tile.includes("Scan stopped: name lookup at CCP failed") && !tile.includes('class="prog'), tile);
  const detail = app.renderDetail(c, detailOpts());
  assert.ok(detail.includes("Scan stopped: name lookup at CCP failed") && !detail.includes("to go"), detail);
  assert.ok(app.renderDetail(withVerdict("quiet", { failed: "<x>" }), detailOpts()).includes("Scan stopped: &lt;x&gt;"), "the reason is escaped");
  ctx.onCardStartEvent(startEv({}, { id: 12, created_at: "2026-12-15T10:05:00Z" }));
  assert.ok(!state.cards.get(SYS).failed, "a new scan clears the failure");
});

test("progress: names lookup until the first batch, then scoring; done clears it", () => {
  const { ctx, state } = streamApp();
  ctx.onCardStartEvent(startEv({ total: 1738 }));
  assert.strictEqual(state.progress.get(SYS).stage, "scoring");
  ctx.onProgressEvent(JSON.stringify({ system_id: SYS, stage: "names", done: 0, total: 1738 }));
  ctx.onProgressEvent(JSON.stringify({ system_id: SYS, stage: "names", done: 250, total: 1738 }));
  let p = state.progress.get(SYS);
  assert.strictEqual(p.stage, "names");
  assert.strictEqual(p.done, 250);
  ctx.onProgressEvent("not json");
  ctx.onCardRowsEvent(JSON.stringify({ system_id: SYS, rows: [keyed()], verdict: { level: "danger" }, groups: [], scored: 100, total: 1738 }));
  p = state.progress.get(SYS);
  assert.deepStrictEqual([p.stage, p.done, p.total], ["scoring", 100, 1738]);
  ctx.onProgressEvent(JSON.stringify({ system_id: SYS, stage: "names", done: 500, total: 1738 }));
  assert.strictEqual(state.progress.get(SYS).stage, "scoring", "names lookup after the first batch does not take the bar back");
  ctx.onCardDoneEvent(doneEv("danger"));
  assert.ok(!state.progress.has(SYS), "card_done clears it");
  assert.strictEqual(state.scanDone.id, SYS, "the corner says the scan is done");

  const map = new Map([[1, { stage: "names", done: 1, total: 2, names: 2, at: 1000 }], [2, { stage: "scoring", done: 0, total: 2, names: 2, at: 50000 }]]);
  assert.strictEqual(app.pruneProgress(map, 61000), true);
  assert.deepStrictEqual([...map.keys()], [2], "60 s without news drops it");
  assert.strictEqual(app.pruneProgress(map, 61000), false);
  ctx.onProgressEvent(JSON.stringify({ system_id: 9, stage: "names", done: 0, total: 3 }));
  ctx.onStreamOpen();
  assert.strictEqual(state.progress.size, 0, "a reopened stream starts without progress");
});

test("a reconnect snapshot of a card still scanning shows its progress; a finished one clears it", () => {
  const { ctx, state } = streamApp();
  ctx.onStreamOpen();
  ctx.onCardEvent(cardEv(withVerdict("danger", { scanning: true, scored: 620, total: 1738, rows: [keyed()], scan: { id: 11 } })));
  const p = state.progress.get(SYS);
  assert.deepStrictEqual([p.stage, p.done, p.total], ["scoring", 620, 1738]);
  const html = app.renderDetail(state.cards.get(SYS), detailOpts({ progress: p }));
  assert.ok(html.includes("Scoring 620 / 1,738") && html.includes("… 620 scored, 1,118 to go"), html);
  ctx.onCardEvent(cardEv(withVerdict("danger", { rows: [keyed()], scan: { id: 11 } })));
  assert.ok(!state.progress.has(SYS), "a finished snapshot clears the progress");
});

test("a scan in progress counts everyone in local and never calls them all low threat", () => {
  const lows = Array.from({ length: 620 }, (_, i) => row({ character_id: i + 1, name: "L" + i, level: "low", hunter: false }));
  const c = withVerdict("quiet", { scanning: true, scored: 620, total: 1738, rows: lows });
  const html = app.renderDetail(c, detailOpts({ showLow: false }));
  assert.ok(html.includes("<b>1,738</b> capsuleers") && html.includes("1,738 in local, worst first"), "header counts the scan's names");
  assert.ok(!html.includes("low threat.</td>"), "no all-clear line while names are still to score");
  assert.ok(html.includes("… 620 scored, 1,118 to go"));
  assert.ok(app.renderTile(c, { selected: false }).includes("1,738 capsuleers</span></span>"), "the tile counts them too");
  const done = app.renderDetail({ ...c, scanning: false }, detailOpts({ showLow: false }));
  assert.ok(done.includes("620 in local") && done.includes("All 620 capsuleers are low threat."), "a finished card is as before");
});

test("a system that did not come back after a reopen is new again: its danger alerts", () => {
  const { ctx, state, beeps } = soundApp();
  ctx.onCardStartEvent(startEv());
  ctx.onCardDoneEvent(doneEv("quiet"));
  ctx.onStreamOpen(); // e.g. the card expired while the stream was down
  ctx.onSettled();
  assert.ok(!state.scanAlerts.has(SYS), "its alert memory goes with it");
  state.settleUntil = 0;
  ctx.onCardStartEvent(startEv({}, { id: 12, created_at: "2026-12-15T10:20:00Z" }));
  ctx.onCardRowsEvent(rowsEv([keyed()], "danger", 1));
  assert.strictEqual(beeps(), 1, "a fresh hunter system alerts");
});

test("tabTitle and the danger corner cope with a floored danger verdict that names nobody", () => {
  const floored = withVerdict("danger", { rows: [row({ level: "low", hunter: false })] });
  assert.strictEqual(app.tabTitle([floored]), "⚠ DANGER · Tama");
  const oneHigh = withVerdict("danger", { rows: [row()] });
  assert.strictEqual(app.tabTitle([oneHigh]), "⚠ 1 HIGH · Tama", "falls back to the high rows");
  const corner = app.renderDangerAlerts([floored]);
  assert.ok(corner.includes("<b>Tama</b>") && !corner.includes("da-names"), corner);
});

test("the progress bar's stripes stop for reduced motion", () => {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  assert.ok(/@keyframes prog-stripes/.test(css), "busy bars animate");
  const reduced = css.match(/@media \(prefers-reduced-motion: reduce\) \{[\s\S]*?\n\}/g) || [];
  assert.ok(reduced.some((b) => /\.prog/.test(b)), "a reduced-motion rule covers the progress bar");
});

test("renderDangerAlerts names the system, its headline and drivers, and caps the list", () => {
  const c = withVerdict("danger", { rows: [row({ name: "<Bob>" })] });
  c.result.verdict.driving = [1];
  c.result.verdict.headline = "Danger: 1 likely hunter";
  const html = app.renderDangerAlerts([c]);
  assert.ok(html.includes("Danger in") && html.includes("<b>Tama</b>") && html.includes("Danger: 1 likely hunter"), html);
  assert.ok(html.includes("&lt;Bob&gt;") && !html.includes("<Bob>"));
  assert.ok(html.includes('data-alert="30002813"') && html.includes('data-dismiss="30002813"'));
  const many = app.renderDangerAlerts([c, c, c, c, c]);
  assert.strictEqual(many.match(/class="danger-alert"/g).length, 3);
  assert.ok(many.includes("+2 more in danger"));
  assert.strictEqual(app.renderDangerAlerts([]), "");
});

test("renderScanNow shows the running scan, then that it is done", () => {
  const html = app.renderScanNow("Jita", { stage: "names", done: 500, total: 1000 }, 2);
  assert.ok(html.includes("Scanning Jita…") && html.includes("500 / 1,000") && html.includes("width:50%") && html.includes("+2 more"), html);
  const done = app.renderScanNow("Jita", null, 0);
  assert.ok(done.includes("Scanned Jita") && done.includes("Done") && !done.includes("more"));
});

test("a system that sets off the sound is alerted until opened, calmed or expired", () => {
  const ctx = loadApp({ setTimeout: () => 0, clearTimeout() {} });
  const state = vm.runInContext("state", ctx);
  state.settings = { alert_sound: true };
  const send = (level, extra) => ctx.onCardEvent(JSON.stringify({ system_id: 30002813, card: withVerdict(level, extra), raised: false }));
  const expire = () => ctx.onExpiredEvent(JSON.stringify({ system_id: 30002813 }));
  send("danger");
  assert.ok(state.alerts.has(30002813));
  ctx.selectSystem(30002813);
  assert.strictEqual(state.alerts.size, 0, "opening it clears the alert");
  expire();
  send("danger");
  send("quiet");
  assert.strictEqual(state.alerts.size, 0, "no longer danger");
  expire();
  send("danger");
  expire();
  assert.strictEqual(state.alerts.size, 0, "expired");
  state.settings = { alert_sound: false };
  send("danger");
  assert.strictEqual(state.alerts.size, 0, "sound off: no alert");
});

test("a danger alert times out on its own", () => {
  const ctx = loadApp({ setTimeout: () => 0, clearTimeout() {} });
  const state = vm.runInContext("state", ctx);
  state.settings = { alert_sound: true };
  ctx.onCardEvent(JSON.stringify({ system_id: 30002813, card: withVerdict("danger"), raised: false }));
  assert.ok(state.alerts.has(30002813));
  const limit = vm.runInContext("DANGER_ALERT_MS", ctx);
  ctx.pruneAlerts(state.alerts.get(30002813) + limit - 1);
  assert.ok(state.alerts.has(30002813), "still up just before the limit");
  ctx.pruneAlerts(state.alerts.get(30002813) + limit);
  assert.strictEqual(state.alerts.size, 0, "gone at the limit");
});

test("renderRow tags a capsuleer whose corp or alliance had gankers", () => {
  const corp = app.renderRow(row({ corp_gankers: 2, alliance_gankers: 5 }), undefined, SETTINGS);
  assert.ok(corp.includes(">ganker corp</span>"), corp);
  assert.ok(corp.includes("2 other gankers") && corp.includes("5 other gankers"), corp);
  const ally = app.renderRow(row({ alliance_gankers: 1 }), undefined, SETTINGS);
  assert.ok(ally.includes(">ganker alliance</span>") && ally.includes("1 other ganker&lt;"), ally);
  assert.ok(!app.renderRow(row(), undefined, SETTINGS).includes("tag-gank-org"));
  const blue = app.renderRow(row({ corp_gankers: 3, standing: { standing: "blue" } }), undefined, SETTINGS);
  assert.ok(!blue.includes("tag-gank-org"), "never on a blue capsuleer");
});

test("a long names list cannot stretch a card in the sideways row", () => {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  const rule = css.match(/\.tiles li \{ flex: 0 0 260px;[^}]*\}/);
  assert.ok(rule && /min-width: 0/.test(rule[0]), "the fixed-width card may shrink below its one-line text");
});

test("lists_changed: this page's own edit reconnects at once, others spread out", () => {
  const ctx = loadApp();
  const jitter = vm.runInContext("LISTS_JITTER_MS", ctx);
  assert.ok(jitter >= 1000, "spread over at least a second");
  assert.strictEqual(ctx.listsReconnectDelay(10000, 8000, 0.5), 0, "own edit 2s ago");
  assert.strictEqual(ctx.listsReconnectDelay(100000, 0, 0.5), Math.floor(jitter / 2));
  assert.ok(ctx.listsReconnectDelay(100000, 0, 0.999) < jitter);
  const src = fs.readFileSync(path.join(__dirname, "..", "static", "app.js"), "utf8");
  const listener = (src.match(/addEventListener\("lists_changed"[\s\S]*?\}\);/) || [""])[0];
  assert.match(listener, /listsReconnectDelay\(/);
  assert.match(listener, /rebaseRaised\(state\.raisedMemory\)/);
  const save = (src.match(/async function saveSettings\(\)[\s\S]*?\n\}/) || [""])[0];
  assert.match(save, /rebaseRaised\(state\.raisedMemory\)[\s\S]*connect\(\)/, "a settings change rebases too");
});

test("the open list menu follows its row across a re-render, or closes", () => {
  const pop = { hidden: true, innerHTML: "", querySelector: (sel) => (sel === "form" ? { addEventListener() {} } : null) };
  const ctx = loadApp({
    document: { body: { dataset: {}, contains: () => false }, getElementById: (id) => (id === "standing-pop" ? pop : null), querySelectorAll: () => [], addEventListener() {} },
  });
  const placed = [];
  ctx.positionFloating = (_el, rect) => placed.push(rect);
  const state = vm.runInContext("state", ctx);
  state.cards.set(1, { system_id: 1, rows: [{ character_id: 7, name: "Alt", resolved: true, corporation_id: 500, alliance_id: 0, corp_name: "C" }] });
  state.selected = 1;
  const btn = (tag) => {
    const attrs = {};
    return { tag, dataset: { standingMenu: "7" }, attrs, setAttribute: (k, v) => { attrs[k] = v; }, getBoundingClientRect: () => ({ tag }), focus() {} };
  };
  const old = btn("old");
  ctx.openStandingMenu(old);
  assert.strictEqual(pop.hidden, false);
  const fresh = btn("new");
  let asked = "";
  ctx.reanchorStandingMenu({ contains: () => false, querySelector: (sel) => { asked = sel; return fresh; } });
  assert.strictEqual(asked, '[data-standing-menu="7"]');
  assert.strictEqual(fresh.attrs["aria-expanded"], "true");
  assert.strictEqual(placed[placed.length - 1].tag, "new");
  assert.strictEqual(pop.hidden, false);
  ctx.reanchorStandingMenu({ contains: () => false, querySelector: () => null });
  assert.strictEqual(pop.hidden, true, "the row is gone: the menu closes");
  const src = fs.readFileSync(path.join(__dirname, "..", "static", "app.js"), "utf8");
  assert.match(src, /restoreDetailFocus\(box, keepFocus\);\r?\n\s*updateBelow\(\);\r?\n\s*reanchorStandingMenu\(box\);/);
});

test("the row menu button shows on touch screens", () => {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  const blocks = css.match(/@media \(hover: none\) \{[\s\S]*?\n\}/g) || [];
  assert.ok(blocks.some((b) => /\.row-menu \{[^}]*opacity: 1/.test(b)), "no hover-none rule shows .row-menu");
});

test("a stopped scan never calls the capsuleers it scored all low threat", () => {
  const lows = Array.from({ length: 300 }, (_, i) => row({ character_id: i + 1, name: "L" + i, level: "low", hunter: false }));
  const c = withVerdict("quiet", { failed: "took longer than 2 minutes", scanning: false, scored: 300, total: 1738, rows: lows });
  const tile = app.renderTile(c, { selected: false });
  assert.ok(!tile.includes("all low threat"), tile);
  assert.ok(tile.includes("300 capsuleers scored"), tile);
  assert.ok(tile.includes("1,738 capsuleers</span></span>"), "the tile counts everyone in local");
  const html = app.renderDetail(c, detailOpts({ showLow: false }));
  assert.ok(!html.includes("low threat.</td>"), "no all-clear line for a stopped scan");
  assert.ok(html.includes("<b>1,738</b> capsuleers") && html.includes("1,738 in local, worst first"), "header counts the scan's names");
  assert.ok(html.includes("… 300 scored, 1,438 not scored"), html);
  assert.ok(!html.includes("to go"), "it is not still going");
});

test("a re-scan's tile counts the capsuleers scored so far, not the rows carried over", () => {
  const carried = Array.from({ length: 5 }, (_, i) => row({ character_id: i + 1, name: "L" + i, level: "low", hunter: false }));
  const c = withVerdict("quiet", { scanning: true, scored: 2, total: 6, rows: carried });
  assert.ok(app.renderTile(c, { selected: false }).includes("2 capsuleers so far"));
});

test("a stopped scan's tile shows a mark that stays in the collapsed column", () => {
  const c = withVerdict("quiet", { failed: "x", rows: [] });
  const tile = app.renderTile(c, { selected: false });
  assert.ok(tile.includes('class="stop-dot"'), tile);
  assert.ok(!app.renderTile(withVerdict("quiet"), { selected: false }).includes("stop-dot"), "only when stopped");
  const css = fs.readFileSync(path.resolve(__dirname, "../static/styles.css"), "utf8");
  assert.ok(/\.tiles-collapsed \.stop-dot\s*\{[^}]*display:\s*block/.test(css), "shown in the collapsed column");
});

test("a re-score that changes only rows marks the capsuleer who rose as raised", () => {
  const { ctx, state } = streamApp();
  ctx.onCardStartEvent(startEv());
  ctx.onCardRowsEvent(rowsEv([keyed(), keyed({ name: "Cy", character_id: 5, level: "low", hunter: false })], "danger", 2));
  ctx.onCardDoneEvent(doneEv("danger"));
  assert.strictEqual(state.cards.get(SYS).raisedFrom.size, 0);
  ctx.onCardRowsEvent(rowsEv([keyed({ name: "Cy", character_id: 5, level: "caution", hunter: false })], "danger", 2));
  assert.strictEqual(state.cards.get(SYS).raisedFrom.get(5), "low", "▲ Raised from low");
});

test("a scan after a stopped first scan of a system still alerts on danger", () => {
  const { ctx, state, beeps } = soundApp();
  ctx.onCardStartEvent(startEv());
  ctx.onCardRowsEvent(rowsEv([keyed({ level: "low", hunter: false })], "quiet", 1));
  ctx.onScanFailedEvent(JSON.stringify({ system_id: SYS, reason: "name lookup at CCP failed" }));
  ctx.onCardStartEvent(startEv({}, { id: 12, submitted_by: "u1", created_at: "2026-12-15T10:05:00Z" }));
  ctx.onCardRowsEvent(rowsEv([keyed({ name: "Zed Hunter", character_id: 9 })], "danger", 1));
  assert.strictEqual(beeps(), 1, "the hunter the stopped scan never scored alerts");
  assert.ok(state.alerts.has(SYS));
  ctx.onCardDoneEvent(doneEv("danger"));
  ctx.onCardStartEvent(startEv({}, { id: 13, submitted_by: "u1", created_at: "2026-12-15T10:10:00Z" }));
  ctx.onCardRowsEvent(rowsEv([keyed({ name: "Zed Hunter", character_id: 9 })], "danger", 1));
  assert.strictEqual(beeps(), 1, "a finished scan on screen: the next one is not new");
});

test("the first names report does not take the bar back from scoring", () => {
  const { ctx, state } = streamApp();
  ctx.onCardStartEvent(startEv({ total: 1738 }));
  ctx.onProgressEvent(JSON.stringify({ system_id: SYS, stage: "names", done: 0, total: 1738 }));
  assert.strictEqual(state.progress.get(SYS).stage, "scoring", "every name may be cached: scoring 0 / N stays");
  ctx.onProgressEvent(JSON.stringify({ system_id: SYS, stage: "names", done: 250, total: 1738 }));
  assert.strictEqual(state.progress.get(SYS).stage, "names", "a real lookup report shows");
});

test("avatarImg accepts EVE portraits and rounds the size up to a size EVE serves", () => {
  const url = "https://images.evetech.net/characters/2117654321/portrait";
  assert.ok(app.avatarImg(url, 48).includes("portrait?size=64"));
  assert.ok(app.avatarImg(url, 128).includes("size=128"));
  assert.ok(app.avatarImg(url, 32).includes("size=32"));
  assert.ok(app.avatarImg(url, 33).includes("size=64"));
  assert.ok(app.avatarImg(url, 1000).includes("size=512"));
  assert.ok(app.avatarImg(url).includes("size=64"));
  assert.strictEqual(app.avatarImg("https://images.evetech.net/types/1/icon", 48), "");
  assert.ok(app.avatarImg("https://cdn.discordapp.com/avatars/1/abc.png", 48).includes("abc.png?size=48"));
});

test("zkillCharacterURL links EVE users only", () => {
  assert.strictEqual(app.zkillCharacterURL("eve:2117654321"), "https://zkillboard.com/character/2117654321/");
  assert.strictEqual(app.zkillCharacterURL("200000000000000002"), "");
  assert.strictEqual(app.zkillCharacterURL("eve:abc"), "");
  assert.strictEqual(app.zkillCharacterURL(undefined), "");
});

test("renderRow tags the kinds of space a capsuleer kills in", () => {
  const r = row({ areas: ["lowsec", "wormhole"], space_kills: { lowsec: 6, wormhole: 3, highsec: 1 } });
  const html = app.renderRow(r, undefined, SETTINGS);
  assert.ok(html.includes(">lowsec</span>") && html.includes(">J-space</span>"), html);
  assert.ok(html.includes("tag-area-low") && html.includes("tag-area-wh"), html);
  assert.ok(!html.includes(">highsec</span>"), "a space under the threshold gets no tag");
  assert.ok(html.includes("6 lowsec") && html.includes("1 highsec"), "the tooltip lists every space");
  assert.ok(!html.includes("tag-area-here"), "no card space: nothing is marked as here");

  const here = app.renderRow(r, undefined, SETTINGS, { systemName: "Amamake", space: "lowsec" });
  assert.match(here, /tag-area-low tag-area-here/);
  assert.ok(!/tag-area-wh tag-area-here/.test(here), "only the space being scanned is marked");
  assert.ok(here.includes("Amamake"), "the tooltip names the scanned system");
  assert.ok(here.includes("count 1.5×"), "the tooltip says home kills weigh more");
  assert.ok(html.includes("in the last 30 days"), html);
  const week = app.renderRow(r, undefined, { ...SETTINGS, window: "7d" });
  assert.ok(week.includes("in your 7d window") && !week.includes("last 30 days"), "a shorter window is named");

  assert.ok(!app.renderRow(row(), undefined, SETTINGS).includes("tag-area"));
  const evil = app.renderRow(row({ areas: ["<x>"] }), undefined, SETTINGS);
  assert.ok(!evil.includes("<x>") && !evil.includes("tag-area"), "unknown spaces are dropped");
});
