const test = require("node:test");
const assert = require("node:assert");
const { loadPage } = require("./app-source.cjs");

// el is a minimal element stub.
function el(extra = {}) {
  return {
    value: "", checked: false, hidden: false, disabled: false, textContent: "", innerHTML: "", className: "",
    addEventListener() {},
    ...extra,
  };
}

// page loads a page's scripts against a stub DOM made of the given elements,
// a recording fetch and a recording localStorage.
function page(files, elements, fetchImpl) {
  const calls = [];
  const writes = [];
  const ctx = loadPage(files, {
    document: { body: { dataset: {} }, getElementById: (id) => elements[id] || null, querySelectorAll: () => [], addEventListener() {} },
    fetch: async (url, init) => {
      calls.push({ url, init });
      return fetchImpl(url, init);
    },
    localStorage: { setItem: (...a) => writes.push(a), getItem: () => null },
    sessionStorage: { setItem: (...a) => writes.push(a), getItem: () => null },
    window: { confirm: () => true, location: {} },
  });
  return { ctx, calls, writes };
}

const json = (status, body) => ({ ok: status < 400, status, text: async () => JSON.stringify(body) });
const NOW = Date.parse("2026-12-11T12:00:00Z");

test("admin add-user form rejects non-numeric id", async () => {
  const elements = {
    "add-id": el({ value: "not-a-number" }), "add-error": el(), "add-submit": el(),
    "add-lookup": el({ checked: true }), "add-manage": el(), notice: el(),
  };
  const { ctx, calls } = page(["common.js", "admin.js"], elements, () => json(201, {}));
  for (const bad of ["abc", "1234567890123456", "123456789012345678a", "123456789012345678901", "12 3456789012345678", ""]) {
    assert.notStrictEqual(ctx.addUserError(bad), "", JSON.stringify(bad));
  }
  assert.strictEqual(ctx.addUserError("123456789012345678"), "");
  assert.strictEqual(ctx.addUserError("12345678901234567890"), "");

  await ctx.submitAddUser();
  assert.strictEqual(calls.length, 0, "no request for an invalid id");
  assert.match(elements["add-error"].textContent, /17 to 20 digits/);

  elements["add-id"].value = " 123456789012345678 ";
  await ctx.submitAddUser();
  const post = calls.find((c) => c.url === "/api/admin/users" && c.init.method === "POST");
  assert.ok(post, "valid id is posted");
  assert.deepStrictEqual(JSON.parse(post.init.body), { user_id: "123456789012345678", can_lookup: true, can_manage_users: false });
});

test("profile shows plain token once then hides it", async () => {
  const elements = {
    "token-name": el({ value: "Main PC" }), "token-error": el(), "token-create": el(),
    "new-token": el(), "new-token-panel": el({ hidden: true }), "secret-for": el(),
    "token-rows": el({ querySelectorAll: () => [] }), "token-empty": el({ hidden: true }), "token-table": el(), "token-count": el(), notice: el(),
  };
  const listed = [{ id: "t1", name: "Main PC", created_at: "2026-12-11T11:00:00Z", last_used_at: null }];
  const { ctx, writes } = page(["common.js", "profile.js"], elements, (url, init) => {
    if (url === "/api/tokens" && init && init.method === "POST") return json(201, { token: "ets_SECRET123", id: "t1", name: "Main PC" });
    if (url === "/api/tokens") return json(200, { tokens: listed });
    return json(404, {});
  });

  await ctx.createToken();
  assert.strictEqual(elements["new-token"].textContent, "ets_SECRET123");
  assert.strictEqual(elements["new-token-panel"].hidden, false);
  assert.strictEqual(elements["token-name"].value, "");
  assert.ok(!elements["token-rows"].innerHTML.includes("SECRET123"), "token list never contains the secret");
  assert.ok(elements["token-rows"].innerHTML.includes("Main PC"));

  // Reloading the list does not bring the secret back or hide the panel early.
  await ctx.loadTokens();
  assert.strictEqual(elements["new-token-panel"].hidden, false);

  // Any navigation hides it and wipes it from memory and the DOM.
  ctx.hidePlainToken();
  assert.strictEqual(elements["new-token-panel"].hidden, true);
  assert.strictEqual(elements["new-token"].textContent, "");
  assert.strictEqual(require("node:vm").runInContext("profileIssuedToken", ctx), "");
  assert.deepStrictEqual(writes, [], "the secret is never written to browser storage");
});

test("profile token names are 1 to 64 characters and the server string is escaped", () => {
  const ctx = loadPage(["common.js", "profile.js"]);
  assert.notStrictEqual(ctx.tokenNameError(""), "");
  assert.notStrictEqual(ctx.tokenNameError("   "), "");
  assert.notStrictEqual(ctx.tokenNameError("x".repeat(65)), "");
  assert.strictEqual(ctx.tokenNameError("x".repeat(64)), "");
  const html = ctx.renderTokenRows([{ id: '"><x', name: "<img src=x onerror=1>", created_at: "2026-12-11T11:00:00Z", last_used_at: null }], NOW);
  assert.ok(!html.includes("<img"), html);
  assert.ok(!html.includes('"><x'), html);
  assert.ok(html.includes("never"), html);
});

test("admin health shows the ban reason prominently", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderHealth({
    live: { checkpoint: 5, lag_seconds: null, error: "", banned: true, ban_reason: "<b>403 ACCESS DENIED</b>" },
    backfill: { done: 300, total: 365, partial: 1, unavailable: 0, failed: 2 },
    gaps: [{ from: "2026-12-09T00:00:00Z", to: "2026-12-09T06:00:00Z" }],
    labels: { ganked_match: 0.975, padding_match: 0.5, ganked_sample: 120, padding_sample: 340 },
    enrichment: { queued: 7 },
  });
  assert.match(html, /alert-banner[^>]*role="alert"/);
  assert.ok(html.includes("&lt;b&gt;403 ACCESS DENIED&lt;/b&gt;"), html);
  assert.ok(!html.includes("<b>403"), html);
  assert.ok(html.indexOf("alert-banner") < html.indexOf("Live feed lag"), "ban comes first");
  for (const want of ["no kills ingested yet", "300 of 365", "1 partial", "2 failed", "2026-12-09 00:00 UTC", "97.5%", "120 kills", "340 kills", "7 pilots"]) {
    assert.ok(html.includes(want), want + " missing from " + html);
  }
  assert.ok(html.includes('aria-valuenow="300"'));
});

test("admin health without ban, with lag and no label stats yet", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderHealth({
    live: { checkpoint: null, lag_seconds: 7500, banned: false, ban_reason: "", error: "" },
    backfill: { done: 0, total: 0 }, gaps: [], labels: null, enrichment: { queued: 0 },
  });
  assert.ok(!html.includes("alert-banner"));
  assert.ok(html.includes("2h 5m behind"), html);
  assert.ok(html.includes("none yet") && html.includes("not available yet"), html);
});

test("admin users table: super-admins are not editable, names escaped", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const users = [
    { user_id: "100000000000000001", username: "boss", is_super_admin: true, can_lookup: true, can_manage_users: true },
    { user_id: "200000000000000002", username: "<script>x</script>", can_lookup: true, can_manage_users: false, last_active_at: "2026-12-11T11:00:00Z" },
    { user_id: "300000000000000003", username: "me", can_lookup: true, can_manage_users: true },
  ];
  const tokens = { "200000000000000002": [{ id: "tok1", name: "<i>pc</i>", last_used_at: null }] };
  const html = ctx.renderUsers(users, tokens, "300000000000000003", NOW);
  assert.ok(!html.includes("<script>") && !html.includes("<i>pc"), html);
  assert.ok(html.includes("super-admin"));
  assert.ok(!html.includes('data-remove="100000000000000001"'), "super-admin cannot be removed");
  assert.ok(!html.includes('data-user="100000000000000001"'), "super-admin has no toggles");
  assert.ok(html.includes('data-remove="200000000000000002"'));
  assert.ok(!html.includes('data-remove="300000000000000003"'), "no self-removal button");
  assert.ok(html.includes('data-revoke-token="tok1"'));
  assert.ok(html.includes('data-perm="can_lookup" data-user="200000000000000002" checked'));
});

test("admin channels table escapes names and offers end", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderChannels(
    [{ id: "c1", owner_id: "1", owner_name: "<u>Own</u>", member_count: 2, created_at: "2026-12-11T11:00:00Z", members: [{ user_id: "1", username: "<u>Own</u>" }, { user_id: "2", username: "" }] }],
    NOW,
  );
  assert.ok(!html.includes("<u>"), html);
  assert.ok(html.includes('data-end-channel="c1"') && html.includes("1h ago"), html);
});

test("pages use no inline handlers and load scripts from /static", () => {
  const fs = require("node:fs");
  const path = require("node:path");
  for (const f of ["profile.html", "admin.html", "index.html"]) {
    const src = fs.readFileSync(path.join(__dirname, "..", "static", f), "utf8");
    assert.ok(!/\son[a-z]+\s*=/i.test(src), f + " has an inline event handler");
    assert.ok(/<script src="\/static\/common\.js">/.test(src), f + " must load common.js");
  }
});

test("admin health shows computing while label stats are being computed", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const base = { live: { banned: false }, backfill: { done: 0, total: 0 }, gaps: [], enrichment: { queued: 0 } };
  assert.ok(ctx.renderHealth({ ...base, labels: null, labels_computing: true }).includes("computing…"));
  assert.ok(!ctx.renderHealth({ ...base, labels: null, labels_computing: false }).includes("computing…"));
});
