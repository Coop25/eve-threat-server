// @ts-check
// Galaxy map page logic. The functions up to the page boot are pure (no DOM)
// so scripts/map.test.cjs can load them in node.

const SETTINGS_KEY = "map-settings";
const DEFAULT_SETTINGS = { window: "1h", mode: "notable", minValue: 100000000, nearSystem: null, nearJumps: 5 };

const SEC_COLORS = {
  10: "#2c75e1", 9: "#399aeb", 8: "#4ecef8", 7: "#60dba3", 6: "#71e554",
  5: "#f3fd82", 4: "#dc6d07", 3: "#ce440f", 2: "#bb1116", 1: "#722020",
};
const SEC_COLOR_NULL = "#8d3264";

/**
 * secRound rounds a security status to one decimal as the game shows it: a
 * positive value below 0.05 still reads 0.1.
 * @param {number} sec
 */
function secRound(sec) {
  const r = Math.round(sec * 10) / 10;
  return sec > 0 && r < 0.1 ? 0.1 : r;
}

/** @param {number} sec */
function secColor(sec) {
  const r = secRound(sec);
  if (r <= 0) return SEC_COLOR_NULL;
  return SEC_COLORS[Math.min(10, Math.round(r * 10))];
}

/**
 * makeView fits every system into width x height with a 5 % margin.
 * @param {{x:number,y:number}[]} systems
 * @param {number} width
 * @param {number} height
 */
function makeView(systems, width, height) {
  let minX = Infinity, maxX = -Infinity, minY = Infinity, maxY = -Infinity;
  for (const s of systems) {
    if (s.x < minX) minX = s.x;
    if (s.x > maxX) maxX = s.x;
    if (s.y < minY) minY = s.y;
    if (s.y > maxY) maxY = s.y;
  }
  if (!systems.length) { minX = maxX = minY = maxY = 0; }
  const dx = Math.max(maxX - minX, 1e-9);
  const dy = Math.max(maxY - minY, 1e-9);
  const scale = Math.min((width * 0.9) / dx, (height * 0.9) / dy);
  const flipY = true;
  const ox = width / 2 - ((minX + maxX) / 2) * scale;
  const oy = height / 2 - (flipY ? -1 : 1) * ((minY + maxY) / 2) * scale;
  return { scale, ox, oy, flipY };
}

/**
 * @param {{scale:number,ox:number,oy:number,flipY:boolean}} view
 * @param {number} x
 * @param {number} y
 * @returns {[number, number]}
 */
function toScreen(view, x, y) {
  return [x * view.scale + view.ox, (view.flipY ? -y : y) * view.scale + view.oy];
}

/**
 * zoomAt scales the view by factor, keeping the world point under (sx, sy) fixed.
 * @param {{scale:number,ox:number,oy:number,flipY:boolean}} view
 * @param {number} sx
 * @param {number} sy
 * @param {number} factor
 */
function zoomAt(view, sx, sy, factor) {
  return {
    scale: view.scale * factor,
    ox: sx - (sx - view.ox) * factor,
    oy: sy - (sy - view.oy) * factor,
    flipY: view.flipY,
  };
}

/**
 * heatLevel is the log-scaled heat weight: kills + 2 x ganks.
 * @param {number} kills
 * @param {number} ganks
 */
function heatLevel(kills, ganks) {
  return Math.log2(1 + (kills || 0) + 2 * (ganks || 0));
}

/**
 * @param {number[][]} gates
 * @returns {Map<number, number[]>}
 */
function buildAdjacency(gates) {
  /** @type {Map<number, number[]>} */
  const adj = new Map();
  /** @param {number} a @param {number} b */
  const link = (a, b) => {
    const list = adj.get(a);
    if (list) list.push(b); else adj.set(a, [b]);
  };
  for (const [a, b] of gates) {
    link(a, b);
    link(b, a);
  }
  return adj;
}

/**
 * jumpsWithin is a BFS from `from`, returning system id -> jumps for every
 * system at most `max` jumps away (including `from` at 0).
 * @param {Map<number, number[]>} adj
 * @param {number} from
 * @param {number} max
 * @returns {Map<number, number>}
 */
function jumpsWithin(adj, from, max) {
  /** @type {Map<number, number>} */
  const dist = new Map([[from, 0]]);
  let frontier = [from];
  for (let d = 1; d <= max && frontier.length; d++) {
    /** @type {number[]} */
    const next = [];
    for (const id of frontier) {
      for (const n of adj.get(id) || []) {
        if (!dist.has(n)) {
          dist.set(n, d);
          next.push(n);
        }
      }
    }
    frontier = next;
  }
  return dist;
}

/**
 * Heat state: live kills seen by id plus per-system counts. Seeded counts
 * have no ids.
 * @returns {{kills: Map<number,{system_id:number,time:number,ganked:boolean,counted:boolean}>, counts: Map<number,{kills:number,ganks:number}>}}
 */
function newHeatState() {
  return { kills: new Map(), counts: new Map() };
}

/**
 * @param {ReturnType<typeof newHeatState>} state
 * @param {number} systemId
 */
function heatCount(state, systemId) {
  let c = state.counts.get(systemId);
  if (!c) {
    c = { kills: 0, ganks: 0 };
    state.counts.set(systemId, c);
  }
  return c;
}

/**
 * mergeKill folds a live kill into the state once per killmail id. A repeat
 * that newly carries `ganked` adds the gank only.
 * @param {ReturnType<typeof newHeatState>} state
 * @param {any} kill
 * @param {number} [now]
 * @returns {{isNew: boolean, becameGank: boolean}}
 */
function mergeKill(state, kill, now) {
  const seen = state.kills.get(kill.killmail_id);
  const ganked = !!kill.ganked;
  if (!seen) {
    const t = Date.parse(kill.time);
    state.kills.set(kill.killmail_id, { system_id: kill.system_id, time: Number.isNaN(t) ? (now == null ? Date.now() : now) : t, ganked, counted: true });
    const c = heatCount(state, kill.system_id);
    c.kills++;
    if (ganked) c.ganks++;
    return { isNew: true, becameGank: false };
  }
  if (ganked && !seen.ganked) {
    seen.ganked = true;
    if (seen.counted) heatCount(state, seen.system_id).ganks++;
    return { isNew: false, becameGank: true };
  }
  return { isNew: false, becameGank: false };
}

/**
 * ageOut removes live kills older than windowMs and their counts. Seeded
 * counts have no ids and are left to the periodic refetch.
 * @param {ReturnType<typeof newHeatState>} state
 * @param {number} now
 * @param {number} windowMs
 */
function ageOut(state, now, windowMs) {
  for (const [id, k] of state.kills) {
    if (now - k.time <= windowMs) continue;
    state.kills.delete(id);
    if (!k.counted) continue;
    const c = state.counts.get(k.system_id);
    if (!c) continue;
    c.kills--;
    if (k.ganked) c.ganks--;
    if (c.kills <= 0 && c.ganks <= 0) state.counts.delete(k.system_id);
  }
}

/**
 * seedHeat replaces the counts with /api/map/heat. Known kill ids are kept
 * (pruned after 24 h) so a zKill redelivery after a refetch is still a repeat.
 * Rule: the seeded counts already include every retained kill that happened at
 * or after resp.since (marked counted); older ones are not in the counts
 * (counted=false), so ageOut and gank upgrades must not touch the counts for them.
 * @param {ReturnType<typeof newHeatState>} state
 * @param {{since?: string, systems?: {system_id:number,kills:number,ganks:number}[]}} resp
 * @param {number} [now]
 */
function seedHeat(state, resp, now) {
  const t = now == null ? Date.now() : now;
  const since = resp.since ? Date.parse(resp.since) : NaN;
  for (const [id, k] of state.kills) {
    if (t - k.time > 24 * 3600 * 1000) state.kills.delete(id);
    else k.counted = Number.isNaN(since) || k.time >= since;
  }
  state.counts.clear();
  for (const s of resp.systems || []) {
    state.counts.set(s.system_id, { kills: s.kills, ganks: s.ganks });
  }
}

/**
 * @param {any} kill
 * @param {{mode:string,minValue:number}} settings
 * @param {Map<number, number>|null} nearJumps
 */
function isNotable(kill, settings, nearJumps) {
  if (settings.mode === "all") return true;
  if (settings.mode === "off") return false;
  return !!kill.ganked || kill.total_value >= settings.minValue || !!(nearJumps && nearJumps.has(kill.system_id));
}

/** @param {number} v */
function formatIsk(v) {
  /** @type {{size:number,suffix:string}[]} */
  const units = [{ size: 1e12, suffix: "T" }, { size: 1e9, suffix: "B" }, { size: 1e6, suffix: "M" }, { size: 1e3, suffix: "k" }];
  const abs = Math.abs(v || 0);
  /** @param {number} n */
  const round = (n) => (Math.abs(n) >= 100 ? Math.round(n) : Math.round(n * 10) / 10);
  for (let i = 0; i < units.length; i++) {
    const { size, suffix } = units[i];
    if (abs < size) continue;
    const n = round(v / size);
    // 999.9M rounds to 1000M: show it as 1B instead
    if (Math.abs(n) >= 1000 && i > 0) return round(v / units[i - 1].size) + units[i - 1].suffix;
    return n + suffix;
  }
  return String(Math.round(v || 0));
}

/**
 * @param {string} path
 * @param {string} text
 */
function zkLink(path, text) {
  return `<a href="https://zkillboard.com/${path}/" target="_blank" rel="noopener">${escapeHtml(text)}</a>`;
}

/**
 * renderKillCard returns the popup card HTML for a kill.
 * @param {any} kill
 * @param {Map<number, {id:number,name:string,security:number}>} sysById
 */
function renderKillCard(kill, sysById) {
  const v = kill.victim || {};
  const sys = sysById.get(kill.system_id);
  const ship = v.ship_name || (v.ship_type_id ? "Type " + v.ship_type_id : "Unknown ship");
  const who = v.character_name || (v.character_id ? "Capsuleer " + v.character_id : "Unknown");
  const sysName = sys ? sys.name : String(kill.system_id);
  const sec = sys ? ` <span class="kill-sec" style="color:${secColor(sys.security)}">${secRound(sys.security).toFixed(1)}</span>` : "";
  const whoHtml = v.character_id ? zkLink("character/" + v.character_id, who) : escapeHtml(who);
  const affil = [];
  if (v.corporation_id || v.corporation_name) {
    affil.push(v.corporation_id ? zkLink("corporation/" + v.corporation_id, v.corporation_name || "Corporation " + v.corporation_id) : escapeHtml(v.corporation_name));
  }
  if (v.alliance_id || v.alliance_name) {
    affil.push(v.alliance_id ? zkLink("alliance/" + v.alliance_id, v.alliance_name || "Alliance " + v.alliance_id) : escapeHtml(v.alliance_name));
  }
  const chips = (kill.labels || []).map((/** @type {string} */ l) => `<span class="chip">${escapeHtml(l)}</span>`).join("");
  const attackers = kill.attacker_count === 1 ? "1 attacker" : (kill.attacker_count || 0) + " attackers";
  return `<div class="kill-card${kill.ganked ? " kill-ganked" : ""}">` +
    `<div class="kill-ship">${zkLink("kill/" + kill.killmail_id, ship)} <span class="kill-value">${escapeHtml(formatIsk(kill.total_value))} ISK</span></div>` +
    `<div class="kill-victim">${whoHtml}</div>` +
    (affil.length ? `<div class="kill-affil">${affil.join(" / ")}</div>` : "") +
    `<div class="kill-where">${zkLink("system/" + kill.system_id, sysName)}${sec} &middot; ${escapeHtml(attackers)} &middot; ${escapeHtml(formatAge(kill.time))}</div>` +
    (chips ? `<div class="kill-chips">${chips}</div>` : "") +
    `</div>`;
}

/**
 * loadSettings reads saved settings, falling back to defaults for anything
 * missing or corrupt.
 * @param {{getItem: (k:string)=>string|null}} storage
 */
function loadSettings(storage) {
  let saved = null;
  try {
    saved = JSON.parse(storage.getItem(SETTINGS_KEY) || "null");
  } catch (_) {
    saved = null;
  }
  if (!saved || typeof saved !== "object" || Array.isArray(saved)) saved = {};
  return { ...DEFAULT_SETTINGS, ...saved };
}

/**
 * @param {{setItem: (k:string, v:string)=>void}} storage
 * @param {any} settings
 */
function saveSettings(storage, settings) {
  try {
    storage.setItem(SETTINGS_KEY, JSON.stringify(settings));
  } catch (_) {
    // storage full or blocked: settings just won't persist
  }
}
