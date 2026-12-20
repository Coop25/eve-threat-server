const test = require("node:test");
const assert = require("node:assert");
const { loadPage } = require("./app-source.cjs");

const w = loadPage(["common.js", "war.js"]);
// Values made inside the page's vm context are from another realm.
const plain = (v) => JSON.parse(JSON.stringify(v));

const TAMA = { id: 30002813, name: "Tama", security: 0.3 };
const KEDAMA = { id: 30002812, name: "Kedama", security: 0.3 };
const NOUR = { id: 30002811, name: "Nourvukaiken", security: 0.5 };
const sysN = (n) => ({ id: 30009000 + n, name: "S" + n, security: 0.1 });
const war = (over = {}) => ({ on: true, mainId: TAMA.id, jumps: 1, systems: [TAMA, KEDAMA, NOUR], ...over });

test("warParse falls back to an empty war for missing or corrupt data", () => {
  for (const raw of [null, "", "{", "[]", "5", "null", '"x"']) {
    const got = w.warParse(raw);
    assert.deepStrictEqual(plain(got), { on: false, mainId: 0, jumps: 1, systems: [] }, String(raw));
    assert.strictEqual(w.warIds(got), null);
  }
  const bad = w.warParse('{"on":true,"systems":"x"}');
  assert.deepStrictEqual(plain(bad), { on: true, mainId: 0, jumps: 1, systems: [] });
  assert.strictEqual(w.warIds(bad), null);
});

test("warParse keeps a good war", () => {
  assert.deepStrictEqual(plain(w.warParse(JSON.stringify(war()))), war());
});

test("warParse clamps jumps", () => {
  for (const [jumps, want] of [[-3, 0], [0, 0], [5, 5], [99, 5], ["x", 1], [null, 1], [2.4, 2]]) {
    assert.strictEqual(w.warParse(JSON.stringify(war({ jumps }))).jumps, want, String(jumps));
  }
});

test("warParse drops invalid, duplicate and wormhole systems", () => {
  const got = w.warParse(JSON.stringify(war({ systems: [null, 7, { id: "a", name: "A" }, { id: 5 }, { id: 31000005, name: "Thera" }, KEDAMA, KEDAMA, TAMA] })));
  assert.deepStrictEqual(plain(got.systems.map((s) => s.name)), ["Tama", "Kedama"]);
});

test("warParse caps the list at 20 and keeps the main system", () => {
  const many = Array.from({ length: 30 }, (_, i) => sysN(i));
  const got = w.warParse(JSON.stringify(war({ systems: [...many, TAMA] })));
  assert.strictEqual(got.systems.length, 20);
  assert.strictEqual(got.systems[0].id, TAMA.id);
  assert.strictEqual(got.mainId, TAMA.id);
});

test("warParse without its main system in the list has no war", () => {
  const got = w.warParse(JSON.stringify(war({ systems: [KEDAMA] })));
  assert.strictEqual(got.mainId, 0);
  assert.strictEqual(w.warIds(got), null);
});

test("warIds is the war systems only while war mode is active", () => {
  assert.deepStrictEqual([...w.warIds(war())].sort(), [NOUR.id, KEDAMA.id, TAMA.id]);
  assert.strictEqual(w.warIds(war({ on: false })), null);
  assert.strictEqual(w.warIds(war({ mainId: 0 })), null);
});

test("warTitle counts the other systems", () => {
  assert.strictEqual(w.warTitle(war({ systems: [TAMA] })), "War: Tama, today");
  assert.strictEqual(w.warTitle(war({ systems: [TAMA, KEDAMA] })), "War: Tama + 1 system, today");
  assert.strictEqual(w.warTitle(war()), "War: Tama + 2 systems, today");
});

test("warKey ignores order, and both it and warQuery are empty when off", () => {
  assert.strictEqual(w.warKey(war()), w.warKey(war({ systems: [NOUR, TAMA, KEDAMA] })));
  assert.notStrictEqual(w.warKey(war()), w.warKey(war({ systems: [TAMA] })));
  assert.strictEqual(w.warKey(war({ on: false })), "");
  assert.strictEqual(w.warQuery(war({ on: false })), "");
  assert.strictEqual(w.warQuery(war({ mainId: 0, systems: [] })), "");
  assert.strictEqual(w.warQuery(war({ systems: [TAMA, KEDAMA] })), `?systems=${KEDAMA.id},${TAMA.id}`);
});

test("warAdd adds a system without changing its input", () => {
  const before = war({ systems: [TAMA] });
  const r = w.warAdd(before, KEDAMA);
  assert.strictEqual(r.error, "");
  assert.deepStrictEqual(plain(r.war.systems.map((s) => s.id)), [TAMA.id, KEDAMA.id]);
  assert.strictEqual(before.systems.length, 1);
});

test("warAdd refuses a wormhole and a 21st system, and ignores a listed one", () => {
  assert.strictEqual(w.warAdd(war(), { id: 31000005, name: "Thera", security: -1 }).error, "War mode covers known space only.");
  const full = war({ systems: [TAMA, ...Array.from({ length: 19 }, (_, i) => sysN(i))] });
  const r = w.warAdd(full, KEDAMA);
  assert.strictEqual(r.error, "A war covers at most 20 systems.");
  assert.strictEqual(r.war.systems.length, 20);
  const same = w.warAdd(full, TAMA); // listed: fine even when full
  assert.strictEqual(same.error, "");
  assert.strictEqual(same.war.systems.length, 20);
});

test("warRemove drops a system but never the main one", () => {
  const before = war();
  assert.deepStrictEqual(plain(w.warRemove(before, KEDAMA.id).systems.map((s) => s.id)), [TAMA.id, NOUR.id]);
  assert.strictEqual(w.warRemove(before, TAMA.id).systems.length, 3);
  assert.strictEqual(before.systems.length, 3);
});

test("chips escape names, and the main system has no remove button", () => {
  const html = w.warChipsHtml(war({ systems: [TAMA, { id: 5, name: "<img src=x onerror=alert(1)>", security: 0.1 }] }));
  assert.ok(!html.includes("<img"), html);
  assert.strictEqual((html.match(/<button/g) || []).length, 1);
  assert.ok(!html.includes("Remove Tama"));
  assert.ok(html.includes('aria-label="Remove &lt;img'));
});

// ---------- the setup bar, on stub elements ----------

const tick = () => new Promise((r) => setImmediate(r));

/** Mounts the bar with a fetch the test answers by hand. */
function mountBar(saved, opts = {}) {
  const els = {};
  const el = (id) => (els[id] ||= {
    id, value: "", hidden: false, innerHTML: "", textContent: "", className: "", attrs: {}, on: {},
    setAttribute(k, v) { this.attrs[k] = v; },
    addEventListener(t, fn) { this.on[t] = fn; },
    focus() { this.focused = true; },
  });
  const win = {};
  const store = { "war-mode": saved === undefined ? null : JSON.stringify(saved) };
  const calls = [];
  const ctx = loadPage(["common.js", "war.js"], {
    document: { body: { dataset: {} }, getElementById: el, querySelectorAll: () => [], addEventListener() {} },
    window: {
      localStorage: {
        getItem: (k) => { if (opts.blocked) throw new Error("blocked"); return store[k]; },
        setItem: (k, v) => { if (opts.blocked) throw new Error("blocked"); store[k] = v; },
      },
      addEventListener: (t, fn) => (win[t] = fn),
    },
    setTimeout: (fn) => { void fn; return 0; }, clearTimeout() {},
    fetch: (url) => new Promise((resolve) => calls.push({
      url, answer: (body, status = 200) => resolve({ status, ok: status < 400, text: async () => JSON.stringify(body) }),
    })),
  });
  const changes = [];
  const first = ctx.mountWarBar((x) => changes.push(plain(x)));
  return { els, el, win, store, calls, changes, first };
}

const near = (...systems) => ({ systems: systems.map((s, i) => ({ ...s, jumps: i ? 1 : 0 })), truncated: false });
const setMain = (b, name) => { b.el("war-main").value = name; b.el("war-main").on.change({}); };
const setJumps = (b, n) => { b.el("war-jumps").value = String(n); b.el("war-jumps").on.change({}); };

test("the War mode button opens the bar, and Turn off keeps the list", () => {
  const b = mountBar(war({ on: false }));
  assert.strictEqual(b.el("war-bar").hidden, true);
  assert.strictEqual(b.first.on, false);
  b.el("war-btn").on.click({});
  assert.strictEqual(b.el("war-bar").hidden, false);
  assert.strictEqual(b.el("war-btn").attrs["aria-pressed"], "true");
  assert.strictEqual(b.changes.at(-1).on, true);
  b.el("war-off").on.click({});
  assert.strictEqual(b.el("war-bar").hidden, true);
  assert.strictEqual(JSON.parse(b.store["war-mode"]).systems.length, 3);
  assert.strictEqual(b.calls.length, 0);
});

test("Turn off moves focus to Filters when the War mode button is folded away", () => {
  const b = mountBar(war());
  b.el("war-off").on.click({});
  assert.strictEqual(b.el("war-btn").focused, true);
  const f = mountBar(war());
  f.el("war-btn").offsetParent = null;
  f.el("war-off").on.click({});
  assert.strictEqual(f.el("map-more").focused, true);
  assert.strictEqual(f.el("war-btn").focused, undefined);
});

test("choosing the main system fills the list", async () => {
  const b = mountBar({ on: true });
  setMain(b, "tama");
  assert.ok(b.calls[0].url.startsWith("/api/systems?q=tama"));
  b.calls[0].answer([TAMA]);
  await tick();
  assert.strictEqual(b.calls[1].url, `/api/systems/near?id=${TAMA.id}&jumps=1`);
  assert.strictEqual(b.changes.length, 0);
  b.calls[1].answer(near(TAMA, KEDAMA));
  await tick();
  assert.deepStrictEqual(b.changes.at(-1).systems, [TAMA, KEDAMA]);
  assert.strictEqual(b.changes.at(-1).mainId, TAMA.id);
  assert.strictEqual(b.el("war-main").value, "Tama");
});

test("a slow older fill never overwrites the newer list", async () => {
  const b = mountBar(war());
  setJumps(b, 2);
  setJumps(b, 0);
  b.calls[1].answer(near(TAMA));
  await tick();
  b.calls[0].answer(near(TAMA, KEDAMA, NOUR));
  await tick();
  assert.strictEqual(b.changes.length, 1);
  assert.deepStrictEqual(b.changes[0].systems, [TAMA]);
  assert.strictEqual(b.changes[0].jumps, 0);
});

test("changing the jumps while the main system is being looked up keeps both", async () => {
  const b = mountBar(war());
  setMain(b, "Kedama");
  setJumps(b, 3);
  b.calls[0].answer([KEDAMA]);
  b.calls[1].answer([KEDAMA]);
  await tick();
  assert.strictEqual(b.calls.length, 3);
  assert.strictEqual(b.calls[2].url, `/api/systems/near?id=${KEDAMA.id}&jumps=3`);
});

test("a failed fill keeps the war and says so", async () => {
  const b = mountBar(war());
  setJumps(b, 4);
  b.calls[0].answer({ error: "boom" }, 500);
  await tick();
  assert.strictEqual(b.changes.length, 0);
  assert.strictEqual(b.el("war-jumps").value, "1");
  assert.ok(b.el("notice").textContent.includes("boom"));
});

test("an unknown main system is refused", async () => {
  const b = mountBar(war());
  setMain(b, "Nowhere");
  b.calls[0].answer([]);
  await tick();
  assert.strictEqual(b.el("notice").textContent, "No known-space system called Nowhere.");
  assert.strictEqual(b.el("war-main").value, "Tama");
  assert.strictEqual(b.changes.length, 0);
});

test("turning war mode off during a fill stays off", async () => {
  const b = mountBar(war());
  setJumps(b, 2);
  b.el("war-off").on.click({});
  b.calls[0].answer(near(TAMA, KEDAMA));
  await tick();
  assert.strictEqual(b.changes.at(-1).on, false);
});

const addSys = (b, name) => { b.el("war-add").value = name; b.el("war-add").on.change({}); };

test("two systems added quickly are both kept", async () => {
  const b = mountBar(war({ systems: [TAMA] }));
  addSys(b, "Kedama");
  addSys(b, "Nourvukaiken");
  b.calls[0].answer([KEDAMA]);
  b.calls[1].answer([NOUR]);
  await tick();
  assert.deepStrictEqual(b.changes.at(-1).systems, [TAMA, KEDAMA, NOUR]);
});

test("turning war mode off while a system is being added stays off", async () => {
  const b = mountBar(war({ systems: [TAMA] }));
  addSys(b, "Kedama");
  b.el("war-off").on.click({});
  b.calls[0].answer([KEDAMA]);
  await tick();
  assert.strictEqual(b.changes.at(-1).on, false);
});

test("a system being added never lands in a war around another main system", async () => {
  const b = mountBar(war({ systems: [TAMA] }));
  addSys(b, "Kedama");
  b.win.storage({ key: "war-mode", newValue: JSON.stringify({ on: true, mainId: NOUR.id, jumps: 1, systems: [NOUR] }) });
  b.calls[0].answer([KEDAMA]);
  await tick();
  assert.deepStrictEqual(b.changes.at(-1).systems, [NOUR]);
  assert.strictEqual(b.changes.length, 1);
});

test("more than 20 in range is said", async () => {
  const b = mountBar(war());
  setJumps(b, 5);
  b.calls[0].answer({ ...near(TAMA, KEDAMA), truncated: true });
  await tick();
  assert.strictEqual(b.el("notice").textContent, "More than 20 systems are in range: kept the 20 nearest.");
});

test("a change in another tab is followed", () => {
  const b = mountBar(war());
  b.win.storage({ key: "kills-settings", newValue: "{}" });
  assert.strictEqual(b.changes.length, 0);
  b.win.storage({ key: "war-mode", newValue: JSON.stringify(war({ on: false })) });
  assert.strictEqual(b.changes.at(-1).on, false);
  assert.strictEqual(b.el("war-bar").hidden, true);
});

test("blocked storage still runs a war for this visit", () => {
  const b = mountBar(undefined, { blocked: true });
  assert.strictEqual(b.first.on, false);
  b.el("war-btn").on.click({});
  assert.strictEqual(b.changes.at(-1).on, true);
});

for (const f of ["kills.html", "map.html"]) {
  test(`static/${f} has the war bar and loads war.js before its page script`, () => {
    const src = require("node:fs").readFileSync(require("node:path").join(__dirname, "../static", f), "utf8");
    for (const id of ["war-btn", "war-bar", "war-main", "war-jumps", "war-list", "war-add", "war-off"]) assert.ok(src.includes(`id="${id}"`), id);
    const at = (s) => src.indexOf(`/static/${s}"`);
    assert.ok(at("common.js") < at("war.js") && at("war.js") < at(f.replace("html", "js")), "script order");
  });
}
