// @ts-check
// Main scan screen: the sidebar, the live systems and the selected system's
// detail for the caller's current session.
//
// The pure functions at the top (tabTitle, alertReason, desktopState,
// renderSessionBlock) touch no DOM and are tested by scripts/app.test.cjs.
// The HTML builders for tiles and the detail live in scan-render.js, the
// order/selection/raised helpers in scan-state.js, and shared helpers
// (escapeHtml, api, notify, ...) in common.js. The page wiring below only
// runs on the main page; the stream handlers (onCardStartEvent,
// onCardRowsEvent, onCardDoneEvent, onScanFailedEvent, onCardEvent,
// onExpiredEvent, onStreamOpen) only touch `state` and call renderAll, so
// tests drive them. The card merges live in scan-stream.js.

/** How long after a stream opens its first burst of cards counts as already known (no alert). */
const SETTLE_MS = 2500;
/** A list change made elsewhere reopens the stream within this spread, so a server list edit does not rescore every page at once. */
const LISTS_JITTER_MS = 3000;
/** A list change this page made within this long reopens at once. */
const LISTS_OWN_EDIT_MS = 5000;
/** How often ages ("12s ago") are refreshed. */
const AGE_TICK_MS = 5000;
/** A scan's progress with no news for this long is dropped (its card never came). */
const PROGRESS_STALE_MS = 60 * 1000;
/** How long the corner says a scan is done, so a quick scan is still noticed. */
const SCAN_DONE_MS = 2500;
/** How long a danger alert stays in the corner unless opened or dismissed first. */
const DANGER_ALERT_MS = 30 * 1000;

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
      // A re-scan's floored verdict may name nobody: count the high rows, or
      // just say danger.
      const high = ((worst.rows || []).filter((r) => r.level === "high")).length;
      const n = (verdict.driving || []).length || high;
      return n ? "⚠ " + n + " HIGH · " + sys : "⚠ DANGER · " + sys;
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
 * Why a card snapshot alerts: "arrival" (a High capsuleer arrived since the
 * previous scan, whatever the verdict; the caller decides it is the first
 * sight of them in that scan), "danger" (a new danger card), "raised" (raised
 * to danger), or "" for no alert. Batches use batchAlert (scan-stream.js).
 * @param {{ card?: any, raised?: boolean, isNew?: boolean, arrival?: boolean }} event
 * @returns {"arrival" | "danger" | "raised" | ""}
 */
function alertReason(event) {
  if (!event || !event.card) return "";
  if (event.arrival) return "arrival";
  if (verdictOf(event.card).level !== "danger") return "";
  if (event.isNew) return "danger";
  if (event.raised) return "raised";
  return "";
}

/**
 * Capsuleers at High threat who arrived since the previous scan of the
 * system, on a card the server compared.
 * @param {any} card
 * @returns {any[]}
 */
function dangerousArrivals(card) {
  if (!card) return [];
  const arrived = arrivedSet(card);
  if (!arrived.size) return [];
  return (card.rows || []).filter((/** @type {any} */ r) => r.level === "high" && arrived.has(String(r.name).toLowerCase()));
}

// ---------------------------------------------------------------------------
// Desktop notifications. Browser permission is per browser, so the switch is
// kept in localStorage, not with the account's settings.

/** localStorage key: "1" when this browser should show desktop notifications. */
const NOTIFY_KEY = "ets.notify";
/** Names a notification lists before "+N". */
const NOTIFY_NAMES = 3;

/** Whether this browser has desktop notifications switched on. */
function notifyEnabled() {
  try {
    return typeof localStorage !== "undefined" && localStorage.getItem(NOTIFY_KEY) === "1";
  } catch {
    return false;
  }
}

/**
 * Whether notifications can actually show: switched on here and still
 * allowed by the browser (the person may have revoked it since).
 */
function notifyActive() {
  return notifyEnabled() && typeof Notification !== "undefined" && Notification.permission === "granted";
}

/** @param {boolean} on */
function setNotifyEnabled(on) {
  try {
    if (on) localStorage.setItem(NOTIFY_KEY, "1");
    else localStorage.removeItem(NOTIFY_KEY);
  } catch {
    // storage unavailable: the switch just does not stick
  }
}

/**
 * Switches notifications on (asking the browser for permission) or off.
 * Resolves to the state that took effect: false when the browser has no
 * notifications or the person refused.
 * @param {boolean} on
 * @returns {Promise<boolean>}
 */
async function toggleNotify(on) {
  if (!on || typeof Notification === "undefined") {
    setNotifyEnabled(false);
    return false;
  }
  let perm = Notification.permission;
  if (perm !== "granted") {
    try {
      perm = await Notification.requestPermission();
    } catch {
      perm = "denied";
    }
  }
  setNotifyEnabled(perm === "granted");
  return perm === "granted";
}

/**
 * Title, body and tag of a card's notification: "<system> · <VERDICT>", the
 * dangerous arrivals as "Name (new)" (for an arrival) or the driving
 * capsuleers, at most NOTIFY_NAMES then "+N", else the headline. For a kill in
 * the system ("kill"), card.alert_kill and who did it.
 * @param {any} card
 * @param {string} reason from alertReason, or "kill"
 * @returns {{title: string, body: string, tag: string}}
 */
function notificationText(card, reason) {
  const v = verdictOf(card);
  const kill = reason === "kill" ? card.alert_kill : null;
  if (kill) {
    return {
      title: systemName(card) + " · KILL",
      body: (kill.ship_name || "A ship") + " destroyed by " + killersText(kill),
      tag: "ets-system-" + card.system_id,
    };
  }
  const names = reason === "arrival"
    ? dangerousArrivals(card).map((r) => String(r.name) + " (new)")
    : drivingRows(card).map((/** @type {any} */ r) => String(r.name));
  let body = names.slice(0, NOTIFY_NAMES).join(", ");
  if (names.length > NOTIFY_NAMES) body += " +" + (names.length - NOTIFY_NAMES);
  return {
    title: systemName(card) + " · " + VERDICT_LABEL[verdictKey(v.level)],
    body: body || String(v.headline || ""),
    tag: "ets-system-" + card.system_id,
  };
}

/**
 * Shows a desktop notification for an alerting card when this browser has
 * them on and allowed, and the page is out of view (hidden, or the window
 * is not focused: the game is in front). A newer notification for the same
 * system replaces the older one; clicking it brings the page forward on that
 * system.
 * @param {any} card
 * @param {string} reason from alertReason; "" shows nothing
 * @returns {Notification | null}
 */
function maybeNotify(card, reason) {
  if (!reason || !notifyActive()) return null;
  const focused = typeof document.hasFocus === "function" ? document.hasFocus() : true;
  if (!document.hidden && focused) return null;
  const t = notificationText(card, reason);
  try {
    // renotify: a newer alert for the same system pops up again instead of
    // silently replacing the one still sitting in the notification centre.
    const n = new Notification(t.title, /** @type {NotificationOptions} */ ({ body: t.body, tag: t.tag, renotify: true }));
    n.onclick = () => {
      window.focus();
      if (selectSystem(card.system_id)) showSelected(card.system_id);
      n.close();
    };
    return n;
  } catch {
    return null; // e.g. Chrome on Android wants a service worker
  }
}

// ---------------------------------------------------------------------------
// Sidebar: session block and desktop indicator (pure, tested).

/** A token that can send scans used this recently means the desktop app is running. */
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
 * "on" when any of the user's tokens that can send scans was used in the last
 * 10 minutes. A token with can_scan false belongs to another tool, not the
 * desktop app; one without the field counts as able to scan.
 * @param {any[] | null | undefined} tokens GET /api/tokens `tokens`
 * @param {number} now epoch ms
 * @returns {"on" | "off"}
 */
function desktopState(tokens, now) {
  for (const t of tokens || []) {
    if (t && t.can_scan === false) continue;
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
 * @param {any} m {user_id, username, avatar_url}
 * @param {number} i
 * @param {string} meId
 */
function memberChip(m, i, meId) {
  const name = (m && (m.username || m.user_id)) || "unknown";
  return '<li><span class="av av-' + (i % AVATAR_COLORS) + '" aria-hidden="true">' + escapeHtml(initials(name)) + avatarImg(m && m.avatar_url, 48) + "</span>" +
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

/**
 * The phone's one-line stand-in for the session block.
 * @param {any} cur GET /api/sessions/current
 * @returns {string}
 */
function phoneBarLabel(cur) {
  if (!cur) return "Loading session…";
  if (!cur.shared) return "Personal session";
  return "<b>" + escapeHtml((cur.owner_name || "Unknown") + "'s channel") + '</b> <span class="pb-n">· ' + (Number(cur.member_count) || 0) + "</span>";
}

/**
 * Whether the phone shows the paste box: as last tapped, else only with no
 * live systems to look at, or with text typed in it.
 * @param {boolean | null} choice @param {boolean} empty @param {boolean} typed
 */
function scanFoldOpen(choice, empty, typed) {
  return choice === null ? empty || typed : choice;
}

/**
 * Whether there really are no live systems. Not known while the stream is
 * still opening (settleUntil 0) or settling.
 * @param {number} cards @param {number} scans scans being scored @param {number} settleUntil @param {number} now
 */
function knownEmpty(cards, scans, settleUntil, now) {
  return !cards && !scans && settleUntil > 0 && now >= settleUntil;
}

/** Whether someone is filling in the paste box. @param {string} paste @param {string} system @param {boolean} focused */
function scanInUse(paste, system, focused) {
  return focused || paste.trim() !== "" || system.trim() !== "";
}

// ---------------------------------------------------------------------------
// Page wiring. Runs only on the main page (body[data-page="main"]).

/** localStorage key for the collapsed live-systems column. */
const COLLAPSED_KEY = "tilesCollapsed";
/** Width of the tile row's edge fade; a revealed tile clears it. */
const EDGE_FADE_PX = 32;
const CHEVRON_DOWN = '<svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true"><path d="M2 3.5 5 6.5 8 3.5" fill="none" stroke="currentColor" stroke-width="1.4"/></svg>';

/** Whether the live-systems column was left collapsed; null when never chosen or storage is unavailable. @returns {boolean | null} */
function readCollapsed() {
  try {
    const stored = typeof localStorage !== "undefined" ? localStorage.getItem(COLLAPSED_KEY) : null;
    return stored === null ? null : Boolean(stored);
  } catch {
    return null;
  }
}

/** localStorage key for the one-line verdict banner: "1" slim, "0" full, missing until chosen. */
const SLIM_KEY = "bannerSlim";

/** Whether the banner is slim: the remembered choice, else slim in kiosk mode and on phones. @param {string | null} stored @param {boolean} small */
function slimDefault(stored, small) {
  return stored === null ? small : stored === "1";
}

/** The remembered banner choice; null when never chosen or storage is unavailable. */
function readSlim() {
  try {
    return typeof localStorage !== "undefined" ? localStorage.getItem(SLIM_KEY) : null;
  } catch {
    return null;
  }
}

const state = {
  /** Live cards by system_id; each carries the event's `scan` and `raisedFrom` (trackRaised). @type {Map<number, any>} */
  cards: new Map(),
  /** The system shown in the detail. @type {number | null} */
  selected: null,
  /** The system the user clicked; wins back the selection when its card returns after a reopen. @type {number | null} */
  wanted: null,
  /** Whether the low threats were switched on or off; null until then (showsLow). @type {boolean | null} */
  showLow: null,
  /** Phone: whether the paste box was tapped open or closed; null until then (scanFoldOpen). @type {boolean | null} */
  scanOpen: null,
  /** The stream has settled without any live system. */
  noSystems: false,
  /** trackRaised memory: per system, last level per capsuleer. Never cleared on a stream reopen. @type {Map<number, any>} */
  raisedMemory: new Map(),
  /** When this page last sent a list edit (ms). */
  listEditAt: 0,
  /** Scans being scored, by system_id: {stage: "names" (scan_progress) or "scoring" (the card's scored / total), done, total}, the capsuleer count (names), whether a batch came (rows) and when the last news came (at). @type {Map<number, any>} */
  progress: new Map(),
  /** Systems that set off the danger sound and were not opened, dismissed or timed out (DANGER_ALERT_MS) yet, oldest first, with when they alerted (ms). @type {Map<number, number>} */
  alerts: new Map(),
  /** The kill each alerting system alerts for, when it is a kill and not the verdict. @type {Map<number, any>} */
  alertKills: new Map(),
  /** The changed rows of the batch each danger alert came from. @type {Map<number, any[]>} */
  alertRows: new Map(),
  /** Kills told before their system's first card came; they alert with it. @type {Map<number, any[]>} */
  earlyKills: new Map(),
  /** @type {any} */
  alertTimer: null,
  /** Per system, the alert memory of its current scan (scanAlertMemory), so batches, re-scores and a reconnect's snapshot never alert twice. Never cleared on a reopen; dropped when the card expires. @type {Map<number, {scanId: any, seen: Set<string>, danger: boolean}>} */
  scanAlerts: new Map(),
  /** Per system, the last of the user's own scans that took the selection, so its re-scores and resends never take it again. Never cleared on a reopen. @type {Map<number, any>} */
  followed: new Map(),
  /** The scan that finished last, shown for SCAN_DONE_MS. @type {{id: number, at: number} | null} */
  scanDone: null,
  /** @type {any} */
  scanDoneTimer: null,
  /** System names seen on cards, for a scanning system that has no card yet. @type {Map<number, string>} */
  systemNames: new Map(),
  /** The remembered choice, or null (tilesCollapsed). @type {boolean | null} */
  collapsed: readCollapsed(),
  /** The remembered banner choice (slimDefault). @type {string | null} */
  slim: readSlim(),
  /** The system whose Driving list is opened past its first row. @type {number | null} */
  driversOpen: null,
  /** What the detail last rendered, so unrelated card events leave it (and its scroll) alone. @type {{card: any, showLow: boolean, settings: any, progress: any} | null} */
  detailFor: null,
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
  /** Fires onSettled when a reopened stream's first burst has settled. @type {any} */
  settleTimer: null,
  conn: { text: "Connecting…", ok: false },
  inviteOpen: false,
  membersOpen: false,
};

/**
 * Picks the selected system after the cards changed: the system the user
 * clicked when it is live, else the current one while it exists, else the
 * worst. While a stream's first burst settles, the current selection only
 * counts when it is the picked system: otherwise it is the worst so far
 * (the burst arrives oldest first, so the first card would stick).
 */
function reselect() {
  const cards = [...state.cards.values()];
  let keep = state.selected;
  if (state.wanted != null && state.cards.has(state.wanted)) keep = state.wanted;
  else if (Date.now() < state.settleUntil) keep = null;
  state.selected = pickSelected(cards, keep);
}

/** Takes a system's alert down. @param {number} id */
function dropAlert(id) {
  state.alerts.delete(id);
  state.alertKills.delete(id);
  state.alertRows.delete(id);
}

/** The verdict is below danger: its alert goes, one for a kill stays. @param {number} id */
function dropDangerAlert(id) {
  if (!state.alertKills.has(id)) dropAlert(id);
}

/**
 * The user picked a system: show it, and keep it picked across reopens.
 * @param {number} id
 * @returns {boolean} false when that system is not live
 */
function selectSystem(id) {
  if (!state.cards.has(id)) return false;
  state.wanted = id;
  state.selected = id;
  dropAlert(id);
  renderAll();
  return true;
}

// ---------- live systems column ----------

/** True when the tile list is one sideways row with more than fits. */
function tilesScrollSideways() {
  const ul = byId("tiles");
  return Boolean(ul) && ul.scrollWidth > ul.clientWidth + 1 && getComputedStyle(ul).flexDirection === "row";
}

/** Edge fades only on the side that has more. */
function updateEdges() {
  const ul = byId("tiles");
  if (!ul) return;
  const row = tilesScrollSideways();
  ul.classList.toggle("more-left", row && ul.scrollLeft > 2);
  ul.classList.toggle("more-right", row && ul.scrollLeft + ul.clientWidth < ul.scrollWidth - 2);
}

/**
 * Wide layout: "▾ N more" over the column's bottom edge while tiles sit
 * below its visible area. Not in the sideways row (the edge fades cover
 * that) or when the column does not scroll (phones).
 */
function updateTilesBelow() {
  const col = byId("tiles-col");
  const ul = byId("tiles");
  const hint = byId("tiles-below");
  if (!col || !ul || !hint) return;
  let n = 0;
  if (getComputedStyle(ul).flexDirection === "column" && col.scrollHeight > col.clientHeight + 1) {
    const edge = col.getBoundingClientRect().bottom;
    n = moreBelowCount(Array.from(ul.querySelectorAll(".tile")).map((t) => {
      const r = t.getBoundingClientRect();
      return r.top + r.height / 2;
    }), edge);
  }
  hint.hidden = n === 0;
  hint.innerHTML = "<span>" + CHEVRON_DOWN + n + " more</span>";
}

let tilesBelowFrame = 0;
function scheduleTilesBelow() {
  if (tilesBelowFrame) return;
  tilesBelowFrame = requestAnimationFrame(() => {
    tilesBelowFrame = 0;
    updateTilesBelow();
  });
}

/** Scrolls the tile row sideways so a partly hidden tile is fully in view. @param {HTMLElement} tile */
function revealTile(tile) {
  const ul = byId("tiles");
  if (!ul || !tilesScrollSideways()) return;
  const r = /** @type {HTMLElement} */ (tile.parentElement || tile).getBoundingClientRect();
  const box = ul.getBoundingClientRect();
  if (r.left < box.left + EDGE_FADE_PX) ul.scrollLeft -= box.left + EDGE_FADE_PX - r.left;
  else if (r.right > box.right - EDGE_FADE_PX) ul.scrollLeft += r.right - (box.right - EDGE_FADE_PX);
  updateEdges();
}

/**
 * Systems being scanned that have no card yet, newest first, as stand-in tiles.
 * @returns {string}
 */
function scanningTiles() {
  return [...state.progress.entries()]
    .filter(([id]) => !state.cards.has(id))
    .sort((a, b) => b[1].at - a[1].at)
    .map(([id, p]) => renderScanningTile(id, p, state.systemNames.get(id) || ""))
    .join("");
}

/** @param {any[]} list sorted cards */
function renderTiles(list) {
  const ul = byId("tiles");
  if (!ul) return;
  const meId = state.me ? state.me.user.id : "";
  const removable = !!(state.session && state.session.is_owner);
  const now = Date.now();
  const active = /** @type {HTMLElement | null} */ (document.activeElement);
  const focused = active && ul.contains(active) ? active.dataset.system : undefined;
  const left = ul.scrollLeft;
  const scanning = scanningTiles();
  ul.innerHTML = list.length || scanning
    ? scanning + list.map((c) => renderTile(c, { selected: c.system_id === state.selected, meId, now, progress: state.progress.get(c.system_id), alerting: state.alerts.has(c.system_id), removable })).join("")
    : renderSystemsEmpty();
  ul.scrollLeft = left;
  byId("tiles-n").textContent = String(list.length);
  if (focused !== undefined) {
    const again = /** @type {HTMLElement | null} */ (ul.querySelector('.tile[data-system="' + focused + '"]'));
    if (again) again.focus({ preventScroll: true });
  }
  updateEdges();
  updateTilesBelow();
}

/**
 * The mouse wheel scrolls the tile row sideways while it can still move that
 * way. Phones (single column, the page scrolls) keep the wheel for the page.
 * @param {WheelEvent} e
 */
function onTilesWheel(e) {
  if (window.matchMedia("(max-width: 760px)").matches) return;
  const ul = /** @type {HTMLElement} */ (e.currentTarget);
  if (!tilesScrollSideways() || Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
  const max = ul.scrollWidth - ul.clientWidth;
  if ((e.deltaY < 0 && ul.scrollLeft <= 0) || (e.deltaY > 0 && ul.scrollLeft >= max)) return;
  e.preventDefault();
  ul.scrollLeft += e.deltaMode === 1 ? e.deltaY * 32 : e.deltaY;
}

/** @param {MouseEvent} e */
function onTileClick(e) {
  const remove = /** @type {HTMLElement | null} */ (/** @type {HTMLElement} */ (e.target).closest("[data-remove]"));
  if (remove) {
    void removeSystem(Number(remove.dataset.remove));
    return;
  }
  const tile = /** @type {HTMLElement | null} */ (/** @type {HTMLElement} */ (e.target).closest(".tile"));
  if (!tile) return;
  const id = Number(tile.dataset.system);
  if (selectSystem(id)) showSelected(id);
}

/**
 * Brings a system's tile into view without moving keyboard focus.
 * @param {number} id
 * @returns {HTMLElement | null} the tile, when it is shown
 */
function scrollToTile(id) {
  const ul = byId("tiles");
  const tile = /** @type {HTMLElement | null} */ (ul ? ul.querySelector('.tile[data-system="' + id + '"]') : null);
  if (!tile) return null;
  if (tilesScrollSideways()) revealTile(tile);
  else tile.scrollIntoView({ block: "nearest" });
  return tile;
}

/**
 * True when the scan was sent by the signed-in user (from any of their
 * tokens, or pasted on the page).
 * @param {any} scan
 */
function isOwnScan(scan) {
  const meId = state.me && state.me.user ? state.me.user.id : "";
  return Boolean(meId && scan && scan.submitted_by === meId);
}

/** Focuses the tile of the system just opened and brings it and its detail into view. @param {number} id */
function showSelected(id) {
  const again = scrollToTile(id);
  if (again) again.focus({ preventScroll: true });
  // Phones: the detail is below the row; take the reader there unless it
  // already starts in the upper half of the screen.
  if (!window.matchMedia("(max-width: 760px)").matches) return;
  const top = byId("detail").getBoundingClientRect().top;
  if (top < 0 || top > window.innerHeight / 2) byId("detail").scrollIntoView({ block: "start" });
}

/** Whether the live systems are collapsed: as chosen, else on phones only. */
function tilesCollapsed() {
  return state.collapsed === null ? isPhone() : state.collapsed;
}

/** Whether the low threats show: as chosen, else everywhere but on phones. */
function showsLow() {
  return state.showLow === null ? !isPhone() : state.showLow;
}

function applyCollapsed() {
  const collapsed = tilesCollapsed();
  byId("app").classList.toggle("tiles-collapsed", collapsed);
  const btn = byId("tiles-toggle");
  btn.setAttribute("aria-expanded", String(!collapsed));
  btn.setAttribute("aria-label", collapsed ? "Expand live systems" : "Collapse live systems");
}

function toggleCollapsed() {
  state.collapsed = !tilesCollapsed();
  try {
    localStorage.setItem(COLLAPSED_KEY, state.collapsed ? "1" : "");
  } catch {
    // Not remembered; the toggle still works for this page.
  }
  applyCollapsed();
  updateEdges();
  updateTilesBelow();
  layoutDrivers();
  updateBelow();
  const sel = /** @type {HTMLElement | null} */ (byId("tiles").querySelector('.tile[aria-current="true"]'));
  if (sel) revealTile(sel);
}

// ---------- detail ----------

/**
 * Renders the selected system's detail when what it shows changed. The
 * same system re-rendered keeps its table scroll.
 * @param {boolean} [force]
 */
function renderDetailArea(force) {
  const box = byId("detail");
  if (!box) return;
  const card = state.selected == null ? null : state.cards.get(state.selected) || null;
  const prev = state.detailFor;
  if (!card) {
    if (prev || !box.firstChild || force) {
      hideTip();
      box.innerHTML = renderEmptyDetail();
      reanchorStandingMenu(box);
    }
    state.detailFor = null;
    return;
  }
  const progress = state.progress.get(card.system_id) || null;
  if (!force && prev && prev.card === card && prev.showLow === showsLow() && prev.settings === state.settings && prev.progress === progress) return;
  const oldWrap = byId("tbl-wrap");
  const same = Boolean(prev && prev.card && prev.card.system_id === card.system_id);
  const keepScroll = same && oldWrap ? oldWrap.scrollTop : 0;
  const keepFocus = same ? detailFocusKey(box) : null;
  hideTip();
  box.innerHTML = renderDetail(card, {
    meId: state.me ? state.me.user.id : "",
    now: Date.now(),
    showLow: showsLow(),
    slim: slimDefault(state.slim, isKiosk() || isPhone()),
    raised: card.raisedFrom,
    settings: state.settings,
    progress: progress || undefined,
  });
  state.detailFor = { card, showLow: showsLow(), settings: state.settings, progress };
  const wrap = byId("tbl-wrap");
  if (wrap) {
    wrap.scrollTop = keepScroll;
    wrap.addEventListener("scroll", scheduleBelow, { passive: true });
  }
  if (!same) state.driversOpen = null;
  layoutDrivers();
  if (keepFocus) restoreDetailFocus(box, keepFocus);
  updateBelow();
  reanchorStandingMenu(box);
}

/**
 * The banner's Driving chips keep to one row ending in "+N more", which opens
 * the whole list. At least one chip always shows.
 */
function layoutDrivers() {
  const box = byId("drivers");
  if (!box) return;
  const old = byId("drv-more");
  if (old) old.remove();
  const chips = /** @type {HTMLElement[]} */ (Array.from(box.children));
  for (const c of chips) c.hidden = false;
  if (!chips.length) return;
  const rowEnd = chips[0].offsetTop + chips[0].offsetHeight;
  let shown = chips.filter((c) => c.offsetTop < rowEnd).length;
  if (shown === chips.length) return;
  const open = state.driversOpen === state.selected;
  box.insertAdjacentHTML("beforeend", '<button type="button" id="drv-more" aria-expanded="' + open + '">Show less</button>');
  if (open) return;
  const btn = byId("drv-more");
  const show = () => {
    chips.forEach((c, i) => {
      c.hidden = i >= shown;
    });
    btn.textContent = "+" + (chips.length - shown) + " more";
  };
  show();
  while (shown > 1 && btn.offsetTop >= rowEnd) {
    shown--;
    show();
  }
}

function toggleDrivers() {
  state.driversOpen = state.driversOpen === state.selected ? null : state.selected;
  layoutDrivers();
  const btn = byId("drv-more");
  if (btn) btn.focus({ preventScroll: true });
  updateBelow();
}

/** Folds the verdict banner to one line or back, and remembers it on this device. */
function toggleSlim() {
  state.slim = slimDefault(state.slim, isKiosk() || isPhone()) ? "0" : "1";
  try {
    localStorage.setItem(SLIM_KEY, state.slim);
  } catch {
    // Not remembered; the toggle still works for this page.
  }
  renderDetailArea(true);
  const btn = byId("banner-toggle");
  if (btn) btn.focus({ preventScroll: true });
}

/** The focusable controls of a capsuleer row, by class. */
const ROW_CONTROLS = ["p-name", "tag-hunter", "tag-ganker", "raised-tag", "lvl"];

/**
 * Where keyboard focus sits in the detail, so a rebuild of the same system
 * can put it back: a row (data-row) plus which control in it, or an id.
 * @param {HTMLElement} box
 * @returns {{row: string, control: string, org: number} | {id: string} | null}
 */
function detailFocusKey(box) {
  const a = /** @type {HTMLElement | null} */ (document.activeElement);
  if (!a || a === box || !box.contains(a)) return null;
  const tr = /** @type {HTMLElement | null} */ (a.closest("tr[data-row]"));
  if (tr) {
    const control = ROW_CONTROLS.find((c) => a.classList.contains(c)) || "";
    const org = control ? -1 : Array.from(tr.querySelectorAll(".org a")).indexOf(a);
    return { row: tr.dataset.row || "", control, org };
  }
  return a.id ? { id: a.id } : null;
}

/**
 * Focuses the element a detailFocusKey named, if the rebuilt detail still has it.
 * @param {HTMLElement} box
 * @param {{row: string, control: string, org: number} | {id: string}} key
 */
function restoreDetailFocus(box, key) {
  /** @type {HTMLElement | null} */
  let el = null;
  if ("id" in key) el = byId(key.id);
  else {
    const rows = /** @type {HTMLElement[]} */ (Array.from(box.querySelectorAll("tr[data-row]")));
    const tr = rows.find((r) => r.dataset.row === key.row);
    if (tr) el = key.control ? tr.querySelector("." + key.control) : /** @type {HTMLElement | null} */ (tr.querySelectorAll(".org a")[key.org] || null);
  }
  if (el) el.focus({ preventScroll: true });
}

/** "▾ N more below" when table rows sit under the visible edge. */
function updateBelow() {
  const wrap = byId("tbl-wrap");
  const below = byId("below");
  if (!wrap || !below) return;
  const edge = wrap.getBoundingClientRect().bottom;
  const mids = Array.from(wrap.querySelectorAll('tbody tr[class^="row-"]')).map((tr) => {
    const r = tr.getBoundingClientRect();
    return r.top + r.height / 2;
  });
  const n = moreBelowCount(mids, edge);
  below.hidden = n === 0;
  below.innerHTML = "<span>" + CHEVRON_DOWN + n + " more below</span>";
}

let belowFrame = 0;
function scheduleBelow() {
  if (belowFrame) return;
  belowFrame = requestAnimationFrame(() => {
    belowFrame = 0;
    updateBelow();
  });
}

/** Turns "Show low threat" on or off and keeps the switch focused. @param {boolean} on */
function setShowLow(on) {
  state.showLow = on;
  renderDetailArea();
  const sw = byId("low-tg");
  // The switch sits above the list: focusing it must not scroll the page there.
  if (sw) sw.focus({ preventScroll: true });
}

/** @param {MouseEvent} e */
function onDetailClick(e) {
  const target = /** @type {HTMLElement} */ (e.target);
  const badge = /** @type {HTMLElement | null} */ (target.closest("[data-breakdown]"));
  const menu = /** @type {HTMLElement | null} */ (target.closest("[data-standing-menu]"));
  if (menu) openStandingMenu(menu);
  else if (badge) openBadgeBreakdown(badge);
  else if (target.closest("#banner-toggle")) toggleSlim();
  else if (target.closest("#drv-more")) toggleDrivers();
  else if (target.closest("#more-low")) setShowLow(true);
  else if (target.closest("#below")) {
    const wrap = byId("tbl-wrap");
    const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (wrap) wrap.scrollBy({ top: wrap.clientHeight * 0.8, behavior: reduce ? "auto" : "smooth" });
  }
}

// ---------- blue / watch row menu (#standing-pop) ----------

/** The row menu button the open menu belongs to. @type {HTMLElement | null} */
let standingFor = null;

/**
 * Opens the blue / watch menu for a row of the shown card (standings.js
 * builds it), or closes it when it is already open for that row.
 * @param {HTMLElement} btn
 */
function openStandingMenu(btn) {
  const pop = byId("standing-pop");
  if (!pop) return;
  if (standingFor === btn && !pop.hidden) {
    closeStandingMenu();
    return;
  }
  const card = state.selected == null ? null : state.cards.get(state.selected);
  const row = card && (card.rows || []).find((/** @type {any} */ r) => String(r.character_id) === btn.dataset.standingMenu);
  if (!row) return;
  const canServer = Boolean(state.me && state.me.permissions && state.me.permissions.can_manage_users);
  pop.innerHTML = renderStandingMenu(row, canServer);
  pop.hidden = false;
  standingFor = btn;
  btn.setAttribute("aria-expanded", "true");
  positionFloating(pop, btn.getBoundingClientRect());
  const first = /** @type {HTMLElement | null} */ (pop.querySelector("select"));
  if (first) first.focus();
  const form = /** @type {HTMLFormElement} */ (pop.querySelector("form"));
  form.addEventListener("submit", (e) => e.preventDefault());
  form.addEventListener("click", (e) => {
    const act = /** @type {HTMLElement} */ (e.target).closest("[data-standing-act]");
    if (act) void applyStanding(row, form, /** @type {HTMLElement} */ (act).dataset.standingAct || "");
  });
}

/**
 * After the detail re-renders, moves the open menu to the new button of its
 * row, or closes it when the row is gone.
 * @param {HTMLElement} box
 */
function reanchorStandingMenu(box) {
  const pop = byId("standing-pop");
  if (!standingFor || !pop || pop.hidden || box.contains(standingFor)) return;
  const next = /** @type {HTMLElement | null} */ (box.querySelector('[data-standing-menu="' + standingFor.dataset.standingMenu + '"]'));
  if (!next) {
    pop.hidden = true;
    standingFor = null;
    return;
  }
  standingFor = next;
  next.setAttribute("aria-expanded", "true");
  positionFloating(pop, next.getBoundingClientRect());
}

function closeStandingMenu() {
  const pop = byId("standing-pop");
  if (pop) pop.hidden = true;
  if (standingFor) {
    standingFor.setAttribute("aria-expanded", "false");
    if (document.body.contains(standingFor)) standingFor.focus();
  }
  standingFor = null;
}

/**
 * Sends a menu action. The server reconnects this page (lists_changed) so
 * the cards rescore with the new lists.
 * @param {any} row @param {HTMLFormElement} form @param {string} act
 */
async function applyStanding(row, form, act) {
  const f = /** @type {any} */ (form.elements);
  const scope = form.querySelector('input[name="scope"]:checked');
  const values = {
    target: f.target.value, level: f.level.value, note: f.note.value,
    scope: scope ? /** @type {HTMLInputElement} */ (scope).value : "personal",
  };
  const req = standingRequest(row, values, act);
  try {
    state.listEditAt = Date.now();
    await api(req.url, { method: req.method, body: req.body });
    closeStandingMenu();
    notify(standingNotice(row, values, act));
  } catch (e) {
    notify("List not changed: " + /** @type {Error} */ (e).message, true);
  }
}

/**
 * Opens the kill breakdown for a threat badge in the detail, scored for the
 * shown system.
 * @param {HTMLElement} badge
 */
function openBadgeBreakdown(badge) {
  const card = state.selected == null ? null : state.cards.get(state.selected);
  const row = card && (card.rows || []).find((/** @type {any} */ r) => String(r.character_id) === badge.dataset.breakdown);
  if (row) void openBreakdown(row, card.system_id, badge);
}

// ---------- shared rich tooltip (#ftip) for [data-tip] ----------

/** The element the tooltip describes right now. @type {HTMLElement | null} */
let tipFor = null;

/**
 * Shows the tooltip for an element. data-tip holds tooltip HTML whose
 * server strings were escaped by the builders (scan-render.js); the
 * attribute was escaped once more, which dataset undoes, so it goes to
 * innerHTML unchanged.
 * @param {HTMLElement} el
 */
function showTip(el) {
  const tip = byId("ftip");
  if (!tip) return;
  tip.innerHTML = el.dataset.tip || "";
  tip.classList.add("on");
  if (tipFor && tipFor !== el) tipFor.removeAttribute("aria-describedby");
  tipFor = el;
  el.setAttribute("aria-describedby", "ftip");
  positionFloating(tip, el.getBoundingClientRect());
}

/**
 * A scroll anywhere hides the tooltip, unless its element has keyboard focus:
 * focusing a row scrolls the table, so the tooltip follows its element and
 * hides only once the element has left the visible box of the scroller.
 * @param {Event} e
 */
function onTipScroll(e) {
  if (!tipFor) return;
  if (tipFor !== document.activeElement) {
    hideTip();
    return;
  }
  const r = tipFor.getBoundingClientRect();
  const sc = /** @type {any} */ (e.target);
  const inside = sc && sc !== tipFor && typeof sc.contains === "function" && typeof sc.getBoundingClientRect === "function" && sc.contains(tipFor);
  const box = inside ? sc.getBoundingClientRect() : { top: 0, left: 0, bottom: window.innerHeight, right: window.innerWidth };
  if (r.bottom <= box.top || r.top >= box.bottom || r.right <= box.left || r.left >= box.right) {
    hideTip();
    return;
  }
  const tip = byId("ftip");
  if (tip) positionFloating(tip, r);
}

function hideTip() {
  const tip = byId("ftip");
  if (tip) tip.classList.remove("on");
  if (tipFor) tipFor.removeAttribute("aria-describedby");
  tipFor = null;
}

/** @param {EventTarget | null} t */
function tipTarget(t) {
  return t instanceof Element ? /** @type {HTMLElement | null} */ (t.closest("[data-tip]")) : null;
}

function wireRichTips() {
  // A finger tap also fires mouseover and focusin before its click; those
  // must not open the tooltip, or the click closes it again at once (and a
  // breakdown badge would show its tooltip as well as the breakdown). The
  // click decides for touch. A key press means the keyboard is back.
  let touch = false;
  document.addEventListener("pointerdown", (e) => {
    touch = e.pointerType !== "mouse";
  });
  // A touch laptop: the mouse moving again brings hover back.
  document.addEventListener("pointermove", (e) => {
    if (e.pointerType === "mouse") touch = false;
  });
  document.addEventListener("keydown", () => {
    touch = false;
  });
  document.addEventListener("mouseover", (e) => {
    if (touch) return;
    const el = tipTarget(e.target);
    if (el) showTip(el);
  });
  document.addEventListener("mouseout", (e) => {
    const el = tipTarget(e.target);
    if (el && !el.contains(/** @type {Node | null} */ (e.relatedTarget))) hideTip();
  });
  document.addEventListener("focusin", (e) => {
    if (touch) return;
    const el = tipTarget(e.target);
    if (el) showTip(el);
    else hideTip();
  });
  document.addEventListener("scroll", onTipScroll, true);
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") hideTip();
  });
  // Touch screens have no hover: a tap shows the tooltip, a second tap or a
  // tap elsewhere hides it. A badge that opens the breakdown keeps its tap.
  document.addEventListener("click", (e) => {
    if (!touch) return;
    const el = tipTarget(e.target);
    if (el && tipOnTap(el) && !(tipFor === el && byId("ftip")?.classList.contains("on"))) showTip(el);
    else hideTip();
  });
}

/** Re-renders the systems column and the detail from state, and the tab title. */
function renderAll() {
  pruneAlerts(Date.now());
  const list = sortSystems([...state.cards.values()]);
  renderTiles(list);
  if (state.cards.size || state.progress.size) state.noSystems = false;
  else if (knownEmpty(0, 0, state.settleUntil, Date.now())) state.noSystems = true;
  applyScanFold();
  renderDetailArea();
  renderCorner();
  document.title = tabTitle(list);
}

/**
 * Drops danger alerts older than DANGER_ALERT_MS and sets a timer to render
 * again when the next one runs out (its tile loses the alerting mark too).
 * @param {number} now
 */
function pruneAlerts(now) {
  let next = Infinity;
  for (const [id, at] of [...state.alerts]) {
    if (now - at >= DANGER_ALERT_MS) dropAlert(id);
    else next = Math.min(next, at + DANGER_ALERT_MS);
  }
  clearTimeout(state.alertTimer);
  state.alertTimer = next === Infinity ? null : setTimeout(renderAll, next - now + 20);
}

/** Sets html only when it changed, so alerts are not announced or animated again. @param {HTMLElement} el @param {string} html */
function setHtml(el, html) {
  if (/** @type {any} */ (el).lastHtml === html) return;
  /** @type {any} */ (el).lastHtml = html;
  el.innerHTML = html;
}

/** Renders the corner stack: danger alerts and the running (or just finished) scan. */
function renderCorner() {
  const dangers = byId("dangers");
  const scan = byId("scan-now");
  if (!dangers || !scan) return;
  setHtml(dangers, renderDangerAlerts([...state.alerts.keys()].reverse().filter((id) => state.cards.has(id))
    .map((id) => ({ ...state.cards.get(id), alert_kill: state.alertKills.get(id) }))));

  const running = [...state.progress.entries()].sort((a, b) => b[1].at - a[1].at);
  const name = (/** @type {number} */ id) => state.systemNames.get(id) || "";
  clearTimeout(state.scanDoneTimer);
  if (running.length) {
    setHtml(scan, renderScanNow(name(running[0][0]), running[0][1], running.length - 1));
    return;
  }
  const left = state.scanDone ? state.scanDone.at + SCAN_DONE_MS - Date.now() : 0;
  if (state.scanDone && left > 0) {
    setHtml(scan, renderScanNow(name(state.scanDone.id), null, 0));
    state.scanDoneTimer = setTimeout(renderCorner, left + 20);
  } else setHtml(scan, "");
}

/** Opens or dismisses a danger alert. @param {MouseEvent} e */
function onDangersClick(e) {
  const btn = /** @type {HTMLElement | null} */ (/** @type {HTMLElement} */ (e.target).closest("button"));
  if (!btn) return;
  if (btn.dataset.dismiss) {
    dropAlert(Number(btn.dataset.dismiss));
    renderAll();
    return;
  }
  const id = Number(btn.dataset.alert);
  if (selectSystem(id)) showSelected(id);
}

function tickAges() {
  const now = Date.now();
  if (pruneProgress(state.progress, now)) renderAll();
  for (const el of document.querySelectorAll("time.age[data-age]")) {
    el.textContent = formatAge(el.getAttribute("data-age"), now);
  }
  for (const el of document.querySelectorAll("time.exp[data-expires]")) {
    const left = expiresIn(el.getAttribute("data-expires") || "", now);
    // The card_expired event removes the system; until then say 0s, not "expired".
    el.textContent = left === "expired" ? "0s" : left;
  }
}

/**
 * How many member chips to show when they are capped at three rows. Chips on
 * rows one to three show; when there are more rows, the count shrinks until
 * the "+N more" chip placed after them still fits on row three.
 * @param {number[]} tops each chip's offsetTop, in order
 * @param {(shown: number) => boolean} moreFits whether "+N more" after the first `shown` chips stays on row three
 * @returns {number} the chips to show; all of them when they fit in three rows
 */
function membersShown(tops, moreFits) {
  const rows = [...new Set(tops)].sort((a, b) => a - b);
  if (rows.length <= 3) return tops.length;
  let shown = tops.filter((t) => t <= rows[2]).length;
  while (shown > 0 && !moreFits(shown)) shown--;
  return shown;
}

/**
 * Member chips fill at most three rows (membersShown); the last visible slot
 * is then "+N more". Open: the same three-row box scrolls and shows everyone
 * plus "Show less".
 * @param {HTMLElement} ul
 * @param {boolean} open
 */
function layoutMembers(ul, open) {
  for (const extra of Array.from(ul.querySelectorAll("li.more-chip"))) extra.remove();
  const items = /** @type {HTMLElement[]} */ (Array.from(ul.children));
  for (const li of items) li.hidden = false;
  ul.classList.remove("expanded");
  const tops = items.map((li) => li.offsetTop);
  if (new Set(tops).size <= 3) return;
  if (open) {
    ul.classList.add("expanded");
    ul.insertAdjacentHTML("beforeend", '<li class="more-chip"><button type="button" data-mem="less">Show less</button></li>');
    return;
  }
  ul.scrollTop = 0;
  const row3 = [...new Set(tops)].sort((a, b) => a - b)[2];
  ul.insertAdjacentHTML("beforeend", '<li class="more-chip"><button type="button" data-mem="more"></button></li>');
  const more = /** @type {HTMLElement} */ (ul.lastElementChild);
  const btn = /** @type {HTMLElement} */ (more.firstElementChild);
  /** @param {number} shown */
  const show = (shown) => {
    items.forEach((li, i) => {
      li.hidden = i >= shown;
    });
    btn.textContent = "+" + (items.length - shown) + " more";
  };
  const shown = membersShown(tops, (k) => {
    show(k);
    return more.offsetTop <= row3;
  });
  show(shown);
}

function relayoutMembers() {
  const ul = byId("members");
  if (ul && !state.membersOpen) layoutMembers(ul, false);
}

function applyConnection() {
  for (const id of ["conn", "phone-conn"]) {
    const el = byId(id);
    if (!el) continue;
    el.textContent = state.conn.text;
    el.className = state.conn.ok ? "live" : "live bad";
  }
}

/** Phone: shows or folds the paste box (wider screens always show it). */
function applyScanFold() {
  const btn = byId("scan-fold");
  if (!btn) return;
  const paste = byId("paste");
  const system = byId("system");
  const open = scanFoldOpen(state.scanOpen, state.noSystems, scanInUse(paste.value, system.value, document.activeElement === paste || document.activeElement === system));
  byId("app").classList.toggle("scan-open", open);
  btn.setAttribute("aria-expanded", String(open));
  btn.textContent = open ? "Close" : "+ Scan";
}

/** Phone: the one-line bar's two buttons. */
function wirePhoneBar() {
  byId("sess-fold").addEventListener("click", () => {
    const open = byId("app").classList.toggle("sess-open");
    byId("sess-fold").setAttribute("aria-expanded", String(open));
    const ul = byId("members");
    if (open && ul) layoutMembers(ul, state.membersOpen);
  });
  byId("scan-fold").addEventListener("click", () => {
    state.scanOpen = byId("scan-fold").getAttribute("aria-expanded") !== "true";
    applyScanFold();
  });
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
  byId("phone-chan").innerHTML = phoneBarLabel(cur);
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
    const wasOwner = !!(state.session && state.session.is_owner);
    state.session = await api("/api/sessions/current");
    renderSession();
    // The owner's remove buttons come and go with ownership.
    if (!!state.session.is_owner !== wasOwner) renderAll();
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
    // A tap opens or closes the help; iOS does not focus a tapped button.
    const btn = tip.querySelector(".tip-btn");
    if (btn)
      btn.addEventListener("click", () => {
        const open = !tip.classList.contains("open");
        for (const t of Array.from(document.querySelectorAll(".tip.open"))) t.classList.remove("open");
        tip.classList.toggle("open", open);
        if (open) place();
      });
  }
  document.addEventListener("click", (e) => {
    if (e.target instanceof Element && e.target.closest(".tip")) return;
    for (const t of Array.from(document.querySelectorAll(".tip.open"))) t.classList.remove("open");
  });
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

/**
 * Drops scan progress with no news for PROGRESS_STALE_MS.
 * @param {Map<number, any>} progress
 * @param {number} now epoch ms
 * @returns {boolean} whether anything was dropped
 */
function pruneProgress(progress, now) {
  let changed = false;
  for (const [id, p] of progress) {
    if (now - p.at >= PROGRESS_STALE_MS) {
      progress.delete(id);
      changed = true;
    }
  }
  return changed;
}

/**
 * A stream event's data, or null when it is not a JSON object naming a system.
 * @param {string} data
 * @returns {any}
 */
function parseSystemEvent(data) {
  let ev;
  try {
    ev = JSON.parse(data);
  } catch {
    return null;
  }
  return ev && typeof ev.system_id === "number" ? ev : null;
}

/** Whether the start-up burst of the stream is over, so events may alert. */
function settled() {
  return Date.now() > state.settleUntil;
}

/**
 * The alert memory of the scan now shown for a system: which arrivals were
 * already checked (seen, lower-case names) and whether it was already danger.
 * The same scan (e.g. resent after a reconnect) keeps its memory; a new scan
 * of the system starts afresh.
 * @param {number} systemId
 * @param {any} scan
 */
function scanAlertMemory(systemId, scan) {
  const scanId = scan && scan.id != null ? scan.id : null;
  let mem = state.scanAlerts.get(systemId);
  if (!mem || mem.scanId !== scanId) {
    mem = { scanId, seen: new Set(), danger: false };
    state.scanAlerts.set(systemId, mem);
  }
  return mem;
}

/**
 * Puts the system's danger alert up as the newest when reason alerts and the
 * sound or a notification will tell the person.
 * @param {number} systemId
 * @param {string} reason
 * @returns {boolean} whether it alerts
 */
function markAlert(systemId, reason) {
  if (!reason) return false;
  if (!(state.settings && state.settings.alert_sound) && !notifyActive()) return false;
  dropAlert(systemId); // back in as the newest
  state.alerts.set(systemId, Date.now());
  return true;
}

/**
 * The user's own scan (any of their tokens, or a paste) takes the selection
 * once, on its first event, outside the start-up burst.
 * @param {number} systemId
 * @param {any} scan
 * @returns {boolean} whether it took it
 */
function followOwnScan(systemId, scan) {
  const scanId = scan && scan.id;
  if (!isOwnScan(scan) || scanId == null || !settled() || state.followed.get(systemId) === scanId) return false;
  state.followed.set(systemId, scanId);
  state.wanted = systemId;
  return true;
}

/**
 * Stores a system's card and re-renders; then alerts (sound and
 * notification) when alert is set.
 * @param {any} card
 * @param {{follow?: boolean, alert?: boolean, reason?: string}} [opts]
 */
function showCard(card, opts) {
  const o = opts || {};
  if (card.system_id && card.system_name) state.systemNames.set(card.system_id, card.system_name);
  state.cards.set(card.system_id, card);
  reselect();
  renderAll();
  if (o.follow) scrollToTile(card.system_id);
  if (o.alert) {
    if (state.settings && state.settings.alert_sound) beep();
    maybeNotify({ ...card, alert_kill: state.alertKills.get(card.system_id) }, o.reason || "");
  }
}

/**
 * A system's scan finished (or its card is shown whole): its progress goes,
 * and the corner says the scan is done.
 * @param {number} systemId
 */
function endProgress(systemId) {
  if (state.progress.delete(systemId)) state.scanDone = { id: systemId, at: Date.now() };
}

/**
 * Names are being looked up for a scan of a system. Shown until the scan's
 * first batch of rows; from then on the bar counts the scoring.
 * @param {string} data
 */
function onProgressEvent(data) {
  const ev = parseSystemEvent(data);
  if (!ev) return;
  const prev = state.progress.get(ev.system_id);
  const done = Number(ev.done) || 0;
  // After the first batch, or before any name was looked up (every name may
  // be cached), the scoring bar stays.
  if (prev && (prev.rows || (prev.stage === "scoring" && ev.stage === "names" && done === 0))) {
    state.progress.set(ev.system_id, { ...prev, at: Date.now() }); // still busy
    return;
  }
  const total = Number(ev.total) || 0;
  const names = ev.stage === "names" && done === 0 ? total : prev ? prev.names : total;
  state.progress.set(ev.system_id, { stage: String(ev.stage || ""), done, total, names, rows: false, at: Date.now() });
  renderAll();
}

/**
 * A scan's card opens (card_start): a new system starts empty, a shown one
 * keeps its rows (but those who left) and its verdict until the batches come.
 * The previous scan's unresolved names go: they come again with card_done.
 * @param {string} data
 */
function onCardStartEvent(data) {
  const ev = parseSystemEvent(data);
  if (!ev || !ev.card) return;
  const id = ev.system_id;
  const prev = state.cards.get(id);
  // A first scan that stopped leaves the system new: the next scan may find
  // the danger it never scored.
  const firstSight = (!prev && !state.scanAlerts.has(id)) || Boolean(prev && prev.firstSight && prev.failed);
  scanAlertMemory(id, ev.scan);
  const card = applyStart(prev, ev);
  card.system_id = id;
  card.scan = ev.scan || null;
  card.unresolved = [];
  card.firstSight = firstSight;
  const total = Number(ev.card.total) || 0;
  if (total > 0) state.progress.set(id, { stage: "scoring", done: 0, total, names: total, rows: false, at: Date.now() });
  else state.progress.delete(id);
  showCard(card, { follow: followOwnScan(id, ev.scan), alert: takeEarlyKill(id, card), reason: "kill" });
}

/**
 * A batch of new or changed rows (card_rows). It alerts at once when it makes
 * a newly seen system dangerous, raises the card to danger, or brings a High
 * capsuleer who arrived; never twice for the same thing in one scan. The
 * danger alert is never cleared mid-scan.
 * @param {string} data
 */
function onCardRowsEvent(data) {
  const ev = parseSystemEvent(data);
  if (!ev) return;
  const id = ev.system_id;
  const before = state.cards.get(id);
  if (!before) return;
  const card = applyRows(before, ev);
  const mem = scanAlertMemory(id, before.scan);
  /** @type {string} */
  let reason = "";
  if (settled()) reason = batchAlert(before, ev, mem.seen, Boolean(before.firstSight) && !mem.danger);
  if (reason && onlyKillersRose(id, ev.rows)) reason = "";
  // Every High arrival in the batch counts as seen, whatever alerted.
  const arrived = new Set((before.arrived || []).map((/** @type {any} */ n) => String(n).toLowerCase()));
  for (const r of ev.rows || []) {
    const k = String(r.key || r.name).toLowerCase();
    if (r.level === "high" && arrived.has(k)) mem.seen.add(k);
  }
  if (verdictOf(card).level === "danger") mem.danger = true;
  if (card.scanning) {
    const total = Number(ev.total) || 0;
    state.progress.set(id, { stage: "scoring", done: Number(ev.scored) || 0, total, names: total, rows: true, at: Date.now() });
  } else {
    // A re-score that changed rows alone: who rose is marked raised.
    card.raisedFrom = trackRaised(state.raisedMemory, card);
  }
  const alert = markAlert(id, reason);
  if (alert) state.alertRows.set(id, ev.rows || []);
  showCard(card, { alert, reason });
}

/**
 * Whether a batch's High rows are all killers of the kill whose alert is still
 * up: that alert already told the person, so it stays and no second one sounds.
 * @param {number} id
 * @param {any[]} rows
 * @returns {boolean}
 */
function onlyKillersRose(id, rows) {
  const kill = state.alertKills.get(id);
  return Boolean(kill) && highAreKillers(kill, rows);
}

/**
 * Whether rows has High ones and all of them took part in the kill.
 * @param {any} kill
 * @param {any[] | undefined} rows
 * @returns {boolean}
 */
function highAreKillers(kill, rows) {
  const high = (rows || []).filter((r) => r.level === "high");
  return high.length > 0 && high.every((r) => tookPart(kill, r));
}

/**
 * The scan finished, or a re-score changed the verdict (card_done). A verdict
 * below danger clears the system's danger alert; a raise to danger alerts.
 * @param {string} data
 */
function onCardDoneEvent(data) {
  const ev = parseSystemEvent(data);
  if (!ev) return;
  const id = ev.system_id;
  const before = state.cards.get(id);
  if (!before) return;
  const card = applyDone(before, ev);
  card.raisedFrom = trackRaised(state.raisedMemory, card);
  endProgress(id);
  const danger = verdictOf(card).level === "danger";
  if (!danger) dropDangerAlert(id);
  const mem = scanAlertMemory(id, card.scan);
  const reason = danger && ev.raised && settled() ? "raised" : "";
  if (danger) mem.danger = true;
  showCard(card, { alert: markAlert(id, reason), reason });
}

/** Puts a kill's alert up as the system's newest. @param {number} id @param {any} kill */
function putKillAlert(id, kill) {
  dropAlert(id); // back in as the newest
  state.alerts.set(id, Date.now());
  state.alertKills.set(id, kill);
}

/** How long after a danger alert the news of the kill behind it may come (ms). */
const KILL_NEWS_MS = 10000;

/**
 * Whether the danger alert that just sounded was this kill's doing: its
 * killers' rows can be scored before the kill's names are looked up. The kill
 * then takes the alert over without a second sound.
 * @param {number} id
 * @param {any} kill
 * @returns {boolean}
 */
function raisedByKill(id, kill) {
  const at = state.alerts.get(id);
  if (at === undefined || state.alertKills.has(id)) return false;
  if (Date.now() - at > KILL_NEWS_MS || at < Date.parse(kill.time)) return false;
  return highAreKillers(kill, state.alertRows.get(id));
}

/**
 * Alerts, once, for the kills told before this card came: the newest one the
 * card lists.
 * @param {number} id
 * @param {any} card
 * @returns {boolean} whether it alerts
 */
function takeEarlyKill(id, card) {
  const early = new Set((state.earlyKills.get(id) || []).map((k) => k.killmail_id));
  state.earlyKills.delete(id);
  const kill = (card.kills_here || []).find((/** @type {any} */ k) => early.has(k.killmail_id)); // newest first
  if (!kill) return false;
  putKillAlert(id, kill);
  return true;
}

/**
 * Somebody was killed in a live system (kill_here). Unless only blues took
 * part, the system's tile flashes and the corner names the kill whatever the
 * sound and notification switches say; those play and show when on.
 * @param {string} data
 */
function onKillHereEvent(data) {
  const ev = parseSystemEvent(data);
  if (!ev || !ev.kill) return;
  const id = ev.system_id;
  const before = state.cards.get(id);
  if (!before) {
    // The system's first card is about to open and lists the kill.
    if (!ev.quiet) state.earlyKills.set(id, [...(state.earlyKills.get(id) || []), ev.kill]);
    return;
  }
  const card = applyKillHere(before, ev.kill);
  if (!card) return;
  const told = raisedByKill(id, ev.kill);
  if (!ev.quiet) putKillAlert(id, ev.kill);
  showCard(card, { alert: !ev.quiet && !told, reason: "kill" });
}

/**
 * The scan stopped (scan_failed): the rows so far stay, the bar gives way to
 * why it stopped.
 * @param {string} data
 */
function onScanFailedEvent(data) {
  const ev = parseSystemEvent(data);
  if (!ev) return;
  state.progress.delete(ev.system_id);
  const before = state.cards.get(ev.system_id);
  if (before) state.cards.set(ev.system_id, applyFailed(before, ev));
  renderAll();
}

/**
 * A whole card (the snapshot a page gets when it connects, or a stored card).
 * One still scanning shows its scoring progress; a finished one clears the
 * progress, and below danger the system's danger alert. A system counts as
 * new the first time this page sees it.
 * @param {string} data
 */
function onCardEvent(data) {
  const ev = parseSystemEvent(data);
  if (!ev || !ev.card) return;
  const id = ev.system_id;
  const prev = state.cards.get(id);
  const firstSight = !prev && !state.scanAlerts.has(id);
  const mem = scanAlertMemory(id, ev.scan);
  const card = Object.assign({}, ev.card, { system_id: id, scan: ev.scan || null, firstSight });
  card.raisedFrom = trackRaised(state.raisedMemory, card);
  const total = Number(card.total) || 0;
  if (card.scanning && total > 0) {
    state.progress.set(id, { stage: "scoring", done: Number(card.scored) || 0, total, names: total, rows: true, at: Date.now() });
  } else {
    endProgress(id);
    if (verdictOf(card).level !== "danger") dropDangerAlert(id);
  }
  const arrivals = dangerousArrivals(card).map((r) => String(r.name).toLowerCase());
  const fresh = arrivals.filter((k) => !mem.seen.has(k));
  for (const k of arrivals) mem.seen.add(k);
  const isNew = firstSight && settled() && !mem.danger;
  if (verdictOf(card).level === "danger") mem.danger = true;
  const event = { card, raised: Boolean(ev.raised) && settled(), isNew, arrival: settled() && fresh.length > 0 };
  const early = takeEarlyKill(id, card);
  const reason = early ? "kill" : alertReason(event);
  showCard(card, { follow: followOwnScan(id, ev.scan), alert: early || markAlert(id, reason), reason });
}

/** @param {string} data */
function onExpiredEvent(data) {
  let id;
  try {
    id = JSON.parse(data).system_id;
  } catch {
    return;
  }
  state.cards.delete(id);
  dropAlert(id);
  state.earlyKills.delete(id);
  state.scanAlerts.delete(id);
  // Removed mid-scan: no scanning tile in its place.
  state.progress.delete(id);
  if (state.wanted === id) state.wanted = null;
  reselect();
  renderAll();
}

/**
 * A stream (re)opened: the server resends every live card, so start the
 * cards from a clean slate (expired cards or the old session's do not
 * linger). The raised memory and the user's pick are kept. The page keeps
 * showing the old cards until the first new one arrives, so a reopen does
 * not flash the empty state (onSettled shows it if none arrives).
 */
function onStreamOpen() {
  state.cards.clear();
  state.earlyKills.clear();
  state.progress.clear();
  state.scanDone = null;
  state.settleUntil = Date.now() + SETTLE_MS;
  reselect();
  clearTimeout(state.settleTimer);
  state.settleTimer = setTimeout(onSettled, SETTLE_MS);
}

/**
 * The first burst after a (re)open has settled: drop a pick whose system
 * did not come back, and show the empty state if no card came at all.
 */
function onSettled() {
  if (state.wanted != null && !state.cards.has(state.wanted)) state.wanted = null;
  for (const id of [...state.alerts.keys()]) if (!state.cards.has(id)) dropAlert(id);
  // A system that did not come back (it expired meanwhile, or another
  // session) is new again the next time it is scanned.
  for (const id of [...state.scanAlerts.keys()]) if (!state.cards.has(id)) state.scanAlerts.delete(id);
  if (state.cards.size === 0) {
    state.noSystems = state.progress.size === 0;
    renderAll();
  }
}

/** @param {string} text @param {boolean} ok */
function setConnection(text, ok) {
  state.conn = { text, ok };
  applyConnection();
}

/**
 * How long to wait before reopening the stream after lists_changed: at once
 * for this page's own edit, else a random spread up to LISTS_JITTER_MS.
 * @param {number} now @param {number} ownEditAt @param {number} random 0..1
 */
function listsReconnectDelay(now, ownEditAt, random) {
  return now - ownEditAt < LISTS_OWN_EDIT_MS ? 0 : Math.floor(random * LISTS_JITTER_MS);
}

function connect() {
  if (state.es) state.es.close();
  clearTimeout(state.retryTimer);
  const es = new EventSource("/api/stream");
  state.es = es;
  es.addEventListener("open", () => {
    onStreamOpen();
    setConnection("Live", true);
    void loadSession();
  });
  es.addEventListener("card", (e) => onCardEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("card_start", (e) => onCardStartEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("card_rows", (e) => onCardRowsEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("card_done", (e) => onCardDoneEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("kill_here", (e) => onKillHereEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("scan_failed", (e) => onScanFailedEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("card_expired", (e) => onExpiredEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("scan_progress", (e) => onProgressEvent(/** @type {MessageEvent} */ (e).data));
  es.addEventListener("session_changed", () => void loadSession());
  // A blue or watch list changed: the server closes the stream; reopen it
  // ourselves (not after EventSource's retry delay) to be scored with the
  // lists. Levels that move with the lists are not "raised".
  es.addEventListener("lists_changed", () => {
    if (state.es !== es) return;
    es.close();
    rebaseRaised(state.raisedMemory);
    clearTimeout(state.retryTimer);
    state.retryTimer = setTimeout(connect, listsReconnectDelay(Date.now(), state.listEditAt, Math.random()));
  });
  // Someone joined or left this channel: refresh the member list.
  es.addEventListener("members_changed", () => void loadSession());
  es.addEventListener("error", () => {
    if (state.es !== es) return;
    setConnection("Reconnecting…", false);
    if (es.readyState === EventSource.CLOSED) {
      // The browser gave up (for example a 401 or 403): check who we are, then retry.
      state.retryTimer = setTimeout(async () => {
        try {
          await api("/api/me");
        } catch (err) {
          if (/** @type {any} */ (err).status === 403) accessLost(403);
        }
        if (accessIsLost()) return;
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
    // Levels that move with the settings are not "raised".
    rebaseRaised(state.raisedMemory);
    connect();
  } catch (e) {
    notify("Settings not saved: " + /** @type {Error} */ (e).message, true);
    if (state.settings) fillSettingsForm(state.settings);
  }
}

/**
 * On a phone the Scoring block starts folded: the scan and its result come
 * first. Wider screens always show it (styles.css hides the button there).
 */
function wireSettingsFold() {
  const btn = byId("set-fold");
  const set = (/** @type {boolean} */ open) => {
    byId("settings").classList.toggle("folded", !open);
    btn.setAttribute("aria-expanded", String(open));
    btn.textContent = open ? "Hide" : "Show";
  };
  set(!(window.matchMedia && window.matchMedia("(max-width: 760px)").matches));
  btn.addEventListener("click", () => set(btn.getAttribute("aria-expanded") !== "true"));
}

async function submitScan() {
  const text = byId("paste").value;
  const system = byId("system").value;
  if (!text.trim()) {
    notify("Paste the local list first.", true);
    return;
  }
  byId("scan").disabled = true;
  try {
    await api("/api/scans", { method: "POST", body: JSON.stringify({ text, system: system.trim() }) });
    // What was typed while this was sending belongs to the next scan: keep it.
    const pasteSame = byId("paste").value === text;
    if (pasteSame) byId("paste").value = "";
    if (isPhone() && pasteSame && byId("system").value === system) {
      // Done here: put the keyboard and the paste box away for the result.
      byId("system").value = "";
      byId("paste").blur();
      byId("system").blur();
    }
    state.scanOpen = null;
    applyScanFold();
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

/**
 * Asks, then takes the system off the board. The card leaves on the
 * card_expired event every page of the board gets.
 * @param {number} id
 */
async function removeSystem(id) {
  const card = state.cards.get(id);
  const name = card ? systemName(card) : "this system";
  if (!window.confirm(removeConfirmText(name, !!(state.session && state.session.shared)))) return;
  try {
    await api("/api/sessions/current/systems/" + encodeURIComponent(String(id)), { method: "DELETE" });
  } catch (e) {
    notify("Could not remove " + name + ": " + /** @type {Error} */ (e).message, true);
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

/** Shows the notification switch when the browser has notifications. */
function wireNotifySwitch() {
  const box = /** @type {HTMLInputElement | null} */ (byId("notify"));
  if (!box) return;
  const label = /** @type {HTMLElement | null} */ (box.closest("label"));
  if (typeof Notification === "undefined") {
    if (label) label.hidden = true;
    return;
  }
  box.checked = notifyActive();
  box.addEventListener("change", async () => {
    const wanted = box.checked;
    const on = await toggleNotify(wanted);
    box.checked = on;
    if (wanted && !on) notify("Notifications are blocked for this site. Allow them in the browser's site settings.", true);
  });
}

async function start() {
  document.addEventListener("click", armAudio, { once: true });
  document.addEventListener("keydown", armAudio, { once: true });
  renderSession();
  byId("session-box").addEventListener("click", onSessionClick);
  byId("settings").addEventListener("change", (e) => {
    if (/** @type {HTMLElement} */ (e.target).id === "notify") return; // kept in this browser, not the account
    void saveSettings();
  });
  wireNotifySwitch();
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
  wireRichTips();
  wireBreakdown();
  wireKioskButton(byId("kiosk-btn"), () => renderDetailArea(true));
  wireSettingsFold();
  wirePhoneBar();
  applyCollapsed();
  renderAll();
  const tiles = byId("tiles");
  tiles.addEventListener("click", onTileClick);
  byId("dangers").addEventListener("click", onDangersClick);
  tiles.addEventListener("wheel", onTilesWheel, { passive: false });
  tiles.addEventListener("scroll", updateEdges, { passive: true });
  byId("tiles-toggle").addEventListener("click", toggleCollapsed);
  const detail = byId("detail");
  detail.addEventListener("click", onDetailClick);
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && standingFor) closeStandingMenu();
  });
  document.addEventListener("click", (e) => {
    const t = /** @type {HTMLElement} */ (e.target);
    if (standingFor && !t.closest("#standing-pop") && !t.closest("[data-standing-menu]")) closeStandingMenu();
  });
  detail.addEventListener("change", (e) => {
    const t = /** @type {HTMLInputElement} */ (e.target);
    if (t.id === "low-tg") setShowLow(t.checked);
  });
  window.addEventListener("resize", () => {
    updateEdges();
    updateTilesBelow();
    layoutDrivers();
    updateBelow();
  });
  const col = byId("tiles-col");
  col.addEventListener("scroll", scheduleTilesBelow, { passive: true });
  byId("tiles-below").addEventListener("click", () => {
    const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    col.scrollBy({ top: col.clientHeight * 0.8, behavior: reduce ? "auto" : "smooth" });
  });
  // Turned from or to the phone width: what was never chosen follows.
  window.matchMedia("(max-width: 760px)").addEventListener("change", () => {
    applyCollapsed();
    renderDetailArea(true);
  });
  window.addEventListener("resize", relayoutMembers);
  if (document.fonts) void document.fonts.ready.then(() => {
    relayoutMembers();
    layoutDrivers();
  });
  setInterval(tickAges, AGE_TICK_MS);
  renderDesktop("off");
  void pollDesktop();
  setInterval(() => void pollDesktop(), DESKTOP_POLL_MS);

  try {
    state.me = await api("/api/me");
    byId("who").textContent = state.me.user.username;
    if (state.me.user.provider === "eve") byId("who-via").textContent = "EVE";
    byId("admin-link").hidden = !state.me.permissions.can_manage_users;
    mountTabBar(!!state.me.permissions.can_manage_users);
    state.settings = await api("/api/me/settings");
    fillSettingsForm(state.settings);
  } catch (e) {
    notify("Could not load your account: " + /** @type {Error} */ (e).message, true);
  }
  // The session box does not wait for the stream; the stream reloads it again
  // when it opens or the session changes.
  void loadSession();
  connect();
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "main") {
  void start();
}
