// @ts-check
// War mode: one main system and a few around it that the Kill Feed and the
// Map narrow to. This file owns the setup (saved in this browser and shared by
// both pages) and its bar; each page does its own narrowing. The functions up
// to the bar are pure (no DOM) so scripts/war.test.cjs can load them in node.

const WAR_KEY = "war-mode";
/** The most systems a war covers (the server's maxWarSystems). */
const WAR_MAX = 20;
/** The widest area a war fills from (the server's maxNearJumps). */
const WAR_JUMPS_MAX = 5;
/** Wormhole system IDs start here; the kill feed is known space only. */
const WAR_WORMHOLE_MIN = 31000000;
const WAR_SUGGEST_MS = 200;

/**
 * @typedef {{id:number, name:string, security:number}} WarSystem
 * @typedef {{on:boolean, mainId:number, jumps:number, systems:WarSystem[]}} War
 */

/** @param {any} n @returns {number} whole jumps, 0 to WAR_JUMPS_MAX; 1 when n is no number */
function warJumps(n) {
  return typeof n === "number" && Number.isFinite(n) ? Math.min(WAR_JUMPS_MAX, Math.max(0, Math.round(n))) : 1;
}

/**
 * warParse reads a saved war, dropping anything invalid. The main system comes
 * first; without it in the list there is no war to show.
 * @param {string | null} raw @returns {War}
 */
function warParse(raw) {
  /** @type {any} */
  let saved = null;
  try {
    saved = JSON.parse(raw || "null");
  } catch {
    saved = null;
  }
  if (!saved || typeof saved !== "object") saved = {};
  /** @type {Map<number, WarSystem>} */
  const byId = new Map();
  for (const s of Array.isArray(saved.systems) ? saved.systems : []) {
    if (!s || !Number.isInteger(s.id) || s.id <= 0 || s.id >= WAR_WORMHOLE_MIN || typeof s.name !== "string" || !s.name) continue;
    if (!byId.has(s.id)) byId.set(s.id, { id: s.id, name: s.name, security: Number(s.security) || 0 });
  }
  const main = byId.get(saved.mainId);
  const systems = main ? [main, ...[...byId.values()].filter((s) => s !== main)].slice(0, WAR_MAX) : [];
  return { on: saved.on === true, mainId: main ? main.id : 0, jumps: warJumps(saved.jumps), systems };
}

/**
 * warIds is the systems to narrow to, or null when nothing is narrowed: war
 * mode is off, or has no main system yet.
 * @param {War} w @returns {Set<number> | null}
 */
function warIds(w) {
  return w.on && w.mainId ? new Set(w.systems.map((s) => s.id)) : null;
}

/** warKey identifies the area, whatever its order; "" when nothing is narrowed. @param {War} w */
function warKey(w) {
  const ids = warIds(w);
  return ids ? [...ids].sort((a, b) => a - b).join(",") : "";
}

/** warQuery is the area as a query string for /api/kills/today, or "". @param {War} w */
function warQuery(w) {
  const key = warKey(w);
  return key ? "?systems=" + key : "";
}

/** @param {War} w @returns {string} e.g. "War: Tama + 2 systems, today" */
function warTitle(w) {
  const main = w.systems.find((s) => s.id === w.mainId);
  const more = w.systems.length - 1;
  return "War: " + (main ? main.name : "") + (more > 0 ? ` + ${more} system${more === 1 ? "" : "s"}` : "") + ", today";
}

/**
 * warAdd adds a system. error says why it can't be added, or is "".
 * @param {War} w @param {WarSystem} sys @returns {{war: War, error: string}}
 */
function warAdd(w, sys) {
  if (sys.id >= WAR_WORMHOLE_MIN) return { war: w, error: "War mode covers known space only." };
  if (w.systems.some((s) => s.id === sys.id)) return { war: w, error: "" };
  if (w.systems.length >= WAR_MAX) return { war: w, error: `A war covers at most ${WAR_MAX} systems.` };
  return { war: { ...w, systems: [...w.systems, { id: sys.id, name: sys.name, security: sys.security }] }, error: "" };
}

/** warRemove drops a system; the main one stays. @param {War} w @param {number} id @returns {War} */
function warRemove(w, id) {
  return id === w.mainId ? w : { ...w, systems: w.systems.filter((s) => s.id !== id) };
}

/** warChipsHtml lists the war systems; a click on any but the main one removes it. @param {War} w */
function warChipsHtml(w) {
  return w.systems.map((s) => {
    const name = escapeHtml(s.name);
    const sec = ` <span class="kf-sec" style="color:${secColor(s.security)}">${secRound(s.security).toFixed(1)}</span>`;
    if (s.id === w.mainId) return `<span class="map-who war-main-chip" title="The main system">${name}${sec}</span>`;
    return `<button type="button" class="map-who" data-id="${s.id}" aria-label="Remove ${name}" title="Remove ${name}">${name}${sec}<span class="x" aria-hidden="true">&times;</span></button>`;
  }).join("");
}

// ---------- the setup bar ----------

/**
 * mountWarBar wires the War mode button and setup bar and returns the saved
 * war. onChange gets the war after every change, here or in another tab.
 * @param {(w: War) => void} onChange @returns {War}
 */
function mountWarBar(onChange) {
  const main = byId("war-main");
  const jumps = byId("war-jumps");
  const add = byId("war-add");
  /** @type {War} */
  let war = warParse(null);
  try {
    war = warParse(window.localStorage.getItem(WAR_KEY));
  } catch {
    // private mode: the war lasts for this visit only
  }
  // The fill being loaded: what was asked for, not yet what is shown. A newer
  // request, or a change in another tab, makes the answers of older ones stale.
  let seq = 0;
  /** @type {{name: string, id: number, jumps: number} | null} */
  let want = null;

  const render = () => {
    byId("war-bar").hidden = !war.on;
    byId("war-btn").setAttribute("aria-pressed", String(war.on));
    const sys = war.systems.find((s) => s.id === war.mainId);
    main.value = sys ? sys.name : "";
    jumps.value = String(war.jumps);
    byId("war-list").innerHTML = warChipsHtml(war);
    byId("war-add-ctl").hidden = !sys;
  };

  /** @param {War} next */
  const change = (next) => {
    war = next;
    try {
      window.localStorage.setItem(WAR_KEY, JSON.stringify(war));
    } catch {
      // private mode or storage full: the war lasts for this visit only
    }
    render();
    onChange(war);
  };

  /**
   * The known-space systems whose name matches.
   * @param {string} q @returns {Promise<WarSystem[]>}
   */
  const search = async (q) => ((await api("/api/systems?q=" + encodeURIComponent(q))) || []).filter((/** @type {WarSystem} */ s) => s.id < WAR_WORMHOLE_MIN);

  /** @param {string} name @returns {Promise<WarSystem>} */
  const lookup = async (name) => {
    const found = (await search(name)).find((s) => s.name.toLowerCase() === name.toLowerCase());
    if (!found) throw new Error("No known-space system called " + name + ".");
    return found;
  };

  /** Loads the area for want and makes it the war's list. */
  const fill = async () => {
    const n = ++seq;
    const w = /** @type {{name: string, id: number, jumps: number}} */ (want);
    try {
      const id = w.name ? (await lookup(w.name)).id : w.id;
      if (n !== seq) return;
      const data = await api(`/api/systems/near?id=${id}&jumps=${w.jumps}`);
      if (n !== seq) return;
      want = null;
      change({
        ...war, mainId: id, jumps: w.jumps,
        systems: data.systems.map((/** @type {WarSystem} */ s) => ({ id: s.id, name: s.name, security: s.security })),
      });
      if (data.truncated) notify(`More than ${WAR_MAX} systems are in range: kept the ${WAR_MAX} nearest.`);
    } catch (e) {
      if (n !== seq) return;
      want = null;
      render();
      notify(/** @type {Error} */ (e).message, true);
    }
  };

  const setMain = () => {
    const name = main.value.trim();
    const shown = war.systems.find((s) => s.id === war.mainId);
    if (want && want.name.toLowerCase() === name.toLowerCase()) return; // already on its way
    if (!name || (!want && shown && shown.name.toLowerCase() === name.toLowerCase())) {
      if (!want) render();
      return;
    }
    want = { name, id: 0, jumps: want ? want.jumps : war.jumps };
    void fill();
  };

  const setJumps = () => {
    const n = warJumps(jumps.value === "" ? null : Number(jumps.value));
    jumps.value = String(n);
    if (want) want = { ...want, jumps: n };
    else if (war.mainId) want = { name: "", id: war.mainId, jumps: n };
    else {
      change({ ...war, jumps: n });
      return;
    }
    void fill();
  };

  const addByName = async () => {
    const name = add.value.trim();
    if (!name) return;
    const forMain = war.mainId;
    try {
      const sys = await lookup(name);
      if (war.mainId !== forMain) return; // it was meant for another war
      const r = warAdd(war, sys); // the war as it is now, not before the lookup
      if (add.value.trim() === name) add.value = "";
      if (r.error) notify(r.error, true);
      else if (r.war !== war) change(r.war);
    } catch (e) {
      notify(/** @type {Error} */ (e).message, true);
    }
  };

  /**
   * Suggests systems while typing in a name box; picking one applies it now.
   * @param {any} box @param {string} listId @param {() => void} apply
   */
  const wireName = (box, listId, apply) => {
    /** @type {ReturnType<typeof setTimeout> | undefined} */
    let timer;
    /** @type {string[]} */
    let offered = [];
    box.addEventListener("input", (/** @type {Event} */ e) => {
      clearTimeout(timer);
      const q = box.value.trim();
      if (pickedSuggestion(e) && offered.includes(q.toLowerCase())) {
        apply();
        return;
      }
      if (q.length < 2) return;
      timer = setTimeout(async () => {
        try {
          const found = await search(q);
          if (box.value.trim() !== q) return;
          offered = found.map((s) => s.name.toLowerCase());
          byId(listId).innerHTML = found
            .map((s) => `<option value="${escapeHtml(s.name)}">${secRound(s.security).toFixed(1)}</option>`)
            .join("");
        } catch {
          // Suggestions are optional.
        }
      }, WAR_SUGGEST_MS);
    });
    box.addEventListener("change", apply);
  };

  wireName(main, "war-main-options", setMain);
  wireName(add, "war-add-options", () => void addByName());
  jumps.addEventListener("change", setJumps);
  byId("war-bar").addEventListener("submit", (/** @type {Event} */ e) => e.preventDefault());
  byId("war-btn").addEventListener("click", () => {
    change({ ...war, on: !war.on });
    if (war.on && !war.mainId) main.focus();
  });
  byId("war-off").addEventListener("click", () => {
    change({ ...war, on: false });
    // On a phone's map the button may be folded away behind Filters.
    const btn = byId("war-btn");
    (btn.offsetParent === null ? byId("map-more") || btn : btn).focus();
  });
  byId("war-list").addEventListener("click", (/** @type {MouseEvent} */ e) => {
    const btn = /** @type {Element} */ (e.target).closest("button[data-id]");
    if (btn) change(warRemove(war, Number(btn.getAttribute("data-id"))));
  });
  window.addEventListener("storage", (/** @type {StorageEvent} */ e) => {
    if (e.key !== WAR_KEY) return;
    seq++;
    want = null;
    war = warParse(e.newValue);
    render();
    onChange(war);
  });
  render();
  return war;
}
