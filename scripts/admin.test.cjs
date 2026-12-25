const test = require("node:test");
const assert = require("node:assert");
const { loadPage } = require("./app-source.cjs");

// el is a minimal element stub.
function el(extra = {}) {
  return {
    value: "", checked: false, hidden: false, disabled: false, textContent: "", innerHTML: "", className: "",
    addEventListener() {}, setAttribute() {}, removeAttribute() {}, focus() {},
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
    setTimeout, clearTimeout,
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
    "token-perms": el({ hidden: true }), "token-scan": el({ checked: true }), "token-read": el(),
    "new-token": el(), "new-token-panel": el({ hidden: true }), "new-token-addresses": el({ querySelectorAll: () => [] }), "secret-for": el(),
    "token-rows": el({ querySelectorAll: () => [] }), "token-empty": el({ hidden: true }), "token-table": el(), "token-count": el(), "token-paused": el(), notice: el(),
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

const HEALTHY = {
  live: { checkpoint: 98213744, lag_seconds: 42, last_kill_time: "2026-12-12T21:46:00Z", last_success: "2026-12-12T21:47:00Z", banned: false, ban_reason: "", error: "" },
  backfill: { done: 365, total: 365, partial: 0, unavailable: 0, failed: 0 },
  gaps: [],
  labels: { ganked_match: 0.942, padding_match: 0.978, ganked_sample: 1284, padding_sample: 3912 },
  enrichment: { queued: 12 },
};
const GAP = [{ from: "2026-12-08T03:10:00Z", to: "2026-12-10T02:55:00Z" }];
const count = (html, re) => (html.match(re) || []).length;

test("admin health shows the ban reason prominently and stops the summary", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderHealth({
    live: { checkpoint: 5, lag_seconds: null, error: "", banned: true, ban_reason: "<b>403 ACCESS DENIED</b>" },
    backfill: { done: 300, total: 365, partial: 1, unavailable: 0, failed: 2 },
    gaps: [{ from: "2026-12-09T00:00:00Z", to: "2026-12-09T06:00:00Z" }],
    labels: { ganked_match: 0.975, padding_match: 0.5, ganked_sample: 120, padding_sample: 340 },
    enrichment: { queued: 7 },
  });
  assert.match(html, /class="adm-alert adm-alert-danger"/);
  assert.ok(html.includes("&lt;b&gt;403 ACCESS DENIED&lt;/b&gt;"), html);
  assert.ok(!html.includes("<b>403"), html);
  assert.match(html, /Ingest stopped/i);
  assert.ok(html.indexOf("adm-alert-danger") < html.indexOf("htiles"), "alerts come before the tiles");
  assert.match(html, /htile v-danger[\s\S]*?Banned/);
  for (const want of ["300", "365", "Partial", "Failed", "2026-12-09 00:00 UTC", "97.5%", "120 kills", "340 kills", "7", "capsuleers waiting"]) {
    assert.ok(html.includes(want), want + " missing from " + html);
  }
  assert.ok(!html.includes("pilots"), "capsuleers, not pilots");
  assert.ok(html.includes('aria-valuenow="300"'));
});

test("renderHealth shows one alert line per problem and the worst state in the summary", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const one = ctx.renderHealth({ ...HEALTHY, gaps: GAP });
  assert.match(one, /1 warning/i);
  assert.strictEqual(count(one, /class="adm-alert/g), 1, one);
  assert.ok(one.includes("2026-12-08 03:10 UTC"), one);
  assert.match(one, /htile v-caution warn[\s\S]*?1 open/);

  const two = ctx.renderHealth({ ...HEALTHY, gaps: GAP, live: { ...HEALTHY.live, lag_seconds: 7500, error: "ESI timeout <x>" } });
  assert.match(two, /3 warnings/i, two);
  assert.strictEqual(count(two, /class="adm-alert/g), 3, two);
  assert.ok(two.includes("ESI timeout &lt;x&gt;") && !two.includes("<x>"), two);
  assert.ok(two.includes("2h 5m"), two);
});

test("renderHealth is all quiet when nothing is wrong", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderHealth(HEALTHY, "21:47:12");
  assert.ok(!html.includes("adm-alert"), html);
  assert.match(html, /Healthy/);
  assert.strictEqual(count(html, /<li class="htile /g), 10);
  // HEALTHY has no corp refresh, feed names, cache, database or ESI data: those tiles are grey.
  assert.strictEqual(count(html, /htile v-quiet/g), 5, html);
  for (const name of ["Live feed", "Backfill", "Coverage gaps", "Label match", "Enrichment queue", "Corp refresh", "Feed names", "Name cache", "Database", "ESI"]) {
    assert.ok(html.includes(name), name);
  }
  assert.ok(html.includes("42s") && html.includes("behind") && html.includes("21:47:12"), html);
  assert.ok(html.includes('aria-valuenow="365"'));
});

test("renderHealth without a lag value, backfill trouble and no label stats yet", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderHealth({
    live: { checkpoint: null, lag_seconds: null, banned: false, ban_reason: "", error: "" },
    backfill: { done: 10, total: 365, partial: 1, unavailable: 0, failed: 2 }, gaps: [], labels: null, enrichment: { queued: 0 },
  });
  assert.match(html, /2 warnings/i, html);
  assert.ok(html.includes("No kills ingested yet") && html.includes("none yet") && html.includes("not available yet"), html);
  assert.ok(html.includes("1 partial") && html.includes("2 failed"), html);
});

test("renderHealth shows days being rechecked for CONCORD kills, without a warning", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderHealth({ ...HEALTHY, backfill: { ...HEALTHY.backfill, rechecking: 12 } });
  assert.ok(html.includes("Rechecking") && html.includes("12 days for CONCORD kills"), html);
  assert.ok(!html.includes("adm-alert"), html);
  assert.strictEqual(count(html, /htile v-quiet/g), 5, html);
  assert.ok(ctx.renderHealth({ ...HEALTHY, backfill: { ...HEALTHY.backfill, rechecking: 1 } }).includes("1 day for CONCORD kills"));
  assert.match(ctx.renderHealth(HEALTHY), /<dt>Rechecking<\/dt><dd class="ok">none<\/dd>/);
});

test("admin users table: super-admins are not editable, names escaped, switches keep the checkbox", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const users = [
    { user_id: "100000000000000001", username: "boss", is_super_admin: true, can_lookup: true, can_manage_users: true },
    { user_id: "200000000000000002", username: "<script>x</script>", can_lookup: true, can_manage_users: false, last_active_at: "2026-12-11T11:00:00Z" },
    { user_id: "300000000000000003", username: "me", can_lookup: true, can_manage_users: true },
    { user_id: "400000000000000004", username: "", can_lookup: false, can_manage_users: false },
  ];
  const tokens = { "200000000000000002": [{ id: "tok1", name: "<i>pc</i>", last_used_at: null }] };
  const html = ctx.renderUsers(users, tokens, "300000000000000003", NOW);
  assert.ok(!html.includes("<script>") && !html.includes("<i>pc"), html);
  assert.ok(html.includes("super-admin") && html.includes("Managed in the server configuration"));
  assert.ok(!html.includes('data-remove="100000000000000001"'), "super-admin cannot be removed");
  assert.ok(!html.includes('data-user="100000000000000001"'), "super-admin has no toggles");
  assert.ok(html.includes('data-remove="200000000000000002"'));
  assert.ok(!html.includes('data-remove="300000000000000003"'), "no self-removal button");
  assert.ok(html.includes('data-revoke-token="tok1"'));
  assert.ok(html.includes('data-perm="can_lookup" data-user="200000000000000002" checked'));
  assert.ok(html.includes('<label class="switch"><input type="checkbox" data-perm="can_manage_users"'), html);
  assert.ok(html.includes('class="adm-badge-you">you<'), "you badge");
  assert.ok(html.includes("not signed in yet") && html.includes("no lookup"), html);
  assert.ok(html.includes("never used"), html);
});

test("admin users table: kill activity has its own switch, and tokens that read it are tagged", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const tokens = {
    2: [{ id: "tok1", name: "pc", can_scan: true, can_read_kills: false }],
    3: [{ id: "tok2", name: "tool", can_scan: false, can_read_kills: true }],
  };
  const row = (u) => ctx.renderUsers([u], tokens, "9", NOW);
  const off = row({ user_id: "2", username: "a", can_lookup: true, can_read_api: false });
  assert.match(off, /data-perm="can_read_api" data-user="2" aria-label/);
  assert.ok(!off.includes("Kill activity"), off);
  const on = row({ user_id: "3", username: "b", can_lookup: true, can_read_api: true });
  assert.match(on, /data-perm="can_read_api" data-user="3" checked/);
  assert.ok(on.includes('<span class="tag">Kill activity</span>'), on);
  const boss = row({ user_id: "4", username: "c", is_super_admin: true, can_read_api: true });
  assert.ok(boss.includes('colspan="3"') && !boss.includes("data-perm"), boss);

  const html = require("node:fs").readFileSync(require("node:path").join(__dirname, "..", "static", "admin.html"), "utf8");
  const foot = (/<div class="adm-tbl-foot">[\s\S]*?<\/div>/.exec(html) || [""])[0];
  assert.ok(foot.includes("Off pauses their tokens' access to kills. Revoke a token to end it for good."), "visible by the table, not a tooltip");
  assert.ok(foot.includes("<b>Paused</b>"), foot);
});

test("admin users table: a token that reads kills is marked paused while its owner cannot", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const tokens = { 2: [
    { id: "tok1", name: "pc", can_scan: true, can_read_kills: false },
    { id: "tok2", name: "both", can_scan: true, can_read_kills: true },
  ] };
  const pausedTags = (u) => ctx.renderUsers([{ user_id: "2", username: "a", ...u }], tokens, "9", NOW).split('<span class="tag tag-paused">Paused</span>').length - 1;
  assert.strictEqual(pausedTags({ can_lookup: true, can_read_api: true }), 0);
  assert.strictEqual(pausedTags({ is_super_admin: true }), 0);
  assert.strictEqual(pausedTags({ can_lookup: true, can_read_api: false }), 1);
  assert.strictEqual(pausedTags({ can_lookup: false, can_read_api: true }), 1);
});

test("admin channels table escapes names and offers end", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderChannels(
    [{ id: "c1", owner_id: "1", owner_name: "<u>Own</u>", member_count: 2, created_at: "2026-12-11T11:00:00Z", members: [{ user_id: "1", username: "<u>Own</u>" }, { user_id: "2", username: "" }] }],
    NOW,
  );
  assert.ok(!html.includes("<u>"), html);
  assert.ok(html.includes('data-end-channel="c1"') && html.includes("started 1h ago") && html.includes("owner"), html);
});

// bindConfirms hooks the two-click confirmation onto freshly rendered buttons.
function buttonRoot(selector, dataset, label) {
  const handlers = [];
  const btn = { dataset: { ...dataset }, textContent: label, addEventListener: (_, h) => handlers.push(h), click: () => handlers.forEach((h) => h()) };
  const root = { querySelectorAll: (sel) => (sel === selector ? [btn] : []) };
  return { root, btn };
}
const flush = () => new Promise((r) => setTimeout(r, 5));

test("remove, revoke and end ask twice in the page and never use window.confirm", async () => {
  const elements = {
    "user-rows": el({ querySelectorAll: () => [] }), "user-meta": el(), "channel-rows": el({ querySelectorAll: () => [] }), "channel-empty": el(), "ch-count": el(), notice: el(),
  };
  const { ctx, calls } = page(["common.js", "admin.js"], elements, (url, init) => {
    if (init && init.method === "DELETE") return json(204, null);
    if (url === "/api/admin/users") return json(200, { users: [] });
    if (url === "/api/admin/channels") return json(200, { channels: [] });
    return json(200, {});
  });
  ctx.window.confirm = () => { throw new Error("window.confirm must not be used"); };
  const cases = [
    ["wireUserActions", "[data-remove]", { remove: "200000000000000002" }, "Remove", "Click again to remove", "DELETE /api/admin/users/200000000000000002"],
    ["wireUserActions", "[data-revoke-token]", { revokeToken: "tok1" }, "x", "Click again to revoke", "DELETE /api/admin/tokens/tok1"],
    ["wireChannelActions", "[data-end-channel]", { endChannel: "c1" }, "End", "Click again to end", "POST /api/admin/channels/c1/end"],
  ];
  for (const [fn, selector, dataset, label, confirmLabel, want] of cases) {
    const { root, btn } = buttonRoot(selector, dataset, label);
    ctx[fn](root);
    const before = calls.length;
    btn.click();
    await flush();
    assert.strictEqual(btn.textContent, confirmLabel);
    assert.strictEqual(calls.length, before, "first click only asks: " + confirmLabel);
    btn.click();
    await flush();
    const first = calls[before];
    assert.strictEqual(first.init.method + " " + first.url, want);
    assert.strictEqual(btn.textContent, label, "label restored after confirming");
  }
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
  const base = { live: { banned: false, lag_seconds: 1 }, backfill: { done: 0, total: 0 }, gaps: [], enrichment: { queued: 0 } };
  assert.ok(ctx.renderHealth({ ...base, labels: null, labels_computing: true }).includes("computing…"));
  assert.ok(!ctx.renderHealth({ ...base, labels: null, labels_computing: false }).includes("computing…"));
});

test("admin label tile says when cards warn", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const base = { live: { banned: false, lag_seconds: 1 }, backfill: { done: 0, total: 0 }, gaps: [], enrichment: { queued: 0 } };
  const lb = { ganked_match: 0.85, padding_match: 0.97, ganked_sample: 400, padding_sample: 400 };
  const warn = ctx.renderHealth({ ...base, labels: { ...lb, cards_warn: true, warn_below: 0.9 } });
  assert.ok(warn.includes("Cards warn: below 90%"));
  assert.ok(!warn.includes("Approximate, over recent kills."));
  const fine = ctx.renderHealth({ ...base, labels: { ...lb, cards_warn: false } });
  assert.ok(!fine.includes("Cards warn") && fine.includes("Approximate, over recent kills."));
  // The threshold comes from the server, not a copy in the page.
  const custom = ctx.renderHealth({ ...base, labels: { ...lb, cards_warn: true, warn_below: 0.85 } });
  assert.ok(custom.includes("Cards warn: below 85%"), custom);
});

test("the admin page is rebuilt on the shared top bar and has no leftover legacy markup", () => {
  const fs = require("node:fs");
  const path = require("node:path");
  const src = fs.readFileSync(path.join(__dirname, "..", "static", "admin.html"), "utf8");
  assert.ok(/class="tabs"[\s\S]*href="\/admin" aria-current="page"/.test(src), "Admin tab is current");
  assert.ok(src.includes('id="notice" class="toast"'), "notice is a toast");
  for (const gone of ["page-bar", 'class="panel"', "table-wrap", "alert-banner"]) assert.ok(!src.includes(gone), gone);
  const css = fs.readFileSync(path.join(__dirname, "..", "static", "styles.css"), "utf8");
  assert.ok(!/LEGACY/.test(css), "legacy CSS section removed");
});

// healthPage loads the admin scripts with a #health box, a #notice toast and a
// fetch that answers /api/admin/health from the `next` list in order.
function healthPage(next) {
  const elements = { health: el(), notice: el() };
  const ctx = loadPage(["common.js", "admin.js"], {
    document: { body: { dataset: {} }, getElementById: (id) => elements[id] || null, querySelectorAll: () => [], addEventListener() {} },
    fetch: async () => {
      const h = next.shift();
      return h ? json(200, h) : json(500, { error: "db down" });
    },
    window: { location: {} },
    setTimeout: () => 0, clearTimeout() {},
  });
  return { ctx, notice: elements.notice, health: elements.health };
}

test("data health is not a live region and announces only a change of its worst level", async () => {
  const fs = require("node:fs");
  const path = require("node:path");
  const src = fs.readFileSync(path.join(__dirname, "..", "static", "admin.html"), "utf8");
  assert.ok(/<div id="health" class="adm-health-body">/.test(src), "#health has no aria-live");

  const banned = { ...HEALTHY, live: { ...HEALTHY.live, banned: true, ban_reason: "x" } };
  const { ctx, notice, health } = healthPage([HEALTHY, HEALTHY, banned, banned, null, HEALTHY]);
  const step = async () => {
    notice.textContent = "";
    await ctx.loadHealth();
    return notice.textContent;
  };
  assert.strictEqual(await step(), "", "a healthy first load says nothing");
  assert.ok(!/role="(status|alert)"|aria-live/.test(health.innerHTML), "the re-rendered block holds no live region");
  assert.strictEqual(await step(), "", "an unchanged refresh says nothing");
  assert.match(await step(), /ingest stopped/i);
  assert.strictEqual(notice.className, "toast bad");
  assert.ok(!/role="(status|alert)"|aria-live/.test(health.innerHTML), "nor does a danger render");
  assert.strictEqual(await step(), "", "still banned says nothing");
  assert.match(await step(), /could not load data health/i);
  assert.match(await step(), /healthy/i);

  const first = healthPage([banned]);
  first.notice.textContent = "";
  await first.ctx.loadHealth();
  assert.match(first.notice.textContent, /ingest stopped/i, "a problem on the first load is announced");
  const warn = healthPage([{ ...HEALTHY, gaps: GAP }, HEALTHY]);
  await warn.ctx.loadHealth();
  assert.strictEqual(warn.notice.textContent, "", "warnings on the first load are on screen, not announced");
  await warn.ctx.loadHealth();
  assert.match(warn.notice.textContent, /healthy again/i);
});

test("admin avatars use the Discord image when there is one", () => {
  const { ctx } = page(["common.js", "admin.js"], {}, async () => ({ ok: true, status: 200, text: async () => "{}" }));
  const users = ctx.renderUsers([{ user_id: "1", username: "Alice", avatar_url: "https://cdn.discordapp.com/avatars/1/abc.png", can_lookup: true }], {}, "x");
  assert.ok(users.includes('<img class="av-img" src="https://cdn.discordapp.com/avatars/1/abc.png?size=64"'), "user avatar image");
  const ch = ctx.renderChannels([{ id: "c", owner_id: "1", owner_name: "Alice", member_count: 1, created_at: "2026-12-12T00:00:00Z",
    members: [{ user_id: "1", username: "Alice", avatar_url: "https://cdn.discordapp.com/avatars/1/abc.png" }] }]);
  assert.strictEqual((ch.match(/class="av-img"/g) || []).length, 2, "owner and member chip");
});

const AFF = {
  total: 50000, stale: 12000, oldest: "2026-12-09T00:00:00Z", stale_after_seconds: 21600, min_age_seconds: 3600, batch: 1000,
  min_wait_seconds: 300, max_wait_seconds: 1200, next_wave: "2026-12-15T12:07:00Z", last_wave: "2026-12-15T11:55:00Z",
  last_checked: 1000, last_error: "", failures: 0, checked: 38000,
};

test("affiliationTile shows how many capsuleers are due and when the next wave runs", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const now = Date.parse("2026-12-15T12:00:00Z");
  const html = ctx.affiliationTile(AFF, now);
  for (const want of ["Catching up", "12,000", "of 50,000 due", 'data-at="2026-12-15T12:07:00Z"', ">in 7m 0s</time>", "2026-12-15 11:55 UTC · 1,000 checked",
    "2026-12-09 00:00 UTC", "38,000 checked", "Up to 1,000 every 5m–20m", "once any is over 6h old", "never data under 1h old", 'aria-valuenow="38000"']) {
    assert.ok(html.includes(want), want + " missing from " + html);
  }
  // 12 waves at an average of 12m 30s.
  assert.ok(html.includes("about 2h 30m"), html);
  assert.match(html, /htile v-quiet/);
  const done = ctx.affiliationTile({ ...AFF, stale: 0 }, now);
  assert.ok(done.includes("Up to date") && done.includes(">now<"), done);
  const off = ctx.affiliationTile(null, now);
  assert.ok(off.includes(">Off<") && off.includes("ETS_AFFILIATION_REFRESH=false"), off);
});

test("a failing corp refresh shows on its tile, and warns after three waves in a row", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const now = Date.parse("2026-12-15T12:00:00Z");
  const once = { ...AFF, failures: 1, last_error: "esi: HTTP 502 <x>" };
  const tile = ctx.affiliationTile(once, now);
  assert.match(tile, /htile v-caution/);
  assert.ok(tile.includes("Failing") && tile.includes("esi: HTTP 502 &lt;x&gt;") && tile.includes("· failed"), tile);
  assert.strictEqual(ctx.healthProblems({ ...HEALTHY, affiliations: once }).length, 0, "one failure is no warning");
  const problems = ctx.healthProblems({ ...HEALTHY, affiliations: { ...once, failures: 3 } });
  assert.strictEqual(problems.length, 1);
  assert.ok(problems[0].html.includes("failed 3 waves in a row") && problems[0].html.includes("&lt;x&gt;"), problems[0].html);
  assert.ok(ctx.renderHealth({ ...HEALTHY, affiliations: AFF }).includes("Corp refresh"));
});

test("the next-wave countdown ticks down to due now", () => {
  const els = [];
  const fakeEl = (at, text) => ({ textContent: text, getAttribute: (k) => (k === "data-at" ? at : null) });
  const ctx = loadPage(["common.js", "admin.js"]);
  const at = "2026-12-15T12:07:00Z";
  const t0 = Date.parse("2026-12-15T12:00:00Z");
  assert.strictEqual(ctx.nextWaveText(at, t0), "in 7m 0s");
  assert.strictEqual(ctx.nextWaveText(at, t0 + 1000), "in 6m 59s");
  assert.strictEqual(ctx.nextWaveText(at, Date.parse(at) - 500), "due now");
  assert.strictEqual(ctx.nextWaveText(at, Date.parse(at) + 60000), "due now");
  els.push(fakeEl(at, "in 7m 0s"));
  ctx.document.querySelectorAll = (sel) => (sel === "time.aff-next[data-at]" ? els : []);
  ctx.tickCountdowns(t0 + 5000);
  assert.strictEqual(els[0].textContent, "in 6m 55s");
});

test("addUserError accepts Discord and EVE IDs", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  for (const ok of ["2117654321", "eve:2117654321", "123456789012345678"]) assert.strictEqual(ctx.addUserError(ok), "", ok);
  for (const bad of ["123", "eve:12", "abc", "eve:", "eve:0123456789"]) assert.notStrictEqual(ctx.addUserError(bad), "", bad);
});

test("renderUsers links EVE characters to zKillboard", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const eve = ctx.renderUsers([{ user_id: "eve:2117654321", username: "Some Capsuleer", can_lookup: true }], {}, "x");
  assert.ok(eve.includes('href="https://zkillboard.com/character/2117654321/"'), eve);
  assert.ok(eve.includes('target="_blank"') && eve.includes('rel="noopener"') && eve.includes(">EVE<"), eve);
  const discord = ctx.renderUsers([{ user_id: "200000000000000002", username: "Al", can_lookup: true }], {}, "x");
  assert.ok(!discord.includes("zkillboard") && !discord.includes(">EVE<"), discord);
});

test("renderUsers links an EVE user's ID to zKillboard before they have signed in", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.renderUsers([{ user_id: "eve:2117654321", username: "", can_lookup: true }], {}, "x");
  assert.ok(html.includes('<a href="https://zkillboard.com/character/2117654321/" target="_blank" rel="noopener">eve:2117654321</a>'), html);
});

test("renderAccessRequests lists Discord and EVE sign-ins with Add and Dismiss", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const now = Date.parse("2026-12-15T12:00:00Z");
  const html = ctx.renderAccessRequests([
    { user_id: "eve:2117654321", username: "Some <Capsuleer>", provider: "eve", attempts: 3, last_seen_at: "2026-12-15T10:00:00Z" },
    { user_id: "200000000000000002", username: "", provider: "discord", attempts: 1, last_seen_at: "2026-12-15T11:59:30Z" },
  ], now);
  assert.ok(html.includes('href="https://zkillboard.com/character/2117654321/"') && html.includes('target="_blank"'), html);
  assert.ok(html.includes("Some &lt;Capsuleer&gt;") && !html.includes("<Capsuleer>"), html);
  assert.ok(html.includes(">EVE<") && html.includes(">Discord<"), html);
  assert.ok(html.includes("3 tries") && html.includes("2h ago") && html.includes("1 try") && html.includes("30s ago"), html);
  assert.ok(html.includes('data-grant="eve:2117654321"') && html.includes('data-dismiss="200000000000000002"'), html);
  assert.strictEqual(ctx.renderAccessRequests([], now), "");
});

test("renderUsers lists linked logins with unlink buttons, escaped", () => {
  const { ctx } = page(["common.js", "admin.js"], {}, () => json(200, {}));
  const out = ctx.renderUsers([{
    user_id: "200000000000000002", username: "Main", can_lookup: true,
    logins: [
      { id: "200000000000000002", provider: "discord", username: "Main", primary: true },
      { id: "eve:90000001", provider: "eve", username: "<i>Alt</i>" },
    ],
  }], {}, "", NOW);
  assert.ok(out.includes("also signs in as"), out);
  assert.ok(out.includes('data-unlink-login="eve:90000001" data-account="200000000000000002"'), out);
  assert.ok(!out.includes("<i>Alt"), out);
  assert.ok(out.includes("https://zkillboard.com/character/90000001/"), out);
  assert.ok(!out.includes('data-unlink-login="200000000000000002"'), out);
});

const FEED_NAMES = { lookups: 1200, saved: 18450, invalid: 3, bad_ids: 2, skipped: 4, failures: 1, last_error: "esi: HTTP 502 <x>", last_lookup: "2026-12-16T12:00:05Z" };

test("feedNamesTile shows names added since startup, lookups and skips", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.feedNamesTile(FEED_NAMES);
  for (const want of ["Feed names", "18,450", "names added since startup", "1,200 lookups", "2026-12-16 12:00 UTC", "4 while ESI was limiting", "3 unknown", "2 skipped for a day", "esi: HTTP 502 &lt;x&gt;"]) {
    assert.ok(html.includes(want), want + " missing from " + html);
  }
  assert.ok(!html.includes("<x>"));
  assert.match(html, /htile v-quiet/);
  assert.ok(!/pilot/i.test(html));
  const failing = ctx.feedNamesTile({ ...FEED_NAMES, lookups: 10, failures: 8 });
  assert.match(failing, /htile v-caution/);
  assert.ok(failing.includes("Failing"), failing);
  const idle = ctx.feedNamesTile({ ...FEED_NAMES, lookups: 0, saved: 0, last_lookup: null, last_error: "", failures: 0 });
  assert.ok(idle.includes("none since startup"), idle);
  const off = ctx.feedNamesTile(null);
  assert.ok(off.includes(">Off<"), off);
  assert.ok(ctx.renderHealth({ ...HEALTHY, feed_names: FEED_NAMES }).includes("18,450"));
});

const CACHE = { characters: 1234567, corporations: 45678, alliances: 3210, unclassified: 12 };
const DATABASE = { killmails_estimate: 98765432, last_24h: 41234, oldest: "2025-12-16T00:00:12Z", size_bytes: 52613349376 };

test("cacheTile counts cached capsuleers, corporations and alliances", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.cacheTile(CACHE);
  for (const want of ["Name cache", "1,234,567", "capsuleers", "45,678", "3,210", "Corporations", "Alliances", "Unclassified", "12"]) {
    assert.ok(html.includes(want), want + " missing from " + html);
  }
  assert.match(html, /htile v-quiet/);
  assert.ok(!/pilot/i.test(html));
  assert.match(ctx.cacheTile({ characters: 0, corporations: 0, alliances: 0, unclassified: 0 }), /htile v-unknown/);
  assert.match(ctx.cacheTile(undefined), /htile v-unknown/);
  assert.ok(ctx.renderHealth({ ...HEALTHY, cache: CACHE }).includes("1,234,567"));
});

test("formatBytes uses binary units", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  assert.strictEqual(ctx.formatBytes(0), "0 B");
  assert.strictEqual(ctx.formatBytes(512), "512 B");
  assert.strictEqual(ctx.formatBytes(1536), "1.5 KiB");
  assert.strictEqual(ctx.formatBytes(52613349376), "49.0 GiB");
  assert.strictEqual(ctx.formatBytes(3 * 1024 ** 4), "3.0 TiB");
});

test("databaseTile shows killmails, the last day, the oldest kill and the size", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const html = ctx.databaseTile(DATABASE);
  for (const want of ["Database", "~98.8M", "killmails", "41,234", "2025-12-16 00:00 UTC", "49.0 GiB"]) {
    assert.ok(html.includes(want), want + " missing from " + html);
  }
  assert.match(html, /htile v-quiet/);
  const fresh = ctx.databaseTile({ killmails_estimate: null, last_24h: 0, oldest: null, size_bytes: 8 * 1024 * 1024 });
  assert.match(fresh, /htile v-unknown/);
  assert.ok(fresh.includes("none yet") && fresh.includes("8.0 MiB"), fresh);
  assert.match(ctx.databaseTile(undefined), /htile v-unknown/);
});

const ESI = { ok: 15234, client_errors: 3, server_errors: 2, no_response: 1, budget_remain: 97, budget_resets: "2026-12-16T12:01:00Z", paused: false };

test("esiTile shows the error budget and request counts", () => {
  const ctx = loadPage(["common.js", "admin.js"]);
  const now = Date.parse("2026-12-16T12:00:15Z");
  const html = ctx.esiTile(ESI, now);
  for (const want of ["ESI", "97", "of 100", "45s", "15,234", "Client errors", "Server errors", "No response"]) {
    assert.ok(html.includes(want), want + " missing from " + html);
  }
  assert.match(html, /htile v-quiet/);
  const low = ctx.esiTile({ ...ESI, budget_remain: 30 }, now);
  assert.match(low, /htile v-caution/);
  assert.ok(low.includes("Low"), low);
  const paused = ctx.esiTile({ ...ESI, paused: true }, now);
  assert.match(paused, /htile v-caution/);
  assert.ok(paused.includes("Limited"), paused);
  const unknown = ctx.esiTile({ ...ESI, budget_remain: null, budget_resets: null }, now);
  assert.match(unknown, /htile v-quiet/);
  assert.ok(unknown.includes("not reported"), unknown);
  assert.ok(ctx.esiTile(null, now).includes(">Off<"));
  assert.ok(ctx.renderHealth({ ...HEALTHY, esi: ESI }).includes("15,234"));
});
