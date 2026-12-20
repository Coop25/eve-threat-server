// @ts-check
// Galaxy map page logic. The functions up to the page boot are pure (no DOM)
// so scripts/map.test.cjs can load them in node.

const SETTINGS_KEY = "map-settings";
const DEFAULT_SETTINGS = { window: "1h", mode: "notable", minValue: 100000000, nearSystem: null, nearJumps: 5, showWormholes: true };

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
 * centerOn moves the view so world point (x, y) sits in the middle of a
 * width x height screen, keeping the zoom.
 * @param {{scale:number,ox:number,oy:number,flipY:boolean}} view
 * @param {number} x
 * @param {number} y
 * @param {number} width
 * @param {number} height
 */
function centerOn(view, x, y, width, height) {
  return {
    scale: view.scale,
    ox: width / 2 - x * view.scale,
    oy: height / 2 - (view.flipY ? -y : y) * view.scale,
    flipY: view.flipY,
  };
}

/**
 * nearestSystem is the system whose dot is closest to screen point (sx, sy),
 * or null when none is within maxPx.
 * @template {{x:number,y:number}} T
 * @param {{scale:number,ox:number,oy:number,flipY:boolean}} view
 * @param {T[]} systems
 * @param {number} sx
 * @param {number} sy
 * @param {number} maxPx
 * @returns {T|null}
 */
function nearestSystem(view, systems, sx, sy, maxPx) {
  let best = null;
  let bestD = maxPx * maxPx;
  for (const s of systems) {
    const [px, py] = toScreen(view, s.x, s.y);
    const d = (px - sx) * (px - sx) + (py - sy) * (py - sy);
    if (d <= bestD) {
      best = s;
      bestD = d;
    }
  }
  return best;
}

/**
 * regionCentroids is the mean position of each region's systems, where the
 * region name is drawn.
 * @param {{region_id:number,x:number,y:number}[]} systems
 * @returns {Map<number, {x:number,y:number}>}
 */
function regionCentroids(systems) {
  /** @type {Map<number, {x:number,y:number,n:number}>} */
  const sums = new Map();
  for (const s of systems) {
    const c = sums.get(s.region_id);
    if (c) {
      c.x += s.x;
      c.y += s.y;
      c.n++;
    } else sums.set(s.region_id, { x: s.x, y: s.y, n: 1 });
  }
  /** @type {Map<number, {x:number,y:number}>} */
  const out = new Map();
  for (const [id, c] of sums) out.set(id, { x: c.x / c.n, y: c.y / c.n });
  return out;
}

// Wormhole (J-space) systems carry a class (EVE Ref wormhole_class_id) and,
// in x, y, their 3D position seen from above (0, 0 when unknown), on another
// scale from known space. layoutWormholes places them in a block per class,
// right of known space, each region a cloud in its own shape (regionShape).
const WH_GROUP_ORDER = ["1", "2", "3", "4", "5", "6", "12", "13", "drifter"];
/** @type {Record<string, string>} */
const WH_COLORS = {
  1: "#7fb3d5", 2: "#6fc2b0", 3: "#a3c46c", 4: "#d8b45a", 5: "#e08a4c", 6: "#e0605a",
  12: "#c77dff", 13: "#9aa5b1", drifter: "#e05fa0",
};
const WH_COLOR_OTHER = "#8899aa";
const WH_CELL_DIV = 180; // known-space width / this = one wormhole grid cell

/**
 * whGroup is the block a wormhole class is drawn in: Drifter classes 14-18
 * share one.
 * @param {number} cls
 */
function whGroup(cls) {
  return cls >= 14 && cls <= 18 ? "drifter" : String(cls);
}

/** @param {number} cls */
function whLabel(cls) {
  if (cls >= 1 && cls <= 6) return "C" + cls;
  if (cls === 12) return "Thera";
  if (cls === 13) return "Shattered";
  if (cls >= 14 && cls <= 18) return "Drifter";
  return "Class " + cls;
}

/** @param {number} cls */
function whColor(cls) {
  return WH_COLORS[whGroup(cls)] || WH_COLOR_OTHER;
}

/**
 * knownSpace is the systems with a real map position (no wormhole class).
 * @template {{class?:number}} T
 * @param {T[]} systems
 * @returns {T[]}
 */
function knownSpace(systems) {
  return systems.filter((s) => !s.class);
}

/**
 * whCellSize is the spacing of the wormhole grid in map units: a fixed
 * fraction of known space's width.
 * @param {{class?:number,x:number}[]} systems
 */
function whCellSize(systems) {
  let minX = Infinity, maxX = -Infinity;
  for (const s of knownSpace(systems)) {
    if (s.x < minX) minX = s.x;
    if (s.x > maxX) maxX = s.x;
  }
  return Math.max(minX === Infinity ? 0 : maxX - minX, 1) / WH_CELL_DIV;
}

// WH_SPREAD is a region cloud's spiral step, in grid cells: systems sit
// about one cell apart.
const WH_SPREAD = 0.62;
// WH_GAP is the usual gap between a wormhole system and its nearest
// neighbour, in grid cells: known space's median on the map is about 1.
const WH_GAP = 1.1;
// WH_BLOCK_MIN is the narrowest a class block is, in cells: room for its
// heading at the zooms where J-space's blocks can be told apart.
const WH_BLOCK_MIN = 26;
// WH_LABEL_ROOM is the least width a region cloud gets in its row, in
// cells, so neighbouring region names do not run together.
const WH_LABEL_ROOM = 11;
const WH_GOLDEN = Math.PI * (3 - Math.sqrt(5)); // the golden angle, radians

/**
 * whJitter is a fixed nudge in [-0.5, 0.5) per system ID and axis, so a
 * cloud's spiral looks scattered rather than drawn.
 * @param {number} id
 * @param {number} salt
 */
function whJitter(id, salt) {
  return (Math.imul((Number(id) || 0) ^ salt, 2654435761) >>> 0) / 4294967296 - 0.5;
}

/**
 * regionShape gives each system of one wormhole region an offset from its
 * cloud's centre, in map units. With real positions (x, y: the 3D position
 * seen from above) the region keeps its own shape: centred on the median,
 * scaled between its nearest-neighbour gap (WH_GAP cells, as spaced as known
 * space) and its overall size, far strays pulled in, and pairs that land too
 * close nudged apart; systems with no position go round the edge of the body.
 * With fewer than three positioned systems it is a golden-angle spiral by
 * name. list is sorted by name.
 * @param {{id?:number,x:number,y:number}[]} list
 * @param {number} cell
 * @returns {[number, number][]}
 */
function regionShape(list, cell) {
  const n = list.length;
  /** @param {{id?:number}} s @param {number} j @returns {[number, number]} */
  const spiralAt = (s, j) => {
    const r = WH_SPREAD * cell * Math.sqrt(j + 0.5);
    const a = j * WH_GOLDEN;
    return [r * Math.cos(a) + 0.3 * cell * whJitter(Number(s.id), 0x9e37), r * Math.sin(a) + 0.3 * cell * whJitter(Number(s.id), 0x7f4a)];
  };
  /** @param {{x:number,y:number}} s */
  const placed = (s) => Number.isFinite(s.x) && Number.isFinite(s.y) && (s.x !== 0 || s.y !== 0);
  const known = list.filter(placed);
  if (known.length < 3) return list.map(spiralAt);
  // centred on the median, so a far stray does not drag the rest aside
  /** @param {number[]} v */
  const median = (v) => v.sort((a, b) => a - b)[Math.floor(v.length / 2)];
  const mx = median(known.map((s) => s.x));
  const my = median(known.map((s) => s.y));
  // the typical gap between a system and its nearest neighbour
  const gap = median(
    known.map((a) => {
      let best = Infinity;
      for (const b of known) if (b !== a) best = Math.min(best, Math.hypot(a.x - b.x, a.y - b.y));
      return best;
    }),
  );
  if (!(gap > 0)) return list.map(spiralAt);
  // Real regions are clumpy (tight constellations, wide gaps between), so
  // sizing by the nearest-neighbour gap alone blows them up: meet halfway
  // (geometric mean) with the size at which the region's middle half would
  // be as dense as a spiral of its systems a cell apart.
  const spread = median(known.map((s) => Math.hypot(s.x - mx, s.y - my)));
  const byGap = (WH_GAP * cell) / gap;
  const bySize = spread > 0 ? (WH_SPREAD * cell * Math.sqrt(known.length / 2)) / spread : byGap;
  const scale = Math.sqrt(byGap * Math.min(byGap, bySize));
  const body = spread * scale;
  const reach = 3 * body;
  /** @type {[number, number][]} */
  const pts = list.map((s, j) => {
    if (!placed(s)) {
      // no position: on the edge of the region's body, spread round it
      const a = j * WH_GOLDEN;
      return [1.5 * body * Math.cos(a), 1.5 * body * Math.sin(a)];
    }
    let dx = (s.x - mx) * scale, dy = (s.y - my) * scale;
    const d = Math.hypot(dx, dy);
    if (d > reach) {
      // strays far past the body come in, still in their order outward but
      // never past 1.5 x reach
      const to = reach * (1 + 0.5 * (1 - 1 / (1 + Math.log1p((d - reach) / reach))));
      dx *= to / d;
      dy *= to / d;
    }
    return [dx, dy];
  });
  // nudge apart pairs closer than minD until none are (deterministic; the
  // round cap only guards against a pathological input)
  const minD = 0.75 * WH_GAP * cell;
  for (let round = 0; round < 200; round++) {
    let moved = false;
    for (let i = 0; i < n; i++) {
      for (let j = i + 1; j < n; j++) {
        let dx = pts[j][0] - pts[i][0], dy = pts[j][1] - pts[i][1];
        let d = Math.hypot(dx, dy);
        if (d >= minD * 0.999) continue;
        const push = (minD - d) / 2;
        if (d === 0) {
          const a = (i * 7 + j * 13) * WH_GOLDEN;
          dx = Math.cos(a);
          dy = Math.sin(a);
          d = 1;
        }
        const ux = dx / d, uy = dy / d;
        pts[i][0] -= ux * push;
        pts[i][1] -= uy * push;
        pts[j][0] += ux * push;
        pts[j][1] += uy * push;
        moved = true;
      }
    }
    if (!moved) break;
  }
  return pts;
}

/**
 * shelfPack lays items out left to right in rows no wider than maxW (an
 * item wider than that gets a row of its own), each row centred on the
 * widest, and sets each item's dx, dy: its box's top-left offset, y down.
 * Returns the packed width and height.
 * @template {{dx:number, dy:number}} T
 * @param {T[]} items
 * @param {(it: T) => number} wOf
 * @param {(it: T) => number} hOf
 * @param {number} maxW
 * @returns {{w:number, h:number}}
 */
function shelfPack(items, wOf, hOf, maxW) {
  /** @type {{items:T[], w:number, h:number}[]} */
  const rows = [];
  for (const it of items) {
    const row = rows[rows.length - 1];
    const iw = wOf(it);
    if (row && row.w + iw <= maxW) {
      row.items.push(it);
      row.w += iw;
      row.h = Math.max(row.h, hOf(it));
    } else rows.push({ items: [it], w: iw, h: hOf(it) });
  }
  let w = 0, h = 0;
  for (const row of rows) w = Math.max(w, row.w);
  for (const row of rows) {
    let x = (w - row.w) / 2;
    for (const it of row.items) {
      it.dx = x;
      it.dy = h;
      x += wOf(it);
    }
    h += row.h;
  }
  return { w, h };
}

/**
 * layoutWormholes gives every wormhole system (one with a class) an x, y: a
 * block per class group, packed by size in rows (class order) starting right
 * of known space and level with its top. Inside a block each region is a
 * cloud of its systems in the region's own shape (regionShape), the clouds
 * packed by size in centred rows by region ID. Returns a heading per block,
 * above its centre, and each cloud's centre and radius (for its region
 * label).
 * @param {{name:string,class?:number,region_id?:number,id?:number,x:number,y:number}[]} systems
 * @returns {{headings:{label:string,color:string,x:number,y:number}[], clouds:{regionId:number,color:string,x:number,y:number,r:number}[]}}
 */
function layoutWormholes(systems) {
  let minX = Infinity, maxX = -Infinity, maxY = -Infinity;
  for (const s of knownSpace(systems)) {
    if (s.x < minX) minX = s.x;
    if (s.x > maxX) maxX = s.x;
    if (s.y > maxY) maxY = s.y;
  }
  if (minX === Infinity) minX = maxX = maxY = 0;
  const width = Math.max(maxX - minX, 1);
  const cell = width / WH_CELL_DIV;
  /** @type {Map<string, {cls:number, regions:Map<number, any[]>}>} */
  const groups = new Map();
  for (const s of systems) {
    if (!s.class) continue;
    const key = whGroup(s.class);
    let g = groups.get(key);
    if (!g) {
      g = { cls: s.class, regions: new Map() };
      groups.set(key, g);
    }
    g.cls = Math.min(g.cls, s.class);
    const rid = Number(s.region_id) || 0;
    const list = g.regions.get(rid);
    if (list) list.push(s);
    else g.regions.set(rid, [s]);
  }
  const rank = (/** @type {string} */ k) => {
    const i = WH_GROUP_ORDER.indexOf(k);
    return i >= 0 ? i : WH_GROUP_ORDER.length + Number(k);
  };
  const keys = [...groups.keys()].sort((a, b) => rank(a) - rank(b));
  // Each region's shape (offsets from its centre) and radius, by region.
  // Keyed by group and region: a system's own class can put part of a
  // region in another group.
  /** @type {Map<string, {pts:[number, number][], r:number}>} */
  const shapes = new Map();
  for (const [key, g] of groups) {
    for (const [rid, list] of g.regions) {
      list.sort((x, y) => String(x.name).localeCompare(String(y.name)));
      const pts = regionShape(list, cell);
      let r = 0;
      for (const [dx, dy] of pts) r = Math.max(r, Math.hypot(dx, dy));
      shapes.set(key + ":" + rid, { pts, r: r + 0.6 * cell });
    }
  }
  // Each block packs its clouds by their own sizes, in centred rows about
  // as wide as the block is tall, with room for each cloud's haze, and a
  // region label under it at least WH_LABEL_ROOM cells wide.
  const gapC = 3 * cell;
  const labelRoom = 2 * cell;
  /** @param {{rid:number, r:number, dx:number, dy:number}} it */
  const itemW = (it) => Math.max(2 * it.r + gapC, WH_LABEL_ROOM * cell);
  const blocks = keys.map((key) => {
    const g = /** @type {{cls:number, regions:Map<number, any[]>}} */ (groups.get(key));
    const items = [...g.regions.keys()]
      .sort((x, y) => x - y)
      .map((rid) => ({ rid, r: /** @type {{r:number}} */ (shapes.get(key + ":" + rid)).r, dx: 0, dy: 0 }));
    let area = 0, widest = 0;
    for (const it of items) {
      area += itemW(it) * (2 * it.r + gapC + labelRoom);
      widest = Math.max(widest, itemW(it));
    }
    const packed = shelfPack(items, itemW, (it) => 2 * it.r + gapC + labelRoom, Math.max(widest, 1.2 * Math.sqrt(area)));
    // never narrower than its heading needs (Thera, Shattered, Drifter are
    // one small cloud each): the clouds stay centred in the extra room
    const w = Math.max(packed.w, WH_BLOCK_MIN * cell);
    for (const it of items) it.dx += (w - packed.w) / 2;
    return { key, g, items, w, h: packed.h };
  });
  // The blocks pack the same way, in class order, in rows about 1.6 times
  // as wide as they are tall, with room above each for its heading and
  // below for the last region labels.
  const headRoom = 4 * cell;
  const rowGap = 3 * cell;
  let area = 0, widest = 0;
  for (const b of blocks) {
    area += (b.w + 3 * cell) * (b.h + headRoom + rowGap);
    widest = Math.max(widest, b.w + 3 * cell);
  }
  const placed = blocks.map((b) => ({ b, dx: 0, dy: 0 }));
  shelfPack(placed, (p) => p.b.w + 3 * cell, (p) => p.b.h + headRoom + rowGap, Math.max(widest, 1.6 * Math.sqrt(area)));
  const left0 = maxX + 0.08 * width;
  const headings = [];
  const clouds = [];
  for (const { b, dx, dy } of placed) {
    const left = left0 + dx;
    // the heading sits in the headRoom above the block, so the first row's
    // clouds start level with known space's top
    const top = maxY - dy;
    const color = whColor(b.g.cls);
    for (const it of b.items) {
      const list = /** @type {any[]} */ (b.g.regions.get(it.rid));
      const shape = /** @type {{pts:[number, number][], r:number}} */ (shapes.get(b.key + ":" + it.rid));
      const cx = left + it.dx + itemW(it) / 2;
      const cy = top - it.dy - gapC / 2 - it.r;
      list.forEach((s, j) => {
        s.x = cx + shape.pts[j][0];
        s.y = cy + shape.pts[j][1];
      });
      clouds.push({ regionId: it.rid, color, x: cx, y: cy, r: shape.r });
    }
    headings.push({ label: whLabel(b.g.cls), color, x: left + b.w / 2, y: top + headRoom / 2 });
  }
  return { headings, clouds };
}

/**
 * visibleSystems is the systems drawn: all, or known space only when
 * wormholes are hidden.
 * @template {{class?:number}} T
 * @param {T[]} systems
 * @param {boolean} showWormholes
 * @returns {T[]}
 */
function visibleSystems(systems, showWormholes) {
  return showWormholes ? systems : knownSpace(systems);
}

/**
 * shouldShowKill says whether a kill in sys may ping, pop up or glow: not
 * when it is a wormhole system and wormholes are hidden.
 * @param {{class?:number}|undefined} sys
 * @param {{showWormholes?:boolean}} settings
 */
function shouldShowKill(sys, settings) {
  return !(sys && sys.class && settings.showWormholes === false);
}

/**
 * nearCandidate says whether a system can be the Near system: wormhole
 * systems have no gates, so nothing is ever within jumps of one.
 * @param {{class?:number}} sys
 */
function nearCandidate(sys) {
  return !sys.class;
}

/**
 * findSystems is the Find box's suggestions for q: names starting with it,
 * then names containing it, each alphabetical, case-insensitive, at most
 * limit.
 * @template {{name:string}} T
 * @param {T[]} systems
 * @param {string} q
 * @param {number} [limit]
 * @returns {T[]}
 */
function findSystems(systems, q, limit = 10) {
  const needle = q.trim().toLowerCase();
  if (!needle) return [];
  /** @type {T[]} */ const starts = [];
  /** @type {T[]} */ const contains = [];
  for (const s of systems) {
    const n = String(s.name).toLowerCase();
    if (n.startsWith(needle)) starts.push(s);
    else if (n.includes(needle)) contains.push(s);
  }
  /** @param {T} a @param {T} b */
  const byName = (a, b) => String(a.name).localeCompare(String(b.name));
  return starts.sort(byName).concat(contains.sort(byName)).slice(0, limit);
}

/**
 * findTarget is the settings change needed to see sys: a wormhole system
 * turns Wormholes on.
 * @param {{class?:number}} sys
 * @param {{showWormholes?:boolean}} settings
 * @returns {{showWormholes:boolean}}
 */
function findTarget(sys, settings) {
  return { showWormholes: settings.showWormholes !== false || !!sys.class };
}

// ---------- History mode ----------

// HISTORY_LEVEL_CAP is the heat level the hottest system in a History view
// is scaled down to: about a busy live system's.
const HISTORY_LEVEL_CAP = 8;
const HISTORY_PRESET_DAYS = { "7d": 7, "30d": 30, year: 365 };

/**
 * historyPreset is a quick-pick range ending today (UTC dates, inclusive).
 * @param {string} name "7d", "30d" or "year"
 * @param {string} today YYYY-MM-DD
 * @returns {{from:string,to:string}}
 */
function historyPreset(name, today) {
  const days = Object.prototype.hasOwnProperty.call(HISTORY_PRESET_DAYS, name) ? HISTORY_PRESET_DAYS[/** @type {"7d"} */ (name)] : 7;
  const t = Date.parse(today + "T00:00:00Z");
  return { from: new Date(t - (days - 1) * 86400000).toISOString().slice(0, 10), to: today };
}

/**
 * frameCounts is the heat counts of a History response: the whole range when
 * index < 0, else that step's.
 * @param {{systems?:{system_id:number,kills:number,ganks:number}[], frames?:{s:number[],k:number[],g:number[]}[]}} resp
 * @param {number} index
 * @returns {Map<number,{kills:number,ganks:number}>}
 */
function frameCounts(resp, index) {
  /** @type {Map<number,{kills:number,ganks:number}>} */
  const out = new Map();
  if (index < 0) {
    for (const r of resp.systems || []) out.set(r.system_id, { kills: r.kills, ganks: r.ganks });
    return out;
  }
  const f = (resp.frames || [])[index];
  if (!f) return out;
  f.s.forEach((id, i) => out.set(id, { kills: f.k[i] || 0, ganks: f.g[i] || 0 }));
  return out;
}

/**
 * historyScale is the factor applied to History heat levels so the hottest
 * system is at most HISTORY_LEVEL_CAP: over the totals for the whole-range
 * view, over every frame for the timelapse (so frames compare). Never above 1.
 * @param {Parameters<typeof frameCounts>[0]} resp
 * @param {number} index
 */
function historyScale(resp, index) {
  let max = 0;
  if (index < 0) {
    for (const r of resp.systems || []) max = Math.max(max, heatLevel(r.kills, r.ganks));
  } else {
    for (const f of resp.frames || []) f.k.forEach((k, i) => { max = Math.max(max, heatLevel(k, f.g[i])); });
  }
  return max > HISTORY_LEVEL_CAP ? HISTORY_LEVEL_CAP / max : 1;
}

/**
 * stepLabel names what History shows: the whole range, or one step.
 * @param {{from:string,to:string,step:string,start:string}} resp
 * @param {number} index
 */
function stepLabel(resp, index) {
  if (index < 0) return "Total " + (resp.from === resp.to ? resp.from : resp.from + " \u2013 " + resp.to);
  const ms = resp.step === "hour" ? 3600000 : 86400000;
  const iso = new Date(Date.parse(resp.start) + index * ms).toISOString();
  return resp.step === "hour" ? iso.slice(0, 10) + " " + iso.slice(11, 16) + " UTC" : iso.slice(0, 10);
}

// HISTORY_MAX_WHO is the most corporations and alliances one History filter
// may name (the server's limit).
const HISTORY_MAX_WHO = 20;

/**
 * historyFilterQuery is the History corporation and alliance filter as query
 * parameters to append ("&corp=1,2&alliance=3&between=1"); "" for none.
 * "Only between them" needs two or more.
 * @param {{id:number,kind:string}[]} who
 * @param {boolean} between
 */
function historyFilterQuery(who, between) {
  /** @param {string} kind */
  const ids = (kind) => who.filter((w) => w.kind === kind).map((w) => Number(w.id)).filter((id) => id > 0);
  const corps = ids("corporation");
  const alliances = ids("alliance");
  let q = "";
  if (corps.length) q += "&corp=" + corps.join(",");
  if (alliances.length) q += "&alliance=" + alliances.join(",");
  if (q && between && corps.length + alliances.length >= 2) q += "&between=1";
  return q;
}

/**
 * whoOptions turns entity search results into datalist entries: the value is
 * the name, with the kind added when a corporation and an alliance share it.
 * @param {{id:number,name:string,kind:string}[]} entities
 * @returns {{value:string,label:string,entity:{id:number,name:string,kind:string}}[]}
 */
function whoOptions(entities) {
  /** @type {Map<string,number>} */
  const seen = new Map();
  for (const e of entities) seen.set(e.name.toLowerCase(), (seen.get(e.name.toLowerCase()) || 0) + 1);
  return entities.map((e) => ({
    value: (seen.get(e.name.toLowerCase()) || 0) > 1 ? e.name + " (" + e.kind + ")" : e.name,
    label: e.kind === "alliance" ? "Alliance" : "Corporation",
    entity: e,
  }));
}

const HEAT_WINDOWS = { "1h": 3600 * 1000, "6h": 6 * 3600 * 1000, "24h": 24 * 3600 * 1000 };

/**
 * heatWindowMs is the length of a heat window setting; unknown values are 1h.
 * @param {string} w
 */
function heatWindowMs(w) {
  return Object.prototype.hasOwnProperty.call(HEAT_WINDOWS, w) ? HEAT_WINDOWS[w] : HEAT_WINDOWS["1h"];
}

const LABEL_CELL = 32; // px; collision grid cell for placeLabels

/**
 * placeLabels places system names without overlap. In the given (priority)
 * order, each label tries the right of its dot, then the left, above and
 * below, and takes the first spot that touches no placed label and no other
 * system's dot; a label with no free spot is left out (it shows once zoomed
 * in further). x, y of a result is where to draw the text with
 * textBaseline "middle" and the given textAlign.
 * @param {{id:number,x:number,y:number,w:number,h:number}[]} items labels, in priority order
 * @param {{id:number,x:number,y:number}[]} dots dots to keep clear
 * @param {number} gap px between a dot's centre and its label
 * @param {number} r dot radius
 * @returns {{id:number,x:number,y:number,align:CanvasTextAlign}[]}
 */
function placeLabels(items, dots, gap, r) {
  /** @typedef {{id:number,x0:number,y0:number,x1:number,y1:number,dot?:boolean}} LabelBox */
  /** @type {Map<string, LabelBox[]>} */
  const grid = new Map();
  /** @param {LabelBox} b @param {boolean} add */
  const cells = (b, add) => {
    const keys = [];
    for (let cx = Math.floor(b.x0 / LABEL_CELL); cx <= Math.floor(b.x1 / LABEL_CELL); cx++) {
      for (let cy = Math.floor(b.y0 / LABEL_CELL); cy <= Math.floor(b.y1 / LABEL_CELL); cy++) {
        const key = cx + "," + cy;
        keys.push(key);
        if (add) {
          const list = grid.get(key);
          if (list) list.push(b);
          else grid.set(key, [b]);
        }
      }
    }
    return keys;
  };
  /** @param {LabelBox} b */
  const free = (b) => {
    for (const key of cells(b, false)) {
      for (const o of grid.get(key) || []) {
        if (o.id === b.id && o.dot) continue; // a label may touch its own dot
        if (b.x0 < o.x1 && b.x1 > o.x0 && b.y0 < o.y1 && b.y1 > o.y0) return false;
      }
    }
    return true;
  };
  for (const d of dots) cells({ id: d.id, x0: d.x - r, y0: d.y - r, x1: d.x + r, y1: d.y + r, dot: true }, true);
  const out = [];
  for (const it of items) {
    const hh = it.h / 2;
    /** @type {[number, number, number, number, number, number, CanvasTextAlign][]} */
    const spots = [
      [it.x + gap, it.y - hh, it.x + gap + it.w, it.y + hh, it.x + gap, it.y, "left"],
      [it.x - gap - it.w, it.y - hh, it.x - gap, it.y + hh, it.x - gap, it.y, "right"],
      [it.x - it.w / 2, it.y - gap - it.h, it.x + it.w / 2, it.y - gap, it.x, it.y - gap - hh, "center"],
      [it.x - it.w / 2, it.y + gap, it.x + it.w / 2, it.y + gap + it.h, it.x, it.y + gap + hh, "center"],
    ];
    for (const [x0, y0, x1, y1, tx, ty, align] of spots) {
      const b = { id: it.id, x0, y0, x1, y1 };
      if (!free(b)) continue;
      cells(b, true);
      out.push({ id: it.id, x: tx, y: ty, align });
      break;
    }
  }
  return out;
}

/**
 * glows says whether a system with heat level gets a heat glow: any shown
 * system with heat, wormholes included (they are spaced like known space).
 * @param {{class?:number}|undefined} sys
 * @param {number} level
 * @param {{showWormholes?:boolean}} settings
 */
function glows(sys, level, settings) {
  return level > 0 && !!sys && shouldShowKill(sys, settings);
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
 * @returns {{kills: Map<number,{system_id:number,value:number,time:number,ganked:boolean,counted:boolean}>, counts: Map<number,{kills:number,ganks:number}>}}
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
    state.kills.set(kill.killmail_id, { system_id: kill.system_id, value: kill.total_value, time: Number.isNaN(t) ? (now == null ? Date.now() : now) : t, ganked, counted: true });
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
 * seedHeat replaces the counts with /api/map/heat. resp.recent lists the
 * kills of the last hour with ids: they are in the counts, so they become
 * known (counted) kills and a redelivery of one is a repeat. Previously known
 * live kills missing from it either arrived after the server's query (time >=
 * resp.recent_since: added to the counts) or are older: inside the window they
 * are already counted, outside it (counted=false) ageOut and gank upgrades must
 * not touch the counts. Known ids are pruned after 24 h.
 * @param {ReturnType<typeof newHeatState>} state
 * @param {{since?: string, recent_since?: string, recent?: {killmail_id:number,system_id:number,time:string,ganked:boolean}[], systems?: {system_id:number,kills:number,ganks:number}[]}} resp
 * @param {number} [now]
 */
function seedHeat(state, resp, now) {
  const t = now == null ? Date.now() : now;
  const since = resp.since ? Date.parse(resp.since) : NaN;
  const rs = resp.recent_since ? Date.parse(resp.recent_since) : since;
  const recentSince = Number.isNaN(rs) ? since : rs;
  const recent = new Map();
  for (const r of resp.recent || []) recent.set(r.killmail_id, r);
  state.counts.clear();
  for (const s of resp.systems || []) {
    state.counts.set(s.system_id, { kills: s.kills, ganks: s.ganks });
  }
  /** @type {typeof state.kills} */
  const next = new Map();
  // Kills the server lists are in its counts.
  for (const [id, r] of recent) {
    const known = state.kills.get(id);
    const rt = Date.parse(r.time);
    const ganked = !!r.ganked || !!(known && known.ganked);
    if (known && known.ganked && !r.ganked) heatCount(state, r.system_id).ganks++;
    next.set(id, {
      system_id: r.system_id,
      value: known ? known.value : 0,
      time: Number.isNaN(rt) ? (known ? known.time : t) : rt,
      ganked,
      counted: true,
    });
  }
  // Live kills the server does not list: newer than its recent list means
  // they arrived after its query (add them); older ones are in the counts
  // already when inside the window, and outside it they are not counted.
  for (const [id, k] of state.kills) {
    if (next.has(id) || t - k.time > 24 * 3600 * 1000) continue;
    if (!Number.isNaN(recentSince) && k.time >= recentSince) {
      const c = heatCount(state, k.system_id);
      c.kills++;
      if (k.ganked) c.ganks++;
      k.counted = true;
    } else {
      k.counted = Number.isNaN(since) || k.time >= since;
    }
    next.set(id, k);
  }
  state.kills = next;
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

/**
 * shouldPop says whether a live kill earns a popup: when it is new and notable,
 * or when a repeat just became a gank and was not notable before that.
 * @param {any|null} prev the kill as first seen (null if unseen)
 * @param {any} kill
 * @param {{mode:string,minValue:number}} settings
 * @param {Map<number, number>|null} nearJumps
 * @param {{isNew: boolean, becameGank: boolean}} merge
 */
function shouldPop(prev, kill, settings, nearJumps, merge) {
  if (!isNotable(kill, settings, nearJumps)) return false;
  if (merge.isNew) return true;
  return merge.becameGank && !(prev && isNotable(prev, settings, nearJumps));
}

/** The closest war mode zooms in, as a multiple of the whole-map scale. */
const WAR_ZOOM_MAX = 30;

/**
 * warView frames the war systems with room around them, no further out than
 * the whole map (fit) and no closer than WAR_ZOOM_MAX times that.
 * @param {{scale:number,ox:number,oy:number,flipY:boolean}} view
 * @param {{x:number,y:number}[]} systems @param {number} width @param {number} height
 * @param {number} fit the whole map's scale
 */
function warView(view, systems, width, height, fit) {
  if (!systems.length) return view;
  const xs = systems.map((s) => s.x);
  const ys = systems.map((s) => s.y);
  const x0 = Math.min(...xs), x1 = Math.max(...xs), y0 = Math.min(...ys), y1 = Math.max(...ys);
  const room = Math.min((width * 0.7) / (x1 - x0 || 1e-9), (height * 0.7) / (y1 - y0 || 1e-9));
  const scale = Math.max(fit, Math.min(fit * WAR_ZOOM_MAX, room));
  return centerOn({ ...view, scale }, (x0 + x1) / 2, (y0 + y1) / 2, width, height);
}

/**
 * warPopSettings is what picks popups: in war mode every kill in the war
 * systems pops, unless popups are off.
 * @template {{mode:string}} T
 * @param {T} settings @param {boolean} active @returns {T}
 */
function warPopSettings(settings, active) {
  return active && settings.mode !== "off" ? { ...settings, mode: "all" } : settings;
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
  const sec = sys ? " " + sysBadge(sys) : "";
  const whoHtml = v.character_id ? zkLink("character/" + v.character_id, who) : escapeHtml(who);
  const affil = [];
  if (v.corporation_id || v.corporation_name) {
    affil.push(v.corporation_id ? zkLink("corporation/" + v.corporation_id, v.corporation_name || "Corporation " + v.corporation_id) : escapeHtml(v.corporation_name));
  }
  if (v.alliance_id || v.alliance_name) {
    affil.push(v.alliance_id ? zkLink("alliance/" + v.alliance_id, v.alliance_name || "Alliance " + v.alliance_id) : escapeHtml(v.alliance_name));
  }
  const chips = (kill.labels || []).map((/** @type {string} */ l) => {
    const info = labelInfo(l);
    return `<span class="chip" title="${escapeHtml(info.desc)}">${escapeHtml(info.text)}</span>`;
  }).join("");
  const region = kill.region_name ? ` &middot; ${escapeHtml(kill.region_name)}` : "";
  const attackers = kill.attacker_count === 1 ? "1 attacker" : (kill.attacker_count || 0) + " attackers";
  return `<div class="kill-card${kill.ganked ? " kill-ganked" : ""}">` +
    `<div class="kill-ship">${zkLink("kill/" + kill.killmail_id, ship)} <span class="kill-value">${escapeHtml(formatIsk(kill.total_value))} ISK</span></div>` +
    `<div class="kill-victim">${whoHtml}</div>` +
    (affil.length ? `<div class="kill-affil">${affil.join(" / ")}</div>` : "") +
    `<div class="kill-where">${zkLink("system/" + kill.system_id, sysName)}${sec}${region} &middot; ${escapeHtml(attackers)} &middot; ${escapeHtml(formatAge(kill.time))}</div>` +
    (chips ? `<div class="kill-chips">${chips}</div>` : "") +
    `</div>`;
}

/**
 * sysBadge is a system's security, or its wormhole class, as a coloured span.
 * @param {{security:number,class?:number}} sys
 */
function sysBadge(sys) {
  if (sys.class) return `<span class="kill-sec" style="color:${whColor(sys.class)}">${escapeHtml(whLabel(sys.class))}</span>`;
  return `<span class="kill-sec" style="color:${secColor(sys.security)}">${secRound(sys.security).toFixed(1)}</span>`;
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

// ---------- page (DOM from here on; runs only on the map page) ----------

const MAP_RETRY_MS = 30 * 1000;
const MAP_STREAM_RETRY_MS = 5000;
const HEAT_REFRESH_MS = 5 * 60 * 1000;
const AGE_OUT_EVERY_MS = 30 * 1000;
const PING_MS = 2000;
const PULSE_MS = 2500;
const CARD_MAX = 5;
const CARD_FADE_MS = 10 * 1000;
const CARD_FADE_OUT_MS = 600;
const CLICK_PX = 8;
/** How near a finger tap must land to pick a system, in CSS pixels. */
const TAP_PX = 20;
/** How much one press of the +/− map buttons zooms. */
const ZOOM_STEP = 1.4;

/** The pick radius for a pointer: wider for a finger or pen. @param {boolean} coarse */
function clickRadius(coarse) {
  return coarse ? TAP_PX : CLICK_PX;
}
const DRAG_PX = 5;
const PANEL_KILLS_MAX = 25;
// Zoom levels are relative to the whole-galaxy fit (1).
const ZOOM_MIN = 0.5;
const ZOOM_MAX = 80;
const REGION_ZOOM_MIN = 1.5;
const REGION_ZOOM_MAX = 12;
const NAME_ZOOM = 8;
const LABEL_HEIGHT = 13; // px box for a 12px system name
const NEAR_JUMPS_MAX = 20;
/** How strongly war mode still shows what is outside the war. */
const WAR_DIM = 0.25;

/** Everything the map page keeps between frames. */
const mapState = {
  settings: { ...DEFAULT_SETTINGS },
  /** @type {any[]} */ systems: [],
  /** @type {Map<number, any>} */ sysById: new Map(),
  /** @type {Map<string, any>} */ sysByName: new Map(),
  /** @type {Map<number, string>} */ regionNames: new Map(),
  /** @type {Map<number, {x:number,y:number}>} */ centroids: new Map(),
  /** @type {{label:string,color:string,x:number,y:number}[]} */ whHeadings: [],
  /** @type {{regionId:number,color:string,x:number,y:number,r:number}[]} a cloud per wormhole region */ whClouds: [],
  /** the wormhole layout's cell (about one system's spacing), in map units (whCellSize) */
  whCell: 0,
  /** @type {Map<number, number[]>} */ adj: new Map(),
  /** @type {any[][]} */ gates: [],
  /** @type {Map<string, any[]>} */ byColor: new Map(),
  heat: newHeatState(),
  /** the war the Live map narrows to; off means everything */ war: warParse(null),
  /** the war changed while History was open: frame it when Live is back */ warFly: false,
  /** @type {Map<number, number>|null} */ nearJumps: null,
  /** @type {{scale:number,ox:number,oy:number,flipY:boolean}|null} */ view: null,
  fit: 1,
  /** the view was panned or zoomed; until then a resize refits the whole map, or the war systems */
  moved: false,
  width: 0,
  height: 0,
  /** @type {CanvasRenderingContext2D|null} */ ctx: null,
  /** @type {{systemId:number,start:number,red:boolean}[]} */ pings: [],
  /** @type {{systemId:number,start:number}|null} the Find/Locate pulse */ pulse: null,
  /** "live" (the default on load) or "history" */
  mode: "live",
  hist: {
    /** @type {any} the /api/map/history answer shown, or null */ resp: null,
    /** the step shown; -1 is the whole range */ index: -1,
    /** @type {Map<number,{kills:number,ganks:number}>} */ counts: new Map(),
    scale: 1,
    /** historyScale of the loaded answer for the totals and for the frames, worked out once */
    totalScale: 1,
    frameScale: 1,
    from: "",
    to: "",
    /** @type {{id:number,name:string,kind:string}[]} the corporations and alliances asked for */ who: [],
    between: false,
    /** historyFilterQuery of the loaded answer, so the panel's kills match the map */
    query: "",
    /** @type {{id:number,name:string,kind:string}[]} who of the loaded answer */ loadedWho: [],
    loadedBetween: false,
    speed: 1,
    /** @type {ReturnType<typeof setInterval>|undefined} */ timer: undefined,
    seq: 0,
  },
  /** @type {any} */ selected: null,
  /** @type {any[]} */ panelKills: [],
  panelSeq: 0,
  heatSeq: 0,
  frame: 0,
  /** @type {HTMLCanvasElement|null} the gates, glows, dots and labels, redrawn only when layerDirty */
  layer: null,
  layerDirty: true,
};

/** Asks for a redraw of everything: the static layer is rebuilt first. */
function scheduleMapDraw() {
  mapState.layerDirty = true;
  scheduleMapFrame();
}

/** Asks for a frame that only needs the ping rings redrawn over the cached layer. */
function scheduleMapFrame() {
  if (!mapState.frame) mapState.frame = requestAnimationFrame(drawMap);
}

/** @param {string} msg "" hides the note */
function setMapStatus(msg) {
  const el = byId("map-status");
  el.textContent = msg;
  el.hidden = !msg;
}

/** @param {boolean} ok */
function setMapLive(ok) {
  const el = byId("map-live");
  el.hidden = false;
  el.classList.toggle("bad", !ok);
  el.textContent = ok ? "Live" : "Reconnecting";
}

/** @param {any} data /api/map/systems */
function initMapData(data) {
  mapState.systems = data.systems || [];
  mapState.sysById = new Map(mapState.systems.map((s) => [s.id, s]));
  mapState.sysByName = new Map(mapState.systems.map((s) => [String(s.name).toLowerCase(), s]));
  mapState.regionNames = new Map((data.regions || []).map((/** @type {any} */ r) => [r.id, r.name]));
  const wh = layoutWormholes(mapState.systems);
  mapState.whHeadings = wh.headings;
  mapState.whClouds = wh.clouds;
  mapState.whCell = whCellSize(mapState.systems);
  mapState.centroids = regionCentroids(knownSpace(mapState.systems));
  mapState.adj = buildAdjacency(data.gates || []);
  mapState.gates = [];
  for (const [a, b] of data.gates || []) {
    const sa = mapState.sysById.get(a);
    const sb = mapState.sysById.get(b);
    if (sa && sb) mapState.gates.push([sa, sb]);
  }
  mapState.byColor = new Map();
  for (const s of mapState.systems) {
    const c = s.class ? whColor(s.class) : secColor(s.security);
    const list = mapState.byColor.get(c);
    if (list) list.push(s);
    else mapState.byColor.set(c, [s]);
  }
  mapState.view = makeView(knownSpace(mapState.systems), mapState.width, mapState.height);
  mapState.fit = mapState.view.scale;
}

/**
 * The heat shown now: live counts, or the History view's (scaled so the
 * hottest system stays readable).
 * @returns {{counts: Map<number,{kills:number,ganks:number}>, scale: number}}
 */
function activeHeat() {
  if (mapState.mode === "history") return { counts: mapState.hist.counts, scale: mapState.hist.scale };
  return { counts: mapState.heat.counts, scale: 1 };
}

/** The war systems the map is narrowed to now; null when it isn't (History never is). */
function mapWarIds() {
  return mapState.mode === "history" ? null : warIds(mapState.war);
}

/**
 * showWar applies a changed area to the Live map: pings and cards from outside
 * it go, and the map frames it, or all of known space once the war is over.
 */
function showWar() {
  const ids = mapWarIds();
  if (ids) {
    mapState.pings = mapState.pings.filter((p) => ids.has(p.systemId));
    for (const card of Array.from(byId("map-cards").children)) {
      if (!ids.has(Number(/** @type {HTMLElement} */ (card).dataset.system))) card.remove();
    }
  }
  mapState.warFly = false;
  mapState.moved = false;
  sizeMapCanvas();
}

/**
 * setMapWar takes a changed war. A different area is shown at once, or when
 * Live is back if History is open.
 * @param {War} war
 */
function setMapWar(war) {
  const same = warKey(war) === warKey(mapState.war);
  mapState.war = war;
  scheduleMapDraw(); // even for the same area: the main system may differ
  if (same) return;
  if (mapState.mode === "history") {
    mapState.warFly = true;
    return;
  }
  showWar();
}

/** The systems drawn and clickable now. */
function shownSystems() {
  return visibleSystems(mapState.systems, mapState.settings.showWormholes !== false);
}

/** @type {Map<string, HTMLCanvasElement>} a soft round haze per colour */
const hazeSprites = new Map();

/**
 * hazeSprite is a small canvas holding a soft round haze in color, fading to
 * nothing at its edge, drawn scaled around each wormhole system.
 * @param {string} color
 */
function hazeSprite(color) {
  let c = hazeSprites.get(color);
  if (c) return c;
  c = document.createElement("canvas");
  c.width = c.height = 64;
  const g = /** @type {CanvasRenderingContext2D} */ (c.getContext("2d"));
  const grad = g.createRadialGradient(32, 32, 0, 32, 32, 32);
  grad.addColorStop(0, color + "1f"); // about 12% alpha in the middle
  grad.addColorStop(1, color + "00");
  g.fillStyle = grad;
  g.fillRect(0, 0, 64, 64);
  hazeSprites.set(color, c);
  return c;
}

/**
 * Draws the static layer (everything but the ping rings) into ctx, a context of
 * the layer canvas, and caches each system's screen position on the system.
 * @param {CanvasRenderingContext2D} ctx
 * @param {{scale:number,ox:number,oy:number,flipY:boolean}} view
 * @param {number} w @param {number} h CSS pixels
 * @param {number} dpr
 */
function drawMapLayer(ctx, view, w, h, dpr) {
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);
  const zoom = view.scale / mapState.fit;

  for (const s of mapState.systems) {
    const [sx, sy] = toScreen(view, s.x, s.y);
    s.sx = sx;
    s.sy = sy;
  }
  /** @param {any} s @param {number} m */
  const onScreen = (s, m) => s.sx > -m && s.sx < w + m && s.sy > -m && s.sy < h + m;
  // in war mode everything outside the war systems is dimmed
  const war = mapWarIds();
  const dim = war ? WAR_DIM : 1;

  // gate lines: the dimmed ones, then those between two war systems
  ctx.lineWidth = 1;
  ctx.strokeStyle = "rgba(120, 150, 180, 0.17)";
  for (const inWar of war ? [false, true] : [false]) {
    ctx.globalAlpha = inWar ? 1 : dim;
    ctx.beginPath();
    for (const [a, b] of mapState.gates) {
      if ((a.sx < 0 && b.sx < 0) || (a.sx > w && b.sx > w) || (a.sy < 0 && b.sy < 0) || (a.sy > h && b.sy > h)) continue;
      if (war && (war.has(a.id) && war.has(b.id)) !== inWar) continue;
      ctx.moveTo(a.sx, a.sy);
      ctx.lineTo(b.sx, b.sy);
    }
    ctx.stroke();
  }
  ctx.globalAlpha = 1;

  // wormhole region clouds: a faint haze in the class colour around every
  // system, building up where they crowd, so each cloud takes its region's
  // own shape
  const showWh = mapState.settings.showWormholes !== false;
  if (showWh) {
    const haze = 3 * mapState.whCell * view.scale;
    ctx.globalAlpha = dim;
    for (const s of mapState.systems) {
      if (!s.class || !onScreen(s, haze)) continue;
      ctx.drawImage(hazeSprite(whColor(s.class)), s.sx - haze, s.sy - haze, 2 * haze, 2 * haze);
    }
    ctx.globalAlpha = 1;
  }

  // heat glows, added together so overlapping hot systems brighten
  ctx.globalCompositeOperation = "lighter";
  const glowScale = Math.min(2.5, Math.max(0.8, Math.sqrt(zoom)));
  const active = activeHeat();
  for (const [id, c] of active.counts) {
    if (war && !war.has(id)) continue;
    const level = heatLevel(c.kills, c.ganks) * active.scale;
    const s = mapState.sysById.get(id);
    if (!glows(s, level, mapState.settings)) continue;
    const r = (5 + 5 * level) * glowScale;
    if (!onScreen(s, r)) continue;
    const a = Math.min(0.75, 0.12 + 0.08 * level);
    const g = ctx.createRadialGradient(s.sx, s.sy, 0, s.sx, s.sy, r);
    g.addColorStop(0, `rgba(255, 150, 90, ${a})`);
    g.addColorStop(0.35, `rgba(255, 90, 70, ${a * 0.5})`);
    g.addColorStop(1, "rgba(255, 60, 60, 0)");
    ctx.fillStyle = g;
    ctx.fillRect(s.sx - r, s.sy - r, 2 * r, 2 * r);
  }
  ctx.globalCompositeOperation = "source-over";

  // system dots by security (wormholes by class)
  const dot = Math.min(4, 1.2 + 0.3 * zoom);

  // the Near bubble: every system within N jumps of the Near system, tinted
  if (mapState.nearJumps && !war) {
    ctx.fillStyle = "rgba(82, 196, 226, 0.35)";
    ctx.beginPath();
    const r = dot + 5;
    for (const id of mapState.nearJumps.keys()) {
      const s = mapState.sysById.get(id);
      if (!s || !onScreen(s, r) || !shouldShowKill(s, mapState.settings)) continue;
      ctx.moveTo(s.sx + r, s.sy);
      ctx.arc(s.sx, s.sy, r, 0, 2 * Math.PI);
    }
    ctx.fill();
  }
  for (const inWar of war ? [false, true] : [false]) {
    ctx.globalAlpha = inWar ? 1 : dim;
    for (const [color, list] of mapState.byColor) {
      ctx.fillStyle = color;
      ctx.beginPath();
      for (const s of list) {
        if (!onScreen(s, dot) || (s.class && !showWh) || (war && war.has(s.id) !== inWar)) continue;
        ctx.moveTo(s.sx + dot, s.sy);
        ctx.arc(s.sx, s.sy, dot, 0, 2 * Math.PI);
      }
      ctx.fill();
    }
  }
  ctx.globalAlpha = 1;

  // the war systems, the main one in orange
  ctx.lineWidth = 1.5;
  for (const id of war || []) {
    const s = mapState.sysById.get(id);
    if (!s || !onScreen(s, dot + 5)) continue;
    ctx.strokeStyle = id === mapState.war.mainId ? "#ff8a5c" : "#52c4e2";
    ctx.beginPath();
    ctx.arc(s.sx, s.sy, dot + 5, 0, 2 * Math.PI);
    ctx.stroke();
  }

  // the Near system (not in war mode) and the selected one
  const near = !war && mapState.settings.nearSystem && mapState.sysById.get(mapState.settings.nearSystem);
  for (const [s, color] of [[near, "#52c4e2"], [mapState.selected, "#dce4ec"]]) {
    if (!s) continue;
    ctx.strokeStyle = color;
    ctx.beginPath();
    ctx.arc(s.sx, s.sy, dot + 5, 0, 2 * Math.PI);
    ctx.stroke();
  }

  // region names at mid zoom
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.globalAlpha = dim;
  if (zoom >= REGION_ZOOM_MIN && zoom < REGION_ZOOM_MAX) {
    ctx.font = "600 13px 'Barlow Condensed', 'Arial Narrow', sans-serif";
    ctx.lineWidth = 3;
    ctx.strokeStyle = "rgba(10, 14, 19, 0.8)";
    ctx.fillStyle = zoom < NAME_ZOOM ? "rgba(220, 228, 236, 0.55)" : "rgba(220, 228, 236, 0.3)";
    for (const [id, c] of mapState.centroids) {
      const [sx, sy] = toScreen(view, c.x, c.y);
      if (sx < -100 || sx > w + 100 || sy < -20 || sy > h + 20) continue;
      const label = String(mapState.regionNames.get(id) || "").toUpperCase();
      ctx.strokeText(label, sx, sy);
      ctx.fillText(label, sx, sy);
    }
  }

  // wormhole class headings, at every zoom so J-space can be found
  if (showWh) {
    ctx.font = "600 15px 'Barlow Condensed', 'Arial Narrow', sans-serif";
    ctx.lineWidth = 3;
    ctx.strokeStyle = "rgba(10, 14, 19, 0.8)";
    for (const hd of mapState.whHeadings) {
      const [sx, sy] = toScreen(view, hd.x, hd.y);
      if (sx < -100 || sx > w + 100 || sy < -20 || sy > h + 20) continue;
      ctx.fillStyle = hd.color;
      ctx.strokeText(hd.label.toUpperCase(), sx, sy);
      ctx.fillText(hd.label.toUpperCase(), sx, sy);
    }
    // each cloud's region name under it, once the clouds are apart, faded
    // once system names show and gone at known space's region-name limit
    if (zoom >= REGION_ZOOM_MIN && zoom < REGION_ZOOM_MAX) {
      ctx.font = "600 12px 'Barlow Condensed', 'Arial Narrow', sans-serif";
      ctx.globalAlpha = dim * (zoom < NAME_ZOOM ? 0.75 : 0.35);
      for (const c of mapState.whClouds) {
        const [sx, sy] = toScreen(view, c.x, c.y - c.r - 0.9 * mapState.whCell);
        if (sx < -100 || sx > w + 100 || sy < -20 || sy > h + 20) continue;
        const label = String(mapState.regionNames.get(c.regionId) || "");
        if (!label) continue;
        ctx.fillStyle = c.color;
        ctx.strokeText(label, sx, sy);
        ctx.fillText(label, sx, sy);
      }
    }
  }
  ctx.globalAlpha = 1;

  // system names when zoomed in, placed so none overlap: the selected, Near
  // and war systems first, then the hottest; names with no room are left out.
  // The war systems are named at every zoom.
  if (zoom >= NAME_ZOOM || war) {
    ctx.font = "12px 'Barlow Semi Condensed', 'Segoe UI', sans-serif";
    const visible = shownSystems().filter((s) => onScreen(s, 60) && (zoom >= NAME_ZOOM || (war && war.has(s.id))));
    /** @param {any} s */
    const rank = (s) => {
      if (s === mapState.selected) return Infinity;
      if (s === near) return Number.MAX_VALUE;
      const c = active.counts.get(s.id);
      const hot = c ? c.kills + 2 * c.ganks : 0;
      if (war && war.has(s.id)) return (s.id === mapState.war.mainId ? 2e9 : 1e9) + hot;
      return hot;
    };
    visible.sort((a, b) => rank(b) - rank(a) || a.name.localeCompare(b.name));
    const items = visible.map((s) => {
      if (s.labelW === undefined) s.labelW = ctx.measureText(s.name).width;
      return { id: s.id, x: s.sx, y: s.sy, w: s.labelW, h: LABEL_HEIGHT };
    });
    const dots = visible.map((s) => ({ id: s.id, x: s.sx, y: s.sy }));
    ctx.fillStyle = "#98a6b5";
    ctx.lineWidth = 3;
    ctx.strokeStyle = "rgba(10, 14, 19, 0.8)";
    for (const p of placeLabels(items, dots, dot + 3, dot)) {
      const s = mapState.sysById.get(p.id);
      if (!s) continue;
      ctx.textAlign = p.align;
      ctx.globalAlpha = war && !war.has(p.id) ? dim : 1;
      ctx.strokeText(s.name, p.x, p.y);
      ctx.fillText(s.name, p.x, p.y);
    }
    ctx.globalAlpha = 1;
  }
}

/** @param {number} now */
function drawMap(now) {
  mapState.frame = 0;
  const ctx = mapState.ctx;
  const view = mapState.view;
  if (!ctx) return;
  const w = mapState.width;
  const h = mapState.height;
  const dpr = window.devicePixelRatio || 1;
  const canvas = ctx.canvas;
  ctx.setTransform(1, 0, 0, 1, 0, 0);
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  if (!view) return;
  let layer = mapState.layer;
  if (!layer) layer = mapState.layer = document.createElement("canvas");
  if (mapState.layerDirty || layer.width !== canvas.width || layer.height !== canvas.height) {
    layer.width = canvas.width;
    layer.height = canvas.height;
    const lctx = layer.getContext("2d");
    if (!lctx) return;
    drawMapLayer(lctx, view, w, h, dpr);
    mapState.layerDirty = false;
  }
  ctx.drawImage(layer, 0, 0);
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

  // pings: an expanding ring per live kill, red for a gank
  mapState.pings = mapState.pings.filter((p) => now - p.start < PING_MS);
  ctx.lineWidth = 2;
  for (const p of mapState.pings) {
    const s = mapState.sysById.get(p.systemId);
    if (!s) continue;
    const t = Math.max(0, (now - p.start) / PING_MS);
    ctx.strokeStyle = p.red ? `rgba(255, 91, 91, ${1 - t})` : `rgba(255, 255, 255, ${1 - t})`;
    ctx.beginPath();
    ctx.arc(s.sx, s.sy, 4 + 26 * t, 0, 2 * Math.PI);
    ctx.stroke();
  }
  // the Find/Locate pulse: three staggered cyan rings
  const pulse = mapState.pulse;
  const ps = pulse && mapState.sysById.get(pulse.systemId);
  if (pulse && ps && now - pulse.start < PULSE_MS) {
    ctx.lineWidth = 2.5;
    for (let i = 0; i < 3; i++) {
      const t = (now - pulse.start - i * (PULSE_MS / 6)) / (PULSE_MS / 2);
      if (t < 0 || t > 1) continue;
      ctx.strokeStyle = `rgba(82, 196, 226, ${1 - t})`;
      ctx.beginPath();
      ctx.arc(ps.sx, ps.sy, 6 + 40 * t, 0, 2 * Math.PI);
      ctx.stroke();
    }
  } else if (pulse) mapState.pulse = null;
  if (mapState.pings.length || mapState.pulse) scheduleMapFrame();
}

/** Sizes the canvas to its box at the device pixel ratio, keeping the view centred. */
function sizeMapCanvas() {
  const canvas = byId("map-canvas");
  const rect = canvas.getBoundingClientRect();
  const w = Math.max(1, rect.width);
  const h = Math.max(1, rect.height);
  const dpr = window.devicePixelRatio || 1;
  canvas.width = Math.round(w * dpr);
  canvas.height = Math.round(h * dpr);
  if (mapState.view && !mapState.moved) {
    mapState.view = makeView(knownSpace(mapState.systems), w, h);
    mapState.fit = mapState.view.scale;
    const systems = [...(mapWarIds() || [])].map((id) => mapState.sysById.get(id)).filter(Boolean);
    mapState.view = warView(mapState.view, systems, w, h, mapState.fit);
  } else if (mapState.view) {
    mapState.view = { ...mapState.view, ox: mapState.view.ox + (w - mapState.width) / 2, oy: mapState.view.oy + (h - mapState.height) / 2 };
  }
  mapState.width = w;
  mapState.height = h;
  scheduleMapDraw();
}

/**
 * Zooms by factor around screen point (sx, sy), within the zoom limits.
 * @param {number} sx @param {number} sy @param {number} factor
 */
function zoomMap(sx, sy, factor) {
  const view = mapState.view;
  if (!view) return;
  const zoom = view.scale / mapState.fit;
  const next = Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, zoom * factor));
  mapState.view = zoomAt(view, sx, sy, next / zoom);
  mapState.moved = true;
  scheduleMapDraw();
}

/** @param {number} dx @param {number} dy */
function panMap(dx, dy) {
  if (!mapState.view) return;
  mapState.view = { ...mapState.view, ox: mapState.view.ox + dx, oy: mapState.view.oy + dy };
  mapState.moved = true;
  scheduleMapDraw();
}

/** @param {HTMLCanvasElement} canvas */
function wireMapCanvas(canvas) {
  /** @type {Map<number, {x:number,y:number}>} */
  const pointers = new Map();
  let moved = 0;
  /** @param {PointerEvent | WheelEvent} e */
  const at = (e) => {
    const r = canvas.getBoundingClientRect();
    return { x: e.clientX - r.left, y: e.clientY - r.top };
  };
  canvas.addEventListener("pointerdown", (e) => {
    canvas.setPointerCapture(e.pointerId);
    pointers.set(e.pointerId, at(e));
    moved = pointers.size === 1 ? 0 : Infinity;
  });
  canvas.addEventListener("pointermove", (e) => {
    const cur = at(e);
    const prev = pointers.get(e.pointerId);
    if (!prev) {
      if (mapState.view) canvas.style.cursor = nearestSystem(mapState.view, shownSystems(), cur.x, cur.y, CLICK_PX) ? "pointer" : "";
      return;
    }
    if (pointers.size === 1) {
      panMap(cur.x - prev.x, cur.y - prev.y);
      moved += Math.hypot(cur.x - prev.x, cur.y - prev.y);
    } else if (pointers.size === 2) {
      const other = [...pointers].find(([id]) => id !== e.pointerId)[1];
      const before = Math.hypot(prev.x - other.x, prev.y - other.y);
      const after = Math.hypot(cur.x - other.x, cur.y - other.y);
      const mid0 = { x: (prev.x + other.x) / 2, y: (prev.y + other.y) / 2 };
      const mid1 = { x: (cur.x + other.x) / 2, y: (cur.y + other.y) / 2 };
      if (before > 0 && after > 0) zoomMap(mid0.x, mid0.y, after / before);
      panMap(mid1.x - mid0.x, mid1.y - mid0.y);
    }
    pointers.set(e.pointerId, cur);
  });
  /** @param {PointerEvent} e */
  const up = (e) => {
    if (!pointers.delete(e.pointerId)) return;
    if (e.type !== "pointerup" || pointers.size || moved > DRAG_PX || !mapState.view) return;
    const p = at(e);
    const sys = nearestSystem(mapState.view, shownSystems(), p.x, p.y, clickRadius(e.pointerType !== "mouse"));
    if (sys) void openSystemPanel(sys);
  };
  canvas.addEventListener("pointerup", up);
  canvas.addEventListener("pointercancel", up);
  canvas.addEventListener(
    "wheel",
    (e) => {
      e.preventDefault();
      const p = at(e);
      const dy = e.deltaMode === 1 ? e.deltaY * 16 : e.deltaY;
      zoomMap(p.x, p.y, Math.exp(-dy * 0.0015));
    },
    { passive: false },
  );
}

/** @param {number} systemId @param {boolean} red */
function addMapPing(systemId, red) {
  mapState.pings.push({ systemId, start: performance.now(), red });
  scheduleMapFrame();
}

/** Centres the map on a system, zoomed in far enough to show its name. @param {number} systemId */
function focusMapSystem(systemId) {
  const s = mapState.sysById.get(systemId);
  if (!s || !mapState.view) return;
  const scale = Math.max(mapState.view.scale, mapState.fit * NAME_ZOOM);
  mapState.view = centerOn({ ...mapState.view, scale }, s.x, s.y, mapState.width, mapState.height);
  mapState.moved = true;
  scheduleMapDraw();
}

/**
 * Takes the map to a system: shows wormholes if it is one, centres and zooms
 * in on it, pulses it and opens its panel.
 * @param {any} sys
 */
function locateSystem(sys) {
  const want = findTarget(sys, mapState.settings);
  if (want.showWormholes !== (mapState.settings.showWormholes !== false)) {
    mapState.settings.showWormholes = want.showWormholes;
    saveMapSettings();
    fillMapSettings();
  }
  focusMapSystem(sys.id);
  mapState.pulse = { systemId: sys.id, start: performance.now() };
  scheduleMapFrame();
  void openSystemPanel(sys);
  // On narrow screens the panel is a bottom sheet over the canvas centre:
  // move the system up to the middle of what is still visible.
  const pr = byId("map-panel").getBoundingClientRect();
  const cr = byId("map-canvas").getBoundingClientRect();
  if (pr.height && pr.top > cr.top + cr.height / 3) panMap(0, -(cr.bottom - pr.top) / 2);
}

/** Pops a card for a kill: newest on top, at most 5, fading after 10 s unless hovered. @param {any} kill */
function showKillPopup(kill) {
  const box = byId("map-cards");
  const id = String(kill.killmail_id);
  for (const old of Array.from(box.children)) {
    if (/** @type {HTMLElement} */ (old).dataset.kill === id) old.remove();
  }
  const el = document.createElement("div");
  el.className = "map-card";
  el.dataset.kill = id;
  el.dataset.system = String(kill.system_id);
  el.title = "Click to centre the map on this system";
  el.innerHTML = renderKillCard(kill, mapState.sysById);
  box.prepend(el);
  while (box.children.length > CARD_MAX) box.lastElementChild.remove();

  let remaining = CARD_FADE_MS;
  let started = Date.now();
  /** @type {ReturnType<typeof setTimeout>} */
  let timer;
  const fade = () => {
    el.classList.add("fading");
    timer = setTimeout(() => el.remove(), CARD_FADE_OUT_MS);
  };
  timer = setTimeout(fade, remaining);
  el.addEventListener("mouseenter", () => {
    clearTimeout(timer);
    el.classList.remove("fading");
    remaining = Math.max(0, remaining - (Date.now() - started));
  });
  el.addEventListener("mouseleave", () => {
    remaining = Math.max(remaining, 2000);
    started = Date.now();
    timer = setTimeout(fade, remaining);
  });
  el.addEventListener("click", (e) => {
    if (/** @type {HTMLElement} */ (e.target).closest("a")) return;
    focusMapSystem(kill.system_id);
  });
}

/** @param {any} kill a live kill from /api/map/stream */
function onMapKill(kill) {
  if (!mapState.sysById.has(kill.system_id)) return;
  const seen = mapState.heat.kills.get(kill.killmail_id);
  const prev = seen ? { system_id: seen.system_id, ganked: seen.ganked, total_value: seen.value } : null;
  const merge = mergeKill(mapState.heat, kill);
  if (!merge.isNew && !merge.becameGank) return;
  if (mapState.mode === "history") return; // counted for Live; no pings or popups in History
  if (!shouldShowKill(mapState.sysById.get(kill.system_id), mapState.settings)) {
    scheduleMapDraw(); // counted, but hidden until wormholes are shown
    return;
  }
  scheduleMapDraw(); // the merge changed the heat, so the cached layer is stale
  const war = mapWarIds();
  if (!war || war.has(kill.system_id)) {
    addMapPing(kill.system_id, !!kill.ganked);
    if (shouldPop(prev, kill, warPopSettings(mapState.settings, !!war), mapState.nearJumps, merge)) showKillPopup(kill);
  }
  if (mapState.selected && mapState.selected.id === kill.system_id) {
    const list = mapState.panelKills.filter((k) => k.killmail_id !== kill.killmail_id);
    list.unshift(kill);
    mapState.panelKills = list.slice(0, PANEL_KILLS_MAX);
    renderPanelKills();
    renderPanelCounts();
  }
}

function renderPanelCounts() {
  const s = mapState.selected;
  if (!s) return;
  const c = activeHeat().counts.get(s.id) || { kills: 0, ganks: 0 };
  const kills = c.kills === 1 ? "1 kill" : c.kills + " kills";
  const ganks = c.ganks === 1 ? "1 gank" : c.ganks + " ganks";
  const when = mapState.mode === "history" && mapState.hist.resp ? stepLabel(mapState.hist.resp, mapState.hist.index) : "Last " + mapState.settings.window;
  byId("map-panel-counts").textContent = `${when}: ${kills}, ${ganks}`;
}

function renderPanelKills() {
  const el = byId("map-panel-kills");
  el.innerHTML = mapState.panelKills.length
    ? mapState.panelKills.map((k) => renderKillCard(k, mapState.sysById)).join("")
    : mapState.mode === "history"
      ? '<p class="map-panel-empty">No capsuleer kills here in this range' + (mapState.hist.query ? " involving them" : "") + ".</p>"
      : '<p class="map-panel-empty">No capsuleer kills here in the last 24 hours.</p>';
}

/** @param {any} sys */
async function openSystemPanel(sys) {
  mapState.selected = sys;
  mapState.panelKills = [];
  const seq = ++mapState.panelSeq;
  byId("map-panel-name").innerHTML = `${escapeHtml(sys.name)} ${sysBadge(sys)}`;
  const kind = sys.class ? escapeHtml(whLabel(sys.class) + " wormhole") + " &middot; " : "";
  byId("map-panel-sub").innerHTML =
    kind +
    escapeHtml(mapState.regionNames.get(sys.region_id) || "") +
    ` &middot; <a href="https://zkillboard.com/system/${encodeURIComponent(sys.id)}/" target="_blank" rel="noopener">zKillboard</a>`;
  renderPanelCounts();
  byId("map-panel-kills").innerHTML = '<p class="map-panel-empty">Loading kills…</p>';
  byId("map-panel").hidden = false;
  scheduleMapDraw();
  try {
    const h = mapState.hist;
    const range = mapState.mode === "history" && h.from && h.to ? "?from=" + encodeURIComponent(h.from) + "&to=" + encodeURIComponent(h.to) + h.query : "";
    const data = await api("/api/map/systems/" + encodeURIComponent(sys.id) + "/kills" + range);
    if (seq !== mapState.panelSeq) return;
    // live kills that arrived while loading stay on top
    const ids = new Set(mapState.panelKills.map((k) => k.killmail_id));
    mapState.panelKills = mapState.panelKills.concat(((data && data.kills) || []).filter((/** @type {any} */ k) => !ids.has(k.killmail_id))).slice(0, PANEL_KILLS_MAX);
    renderPanelKills();
  } catch (e) {
    if (seq !== mapState.panelSeq) return;
    byId("map-panel-kills").innerHTML = '<p class="map-panel-empty">Could not load kills: ' + escapeHtml(/** @type {Error} */ (e).message) + "</p>";
  }
}

function closeSystemPanel() {
  mapState.selected = null;
  mapState.panelSeq++;
  byId("map-panel").hidden = true;
  scheduleMapDraw();
}

async function loadMapHeat() {
  const seq = ++mapState.heatSeq;
  try {
    const data = await api("/api/map/heat?window=" + encodeURIComponent(mapState.settings.window));
    if (seq !== mapState.heatSeq) return;
    seedHeat(mapState.heat, data || {});
    renderPanelCounts();
    scheduleMapDraw();
  } catch (e) {
    notify("Could not load the heat map: " + /** @type {Error} */ (e).message, true);
  }
}

/** @type {EventSource | null} */
let mapStream = null;
/** @type {ReturnType<typeof setTimeout> | undefined} */
let mapStreamRetry;

function openMapStream() {
  if (mapStream) mapStream.close();
  clearTimeout(mapStreamRetry);
  const es = new EventSource("/api/map/stream");
  mapStream = es;
  es.addEventListener("kill", (e) => {
    let kill;
    try {
      kill = JSON.parse(/** @type {MessageEvent} */ (e).data);
    } catch {
      return;
    }
    if (kill && typeof kill === "object") onMapKill(kill);
  });
  es.addEventListener("open", () => setMapLive(true));
  es.addEventListener("error", () => {
    if (mapStream !== es) return;
    setMapLive(false);
    if (es.readyState !== EventSource.CLOSED) return;
    // The browser gave up (a bad status such as a 502 behind the proxy, or
    // access revoked): check who we are (api() sends a 401 to the login
    // page), then reopen the stream and reseed the heat.
    mapStreamRetry = setTimeout(async () => {
      try {
        await api("/api/me");
      } catch (err) {
        if (/** @type {any} */ (err).status === 403) {
          accessLost(403);
          return;
        }
      }
      if (accessIsLost()) return;
      openMapStream();
      void loadMapHeat();
    }, MAP_STREAM_RETRY_MS);
  });
}

function recomputeNear() {
  const s = mapState.settings;
  mapState.nearJumps = s.nearSystem && mapState.sysById.has(s.nearSystem) ? jumpsWithin(mapState.adj, s.nearSystem, s.nearJumps) : null;
  scheduleMapDraw();
}

function fillMapSettings() {
  const s = mapState.settings;
  setChoice("map-window", s.window);
  setChoice("map-mode", s.mode);
  byId("map-min").value = String(Math.round(s.minValue / 1e6));
  byId("map-jumps").value = String(s.nearJumps);
  /** @type {HTMLInputElement} */ (byId("map-wh")).checked = s.showWormholes !== false;
  const near = s.nearSystem && mapState.sysById.get(s.nearSystem);
  byId("map-near").value = near ? near.name : "";
}

function saveMapSettings() {
  saveSettings(window.localStorage, mapState.settings);
}

let nearSuggestTimer = 0;
function suggestNearSystems() {
  clearTimeout(nearSuggestTimer);
  nearSuggestTimer = setTimeout(async () => {
    const q = byId("map-near").value.trim();
    if (q.length < 2) return;
    try {
      const found = await api("/api/systems?q=" + encodeURIComponent(q));
      byId("map-near-options").innerHTML = (found || [])
        .filter((/** @type {any} */ s) => mapState.sysById.size === 0 || (mapState.sysById.has(s.id) && nearCandidate(mapState.sysById.get(s.id))))
        .map((/** @type {any} */ s) => '<option value="' + escapeHtml(s.name) + '">' + escapeHtml(s.security.toFixed(1)) + "</option>")
        .join("");
    } catch {
      // Suggestions are optional.
    }
  }, 200);
}

function wireMapSettings() {
  const s = mapState.settings;
  for (const r of radioGroup("map-window")) {
    r.addEventListener("change", () => {
      s.window = choiceValue("map-window");
      saveMapSettings();
      ageOut(mapState.heat, Date.now(), heatWindowMs(s.window));
      void loadMapHeat();
    });
  }
  for (const r of radioGroup("map-mode")) {
    r.addEventListener("change", () => {
      s.mode = choiceValue("map-mode");
      saveMapSettings();
    });
  }
  byId("map-min").addEventListener("change", () => {
    s.minValue = Math.max(0, Number(byId("map-min").value) || 0) * 1e6;
    byId("map-min").value = String(Math.round(s.minValue / 1e6));
    saveMapSettings();
  });
  byId("map-jumps").addEventListener("change", () => {
    s.nearJumps = Math.min(NEAR_JUMPS_MAX, Math.max(0, Math.round(Number(byId("map-jumps").value) || 0)));
    byId("map-jumps").value = String(s.nearJumps);
    saveMapSettings();
    recomputeNear();
  });
  const near = byId("map-near");
  near.addEventListener("input", (e) => {
    // picking a suggestion applies it now, not when the box loses focus
    if (pickedSuggestion(e) && mapState.sysByName.has(near.value.trim().toLowerCase())) applyNear();
    else suggestNearSystems();
  });
  near.addEventListener("change", applyNear);
  function applyNear() {
    const name = near.value.trim();
    if (!name) {
      s.nearSystem = null;
    } else {
      const sys = mapState.sysByName.get(name.toLowerCase());
      if (!sys) {
        if (mapState.sysById.size) notify("No system called " + name + " on the map.", true);
        fillMapSettings();
        return;
      }
      if (!nearCandidate(sys)) {
        notify(sys.name + " is a wormhole system, so nothing is ever within jumps of it.", true);
        fillMapSettings();
        return;
      }
      s.nearSystem = sys.id;
      near.value = sys.name;
    }
    saveMapSettings();
    recomputeNear();
  }
  byId("map-wh").addEventListener("change", () => {
    s.showWormholes = /** @type {HTMLInputElement} */ (byId("map-wh")).checked;
    saveMapSettings();
    if (mapState.selected && !shouldShowKill(mapState.selected, s)) closeSystemPanel();
    // pings and cards already up for now-hidden systems go too
    /** @param {number} id */
    const hidden = (id) => !shouldShowKill(mapState.sysById.get(id), s);
    mapState.pings = mapState.pings.filter((p) => !hidden(p.systemId));
    for (const card of Array.from(byId("map-cards").children)) {
      if (hidden(Number(/** @type {HTMLElement} */ (card).dataset.system))) card.remove();
    }
    scheduleMapDraw();
  });
  byId("map-near-go").addEventListener("click", () => {
    const sys = s.nearSystem && mapState.sysById.get(s.nearSystem);
    if (sys) locateSystem(sys);
    else notify("Set a Near system first.", true);
  });
  // Enter in a field applies it instead of submitting the form.
  byId("map-settings").addEventListener("submit", (/** @type {Event} */ e) => e.preventDefault());
}

function wireMapFind() {
  const box = /** @type {HTMLInputElement} */ (byId("map-find"));
  let located = "";
  const go = () => {
    const name = box.value.trim();
    if (!name || name.toLowerCase() === located) return;
    const sys = mapState.sysByName.get(name.toLowerCase());
    if (!sys) {
      if (mapState.sysById.size) notify("No system called " + name + " on the map.", true);
      return;
    }
    box.value = sys.name;
    located = sys.name.toLowerCase();
    locateSystem(sys);
  };
  box.addEventListener("input", (e) => {
    located = "";
    if (pickedSuggestion(e) && mapState.sysByName.has(box.value.trim().toLowerCase())) {
      go();
      return;
    }
    byId("map-find-options").innerHTML = findSystems(mapState.systems, box.value)
      .map((s) => '<option value="' + escapeHtml(s.name) + '">' + escapeHtml(s.class ? whLabel(s.class) : secRound(s.security).toFixed(1)) + "</option>")
      .join("");
  });
  box.addEventListener("change", go);
  box.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    e.stopPropagation(); // Esc here clears the box, not the panel
    box.value = "";
    located = "";
    byId("map-find-options").innerHTML = "";
  });
}

// ---------- History mode (page) ----------

const HISTORY_STEP_MS = 400; // per step at 1x

/** Today's UTC date, YYYY-MM-DD. */
function utcToday() {
  return new Date().toISOString().slice(0, 10);
}

/** Shows step index (-1: the whole range) of the loaded History. @param {number} index */
function setHistIndex(index) {
  const h = mapState.hist;
  if (!h.resp) return;
  h.index = index;
  h.counts = frameCounts(h.resp, index);
  h.scale = index < 0 ? h.totalScale : h.frameScale;
  /** @type {HTMLInputElement} */ (byId("map-slider")).value = String(Math.max(0, index));
  byId("map-step").textContent = stepLabel(h.resp, index);
  renderPanelCounts();
  scheduleMapDraw();
}

function pauseHistory() {
  const h = mapState.hist;
  clearInterval(h.timer);
  h.timer = undefined;
  const btn = byId("map-play");
  btn.innerHTML = "&#9654; Play";
  btn.setAttribute("aria-pressed", "false");
}

function playHistory() {
  const h = mapState.hist;
  if (!h.resp || !h.resp.steps) return;
  clearInterval(h.timer);
  if (h.index < 0 || h.index >= h.resp.steps - 1) setHistIndex(0);
  h.timer = setInterval(() => {
    if (h.index >= h.resp.steps - 1) {
      pauseHistory();
      return;
    }
    setHistIndex(h.index + 1);
  }, HISTORY_STEP_MS / h.speed);
  const btn = byId("map-play");
  btn.innerHTML = "&#10074;&#10074; Pause";
  btn.setAttribute("aria-pressed", "true");
}

/** Loads the History range in the From and To boxes and shows its totals. */
async function loadHistory() {
  const h = mapState.hist;
  const from = /** @type {HTMLInputElement} */ (byId("map-from")).value;
  const to = /** @type {HTMLInputElement} */ (byId("map-to")).value;
  // A filter change that cannot load now goes back to what the map shows.
  const keepLoaded = () => {
    h.who = h.loadedWho.slice();
    h.between = h.loadedBetween;
    renderWho();
  };
  if (!from || !to) {
    keepLoaded();
    if (h.resp) notify("Set the From and To dates first.", true);
    return;
  }
  if (from > to) {
    keepLoaded();
    notify("The From date must not be after the To date.", true);
    return;
  }
  pauseHistory();
  const seq = ++h.seq;
  const query = historyFilterQuery(h.who, h.between);
  const who = h.who.slice();
  const between = h.between;
  byId("map-step").textContent = "Loading…";
  try {
    const resp = await api("/api/map/history?from=" + encodeURIComponent(from) + "&to=" + encodeURIComponent(to) + query);
    if (seq !== h.seq) return;
    // The range and filter change only with their answer, so the map, the
    // counts and the panel's kill list always describe the same kills.
    h.from = from;
    h.to = to;
    h.query = query;
    h.loadedWho = who;
    h.loadedBetween = between;
    h.resp = resp;
    h.totalScale = historyScale(resp, -1);
    h.frameScale = historyScale(resp, 0);
    /** @type {HTMLInputElement} */ (byId("map-slider")).max = String(Math.max(0, (resp.steps || 1) - 1));
    setHistIndex(-1);
    if (mapState.selected) void openSystemPanel(mapState.selected);
  } catch (e) {
    if (seq !== h.seq) return;
    // Still showing the previous range: put its dates and label back. On
    // the first load there is none, so the boxes keep what was asked for.
    if (h.from) {
      /** @type {HTMLInputElement} */ (byId("map-from")).value = h.from;
      /** @type {HTMLInputElement} */ (byId("map-to")).value = h.to;
    }
    if (h.resp) keepLoaded();
    byId("map-step").textContent = h.resp ? stepLabel(h.resp, h.index) : "";
    notify("Could not load history: " + /** @type {Error} */ (e).message, true);
  }
}

/** Switches between Live and History. @param {string} mode */
function setMapMode(mode) {
  const history = mode === "history";
  mapState.mode = history ? "history" : "live";
  setChoice("map-view", mapState.mode);
  byId("map-hist").hidden = !history;
  byId("map-win-ctl").hidden = history;
  byId("map-mode-ctl").hidden = history;
  byId("map-min-ctl").hidden = history; // Min ISK only picks popups
  if (!history) pauseHistory();
  if (history && !mapState.hist.resp) {
    const r = historyPreset("7d", utcToday());
    /** @type {HTMLInputElement} */ (byId("map-from")).value = r.from;
    /** @type {HTMLInputElement} */ (byId("map-to")).value = r.to;
    void loadHistory();
  }
  renderPanelCounts();
  if (mapState.selected) void openSystemPanel(mapState.selected);
  scheduleMapDraw();
  // The bars changed height: the canvas box did too.
  sizeMapCanvas();
  if (!history && mapState.warFly) showWar();
}

/** Shows the History filter's corporations and alliances and the Between switch. */
function renderWho() {
  const h = mapState.hist;
  byId("map-who-list").innerHTML = h.who
    .map(
      (w, i) =>
        '<button type="button" class="map-who" data-i="' + i + '" title="Stop filtering on ' + escapeHtml(w.name) + '">' +
        escapeHtml(w.name) + ' <span class="k">' + (w.kind === "alliance" ? "Alliance" : "Corp") +
        '</span><span class="x" aria-hidden="true">&times;</span></button>',
    )
    .join("");
  byId("map-between-ctl").hidden = h.who.length < 2;
  /** @type {HTMLInputElement} */ (byId("map-between")).checked = h.between;
}

function wireWho() {
  const h = mapState.hist;
  const box = /** @type {HTMLInputElement} */ (byId("map-who"));
  const menu = byId("map-who-menu");
  /** @type {{id:number,name:string,kind:string}[]} the suggestions in the menu */
  let offered = [];
  /** @type {string[]} each suggestion's text (whoOptions value), lower-cased */
  let offeredValues = [];
  let active = -1; // the highlighted suggestion; -1 for none
  /** @type {ReturnType<typeof setTimeout>|undefined} */
  let timer;
  // searchSeq drops stale suggestion searches; lookupSeq drops an Enter
  // lookup only when a newer Enter replaces it (not on blur)
  let searchSeq = 0;
  let lookupSeq = 0;

  // The page draws its own suggestion menu: the browser's datalist does not
  // reliably pop up for options filled in after a search (Firefox).
  const closeMenu = () => {
    offered = [];
    offeredValues = [];
    active = -1;
    menu.hidden = true;
    menu.innerHTML = "";
    box.setAttribute("aria-expanded", "false");
    box.removeAttribute("aria-activedescendant");
  };
  /** Highlights suggestion i (-1: none), scrolled into view for the keys. @param {number} i @param {boolean} [scroll] */
  const highlight = (i, scroll = true) => {
    active = i;
    menu.querySelectorAll("[role=option]").forEach((el, j) => el.setAttribute("aria-selected", String(j === i)));
    if (i >= 0) {
      box.setAttribute("aria-activedescendant", "map-who-opt-" + i);
      const el = byId("map-who-opt-" + i);
      if (scroll && el && el.scrollIntoView) el.scrollIntoView({ block: "nearest" });
    } else box.removeAttribute("aria-activedescendant");
  };
  /** Offers entities as suggestions. @param {{id:number,name:string,kind:string}[]} entities */
  const showWho = (entities) => {
    const opts = whoOptions(entities);
    offered = opts.map((o) => o.entity);
    offeredValues = opts.map((o) => o.value.toLowerCase());
    if (!opts.length) {
      closeMenu();
      return;
    }
    menu.innerHTML = opts
      .map(
        (o, i) =>
          '<li role="option" id="map-who-opt-' + i + '" data-i="' + i + '" aria-selected="false">' +
          '<span class="n">' + escapeHtml(o.entity.name) + '</span><span class="k">' + escapeHtml(o.label) + "</span></li>",
      )
      .join("");
    highlight(-1);
    menu.hidden = false;
    box.setAttribute("aria-expanded", "true");
  };
  /** @param {{id:number,name:string,kind:string}} e */
  const add = (e) => {
    clearTimeout(timer);
    searchSeq++; // a search still on its way must not reopen the menu
    box.value = "";
    closeMenu();
    if (h.who.some((w) => w.id === e.id)) return;
    if (h.who.length >= HISTORY_MAX_WHO) {
      notify("At most " + HISTORY_MAX_WHO + " corporations and alliances.", true);
      return;
    }
    h.who = h.who.concat([{ id: e.id, name: e.name, kind: e.kind }]);
    renderWho();
    void loadHistory();
  };
  // Enter: the highlighted suggestion, else the one exactly matching the
  // box, else the exact name looked up (on ESI when not cached).
  const go = async () => {
    clearTimeout(timer);
    if (active >= 0 && offered[active]) {
      add(offered[active]);
      return;
    }
    const name = box.value.trim();
    if (!name) return;
    const lower = name.toLowerCase();
    const same = offered.filter((e, i) => e.name.toLowerCase() === lower || offeredValues[i] === lower);
    if (same.length === 1) {
      add(same[0]);
      return;
    }
    const seq = ++lookupSeq;
    try {
      const data = await api("/api/map/entities?exact=1&q=" + encodeURIComponent(name));
      if (seq !== lookupSeq) return;
      const exact = ((data && data.entities) || []).filter((/** @type {any} */ e) => e.name.toLowerCase() === name.toLowerCase());
      if (exact.length === 1) {
        add(exact[0]);
      } else if (exact.length > 1) {
        // a corporation and an alliance share the name: let them pick
        showWho(exact);
        notify("A corporation and an alliance are both called " + name + ": pick one from the list.", true);
      } else {
        notify("No corporation or alliance called " + name + ".", true);
      }
    } catch (e) {
      notify("Could not look that name up: " + /** @type {Error} */ (e).message, true);
    }
  };
  box.addEventListener("input", () => {
    clearTimeout(timer);
    highlight(-1); // Enter now means the typed text, not an old highlight
    const q = box.value.trim();
    if (q.length < 2) {
      searchSeq++;
      closeMenu();
      return;
    }
    timer = setTimeout(async () => {
      const seq = ++searchSeq;
      try {
        const data = await api("/api/map/entities?q=" + encodeURIComponent(q));
        if (seq !== searchSeq || document.activeElement !== box) return;
        showWho((data && data.entities) || []);
      } catch {
        // suggestions are a convenience; Enter still looks the name up
      }
    }, 200);
  });
  box.addEventListener("keydown", (e) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      if (!offered.length) return;
      e.preventDefault();
      const n = offered.length;
      highlight(e.key === "ArrowDown" ? (active + 1) % n : (active <= 0 ? n : active) - 1);
    } else if (e.key === "Enter") {
      e.preventDefault();
      void go();
    } else if (e.key === "Escape") {
      e.stopPropagation(); // Esc here clears the menu or box, not the panel
      if (!menu.hidden) closeMenu();
      else box.value = "";
    }
  });
  // mousedown, not click: picking must happen before the box loses focus.
  // Every press on the menu keeps the focus, so its scrollbar and padding
  // work too.
  menu.addEventListener("mousedown", (e) => {
    e.preventDefault();
    const li = /** @type {HTMLElement|null} */ (/** @type {HTMLElement} */ (e.target).closest("[data-i]"));
    const pick = li && offered[Number(li.dataset.i)];
    if (pick) add(pick);
  });
  // the row under the pointer is the highlighted one, as for the keys
  menu.addEventListener("mouseover", (e) => {
    const li = /** @type {HTMLElement|null} */ (/** @type {HTMLElement} */ (e.target).closest("[data-i]"));
    if (li && Number(li.dataset.i) !== active) highlight(Number(li.dataset.i), false);
  });
  box.addEventListener("blur", () => {
    clearTimeout(timer);
    searchSeq++;
    closeMenu();
  });
  byId("map-who-list").addEventListener("click", (e) => {
    const btn = /** @type {HTMLElement|null} */ (/** @type {HTMLElement} */ (e.target).closest(".map-who"));
    if (!btn) return;
    const i = Number(btn.dataset.i);
    h.who = h.who.filter((_, j) => j !== i);
    if (h.who.length < 2) h.between = false;
    renderWho();
    void loadHistory();
  });
  byId("map-between").addEventListener("change", () => {
    h.between = /** @type {HTMLInputElement} */ (byId("map-between")).checked;
    void loadHistory();
  });
  renderWho();
}

function wireHistory() {
  wireWho();
  for (const r of radioGroup("map-view")) r.addEventListener("change", () => setMapMode(choiceValue("map-view")));
  const today = utcToday();
  const min = historyPreset("year", today).from;
  for (const id of ["map-from", "map-to"]) {
    const el = /** @type {HTMLInputElement} */ (byId(id));
    el.min = min;
    el.max = today;
    el.addEventListener("change", () => void loadHistory());
  }
  for (const b of Array.from(document.querySelectorAll("#map-hist [data-preset]"))) {
    b.addEventListener("click", () => {
      const r = historyPreset(/** @type {HTMLElement} */ (b).dataset.preset || "7d", utcToday());
      /** @type {HTMLInputElement} */ (byId("map-from")).value = r.from;
      /** @type {HTMLInputElement} */ (byId("map-to")).value = r.to;
      void loadHistory();
    });
  }
  byId("map-play").addEventListener("click", () => (mapState.hist.timer ? pauseHistory() : playHistory()));
  for (const r of radioGroup("map-speed")) {
    r.addEventListener("change", () => {
      mapState.hist.speed = Number(choiceValue("map-speed")) || 1;
      if (mapState.hist.timer) playHistory();
    });
  }
  byId("map-slider").addEventListener("input", () => {
    pauseHistory();
    setHistIndex(Number(/** @type {HTMLInputElement} */ (byId("map-slider")).value) || 0);
  });
  byId("map-total").addEventListener("click", () => {
    pauseHistory();
    setHistIndex(-1);
  });
}

async function loadMapTopbar() {
  try {
    const me = await api("/api/me");
    const name = String(me.user.username || "");
    byId("who").textContent = name;
    byId("top-av").innerHTML = escapeHtml(name.slice(0, 1).toUpperCase()) + avatarImg(me.user.avatar_url, 64);
    byId("admin-link").hidden = !(me.permissions && me.permissions.can_manage_users);
    mountTabBar(!!(me.permissions && me.permissions.can_manage_users));
  } catch (e) {
    notify("Could not load your account: " + /** @type {Error} */ (e).message, true);
  }
}

async function loadMapData() {
  let data;
  try {
    data = await api("/api/map/systems");
  } catch (e) {
    const err = /** @type {any} */ (e);
    setMapStatus(
      err.status === 503
        ? "Map data is still loading on the server. Trying again in 30 seconds…"
        : "Could not load the map: " + err.message + ". Trying again in 30 seconds…",
    );
    setTimeout(loadMapData, MAP_RETRY_MS);
    return;
  }
  setMapStatus("");
  initMapData(data);
  fillMapSettings();
  recomputeNear();
  scheduleMapDraw();
  showWar();
  await loadMapHeat();
  openMapStream();
  setInterval(loadMapHeat, HEAT_REFRESH_MS);
  setInterval(() => {
    ageOut(mapState.heat, Date.now(), heatWindowMs(mapState.settings.window));
    renderPanelCounts();
    scheduleMapDraw();
  }, AGE_OUT_EVERY_MS);
}

function startMap() {
  const s = loadSettings(window.localStorage);
  if (!Object.prototype.hasOwnProperty.call(HEAT_WINDOWS, s.window)) s.window = DEFAULT_SETTINGS.window;
  if (!["notable", "all", "off"].includes(s.mode)) s.mode = DEFAULT_SETTINGS.mode;
  mapState.settings = s;
  fillMapSettings();
  wireMapSettings();
  wireMapFind();
  wireHistory();
  mapState.war = mountWarBar(setMapWar);
  setChoice("map-view", "live");
  wireFold(byId("map-more"), byId("map-settings"));
  wireKioskButton(byId("kiosk-btn"));

  const canvas = byId("map-canvas");
  mapState.ctx = canvas.getContext("2d");
  sizeMapCanvas();
  new ResizeObserver(sizeMapCanvas).observe(canvas);
  wireMapCanvas(canvas);
  byId("map-zoom-in").addEventListener("click", () => zoomMap(mapState.width / 2, mapState.height / 2, ZOOM_STEP));
  byId("map-zoom-out").addEventListener("click", () => zoomMap(mapState.width / 2, mapState.height / 2, 1 / ZOOM_STEP));

  byId("map-panel-close").addEventListener("click", closeSystemPanel);
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && mapState.selected) closeSystemPanel();
  });

  // Name widths are cached for label placement; measure again in the web
  // font once it has loaded.
  void document.fonts.ready.then(() => {
    for (const sys of mapState.systems) delete sys.labelW;
    scheduleMapDraw();
  });

  setMapStatus("Loading the map…");
  void loadMapTopbar();
  void loadMapData();
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "map") {
  startMap();
}
