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
