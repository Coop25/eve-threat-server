// @ts-check
// Main scan screen: live threat cards for the caller's current session.
//
// The pure functions at the top (escapeHtml, formatAge, renderCard, tabTitle,
// sortCards, shouldAlert, sessionLabel) touch no DOM and are tested by
// scripts/app.test.cjs. The page wiring below them only runs on the main page.

/** How long after a stream opens its first burst of cards counts as already known (no alert). */
const SETTLE_MS = 2500;
/** How often ages ("12s ago") are refreshed. */
const AGE_TICK_MS = 5000;
const ZKILL_PREFIX = "https://zkillboard.com/";

const VERDICT_RANK = { quiet: 0, unknown: 1, caution: 2, danger: 3 };
const VERDICT_LABEL = { danger: "DANGER", caution: "CAUTION", quiet: "QUIET", unknown: "UNKNOWN" };
const LEVEL_RANK = { low: 0, unknown: 1, caution: 2, high: 3 };
const LEVEL_LABEL = { high: "HIGH", caution: "CAUTION", low: "LOW", unknown: "UNKNOWN" };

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

/**
 * Anchor to zKillboard when the server gave a zKill URL, else plain text.
 * @param {string} text
 * @param {string | undefined} url
 * @returns {string}
 */
function zkillLink(text, url) {
  if (!text) return "";
  if (typeof url === "string" && url.startsWith(ZKILL_PREFIX)) {
    return '<a href="' + escapeHtml(url) + '" target="_blank" rel="noopener noreferrer">' + escapeHtml(text) + "</a>";
  }
  return escapeHtml(text);
}

/** @param {any} card */
function verdictOf(card) {
  const v = card && card.result && card.result.verdict;
  return v || { level: "unknown", headline: "", driving: [], reasons: [], coverage_warning: "" };
}

/**
 * Who scanned, as shown in the card header.
 * @param {any} scan
 * @param {string} [meId]
 */
function scannedBy(scan, meId) {
  if (!scan) return "";
  if (meId && scan.submitted_by === meId) return "you";
  return scan.scanner_character || scan.submitted_by_name || "";
}

/** @param {any} card */
function securityText(card) {
  if (!card || card.space === "unknown" || !card.space) return "";
  if (card.space === "wormhole") return "wormhole";
  return Number(card.security).toFixed(1) + " " + card.space;
}

/**
 * HTML for one system card. `card` is the server's card plus an optional
 * client-side `scan` (who/when) and `flash` (rows changed for the worse).
 * @param {any} card
 * @param {{ now?: number, meId?: string }} [opts]
 * @returns {string}
 */
function renderCard(card, opts) {
  const now = opts && opts.now;
  const verdict = verdictOf(card);
  const level = Object.prototype.hasOwnProperty.call(VERDICT_RANK, verdict.level) ? verdict.level : "unknown";
  const driving = new Set(verdict.driving || []);
  const rows = (card.rows || []).slice().sort(compareRows);

  const sysName = card.system_name || (card.system_id ? "System " + card.system_id : "Unknown system");
  const sec = securityText(card);
  const by = scannedBy(card.scan, opts && opts.meId);
  const created = card.scan && card.scan.created_at;
  let head = '<h2 class="sys">' + escapeHtml(sysName) + (sec ? ' <span class="sec">(' + escapeHtml(sec) + ")</span>" : "") + "</h2>";
  if (by) head += '<span class="by"> · scanned by ' + escapeHtml(by) + "</span>";
  if (created) {
    head += ' · <time class="age" data-age="' + escapeHtml(created) + '" datetime="' + escapeHtml(created) + '">' +
      escapeHtml(formatAge(created, now)) + "</time>";
  }

  let html = '<article class="card level-' + level + '" data-system="' + escapeHtml(card.system_id) + '">';
  html += '<header class="card-head">' + head + "</header>";
  html += '<div class="verdict verdict-' + level + '" role="status"><span class="badge">' + VERDICT_LABEL[level] + "</span>" +
    '<span class="headline">' + escapeHtml(verdict.headline) + "</span></div>";

  const drivers = (card.rows || []).filter((r) => driving.has(r.character_id)).map((r) => r.name);
  if (drivers.length || (verdict.reasons || []).length) {
    html += '<div class="why">';
    if (drivers.length) html += '<p class="drivers">Driving: ' + drivers.map(escapeHtml).join(", ") + "</p>";
    if ((verdict.reasons || []).length) {
      html += '<ul class="reasons">' + verdict.reasons.map((r) => "<li>" + escapeHtml(r) + "</li>").join("") + "</ul>";
    }
    html += "</div>";
  }
  if (verdict.coverage_warning) {
    html += '<p class="coverage" role="alert"><span class="warn" aria-hidden="true">⚠</span> ' + escapeHtml(verdict.coverage_warning) + "</p>";
  }

  if (rows.length) {
    html += '<div class="table-wrap"><table class="pilots"><thead><tr><th>Pilot</th><th>Corp / Alliance</th>' +
      '<th class="num">Kills</th><th class="num">Ganks</th><th>Last kill</th><th>Threat</th></tr></thead><tbody>';
    for (const r of rows) html += renderRow(r, card.flash && driving.has(r.character_id), now);
    html += "</tbody></table></div>";
  }
  if ((card.unresolved || []).length) {
    html += '<p class="unresolved"><strong>Unresolved (not found, not safe):</strong> ' +
      card.unresolved.map(escapeHtml).join(", ") + "</p>";
  }
  return html + "</article>";
}

/**
 * @param {any} a
 * @param {any} b
 */
function compareRows(a, b) {
  const la = LEVEL_RANK[a.level] ?? 1;
  const lb = LEVEL_RANK[b.level] ?? 1;
  if (la !== lb) return lb - la;
  return (b.score || 0) - (a.score || 0);
}

/**
 * @param {any} r
 * @param {boolean} flash
 * @param {number | undefined} now
 */
function renderRow(r, flash, now) {
  const level = Object.prototype.hasOwnProperty.call(LEVEL_RANK, r.level) ? r.level : "unknown";
  const orgs = [];
  if (r.corp_name) orgs.push(zkillLink(r.corp_name, r.corp_zkill_url));
  if (r.alliance_name) orgs.push(zkillLink(r.alliance_name, r.alliance_zkill_url));
  const tags = [];
  if (r.hunter) tags.push("hunter");
  if (r.ganker) tags.push("ganker");
  const name = r.resolved === false ? escapeHtml(r.name) + ' <span class="tag">unresolved</span>' : zkillLink(r.name, r.zkill_url);
  return '<tr class="row-' + level + (flash ? " flash" : "") + '">' +
    '<td class="pilot">' + name + "</td>" +
    '<td class="orgs">' + (orgs.join(" / ") || "—") + "</td>" +
    '<td class="num">' + escapeHtml(r.kills ?? 0) + "</td>" +
    '<td class="num">' + escapeHtml(r.ganks ?? 0) + "</td>" +
    "<td>" + (r.last_kill ? '<time class="age" data-age="' + escapeHtml(r.last_kill) + '">' + escapeHtml(formatAge(r.last_kill, now)) + "</time>" : "none in window") + "</td>" +
    '<td><span class="level level-' + level + '">' + LEVEL_LABEL[level] + "</span>" +
    (tags.length ? ' <span class="tag">' + escapeHtml(tags.join(", ")) + "</span>" : "") + "</td></tr>";
}

/**
 * Newest scan first; cards without a scan time sort last. Does not mutate.
 * @param {any[]} cards
 * @returns {any[]}
 */
function sortCards(cards) {
  /** @param {any} c */
  const at = (c) => {
    const t = c && c.scan && c.scan.created_at ? new Date(c.scan.created_at).getTime() : NaN;
    return Number.isNaN(t) ? -Infinity : t;
  };
  return cards.slice().sort((a, b) => {
    const d = at(b) - at(a);
    if (d !== 0 && !Number.isNaN(d)) return d;
    return (a.system_id || 0) - (b.system_id || 0);
  });
}

/**
 * Tab title from the worst verdict across the cards, e.g. "⚠ 2 HIGH · Tama".
 * @param {any[]} cards
 * @returns {string}
 */
function tabTitle(cards) {
  if (!cards || cards.length === 0) return "eve-threat-server";
  let worst = null;
  let worstRank = -1;
  for (const c of cards) {
    const rank = VERDICT_RANK[verdictOf(c).level] ?? 1;
    if (rank > worstRank) {
      worst = c;
      worstRank = rank;
    }
  }
  const verdict = verdictOf(worst);
  const sys = worst.system_name || "Unknown system";
  switch (verdict.level) {
    case "danger": {
      const high = ((worst.rows || []).filter((r) => r.level === "high")).length;
      const n = (verdict.driving || []).length || high;
      return "⚠ " + n + " HIGH · " + sys;
    }
    case "caution":
      return "Caution · " + sys;
    case "quiet":
      return "Quiet · " + sys;
    default:
      return "Unknown · " + sys;
  }
}

/**
 * Whether the alert sound should play for a card event: a new danger card, or
 * a card whose verdict was raised to danger, with the sound enabled.
 * @param {{ card?: any, raised?: boolean, isNew?: boolean }} event
 * @param {{ alert_sound?: boolean } | null | undefined} settings
 * @returns {boolean}
 */
function shouldAlert(event, settings) {
  if (!settings || !settings.alert_sound || !event || !event.card) return false;
  if (verdictOf(event.card).level !== "danger") return false;
  return Boolean(event.isNew || event.raised);
}

/**
 * The session bar's label: always says which session you are in.
 * @param {{ shared?: boolean, is_owner?: boolean, owner_name?: string, member_count?: number } | null} cur
 * @returns {string}
 */
function sessionLabel(cur) {
  if (!cur) return "Loading session…";
  if (!cur.shared) return "Personal session";
  const owner = (cur.owner_name || "unknown") + (cur.is_owner ? " (you)" : "");
  const n = cur.member_count || 0;
  return "Channel (owner: " + owner + ") · " + n + " member" + (n === 1 ? "" : "s");
}

// ---------------------------------------------------------------------------
// Page wiring. Runs only on the main page (body[data-page="main"]).

/** @returns {any} */
function byId(id) {
  return document.getElementById(id);
}

const state = {
  /** @type {Map<number, any>} */
  cards: new Map(),
  /** @type {any} */
  me: null,
  /** @type {any} */
  session: null,
  /** @type {any} */
  settings: null,
  /** @type {EventSource | null} */
  es: null,
  settleUntil: 0,
  /** @type {AudioContext | null} */
  audio: null,
  /** @type {any} */
  retryTimer: null,
};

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

function renderCards() {
  const list = sortCards([...state.cards.values()]);
  const box = byId("cards");
  box.innerHTML = list.map((c) => renderCard(c, { meId: state.me && state.me.user.id })).join("");
  byId("empty").hidden = list.length > 0;
  document.title = tabTitle(list);
  for (const c of list) c.flash = false;
}

function tickAges() {
  const now = Date.now();
  for (const el of document.querySelectorAll("time.age[data-age]")) {
    el.textContent = formatAge(el.getAttribute("data-age"), now);
  }
}

function renderSession() {
  const cur = state.session;
  byId("session-label").textContent = sessionLabel(cur);
  const shared = Boolean(cur && cur.shared);
  byId("session-bar").classList.toggle("channel", shared);
  byId("share").hidden = !cur || shared;
  byId("leave").hidden = !shared;
  byId("end").hidden = !(shared && cur.is_owner);
  byId("members").textContent = shared && cur.is_owner && cur.members.length
    ? "In channel: " + cur.members.map((/** @type {any} */ m) => m.username || m.user_id).join(", ")
    : "";
  if (!shared) byId("share-panel").hidden = true;
}

async function loadSession() {
  try {
    state.session = await api("/api/sessions/current");
    renderSession();
  } catch (e) {
    notify("Could not load the session: " + /** @type {Error} */ (e).message, true);
  }
}

function beep() {
  const ctx = state.audio;
  if (!ctx) return;
  try {
    if (ctx.state === "suspended") void ctx.resume();
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();
    osc.type = "square";
    osc.frequency.value = 880;
    gain.gain.setValueAtTime(0.15, ctx.currentTime);
    gain.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.5);
    osc.connect(gain);
    gain.connect(ctx.destination);
    osc.start();
    osc.stop(ctx.currentTime + 0.5);
  } catch {
    // Audio is a nicety; ignore failures.
  }
}

/** Browsers only allow audio after a gesture; prepare it on the first one. */
function armAudio() {
  if (state.audio) return;
  const Ctor = window.AudioContext || /** @type {any} */ (window).webkitAudioContext;
  if (Ctor) state.audio = new Ctor();
}

/** @param {string} data */
function onCardEvent(data) {
  let ev;
  try {
    ev = JSON.parse(data);
  } catch {
    return;
  }
  if (!ev || !ev.card) return;
  const isNew = !state.cards.has(ev.system_id) && Date.now() > state.settleUntil;
  const card = Object.assign({}, ev.card, { scan: ev.scan || null, flash: Boolean(ev.raised) });
  state.cards.set(ev.system_id, card);
  renderCards();
  if (shouldAlert({ card, raised: Boolean(ev.raised) && Date.now() > state.settleUntil, isNew }, state.settings)) beep();
}

/** @param {string} data */
function onExpiredEvent(data) {
  try {
    state.cards.delete(JSON.parse(data).system_id);
  } catch {
    return;
  }
  renderCards();
}

function setConnection(text, ok) {
  const el = byId("conn");
  el.textContent = text;
  el.className = ok ? "conn ok" : "conn bad";
}

function connect() {
  if (state.es) state.es.close();
  clearTimeout(state.retryTimer);
  const es = new EventSource("/api/stream");
  state.es = es;
  es.addEventListener("open", () => {
    // The server resends every live card; start from a clean slate so cards
    // that expired or belong to the old session do not linger.
    state.cards.clear();
    state.settleUntil = Date.now() + SETTLE_MS;
    renderCards();
    setConnection("● Live", true);
    void loadSession();
  });
  es.addEventListener("card", (e) => onCardEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("card_expired", (e) => onExpiredEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("session_changed", () => void loadSession());
  es.addEventListener("error", () => {
    if (state.es !== es) return;
    setConnection("○ Reconnecting…", false);
    if (es.readyState === EventSource.CLOSED) {
      // The browser gave up (for example a 401 or 403): check who we are, then retry.
      state.retryTimer = setTimeout(async () => {
        try {
          await api("/api/me");
        } catch (err) {
          if (/** @type {any} */ (err).status === 403) window.location.href = "/access-needed";
        }
        connect();
      }, 5000);
    }
  });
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

async function saveSettings() {
  try {
    state.settings = await api("/api/me/settings", { method: "PUT", body: JSON.stringify(readSettingsForm()) });
    notify("Settings saved.");
    // The server scores a stream with the settings it opened with: reopen it.
    connect();
  } catch (e) {
    notify("Settings not saved: " + /** @type {Error} */ (e).message, true);
    if (state.settings) fillSettingsForm(state.settings);
  }
}

async function submitScan() {
  const text = byId("paste").value;
  if (!text.trim()) {
    notify("Paste the local list first.", true);
    return;
  }
  byId("scan").disabled = true;
  try {
    await api("/api/scans", { method: "POST", body: JSON.stringify({ text, system: byId("system").value.trim() }) });
    byId("paste").value = "";
    notify("Scan submitted.");
  } catch (e) {
    notify(/** @type {Error} */ (e).message, true);
  } finally {
    byId("scan").disabled = false;
  }
}

let systemTimer = 0;
function suggestSystems() {
  clearTimeout(systemTimer);
  systemTimer = setTimeout(async () => {
    const q = byId("system").value.trim();
    if (q.length < 2) return;
    try {
      const found = await api("/api/systems?q=" + encodeURIComponent(q));
      byId("system-options").innerHTML = (found || [])
        .map((/** @type {any} */ s) => '<option value="' + escapeHtml(s.name) + '">' + escapeHtml(s.security.toFixed(1)) + "</option>")
        .join("");
    } catch {
      // Suggestions are optional.
    }
  }, 200);
}

async function share() {
  try {
    const out = await api("/api/sessions/share", { method: "POST", body: "{}" });
    byId("share-url").value = out.share_url;
    byId("share-panel").hidden = false;
    byId("share-url").select();
    await loadSession();
  } catch (e) {
    notify("Could not share: " + /** @type {Error} */ (e).message, true);
  }
}

async function copyShare() {
  const input = byId("share-url");
  input.select();
  try {
    await navigator.clipboard.writeText(input.value);
    notify("Link copied.");
  } catch {
    notify("Press Ctrl+C to copy the selected link.");
  }
}

async function leave() {
  try {
    await api("/api/sessions/leave", { method: "POST", body: "{}" });
    await loadSession();
  } catch (e) {
    notify("Could not leave: " + /** @type {Error} */ (e).message, true);
  }
}

async function endChannel() {
  if (!state.session || !window.confirm("End this channel for everyone in it?")) return;
  try {
    await api("/api/sessions/" + encodeURIComponent(state.session.session) + "/end", { method: "POST", body: "{}" });
    await loadSession();
  } catch (e) {
    notify("Could not end the channel: " + /** @type {Error} */ (e).message, true);
  }
}

async function start() {
  document.addEventListener("click", armAudio, { once: true });
  document.addEventListener("keydown", armAudio, { once: true });
  byId("share").addEventListener("click", () => void share());
  byId("copy-share").addEventListener("click", () => void copyShare());
  byId("leave").addEventListener("click", () => void leave());
  byId("end").addEventListener("click", () => void endChannel());
  byId("settings").addEventListener("change", () => void saveSettings());
  byId("scan-form").addEventListener("submit", (e) => {
    e.preventDefault();
    void submitScan();
  });
  byId("paste").addEventListener("keydown", (/** @type {KeyboardEvent} */ e) => {
    if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) {
      e.preventDefault();
      void submitScan();
    }
  });
  byId("system").addEventListener("input", suggestSystems);
  setInterval(tickAges, AGE_TICK_MS);

  try {
    state.me = await api("/api/me");
    byId("who").textContent = state.me.user.username;
    state.settings = await api("/api/me/settings");
    fillSettingsForm(state.settings);
  } catch (e) {
    notify("Could not load your account: " + /** @type {Error} */ (e).message, true);
  }
  connect();
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "main") {
  void start();
}
