// @ts-check
// Helpers shared by every page (loaded before the page's own script).

/**
 * Escapes text for HTML text and attribute values.
 * @param {unknown} value
 * @returns {string}
 */
function escapeHtml(value) {
  return String(value == null ? "" : value)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

/**
 * Short relative age such as "12s ago", "3m ago", "2d ago".
 * @param {string | number | Date | null | undefined} then
 * @param {number} [now] epoch ms, default now
 * @returns {string}
 */
function formatAge(then, now) {
  if (!then) return "never";
  const t = new Date(then).getTime();
  if (Number.isNaN(t)) return "";
  const secs = Math.max(0, Math.round(((now == null ? Date.now() : now) - t) / 1000));
  if (secs < 60) return secs + "s ago";
  const mins = Math.floor(secs / 60);
  if (mins < 60) return mins + "m ago";
  const hours = Math.floor(mins / 60);
  if (hours < 48) return hours + "h ago";
  return Math.floor(hours / 24) + "d ago";
}

/** @returns {any} */
function byId(id) {
  return document.getElementById(id);
}

/**
 * @param {string} url
 * @param {RequestInit} [init]
 */
async function api(url, init) {
  const opts = Object.assign({ credentials: "same-origin" }, init || {});
  if (opts.body) opts.headers = Object.assign({ "Content-Type": "application/json" }, opts.headers || {});
  const resp = await fetch(url, opts);
  if (resp.status === 401) {
    window.location.href = "/auth/login";
    throw new Error("not signed in");
  }
  let data = null;
  const text = await resp.text();
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (!resp.ok) {
    const err = new Error((data && data.error) || "request failed (" + resp.status + ")");
    /** @type {any} */ (err).status = resp.status;
    throw err;
  }
  return data;
}

/** Timer that hides a toast notice. */
let notifyTimer = 0;

/**
 * Shows a status message in #notice. #notice is a .toast on every page: it
 * pops up and hides itself after a few seconds.
 * @param {string} msg @param {boolean} [isError]
 */
function notify(msg, isError) {
  const el = byId("notice");
  if (!el) return;
  el.textContent = msg;
  el.className = isError ? "toast bad" : "toast";
  el.hidden = !msg;
  clearTimeout(notifyTimer);
  notifyTimer = setTimeout(() => {
    el.hidden = true;
  }, isError ? 6000 : 3000);
}

/**
 * The radio inputs named `name` (the scan sidebar's segmented controls).
 * @param {string} name
 * @returns {any[]}
 */
function radioGroup(name) {
  return Array.from(document.querySelectorAll('input[name="' + name + '"]'));
}

/**
 * The checked value of the radio group `name` (the scan sidebar's segmented
 * controls), or "" when none is checked.
 * @param {string} name
 * @returns {string}
 */
function choiceValue(name) {
  const on = radioGroup(name).find((r) => r.checked);
  return on ? on.value : "";
}

/** @param {string} name @param {string} value */
function setChoice(name, value) {
  for (const r of radioGroup(name)) r.checked = r.value === value;
}

/** @returns {any} */
function readSettingsForm() {
  return {
    window: choiceValue("window"),
    space_filter: choiceValue("space"),
    include_structures: byId("structures").checked,
    include_deployables: byId("deployables").checked,
    include_padding: byId("padding").checked,
    high_threat_kills: Number(byId("kills").value),
    high_threat_ganks: Number(byId("ganks").value),
    nearby_jumps: Number(byId("nearby").value) || 0,
    alert_sound: byId("sound").checked,
  };
}

/** @param {any} s */
function fillSettingsForm(s) {
  setChoice("window", s.window);
  setChoice("space", s.space_filter);
  byId("structures").checked = s.include_structures;
  byId("deployables").checked = s.include_deployables;
  byId("padding").checked = s.include_padding;
  byId("kills").value = s.high_threat_kills;
  byId("ganks").value = s.high_threat_ganks;
  byId("nearby").value = s.nearby_jumps || 0;
  byId("sound").checked = s.alert_sound;
}

/**
 * Copies text to the clipboard; false when the browser refuses.
 * @param {string} text
 * @returns {Promise<boolean>}
 */
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

/** Gap between a floating element and its anchor, and the viewport margin. */
const FLOAT_GAP = 8;

/**
 * Places a position: fixed element (a tooltip or popover) above the anchor,
 * centred on it, or below when there is no room above, kept 8 px inside the
 * viewport.
 * @param {HTMLElement} el
 * @param {{left: number, top: number, bottom: number, width: number}} anchor viewport rect
 */
function positionFloating(el, anchor) {
  const w = el.offsetWidth;
  const h = el.offsetHeight;
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  let top = anchor.top - FLOAT_GAP - h;
  if (top < FLOAT_GAP) top = anchor.bottom + FLOAT_GAP;
  top = Math.max(FLOAT_GAP, Math.min(top, vh - h - FLOAT_GAP));
  let left = anchor.left + anchor.width / 2 - w / 2;
  left = Math.max(FLOAT_GAP, Math.min(left, vw - w - FLOAT_GAP));
  el.style.left = Math.round(left) + "px";
  el.style.top = Math.round(top) + "px";
}

/** How long a two-click confirmation waits for the second click. */
const CONFIRM_RESET_MS = 3000;

/**
 * Makes a button ask before acting: the first click swaps its label to
 * confirmLabel, a second click within 3 s runs onConfirm; otherwise it resets.
 * Used instead of window.confirm.
 * @param {HTMLButtonElement} btn
 * @param {string} confirmLabel
 * @param {() => void} onConfirm
 */
function confirmButton(btn, confirmLabel, onConfirm) {
  /** @type {ReturnType<typeof setTimeout> | null} */
  let timer = null;
  let label = "";
  const reset = () => {
    if (timer !== null) clearTimeout(timer);
    timer = null;
    btn.textContent = label;
    delete btn.dataset.confirming;
  };
  btn.addEventListener("click", () => {
    if (timer === null) {
      label = btn.textContent;
      btn.textContent = confirmLabel;
      btn.dataset.confirming = "true";
      timer = setTimeout(reset, CONFIRM_RESET_MS);
      return;
    }
    reset();
    onConfirm();
  });
}

const DISCORD_CDN = "https://cdn.discordapp.com/";
const EVE_IMAGES = "https://images.evetech.net/characters/";
const EVE_IMAGE_SIZES = [32, 64, 128, 256, 512];

/**
 * The zKillboard page of an EVE user (`eve:<characterID>`), or "" for anyone
 * else (Discord users have no character).
 * @param {unknown} id
 * @returns {string}
 */
function zkillCharacterURL(id) {
  const m = typeof id === "string" ? /^eve:([1-9][0-9]{7,9})$/.exec(id) : null;
  return m ? "https://zkillboard.com/character/" + m[1] + "/" : "";
}

/**
 * A Discord or EVE profile picture to put inside an initials avatar (`.av`), or ""
 * when there is none. Only Discord's CDN and EVE's image server are accepted. If the image fails to
 * load it is removed (see the error listener below), so the initials show.
 * @param {unknown} url
 * @param {number} [size] pixels wanted; EVE rounds up to a size it serves
 * @returns {string}
 */
function avatarImg(url, size) {
  if (typeof url !== "string") return "";
  let px = size || 64;
  if (url.startsWith(EVE_IMAGES)) {
    // EVE's image server only serves these sizes.
    px = EVE_IMAGE_SIZES.find((s) => s >= px) || 512;
  } else if (!url.startsWith(DISCORD_CDN)) {
    return "";
  }
  const src = url + (url.includes("?") ? "&" : "?") + "size=" + px;
  return '<img class="av-img" src="' + escapeHtml(src) + '" alt="" loading="lazy" decoding="async" referrerpolicy="no-referrer">';
}

if (typeof document !== "undefined" && document.addEventListener) {
  // Image errors do not bubble; listen in the capture phase for every page.
  document.addEventListener(
    "error",
    (e) => {
      const t = /** @type {any} */ (e.target);
      if (t && t.tagName === "IMG" && t.classList && t.classList.contains("av-img")) t.remove();
    },
    true,
  );
}

// EVE security colors, as the game shows them (used by the map and kill feed).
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

/** EVE inventory categories that show up in zKill's cat: label. */
const LABEL_CATEGORIES = {
  6: ["Ship", "a ship"], 18: ["Drone", "a drone"], 22: ["Deployable", "a deployable"],
  23: ["Starbase", "a starbase"], 40: ["Sovereignty", "a sovereignty structure"],
  46: ["Orbital", "an orbital"], 65: ["Structure", "a structure"], 87: ["Fighter", "a fighter"],
};
/** zKill time zone buckets. */
const LABEL_TZ = { au: "AU", eu: "EU", ru: "RU", use: "US East", usw: "US West" };
/** Labels with fixed text. */
const LABEL_FIXED = {
  solo: ["Solo", "One capsuleer got the kill alone, with no NPC help"],
  pvp: ["PvP", "At least one capsuleer was among the attackers"],
  npc: ["NPC", "Killed by NPCs only, no capsuleer attackers"],
  ganked: ["Ganked", "Highsec kill where CONCORD killed an attacker within 10 minutes"],
  padding: ["Padding", "Shuttle, corvette or rookie ship: cheap kills some capsuleers farm to pad their killboard"],
  awox: ["Awox", "Killed by a member of the victim's own corporation or alliance"],
  "loc:highsec": ["Highsec", "Happened in highsec (0.5 to 1.0)"],
  "loc:lowsec": ["Lowsec", "Happened in lowsec (0.1 to 0.4)"],
  "loc:nullsec": ["Nullsec", "Happened in nullsec (0.0 and below)"],
  "loc:w-space": ["W-space", "Happened in wormhole space"],
  "loc:abyssal": ["Abyssal", "Happened in Abyssal Deadspace"],
  "loc:drifter": ["Drifter space", "Happened in a Drifter wormhole system"],
  "loc:pochven": ["Pochven", "Happened in Pochven"],
};

/**
 * labelInfo turns a zKillboard label such as "tz:au" or "#:5+" into short
 * text for a chip and a sentence for its tooltip. Labels it doesn't know
 * keep their raw text.
 * @param {string} label
 * @returns {{text: string, desc: string}}
 */
function labelInfo(label) {
  const l = String(label || "").toLowerCase();
  /** @type {(map: object, key: string) => any} own value only, never one from Object.prototype */
  const own = (map, key) => (Object.prototype.hasOwnProperty.call(map, key) ? /** @type {any} */ (map)[key] : undefined);
  const fixed = own(LABEL_FIXED, l);
  if (fixed) return { text: fixed[0], desc: fixed[1] };
  let m;
  if ((m = /^tz:(.+)$/.exec(l))) {
    const tz = own(LABEL_TZ, m[1]) || m[1].toUpperCase();
    return { text: tz + " TZ", desc: "Happened during " + tz + " prime time" };
  }
  if ((m = /^cat:(\d+)$/.exec(l))) {
    const cat = own(LABEL_CATEGORIES, m[1]);
    return cat
      ? { text: cat[0], desc: "The victim was " + cat[1] + " (item category " + m[1] + ")" }
      : { text: "Category " + m[1], desc: "The victim was in item category " + m[1] };
  }
  if ((m = /^#:(\d+)(\+?)$/.exec(l))) {
    const n = m[1] + m[2];
    const one = n === "1";
    return { text: n + (one ? " attacker" : " attackers"), desc: one ? "Exactly one attacker on the killmail" : m[1] + " or more attackers on the killmail" };
  }
  if ((m = /^isk:under(\d+[kmbt])$/.exec(l))) {
    const v = m[1].toUpperCase();
    return { text: "< " + v + " ISK", desc: "Worth less than " + v + " ISK" };
  }
  if ((m = /^isk:(\d+[kmbt])\+$/.exec(l))) {
    const v = m[1].toUpperCase();
    return { text: v + "+ ISK", desc: "Worth " + v + " ISK or more" };
  }
  if ((m = /^fw:(.+)$/.exec(l))) {
    const f = m[1].charAt(0).toUpperCase() + m[1].slice(1);
    return { text: "FW " + f, desc: "Faction warfare kill involving the " + f + " militia" };
  }
  return { text: String(label), desc: "zKillboard label “" + label + "”" };
}
