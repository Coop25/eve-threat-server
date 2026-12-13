const test = require("node:test");
const assert = require("node:assert");
const { loadApp, loadPage } = require("./app-source.cjs");

const app = loadApp();
const page = loadPage(["common.js", "standings.js"]);
const EVIL = "<img src=x onerror=alert(1)>";

function row(over = {}) {
  return {
    character_id: 7, name: "Alt Pilot", resolved: true, kills: 2, ganks: 0, last_kill: null,
    hunter: false, ganker: false, score: 10, level: "low", reasons: [],
    corp_name: "Corp", alliance_name: "Alliance", corporation_id: 500, alliance_id: 600,
    zkill_url: "https://zkillboard.com/character/7/",
    ...over,
  };
}

test("blue sorts last among scored rows", () => {
  const rows = [row({ character_id: 1, level: "low", score: 5, standing: { standing: "blue", scope: "server", kind: "character" } }), row({ character_id: 2, level: "low", score: 1 })];
  rows.sort(app.compareRows);
  assert.deepStrictEqual(rows.map((r) => r.character_id), [2, 1]);
  const withPending = [row({ character_id: 1, standing: { standing: "blue" } }), row({ character_id: 3, pending: true })];
  withPending.sort(app.compareRows);
  assert.deepStrictEqual(withPending.map((r) => r.character_id), [1, 3]);
});

test("blue badge replaces level", () => {
  const html = app.renderRow(row({ standing: { standing: "blue", scope: "server", kind: "character" } }), undefined, {});
  assert.match(html, /class="row-low row-blue"/);
  assert.match(html, /class="lvl lvl-blue"[^>]*>BLUE</);
  assert.doesNotMatch(html, />LOW</);
});

test("watch tag carries note", () => {
  const html = app.renderRow(row({ level: "high", standing: { standing: "watch", level: "high", note: "gank alt", scope: "personal", kind: "corporation" } }), undefined, {});
  assert.match(html, /class="tag tag-watch"/);
  assert.match(html, /gank alt/);
  assert.match(html, />HIGH</);
});

test("resolved rows get a list menu button, unresolved do not", () => {
  assert.match(app.renderRow(row(), undefined, {}), /data-standing-menu="7"/);
  assert.doesNotMatch(app.renderRow(row({ resolved: false, character_id: 0, level: "unknown" }), undefined, {}), /data-standing-menu/);
});

test("menu offers corp and alliance targets", () => {
  const t = page.rowTargets(row());
  assert.deepStrictEqual(Array.from(t, (x) => x.kind + ":" + x.id), ["character:7", "corporation:500", "alliance:600"]);
  assert.strictEqual(page.rowTargets(row({ corporation_id: 0, alliance_id: 0 })).length, 1);
  const html = page.renderStandingMenu(row(), false);
  assert.match(html, /value="corporation:500"/);
  assert.match(html, /value="alliance:600"/);
  assert.match(html, /<option value="high" selected>/);
});

test("menu hides Everyone without permission", () => {
  assert.doesNotMatch(page.renderStandingMenu(row(), false), /value="server"/);
  assert.match(page.renderStandingMenu(row(), true), /value="server"/);
});

test("remove only for an editable scope", () => {
  const server = row({ standing: { standing: "blue", scope: "server", kind: "alliance" } });
  assert.doesNotMatch(page.renderStandingMenu(server, false), /data-standing-act="remove"/);
  assert.match(page.renderStandingMenu(server, true), /data-standing-act="remove"/);
  const mine = row({ standing: { standing: "watch", level: "high", scope: "personal", kind: "character" } });
  assert.match(page.renderStandingMenu(mine, false), /data-standing-act="remove"/);
  assert.doesNotMatch(page.renderStandingMenu(row(), true), /data-standing-act="remove"/);
});

test("escapes notes", () => {
  const evilRow = row({ name: EVIL, corp_name: EVIL, standing: { standing: "watch", level: "high", note: EVIL, scope: "personal", kind: "character" } });
  const outputs = [
    app.renderRow(evilRow, undefined, {}),
    page.renderStandingMenu(evilRow, true),
    page.renderStandingRows([{ kind: "character", id: 7, name: EVIL, standing: "watch", level: "high", note: EVIL }], true),
  ];
  for (const html of outputs) assert.ok(!html.includes("<img"), html);
});

test("payload reads the form", () => {
  const r = row();
  const watch = page.standingRequest(r, { target: "corporation:500", level: "caution", note: " scout ", scope: "personal" }, "watch");
  assert.strictEqual(watch.method, "POST");
  assert.strictEqual(watch.url, "/api/standings");
  assert.deepStrictEqual(JSON.parse(watch.body), { scope: "personal", kind: "corporation", id: 500, name: "Corp", standing: "watch", level: "caution", note: "scout" });
  const blue = page.standingRequest(r, { target: "character:7", level: "high", note: "", scope: "server" }, "blue");
  assert.deepStrictEqual(JSON.parse(blue.body), { scope: "server", kind: "character", id: 7, name: "Alt Pilot", standing: "blue", level: "", note: "" });
  const rm = page.standingRequest(row({ standing: { standing: "blue", scope: "server", kind: "alliance" } }), { target: "character:7", level: "high", note: "", scope: "personal" }, "remove");
  assert.strictEqual(rm.method, "DELETE");
  assert.strictEqual(rm.url, "/api/standings/server/alliance/600");
});

test("add form disables level for blue", () => {
  assert.strictEqual(page.addFormState("blue").levelDisabled, true);
  assert.strictEqual(page.addFormState("watch").levelDisabled, false);
});

test("rows show kind word and note", () => {
  const html = page.renderStandingRows([{ kind: "corporation", id: 5, name: "Friends Corp", standing: "blue", note: "allies" }], false);
  assert.match(html, />corporation</);
  assert.match(html, />allies</);
  assert.match(html, /href="https:\/\/zkillboard.com\/corporation\/5\/" target="_blank" rel="noopener"/);
  assert.doesNotMatch(html, /data-standing-remove/);
});

test("personal block shows the server list read-only", () => {
  const data = {
    server: [{ kind: "alliance", id: 9, name: "Big Blue", standing: "blue" }],
    personal: [{ kind: "character", id: 7, name: "Alt", standing: "watch", level: "caution", note: "scout" }],
    can_edit_server: false,
  };
  const html = page.renderStandingsBlock(data, "personal");
  assert.match(html, /data-standing-remove="character\/7"/);
  assert.doesNotMatch(html, /data-standing-remove="alliance\/9"/);
  assert.match(html, /Big Blue/);
  assert.match(html, /<form class="st-add"/);
  const admin = page.renderStandingsBlock({ ...data, can_edit_server: true }, "server");
  assert.match(admin, /data-standing-remove="alliance\/9"/);
  assert.doesNotMatch(admin, /Alt/);
});

test("the menu's message says when another entry still decides the row", () => {
  const serverBlue = row({ standing: { standing: "blue", scope: "server", kind: "corporation" } });
  const personal = { target: "character:7", scope: "personal", level: "high", note: "" };
  assert.strictEqual(page.standingNotice(serverBlue, personal, "watch"),
    "Added to your watchlist, but the server list's blue entry still decides this capsuleer.");
  assert.strictEqual(page.standingNotice(serverBlue, personal, "blue"),
    "Marked blue on your list, but the server list's blue entry still decides this capsuleer.");
  // A personal blue (any target) outranks a personal watch.
  const myBlue = row({ standing: { standing: "blue", scope: "personal", kind: "alliance" } });
  assert.strictEqual(page.standingNotice(myBlue, personal, "watch"),
    "Added to your watchlist, but your list's blue entry still decides this capsuleer.");
  // Nothing outranks it: the plain message.
  assert.strictEqual(page.standingNotice(row(), personal, "watch"), "Added to your watchlist.");
  assert.strictEqual(page.standingNotice(row(), { ...personal, scope: "server" }, "blue"), "Marked blue for everyone.");
  // Replacing the very entry that decides the row is not "another entry".
  const serverBlueChar = row({ standing: { standing: "blue", scope: "server", kind: "character" } });
  assert.strictEqual(page.standingNotice(serverBlueChar, { ...personal, scope: "server" }, "watch"), "Added to the watchlist for everyone.");
  assert.strictEqual(page.standingNotice(serverBlue, personal, "remove"), "Removed from the list.");
});
