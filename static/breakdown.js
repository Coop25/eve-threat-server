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
    "<td>" + sys + "</td>" +
    '<td class="kb-ship">' + victim + "</td>" +
    "<td>" + escapeHtml(k.attacker_ship_name || "—") + "</td>" +
    '<td class="num">' + thousands(k.attackers) + "</td>" +
    '<td class="kb-why"><span class="kb-tag">' + tag + "</span>" + escapeHtml(k.explanation) +
    (k.note ? '<span class="kb-note">' + escapeHtml(k.note) + "</span>" : "") + "</td>" +
    '<td class="kb-yn">' + (yes ? '<span aria-hidden="true">✓</span><span class="sr">counts</span>' : '<span aria-hidden="true">–</span><span class="sr">doesn&#39;t count</span>') + "</td></tr>";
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

/** @param {boolean} on */
function setPageInert(on) {
  const page = byId("app");
  if (page) page.inert = on;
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
  if (!el || el.isConnected === false) {
    el = Array.from(document.querySelectorAll("[data-breakdown]")).find((b) => /** @type {HTMLElement} */ (b).dataset.breakdown === String(kb.id)) || null;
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

/** Wires the dialog shell in index.html. */
function wireBreakdown() {
  const back = byId("kb");
  if (!back) return;
  document.addEventListener("keydown", onBreakdownKey);
  back.addEventListener("mousedown", onBreakdownDown);
  back.addEventListener("click", onBreakdownClick);
  const close = byId("kb-close");
  if (close) close.addEventListener("click", closeBreakdown);
}
