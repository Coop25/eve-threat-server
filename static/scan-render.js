// @ts-check
// Pure HTML builders for the scan page: live-system tiles, the detail area,
// the capsuleer table and its rich tooltips. No DOM. Loaded after
// scan-state.js (LEVEL_RANK, VERDICT_RANK, zkillSystemURL, expiresIn) and
// common.js (escapeHtml, formatAge); tested by scripts/app.test.cjs.
//
// Tooltips: each builder returns tooltip HTML with every server string
// escaped; the element carrying it stores that HTML escaped again in a
// data-tip attribute (tipAttr), which the page wiring reads and shows.

const ZKILL_PREFIX = "https://zkillboard.com/";
/** Same order as threat.Rank on the server: unknown is not safe, so it outranks quiet. */
const VERDICT_LABEL = { danger: "DANGER", caution: "CAUTION", quiet: "QUIET", unknown: "UNKNOWN" };
const LEVEL_LABEL = { high: "HIGH", caution: "CAUTION", low: "LOW", unknown: "UNKNOWN" };
const LEVEL_INFO = {
  high: "Meets your hunter or ganker threshold for this kind of space.",
  caution: "Some recent PvP, but below your thresholds.",
  unknown: "No killmail history could be checked for this name. Unknown is not the same as safe.",
  low: "No kills worth worrying about in your window.",
};
/** A last kill newer than this shows red. */
const RECENT_KILL_MS = 24 * 60 * 60 * 1000;
const MIX_ORDER = ["high", "caution", "unknown", "low"];
/** Highsec attack battlecruiser kills that flag a ganker on their own (threat.gankHullKillsForGanker). */
const GANK_HULL_KILLS_FOR_GANKER = 2;

const EXT_ICON = '<svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true"><path d="M5.5 2.5h-3v9h9v-3M8 2.5h3.5V6M11.5 2.5 6.5 7.5" fill="none" stroke="currentColor" stroke-width="1.5"/></svg>';
const WARN_ICON = '<svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 1.5L15 14H1z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/><path d="M8 6v4M8 11.5v1.2" stroke="currentColor" stroke-width="1.6"/></svg>';
const Q_ICON = '<svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="6.5" fill="none" stroke="currentColor" stroke-width="1.5"/><path d="M8 4.5v4.5M8 10.8v1.2" stroke="currentColor" stroke-width="1.6"/></svg>';

/** @param {any} card */
function verdictOf(card) {
  const v = card && card.result && card.result.verdict;
  return v || { level: "unknown", headline: "", driving: [], reasons: [], coverage_warning: "" };
}

/**
 * Who scanned: "you", else the scanning character, else the submitter.
 * @param {any} scan
 * @param {string} [meId]
 */
function scannedBy(scan, meId) {
  if (!scan) return "";
  if (meId && scan.submitted_by === meId) return "you";
  return scan.scanner_character || scan.submitted_by_name || "";
}

/**
 * Worst level first, then (with arrived) capsuleers new since the previous
 * scan, then highest score.
 * @param {any} a
 * @param {any} b
 * @param {Set<string>} [arrived] lower-case names from arrivedSet
 */
function compareRows(a, b, arrived) {
  // Blue capsuleers (standings.js) sink below everyone still scored.
  if (isBlueRow(a) !== isBlueRow(b)) return isBlueRow(a) ? 1 : -1;
  const la = LEVEL_RANK[a.level] ?? 1;
  const lb = LEVEL_RANK[b.level] ?? 1;
  if (la !== lb) return lb - la;
  if (arrived && arrived.size) {
    const na = arrived.has(String(a.name).toLowerCase());
    const nb = arrived.has(String(b.name).toLowerCase());
    if (na !== nb) return na ? -1 : 1;
  }
  return (b.score || 0) - (a.score || 0);
}

/**
 * Lower-case names that arrived since the system's previous scan; empty when
 * the server did not compare this scan with one.
 * @param {any} card
 * @returns {Set<string>}
 */
function arrivedSet(card) {
  if (!card || !card.compared) return new Set();
  return new Set((card.arrived || []).map((/** @type {string} */ n) => String(n).toLowerCase()));
}

/** Names shown on the "Left local" line before "+N". */
const LEFT_SHOWN = 8;

/**
 * The faded "Left local" line: capsuleers in the previous scan who are not
 * in this one, linked to zKillboard by ID when known.
 * @param {any} card
 * @returns {string}
 */
function renderLeft(card) {
  const left = card && card.compared ? card.left || [] : [];
  if (!left.length) return "";
  const names = left.slice(0, LEFT_SHOWN).map((/** @type {any} */ d) => {
    const id = Number(d.character_id) || 0;
    return id > 0
      ? '<a href="' + ZKILL_PREFIX + "character/" + id + '/" target="_blank" rel="noopener">' + escapeHtml(d.name) + "</a>"
      : "<span>" + escapeHtml(d.name) + "</span>";
  });
  const more = left.length - LEFT_SHOWN;
  const all = left.map((/** @type {any} */ d) => String(d.name)).join(", ");
  return '<p class="left-local" title="' + escapeHtml("Left since the previous scan: " + all) + '"><b>Left local</b> ' +
    names.join(", ") + (more > 0 ? ' <span class="more">+' + thousands(more) + "</span>" : "") + "</p>";
}

/** @param {any} level */
function levelKey(level) {
  return Object.prototype.hasOwnProperty.call(LEVEL_LABEL, level) ? level : "unknown";
}

/** @param {any} level */
function verdictKey(level) {
  return Object.prototype.hasOwnProperty.call(VERDICT_LABEL, level) ? level : "unknown";
}

/** @param {number} n @param {string} word */
function plural(n, word) {
  return thousands(n) + " " + word + (n === 1 ? "" : "s");
}

/**
 * Attributes that give an element a rich tooltip.
 * @param {string} tipHtml already-escaped tooltip HTML
 */
function tipAttr(tipHtml) {
  return ' data-tip="' + escapeHtml(tipHtml) + '" tabindex="0"';
}

/**
 * A zKillboard link in a new tab, or plain escaped text when url is not zKillboard.
 * @param {string} text
 * @param {any} url
 * @param {string} [attrs] extra attributes, already escaped
 */
function extLink(text, url, attrs) {
  if (typeof url === "string" && url.startsWith(ZKILL_PREFIX)) {
    return '<a href="' + escapeHtml(url) + '" target="_blank" rel="noopener"' + (attrs || "") + ">" + escapeHtml(text) + "</a>";
  }
  return escapeHtml(text);
}

/**
 * Security text and its color class; null when the space is not known.
 * @param {any} card
 * @returns {{text: string, cls: string} | null}
 */
function securityOf(card) {
  if (!card || !card.space || card.space === "unknown") return null;
  const sec = Number(card.security) || 0;
  const text = sec.toFixed(1);
  if (card.space === "wormhole") return { text, cls: "sec-wh" };
  if (sec >= 0.65) return { text, cls: "sec-hi" };
  if (sec >= 0.45) return { text, cls: "sec-mid" };
  if (sec >= 0.05) return { text, cls: "sec-low" };
  return { text, cls: "sec-null" };
}

/** @param {any} card */
function systemName(card) {
  return card.system_id && card.system_name ? card.system_name : "Unknown system";
}

/**
 * How many capsuleers are in local: the scan's distinct names while it is
 * still being scored or after it stopped (not all have rows), else the rows.
 * @param {any} card
 * @returns {number}
 */
function inLocal(card) {
  const rows = (card.rows || []).length;
  return card.scanning || card.failed ? Math.max(rows, Number(card.total) || 0) : rows;
}

/**
 * Rows per level.
 * @param {any[]} rows
 */
function levelCounts(rows) {
  /** @type {Record<string, number>} */
  const c = { high: 0, caution: 0, unknown: 0, low: 0 };
  for (const r of rows) c[levelKey(r.level)]++;
  return c;
}

/** @param {number} n */
function thousands(n) {
  return (Number(n) || 0).toLocaleString("en-US");
}

/**
 * What a scan in progress is doing: looking up names (scan_progress) or
 * scoring capsuleers (the card's scored / total).
 * @param {{stage: string, done: number, total: number}} p
 * @returns {string}
 */
function progressText(p) {
  if (p && p.stage === "names") return "Looking up names " + thousands(p.done) + " / " + thousands(p.total);
  return "Scoring " + thousands(p ? p.done : 0) + " / " + thousands(p ? p.total : 0);
}

/**
 * Why a scan stopped, in place of its progress bar; with dot, a mark that
 * stays when a collapsed tile column hides the words.
 * @param {any} reason
 * @param {string} cls wrapper class
 * @param {boolean} [dot]
 */
function stoppedLine(reason, cls, dot) {
  return '<span class="' + cls + '">' + (dot ? '<span class="stop-dot" title="Scan stopped" aria-hidden="true"></span>' : "") +
    '<span class="stop-l">Scan stopped: ' + escapeHtml(reason) + "</span></span>";
}

/**
 * A slim progress bar with its text, filled by done/total; a busy (striped)
 * bar while the total is not known. Spans only, so it fits in a tile.
 * @param {{stage: string, done: number, total: number}} p
 * @param {string} cls wrapper class
 */
function progressBar(p, cls) {
  const text = progressText(p);
  const sized = p.total > 0;
  const pct = sized ? Math.max(0, Math.min(100, Math.round((p.done / p.total) * 100))) : 100;
  return '<span class="' + cls + '"><span class="' + (sized ? "prog" : "prog prog-busy") + '" aria-hidden="true"><i style="width:' + pct + '%"></i></span>' +
    '<span class="prog-l">' + escapeHtml(text) + "</span></span>";
}

/**
 * The thin high/caution/unknown/low proportion bar.
 * @param {Record<string, number>} counts
 * @param {string} cls
 * @param {string} [tag] element name, default div (span inside a button)
 */
function mixBar(counts, cls, tag) {
  const el = tag || "div";
  return "<" + el + ' class="' + cls + '" aria-hidden="true">' +
    MIX_ORDER.map((k) => (counts[k] ? '<i class="m-' + k + '" style="flex:' + counts[k] + '"></i>' : "")).join("") + "</" + el + ">";
}

/**
 * @param {string} iso
 * @param {number} [now]
 */
function ageTime(iso, now) {
  return '<time class="age" data-age="' + escapeHtml(iso) + '" datetime="' + escapeHtml(iso) + '">' + escapeHtml(formatAge(iso, now)) + "</time>";
}

/** Danger alerts shown at once; the rest are counted. */
const MAX_DANGER_ALERTS = 3;

/** @param {any} card */
function drivingRows(card) {
  const ids = new Set(verdictOf(card).driving || []);
  return (card.rows || []).filter((r) => ids.has(r.character_id));
}

/**
 * One live-system tile; with opts.progress (a scan of it is being scored) it
 * carries a progress bar, and a scan that stopped says so in its place.
 * @param {any} card
 * With opts.removable (the board's owner) a × beside the tile removes the
 * system; it is a sibling of the tile's button, never inside it.
 * @param {{selected: boolean, meId?: string, now?: number, progress?: any, alerting?: boolean, removable?: boolean}} opts
 * @returns {string}
 */
function renderTile(card, opts) {
  const v = verdictOf(card);
  const level = verdictKey(v.level);
  const rows = card.rows || [];
  const counts = levelCounts(rows);
  const sec = securityOf(card);
  const drivers = drivingRows(card);
  let drv;
  if (drivers.length) drv = "<span>Driving </span>" + drivers.map((r) => escapeHtml(r.name)).join(", ");
  else if (card.scanning) drv = "<span>" + plural(Number(card.scored) || 0, "capsuleer") + " so far</span>";
  // A stopped scan left names unscored: never "all low threat".
  else if (card.failed) drv = "<span>" + plural(Number(card.scored) || 0, "capsuleer") + " scored</span>";
  else if (counts.unknown) drv = "<span>" + plural(rows.length, "capsuleer") + ", " + counts.unknown + " unknown</span>";
  else drv = "<span>" + plural(rows.length, "capsuleer") + ", all low threat</span>";
  const by = scannedBy(card.scan, opts.meId);
  const created = card.scan && card.scan.created_at;
  const who = [by ? "by <b>" + escapeHtml(by) + "</b>" : "", created ? ageTime(created, opts.now) : ""].filter(Boolean).join(" · ");
  const nIn = card.compared ? (card.arrived || []).length : 0;
  const nOut = card.compared ? (card.left || []).length : 0;
  const churn = nIn || nOut
    ? '<span class="churn" title="Since the previous scan: ' + nIn + " arrived, " + nOut + ' left">' +
      (nIn ? '<b class="in">+' + thousands(nIn) + "</b>" : "") + (nIn && nOut ? " " : "") +
      (nOut ? '<b class="out">−' + thousands(nOut) + "</b>" : "") + "</span>"
    : "";
  return '<li><button type="button" class="tile v-' + level + (opts.alerting ? " alerting" : "") + '" data-system="' + escapeHtml(card.system_id) + '" aria-current="' + (opts.selected ? "true" : "false") + '">' +
    '<span class="t-top"><span class="t-sys">' + escapeHtml(systemName(card)) + "</span>" +
    (sec ? '<span class="sec ' + sec.cls + '">' + sec.text + '</span><span class="t-space">' + escapeHtml(card.space) + "</span>" : "") +
    '<span class="badge">' + VERDICT_LABEL[level] + "</span></span>" +
    '<span class="t-head">' + escapeHtml(v.headline) + "</span>" +
    '<span class="t-drv">' + drv + "</span>" +
    mixBar(counts, "mix", "span") +
    (opts.progress ? progressBar(opts.progress, "t-prog") : card.failed ? stoppedLine(card.failed, "t-prog", true) : "") +
    '<span class="t-meta"><span>' + who + "</span><span>" + churn + plural(inLocal(card), "capsuleer") + "</span></span>" +
    "</button>" +
    (opts.removable
      ? '<button type="button" class="tile-remove" data-remove="' + escapeHtml(card.system_id) + '" aria-label="Remove ' + escapeHtml(systemName(card)) + '" title="Remove from the board">×</button>'
      : "") +
    "</li>";
}

/**
 * The question asked before the owner removes a system.
 * @param {string} name the system's name
 * @param {boolean} shared the board is a shared channel
 * @returns {string}
 */
function removeConfirmText(name, shared) {
  return shared ? "Remove " + name + " from the board for everyone?" : "Remove " + name + " from your board?";
}

/**
 * Corner alerts naming the systems that set off the danger sound, newest
 * first; a card with alert_kill alerts for that kill instead of its verdict. Clicking one opens its system; the cross dismisses it.
 * @param {any[]} cards
 * @returns {string}
 */
function renderDangerAlerts(cards) {
  const extra = cards.length - MAX_DANGER_ALERTS;
  return cards.slice(0, MAX_DANGER_ALERTS).map((card) => {
    const sec = securityOf(card);
    const id = escapeHtml(card.system_id);
    const name = escapeHtml(systemName(card));
    const kill = card.alert_kill;
    const names = kill ? "by " + escapeHtml(killersText(kill)) : drivingRows(card).map((r) => escapeHtml(r.name)).join(", ");
    return '<div class="danger-alert"><button type="button" class="da-go" data-alert="' + id + '">' +
      '<span class="da-top"><span class="da-word">' + (kill ? "Kill in" : "Danger in") + "</span> <b>" + name + "</b>" +
      (sec ? ' <span class="sec ' + sec.cls + '">' + sec.text + "</span>" : "") + "</span>" +
      '<span class="da-head">' + escapeHtml(kill ? (kill.ship_name || "A ship") + " destroyed" : verdictOf(card).headline) + "</span>" +
      (names ? '<span class="da-names">' + names + "</span>" : "") +
      '</button><button type="button" class="da-x" data-dismiss="' + id + '" aria-label="Dismiss the alert for ' + name + '">×</button></div>';
  }).join("") + (extra > 0 ? '<p class="da-more">+' + extra + " more in danger</p>" : "");
}

/**
 * The corner's scan status: the scan being scored (or just finished, with
 * p null) and how many others are running.
 * @param {string} name system name, "" when the page does not know it
 * @param {{stage: string, done: number, total: number} | null} p
 * @param {number} others
 * @returns {string}
 */
function renderScanNow(name, p, others) {
  const bar = p ? progressBar(p, "sn-prog")
    : '<span class="sn-prog"><span class="prog" aria-hidden="true"><i style="width:100%"></i></span><span class="prog-l">Done</span></span>';
  return '<div class="scan-now"><b>' + (p ? "Scanning" : "Scanned") + (name ? " " + escapeHtml(name) : "") + (p ? "…" : "") + "</b>" +
    (others > 0 ? '<span class="sn-more">+' + others + " more</span>" : "") + bar + "</div>";
}

/**
 * A stand-in tile for a system being scanned that has no card yet.
 * @param {number} systemId
 * @param {{stage: string, done: number, total: number, names?: number}} p
 * @param {string} name the system's name when the page knows it
 * @returns {string}
 */
function renderScanningTile(systemId, p, name) {
  const n = Number(p.names != null ? p.names : p.total) || 0;
  return '<li><div class="tile tile-scan v-unknown" data-system="' + escapeHtml(systemId) + '" role="status">' +
    '<span class="t-top"><span class="t-sys">' + escapeHtml(name || "Scanning…") + "</span>" +
    '<span class="badge">SCANNING</span></span>' +
    '<span class="t-head">Scanning ' + thousands(n) + " " + (n === 1 ? "capsuleer" : "capsuleers") + "…</span>" +
    progressBar(p, "t-prog") +
    "</div></li>";
}

/** @returns {string} */
function renderSystemsEmpty() {
  return '<li class="tiles-empty">No live systems yet. Paste local or scan from the desktop app.</li>';
}

/** @returns {string} */
function renderEmptyDetail() {
  return '<div class="d-empty"><p>No system selected.</p><p>Paste local or scan from the desktop app; the worst live system opens here.</p></div>';
}

/**
 * Threat badge tooltip: level, score, what the level means, the reasons.
 * @param {any} row
 * @returns {string}
 */
function levelTip(row) {
  const level = levelKey(row.level);
  const reasons = row.reasons || [];
  const score = level !== "unknown" && typeof row.score === "number"
    ? '<span class="ft-score">threat score <b>' + escapeHtml(row.score) + "</b>/100</span>" : "";
  return '<div class="ft-h"><span class="lvl lvl-' + level + '">' + LEVEL_LABEL[level] + "</span>" + score + "</div>" +
    "<p>" + LEVEL_INFO[level] + "</p>" +
    (reasons.length ? "<ul>" + reasons.map((/** @type {any} */ x) => "<li>" + escapeHtml(x) + "</li>").join("") + "</ul>" : "");
}

/**
 * hunter / ganker tag tooltip: their count against the user's setting.
 * @param {"hunter"|"ganker"} kind
 * @param {any} row
 * @param {any} settings
 * @returns {string}
 */
function tagTip(kind, row, settings) {
  const s = settings || {};
  const name = "<b>" + escapeHtml(row.name) + "</b>";
  /** " in your 90d window (you flag at 3)", or nothing while the settings are not loaded. @param {any} limit */
  const clause = (limit) => (s.window && limit != null
    ? " in your " + escapeHtml(s.window) + " window (you flag at <b>" + escapeHtml(limit) + "</b>)"
    : "");
  if (kind === "hunter") {
    const n = Number(row.hunting_kills) || 0;
    const pods = Number(row.pod_kills) || 0;
    const incl = pods > 0 ? " (incl. " + plural(pods, "pod") + ")" : "";
    return '<div class="ft-h"><span class="tag tag-hunter">hunter</span></div>' +
      "<p>" + name + " has " + plural(n, "hunting kill") + incl + clause(s.high_threat_kills) + ".</p>" +
      '<p class="ft-dim">Hunting kill: a PvE ship killed by a solo or small gang, a non-fleet kill in a covert ops, bomber, recon, T3 cruiser or dictor, or a pod killed outside highsec on its own (not right after its ship). Hunters show HIGH in lowsec, nullsec and wormholes.</p>';
  }
  const g = Number(row.ganks) || 0;
  const hulls = Number(row.gank_hull_kills) || 0;
  // The server flags a ganker on either count; name the hull kills whenever
  // there are any, so the tooltip shows which one did it.
  const hullClause = hulls
    ? " and <b>" + hulls + "</b> " + (hulls === 1 ? "kill" : "kills") + " in attack battlecruisers (" + GANK_HULL_KILLS_FOR_GANKER + " flag a ganker)"
    : "";
  return '<div class="ft-h"><span class="tag tag-ganker">ganker</span></div>' +
    "<p>" + name + " has " + plural(g, "highsec gank") + clause(s.high_threat_ganks) + hullClause + ".</p>" +
    '<p class="ft-dim">Gank: a kill zKillboard tags as ganked, or kills in a Catalyst, Talos, Tornado or other attack battlecruiser. Gankers show HIGH in highsec.</p>';
}

/**
 * The "ganker corp" / "ganker alliance" tag: other capsuleers in this one's
 * corporation or alliance took part in highsec ganks in the window. Empty
 * when neither has any, and for blue capsuleers.
 * @param {any} row
 * @param {any} settings
 * @returns {string}
 */
function gankOrgTag(row, settings) {
  const corp = Number(row.corp_gankers) || 0;
  const ally = Number(row.alliance_gankers) || 0;
  if ((!corp && !ally) || isBlueRow(row)) return "";
  const s = settings || {};
  const within = s.window ? " in your " + escapeHtml(s.window) + " window" : " in your window";
  /** @param {number} n @param {string} kind @param {string} name */
  const line = (n, kind, name) => "<p>" + (name ? "<b>" + escapeHtml(name) + "</b>" : "Their " + kind) + " had <b>" +
    plural(n, "other ganker") + "</b>" + within + ".</p>";
  const label = corp ? "ganker corp" : "ganker alliance";
  const tip = '<div class="ft-h"><span class="tag tag-gank-org">' + label + "</span></div>" +
    (corp ? line(corp, "corporation", row.corp_name) : "") +
    (ally ? line(ally, "alliance", row.alliance_name) : "") +
    '<p class="ft-dim">Capsuleers who were in it when they took part in a kill zKillboard tags as ganked. ' +
    escapeHtml(row.name) + " is not counted. This is a hint only: it does not change the threat level.</p>";
  return '<span class="tag tag-gank-org"' + tipAttr(tip) + ">" + label + "</span>";
}

/**
 * The "CONCORD ×N" tag: ships this capsuleer lost to CONCORD in the window,
 * the price of a gank whether or not it worked. Empty without any, and for
 * blue capsuleers.
 * @param {any} row
 * @param {any} settings
 * @returns {string}
 */
function concordTag(row, settings) {
  const n = Number(row.concord_losses) || 0;
  if (!n || isBlueRow(row)) return "";
  const noKill = Number(row.concord_no_kill) || 0;
  const s = settings || {};
  const within = s.window ? " in your " + escapeHtml(s.window) + " window" : " in your window";
  const label = "CONCORD &times;" + thousands(n);
  const tip = '<div class="ft-h"><span class="tag tag-concord">' + label + "</span></div>" +
    "<p><b>" + escapeHtml(row.name) + "</b> lost <b>" + plural(n, "ship") + "</b> to CONCORD" + within + ".</p>" +
    (noKill ? "<p><b>" + thousands(noKill) + "</b> had no kill of theirs in the 10 minutes before: usually a gank that failed.</p>" : "") +
    '<p class="ft-dim">CONCORD destroys whoever attacks illegally in highsec. Click the threat badge to see each loss. This is a hint only: it does not change the threat level.</p>';
  return '<span class="tag tag-concord"' + tipAttr(tip) + ">" + label + "</span>";
}

/** Killers the kill line names before "+N". */
const KILLERS_SHOWN = 3;

/**
 * Whether the row's capsuleer is one of the kill's attackers.
 * @param {any} kill
 * @param {any} row
 * @returns {boolean}
 */
function tookPart(kill, row) {
  const id = Number(row.character_id) || 0;
  return id !== 0 && (kill.killers || []).some((/** @type {any} */ p) => p.character_id === id);
}

/**
 * The card's newest kill this capsuleer took part in, or null.
 * @param {any} card
 * @param {any} row
 */
function killHereBy(card, row) {
  return ((card && card.kills_here) || []).find((/** @type {any} */ k) => tookPart(k, row)) || null;
}

/**
 * The "killed here" tag of a capsuleer who killed someone in this system.
 * @param {any} kill from killHereBy
 * @param {any} row
 * @param {string} sysName
 * @param {number} [now]
 */
function killedHereTag(kill, row, sysName, now) {
  if (!kill) return "";
  const tip = '<div class="ft-h"><span class="tag tag-killed">killed here</span></div>' +
    "<p><b>" + escapeHtml(row.name) + "</b> took part in killing a " + escapeHtml(kill.ship_name || "ship") +
    (kill.victim_name ? " flown by " + escapeHtml(kill.victim_name) : "") + " in " + escapeHtml(sysName) + " " + escapeHtml(formatAge(kill.time, now)) + ".</p>";
  return '<span class="tag tag-killed"' + tipAttr(tip) + ">killed here</span>";
}

/**
 * Who killed, as plain text: the first KILLERS_SHOWN names, then "+N".
 * @param {any} kill
 */
function killersText(kill) {
  const named = (kill.killers || []).map((/** @type {any} */ p) => p.name).filter(Boolean).slice(0, KILLERS_SHOWN);
  const total = Number(kill.killer_count) || (kill.killers || []).length;
  if (!named.length) return plural(total, "capsuleer");
  return named.join(", ") + (total > named.length ? " +" + thousands(total - named.length) : "");
}

/**
 * The kills in this system since shortly before the scan, newest first, each
 * linked to zKillboard; "" when there are none.
 * @param {any} card
 * @param {number} now
 */
function renderKillsHere(card, now) {
  const kills = card.kills_here || [];
  if (!kills.length) return "";
  return '<div class="note note-kill">' + WARN_ICON + "<ul>" + kills.map((/** @type {any} */ k) => {
    const victim = (k.ship_name || "Ship") + (k.victim_name ? " (" + k.victim_name + ")" : "");
    return "<li><b>Killed here " + ageTime(k.time, now) + ":</b> " + extLink(victim, k.zkill_url) + " by " + escapeHtml(killersText(k)) + "</li>";
  }).join("") + "</ul></div>";
}

/** Days of kills the area tags look at (threat.areaWindow), unless the window is shorter. */
const AREA_DAYS = 30;
/** How much more a kill in the scanned kind of space weighs (threat.multHomeSpace). */
const HOME_SPACE_MULT = 1.5;

/** Area tag label and color class per kind of space (threat.Space). */
const AREA = {
  highsec: { label: "highsec", cls: "hi" },
  lowsec: { label: "lowsec", cls: "low" },
  nullsec: { label: "nullsec", cls: "null" },
  wormhole: { label: "J-space", cls: "wh" },
};

/**
 * The area tags: the kinds of space this capsuleer does most of their
 * killing in (row.areas, picked by the server). The one matching the
 * scanned system's space is filled in.
 * @param {any} row
 * @param {any} settings
 * @param {{systemName?: string, space?: string}} [extra]
 * @returns {string}
 */
function areaTags(row, settings, extra) {
  const areas = (Array.isArray(row.areas) ? row.areas : []).filter((/** @type {string} */ a) => Object.prototype.hasOwnProperty.call(AREA, a));
  if (!areas.length) return "";
  const s = settings || {};
  // Only "Nd" windows can be shorter than AREA_DAYS ("1y" is not).
  const m = /^(\d+)d$/.exec(String(s.window || ""));
  const span = m && Number(m[1]) < AREA_DAYS ? " in your " + escapeHtml(s.window) + " window" : " in the last " + AREA_DAYS + " days";
  const counts = row.space_kills || {};
  const spread = Object.keys(AREA)
    .filter((k) => Number(counts[k]) > 0)
    .sort((a, b) => Number(counts[b]) - Number(counts[a]))
    .map((k) => thousands(Number(counts[k])) + " " + AREA[/** @type {keyof typeof AREA} */ (k)].label)
    .join(" · ");
  const here = extra && extra.space;
  return areas.map((/** @type {keyof typeof AREA} */ a) => {
    const { label, cls } = AREA[a];
    const isHere = a === here;
    const tip = '<div class="ft-h"><span class="tag tag-area tag-area-' + cls + (isHere ? " tag-area-here" : "") + '">' + label + "</span></div>" +
      "<p><b>" + escapeHtml(row.name) + "</b> does much of their killing in " + label + span + ".</p>" +
      (spread ? "<p>Kills by space: " + spread + ".</p>" : "") +
      (isHere ? "<p>That is the kind of space " + escapeHtml((extra && extra.systemName) || "this system") + " is in: their kills there count " + HOME_SPACE_MULT + "× toward the threat score.</p>" : "") +
      '<p class="ft-dim">Tagged at 3 or more kills there that are a quarter or more of their kills' + span + '. Fleet kills (50+ attackers) are left out. Kills in the kind of space you scan weigh more in the score; the tag never changes the threat level.</p>';
    return '<span class="tag tag-area tag-area-' + cls + (isHere ? " tag-area-here" : "") + '"' + tipAttr(tip) + ">" + label + "</span>";
  }).join("");
}

/**
 * "▲ Raised" tooltip: what level the capsuleer rose from on this scan.
 * @param {any} row
 * @param {string} from the level they rose from
 * @param {string} sysName
 * @param {number} [now]
 * @returns {string}
 */
function raisedTip(row, from, sysName, now) {
  const before = LEVEL_LABEL[levelKey(from)];
  const newest = row.last_kill ? "Newest kill " + escapeHtml(formatAge(row.last_kill, now)) + ". " : "No kills in your window. ";
  return '<div class="ft-h"><span class="raised-tag">&#9650; Raised</span></div>' +
    "<p>" + escapeHtml(row.name) + " went from <b>" + before + "</b> to <b>" + LEVEL_LABEL[levelKey(row.level)] + "</b> on this scan of " + escapeHtml(sysName) + ".</p>" +
    '<p class="ft-dim">' + newest + "The highlight fades after a few seconds; the tag stays until the next scan.</p>";
}

/**
 * One capsuleer table row, on one line.
 * @param {any} row
 * @param {string | undefined} raisedFrom the level they rose from on this scan
 * @param {any} settings
 * @param {{systemName?: string, space?: string, now?: number, arrived?: Set<string>, card?: any}} [extra]
 * @returns {string}
 */
function renderRow(row, raisedFrom, settings, extra) {
  const now = extra && extra.now;
  const level = levelKey(row.level);
  const unknown = level === "unknown" || row.resolved === false;

  let name = extLink(row.name, row.zkill_url, ' class="p-name" title="Open ' + escapeHtml(row.name) + ' on zKillboard"');
  if (!name.startsWith("<a ")) name = '<span class="p-name">' + name + "</span>";
  let tags = "";
  if (row.hunter) tags += '<span class="tag tag-hunter"' + tipAttr(tagTip("hunter", row, settings)) + ">hunter</span>";
  if (row.ganker) tags += '<span class="tag tag-ganker"' + tipAttr(tagTip("ganker", row, settings)) + ">ganker</span>";
  tags += killedHereTag(extra && extra.card ? killHereBy(extra.card, row) : null, row, (extra && extra.systemName) || "this system", now);
  tags += concordTag(row, settings);
  tags += gankOrgTag(row, settings);
  tags += areaTags(row, settings, extra);
  if (isWatchedRow(row)) tags += '<span class="tag tag-watch"' + tipAttr(escapeHtml(markText(row.standing))) + ">watch</span>";
  if (extra && extra.arrived && extra.arrived.has(String(row.name).toLowerCase())) {
    tags += '<span class="tag tag-new" title="Not in the previous scan of this system">new</span>';
  }
  if (raisedFrom) tags += '<span class="raised-tag"' + tipAttr(raisedTip(row, raisedFrom, (extra && extra.systemName) || "this system", now)) + ">&#9650; Raised</span>";

  const orgText = [row.corp_name, row.alliance_name].filter(Boolean).join(" · ");
  const org = orgText
    ? '<div class="org" title="' + escapeHtml(orgText) + '">' +
      [row.corp_name ? extLink(row.corp_name, row.corp_zkill_url) : "", row.alliance_name ? extLink(row.alliance_name, row.alliance_zkill_url) : ""].filter(Boolean).join(" ") +
      "</div>"
    : '<div class="org">—</div>';

  // data-unit: what the number counts, shown on the phone's cards.
  /** @param {any} n @param {string} unit "kill" or "gank" */
  const num = (n, unit) => '<td class="num' + (!unknown && Number(n) ? "" : " zero") + " c-" + unit + 's" data-unit="' + unit + (Number(n) === 1 ? "" : "s") + '">' +
    (unknown ? "–" : escapeHtml(Number(n) || 0)) + "</td>";

  let last;
  if (unknown) last = '<span class="last-none">no data</span>';
  else if (!row.last_kill) last = '<span class="last-none">none in window</span>';
  else {
    const t = new Date(row.last_kill).getTime();
    const hot = (now == null ? Date.now() : now) - t < RECENT_KILL_MS;
    last = '<span class="' + (hot ? "last-hot" : "") + '">' + ageTime(row.last_kill, now) + "</span>";
  }

  const menu = !unknown && Number(row.character_id) > 0
    ? '<button type="button" class="row-menu" data-standing-menu="' + escapeHtml(row.character_id) + '" aria-haspopup="dialog" title="Mark blue or watch">&#8943;</button>'
    : "";
  return '<tr class="row-' + level + (isBlueRow(row) ? " row-blue" : "") + (raisedFrom ? " raised" : "") + '" data-row="' + escapeHtml(row.character_id || row.name) + '">' +
    '<td class="c-name">' + name + tags + menu + "</td>" +
    '<td class="c-org">' + org + "</td>" +
    num(row.kills, "kill") + num(row.ganks, "gank") +
    '<td class="c-last">' + last + "</td>" +
    '<td class="c-lvl">' + levelBadge(row, level, unknown) + "</td></tr>";
}

/**
 * The threat badge with its tooltip. A scored capsuleer's badge is a button
 * that opens the kill breakdown (breakdown.js); names with no data keep a
 * plain badge.
 * @param {any} row
 * @param {string} level a key of LEVEL_LABEL
 * @param {boolean} unknown
 */
function levelBadge(row, level, unknown) {
  const id = Number(row.character_id) || 0;
  if (isBlueRow(row) && id > 0) {
    return '<button type="button" class="lvl lvl-blue" data-breakdown="' + id + '" aria-haspopup="dialog"' + tipAttr(escapeHtml(markText(row.standing))) + ">BLUE</button>";
  }
  if (unknown || id <= 0) return '<span class="lvl lvl-' + level + '"' + tipAttr(levelTip(row)) + ">" + LEVEL_LABEL[level] + "</span>";
  return '<button type="button" class="lvl lvl-' + level + '" data-breakdown="' + id + '" aria-haspopup="dialog"' + tipAttr(levelTip(row)) + ">" +
    LEVEL_LABEL[level] + "</button>";
}

/**
 * One count cell of the strip.
 * @param {number} n
 * @param {string} level
 * @param {string} label
 */
function stat(n, level, label) {
  return '<div class="stat s-' + level + '"><span class="n">' + thousands(n) + '</span><span class="l">' + label + "</span></div>";
}

/**
 * A verdict reason, with the leading "Name:" bold when it names a driving capsuleer.
 * @param {string} reason
 * @param {Set<string>} names
 */
function reasonItem(reason, names) {
  const text = String(reason);
  const i = text.indexOf(": ");
  if (i > 0 && names.has(text.slice(0, i))) {
    return "<li><b>" + escapeHtml(text.slice(0, i)) + ":</b> " + escapeHtml(text.slice(i + 2)) + "</li>";
  }
  return "<li>" + escapeHtml(text) + "</li>";
}

/** The arrow that folds the verdict banner to one line and back. @param {boolean} slim */
function bannerToggle(slim) {
  const label = slim ? "Show the full verdict" : "Slim down the verdict";
  return '<button type="button" class="b-toggle" id="banner-toggle" aria-expanded="' + !slim + '" aria-label="' + label + '" title="' + label + '">' +
    '<svg width="14" height="14" viewBox="0 0 10 10" aria-hidden="true"><path d="M2 3.5 5 6.5 8 3.5" fill="none" stroke="currentColor" stroke-width="1.4"/></svg></button>';
}

/**
 * The verdict and the counts on one line, so more of the table fits. A name
 * opens the kill breakdown (a zKillboard link would leave the kiosk).
 * @param {any} v the verdict
 * @param {string} level a key of VERDICT_LABEL
 * @param {any[]} drivers rows driving the verdict
 * @param {Record<string, number>} counts
 */
function slimBanner(v, level, drivers, counts) {
  // The level stands right beside it: "Danger: gankers in local" drops its prefix.
  const head = String(v.headline || "").replace(/^(danger|caution|unknown):\s*/i, "");
  const order = v.driving || [];
  const names = drivers.slice().sort((a, b) => order.indexOf(a.character_id) - order.indexOf(b.character_id)).map((r) => {
    const id = Number(r.character_id) || 0;
    return '<button type="button" class="drv" id="drv-' + id + '" data-breakdown="' + id + '" aria-haspopup="dialog">' + escapeHtml(r.name) + "</button>";
  }).join("");
  const tally = ["high", "caution", "unknown", "low"].filter((k) => counts[k])
    .map((k) => '<span class="s-' + k + '"><b>' + thousands(counts[k]) + "</b> " + k + "</span>").join("");
  return '<section class="banner slim v-' + level + '" aria-label="Verdict">' +
    '<div class="b-level">' + VERDICT_LABEL[level] + "</div>" +
    '<div class="b-headline">' + escapeHtml(head.charAt(0).toUpperCase() + head.slice(1)) + "</div>" +
    '<div class="b-drv" id="drivers">' + (names || (level === "unknown" ? "Unknown is not the same as safe." : "")) + "</div>" +
    '<div class="b-tally">' + tally + "</div>" + bannerToggle(true) + "</section>";
}

/**
 * The detail area for one system: a progress line while a scan of it is
 * scored (opts.progress) or why it stopped, header, verdict banner, count
 * strip, notes, and the capsuleer table, ending with how many names are
 * still to score while the scan runs. With opts.slim the banner and the
 * count strip are one line (slimBanner).
 * @param {any} card
 * @param {{meId?: string, now?: number, showLow: boolean, slim?: boolean, raised: Map<number,string>, settings: any, progress?: any}} opts
 * @returns {string}
 */
function renderDetail(card, opts) {
  const now = opts.now == null ? Date.now() : opts.now;
  const settings = opts.settings || {};
  const raised = opts.raised || new Map();
  const v = verdictOf(card);
  const level = verdictKey(v.level);
  const arrived = arrivedSet(card);
  // Within a level, whoever just killed here comes first.
  const killed = new Set((card.rows || []).filter((/** @type {any} */ r) => killHereBy(card, r)));
  const rows = (card.rows || []).slice().sort((a, b) =>
    (a.level === b.level && isBlueRow(a) === isBlueRow(b) ? Number(killed.has(b)) - Number(killed.has(a)) : 0) || compareRows(a, b, arrived));
  const counts = levelCounts(rows);
  const total = rows.length;
  // Whoever just killed here shows whatever their level.
  const visible = opts.showLow ? rows : rows.filter((r) => levelKey(r.level) !== "low" || killed.has(r));
  const hidden = total - visible.length;
  const sysName = systemName(card);
  const sec = securityOf(card);
  const scan = card.scan || {};
  const by = scannedBy(card.scan, opts.meId);

  // header
  const url = card.system_id && card.system_name ? zkillSystemURL(card.system_id) : "";
  const title = url
    ? '<a class="sys-link" href="' + escapeHtml(url) + '" target="_blank" rel="noopener" title="Open ' + escapeHtml(sysName) + ' on zKillboard (new tab)">' + escapeHtml(sysName) + EXT_ICON + "</a>"
    : escapeHtml(sysName);
  const meta = [];
  if (sec) meta.push("<span>" + escapeHtml(card.space) + "</span>");
  if (by || scan.created_at) {
    meta.push("<span>" + [by ? "scanned by <b>" + escapeHtml(by) + "</b>" : "", scan.created_at ? ageTime(scan.created_at, now) : ""].filter(Boolean).join(" · ") + "</span>");
  }
  const local = inLocal(card);
  meta.push("<span><b>" + thousands(local) + "</b> " + (local === 1 ? "capsuleer" : "capsuleers") + "</span>");
  if (settings.window) meta.push("<span>window " + escapeHtml(settings.window) + "</span>");
  if (scan.expires_at) {
    meta.push('<span>expires in <time class="exp" data-expires="' + escapeHtml(scan.expires_at) + '">' + escapeHtml(expiresIn(scan.expires_at, now)) + "</time></span>");
  }
  let h = "";
  if (opts.progress) h = '<p class="d-prog" role="status">' + progressBar(opts.progress, "d-prog-in") + "</p>";
  else if (card.failed) h = '<p class="d-prog d-stopped" role="status">' + stoppedLine(card.failed, "d-prog-in") + "</p>";
  h += '<header class="d-head"><h1>' + title + "</h1>" +
    (sec ? '<span class="sec ' + sec.cls + '">' + sec.text + "</span>" : "") +
    '<div class="d-meta">' + meta.join('<span class="sep">|</span>') + "</div></header>";

  // verdict banner
  const drivers = drivingRows(card);
  const driverNames = new Set(drivers.map((r) => String(r.name)));
  let drv;
  if (drivers.length) {
    // Every driver is its own chip: a zKillboard link, or a span when there is no link.
    drv = "Driving: " + drivers.map((r) => {
      const link = extLink(r.name, r.zkill_url);
      return link.startsWith("<a ") ? link : '<span class="drv">' + link + "</span>";
    }).join("");
  } else if (level === "unknown") {
    drv = "Unknown is not the same as safe.";
  } else {
    drv = "Nobody in local has kills or ganks above your thresholds.";
  }
  const reasons = v.reasons || [];
  if (opts.slim) h += slimBanner(v, level, drivers, counts);
  else h += '<section class="banner v-' + level + '" aria-label="Verdict">' +
    '<div class="b-level">' + VERDICT_LABEL[level] + "</div>" +
    '<div class="b-headline">' + escapeHtml(v.headline) + "</div>" +
    '<div class="b-drv" id="drivers">' + drv + "</div>" +
    (reasons.length ? '<ul class="reasons">' + reasons.map((/** @type {string} */ r) => reasonItem(r, driverNames)).join("") + "</ul>" : "") +
    bannerToggle(false) + "</section>";

  // count strip
  if (!opts.slim) h += '<div class="strip">' +
    stat(counts.high, "high", "High") + stat(counts.caution, "caution", "Caution") +
    stat(counts.unknown, "unknown", "Unknown") + stat(counts.low, "low", "Low") +
    mixBar(counts, "mixbar") + "</div>";

  // notes
  h += renderKillsHere(card, now);
  if (v.coverage_warning) h += '<p class="note note-cov" role="alert">' + WARN_ICON + "<span>" + escapeHtml(v.coverage_warning) + "</span></p>";
  if (v.label_warning) h += '<p class="note note-labels">' + Q_ICON + "<span>" + escapeHtml(v.label_warning) + "</span></p>";
  const unresolved = card.unresolved || [];
  if (unresolved.length) {
    h += '<p class="note note-unres">' + Q_ICON + "<span><b>Not found, not safe:</b> " +
      unresolved.map((/** @type {string} */ n) => "<code>" + escapeHtml(n) + "</code>").join(" ") +
      " — names that did not resolve to a character. Check spelling or treat as hostile.</span></p>";
  }

  // table
  h += '<div class="tbl-bar"><h3>Capsuleers<span>' + thousands(local) + " in local, worst first</span></h3>" +
    '<label class="switch"><input type="checkbox" id="low-tg"' + (opts.showLow ? " checked" : "") + '><span class="tr" aria-hidden="true"></span>Show low threat (' + counts.low + ")</label></div>";
  h += '<div class="tbl-frame"><div class="tbl-wrap" id="tbl-wrap"><table><thead><tr><th>Capsuleer</th><th>Corp / Alliance</th><th class="num">Kills</th><th class="num">Ganks</th><th>Last kill</th><th>Threat</th></tr></thead><tbody>';
  // While a scan runs, or after it stopped, the to-go (not scored) line
  // stands in: nobody is called all clear before every name is scored.
  const partial = card.scanning || card.failed;
  if (!partial && !total) h += '<tr><td colspan="6" class="empty-low">Nobody in local.</td></tr>';
  else if (!partial && !visible.length) h += '<tr><td colspan="6" class="empty-low">All ' + plural(total, "capsuleer") + (total === 1 ? " is" : " are") + " low threat.</td></tr>";
  const extra = { systemName: sysName, space: card.space, now, arrived, card };
  h += visible.map((r) => renderRow(r, raised.get(r.character_id), settings, extra)).join("");
  if (hidden) {
    h += '<tr class="more-row"><td colspan="6"><button type="button" class="more-btn" id="more-low"><b>+' + hidden + " more low-threat " +
      (hidden === 1 ? "capsuleer" : "capsuleers") + "</b> — show all</button></td></tr>";
  }
  if (partial) {
    const scored = Number(card.scored) || 0;
    const toGo = Math.max(0, (Number(card.total) || 0) - scored);
    h += '<tr class="to-go"><td colspan="6">… ' + thousands(scored) + " scored, " + thousands(toGo) + (card.scanning ? " to go" : " not scored") + "</td></tr>";
  }
  h += '</tbody></table></div><button type="button" class="below" id="below" hidden tabindex="-1"></button></div>';
  h += renderLeft(card);
  return h;
}
