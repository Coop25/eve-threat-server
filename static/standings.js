// @ts-check
// Blue and watch lists: the card row menu (scan page) and the list blocks
// (profile and admin pages). Blue capsuleers never raise a verdict; watched
// ones are raised to at least the entry's level. The server applies both;
// these helpers only show and edit the lists.

/** Kinds as the page says them. */
const STANDING_KIND_WORD = { character: "capsuleer", corporation: "corporation", alliance: "alliance" };
/** The longest note the server accepts. */
const STANDING_NOTE_MAX = 200;

/**
 * The entities a row's menu can put on a list: the capsuleer, then their
 * corporation and alliance when known.
 * @param {any} row
 * @returns {{kind: string, id: number, name: string, label: string}[]}
 */
function rowTargets(row) {
  /** @type {{kind: string, id: number, name: string, label: string}[]} */
  const out = [];
  const add = (/** @type {string} */ kind, /** @type {any} */ id, /** @type {any} */ name) => {
    const n = Number(id) || 0;
    if (n > 0) out.push({ kind, id: n, name: String(name || "#" + n), label: STANDING_KIND_WORD[kind] + ": " + String(name || "#" + n) });
  };
  add("character", row.character_id, row.name);
  add("corporation", row.corporation_id, row.corp_name);
  add("alliance", row.alliance_id, row.alliance_name);
  return out;
}

/** @param {any} row */
function isBlueRow(row) {
  return Boolean(row && row.standing && row.standing.standing === "blue");
}

/** @param {any} row */
function isWatchedRow(row) {
  return Boolean(row && row.standing && row.standing.standing === "watch");
}

/**
 * Whether the user may remove the list entry behind a mark.
 * @param {any} mark row.standing
 * @param {boolean} canServer
 */
function canEditMark(mark, canServer) {
  return Boolean(mark) && (mark.scope === "personal" || (mark.scope === "server" && canServer));
}

/**
 * One line describing the entry that applies to a row, e.g. "Watched
 * (server list, alliance): known gankers".
 * @param {any} mark
 */
function markText(mark) {
  const what = mark.standing === "blue" ? "Blue" : "Watched at " + String(mark.level || "high");
  const where = (mark.scope === "server" ? "server list" : "your list") + ", " + (STANDING_KIND_WORD[mark.kind] || "entry");
  return what + " (" + where + ")" + (mark.note ? ": " + mark.note : "");
}

/**
 * The row menu: what to list, the watch level, a note, whose list (only
 * user managers see "Everyone") and the actions. Remove shows when the row
 * has an entry the user may remove.
 * @param {any} row
 * @param {boolean} canServer
 * @returns {string}
 */
function renderStandingMenu(row, canServer) {
  const targets = rowTargets(row);
  const mark = row.standing;
  let h = '<form class="st-menu" data-for="' + escapeHtml(row.character_id) + '">';
  h += '<p class="st-title">' + escapeHtml(row.name) + "</p>";
  if (mark) h += '<p class="st-now">' + escapeHtml(markText(mark)) + "</p>";
  h += '<label>Entry<select name="target">' +
    targets.map((t) => '<option value="' + escapeHtml(t.kind + ":" + t.id) + '">' + escapeHtml(t.label) + "</option>").join("") +
    "</select></label>";
  h += '<label>Watch level<select name="level"><option value="high" selected>High</option><option value="caution">Caution</option></select></label>';
  h += '<label>Note<input name="note" type="text" maxlength="' + STANDING_NOTE_MAX + '" placeholder="optional"></label>';
  if (canServer) {
    h += '<fieldset class="st-scope"><legend>List</legend>' +
      '<label><input type="radio" name="scope" value="personal" checked> Just me</label>' +
      '<label><input type="radio" name="scope" value="server"> Everyone</label></fieldset>';
  }
  h += '<div class="st-acts">' +
    '<button type="button" class="btn btn-sm" data-standing-act="blue">Mark blue</button>' +
    '<button type="button" class="btn btn-sm" data-standing-act="watch">Watch</button>' +
    (canEditMark(mark, canServer) ? '<button type="button" class="btn btn-sm btn-danger" data-standing-act="remove">Remove</button>' : "") +
    "</div></form>";
  return h;
}

/**
 * The request for a menu action. values are the form's fields: target
 * ("kind:id"), level, note and scope ("personal" or "server").
 * @param {any} row
 * @param {{target: string, level: string, note: string, scope: string}} values
 * @param {string} act "blue", "watch" or "remove"
 * @returns {{method: string, url: string, body?: string}}
 */
function standingRequest(row, values, act) {
  if (act === "remove") {
    const m = row.standing || {};
    const ids = { character: row.character_id, corporation: row.corporation_id, alliance: row.alliance_id };
    return { method: "DELETE", url: "/api/standings/" + encodeURIComponent(m.scope) + "/" + encodeURIComponent(m.kind) + "/" + encodeURIComponent(String(ids[m.kind] || 0)) };
  }
  const [kind, id] = String(values.target).split(":");
  const target = rowTargets(row).find((t) => t.kind === kind && String(t.id) === id);
  const body = {
    scope: values.scope === "server" ? "server" : "personal",
    kind,
    id: Number(id) || 0,
    name: target ? target.name : "",
    standing: act,
    level: act === "watch" ? values.level : "",
    note: String(values.note || "").trim(),
  };
  return { method: "POST", url: "/api/standings", body: JSON.stringify(body) };
}

/** Which entry decides a row: server blue > server watch > personal blue > personal watch. */
const STANDING_RANK = { "server:blue": 4, "server:watch": 3, "personal:blue": 2, "personal:watch": 1 };

/**
 * The message after a menu action. It says so when another entry (one that
 * outranks the new one, not the entry being replaced) still decides the row.
 * @param {any} row @param {any} values the menu form (target, scope)
 * @param {string} act "blue", "watch" or "remove"
 * @returns {string}
 */
function standingNotice(row, values, act) {
  if (act === "remove") return "Removed from the list.";
  const scope = values.scope === "server" ? "server" : "personal";
  const kind = String(values.target).split(":")[0];
  const base = act === "blue"
    ? (scope === "server" ? "Marked blue for everyone" : "Marked blue on your list")
    : (scope === "server" ? "Added to the watchlist for everyone" : "Added to your watchlist");
  const m = row.standing;
  const replaced = m && m.scope === scope && m.kind === kind;
  const rank = (/** @type {string} */ s, /** @type {string} */ st) => /** @type {Record<string, number>} */ (STANDING_RANK)[s + ":" + st] || 0;
  if (m && !replaced && rank(m.scope, m.standing) > rank(scope, act)) {
    return base + ", but " + (m.scope === "server" ? "the server list's " : "your list's ") + m.standing + " entry still decides this capsuleer.";
  }
  return base + ".";
}

/**
 * The badge for a list entry: BLUE or WATCH · HIGH / CAUTION.
 * @param {any} e
 */
function standingBadge(e) {
  if (e.standing === "blue") return '<span class="lvl lvl-blue">BLUE</span>';
  return '<span class="lvl lvl-watch">WATCH · ' + escapeHtml(String(e.level || "high").toUpperCase()) + "</span>";
}

/**
 * A zKillboard link for a list entry, by ID, in a new tab.
 * @param {string} kind @param {number} id @param {string} name
 */
function entityLink(kind, id, name) {
  const n = Number(id) || 0;
  if (n <= 0) return escapeHtml(name);
  const url = "https://zkillboard.com/" + kind + "/" + n + "/";
  return '<a href="' + escapeHtml(url) + '" target="_blank" rel="noopener">' + escapeHtml(name) + "</a>";
}

/**
 * Rows of a list table. canEdit adds a Remove button per entry.
 * @param {any[]} entries
 * @param {boolean} canEdit
 * @returns {string}
 */
function renderStandingRows(entries, canEdit) {
  if (!entries || !entries.length) return '<tr><td colspan="' + (canEdit ? 5 : 4) + '" class="empty-low">No entries.</td></tr>';
  return entries
    .map((e) =>
      "<tr><td>" + entityLink(e.kind, e.id, e.name) + "</td>" +
      "<td>" + escapeHtml(STANDING_KIND_WORD[e.kind] || e.kind) + "</td>" +
      "<td>" + standingBadge(e) + "</td>" +
      '<td class="st-note">' + escapeHtml(e.note || "") + "</td>" +
      (canEdit ? '<td class="act"><button type="button" class="btn btn-danger btn-sm" data-standing-remove="' + escapeHtml(e.kind + "/" + e.id) + '">Remove</button></td>' : "") +
      "</tr>")
    .join("");
}

/**
 * The add form's state for a standing: a blue entry has no level.
 * @param {string} standing
 */
function addFormState(standing) {
  return { levelDisabled: standing === "blue" };
}

/**
 * A list table with its header.
 * @param {any[]} entries @param {boolean} canEdit
 */
function standingTable(entries, canEdit) {
  return '<div class="pf-tbl-wrap"><table class="pf-table"><thead><tr><th>Name</th><th>Kind</th><th>List</th><th>Note</th>' +
    (canEdit ? '<th><span class="sr">Actions</span></th>' : "") + "</tr></thead><tbody>" +
    renderStandingRows(entries, canEdit) + "</tbody></table></div>";
}

/**
 * The body of a list block. scope "personal" (profile page) edits the
 * user's own list and shows the server list read-only below it; "server"
 * (admin page) edits the server list.
 * @param {{server: any[], personal: any[], can_edit_server: boolean}} data
 * @param {"personal" | "server"} scope
 * @returns {string}
 */
function renderStandingsBlock(data, scope) {
  const canEdit = scope === "personal" || Boolean(data.can_edit_server);
  const own = (scope === "server" ? data.server : data.personal) || [];
  let h = "";
  if (canEdit) {
    h += '<form class="st-add" autocomplete="off">' +
      '<label>Exact name<input name="name" type="text" maxlength="100" required placeholder="as in game"></label>' +
      '<label>Kind<select name="kind"><option value="character">Capsuleer</option><option value="corporation">Corporation</option><option value="alliance">Alliance</option></select></label>' +
      '<label>List<select name="standing"><option value="blue">Blue</option><option value="watch">Watch</option></select></label>' +
      '<label>Watch level<select name="level" disabled><option value="high" selected>High</option><option value="caution">Caution</option></select></label>' +
      '<label>Note<input name="note" type="text" maxlength="' + STANDING_NOTE_MAX + '" placeholder="optional"></label>' +
      '<button class="btn btn-primary" type="submit">Add</button></form>';
  }
  h += standingTable(own, canEdit);
  if (scope === "personal") {
    h += '<div class="pf-tbl-bar"><h3>Server list<span>applies to everyone, kept by admins</span></h3></div>' + standingTable(data.server || [], false);
  }
  return h;
}

/**
 * Loads and shows a list block in root, and handles adding (by name) and
 * removing. Open scan pages rescore by themselves (the server reconnects
 * them).
 * @param {HTMLElement} root
 * @param {"personal" | "server"} scope
 */
function wireStandingsBlock(root, scope) {
  const load = async () => {
    try {
      root.innerHTML = renderStandingsBlock(await api("/api/standings"), scope);
    } catch (e) {
      root.innerHTML = '<p class="pf-error">Could not load the list: ' + escapeHtml(/** @type {Error} */ (e).message) + "</p>";
    }
  };
  root.addEventListener("change", (e) => {
    const t = /** @type {HTMLSelectElement} */ (e.target);
    if (t.name !== "standing") return;
    const form = /** @type {HTMLFormElement} */ (t.form);
    /** @type {HTMLSelectElement} */ (form.elements.namedItem("level")).disabled = addFormState(t.value).levelDisabled;
  });
  root.addEventListener("submit", async (e) => {
    e.preventDefault();
    const form = /** @type {HTMLFormElement} */ (e.target);
    const f = /** @type {any} */ (form.elements);
    const body = { scope, kind: f.kind.value, name: f.name.value, standing: f.standing.value, level: f.standing.value === "watch" ? f.level.value : "", note: f.note.value };
    try {
      const added = await api("/api/standings", { method: "POST", body: JSON.stringify(body) });
      notify("Added " + added.name + ".");
      await load();
    } catch (err) {
      notify("Not added: " + /** @type {Error} */ (err).message, true);
    }
  });
  root.addEventListener("click", async (e) => {
    const btn = /** @type {HTMLElement | null} */ (/** @type {HTMLElement} */ (e.target).closest("[data-standing-remove]"));
    if (!btn) return;
    try {
      await api("/api/standings/" + scope + "/" + btn.dataset.standingRemove, { method: "DELETE" });
      notify("Removed.");
      await load();
    } catch (err) {
      notify("Not removed: " + /** @type {Error} */ (err).message, true);
    }
  });
  void load();
}
