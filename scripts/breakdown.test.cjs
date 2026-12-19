// Tests for the kill breakdown window (static/breakdown.js) and the threat
// badge that opens it (static/scan-render.js renderRow).
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { loadApp } = require("./app-source.cjs");

const app = loadApp();
const NOW = Date.parse("2026-12-11T12:00:00Z");
const SETTINGS = { window: "90d", high_threat_kills: 3, high_threat_ganks: 1 };

function row(over = {}) {
  return {
    character_id: 7, name: "Anti Ganker", resolved: true, kills: 19, ganks: 0, last_kill: "2026-12-11T09:00:00Z",
    hunter: false, ganker: false, score: 12, level: "low", reasons: [],
    corp_name: "Safety Inc", alliance_name: "", zkill_url: "https://zkillboard.com/character/7/",
    corp_zkill_url: "https://zkillboard.com/corporation/8/", alliance_zkill_url: "",
    ...over,
  };
}

function cat(category, count, counts, over = {}) {
  return { category, label: "Label " + category, count, counts, explanation: "About " + category, ...over };
}

function kill(id, over = {}) {
  return {
    killmail_id: id, time: "2026-12-11T09:00:00Z", system_id: 30000142, system_name: "Jita", security: 0.946, space: "highsec",
    victim_ship_type: 4310, victim_ship_name: "Tornado", victim_group_name: "Attack Battlecruiser", attacker_ship_name: "Vexor Navy Issue",
    attackers: 4, category: "anti_gank", counts: false, explanation: "Shot a ganker", note: "",
    zkill_url: "https://zkillboard.com/kill/" + id + "/", ...over,
  };
}

function breakdown(over = {}) {
  return {
    capsuleer: { character_id: 7, name: "Anti Ganker", corp_name: "Safety Inc", alliance_name: "Good Guys", zkill_url: "https://zkillboard.com/character/7/", corp_zkill_url: "https://zkillboard.com/corporation/8/", alliance_zkill_url: "https://zkillboard.com/alliance/9/" },
    system_id: 30000142,
    summary: { kills: 19, counted: 0, level: "low", hunter: false, ganker: false, window_days: 90, by_category: [cat("anti_gank", 18, false), cat("legal_highsec", 1, false)] },
    kills: [kill(101), kill(102, { victim_ship_name: "Capsule", victim_group_name: "Capsule" })],
    ...over,
  };
}

// ---------- the badge ----------

test("a scored capsuleer's threat badge is a button that opens the breakdown", () => {
  const html = app.renderRow(row({ level: "caution" }), undefined, SETTINGS);
  const m = html.match(/<button type="button" class="lvl lvl-caution"([^>]*)>CAUTION<\/button>/);
  assert.ok(m, html);
  assert.ok(m[1].includes('data-breakdown="7"') && m[1].includes('aria-haspopup="dialog"'), m[1]);
  assert.ok(m[1].includes("data-tip="), "the rich tooltip stays on hover");
});

test("an unresolved name has a plain badge and no breakdown", () => {
  const html = app.renderRow(row({ character_id: 0, resolved: false, level: "unknown" }), undefined, SETTINGS);
  assert.ok(/<span class="lvl lvl-unknown"[^>]*>UNKNOWN<\/span>/.test(html), html);
  assert.ok(!html.includes("data-breakdown"), html);
});

// ---------- summary sentence ----------

test("the summary sentence says why many kills are not a threat", () => {
  assert.strictEqual(app.breakdownSentence(breakdown().summary),
    "19 kills in 90d, none count as a threat: 18 kills on gankers and their pods (anti-ganking), 1 legal highsec kill.");
});

test("the summary sentence names what counts, counting kinds first", () => {
  const s = { kills: 6, counted: 4, window_days: 30, by_category: [cat("hunting_pve", 3, true), cat("pod", 1, true), cat("pvp", 2, false)] };
  assert.strictEqual(app.breakdownSentence(s), "6 kills in 30d, 4 count as a threat: 3 hunting kills on PvE ships, 1 pod on its own, 2 PvP kills.");
  const all = { kills: 1, counted: 1, window_days: 7, by_category: [cat("gank", 1, true)] };
  assert.strictEqual(app.breakdownSentence(all), "1 kill in 7d, it counts as a threat: 1 gank.");
  const both = { kills: 2, counted: 2, window_days: 365, by_category: [cat("gank_hull", 2, true)] };
  assert.strictEqual(app.breakdownSentence(both), "2 kills in 1y, both count as a threat: 2 highsec kills in gank ships.");
  const unlimited = { kills: 3, counted: 0, window_days: 0, by_category: [cat("fleet", 3, false)] };
  assert.strictEqual(app.breakdownSentence(unlimited), "3 kills, none count as a threat: 3 fleet kills.");
  assert.strictEqual(app.breakdownSentence({ kills: 0, counted: 0, window_days: 90, by_category: [] }), "No kills in 90d.");
  const odd = { kills: 1, counted: 0, window_days: 90, by_category: [cat("<b>new</b>", 1, false)] };
  assert.ok(!app.breakdownSentence(odd).includes("<b>"), "an unknown category falls back to plain words");
});

// ---------- the window's content ----------

test("renderBreakdown escapes every server string", () => {
  const evil = "<script>x</script>";
  const b = breakdown({
    capsuleer: { character_id: 7, name: evil, corp_name: evil, alliance_name: evil, zkill_url: "https://zkillboard.com/character/7/", corp_zkill_url: "", alliance_zkill_url: "" },
    summary: { kills: 1, counted: 0, level: evil, window_days: 90, by_category: [cat(evil, 1, false, { label: evil, explanation: evil })] },
    kills: [kill(1, { system_name: evil, victim_ship_name: evil, victim_group_name: evil, attacker_ship_name: evil, category: evil, explanation: evil, note: evil, time: evil, killmail_id: evil, steps: [{ check: evil, matched: true, detail: evil }] })],
  });
  const html = app.renderBreakdown(b, row(), NOW);
  assert.ok(!html.includes("<script"), html);
  assert.ok(html.includes("&lt;script&gt;x"), html);
});

test("renderBreakdown links the capsuleer and every kill to zKillboard by ID, in a new tab", () => {
  const html = app.renderBreakdown(breakdown(), row(), NOW);
  assert.ok(html.includes('href="https://zkillboard.com/character/7/"'), html);
  assert.ok(html.includes('href="https://zkillboard.com/kill/101/"') && html.includes('href="https://zkillboard.com/kill/102/"'), html);
  const anchors = html.match(/<a [^>]*>/g) || [];
  assert.ok(anchors.length >= 3);
  for (const a of anchors) assert.ok(a.includes('target="_blank"') && a.includes('rel="noopener"'), a);
  const evil = app.renderBreakdown(breakdown({ kills: [kill(5, { zkill_url: "javascript:alert(1)" })] }), row(), NOW);
  assert.ok(!evil.includes("javascript:"), evil);
});

test("renderBreakdown has the title, level word, sentence, categories and kill table", () => {
  const html = app.renderBreakdown(breakdown(), row(), NOW);
  assert.ok(/<h2 id="kb-title"/.test(html), "the dialog's label");
  assert.ok(/class="lvl lvl-low"[^>]*>LOW</.test(html), "the level badge carries its word");
  assert.ok(html.includes("19 kills in 90d, none count as a threat"), html);
  assert.ok(html.includes("Safety Inc") && html.includes("Good Guys"), "corp and alliance");
  assert.ok(html.includes("Label anti_gank") && html.includes("About anti_gank"), "category label and explanation");
  assert.ok(html.includes("doesn&#39;t count"), "a word, not only a colour, for kinds that do not count");
  assert.ok(html.includes("Jita") && html.includes("0.9") && html.includes("Tornado") && html.includes("Vexor Navy Issue"), html);
  assert.ok(html.includes("3h ago"), "the kill's age");
  const all = app.renderBreakdown(breakdown({ summary: { ...breakdown().summary, kills: 2 } }), row(), NOW);
  assert.ok(!all.includes("Showing newest"), "no cap note when every kill is listed");
});

test("the window's level badge is the table badge's level", () => {
  // With no known system the server scores the capsuleer alone and can pick
  // another profile than the room did; the header shows the badge's level.
  const html = app.renderBreakdown(breakdown(), row({ level: "caution" }), NOW);
  assert.ok(/class="lvl lvl-caution"[^>]*>CAUTION</.test(html), html);
  assert.ok(!/class="lvl lvl-low"/.test(html), html);
  const fallback = app.renderBreakdown(breakdown(), null, NOW);
  assert.ok(/class="lvl lvl-low"[^>]*>LOW</.test(fallback), "the summary level without a row");
});

test("renderBreakdown shows the counting kinds with a word and a mark", () => {
  const b = breakdown({
    summary: { kills: 2, counted: 1, level: "caution", window_days: 90, by_category: [cat("hunting_pve", 1, true), cat("pvp", 1, false)] },
    kills: [kill(1, { category: "hunting_pve", counts: true, note: "1 jump away, 3h ago: counts as a nearby kill" }), kill(2, { category: "pvp" })],
  });
  const html = app.renderBreakdown(b, row(), NOW);
  assert.ok(html.indexOf("Label hunting_pve") < html.indexOf("Label pvp"), "counting kinds first");
  assert.ok(/>\s*✓?\s*counts</.test(html), html);
  assert.ok(html.includes('<span class="sr">counts</span>') && html.includes('<span class="sr">doesn&#39;t count</span>'), html);
  assert.ok(html.includes("1 jump away, 3h ago: counts as a nearby kill"), "the nearby note");
});

test("renderBreakdown says when the list is capped", () => {
  const kills = Array.from({ length: 200 }, (_, i) => kill(i + 1));
  const html = app.renderBreakdown(breakdown({ summary: { ...breakdown().summary, kills: 1250 }, kills }), row(), NOW);
  assert.ok(html.includes("Showing newest 200 of 1,250 kills"), html);
});

test("renderBreakdown with no kills says so", () => {
  const html = app.renderBreakdown(breakdown({ summary: { kills: 0, counted: 0, level: "low", window_days: 90, by_category: [] }, kills: [] }), row(), NOW);
  assert.ok(html.includes("No kills in 90d."), html);
  assert.ok(!html.includes("<table"), html);
});

test("loading and error states keep the title and escape the message", () => {
  const loading = app.renderBreakdownLoading(row({ name: "<i>A</i>" }));
  assert.ok(/<h2 id="kb-title"/.test(loading) && loading.includes('role="status"') && !loading.includes("<i>A"), loading);
  const err = app.renderBreakdownError(row(), "<b>boom</b>");
  assert.ok(/<h2 id="kb-title"/.test(err) && err.includes('role="alert"') && err.includes("&lt;b&gt;boom") && !err.includes("<b>boom"), err);
});

test("each kill shows the checks that decided it, in order, the deciding one marked", () => {
  const steps = [
    { check: "Left out by your settings?", matched: false, detail: "No: inside your window" },
    { check: "Did CONCORD respond (a gank)?", matched: false, detail: 'No: no "ganked" label' },
    { check: "Any other highsec kill: was the victim legal to shoot?", matched: true, detail: "Yes: inferred from CONCORD staying away" },
  ];
  const html = app.renderBreakdown(breakdown({ kills: [kill(1, { category: "legal_highsec", steps })] }), row(), NOW);
  const m = html.match(/<details class="kb-trail"><summary>How we decided <span>3 checks<\/span><\/summary><ol>(.*?)<\/ol><\/details>/);
  assert.ok(!html.includes("kb-conf"), "no confidence chip when the server sent none");
  assert.ok(m, html);
  const items = m[1].match(/<li class="kb-step[^"]*">/g);
  assert.deepStrictEqual(items, ['<li class="kb-step">', '<li class="kb-step">', '<li class="kb-step kb-step-yes">']);
  const order = ["Left out by your settings?", "Did CONCORD respond", "legal to shoot?"].map((q) => m[1].indexOf(q));
  assert.ok(order.every((x, i) => x >= 0 && (i === 0 || x > order[i - 1])), m[1]);
  assert.ok(m[1].includes("No: no &quot;ganked&quot; label") && m[1].includes("inferred from CONCORD staying away"), m[1]);
});

test("each kill shows how confident the server is, with the reason in its trail", () => {
  const steps = [{ check: "Any other highsec kill: was the victim legal to shoot?", matched: true, detail: "Yes" }];
  const confidence = { level: "medium", why: "Inferred: no <CONCORD> response" };
  const html = app.renderBreakdown(breakdown({ kills: [kill(1, { category: "legal_highsec", steps, confidence })] }), row(), NOW);
  assert.ok(html.includes('<span class="kb-conf kb-conf-medium" title="Inferred: no &lt;CONCORD&gt; response">Medium confidence</span>'), html);
  assert.ok(html.includes('<p class="kb-conf-why"><b class="kb-conf-medium">Medium confidence.</b> Inferred: no &lt;CONCORD&gt; response</p></details>'), html);
  assert.ok(!html.includes("<CONCORD>"), html);
  for (const [level, word] of [["high", "High"], ["low", "Low"]]) {
    const h = app.renderBreakdown(breakdown({ kills: [kill(1, { steps, confidence: { level, why: "w" } })] }), row(), NOW);
    assert.ok(h.includes('kb-conf kb-conf-' + level + '" title="w">' + word + " confidence"), h);
  }
  // An unknown level shows nothing rather than a broken chip.
  const odd = app.renderBreakdown(breakdown({ kills: [kill(1, { steps, confidence: { level: "<x>", why: "w" } })] }), row(), NOW);
  assert.ok(!odd.includes("kb-conf") && !odd.includes("<x>"), odd);
  assert.ok(html.includes("Each kill also has a confidence"), html);
});

test("a kill without steps has no trail, and the method shows above the kills", () => {
  const html = app.renderBreakdown(breakdown({ kills: [kill(1)] }), row(), NOW);
  assert.ok(!html.includes("kb-trail"), html);
  const at = html.indexOf('<details class="kb-method">');
  assert.ok(at > html.indexOf('id="kb-kills-h"') && at < html.indexOf("<table><thead><tr><th>When</th><th>System</th><th>Victim"), html);
  assert.ok(html.includes("no war, suspect, criminal or duel flag") && html.includes("first question that answers yes decides"), html);
});

test("the trail sits above the row's zKillboard link", () => {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  assert.ok(/\.kb-trail \{[^}]*position: relative;[^}]*z-index: 1;/.test(css), "the row link's overlay would swallow clicks on the trail");
});

// ---------- the dialog ----------

test("index.html has a labelled modal dialog, hidden until opened", () => {
  const html = fs.readFileSync(path.join(__dirname, "..", "static", "index.html"), "utf8");
  const m = html.match(/<div class="kb-back" id="kb" hidden>\s*<div class="kb" id="kb-dialog" ([^>]*)>/);
  assert.ok(m, "dialog shell");
  assert.ok(m[1].includes('role="dialog"') && m[1].includes('aria-modal="true"') && m[1].includes('aria-labelledby="kb-title"'), m[1]);
  assert.ok(/<button type="button" class="kb-x" id="kb-close" aria-label="Close[^"]*">/.test(html), "a labelled close button");
  assert.ok(html.indexOf("/static/breakdown.js") > html.indexOf("/static/scan-render.js"), "breakdown.js loads after scan-render.js");
  assert.ok(html.indexOf("/static/breakdown.js") < html.indexOf("/static/app.js"), "and before app.js");
});

// el is a focusable stub that records focus.
function el(name, extra = {}) {
  const e = { name, isConnected: true, dataset: {}, focused: 0, focus() { e.focused++; ctxActive.current = e; }, ...extra };
  return e;
}
const ctxActive = { current: null };

// dialogApp loads the app with the dialog's elements stubbed.
function dialogApp(respond) {
  const ctx = loadApp();
  const back = { hidden: true };
  const body = { innerHTML: "" };
  const close = el("close");
  const link1 = el("link1");
  const link2 = el("link2");
  const dialog = { querySelectorAll: () => [close, link1, link2], contains: (n) => [close, link1, link2].includes(n) };
  const appEl = { inert: false };
  const badges = [];
  const rootClasses = new Set();
  const documentElement = { classList: { contains: (c) => rootClasses.has(c), toggle: (c, on) => (on ? rootClasses.add(c) : rootClasses.delete(c)) } };
  const byIdMap = { kb: back, "kb-body": body, "kb-close": close, "kb-dialog": dialog, app: appEl };
  ctxActive.current = null;
  ctx.document = {
    ...ctx.document,
    documentElement,
    getElementById: (id) => byIdMap[id] || null,
    querySelectorAll: (sel) => (sel === "[data-breakdown]" ? badges : []),
    get activeElement() { return ctxActive.current; },
  };
  const calls = [];
  ctx.api = (url) => {
    calls.push(url);
    return respond(url);
  };
  return { byIdMap, ctx, back, body, close, link1, link2, dialog, appEl, badges, calls, rootClasses };
}

function key(k, shift) {
  const e = { key: k, shiftKey: Boolean(shift), prevented: false, preventDefault() { e.prevented = true; }, stopPropagation() {} };
  return e;
}

test("opening the breakdown shows the dialog, loads it and focuses inside", async () => {
  const d = dialogApp(() => Promise.resolve(breakdown()));
  const opener = el("badge");
  const p = d.ctx.openBreakdown(row(), 30000142, opener);
  assert.strictEqual(d.back.hidden, false);
  assert.ok(d.body.innerHTML.includes("Loading"), d.body.innerHTML);
  assert.strictEqual(d.close.focused, 1, "focus moves into the dialog");
  assert.strictEqual(d.appEl.inert, true, "the page behind is inert");
  assert.deepStrictEqual(d.calls, ["/api/capsuleers/7/breakdown?system=30000142"]);
  await p;
  assert.ok(d.body.innerHTML.includes("19 kills in 90d"), d.body.innerHTML);
  d.ctx.closeBreakdown();
  assert.strictEqual(d.back.hidden, true);
  assert.strictEqual(d.appEl.inert, false);
  assert.strictEqual(opener.focused, 1, "focus returns to the badge");
});

test("the page behind cannot scroll while the breakdown is open", async () => {
  const d = dialogApp(() => Promise.resolve(breakdown()));
  await d.ctx.openBreakdown(row(), 30000142, el("badge"));
  assert.ok(d.rootClasses.has("kb-open"), "open locks the page");
  d.ctx.closeBreakdown();
  assert.ok(!d.rootClasses.has("kb-open"), "closing unlocks it");
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  assert.match(css, /html\.kb-open \{[^}]*overflow: hidden/);
  assert.match(css, /\n\.kb-body \{[^}]*overscroll-behavior: contain/);
});

test("an unknown system is left out of the request", async () => {
  const d = dialogApp(() => Promise.resolve(breakdown()));
  await d.ctx.openBreakdown(row(), 0, el("badge"));
  assert.deepStrictEqual(d.calls, ["/api/capsuleers/7/breakdown"]);
});

test("Escape closes the dialog; Tab and Shift+Tab stay inside", async () => {
  const d = dialogApp(() => Promise.resolve(breakdown()));
  const opener = el("badge");
  await d.ctx.openBreakdown(row(), 30000142, opener);
  d.link2.focus();
  let e = key("Tab");
  d.ctx.onBreakdownKey(e);
  assert.ok(e.prevented && ctxActive.current === d.close, "Tab on the last control wraps to the first");
  e = key("Tab", true);
  d.ctx.onBreakdownKey(e);
  assert.ok(e.prevented && ctxActive.current === d.link2, "Shift+Tab on the first wraps to the last");
  d.link1.focus();
  e = key("Tab");
  d.ctx.onBreakdownKey(e);
  assert.ok(!e.prevented, "Tab in the middle moves on as usual");
  d.ctx.onBreakdownKey(key("Escape"));
  assert.strictEqual(d.back.hidden, true);
  assert.strictEqual(opener.focused, 1);
});

test("a click on the backdrop closes; a click inside does not", async () => {
  const d = dialogApp(() => Promise.resolve(breakdown()));
  await d.ctx.openBreakdown(row(), 1, el("badge"));
  d.ctx.onBreakdownDown({ target: d.link1 });
  d.ctx.onBreakdownClick({ target: d.back });
  assert.strictEqual(d.back.hidden, false, "a drag from inside to the backdrop is not a backdrop click");
  d.ctx.onBreakdownDown({ target: d.link1 });
  d.ctx.onBreakdownClick({ target: d.link1 });
  assert.strictEqual(d.back.hidden, false);
  d.ctx.onBreakdownDown({ target: d.back });
  d.ctx.onBreakdownClick({ target: d.back });
  assert.strictEqual(d.back.hidden, true);
});

test("focus returns to the rebuilt badge when the table re-rendered meanwhile", async () => {
  const d = dialogApp(() => Promise.resolve(breakdown()));
  const opener = el("old badge");
  await d.ctx.openBreakdown(row(), 1, opener);
  opener.isConnected = false;
  const other = el("other", { dataset: { breakdown: "8" } });
  const fresh = el("fresh", { dataset: { breakdown: "7" } });
  d.badges.push(other, fresh);
  d.ctx.closeBreakdown();
  assert.strictEqual(fresh.focused, 1);
  assert.strictEqual(opener.focused, 0);
});

test("focus returns to the rebuilt slim banner name, or to the row badge when the name is folded away", async () => {
  for (const hidden of [false, true]) {
    const d = dialogApp(() => Promise.resolve(breakdown()));
    const opener = el("old name", { id: "drv-7" });
    await d.ctx.openBreakdown(row(), 1, opener);
    opener.isConnected = false;
    const name = el("name", { id: "drv-7", hidden, dataset: { breakdown: "7" } });
    const badge = el("badge", { dataset: { breakdown: "7" } });
    d.byIdMap["drv-7"] = name;
    d.badges.push(name, badge);
    d.ctx.closeBreakdown();
    assert.strictEqual(name.focused, hidden ? 0 : 1);
    assert.strictEqual(badge.focused, hidden ? 1 : 0);
  }
});

test("a late answer after closing is dropped, and errors show in the dialog", async () => {
  let resolve;
  const d = dialogApp(() => new Promise((r) => { resolve = r; }));
  const p = d.ctx.openBreakdown(row(), 1, el("badge"));
  d.ctx.closeBreakdown();
  resolve(breakdown());
  await p;
  assert.strictEqual(d.body.innerHTML, "", "nothing rendered into the closed dialog");

  const e = dialogApp(() => Promise.reject(Object.assign(new Error("<b>gone</b>"), { status: 404 })));
  await e.ctx.openBreakdown(row(), 1, el("badge"));
  assert.ok(e.body.innerHTML.includes('role="alert"') && e.body.innerHTML.includes("&lt;b&gt;gone"), e.body.innerHTML);
});

test("the dialog honours reduced motion", () => {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  assert.ok(/\.kb-back\s*\{/.test(css) && /\.kb\s*\{/.test(css), "dialog styles");
  const reduced = css.match(/@media \(prefers-reduced-motion: reduce\) \{[\s\S]*?\n\}/g) || [];
  assert.ok(reduced.some((b) => /\*, \*::before, \*::after \{ animation: none !important; transition: none !important; \}/.test(b)), "the global reduced-motion rule covers it");
});

test("clicking a threat badge opens the breakdown of that row for the shown system", () => {
  const ctx = loadApp();
  const state = vm.runInContext("state", ctx);
  const r7 = row({ character_id: 7 });
  const r8 = row({ character_id: 8, name: "Other" });
  state.cards.set(30002813, { system_id: 30002813, rows: [r8, r7] });
  state.selected = 30002813;
  const opened = [];
  ctx.openBreakdown = (r, sys, opener) => { opened.push([r, sys, opener]); return Promise.resolve(); };
  const badge = { dataset: { breakdown: "7" } };
  const target = { closest: (sel) => (sel === "[data-breakdown]" ? badge : null) };
  ctx.onDetailClick({ target });
  assert.strictEqual(opened.length, 1);
  assert.strictEqual(opened[0][0], r7, "the clicked row");
  assert.strictEqual(opened[0][1], 30002813, "scored for the shown system");
  assert.strictEqual(opened[0][2], badge, "focus goes back to the badge");
  ctx.onDetailClick({ target: { closest: (sel) => (sel === "[data-breakdown]" ? { dataset: { breakdown: "99" } } : null) } });
  assert.strictEqual(opened.length, 1, "a badge with no row in the card opens nothing");
});

// ---------- hulls, activity and losses ----------

function hours(map) {
  const h = new Array(24).fill(0);
  for (const [k, v] of Object.entries(map)) h[Number(k)] = v;
  return h;
}

test("busiest stretch wraps midnight", () => {
  assert.deepStrictEqual({ ...app.busiestStretch(hours({ 23: 2, 0: 2, 1: 2, 12: 1 })) }, { start: 22, end: 2, count: 6 });
  assert.deepStrictEqual({ ...app.busiestStretch(hours({ 18: 3, 19: 1, 21: 2 })) }, { start: 18, end: 22, count: 6 });
  assert.strictEqual(app.busiestStretch(hours({})), null);
});

test("hull bars and tags", () => {
  const html = app.kbHulls([
    { ship_type_id: 1, name: "Sabre", count: 40, tag: "hunter" },
    { ship_type_id: 2, name: "Catalyst", count: 10, tag: "gank" },
    { ship_type_id: 3, name: "Rifter", count: 10, tag: "" },
  ]);
  assert.match(html, /Sabre/);
  assert.match(html, /style="width:100%"/);
  assert.match(html, /style="width:25%"/);
  assert.match(html, /kb-htag[^>]*>hunter hull</);
  assert.match(html, /kb-htag[^>]*>gank ship</);
  assert.strictEqual(app.kbHulls([]), "");
});

test("hours mark the current hour", () => {
  const html = app.kbHours(hours({ 19: 4, 20: 2 }), 19);
  assert.strictEqual((html.match(/class="kb-hr/g) || []).length, 24);
  assert.match(html, /class="kb-hr kb-hr-now"[^>]*title="19:00 EVE: 4 kills"/);
  assert.match(html, /Most active 17:00–21:00 EVE/);
  assert.match(html, /now 19:00/);
  assert.match(app.kbHours(hours({}), 3), /No kills in this window/);
});

test("busiest stretch tie: the one starting earliest in the day beats one wrapping midnight", () => {
  // 22–02 and 23–03 (wrapping) tie with 00–04 at 2 kills; 00:00 starts earliest in the day.
  assert.deepStrictEqual({ ...app.busiestStretch(hours({ 22: 2, 2: 2 })) }, { start: 0, end: 4, count: 2 });
});

test("a long hull name truncates only the name, never its tag", () => {
  const html = app.kbHulls([{ ship_type_id: 1, name: "A Very Long Ship Name Indeed", count: 12345, tag: "hunter" }]);
  assert.match(html, /<span class="kb-hname"><span class="kb-hn">A Very Long Ship Name Indeed<\/span><span class="kb-htag kb-htag-hunter">/);
  assert.match(html, /<span class="kb-n">12,345<\/span>/);
});

test("the activity strip gives screen readers the hourly counts once", () => {
  const html = app.kbHours(hours({ 19: 4, 20: 2 }), 19);
  assert.match(html, /role="img" aria-label="Kills by hour, EVE time: 19:00 4, 20:00 2"/);
  const line = "Most active 17:00–21:00 EVE · now 19:00";
  assert.strictEqual(html.split(line).length - 1, 1, "the summary line is read once, from the paragraph");
  assert.match(app.kbHours(hours({}), 3), /aria-label="Kills by hour, EVE time: none"/);
});

test("hull rows fit big counts and keep tags visible; hunter colours come from variables", () => {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  const li = (css.match(/\.kb-hulls li \{[^}]*\}/) || [""])[0];
  assert.ok(li && !/ 48px;/.test(li), "the count column grows with the number: " + li);
  assert.match(css, /\.kb-hn \{[^}]*text-overflow: ellipsis/);
  assert.match(css, /\.kb-htag \{[^}]*flex: none/);
  assert.strictEqual((css.match(/#ffb2ab/gi) || []).length, 1, "hunter text colour defined once");
  assert.strictEqual((css.match(/#5e2b28/gi) || []).length, 1, "hunter edge colour defined once");
  assert.match(css, /\.kb-htag-hunter \{[^}]*var\(--hunter-text\)/);
});

test("losses link zKill by id in a new tab", () => {
  const html = app.kbLosses([{ killmail_id: 77, time: "2026-12-11T10:00:00Z", system_id: 1, system_name: "Tama", security: 0.3, space: "lowsec",
    ship_type_id: 11, ship_name: "Sabre", attackers: 5, value: 123456789, zkill_url: "https://zkillboard.com/kill/77/" }], NOW);
  assert.match(html, /href="https:\/\/zkillboard.com\/kill\/77\/" target="_blank" rel="noopener"/);
  assert.match(html, /Sabre/);
  assert.match(html, /Tama/);
  assert.match(html, /123\.5M ISK/);
  assert.match(html, /class="sec sec-low">0\.3</);
});

test("no losses message", () => {
  assert.match(app.kbLosses([], NOW), /No losses on record in this window/);
});

test("escapes hull and loss names", () => {
  const evil = "<img src=x onerror=alert(1)>";
  const out = app.kbHulls([{ ship_type_id: 1, name: evil, count: 1, tag: "" }]) +
    app.kbLosses([{ killmail_id: 1, time: "2026-12-11T10:00:00Z", system_name: evil, ship_name: evil, attackers: 1, value: 1, zkill_url: "javascript:alert(1)" }], NOW);
  assert.ok(!out.includes("<img"), out);
  assert.ok(!out.includes("javascript:"), out);
});

test("renderBreakdown shows the new sections before the categories", () => {
  const data = { ...breakdown(), hulls: [{ ship_type_id: 1, name: "Sabre", count: 2, tag: "hunter" }], hours: hours({ 10: 2 }), losses: [] };
  const html = app.renderBreakdown(data, row(), NOW);
  const iHulls = html.indexOf("Ships they fly");
  const iAct = html.indexOf("Activity");
  const iLoss = html.indexOf("Recent losses");
  const iCats = html.indexOf("By kind of kill");
  assert.ok(iHulls > 0 && iAct > iHulls && iLoss > iAct && (iCats < 0 || iCats > iLoss), html);
});

// ---------- swiping on iOS ----------

// swipeApp wires the swipe handlers on stubs and drives them by hand.
function swipeApp() {
  const ctx = loadApp();
  const on = {};
  const back = { addEventListener: (type, fn, opts) => { on[type] = { fn, opts }; } };
  const body = { scrollTop: 100, scrollHeight: 2000, clientHeight: 500, contains: () => inBody.yes };
  const inBody = { yes: true };
  const tbl = { scrollLeft: 50, scrollWidth: 820, clientWidth: 400 };
  const frames = [];
  ctx.requestAnimationFrame = (fn) => frames.push(fn);
  ctx.cancelAnimationFrame = () => { frames.length = 0; };
  vm.runInContext("kb.open = true", ctx);
  ctx.wireSwipeScroll(back, body);
  const send = (type, points, timeStamp, inTable = false) => {
    const e = {
      touches: points.map(([clientX, clientY]) => ({ clientX, clientY })), timeStamp, cancelable: true, prevented: false,
      target: { closest: (sel) => (inTable && sel === ".kb-tbl" ? tbl : null) },
      preventDefault() { e.prevented = true; },
    };
    on[type].fn(e);
    return e;
  };
  return { on, body, tbl, frames, send, inBody };
}

test("a swipe anywhere on the open breakdown scrolls it and never reaches the page", () => {
  const s = swipeApp();
  assert.strictEqual(s.on.touchmove.opts.passive, false, "a passive listener could not stop the page's scroll");
  s.send("touchstart", [[200, 400]], 0);
  assert.ok(s.send("touchmove", [[201, 397]], 16).prevented, "held from the first move");
  assert.strictEqual(s.body.scrollTop, 100, "a wobbling tap does not scroll");
  assert.ok(s.send("touchmove", [[202, 340]], 32).prevented);
  assert.strictEqual(s.body.scrollTop, 160, "follows the finger");
});

test("a sideways swipe on a wide table scrolls the table only", () => {
  const s = swipeApp();
  s.send("touchstart", [[300, 400]], 0, true);
  s.send("touchmove", [[290, 401]], 16, true);
  s.send("touchmove", [[250, 420]], 32, true);
  assert.strictEqual(s.tbl.scrollLeft, 100);
  assert.strictEqual(s.body.scrollTop, 100);
});

test("a flick keeps gliding, and a touch stops it without tapping the row under it", () => {
  const s = swipeApp();
  s.send("touchstart", [[200, 400]], 0);
  for (let i = 1; i <= 5; i++) s.send("touchmove", [[200, 400 - i * 20]], i * 16);
  s.send("touchend", [], 85);
  const at = s.body.scrollTop;
  assert.strictEqual(s.frames.length, 1, "a glide starts");
  s.frames.shift()(100);
  s.frames.shift()(116);
  assert.ok(s.body.scrollTop > at, "it moves on");
  assert.ok(s.send("touchstart", [[200, 300]], 130).prevented);
  assert.strictEqual(s.frames.length, 0);
});

test("a finger that rests before lifting does not glide; a pinch is left alone", () => {
  const s = swipeApp();
  s.send("touchstart", [[200, 400]], 0);
  s.send("touchmove", [[200, 380]], 16);
  s.send("touchmove", [[200, 300]], 32);
  s.send("touchend", [], 400);
  assert.strictEqual(s.frames.length, 0);
  const top = s.body.scrollTop;
  s.send("touchstart", [[100, 100], [200, 200]], 500);
  assert.ok(!s.send("touchmove", [[90, 90], [220, 220]], 516).prevented);
  assert.strictEqual(s.body.scrollTop, top);
});

test("the swipe handling is for iOS only, and turns the browser's own panning off there", () => {
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  assert.match(css, /@supports \(-webkit-touch-callout: none\) \{\s*\.kb-back, \.kb-back \* \{ touch-action: pinch-zoom; \}/);
  const src = fs.readFileSync(path.join(__dirname, "..", "static", "breakdown.js"), "utf8");
  assert.match(src, /CSS\.supports\("-webkit-touch-callout", "none"\)\) wireSwipeScroll\(/);
});

test("a flick never swallows a tap that has nothing to stop", () => {
  const flick = (s) => {
    s.send("touchstart", [[200, 400]], 0);
    for (let i = 1; i <= 5; i++) s.send("touchmove", [[200, 400 - i * 20]], i * 16);
    s.send("touchend", [], 85);
  };
  const end = swipeApp();
  end.body.scrollTop = 1500;
  flick(end);
  assert.strictEqual(end.frames.length, 0, "no glide at the end of the breakdown");
  assert.ok(!end.send("touchstart", [[200, 300]], 130).prevented);

  const arriving = swipeApp();
  flick(arriving);
  arriving.body.scrollTop = 1500;
  arriving.frames.shift()(100);
  assert.strictEqual(arriving.frames.length, 0, "the glide ends where the breakdown does");

  const closing = swipeApp();
  flick(closing);
  closing.inBody.yes = false;
  assert.ok(!closing.send("touchstart", [[200, 300]], 130).prevented, "Close works during a glide");
});

test("a swipe that starts a little sideways still scrolls when nothing scrolls sideways", () => {
  for (const narrow of [false, true]) {
    const s = swipeApp();
    if (narrow) s.tbl.scrollWidth = 400;
    s.send("touchstart", [[200, 400]], 0, narrow);
    s.send("touchmove", [[207, 396]], 16, narrow);
    s.send("touchmove", [[207, 200]], 32, narrow);
    assert.strictEqual(s.body.scrollTop, 300, narrow ? "on a table that fits" : "off the tables");
  }
});
