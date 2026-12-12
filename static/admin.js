// @ts-check
// Admin page: users and their tokens, open channels and data health.
//
// The render* functions return HTML strings (every server string escaped) and
// are tested by scripts/admin.test.cjs.

const HEALTH_REFRESH_MS = 30000;
/** Live feed lag above this is shown as a problem. */
const LAG_WARN_SECONDS = 600;
const DISCORD_ID_RE = /^[0-9]{17,20}$/;

/**
 * Client-side check of the add-user form's Discord ID; "" when valid.
 * @param {string} id
 * @returns {string}
 */
function addUserError(id) {
  if (!DISCORD_ID_RE.test(String(id).trim())) return "Discord user IDs are 17 to 20 digits (numbers only).";
  return "";
}

/**
 * "2h 5m" style duration.
 * @param {number} secs
 * @returns {string}
 */
function formatDuration(secs) {
  const s = Math.max(0, Math.round(secs));
  if (s < 60) return s + "s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + "m " + (s % 60) + "s";
  const h = Math.floor(m / 60);
  if (h < 48) return h + "h " + (m % 60) + "m";
  return Math.floor(h / 24) + "d " + (h % 24) + "h";
}

/**
 * @param {string | null | undefined} iso
 * @returns {string}
 */
function formatWhen(iso) {
  if (!iso) return "never";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString().replace("T", " ").slice(0, 16) + " UTC";
}

/** @param {number} x fraction 0..1 */
function percent(x) {
  return (x * 100).toFixed(1) + "%";
}

/**
 * @param {any[]} users
 * @param {Record<string, any[]>} tokensByUser
 * @param {string} [meId] the signed-in admin, who cannot remove themselves here
 * @param {number} [now]
 * @returns {string}
 */
function renderUsers(users, tokensByUser, meId, now) {
  return (users || [])
    .map((u) => {
      const id = escapeHtml(u.user_id);
      const who = escapeHtml(u.username || "(not signed in yet)") + ' <span class="tag">' + id + "</span>";
      const toks = (tokensByUser && tokensByUser[u.user_id]) || [];
      const tokenCell = toks.length
        ? toks
            .map(
              (t) =>
                '<span class="token-chip">' + escapeHtml(t.name) + " (" +
                escapeHtml(t.last_used_at ? "used " + formatAge(t.last_used_at, now) : "never used") + ')' +
                ' <button type="button" class="link" data-revoke-token="' + escapeHtml(t.id) + '">revoke</button></span>',
            )
            .join(" ")
        : '<span class="tag">none</span>';
      if (u.is_super_admin) {
        return (
          "<tr><td>" + who + ' <span class="badge-super">super-admin</span></td>' +
          '<td colspan="2" class="tag">Managed in the server configuration</td>' +
          "<td>" + escapeHtml(formatAge(u.last_active_at, now)) + "</td><td>" + tokenCell + "</td><td></td></tr>"
        );
      }
      const box = (/** @type {string} */ perm, /** @type {boolean} */ on, /** @type {string} */ label) =>
        '<input type="checkbox" data-perm="' + perm + '" data-user="' + id + '"' + (on ? " checked" : "") +
        ' aria-label="' + escapeHtml(label + " for " + (u.username || u.user_id)) + '">';
      const remove = u.user_id === meId
        ? ""
        : '<button type="button" class="danger" data-remove="' + id + '" data-name="' + escapeHtml(u.username || u.user_id) + '">Remove</button>';
      return (
        "<tr><td>" + who + "</td><td>" + box("can_lookup", u.can_lookup, "Can look up") + "</td><td>" +
        box("can_manage_users", u.can_manage_users, "Can manage users") + "</td><td>" +
        escapeHtml(formatAge(u.last_active_at, now)) + "</td><td>" + tokenCell + "</td><td>" + remove + "</td></tr>"
      );
    })
    .join("");
}

/**
 * @param {any[]} channels
 * @param {number} [now]
 * @returns {string}
 */
function renderChannels(channels, now) {
  return (channels || [])
    .map((c) => {
      const names = (c.members || []).map((/** @type {any} */ m) => escapeHtml(m.username || m.user_id)).join(", ");
      return (
        "<tr><td>" + escapeHtml(c.owner_name || c.owner_id) + "</td><td>" + escapeHtml(c.member_count) +
        (names ? ' <span class="tag">' + names + "</span>" : "") + "</td><td>" + escapeHtml(formatAge(c.created_at, now)) +
        '</td><td><button type="button" class="danger" data-end-channel="' + escapeHtml(c.id) + '">End</button></td></tr>'
      );
    })
    .join("");
}

/**
 * The data health panel.
 * @param {any} h the /api/admin/health response
 * @returns {string}
 */
function renderHealth(h) {
  const live = (h && h.live) || {};
  const bf = (h && h.backfill) || { done: 0, total: 0 };
  const gaps = (h && h.gaps) || [];
  let html = "";

  if (live.banned) {
    html += '<div class="alert-banner" role="alert"><strong>Ingest is STOPPED: zKillboard has banned this server.</strong> ' +
      "Reason: " + escapeHtml(live.ban_reason || "unknown") + ". No new kills arrive until this is resolved.</div>";
  }
  if (live.error) {
    html += '<div class="alert-banner warn" role="alert"><strong>Last ingest error:</strong> ' + escapeHtml(live.error) + "</div>";
  }

  const lag = live.lag_seconds;
  const lagBad = lag == null || lag > LAG_WARN_SECONDS;
  html += '<dl class="health">';
  html += "<dt>Live feed lag</dt><dd" + (lagBad ? ' class="bad"' : ' class="good"') + ">" +
    (lag == null ? "no kills ingested yet" : escapeHtml(formatDuration(lag)) + " behind (newest kill " + escapeHtml(formatWhen(live.last_kill_time)) + ")") + "</dd>";
  html += "<dt>Checkpoint</dt><dd>" + (live.checkpoint == null ? "none yet" : escapeHtml(live.checkpoint)) +
    (live.last_success ? ' <span class="tag">last success ' + escapeHtml(formatWhen(live.last_success)) + "</span>" : "") + "</dd>";

  const pct = bf.total > 0 ? Math.round((bf.done / bf.total) * 100) : 0;
  html += "<dt>Backfill</dt><dd>" +
    '<div class="bar" role="progressbar" aria-valuemin="0" aria-valuemax="' + escapeHtml(bf.total) + '" aria-valuenow="' + escapeHtml(bf.done) +
    '" aria-label="Backfill days done"><div class="bar-fill" style="width:' + pct + '%"></div></div> ' +
    escapeHtml(bf.done) + " of " + escapeHtml(bf.total) + " days done";
  const extra = [];
  if (bf.partial) extra.push(escapeHtml(bf.partial) + " partial");
  if (bf.unavailable) extra.push(escapeHtml(bf.unavailable) + " unavailable");
  if (bf.failed) extra.push(escapeHtml(bf.failed) + " failed");
  if (extra.length) html += ' <span class="bad">(' + extra.join(", ") + ")</span>";
  html += "</dd>";

  html += "<dt>Open gaps</dt><dd>";
  if (gaps.length) {
    html += '<ul class="gaps">' + gaps.map((/** @type {any} */ g) =>
      "<li>" + escapeHtml(formatWhen(g.from)) + " to " + escapeHtml(formatWhen(g.to)) + "</li>").join("") + "</ul>";
  } else {
    html += '<span class="good">none</span>';
  }
  html += "</dd>";

  const lb = h && h.labels;
  html += "<dt>Approximate label match</dt><dd>";
  if (lb) {
    html += "ganked " + escapeHtml(percent(lb.ganked_match)) + ' <span class="tag">(' + escapeHtml(lb.ganked_sample) + " kills)</span>, padding " +
      escapeHtml(percent(lb.padding_match)) + ' <span class="tag">(' + escapeHtml(lb.padding_sample) + " kills)</span>";
  } else {
    html += '<span class="tag">' + (h && h.labels_computing ? "computing…" : "not available yet") + "</span>";
  }
  html += "</dd>";

  html += "<dt>Enrichment queue</dt><dd>" + escapeHtml((h && h.enrichment && h.enrichment.queued) || 0) + " pilots waiting</dd>";
  html += "</dl>";
  return html;
}

// ---------------------------------------------------------------------------
// Page wiring. Runs only on the admin page.

const adminState = {
  /** @type {any} */
  me: null,
  /** @type {any} */
  timer: null,
};

async function loadHealth() {
  try {
    const h = await api("/api/admin/health");
    byId("health").innerHTML = renderHealth(h);
    byId("health-updated").textContent = "(updated " + new Date().toLocaleTimeString() + ")";
  } catch (e) {
    byId("health").innerHTML = '<div class="alert-banner warn" role="alert">Could not load data health: ' +
      escapeHtml(/** @type {Error} */ (e).message) + "</div>";
  }
}

async function loadUsers() {
  const data = await api("/api/admin/users");
  const users = (data && data.users) || [];
  /** @type {Record<string, any[]>} */
  const tokensByUser = {};
  await Promise.all(
    users.map(async (/** @type {any} */ u) => {
      try {
        tokensByUser[u.user_id] = ((await api("/api/admin/users/" + encodeURIComponent(u.user_id) + "/tokens")) || {}).tokens || [];
      } catch {
        tokensByUser[u.user_id] = [];
      }
    }),
  );
  byId("user-rows").innerHTML = renderUsers(users, tokensByUser, adminState.me && adminState.me.user.id);
}

async function loadChannels() {
  const data = await api("/api/admin/channels");
  const channels = (data && data.channels) || [];
  byId("channel-rows").innerHTML = renderChannels(channels);
  byId("channel-empty").hidden = channels.length > 0;
}

async function submitAddUser() {
  const id = byId("add-id").value.trim();
  const err = addUserError(id);
  byId("add-error").textContent = err;
  if (err) return;
  byId("add-submit").disabled = true;
  try {
    await api("/api/admin/users", {
      method: "POST",
      body: JSON.stringify({ user_id: id, can_lookup: byId("add-lookup").checked, can_manage_users: byId("add-manage").checked }),
    });
    byId("add-id").value = "";
    notify("User added.");
    await loadUsers();
  } catch (e) {
    byId("add-error").textContent = "Could not add the user: " + /** @type {Error} */ (e).message;
  } finally {
    byId("add-submit").disabled = false;
  }
}

/** @param {HTMLInputElement} box */
async function togglePermission(box) {
  const id = box.getAttribute("data-user") || "";
  const perm = box.getAttribute("data-perm") || "";
  try {
    await api("/api/admin/users/" + encodeURIComponent(id), { method: "PATCH", body: JSON.stringify({ [perm]: box.checked }) });
    notify("Permissions updated. The user was signed out and must log in again.");
  } catch (e) {
    notify("Could not update permissions: " + /** @type {Error} */ (e).message, true);
  }
  await loadUsers();
}

/** @param {string} id @param {string} name */
async function removeUser(id, name) {
  if (!window.confirm("Remove " + name + "? Their tokens stop working and their channels end.")) return;
  try {
    await api("/api/admin/users/" + encodeURIComponent(id), { method: "DELETE" });
    notify("User removed.");
  } catch (e) {
    notify("Could not remove the user: " + /** @type {Error} */ (e).message, true);
  }
  await Promise.all([loadUsers(), loadChannels()]);
}

/** @param {string} id */
async function revokeUserToken(id) {
  if (!window.confirm("Revoke this token?")) return;
  try {
    await api("/api/admin/tokens/" + encodeURIComponent(id), { method: "DELETE" });
    notify("Token revoked.");
  } catch (e) {
    notify("Could not revoke the token: " + /** @type {Error} */ (e).message, true);
  }
  await loadUsers();
}

/** @param {string} id */
async function endAnyChannel(id) {
  if (!window.confirm("End this channel? Everyone in it goes back to their personal session.")) return;
  try {
    await api("/api/admin/channels/" + encodeURIComponent(id) + "/end", { method: "POST", body: "{}" });
    notify("Channel ended.");
  } catch (e) {
    notify("Could not end the channel: " + /** @type {Error} */ (e).message, true);
  }
  await loadChannels();
}

async function startAdmin() {
  byId("add-user").addEventListener("submit", (/** @type {Event} */ e) => {
    e.preventDefault();
    void submitAddUser();
  });
  byId("user-rows").addEventListener("change", (/** @type {Event} */ e) => {
    const box = /** @type {HTMLInputElement} */ (e.target);
    if (box.matches && box.matches("input[data-perm]")) void togglePermission(box);
  });
  byId("user-rows").addEventListener("click", (/** @type {MouseEvent} */ e) => {
    const el = /** @type {HTMLElement} */ (e.target);
    const rm = el.closest("[data-remove]");
    if (rm) return void removeUser(rm.getAttribute("data-remove") || "", rm.getAttribute("data-name") || "");
    const tok = el.closest("[data-revoke-token]");
    if (tok) void revokeUserToken(tok.getAttribute("data-revoke-token") || "");
  });
  byId("channel-rows").addEventListener("click", (/** @type {MouseEvent} */ e) => {
    const btn = /** @type {HTMLElement} */ (e.target).closest("[data-end-channel]");
    if (btn) void endAnyChannel(btn.getAttribute("data-end-channel") || "");
  });

  try {
    adminState.me = await api("/api/me");
    byId("who").textContent = adminState.me.user.username;
  } catch (e) {
    notify("Could not load your account: " + /** @type {Error} */ (e).message, true);
  }
  adminState.timer = setInterval(() => {
    if (!document.hidden) void loadHealth();
  }, HEALTH_REFRESH_MS);
  try {
    await Promise.all([loadHealth(), loadUsers(), loadChannels()]);
  } catch (e) {
    notify("Could not load the admin data: " + /** @type {Error} */ (e).message, true);
  }
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "admin") {
  void startAdmin();
}
