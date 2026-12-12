// @ts-check
// Profile page: desktop endpoint, desktop tokens and personal filter defaults.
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

/**
 * Rows of the token table. Never contains a token secret.
 * @param {any[]} tokens
 * @param {number} [now]
 * @returns {string}
 */
function renderTokenRows(tokens, now) {
  return (tokens || [])
    .map(
      (t) =>
        "<tr><td>" + escapeHtml(t.name) + "</td>" +
        "<td>" + escapeHtml(formatAge(t.created_at, now)) + "</td>" +
        "<td>" + escapeHtml(t.last_used_at ? formatAge(t.last_used_at, now) : "never") + "</td>" +
        '<td><button type="button" class="danger" data-revoke="' + escapeHtml(t.id) + '">Revoke</button></td></tr>',
    )
    .join("");
}

/** @param {string} token */
function showPlainToken(token) {
  profileIssuedToken = token;
  byId("new-token").textContent = token;
  byId("new-token-panel").hidden = false;
}

function hidePlainToken() {
  profileIssuedToken = "";
  byId("new-token").textContent = "";
  byId("new-token-panel").hidden = true;
}

async function loadTokens() {
  const data = await api("/api/tokens");
  const tokens = (data && data.tokens) || [];
  byId("token-rows").innerHTML = renderTokenRows(tokens);
  byId("token-empty").hidden = tokens.length > 0;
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
    showPlainToken(out.token);
    await loadTokens();
  } catch (e) {
    byId("token-error").textContent = "Could not create the token: " + /** @type {Error} */ (e).message;
  } finally {
    byId("token-create").disabled = false;
  }
}

/** @param {string} id */
async function revokeToken(id) {
  if (!window.confirm("Revoke this token? The desktop app using it stops working.")) return;
  try {
    await api("/api/tokens/" + encodeURIComponent(id), { method: "DELETE" });
    notify("Token revoked.");
    await loadTokens();
  } catch (e) {
    notify("Could not revoke the token: " + /** @type {Error} */ (e).message, true);
  }
}

async function saveProfileSettings() {
  try {
    fillSettingsForm(await api("/api/me/settings", { method: "PUT", body: JSON.stringify(readSettingsForm()) }));
    notify("Settings saved.");
  } catch (e) {
    notify("Settings not saved: " + /** @type {Error} */ (e).message, true);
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
  byId("dismiss-token").addEventListener("click", hidePlainToken);
  byId("copy-token").addEventListener("click", async () => {
    notify((await copyText(profileIssuedToken)) ? "Token copied." : "Select the token and press Ctrl+C to copy it.");
  });
  byId("copy-endpoint").addEventListener("click", async () => {
    notify((await copyText(byId("endpoint").value)) ? "Endpoint copied." : "Press Ctrl+C to copy the selected address.");
  });
  byId("token-rows").addEventListener("click", (/** @type {MouseEvent} */ e) => {
    const btn = /** @type {HTMLElement} */ (e.target).closest("[data-revoke]");
    if (btn) void revokeToken(btn.getAttribute("data-revoke") || "");
  });
  byId("settings").addEventListener("change", () => void saveProfileSettings());

  try {
    const me = await api("/api/me");
    byId("who").textContent = me.user.username;
    byId("endpoint").value = (await api("/api/me/endpoint")).url;
    fillSettingsForm(await api("/api/me/settings"));
    await loadTokens();
  } catch (e) {
    notify("Could not load your profile: " + /** @type {Error} */ (e).message, true);
  }
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "profile") {
  void startProfile();
}
