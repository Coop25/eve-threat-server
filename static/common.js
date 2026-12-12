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
 * Shows a status message in #notice. Where #notice is a .toast (the scan
 * page) it pops up and hides itself after a few seconds.
 * @param {string} msg @param {boolean} [isError]
 */
function notify(msg, isError) {
  const el = byId("notice");
  if (!el) return;
  el.textContent = msg;
  if (typeof el.className === "string" && /\btoast\b/.test(el.className)) {
    el.className = isError ? "toast bad" : "toast";
    el.hidden = !msg;
    clearTimeout(notifyTimer);
    notifyTimer = setTimeout(() => {
      el.hidden = true;
    }, isError ? 6000 : 3000);
    return;
  }
  el.className = isError ? "notice error" : "notice";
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
 * A setting that is a radio group on the scan page, or a <select> with that
 * id on the old profile page (until Task 8 removes it there).
 * @param {string} name
 * @returns {string}
 */
function choiceValue(name) {
  const radios = radioGroup(name);
  if (radios.length) {
    const on = radios.find((r) => r.checked);
    return on ? on.value : "";
  }
  const el = byId(name);
  return el ? el.value : "";
}

/** @param {string} name @param {string} value */
function setChoice(name, value) {
  const radios = radioGroup(name);
  if (radios.length) {
    for (const r of radios) r.checked = r.value === value;
    return;
  }
  const el = byId(name);
  if (el) el.value = value;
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
