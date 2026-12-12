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
 * Compare a card's rows with what was last seen for its system and return
 * character_id -> previous level for capsuleers whose level rose. Raised
 * entries persist while the scan (created_at) is unchanged. Updates memory in
 * place; rows first seen are never raised.
 * @param {Map<number, {scanAt: string, levels: Map<number, string>, raised: Map<number, string>}>} memory
 * @param {any} card
 * @returns {Map<number, string>}
 */
function trackRaised(memory, card) {
  const scanAt = (card.scan && card.scan.created_at) || "";
  const prev = memory.get(card.system_id);
  const sameScan = prev !== undefined && prev.scanAt === scanAt;
  /** @type {Map<number, string>} */
  const raised = sameScan && prev ? prev.raised : new Map();
  /** @type {Map<number, string>} */
  const levels = new Map();
  for (const r of card.rows || []) {
    levels.set(r.character_id, r.level);
    if (!sameScan || !prev) continue;
    const before = prev.levels.get(r.character_id);
    if (before === undefined || raised.has(r.character_id)) continue;
    if ((LEVEL_RANK[r.level] ?? 1) > (LEVEL_RANK[before] ?? 1)) raised.set(r.character_id, before);
  }
  memory.set(card.system_id, { scanAt, levels, raised });
  return raised;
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
