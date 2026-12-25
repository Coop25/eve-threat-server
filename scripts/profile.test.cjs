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
  assert.ok(!h.includes("kill activity"), h);
  assert.ok(ctx.renderPermissions({ can_read_api: true }).includes("Can share kill activity"));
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

// plain copies a value out of the page's vm context, whose objects have other prototypes.
const plain = (v) => JSON.parse(JSON.stringify(v));

test("tokenRequest sends the choices only for a user who has them", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  assert.deepStrictEqual(plain(ctx.tokenRequest("a", false, true, true)), { name: "a" });
  assert.deepStrictEqual(plain(ctx.tokenRequest("a", true, true, true)), { name: "a", can_scan: true, can_read_kills: true });
  assert.deepStrictEqual(plain(ctx.tokenRequest("a", true, false, true)), { name: "a", can_scan: false, can_read_kills: true });
});

test("tokenPermsError wants at least one choice, but only when they are shown", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  assert.strictEqual(ctx.tokenPermsError(true, false, false), "Pick at least one thing this token can do.");
  assert.strictEqual(ctx.tokenPermsError(true, true, false), "");
  assert.strictEqual(ctx.tokenPermsError(true, false, true), "");
  assert.strictEqual(ctx.tokenPermsError(false, false, false), "");
});

test("renderTokenRows tags what sets a token apart from a scan-only one", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  const row = (perms) => ctx.renderTokenRows([{ id: "t1", name: "Tool", created_at: "2026-12-10T12:00:00Z", last_used_at: null, ...perms }], NOW);
  const scan = row({ can_scan: true, can_read_kills: false });
  assert.ok(!scan.includes("Kill activity") && !scan.includes("No scans") && !scan.includes('class="tag"'), scan);
  const both = row({ can_scan: true, can_read_kills: true });
  assert.ok(both.includes("Kill activity") && !both.includes("No scans"), both);
  const read = row({ can_scan: false, can_read_kills: true });
  assert.ok(read.includes("Kill activity") && read.includes("No scans"), read);
  // An older server does not say: such a token sends scans, as app.js reads it.
  const old = row({});
  assert.ok(!old.includes("No scans"), old);
});

test("a token that reads kills is marked paused while its owner cannot", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  const paused = ctx.killReadsPaused;
  assert.strictEqual(paused({ can_lookup: true, can_read_api: true }), false);
  assert.strictEqual(paused({ is_super_admin: true }), false, "super-admins always can");
  assert.strictEqual(paused({ can_lookup: true, can_read_api: false }), true);
  assert.strictEqual(paused({ can_lookup: false, can_read_api: true }), true);

  const scan = { id: "t1", name: "PC", can_scan: true, can_read_kills: false };
  const both = { id: "t2", name: "Both", can_scan: true, can_read_kills: true };
  const read = { id: "t3", name: "Tool", can_scan: false, can_read_kills: true };
  const tag = /<span class="tag tag-paused">Paused<\/span>/g;
  assert.strictEqual((ctx.renderTokenRows([scan, both, read], NOW, "", true).match(tag) || []).length, 2);
  assert.ok(!ctx.renderTokenRows([scan, both, read], NOW, "", false).includes("Paused"));

  assert.strictEqual(ctx.pausedNote([scan, both, read], false), "");
  assert.strictEqual(ctx.pausedNote([scan], true), "", "nothing about kill activity without such a token");
  assert.match(ctx.pausedNote([scan, read], true), /^Paused: /);
  assert.ok(!ctx.pausedNote([scan, read], true).includes("still sends"));
  assert.match(ctx.pausedNote([both], true), /also send scans still sends them/);
});

const ENDPOINTS = { url: "https://t.example/api/v1/scans", activity_url: "https://t.example/api/v1/systems/activity" };

test("tokenAddresses lists an address for each thing the token can do", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  const scans = { label: "Scans", url: ENDPOINTS.url };
  const kills = { label: "Kill activity", url: ENDPOINTS.activity_url };
  assert.deepStrictEqual(plain(ctx.tokenAddresses(false, true, ENDPOINTS)), [kills]);
  assert.deepStrictEqual(plain(ctx.tokenAddresses(true, false, ENDPOINTS)), [scans]);
  assert.deepStrictEqual(plain(ctx.tokenAddresses(true, true, ENDPOINTS)), [scans, kills]);
  assert.deepStrictEqual(plain(ctx.tokenAddresses(true, true, {})), [], "no row without an address");
});

test("renderTokenAddresses escapes the address and names each Copy button", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  const out = ctx.renderTokenAddresses([{ label: "Scans", url: 'https://x/"><img src=x>' }]);
  assert.ok(!out.includes("<img"), out);
  assert.ok(out.includes('aria-label="Copy Scans address"'), out);
});

// formPage starts the profile page on stub elements made from profile.html's own
// ids and attributes, signed in with the given permission.
async function formPage(canReadAPI, createStatus = 201, tokens = []) {
  const elements = {};
  for (const m of html.matchAll(/<[a-z0-9]+\b[^>]*\bid="([^"]+)"[^>]*>/g)) {
    const has = (attr) => new RegExp("\\s" + attr + "(?=[\\s>])").test(m[0]);
    elements[m[1]] = {
      value: "", textContent: "", innerHTML: "", disabled: false, hidden: has("hidden"), checked: has("checked"), listeners: {},
      addEventListener(type, f) { this.listeners[type] = f; },
      setAttribute() {}, removeAttribute() {}, focus() {}, querySelectorAll: () => [],
    };
  }
  const posts = [];
  const json = (status, body) => ({ ok: status < 400, status, text: async () => JSON.stringify(body) });
  const ctx = loadPage(["common.js", "profile.js"], {
    document: {
      body: { dataset: {}, insertAdjacentHTML() {} }, getElementById: (id) => elements[id] || null,
      querySelector: () => null, querySelectorAll: () => [], addEventListener() {},
    },
    window: { addEventListener() {}, location: { search: "" } },
    URLSearchParams,
    setTimeout: () => 1,
    clearTimeout() {},
    fetch: async (url, init) => {
      if (url === "/api/me") return json(200, { user: { username: "Me" }, logins: [], permissions: { can_lookup: true, can_read_api: canReadAPI } });
      if (url === "/api/me/endpoint") return json(200, canReadAPI ? ENDPOINTS : { url: ENDPOINTS.url });
      if (url === "/api/tokens" && init && init.method === "POST") {
        posts.push(JSON.parse(init.body));
        return createStatus === 201 ? json(201, { token: "ets_x", id: "t1", name: "a" }) : json(createStatus, { error: "nope" });
      }
      return json(200, { tokens });
    },
  });
  await ctx.startProfile();
  const submit = async () => {
    elements["token-form"].listeners.submit({ preventDefault() {} });
    for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
  };
  return { elements, posts, submit };
}

test("the token form without the permission shows no choices and posts only the name", async () => {
  const { elements, posts, submit } = await formPage(false);
  assert.strictEqual(elements["token-perms"].hidden, true);
  assert.strictEqual(elements["activity-endpoint"].hidden, true);
  elements["token-name"].value = "Main PC";
  await submit();
  assert.deepStrictEqual(posts, [{ name: "Main PC" }]);
  assert.ok(elements["new-token-addresses"].innerHTML.includes(ENDPOINTS.url));
  assert.ok(!elements["new-token-addresses"].innerHTML.includes("Kill activity"));
});

test("the token form with the permission posts both choices, then returns to the defaults", async () => {
  const { elements, posts, submit } = await formPage(true);
  const [scan, read] = [elements["token-scan"], elements["token-read"]];
  assert.strictEqual(elements["token-perms"].hidden, false);
  assert.strictEqual(elements["activity-endpoint"].hidden, false);
  assert.strictEqual(elements["activity-url"].value, ENDPOINTS.activity_url);
  assert.deepStrictEqual([scan.checked, read.checked], [true, false], "scans on, kills off");

  elements["token-name"].value = "Group tool";
  scan.checked = false;
  await submit();
  assert.deepStrictEqual(posts, [], "nothing picked, nothing sent");
  assert.strictEqual(elements["token-error"].textContent, "Pick at least one thing this token can do.");

  read.checked = true;
  await submit();
  assert.deepStrictEqual(posts, [{ name: "Group tool", can_scan: false, can_read_kills: true }]);
  assert.strictEqual(elements["token-error"].textContent, "");
  assert.deepStrictEqual([scan.checked, read.checked], [true, false], "back to the defaults");
  const panel = elements["new-token-addresses"].innerHTML;
  assert.ok(panel.includes(ENDPOINTS.activity_url) && !panel.includes(ENDPOINTS.url), "addresses follow what was sent: " + panel);
});

test("the profile page explains a paused token in plain sight, and only then", async () => {
  const tool = { id: "t3", name: "Tool", can_scan: false, can_read_kills: true };
  const paused = (await formPage(false, 201, [tool])).elements;
  assert.ok(paused["token-rows"].innerHTML.includes("Paused"));
  assert.strictEqual(paused["token-paused"].hidden, false);
  assert.match(paused["token-paused"].textContent, /^Paused: /);
  const able = (await formPage(true, 201, [tool])).elements;
  assert.ok(!able["token-rows"].innerHTML.includes("Paused"));
  assert.strictEqual(able["token-paused"].hidden, true);
  const plainUser = (await formPage(false, 201, [{ id: "t1", name: "PC", can_scan: true, can_read_kills: false }])).elements;
  assert.strictEqual(plainUser["token-paused"].hidden, true);
  assert.strictEqual(plainUser["token-paused"].textContent, "");
});

test("the desktop app steps ask for a token that sends scans", () => {
  assert.ok(html.includes("Paste this address and a token that sends scans into the desktop app"));
  assert.ok(!html.includes("one of your tokens"));
});

test("a refused token keeps the choices for another try", async () => {
  const { elements, submit } = await formPage(true, 403);
  elements["token-name"].value = "Group tool";
  elements["token-read"].checked = true;
  await submit();
  assert.match(elements["token-error"].textContent, /nope/);
  assert.strictEqual(elements["token-read"].checked, true);
});

test("the token choices are a labelled fieldset, hidden until the permission is known", () => {
  const set = (/<fieldset [^>]*id="token-perms"[^>]*>[\s\S]*?<\/fieldset>/.exec(html) || [""])[0];
  assert.match(set, /^<fieldset [^>]*\shidden[\s>]/);
  assert.match(set, /<legend[^>]*>This token can<\/legend>/);
  assert.ok(set.includes("For another tool, untick Send scans."), set);
  assert.ok(html.includes("Revoking stops that app at its next request."));
  assert.ok(html.includes("https://github.com/Coop25/eve-threat-server/blob/master/docs/activity-api.md"));
});
