// @ts-check
// Main scan screen: live threat cards for the caller's current session.
//
// The pure functions at the top (renderCard, tabTitle,
// sortCards, shouldAlert, sessionLabel) touch no DOM and are tested by
// scripts/app.test.cjs. Shared helpers (escapeHtml, api, notify, ...) live in
// common.js. The page wiring below them only runs on the main page.

/** How long after a stream opens its first burst of cards counts as already known (no alert). */
const SETTLE_MS = 2500;
/** How often ages ("12s ago") are refreshed. */
const AGE_TICK_MS = 5000;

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
    for (const r of rows) html += renderCardRow(r, card.flash && driving.has(r.character_id), now);
    html += "</tbody></table></div>";
  }
  if ((card.unresolved || []).length) {
    html += '<p class="unresolved"><strong>Unresolved (not found, not safe):</strong> ' +
      card.unresolved.map(escapeHtml).join(", ") + "</p>";
  }
  return html + "</article>";
}

/**
 * @param {any} r
 * @param {boolean} flash
 * @param {number | undefined} now
 */
function renderCardRow(r, flash, now) {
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
// Sidebar: session block and desktop indicator (pure, tested).

/** A desktop token used this recently means the desktop app is running. */
const DESKTOP_RECENT_MS = 10 * 60 * 1000;
/** How often the desktop indicator re-reads the tokens. */
const DESKTOP_POLL_MS = 60 * 1000;
/** Member avatars cycle through this many token colors (.av-0 … .av-7). */
const AVATAR_COLORS = 8;
/** How long the Copy button says "Copied". */
const COPIED_MS = 1600;

const LINK_ICON = '<svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><path d="M6.5 9.5l3-3M7 4.5l1.3-1.3a2.6 2.6 0 013.6 3.6L10.6 8M9 11.5l-1.3 1.3a2.6 2.6 0 01-3.6-3.6L5.4 8" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>';
const PEOPLE_ICON = '<svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><circle cx="5" cy="6" r="2.2" fill="none" stroke="currentColor" stroke-width="1.5"/><circle cx="11" cy="6" r="2.2" fill="none" stroke="currentColor" stroke-width="1.5"/><path d="M1.5 13c.6-2 2-3 3.5-3s2.9 1 3.5 3M7.5 13c.6-2 2-3 3.5-3s2.9 1 3.5 3" fill="none" stroke="currentColor" stroke-width="1.5"/></svg>';

/**
 * "on" when any of the user's desktop tokens was used in the last 10 minutes.
 * @param {any[] | null | undefined} tokens GET /api/tokens `tokens`
 * @param {number} now epoch ms
 * @returns {"on" | "off"}
 */
function desktopState(tokens, now) {
  for (const t of tokens || []) {
    const at = t && t.last_used_at ? Date.parse(t.last_used_at) : NaN;
    if (!Number.isNaN(at) && now - at <= DESKTOP_RECENT_MS) return "on";
  }
  return "off";
}

/** @param {string} name */
function initials(name) {
  const letters = String(name || "").replace(/[^A-Za-z0-9]/g, "");
  return (letters.slice(0, 2) || "?").toUpperCase();
}

/**
 * One member chip; the viewer's own chip is marked owner (only the owner
 * gets the member list).
 * @param {any} m {user_id, username}
 * @param {number} i
 * @param {string} meId
 */
function memberChip(m, i, meId) {
  const name = (m && (m.username || m.user_id)) || "unknown";
  return '<li><span class="av av-' + (i % AVATAR_COLORS) + '" aria-hidden="true">' + escapeHtml(initials(name)) + "</span>" +
    escapeHtml(name) + (m && m.user_id === meId ? ' <span class="own">owner</span>' : "") + "</li>";
}

/**
 * The sidebar's session block for GET /api/sessions/current. The #conn
 * status in its header is filled in by the page.
 * @param {any} cur
 * @param {string} meId
 * @returns {string}
 */
function renderSessionBlock(cur, meId) {
  const live = '<span class="live bad" id="conn" role="status">Connecting…</span>';
  if (!cur) {
    return '<section class="block" id="session" aria-label="Session"><div class="block-h"><span>Session</span>' + live + "</div>" +
      '<div class="block-b"><p class="ch-sub">Loading session…</p></div></section>';
  }
  if (!cur.shared) {
    return '<section class="block" id="session" aria-labelledby="ps-title">' +
      '<div class="block-h"><span>Personal session</span>' + live + "</div>" +
      '<div class="block-b"><h2 class="ch-name" id="ps-title">Just you</h2>' +
      '<p class="ch-sub">Scans are visible only to you.</p>' +
      '<button class="btn btn-primary btn-block" id="share" type="button">' + PEOPLE_ICON + "Share as channel</button>" +
      '<p class="personal-note">Turns this session into a channel you own. You get an invite link; everyone who joins sees each other\'s scans live.</p>' +
      "</div></section>";
  }
  const n = Number(cur.member_count) || 0;
  const count = "<b>" + n + "</b> member" + (n === 1 ? "" : "s");
  const owner = escapeHtml(cur.owner_name || "Unknown");
  const sub = cur.is_owner ? "You own this channel · " + count : "Owner: " + owner + " · " + count;
  const members = cur.is_owner && (cur.members || []).length
    ? '<ul class="members" id="members" aria-label="Members">' +
      cur.members.map((/** @type {any} */ m, /** @type {number} */ i) => memberChip(m, i, meId)).join("") + "</ul>"
    : "";
  return '<section class="block session" id="session" aria-labelledby="ch-title">' +
    '<div class="block-h"><span>Channel</span>' + live + "</div>" +
    '<div class="block-b"><h2 class="ch-name" id="ch-title">' + owner + "'s channel</h2>" +
    '<p class="ch-sub">' + sub + "</p>" + members +
    '<button class="btn btn-primary btn-block" id="invite" type="button" aria-expanded="false" aria-controls="invite-panel">' +
    LINK_ICON + "Invite to channel</button>" +
    '<div class="invite-panel" id="invite-panel" hidden>' +
    "<p>Anyone with lookup access who opens this link joins the channel.</p>" +
    '<div class="copy-row"><label class="sr" for="share-url">Channel link</label>' +
    '<input id="share-url" type="text" readonly value="' + escapeHtml(cur.share_url || "") + '">' +
    '<button class="btn" id="copy-share" type="button">Copy</button></div></div>' +
    '<div class="sess-actions"><button class="btn btn-ghost" id="leave" type="button">Leave</button>' +
    (cur.is_owner ? '<button class="btn btn-danger" id="end" type="button">End channel</button>' : "") +
    "</div></div></section>";
}

// ---------------------------------------------------------------------------
// Page wiring. Runs only on the main page (body[data-page="main"]).

const state = {
  /** @type {Map<number, any>} */
  cards: new Map(),
  /** @type {any} */
  me: null,
  /** @type {any} */
  session: null,
  /** JSON of the session last rendered, so an unchanged reload keeps focus. */
  sessionKey: "",
  /** @type {any} */
  settings: null,
  /** @type {EventSource | null} */
  es: null,
  settleUntil: 0,
  /** @type {AudioContext | null} */
  audio: null,
  /** @type {any} */
  retryTimer: null,
  conn: { text: "Connecting…", ok: false },
  inviteOpen: false,
  membersOpen: false,
};

// The old card list is gone from the page until Task 7 renders the systems
// column and the detail; keep the cards and the tab title, render nothing.
function renderCards() {
  const list = sortCards([...state.cards.values()]);
  const box = byId("cards");
  if (box) box.innerHTML = list.map((c) => renderCard(c, { meId: state.me && state.me.user.id })).join("");
  document.title = tabTitle(list);
  for (const c of list) c.flash = false;
}

function tickAges() {
  const now = Date.now();
  for (const el of document.querySelectorAll("time.age[data-age]")) {
    el.textContent = formatAge(el.getAttribute("data-age"), now);
  }
}

/**
 * Member chips fill at most three rows. If they need more, chips past row
 * three are hidden and the last visible slot is "+N more", with N grown until
 * that chip itself stays on row three. Open: the same three-row box scrolls
 * and shows everyone plus "Show less".
 * @param {HTMLElement} ul
 * @param {boolean} open
 */
function layoutMembers(ul, open) {
  for (const extra of Array.from(ul.querySelectorAll("li.more-chip"))) extra.remove();
  const items = /** @type {HTMLElement[]} */ (Array.from(ul.children));
  for (const li of items) li.hidden = false;
  ul.classList.remove("expanded");
  /** @type {number[]} */
  const tops = [];
  for (const li of items) if (!tops.includes(li.offsetTop)) tops.push(li.offsetTop);
  if (tops.length <= 3) return;
  if (open) {
    ul.classList.add("expanded");
    ul.insertAdjacentHTML("beforeend", '<li class="more-chip"><button type="button" data-mem="less">Show less</button></li>');
    return;
  }
  ul.scrollTop = 0;
  const limit = tops[2];
  let hidden = 0;
  for (const li of items) {
    if (li.offsetTop > limit) {
      li.hidden = true;
      hidden++;
    }
  }
  ul.insertAdjacentHTML("beforeend", '<li class="more-chip"><button type="button" data-mem="more"></button></li>');
  const more = /** @type {HTMLElement} */ (ul.lastElementChild);
  const btn = /** @type {HTMLElement} */ (more.firstElementChild);
  const visible = items.filter((li) => !li.hidden);
  const label = () => {
    btn.textContent = "+" + hidden + " more";
  };
  label();
  while (more.offsetTop > limit && visible.length) {
    /** @type {HTMLElement} */ (visible.pop()).hidden = true;
    hidden++;
    label();
  }
}

function relayoutMembers() {
  const ul = byId("members");
  if (ul && !state.membersOpen) layoutMembers(ul, false);
}

function applyConnection() {
  const el = byId("conn");
  if (!el) return;
  el.textContent = state.conn.text;
  el.className = state.conn.ok ? "live" : "live bad";
}

/** @param {boolean} open */
function setInviteOpen(open) {
  const panel = byId("invite-panel");
  const btn = byId("invite");
  state.inviteOpen = Boolean(open && panel);
  if (!panel || !btn) return;
  panel.hidden = !state.inviteOpen;
  btn.setAttribute("aria-expanded", String(state.inviteOpen));
}

function renderSession() {
  const cur = state.session;
  const shared = Boolean(cur && cur.shared);
  byId("scan-dest").textContent = shared ? "Shared to channel" : "Personal";
  const key = JSON.stringify(cur);
  if (key === state.sessionKey) return;
  state.sessionKey = key;
  byId("session-box").innerHTML = renderSessionBlock(cur, state.me ? state.me.user.id : "");
  applyConnection();
  setInviteOpen(state.inviteOpen);
  const end = byId("end");
  if (end) confirmButton(end, "Click again to end", () => void endChannel());
  const ul = byId("members");
  if (ul) layoutMembers(ul, state.membersOpen);
}

async function loadSession() {
  try {
    state.session = await api("/api/sessions/current");
    renderSession();
  } catch (e) {
    notify("Could not load the session: " + /** @type {Error} */ (e).message, true);
  }
}

/** @param {"on" | "off"} s */
function renderDesktop(s) {
  byId("desktop").innerHTML = s === "on"
    ? '<span class="live">Desktop app</span>'
    : '<a class="desk-off" href="/profile" title="No desktop token used in the last 10 minutes. Set it up on your profile.">No desktop app</a>';
}

async function pollDesktop() {
  /** @type {"on" | "off"} */
  let s = "off";
  try {
    const out = await api("/api/tokens");
    s = desktopState(out && out.tokens, Date.now());
  } catch {
    // The indicator is a hint; treat errors as no desktop app.
  }
  renderDesktop(s);
}

/** Places a .tip's popup next to its button; the popup is position: fixed so no column clips it. */
function wireTips() {
  for (const tip of Array.from(document.querySelectorAll(".tip"))) {
    const place = () => {
      const btn = tip.querySelector(".tip-btn");
      const pop = /** @type {HTMLElement | null} */ (tip.querySelector(".tip-pop"));
      if (btn && pop) positionFloating(pop, btn.getBoundingClientRect());
    };
    tip.addEventListener("mouseenter", place);
    tip.addEventListener("focusin", place);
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

/** @param {string} text @param {boolean} ok */
function setConnection(text, ok) {
  state.conn = { text, ok };
  applyConnection();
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
    setConnection("Live", true);
    void loadSession();
  });
  es.addEventListener("card", (e) => onCardEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("card_expired", (e) => onExpiredEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("session_changed", () => void loadSession());
  es.addEventListener("error", () => {
    if (state.es !== es) return;
    setConnection("Reconnecting…", false);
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
    await api("/api/sessions/share", { method: "POST", body: "{}" });
    // Open the invite link right away: that is what sharing is for.
    state.inviteOpen = true;
    state.sessionKey = "";
    await loadSession();
    const input = byId("share-url");
    if (input) input.select();
  } catch (e) {
    notify("Could not share: " + /** @type {Error} */ (e).message, true);
  }
}

/** @param {HTMLButtonElement} btn */
async function copyShare(btn) {
  const input = byId("share-url");
  input.select();
  if (await copyText(input.value)) {
    btn.textContent = "Copied";
    setTimeout(() => {
      btn.textContent = "Copy";
    }, COPIED_MS);
  } else {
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
  if (!state.session) return;
  try {
    await api("/api/sessions/" + encodeURIComponent(state.session.session) + "/end", { method: "POST", body: "{}" });
    await loadSession();
  } catch (e) {
    notify("Could not end the channel: " + /** @type {Error} */ (e).message, true);
  }
}

/** Clicks inside the session block (it is re-rendered, so one delegated listener). @param {MouseEvent} e */
function onSessionClick(e) {
  const target = /** @type {HTMLElement} */ (e.target);
  const btn = /** @type {HTMLButtonElement | null} */ (target.closest("button"));
  if (!btn) return;
  if (btn.id === "share") void share();
  else if (btn.id === "invite") {
    setInviteOpen(!state.inviteOpen);
    if (state.inviteOpen) byId("share-url").select();
  } else if (btn.id === "copy-share") void copyShare(btn);
  else if (btn.id === "leave") void leave();
  else if (btn.dataset.mem) {
    const ul = byId("members");
    state.membersOpen = btn.dataset.mem === "more";
    layoutMembers(ul, state.membersOpen);
    if (!state.membersOpen) ul.scrollTop = 0;
    const again = ul.querySelector("[data-mem]");
    if (again) again.focus();
  }
}

async function start() {
  document.addEventListener("click", armAudio, { once: true });
  document.addEventListener("keydown", armAudio, { once: true });
  renderSession();
  byId("session-box").addEventListener("click", onSessionClick);
  byId("settings").addEventListener("change", () => void saveSettings());
  byId("settings").addEventListener("submit", (/** @type {Event} */ e) => e.preventDefault());
  byId("scan-form").addEventListener("submit", (/** @type {Event} */ e) => {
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
  wireTips();
  window.addEventListener("resize", relayoutMembers);
  if (document.fonts) void document.fonts.ready.then(relayoutMembers);
  setInterval(tickAges, AGE_TICK_MS);
  renderDesktop("off");
  void pollDesktop();
  setInterval(() => void pollDesktop(), DESKTOP_POLL_MS);

  try {
    state.me = await api("/api/me");
    byId("who").textContent = state.me.user.username;
    byId("admin-link").hidden = !state.me.permissions.can_manage_users;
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
