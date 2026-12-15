// @ts-check
// Profile page: account, desktop endpoint and desktop tokens. Scoring
// settings live in the scan screen sidebar.
//
// A newly created token's secret is shown once, held only in the page's
// memory (never localStorage or the DOM after dismissal) and cleared on any
// navigation, including a back/forward cache restore.

const TOKEN_NAME_MAX = 64;

/** The secret of the token just created, or "". Memory only. */
let profileIssuedToken = "";

/**
 * Client-side check of a token name; "" when it is acceptable.
 * @param {string} name
 * @returns {string}
 */
function tokenNameError(name) {
  const n = [...String(name).trim()].length;
  if (n < 1 || n > TOKEN_NAME_MAX) return "Name must be 1 to " + TOKEN_NAME_MAX + " characters.";
  return "";
}

const PC_ICON = '<svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true"><rect x="1.5" y="2.5" width="13" height="8.5" fill="none" stroke="currentColor" stroke-width="1.4"/><path d="M5 14h6M8 11v3" stroke="currentColor" stroke-width="1.4"/></svg>';

/** A token used within this long ago shows as live. */
const TOKEN_LIVE_MS = 5 * 60 * 1000;

/**
 * Rows of the token table. Never contains a token secret.
 * @param {any[]} tokens
 * @param {number} [now]
 * @param {string} [freshId] id of the token just created, tagged "New"
 * @returns {string}
 */
function renderTokenRows(tokens, now, freshId) {
  const at = now == null ? Date.now() : now;
  return (tokens || [])
    .map((t) => {
      const used = t.last_used_at
        ? at - new Date(t.last_used_at).getTime() < TOKEN_LIVE_MS
          ? '<span class="used-live">' + escapeHtml(formatAge(t.last_used_at, at)) + "</span>"
          : escapeHtml(formatAge(t.last_used_at, at))
        : '<span class="never">never</span>';
      const fresh = freshId && t.id === freshId;
      return (
        '<tr class="' + (fresh ? "fresh" : "") + '"><td><span class="t-name">' + PC_ICON + escapeHtml(t.name) + "</span>" +
        '<span class="t-id">…' + escapeHtml(String(t.id).slice(-4)) + "</span>" +
        (fresh ? '<span class="new-tag">New</span>' : "") + "</td>" +
        "<td>" + escapeHtml(formatAge(t.created_at, at)) + "</td>" +
        "<td>" + used + "</td>" +
        '<td class="act"><button type="button" class="btn btn-danger btn-sm" data-revoke="' + escapeHtml(t.id) + '">Revoke</button></td></tr>'
      );
    })
    .join("");
}

/**
 * Permission chips for the account block.
 * @param {any} perms
 * @returns {string}
 */
function renderPermissions(perms) {
  const p = perms || {};
  const chips = [];
  if (p.is_super_admin) chips.push("Super admin");
  if (p.can_lookup) chips.push("Can look up");
  if (p.can_manage_users) chips.push("Can manage users");
  if (!chips.length) return '<li class="perm perm-none">No permissions yet</li>';
  return chips.map((c) => '<li class="perm">' + escapeHtml(c) + "</li>").join("");
}

/**
 * What the Local Threat desktop app reads from the clipboard to connect.
 * @param {string} endpoint
 * @param {string} token
 * @returns {string}
 */
function desktopConnectionString(endpoint, token) {
  return "local-threat:v1:" + endpoint + "#" + token;
}

/**
 * @param {string} token
 * @param {string} name the name the token was created with
 */
function showPlainToken(token, name) {
  profileIssuedToken = token;
  byId("new-token").textContent = token;
  byId("secret-for").textContent = name;
  byId("new-token-panel").hidden = false;
}

function hidePlainToken() {
  profileIssuedToken = "";
  byId("new-token").textContent = "";
  byId("new-token-panel").hidden = true;
}

/**
 * Makes each Revoke button in the table a two-click confirm.
 * @param {{querySelectorAll: (sel: string) => ArrayLike<any>}} root
 */
function bindRevokeButtons(root) {
  for (const btn of Array.from(root.querySelectorAll("[data-revoke]"))) {
    const id = btn.getAttribute("data-revoke") || "";
    confirmButton(btn, "Click again to revoke", () => void revokeToken(id));
  }
}

/** @param {string} [freshId] */
async function loadTokens(freshId) {
  const data = await api("/api/tokens");
  const tokens = (data && data.tokens) || [];
  byId("token-rows").innerHTML = renderTokenRows(tokens, undefined, freshId);
  bindRevokeButtons(byId("token-rows"));
  byId("token-table").hidden = tokens.length === 0;
  byId("token-empty").hidden = tokens.length > 0;
  byId("token-count").textContent = String(tokens.length);
}

async function createToken() {
  const name = byId("token-name").value.trim();
  const err = tokenNameError(name);
  byId("token-error").textContent = err;
  if (err) return;
  byId("token-create").disabled = true;
  try {
    const out = await api("/api/tokens", { method: "POST", body: JSON.stringify({ name }) });
    byId("token-name").value = "";
    showPlainToken(out.token, name);
    await loadTokens(out.id);
  } catch (e) {
    byId("token-error").textContent = "Could not create the token: " + /** @type {Error} */ (e).message;
  } finally {
    byId("token-create").disabled = false;
  }
}

/** @param {string} id */
async function revokeToken(id) {
  try {
    await api("/api/tokens/" + encodeURIComponent(id), { method: "DELETE" });
    notify("Token revoked.");
    await loadTokens();
  } catch (e) {
    notify("Could not revoke the token: " + /** @type {Error} */ (e).message, true);
  }
}

async function startProfile() {
  window.addEventListener("pagehide", hidePlainToken);
  window.addEventListener("pageshow", (/** @type {PageTransitionEvent} */ e) => {
    if (e.persisted) hidePlainToken();
  });
  byId("token-form").addEventListener("submit", (/** @type {Event} */ e) => {
    e.preventDefault();
    void createToken();
  });
  byId("dismiss-token").addEventListener("click", () => {
    hidePlainToken();
    loadTokens().catch((e) => notify("Could not refresh the tokens: " + /** @type {Error} */ (e).message, true));
    byId("token-name").focus();
  });
  byId("copy-token").addEventListener("click", async () => {
    notify((await copyText(profileIssuedToken)) ? "Token copied." : "Select the token and press Ctrl+C to copy it.");
  });
  byId("copy-desktop").addEventListener("click", async () => {
    const text = desktopConnectionString(byId("endpoint").value, profileIssuedToken);
    notify((await copyText(text)) ? "Copied. In the desktop app, press Connect from clipboard." : "Could not copy. Try again.");
  });
  byId("copy-endpoint").addEventListener("click", async () => {
    notify((await copyText(byId("endpoint").value)) ? "Endpoint copied." : "Press Ctrl+C to copy the selected address.");
  });

  try {
    const me = await api("/api/me");
    const name = String(me.user.username || "");
    byId("who").textContent = name;
    byId("acct-name").textContent = name;
    const initial = escapeHtml(name.slice(0, 1).toUpperCase());
    byId("acct-av").innerHTML = initial + avatarImg(me.user.avatar_url, 128);
    byId("top-av").innerHTML = initial + avatarImg(me.user.avatar_url, 64);
    byId("perms").innerHTML = renderPermissions(me.permissions);
    byId("admin-link").hidden = !(me.permissions && me.permissions.can_manage_users);
    byId("endpoint").value = (await api("/api/me/endpoint")).url;
    await loadTokens();
  } catch (e) {
    notify("Could not load your profile: " + /** @type {Error} */ (e).message, true);
  }
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "profile") {
  wireStandingsBlock(byId("standings"), "personal");
  void startProfile();
}
