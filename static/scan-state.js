// @ts-check
// Pure helpers for system order, selection and raised capsuleers. No DOM.

const VERDICT_RANK = { quiet: 0, unknown: 1, caution: 2, danger: 3 };
const LEVEL_RANK = { low: 0, unknown: 1, caution: 2, high: 3 };

/**
 * Worst verdict first, then newest scan, then system id. Does not mutate.
 * @param {any[]} cards
 * @returns {any[]}
 */
function sortSystems(cards) {
  /** @param {any} c */
  const verdict = (c) => VERDICT_RANK[c && c.result && c.result.verdict ? c.result.verdict.level : "unknown"] ?? 1;
  /** @param {any} c */
  const at = (c) => {
    const t = c && c.scan && c.scan.created_at ? new Date(c.scan.created_at).getTime() : NaN;
    return Number.isNaN(t) ? -Infinity : t;
  };
  return cards.slice().sort((a, b) => {
    const v = verdict(b) - verdict(a);
    if (v !== 0) return v;
    const ta = at(a);
    const tb = at(b);
    if (ta !== tb) return tb > ta ? 1 : -1;
    return (a.system_id || 0) - (b.system_id || 0);
  });
}

/**
 * Keep the current selection while it exists, else the worst system, else null.
 * @param {any[]} cards
 * @param {number|null} currentId
 * @returns {number|null}
 */
function pickSelected(cards, currentId) {
  if (currentId != null && cards.some((c) => c.system_id === currentId)) return currentId;
  const sorted = sortSystems(cards);
  return sorted.length > 0 ? sorted[0].system_id : null;
}

/**
 * Work out which capsuleers rose in level, from what was last seen of the
 * card's system. Returns character_id -> the level they rose from.
 *
 * - A capsuleer is raised when their level ranks higher than the last level
 *   remembered for them in this system, including from an earlier scan.
 * - Capsuleers never seen before in this system are never raised.
 * - Raised entries persist (keeping their original "from" level) while
 *   scan.created_at equals the remembered scanAt. A card with a different
 *   scan.created_at drops them, then compares against the remembered levels.
 * - Remembered levels keep each capsuleer's last-seen level even when a card
 *   omits their row.
 * Updates memory in place; the returned map is a copy.
 * @param {Map<number, {scanAt: string, levels: Map<number, string>, raised: Map<number, string>, rebase?: boolean}>} memory
 * @param {any} card
 * @returns {Map<number, string>}
 */
function trackRaised(memory, card) {
  const scanAt = (card.scan && card.scan.created_at) || "";
  const prev = memory.get(card.system_id);
  /** @type {Map<number, string>} */
  const raised = prev && prev.scanAt === scanAt ? new Map(prev.raised) : new Map();
  /** @type {Map<number, string>} */
  const levels = new Map(prev ? prev.levels : []);
  // After rebaseRaised the new levels become the baseline: nothing is raised.
  const rebase = Boolean(prev && prev.rebase);
  for (const r of card.rows || []) {
    const before = levels.get(r.character_id);
    if (!rebase && before !== undefined && !raised.has(r.character_id) && (LEVEL_RANK[r.level] ?? 1) > (LEVEL_RANK[before] ?? 1)) {
      raised.set(r.character_id, before);
    }
    levels.set(r.character_id, r.level);
  }
  memory.set(card.system_id, { scanAt, levels, raised });
  return new Map(raised);
}

/**
 * Marks every system's remembered levels for rebasing: the next card of each
 * sets a new baseline without raising anyone. For a change in how cards are
 * scored (blue or watch lists, settings), which moves levels without any
 * capsuleer doing something. Tags already earned stay.
 * @param {Map<number, any>} memory
 */
function rebaseRaised(memory) {
  for (const e of memory.values()) e.rebase = true;
}

/**
 * Rows whose vertical middle lies below the visible bottom edge.
 * @param {number[]} rowBottoms
 * @param {number} viewBottom
 * @returns {number}
 */
function moreBelowCount(rowBottoms, viewBottom) {
  return rowBottoms.filter((y) => y > viewBottom).length;
}

/**
 * @param {number} id
 * @returns {string}
 */
function zkillSystemURL(id) {
  return id ? "https://zkillboard.com/system/" + id + "/" : "";
}

/**
 * @param {string} expiresAt
 * @param {number} now epoch ms
 * @returns {string}
 */
function expiresIn(expiresAt, now) {
  const ms = new Date(expiresAt).getTime() - now;
  if (!(ms >= 0)) return "expired";
  const s = Math.floor(ms / 1000);
  return s >= 60 ? Math.floor(s / 60) + "m" : s + "s";
}
