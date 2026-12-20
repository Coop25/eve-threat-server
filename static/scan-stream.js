// @ts-check
// Pure merges of streamed card events (card_start, card_rows, card_done,
// scan_failed) into the card object the page renders. No DOM, no mutation of
// inputs.

/** How many kills a card lists (live.maxKillsHere). */
const MAX_KILLS_HERE = 5;

/**
 * @param {any} v
 * @returns {string}
 */
function streamKey(v) {
  return String(v == null ? "" : v).toLowerCase();
}

/**
 * Opens (or re-opens) a card. A shown system keeps its rows, except those of
 * capsuleers who left or were only seen killing here after the last scan
 * (row.seen), and its verdict until the first batch replaces it.
 * @param {any} prev the card now shown for the system, or null/undefined
 * @param {any} ev card_start data
 * @returns {any}
 */
function applyStart(prev, ev) {
  const left = new Set(((ev.card && ev.card.left) || []).map((/** @type {any} */ l) => streamKey(l && typeof l === "object" ? l.name : l)));
  const kept = prev ? (prev.rows || []).filter((/** @type {any} */ r) => !r.seen && !left.has(streamKey(r.key || r.name))) : [];
  const result = prev && prev.result ? prev.result : { verdict: { level: "unknown", headline: "", driving: [], reasons: [], coverage_warning: "" }, groups: [] };
  const next = { ...(prev || {}), ...(ev.card || {}), rows: kept, result, scan: ev.scan, scanning: true, scored: 0, total: ev.card ? ev.card.total : 0 };
  delete next.failed;
  return next;
}

/**
 * Upserts a batch of rows by key. scored and total are absolute, so the same
 * batch arriving twice changes nothing.
 * @param {any} card
 * @param {any} ev card_rows data
 * @returns {any}
 */
function applyRows(card, ev) {
  const rows = (card.rows || []).slice();
  const at = new Map(rows.map((/** @type {any} */ r, /** @type {number} */ i) => [streamKey(r.key || r.name), i]));
  for (const r of ev.rows || []) {
    const k = streamKey(r.key || r.name);
    const i = at.get(k);
    if (i === undefined) {
      at.set(k, rows.length);
      rows.push(r);
    } else {
      rows[i] = r;
    }
  }
  return { ...card, rows, result: { ...(card.result || {}), verdict: ev.verdict, groups: ev.groups }, scored: ev.scored, total: ev.total };
}

/**
 * @param {any} card
 * @param {any} ev card_done data
 * @returns {any}
 */
function applyDone(card, ev) {
  return {
    ...card,
    result: { ...(card.result || {}), verdict: ev.verdict, groups: ev.groups },
    unresolved: ev.unresolved,
    watch: ev.watch,
    hash: ev.hash,
    scanning: false,
  };
}

/**
 * Keeps the rows scored so far and records why the scan stopped.
 * @param {any} card
 * @param {any} ev scan_failed data
 * @returns {any}
 */
function applyFailed(card, ev) {
  return { ...card, scanning: false, failed: ev.reason };
}

/**
 * Puts a kill in the card's system on its list, newest first; null when the
 * card already has it.
 * @param {any} card
 * @param {any} kill
 * @returns {any}
 */
function applyKillHere(card, kill) {
  const kills = card.kills_here || [];
  if (!kill || kills.some((/** @type {any} */ k) => k.killmail_id === kill.killmail_id)) return null;
  const next = [kill, ...kills].sort((a, b) => Date.parse(b.time) - Date.parse(a.time)).slice(0, MAX_KILLS_HERE);
  return { ...card, kills_here: next };
}

/**
 * Why a batch should alert, one reason per call: "raised" (ev.raised and the
 * verdict is danger), "danger" (isNew and the verdict just became danger),
 * "arrival" (a high row of a capsuleer in card.arrived not yet in seen), or
 * "" (nothing, e.g. an unchanged re-send). The caller adds the batch's high
 * arrival keys to seen.
 * @param {any} card the card before this batch
 * @param {any} ev card_rows data
 * @param {Set<string>} seen keys already alerted for this scan
 * @param {boolean} isNew first scan of this system on this page, outside the start-up settle window
 * @returns {"arrival"|"danger"|"raised"|""}
 */
function batchAlert(card, ev, seen, isNew) {
  const danger = Boolean(ev.verdict && ev.verdict.level === "danger");
  if (danger && ev.raised) return "raised";
  const wasDanger = Boolean(card && card.result && card.result.verdict && card.result.verdict.level === "danger");
  if (danger && !wasDanger && isNew) return "danger";
  const arrived = new Set(((card && card.arrived) || []).map(streamKey));
  for (const r of ev.rows || []) {
    const k = streamKey(r.key || r.name);
    if (r.level === "high" && arrived.has(k) && !seen.has(k)) return "arrival";
  }
  return "";
}
