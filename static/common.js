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

/** @param {string} msg @param {boolean} [isError] */
function notify(msg, isError) {
  const el = byId("notice");
  el.textContent = msg;
  el.className = isError ? "notice error" : "notice";
}

/** @returns {any} */
function readSettingsForm() {
  return {
    window: byId("window").value,
    space_filter: byId("space").value,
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
  byId("window").value = s.window;
  byId("space").value = s.space_filter;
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
