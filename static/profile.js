// @ts-check
// Profile page: account, endpoints and tokens. Scoring
// settings live in the scan screen sidebar.
//
// A newly created token's secret is shown once, held only in the page's
// memory (never localStorage or the DOM after dismissal) and cleared on any
// navigation, including a back/forward cache restore.

const TOKEN_NAME_MAX = 64;

/** The secret of the token just created, or "". Memory only. */
let profileIssuedToken = "";

/** The addresses tokens are used with, as GET /api/me/endpoint gives them. */
let profileEndpoints = {};

/** This account cannot read kill activity, which pauses its tokens that would. */
let profileKillsPaused = false;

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

/**
 * What is wrong with the token's choices; "" when they are acceptable or were
 * never offered.
 * @param {boolean} allowed whether the user may choose
 * @param {boolean} scan
 * @param {boolean} read
 * @returns {string}
 */
function tokenPermsError(allowed, scan, read) {
  return allowed && !scan && !read ? "Pick at least one thing this token can do." : "";
}

/**
 * The POST /api/tokens body. A user who may not choose sends only the name,
 * which makes a token that sends scans and nothing else.
 * @param {string} name
 * @param {boolean} allowed
 * @param {boolean} scan
 * @param {boolean} read
 * @returns {{name: string, can_scan?: boolean, can_read_kills?: boolean}}
 */
function tokenRequest(name, allowed, scan, read) {
  return allowed ? { name, can_scan: scan, can_read_kills: read } : { name };
}

/**
 * The address for each thing a new token can do.
 * @param {boolean} scan
 * @param {boolean} read
 * @param {{url?: string, activity_url?: string}} endpoints
 * @returns {{label: string, url: string}[]}
 */
function tokenAddresses(scan, read, endpoints) {
  const out = [];
  if (scan && endpoints.url) out.push({ label: "Scans", url: endpoints.url });
  if (read && endpoints.activity_url) out.push({ label: "Kill activity", url: endpoints.activity_url });
  return out;
}

/**
 * Copy rows for the new-token panel.
 * @param {{label: string, url: string}[]} addresses
 * @returns {string}
 */
function renderTokenAddresses(addresses) {
  return addresses
    .map((a) =>
      '<div><span class="lbl">' + escapeHtml(a.label) + ' address</span><div class="copy-row"><code>' + escapeHtml(a.url) + "</code>" +
      '<button class="btn" type="button" data-copy-address="' + escapeHtml(a.url) + '" aria-label="Copy ' + escapeHtml(a.label) + ' address">Copy</button></div></div>')
    .join("");
}

const PC_ICON = '<svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true"><rect x="1.5" y="2.5" width="13" height="8.5" fill="none" stroke="currentColor" stroke-width="1.4"/><path d="M5 14h6M8 11v3" stroke="currentColor" stroke-width="1.4"/></svg>';

/** A token used within this long ago shows as live. */
const TOKEN_LIVE_MS = 5 * 60 * 1000;

/**
 * Rows of the token table. Never contains a token secret.
 * @param {any[]} tokens
 * @param {number} [now]
 * @param {string} [freshId] id of the token just created, tagged "New"
 * @param {boolean} [paused] the account cannot read kill activity
 * @returns {string}
 */
function renderTokenRows(tokens, now, freshId, paused) {
  const at = now == null ? Date.now() : now;
  return (tokens || [])
    .map((t) => {
      const used = t.last_used_at
        ? at - new Date(t.last_used_at).getTime() < TOKEN_LIVE_MS
          ? '<span class="used-live">' + escapeHtml(formatAge(t.last_used_at, at)) + "</span>"
          : escapeHtml(formatAge(t.last_used_at, at))
        : '<span class="never">never</span>';
      const fresh = freshId && t.id === freshId;
      const tags = killTokenTags(t, !!paused) + (t.can_scan === false ? '<span class="tag">No scans</span>' : "");
      return (
        '<tr class="' + (fresh ? "fresh" : "") + '"><td data-label="Name"><span class="t-name">' + PC_ICON + escapeHtml(t.name) + "</span>" +
        (tags ? '<span class="t-tags">' + tags + "</span>" : "") +
        '<span class="t-id">…' + escapeHtml(String(t.id).slice(-4)) + "</span>" +
        (fresh ? '<span class="new-tag">New</span>' : "") + "</td>" +
        '<td data-label="Created">' + escapeHtml(formatAge(t.created_at, at)) + "</td>" +
        '<td data-label="Last used">' + used + "</td>" +
        '<td class="act" data-label=""><button type="button" class="btn btn-danger btn-sm" data-revoke="' + escapeHtml(t.id) + '">Revoke</button></td></tr>'
      );
    })
    .join("");
}

/**
 * What the Paused tags in the token table mean, or "" when there are none.
 * @param {any[]} tokens
 * @param {boolean} paused the account cannot read kill activity
 * @returns {string}
 */
function pausedNote(tokens, paused) {
  const reading = paused ? tokens.filter((t) => t.can_read_kills) : [];
  if (!reading.length) return "";
  return (
    "Paused: this account can't read kill activity right now, so its tokens can't either. They work again if an admin switches it back on." +
    (reading.some((t) => t.can_scan !== false) ? " A paused token that can also send scans still sends them." : "")
  );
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
  if (p.can_read_api) chips.push("Can share kill activity");
  if (!chips.length) return '<li class="perm perm-none">No permissions yet</li>';
  return chips.map((c) => '<li class="perm">' + escapeHtml(c) + "</li>").join("");
}

/**
 * Rows of the linked logins list: the account's own login first. EVE names
 * link to zKillboard; linked logins other than the current one get Unlink.
 * @param {any[]} logins
 * @returns {string}
 */
function renderLogins(logins) {
  return (logins || [])
    .map((l) => {
      const eve = l.provider === "eve";
      const name = escapeHtml(l.username || l.id);
      const zk = eve ? zkillCharacterURL(l.id) : "";
      const label = zk ? '<a href="' + escapeHtml(zk) + '" target="_blank" rel="noopener">' + name + "</a>" : name;
      const tags =
        '<span class="login-kind">' + (eve ? "EVE" : "Discord") + "</span>" +
        (l.primary ? '<span class="login-tag">Main</span>' : "") +
        (l.current ? '<span class="login-tag login-now">Signed in now</span>' : "");
      const act = !l.primary && !l.current
        ? '<button type="button" class="btn btn-ghost btn-sm" data-unlink="' + escapeHtml(l.id) + '">Unlink</button>'
        : "";
      return '<li class="login"><span class="login-name">' + label + "</span>" + tags + '<span class="login-act">' + act + "</span></li>";
    })
    .join("");
}

/**
 * The notice for a ?linked= / ?link_error= return from a link round trip, or "".
 * @param {string} search location.search
 * @returns {{msg: string, error: boolean} | null}
 */
function linkNotice(search) {
  const q = new URLSearchParams(search || "");
  const linked = q.get("linked");
  if (linked === "already") return { msg: "That login is already part of this account.", error: false };
  if (linked) {
    const what = linked === "eve" ? "EVE character" : "Discord account";
    return { msg: q.get("merged") ? what + " linked, and its account merged into this one." : what + " linked.", error: false };
  }
  const err = q.get("link_error");
  if (err === "removed") return { msg: "That login was removed by an admin and can't be linked. Ask an admin to add it again.", error: true };
  if (err === "session") return { msg: "Linking stopped: you were signed in as someone else when it finished. Try again.", error: true };
  if (err) return { msg: "Could not link that login. Try again.", error: true };
  return null;
}

/** @param {any} me */
function showLogins(me) {
  byId("logins").innerHTML = renderLogins(me.logins);
  for (const btn of Array.from(byId("logins").querySelectorAll("[data-unlink]"))) {
    const id = btn.getAttribute("data-unlink") || "";
    confirmButton(btn, "Click again to unlink", () => void unlinkLogin(id));
  }
  const p = me.link_providers || {};
  byId("link-discord").hidden = !p.discord;
  byId("link-eve").hidden = !p.eve;
}

/** @param {string} id */
async function unlinkLogin(id) {
  try {
    await api("/api/me/logins/" + encodeURIComponent(id), { method: "DELETE" });
    notify("Login unlinked.");
    showLogins(await api("/api/me"));
  } catch (e) {
    notify("Could not unlink the login: " + /** @type {Error} */ (e).message, true);
  }
}

/**
 * @param {string} token
 * @param {string} name the name the token was created with
 * @param {{label: string, url: string}[]} addresses where the token is used
 */
function showPlainToken(token, name, addresses) {
  profileIssuedToken = token;
  byId("new-token").textContent = token;
  byId("secret-for").textContent = name;
  const list = byId("new-token-addresses");
  list.innerHTML = renderTokenAddresses(addresses);
  for (const btn of Array.from(list.querySelectorAll("[data-copy-address]"))) {
    btn.addEventListener("click", async () => {
      notify((await copyText(btn.getAttribute("data-copy-address") || "")) ? "Address copied." : "Select the address and press Ctrl+C to copy it.");
    });
  }
  byId("new-token-panel").hidden = false;
}

function hidePlainToken() {
  profileIssuedToken = "";
  byId("new-token").textContent = "";
  byId("new-token-addresses").innerHTML = "";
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
  byId("token-rows").innerHTML = renderTokenRows(tokens, undefined, freshId, profileKillsPaused);
  bindRevokeButtons(byId("token-rows"));
  const note = pausedNote(tokens, profileKillsPaused);
  byId("token-paused").textContent = note;
  byId("token-paused").hidden = !note;
  byId("token-table").hidden = tokens.length === 0;
  byId("token-empty").hidden = tokens.length > 0;
  byId("token-count").textContent = String(tokens.length);
}

async function createToken() {
  const name = byId("token-name").value.trim();
  const allowed = !byId("token-perms").hidden;
  // A user without the choices always gets a token that only sends scans.
  const scan = !allowed || byId("token-scan").checked;
  const read = allowed && byId("token-read").checked;
  const err = tokenNameError(name) || tokenPermsError(allowed, scan, read);
  byId("token-error").textContent = err;
  if (err) return;
  byId("token-create").disabled = true;
  try {
    const out = await api("/api/tokens", { method: "POST", body: JSON.stringify(tokenRequest(name, allowed, scan, read)) });
    byId("token-name").value = "";
    byId("token-scan").checked = true;
    byId("token-read").checked = false;
    showPlainToken(out.token, name, tokenAddresses(scan, read, profileEndpoints));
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
  byId("copy-endpoint").addEventListener("click", async () => {
    notify((await copyText(byId("endpoint").value)) ? "Endpoint copied." : "Press Ctrl+C to copy the selected address.");
  });
  byId("copy-activity").addEventListener("click", async () => {
    notify((await copyText(byId("activity-url").value)) ? "Endpoint copied." : "Select the address and press Ctrl+C to copy it.");
  });

  try {
    const me = await api("/api/me");
    const name = String(me.user.username || "");
    byId("who").textContent = name;
    byId("acct-name").textContent = name;
    const current = (me.logins || []).find((/** @type {any} */ l) => l.current);
    if (current && current.provider === "eve") {
      byId("acct-via").textContent = "Signed in with EVE Online";
      // SVG elements have no .hidden property: set the attribute itself.
      byId("acct-via-icon").setAttribute("hidden", "");
      byId("acct-via-eve").removeAttribute("hidden");
    }
    if (me.user.provider === "eve") {
      byId("acct-provider").textContent = "EVE Online";
    }
    const initial = escapeHtml(name.slice(0, 1).toUpperCase());
    byId("acct-av").innerHTML = initial + avatarImg(me.user.avatar_url, 128);
    byId("top-av").innerHTML = initial + avatarImg(me.user.avatar_url, 64);
    byId("perms").innerHTML = renderPermissions(me.permissions);
    profileKillsPaused = killReadsPaused(me.permissions);
    byId("token-perms").hidden = !(me.permissions && me.permissions.can_read_api);
    showLogins(me);
    const ln = linkNotice(window.location.search);
    if (ln) {
      notify(ln.msg, ln.error);
      history.replaceState(null, "", "/profile");
    }
    byId("admin-link").hidden = !(me.permissions && me.permissions.can_manage_users);
    mountTabBar(!!(me.permissions && me.permissions.can_manage_users));
    profileEndpoints = await api("/api/me/endpoint");
    byId("endpoint").value = profileEndpoints.url;
    byId("activity-url").value = profileEndpoints.activity_url || "";
    byId("activity-endpoint").hidden = !profileEndpoints.activity_url;
    await loadTokens();
  } catch (e) {
    notify("Could not load your profile: " + /** @type {Error} */ (e).message, true);
  }
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "profile") {
  wireStandingsBlock(byId("standings"), "personal");
  void startProfile();
}
