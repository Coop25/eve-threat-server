// @ts-check
// The kill breakdown window: why a capsuleer is (or is not) a threat, kill by
// kill. Clicking a threat badge (renderRow's levelBadge) opens it; the page
// wiring in app.js calls openBreakdown and wireBreakdown. The builders at
// the top touch no DOM and are tested by scripts/breakdown.test.cjs. Loaded
// after common.js (escapeHtml, formatAge, api, byId) and scan-render.js
// (LEVEL_LABEL, levelKey, extLink, securityOf, ageTime, thousands, EXT_ICON).
//
// The dialog shell (#kb) is in index.html: a backdrop with a role="dialog",
// aria-modal, labelled by the #kb-title heading every builder renders.

/** How each category reads in the summary sentence: [one, many]. */
const KB_PHRASE = {
  filtered: ["kill your settings leave out", "kills your settings leave out"],
  gank: ["gank", "ganks"],
  gank_hull: ["highsec kill in a gank ship", "highsec kills in gank ships"],
  fleet: ["fleet kill", "fleet kills"],
  hunting_pve: ["hunting kill on a PvE ship", "hunting kills on PvE ships"],
  hunting_hull: ["kill in a hunter hull", "kills in hunter hulls"],
  pod: ["pod on its own", "pods on their own"],
  pod_followup: ["pod right after its ship", "pods right after their ships"],
  anti_gank: ["kill on a ganker or their pod (anti-ganking)", "kills on gankers and their pods (anti-ganking)"],
  legal_highsec: ["legal highsec kill", "legal highsec kills"],
  pvp: ["PvP kill", "PvP kills"],
};

/** The short tag a kill's category shows in the table. */
const KB_TAG = {
  filtered: "filtered", gank: "gank", gank_hull: "gank ship", fleet: "fleet fight", hunting_pve: "hunting",
  hunting_hull: "hunter hull", pod: "lone pod", pod_followup: "pod after ship", anti_gank: "anti-gank",
  legal_highsec: "legal highsec", pvp: "PvP",
};

const KB_YES = '<span class="kb-chip kb-yes"><span aria-hidden="true">✓</span> counts</span>';
const KB_NO = '<span class="kb-chip kb-no"><span aria-hidden="true">–</span> doesn&#39;t count</span>';

/** @param {string} c */
function kbKnown(c) {
  return Object.prototype.hasOwnProperty.call(KB_PHRASE, c);
}

/**
 * "90d", "1y", or "" when the window has no limit.
 * @param {any} days
 */
function windowText(days) {
  const d = Number(days) || 0;
  if (d <= 0) return "";
  return d === 365 ? "1y" : d + "d";
}

/**
 * One plain-text sentence for the summary, e.g. "19 kills in 90d, none count
 * as a threat: 18 kills on gankers and their pods (anti-ganking), 1 legal
 * highsec kill." Categories read in the order the server sent them
 * (counting ones first). The result is text: escape it for HTML.
 * @param {any} s the breakdown summary
 * @returns {string}
 */
function breakdownSentence(s) {
  const n = Number(s && s.kills) || 0;
  const w = windowText(s && s.window_days);
  if (!n) return "No kills " + (w ? "in " + w : "in your window") + ".";
  const c = Number(s.counted) || 0;
  let verdict;
  if (c === 0) verdict = "none count as a threat";
  else if (c === n) verdict = n === 1 ? "it counts as a threat" : n === 2 ? "both count as a threat" : "all count as a threat";
  else verdict = thousands(c) + (c === 1 ? " counts" : " count") + " as a threat";
  const parts = (s.by_category || []).map((/** @type {any} */ x) => {
    const k = Number(x.count) || 0;
    const words = kbKnown(x.category) ? KB_PHRASE[/** @type {keyof typeof KB_PHRASE} */ (x.category)] : ["other kill", "other kills"];
    return thousands(k) + " " + words[k === 1 ? 0 : 1];
  });
  return thousands(n) + " " + (n === 1 ? "kill" : "kills") + (w ? " in " + w : "") + ", " + verdict + (parts.length ? ": " + parts.join(", ") : "") + ".";
}

/**
 * The dialog's header: the #kb-title heading with the zKillboard link, the
 * level badge and the corp / alliance, then `after` (already HTML).
 * @param {any} cap {name, zkill_url, corp_name, corp_zkill_url, alliance_name, alliance_zkill_url}
 * @param {any} level
 * @param {string} after
 */
function kbHead(cap, level, after) {
  const lv = levelKey(level);
  const url = cap.zkill_url;
  const name = typeof url === "string" && url.startsWith(ZKILL_PREFIX)
    ? '<a class="kb-name" href="' + escapeHtml(url) + '" target="_blank" rel="noopener" title="Open on zKillboard (new tab)">' + escapeHtml(cap.name) + EXT_ICON + "</a>"
    : '<span class="kb-name">' + escapeHtml(cap.name) + "</span>";
  const org = [cap.corp_name ? extLink(cap.corp_name, cap.corp_zkill_url) : "", cap.alliance_name ? extLink(cap.alliance_name, cap.alliance_zkill_url) : ""].filter(Boolean).join(" ");
  return '<header class="kb-head"><h2 id="kb-title"><span class="kb-pre">Kill breakdown</span>' + name + "</h2>" +
    '<div class="kb-sub"><span class="lvl lvl-' + lv + '">' + LEVEL_LABEL[lv] + "</span>" + (org ? '<span class="org">' + org + "</span>" : "") + "</div>" +
    after + "</header>";
}

/** @param {any} row */
function kbCapFromRow(row) {
  return {
    name: row.name, zkill_url: row.zkill_url, corp_name: row.corp_name, corp_zkill_url: row.corp_zkill_url,
    alliance_name: row.alliance_name, alliance_zkill_url: row.alliance_zkill_url,
  };
}

/**
 * The dialog while the breakdown loads, from the table row.
 * @param {any} row
 * @returns {string}
 */
function renderBreakdownLoading(row) {
  return kbHead(kbCapFromRow(row), row.level, "") + '<p class="kb-state" role="status">Loading kill breakdown…</p>';
}

/**
 * The dialog when the breakdown could not load.
 * @param {any} row
 * @param {string} message
 * @returns {string}
 */
function renderBreakdownError(row, message) {
  return kbHead(kbCapFromRow(row), row.level, "") +
    '<p class="kb-state kb-err" role="alert">Could not load the kill breakdown: ' + escapeHtml(message) + "</p>";
}

/** Confidence levels the server sends, with how the chip says them. */
const KB_CONF = { high: "High", medium: "Medium", low: "Low" };

/**
 * A kill's confidence level, or "" when the server sent none it knows.
 * @param {any} c {level, why}
 * @returns {"high" | "medium" | "low" | ""}
 */
function kbConfLevel(c) {
  const l = c && c.level;
  return l === "high" || l === "medium" || l === "low" ? l : "";
}

/**
 * The confidence chip on a kill: how sure the server is of its category,
 * with the reason as a tooltip (the reason is also in the trail, for touch
 * and screen readers). "" when the server sent none.
 * @param {any} c {level, why}
 */
function kbConfChip(c) {
  const l = kbConfLevel(c);
  if (!l) return "";
  return '<span class="kb-conf kb-conf-' + l + '" title="' + escapeHtml(c.why || "") + '">' + KB_CONF[l] + " confidence</span>";
}

/**
 * The checks that decided a kill, as a disclosure under its explanation: each
 * question in the order it was asked, with the evidence, up to the one that
 * answered yes, then how sure that answer is. "" when the server sent no
 * steps.
 * @param {any[]} steps [{check, matched, detail}]
 * @param {any} [conf] {level, why}
 * @returns {string}
 */
function kbTrail(steps, conf) {
  if (!Array.isArray(steps) || !steps.length) return "";
  const items = steps.map((st, i) => {
    const yes = Boolean(st && st.matched);
    return '<li class="kb-step' + (yes ? " kb-step-yes" : "") + '">' +
      '<span class="kb-step-n" aria-hidden="true">' + (i + 1) + "</span>" +
      '<span class="kb-step-q">' + escapeHtml(st && st.check) + "</span>" +
      '<span class="kb-step-d">' + escapeHtml(st && st.detail) + "</span></li>";
  }).join("");
  const l = kbConfLevel(conf);
  const why = l ? '<p class="kb-conf-why"><b class="kb-conf-' + l + '">' + KB_CONF[l] + " confidence.</b> " + escapeHtml(conf.why || "") + "</p>" : "";
  return '<details class="kb-trail"><summary>How we decided <span>' + steps.length + (steps.length === 1 ? " check" : " checks") + "</span></summary>" +
    "<ol>" + items + "</ol>" + why + "</details>";
}

/** How the kill checks work, above the kill table. */
const KB_METHOD = '<details class="kb-method"><summary>How each kill is judged</summary>' +
  "<p>A killmail says who died, who shot, where and in what ships. It carries no war, suspect, criminal or duel flag, " +
  "so whether a highsec kill was legal is worked out from what CONCORD did. CONCORD never appears on the victim's killmail: " +
  "when it responds, the ganker's ship dies on a killmail of its own a few minutes later. zKillboard links the two and labels the kill " +
  "&ldquo;ganked&rdquo;. Older kills that came only from zKillboard's daily archive have no labels, so for those we look for a CONCORD " +
  "kill of one of the attackers within 10 minutes ourselves. A highsec kill with no CONCORD response means the victim was most likely legal to shoot.</p>" +
  "<p>Each kill goes through the same questions in a fixed order: your settings, CONCORD, gankers shot, gank ships, fleet size, " +
  "PvE victims, hunter hulls, pods, other highsec kills, and finally plain PvP. The first question that answers yes decides the kill. " +
  "Open <b>How we decided</b> on a kill to see each question with the evidence for its answer.</p>" +
  "<p>Each kill also has a confidence. <b>High</b>: decided by facts on the killmail, or a CONCORD loss we found. " +
  "<b>Medium</b>: a strong pattern with known exceptions (a gank ship, a ganker shot, a legal highsec kill), or a gang size counted " +
  "from the attackers. <b>Low</b>: data was missing, such as an unknown system or gang size.</p></details>";

/**
 * One kill in the table; the age links the kill on zKillboard.
 * @param {any} k
 * @param {number} now
 */
function kbKillRow(k, now) {
  const url = k.zkill_url;
  const when = typeof url === "string" && url.startsWith(ZKILL_PREFIX)
    ? '<a class="kb-link" href="' + escapeHtml(url) + '" target="_blank" rel="noopener" title="Open this kill on zKillboard (new tab)">' + ageTime(k.time, now) + EXT_ICON + "</a>"
    : ageTime(k.time, now);
  const sec = securityOf(k);
  const sys = escapeHtml(k.system_name || "Unknown system") + (sec ? ' <span class="sec ' + sec.cls + '">' + sec.text + "</span>" : "");
  const victim = "<b>" + escapeHtml(k.victim_ship_name || "Unknown ship") + "</b>" +
    (k.victim_group_name && k.victim_group_name !== k.victim_ship_name ? '<span class="kb-dim">' + escapeHtml(k.victim_group_name) + "</span>" : "");
  const tag = kbKnown(k.category) ? KB_TAG[/** @type {keyof typeof KB_TAG} */ (k.category)] : escapeHtml(k.category);
  const yes = Boolean(k.counts);
  return '<tr class="kb-k' + (yes ? " kb-k-yes" : "") + '">' +
    '<td class="kb-when">' + when + "</td>" +
    '<td class="kb-sys">' + sys + "</td>" +
    '<td class="kb-ship">' + victim + "</td>" +
    '<td class="kb-with">' + escapeHtml(k.attacker_ship_name || "—") + "</td>" +
    '<td class="num kb-att" data-unit="' + (Number(k.attackers) === 1 ? "attacker" : "attackers") + '">' + thousands(k.attackers) + "</td>" +
    '<td class="kb-why"><span class="kb-tag">' + tag + "</span>" + kbConfChip(k.confidence) + escapeHtml(k.explanation) +
    (k.note ? '<span class="kb-note">' + escapeHtml(k.note) + "</span>" : "") + kbTrail(k.steps, k.confidence) + "</td>" +
    '<td class="kb-yn">' + (yes ? '<span aria-hidden="true">✓</span><span class="sr">counts</span>' : '<span aria-hidden="true">–</span><span class="sr">doesn&#39;t count</span>') + "</td></tr>";
}

/** The hull tags as the window says them. */
const KB_HULL_TAG = { hunter: "hunter hull", gank: "gank ship" };
/** The busiest stretch of the day is this many hours long. */
const KB_STRETCH_HOURS = 4;

/** @param {number} h */
function eveHour(h) {
  return String(((h % 24) + 24) % 24).padStart(2, "0") + ":00";
}

/**
 * The KB_STRETCH_HOURS-hour stretch of the day (UTC, wrapping midnight)
 * with the most kills; on a tie the one starting earliest in the day. null
 * when there are no kills.
 * @param {number[]} hours 24 counts by UTC hour
 * @returns {{start: number, end: number, count: number} | null}
 */
function busiestStretch(hours) {
  const h = Array.from({ length: 24 }, (_, i) => Number((hours || [])[i]) || 0);
  let best = null;
  for (let start = 0; start < 24; start++) {
    let n = 0;
    for (let k = 0; k < KB_STRETCH_HOURS; k++) n += h[(start + k) % 24];
    if (n > 0 && (!best || n > best.count)) best = { start, end: (start + KB_STRETCH_HOURS) % 24, count: n };
  }
  return best;
}

/**
 * ISK in short form: 1.2B, 123.5M, 45K, 900.
 * @param {any} v
 */
function iskText(v) {
  const n = Number(v) || 0;
  if (n >= 1e9) return (n / 1e9).toFixed(1) + "B ISK";
  if (n >= 1e6) return (n / 1e6).toFixed(1) + "M ISK";
  if (n >= 1e3) return Math.round(n / 1e3) + "K ISK";
  return Math.round(n) + " ISK";
}

/**
 * Their top attacking hulls with a bar each, scaled to the first. "" when
 * there are none.
 * @param {any[]} hulls
 * @returns {string}
 */
function kbHulls(hulls) {
  if (!hulls || !hulls.length) return "";
  const top = Math.max(1, ...hulls.map((h) => Number(h.count) || 0));
  return '<section class="kb-sec" aria-labelledby="kb-hulls-h"><h3 id="kb-hulls-h">Ships they fly<span>kills in the window</span></h3><ul class="kb-hulls">' +
    hulls.map((h) => {
      const n = Number(h.count) || 0;
      const tag = Object.prototype.hasOwnProperty.call(KB_HULL_TAG, h.tag) ? '<span class="kb-htag kb-htag-' + h.tag + '">' + KB_HULL_TAG[/** @type {keyof typeof KB_HULL_TAG} */ (h.tag)] + "</span>" : "";
      return '<li><span class="kb-hname"><span class="kb-hn">' + escapeHtml(h.name) + "</span>" + tag + "</span>" +
        '<span class="kb-hbar" aria-hidden="true"><span style="width:' + Math.round((n / top) * 100) + '%"></span></span>' +
        '<span class="kb-n">' + thousands(n) + "</span></li>";
    }).join("") + "</ul></section>";
}

/**
 * The 24-hour activity strip (EVE time is UTC) with the current hour marked
 * and the busiest stretch named.
 * @param {number[]} hours
 * @param {number} nowHour the current UTC hour
 * @returns {string}
 */
function kbHours(hours, nowHour) {
  const h = Array.from({ length: 24 }, (_, i) => Number((hours || [])[i]) || 0);
  const top = Math.max(1, ...h);
  const best = busiestStretch(h);
  const cols = h.map((n, i) =>
    '<span class="kb-hr' + (i === nowHour ? " kb-hr-now" : "") + '" title="' + eveHour(i) + " EVE: " + n + (n === 1 ? " kill" : " kills") + '">' +
    '<span style="height:' + (n ? Math.max(8, Math.round((n / top) * 100)) : 0) + '%"></span></span>').join("");
  const said = h.map((n, i) => (n ? eveHour(i) + " " + n : "")).filter(Boolean).join(", ") || "none";
  const line = best
    ? "Most active " + eveHour(best.start) + "–" + eveHour(best.end) + " EVE · now " + eveHour(nowHour)
    : "No kills in this window · now " + eveHour(nowHour) + " EVE";
  return '<section class="kb-sec" aria-labelledby="kb-act-h"><h3 id="kb-act-h">Activity<span>kills by hour, EVE time</span></h3>' +
    '<div class="kb-hours" role="img" aria-label="' + escapeHtml("Kills by hour, EVE time: " + said) + '">' + cols + "</div>" +
    '<div class="kb-hlabels" aria-hidden="true"><span>00</span><span>06</span><span>12</span><span>18</span><span>24</span></div>' +
    '<p class="kb-hline">' + escapeHtml(line) + "</p></section>";
}

/**
 * Their newest losses this server has; each opens on zKillboard.
 * @param {any[]} losses
 * @param {number} now
 * @returns {string}
 */
function kbLosses(losses, now) {
  let h = '<section class="kb-sec" aria-labelledby="kb-loss-h"><h3 id="kb-loss-h">Recent losses<span>the ones this server has</span></h3>';
  if (!losses || !losses.length) return h + '<p class="kb-state">No losses on record in this window.</p></section>';
  h += '<div class="kb-tbl"><table><thead><tr><th>When</th><th>System</th><th>Ship lost</th><th class="num">Attackers</th><th class="num">Value</th></tr></thead><tbody>';
  h += losses.map((l) => {
    const url = l.zkill_url;
    const when = typeof url === "string" && url.startsWith(ZKILL_PREFIX)
      ? '<a class="kb-link" href="' + escapeHtml(url) + '" target="_blank" rel="noopener" title="Open this loss on zKillboard (new tab)">' + ageTime(l.time, now) + EXT_ICON + "</a>"
      : ageTime(l.time, now);
    const sec = securityOf(l);
    return '<tr class="kb-k"><td class="kb-when">' + when + "</td>" +
      '<td class="kb-sys">' + escapeHtml(l.system_name || "Unknown system") + (sec ? ' <span class="sec ' + sec.cls + '">' + sec.text + "</span>" : "") + "</td>" +
      '<td class="kb-ship"><b>' + escapeHtml(l.ship_name || "Unknown ship") + "</b></td>" +
      '<td class="num kb-att" data-unit="' + (Number(l.attackers) === 1 ? "attacker" : "attackers") + '">' + thousands(l.attackers) + "</td>" +
      '<td class="num kb-val">' + iskText(l.value) + "</td></tr>";
  }).join("");
  return h + "</tbody></table></div></section>";
}

/**
 * The ships they lost to CONCORD: how many, how many without a kill just
 * before, and the newest ones with what they paid for. "" when there are none.
 * @param {any} c {losses, no_kill, list}
 * @param {number} days the window in days, 0 for no limit
 * @param {number} now
 * @returns {string}
 */
function kbConcord(c, days, now) {
  const n = Number(c && c.losses) || 0;
  if (!n) return "";
  const list = c.list || [];
  const noKill = Number(c.no_kill) || 0;
  const w = windowText(days);
  const parts = [];
  if (n - noKill) parts.push(thousands(n - noKill) + " right after a kill of theirs");
  if (noKill) parts.push(thousands(noKill) + " with no kill found");
  /** @param {any} url @param {string} html @param {string} title */
  const link = (url, html, title) => (typeof url === "string" && url.startsWith(ZKILL_PREFIX)
    ? '<a class="kb-link" href="' + escapeHtml(url) + '" target="_blank" rel="noopener" title="' + title + ' on zKillboard (new tab)">' + html + EXT_ICON + "</a>"
    : html);
  let h = '<section class="kb-sec" aria-labelledby="kb-conc-h"><h3 id="kb-conc-h">Lost to CONCORD<span>' + plural(n, "ship") + (w ? " in " + w : "") + "</span></h3>" +
    '<p class="kb-conc-sum">' + escapeHtml(parts.join(", ")) + ". CONCORD destroys whoever attacks illegally in highsec, so each loss is an attack." +
    (noKill ? " With no kill in the 10 minutes before, the target usually got away; it can also be a ship lost on purpose to pull CONCORD elsewhere, or a mistake." : "") +
    " These losses do not change the threat level.</p>";
  h += '<div class="kb-tbl"><table><thead><tr><th>When</th><th>System</th><th>Ship lost</th><th class="num">Value</th><th>Killed just before</th></tr></thead><tbody>';
  h += list.map((/** @type {any} */ l) => {
    const sec = securityOf(l);
    return '<tr class="kb-k"><td class="kb-when">' + link(l.zkill_url, ageTime(l.time, now), "Open this loss") + "</td>" +
      '<td class="kb-sys">' + escapeHtml(l.system_name || "Unknown system") + (sec ? ' <span class="sec ' + sec.cls + '">' + sec.text + "</span>" : "") + "</td>" +
      '<td class="kb-ship"><b>' + escapeHtml(l.ship_name || "Unknown ship") + "</b></td>" +
      '<td class="num kb-val">' + (Number(l.value) ? iskText(l.value) : "—") + "</td>" +
      '<td class="kb-before">' + (l.kill_url ? link(l.kill_url, escapeHtml(l.kill_ship_name || "Unknown ship"), "Open the kill") : '<span class="kb-none">no kill found</span>') + "</td></tr>";
  }).join("");
  return h + "</tbody></table></div>" + (n > list.length ? '<p class="kb-capnote">Showing newest ' + thousands(list.length) + " of " + thousands(n) + ".</p>" : "") + "</section>";
}

/**
 * The whole dialog for a loaded breakdown: header with the summary sentence,
 * the categories (counting ones first, as sent) and the newest kills.
 * @param {any} data a scan.Breakdown
 * @param {any} row the table row the badge belongs to (its level, fallback names)
 * @param {number} [now]
 * @returns {string}
 */
function renderBreakdown(data, row, now) {
  const t = now == null ? Date.now() : now;
  const s = data.summary || {};
  const cap = data.capsuleer && data.capsuleer.name ? data.capsuleer : kbCapFromRow(row || {});
  // The table badge's level: with no known system the server scores the
  // capsuleer alone and can pick another profile than the room did.
  const level = row && row.level ? row.level : s.level;
  let h = kbHead(cap, level, '<p class="kb-sum">' + escapeHtml(breakdownSentence(s)) + "</p>");
  h += kbHulls(data.hulls || []);
  if (data.hours) h += kbHours(data.hours, new Date(t).getUTCHours());
  h += kbConcord(data.concord, s.window_days, t);
  if (data.losses) h += kbLosses(data.losses, t);
  const kills = data.kills || [];
  const cats = s.by_category || [];
  if (cats.length) {
    h += '<section class="kb-sec" aria-labelledby="kb-cats-h"><h3 id="kb-cats-h">By kind of kill</h3><ul class="kb-cats">' +
      cats.map((/** @type {any} */ c) => '<li class="kb-cat' + (c.counts ? " kb-cat-yes" : "") + '">' +
        '<span class="kb-n">' + thousands(c.count) + "</span>" +
        '<span class="kb-cat-t"><b>' + escapeHtml(c.label) + "</b>" + (c.counts ? KB_YES : KB_NO) + "</span>" +
        '<span class="kb-cat-x">' + escapeHtml(c.explanation) + "</span></li>").join("") +
      "</ul></section>";
  }
  if (kills.length) {
    const total = Number(s.kills) || kills.length;
    h += '<section class="kb-sec" aria-labelledby="kb-kills-h"><h3 id="kb-kills-h">Kills<span>newest first · each opens on zKillboard</span></h3>' +
      KB_METHOD +
      (total > kills.length ? '<p class="kb-capnote">Showing newest ' + thousands(kills.length) + " of " + thousands(total) + " kills.</p>" : "") +
      '<div class="kb-tbl"><table><thead><tr><th>When</th><th>System</th><th>Victim</th><th>Their ship</th><th class="num">Attackers</th><th>Why</th><th>Counts</th></tr></thead><tbody>' +
      kills.map((/** @type {any} */ k) => kbKillRow(k, t)).join("") +
      "</tbody></table></div></section>";
  }
  return h;
}

// ---------- the dialog (page wiring) ----------

/** What the dialog shows: open, the badge that opened it, the request in flight. */
const kb = {
  open: false,
  /** @type {any} */
  opener: null,
  /** The capsuleer shown, for finding the badge again after a re-render. */
  id: 0,
  /** Bumped by every open and close, so a late answer is dropped. */
  seq: 0,
  /** A press started on the backdrop itself (not a drag out of the dialog). */
  downOnBack: false,
};

const KB_FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex="-1"])';

/**
 * @param {any} id
 * @param {any} systemId
 */
function breakdownURL(id, systemId) {
  const sys = Number(systemId) || 0;
  return "/api/capsuleers/" + encodeURIComponent(String(id)) + "/breakdown" + (sys > 0 ? "?system=" + sys : "");
}

/**
 * Takes the page behind the dialog out of use. inert stops taps and focus but
 * not scrolling, so html.kb-open (styles.css) also locks the page's scroll.
 * @param {boolean} on
 */
function setPageInert(on) {
  const page = byId("app");
  if (page) page.inert = on;
  const root = document.documentElement;
  if (root) root.classList.toggle("kb-open", on);
}

/**
 * Opens the dialog for a table row and loads its breakdown.
 * @param {any} row the capsuleer's table row
 * @param {any} systemId the card's system (0 when unknown)
 * @param {any} opener the badge, which gets focus back on close
 * @returns {Promise<void>}
 */
async function openBreakdown(row, systemId, opener) {
  const back = byId("kb");
  const body = byId("kb-body");
  if (!back || !body) return;
  const seq = ++kb.seq;
  kb.open = true;
  kb.opener = opener;
  kb.id = Number(row.character_id) || 0;
  hideTip();
  body.innerHTML = renderBreakdownLoading(row);
  back.hidden = false;
  setPageInert(true);
  const close = byId("kb-close");
  if (close) close.focus();
  try {
    const data = await api(breakdownURL(row.character_id, systemId));
    if (seq !== kb.seq) return;
    body.innerHTML = renderBreakdown(data, row, Date.now());
  } catch (e) {
    if (seq !== kb.seq) return;
    body.innerHTML = renderBreakdownError(row, /** @type {Error} */ (e).message);
  }
}

/** Closes the dialog and puts focus back on the badge (or its rebuilt twin). */
function closeBreakdown() {
  if (!kb.open) return;
  kb.open = false;
  kb.seq++;
  const back = byId("kb");
  const body = byId("kb-body");
  if (back) back.hidden = true;
  if (body) body.innerHTML = "";
  setPageInert(false);
  let el = kb.opener;
  if (!el || el.isConnected === false || el.hidden) {
    // A name in the slim banner comes back by its id, unless it folded behind
    // "+N more"; otherwise the row's badge.
    const twin = el && el.id ? byId(el.id) : null;
    el = (twin && !twin.hidden && twin) || Array.from(document.querySelectorAll("[data-breakdown]")).find((b) => !String(b.id || "").startsWith("drv-") && /** @type {HTMLElement} */ (b).dataset.breakdown === String(kb.id)) || null;
  }
  kb.opener = null;
  if (el) el.focus();
}

/**
 * Escape closes; Tab and Shift+Tab wrap inside the dialog.
 * @param {KeyboardEvent} e
 */
function onBreakdownKey(e) {
  if (!kb.open) return;
  if (e.key === "Escape") {
    e.preventDefault();
    e.stopPropagation();
    closeBreakdown();
    return;
  }
  if (e.key !== "Tab") return;
  const dialog = byId("kb-dialog");
  if (!dialog) return;
  const items = /** @type {HTMLElement[]} */ (Array.from(dialog.querySelectorAll(KB_FOCUSABLE)));
  if (!items.length) {
    e.preventDefault();
    return;
  }
  const first = items[0];
  const last = items[items.length - 1];
  const active = document.activeElement;
  const inside = Boolean(active) && dialog.contains(active);
  if (e.shiftKey && (!inside || active === first)) {
    e.preventDefault();
    last.focus();
  } else if (!e.shiftKey && (!inside || active === last)) {
    e.preventDefault();
    first.focus();
  }
}

/** @param {{target: any}} e */
function onBreakdownDown(e) {
  kb.downOnBack = e.target === byId("kb");
}

/**
 * A click on the backdrop (pressed and released there) closes the dialog.
 * @param {{target: any}} e
 */
function onBreakdownClick(e) {
  const onBack = kb.downOnBack && e.target === byId("kb");
  kb.downOnBack = false;
  if (onBack) closeBreakdown();
}

/** Finger travel (px) before a touch counts as a swipe, not a tap. */
const SWIPE_SLOP = 6;
/** Glide after a flick: how fast it fades (ms) and the speed (px/ms) it starts and stops at. */
const GLIDE_FADE_MS = 325;
const GLIDE_MIN = 0.05;
/** A finger that rests this long (ms) before lifting does not flick. */
const GLIDE_REST_MS = 80;

/**
 * Scrolls the dialog from its touch events instead of leaving it to the
 * browser. iOS Safari can hand a swipe on the dialog to the page behind it,
 * even with the page inert and html locked, so every one-finger move is
 * cancelled here and applied to the dialog: up and down to its body, sideways
 * to the table under the finger. Two fingers still zoom.
 * @param {HTMLElement} back the backdrop, which covers the whole page
 * @param {HTMLElement} body the part that scrolls
 */
function wireSwipeScroll(back, body) {
  /** @type {{x: number, y: number, t: number, v: number, axis: "" | "x" | "y", table: any} | null} */
  let swipe = null;
  let frame = 0;

  /** Moves the swiped box by d px. @param {"x" | "y"} axis @param {any} table @param {number} d */
  const scrollBy = (axis, table, d) => {
    if (axis === "y") body.scrollTop += d;
    else if (table) table.scrollLeft += d;
  };
  /** Whether that box has room left in the direction of d. @param {"x" | "y"} axis @param {any} table @param {number} d */
  const canScroll = (axis, table, d) => {
    const at = axis === "y" ? body.scrollTop : table ? table.scrollLeft : 0;
    const max = axis === "y" ? body.scrollHeight - body.clientHeight : table ? table.scrollWidth - table.clientWidth : 0;
    return d > 0 ? at < max - 1 : at > 0;
  };
  const stopGlide = () => {
    const gliding = frame !== 0;
    if (gliding) cancelAnimationFrame(frame);
    frame = 0;
    return gliding;
  };

  back.addEventListener("touchstart", (e) => {
    const p = e.touches[0];
    const target = /** @type {any} */ (e.target);
    // Touching a glide stops it, and must not also open the kill under the finger. Close still works.
    if (stopGlide() && e.cancelable && body.contains(target)) e.preventDefault();
    swipe = e.touches.length === 1
      ? { x: p.clientX, y: p.clientY, t: e.timeStamp, v: 0, axis: "", table: target && target.closest ? target.closest(".kb-tbl") : null }
      : null;
  }, { passive: false });

  back.addEventListener("touchmove", (e) => {
    if (!swipe || e.touches.length !== 1) {
      swipe = null;
      return;
    }
    // From the first move: once the browser starts a scroll it cannot be cancelled.
    if (e.cancelable) e.preventDefault();
    const p = e.touches[0];
    const dx = swipe.x - p.clientX;
    const dy = swipe.y - p.clientY;
    if (!swipe.axis) {
      // Sideways only where a table can move; elsewhere wait for the up or down part.
      const wide = swipe.table && swipe.table.scrollWidth > swipe.table.clientWidth;
      const ax = wide ? Math.abs(dx) : 0;
      if (Math.max(ax, Math.abs(dy)) < SWIPE_SLOP) return;
      swipe.axis = ax > Math.abs(dy) ? "x" : "y";
    }
    const d = swipe.axis === "y" ? dy : dx;
    scrollBy(swipe.axis, swipe.table, d);
    swipe.v = swipe.v * 0.3 + (d / Math.max(1, e.timeStamp - swipe.t)) * 0.7;
    swipe.x = p.clientX;
    swipe.y = p.clientY;
    swipe.t = e.timeStamp;
  }, { passive: false });

  back.addEventListener("touchend", (e) => {
    const s = swipe;
    swipe = null;
    if (!s || !s.axis || e.timeStamp - s.t > GLIDE_REST_MS || Math.abs(s.v) < GLIDE_MIN || !canScroll(s.axis, s.table, s.v)) return;
    const axis = s.axis;
    let v = s.v;
    let last = 0;
    /** @param {number} now */
    const step = (now) => {
      const dt = last ? Math.min(now - last, 50) : 16;
      last = now;
      scrollBy(axis, s.table, v * dt);
      v *= Math.exp(-dt / GLIDE_FADE_MS);
      frame = kb.open && Math.abs(v) >= GLIDE_MIN && canScroll(axis, s.table, v) ? requestAnimationFrame(step) : 0;
    };
    frame = requestAnimationFrame(step);
  });

  back.addEventListener("touchcancel", () => {
    swipe = null;
  });
}

/** Wires the dialog shell in index.html. */
function wireBreakdown() {
  const back = byId("kb");
  if (!back) return;
  document.addEventListener("keydown", onBreakdownKey);
  back.addEventListener("mousedown", onBreakdownDown);
  back.addEventListener("click", onBreakdownClick);
  const close = byId("kb-close");
  if (close) close.addEventListener("click", closeBreakdown);
  const body = byId("kb-body");
  // Only iOS supports -webkit-touch-callout; elsewhere the browser scrolls the dialog itself.
  if (body && CSS.supports("-webkit-touch-callout", "none")) wireSwipeScroll(back, body);
}
