const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { loadPage } = require("./app-source.cjs");

const NOW = Date.parse("2026-12-11T12:00:00Z");
const html = fs.readFileSync(path.join(__dirname, "..", "static", "profile.html"), "utf8");

test("renderTokenRows escapes names, shows never, marks live use and the new token", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  const rows = ctx.renderTokenRows(
    [
      { id: "abcd1234", name: "<img src=x onerror=1>", created_at: "2026-12-10T12:00:00Z", last_used_at: null },
      { id: "t2", name: "Main PC", created_at: "2026-11-01T12:00:00Z", last_used_at: "2026-12-11T11:58:00Z" },
    ],
    NOW,
    "abcd1234",
  );
  assert.ok(!rows.includes("<img"), rows);
  assert.ok(rows.includes("never"), rows);
  assert.ok(rows.includes("used-live") && rows.includes("2m ago"), rows);
  assert.ok(rows.includes("New"), rows);
  assert.ok(rows.includes('data-revoke="t2"'), rows);
  assert.ok(!rows.includes("onclick"), rows);
});

test("permission chips show only granted permissions", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  const h = ctx.renderPermissions({ can_lookup: true, can_manage_users: false, is_super_admin: true });
  assert.ok(h.includes("Can look up") && h.includes("Super admin"), h);
  assert.ok(!h.includes("Can manage users"), h);
  assert.ok(ctx.renderPermissions({}).includes("No permissions yet"));
});

test("the profile page has no settings form, no inline handlers or scripts, and links to the scan page", () => {
  assert.ok(!/id="window"/.test(html) && !/<select/.test(html) && !/id="settings"/.test(html), "settings are gone");
  assert.ok(!/\son[a-z]+\s*=/i.test(html), "inline handler");
  assert.ok(!/<script(?![^>]*\ssrc=)/i.test(html), "inline script");
  assert.ok(html.includes("Scoring settings now live in the scan screen sidebar"));
  assert.ok(/<a [^>]*href="\/"[^>]*>\s*Open scan screen/.test(html));
  assert.ok(/<nav class="tabs"/.test(html) && /id="admin-link"[^>]*hidden|hidden[^>]*id="admin-link"/.test(html), "admin tab starts hidden");
  assert.ok(/action="\/auth\/logout"/.test(html) && /method="post"/.test(html));
  assert.ok(html.includes('aria-current="page"'));
});

test("profile.js no longer saves settings or uses window.confirm", () => {
  const src = fs.readFileSync(path.join(__dirname, "..", "static", "profile.js"), "utf8");
  assert.ok(!src.includes("saveProfileSettings") && !src.includes("fillSettingsForm"));
  assert.ok(!/window\.confirm|\balert\(/.test(src));
  assert.ok(src.includes("confirmButton(") && src.includes("Click again to revoke"));
});

test("bindRevokeButtons wires each Revoke button to a two-click confirm", async () => {
  const buttons = [];
  const mk = (id) => {
    const b = { dataset: {}, textContent: "Revoke", listeners: [], addEventListener(t, f) { this.listeners.push(f); }, getAttribute: () => id };
    buttons.push(b);
    return b;
  };
  const rowsEl = { querySelectorAll: () => [mk("t1"), mk("t2")] };
  const calls = [];
  const ctx = loadPage(["common.js", "profile.js"], {
    document: { body: { dataset: {} }, getElementById: () => null, querySelectorAll: () => [], addEventListener() {} },
    fetch: async (url, init) => { calls.push({ url, init }); return { ok: true, status: 204, text: async () => "" }; },
    setTimeout: () => 1,
    clearTimeout() {},
  });
  ctx.bindRevokeButtons(rowsEl);
  buttons[0].listeners[0]();
  assert.strictEqual(buttons[0].textContent, "Click again to revoke");
  assert.strictEqual(calls.length, 0, "the first click only asks");
  buttons[0].listeners[0]();
  await new Promise((r) => setImmediate(r));
  const del = calls.find((c) => c.url === "/api/tokens/t1" && c.init && c.init.method === "DELETE");
  assert.ok(del, "the second click revokes t1");
});

test("readSettingsForm no longer falls back to select fields", () => {
  const src = fs.readFileSync(path.join(__dirname, "..", "static", "common.js"), "utf8");
  assert.ok(!/byId\(name\)/.test(src), "choiceValue/setChoice keep only the radio path");
});

test("renderLogins lists the main login first, links EVE to zKill and offers Unlink only on other linked logins", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  const out = ctx.renderLogins([
    { id: "200000000000000002", provider: "discord", username: "<b>Me</b>", primary: true },
    { id: "eve:90000001", provider: "eve", username: "Alt One", current: true },
    { id: "eve:90000002", provider: "eve", username: "Alt Two" },
  ]);
  assert.ok(!out.includes("<b>Me"), out);
  assert.ok(out.indexOf("Me") < out.indexOf("Alt One"), out);
  assert.ok(out.includes('href="https://zkillboard.com/character/90000001/" target="_blank"'), out);
  assert.ok(out.includes("Signed in now"), out);
  assert.ok(!out.includes('data-unlink="200000000000000002"'), out);
  assert.ok(!out.includes('data-unlink="eve:90000001"'), out);
  assert.ok(out.includes('data-unlink="eve:90000002"'), out);
});

test("linkNotice explains each link outcome", () => {
  const ctx = loadPage(["common.js", "profile.js"], { URLSearchParams });
  assert.strictEqual(ctx.linkNotice(""), null);
  assert.match(ctx.linkNotice("?linked=eve").msg, /EVE character linked\./);
  assert.match(ctx.linkNotice("?linked=discord&merged=1").msg, /merged/);
  assert.strictEqual(ctx.linkNotice("?link_error=removed").error, true);
  assert.match(ctx.linkNotice("?link_error=session").msg, /someone else/);
});

test("the profile page links logins with same-origin POST forms", () => {
  assert.ok(/<form method="post" action="\/auth\/link\/discord"/.test(html));
  assert.ok(/<form method="post" action="\/auth\/link\/eve"/.test(html));
});
