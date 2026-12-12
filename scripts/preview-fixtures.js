// Dev-only fixtures for scripts/preview.cjs. Loaded before the page's own
// scripts, it replaces window.fetch and window.EventSource with fakes that
// answer every API the pages call with data in the server's real JSON shapes
// (see internal/web handlers and sse.go streamEventJSON), so the pages can be
// viewed and screenshotted without Discord login or a database.
//
// Query switches: ?members=14 (a 14-member channel), ?personal=1 (personal
// session, no channel), ?member=1 (in Halvard's channel, not the owner: no
// member names), ?empty=1 (no cards, tokens, channels or gaps),
// ?collapsed=1 / ?collapsed=0 (start with the live-systems column collapsed or
// expanded; stored in localStorage like the page's own toggle), ?scanning=1
// (two seconds in, a 1,248-name scan of Tama starts: progress, a partial card,
// then the final card), ?scanning=new (the same for Jita, which has no card
// yet: a stand-in tile until its partial card comes). Submitting the paste box
// plays such a scan too.
// Never served by the Go binary.
(function () {
  "use strict";

  const params = new URLSearchParams(location.search);
  const EMPTY = params.get("empty") === "1";
  const MEMBERS = params.get("members") === "14" ? 14 : 4;
  if (params.has("collapsed")) {
    try {
      localStorage.setItem("tilesCollapsed", params.get("collapsed") === "1" ? "1" : "");
    } catch {
      // Storage blocked: the page starts expanded.
    }
  }
  const NOW = Date.now();
  const CARD_TTL_MS = 15 * 60 * 1000; // the server's default CardTTL
  const LATENCY_MS = 40;

  // ---------- helpers ----------

  /** "38m" / "2h" / "3d" / "12s" -> ISO time that long before now. */
  function ago(spec) {
    const m = /^(\d+)([smhd])$/.exec(spec);
    if (!m) throw new Error("bad age " + spec);
    const unit = { s: 1e3, m: 6e4, h: 36e5, d: 864e5 }[m[2]];
    return new Date(NOW - Number(m[1]) * unit).toISOString();
  }

  /** Stable fake ID from a name, like the scan mockup's fakeId. */
  function fakeId(kind, name) {
    let h = 0;
    for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0;
    return ({ character: 2112000000, corporation: 98000000, alliance: 99000000 }[kind] || 0) + (h % 900000);
  }

  function zkill(kind, id) {
    return "https://zkillboard.com/" + kind + "/" + id + "/";
  }

  function plural(n, one, many) {
    return n === 1 ? one : many;
  }

  // Same seeded generator and name pools as the scan mockup's script.
  let seed = 7;
  function rnd() {
    seed = (seed * 9301 + 49297) % 233280;
    return seed / 233280;
  }
  function pick(a) {
    return a[Math.floor(rnd() * a.length)];
  }
  const FIRST = ["Arlen", "Brisa", "Cato", "Dessa", "Evik", "Farra", "Golan", "Hesk", "Ivo", "Jorun", "Kaela", "Lusk", "Mavren", "Neri", "Orsk", "Pella", "Quill", "Rasmo", "Sefa", "Toller", "Ulme", "Varn", "Wenna", "Yorick", "Zana", "Ottar", "Liss", "Brannoch", "Semra", "Idris"];
  const LAST = ["Aurel", "Brakk", "Castellan", "Dunmore", "Erevan", "Falk", "Gaunt", "Harrow", "Iskander", "Juhl", "Kestrel", "Lorne", "Marrak", "Nyberg", "Ostrava", "Pell", "Quorin", "Rask", "Solberg", "Tarn", "Uvald", "Venn", "Wyck", "Ystad", "Zeller"];
  const NPC = [["State War Academy", ""], ["School of Applied Knowledge", ""], ["Pator Tech School", ""], ["Ten Kesh Logistics", "Quiet Ledger Union"], ["Orbital Haulage Co.", ""], ["Saltmarsh Holdings", "Cold Meridian"], ["Tidewater Mining Concern", ""], ["Halcyon Freight", ""], ["Graywater Assembly", "Northline Accord"], ["Brass Lantern Traders", ""]];

  // ---------- users ----------

  const USERS = ["coop25", "Halvard", "mira.k", "Teshi", "Brannoch", "Vossk Aurel", "ilya.d", "Dren", "Sefa Quorin", "Kestrel_9", "Marrak", "Ottar Lund", "nyx", "Tobben Hask"]
    .map((name, i) => ({ user_id: "1844674407370955" + String(16 + i * 3), username: name, avatar_url: "" })); // 18-digit Discord IDs
  const ME = USERS[0];
  const userByName = (name) => USERS.find((u) => u.username === name) || ME;

  // ---------- capsuleers (rows) ----------

  /**
   * One scan.Row. `t` is the mockup's row: name, corp, ally, kills, ganks,
   * last ("38m" or null), level, tags. Unresolved names get resolved: false.
   */
  function row(t) {
    if (t.unresolved) {
      return {
        character_id: 0, name: t.name, resolved: false, kills: 0, ganks: 0, hunting_kills: 0, gank_hull_kills: 0, last_kill: null,
        hunter: false, ganker: false, score: 0, level: "unknown", reasons: [],
        corp_name: "", alliance_name: "", zkill_url: "", corp_zkill_url: "", alliance_zkill_url: "",
      };
    }
    const kills = t.kills || 0;
    const ganks = t.ganks || 0;
    const hunter = (t.tags || []).includes("hunter");
    const ganker = (t.tags || []).includes("ganker");
    const huntingKills = hunter ? Math.max(3, Math.round(kills * 0.6)) : Math.min(2, Math.floor(kills / 4));
    const days = t.last ? Math.min(90, 20 + kills) : 0;
    const reasons = [];
    if (hunter) reasons.push((kills > 25 ? "solo" : "small-gang") + " kills on " + huntingKills + " " + plural(huntingKills, "Mining Barge", "Mining Barges") + " in the last " + days + " days");
    if (ganks) reasons.push(ganks + " " + plural(ganks, "gank", "ganks") + " in the last " + days + " days");
    if (ganker) reasons.push(ganks + " highsec " + plural(ganks, "kill", "kills") + " in Catalysts in the last " + days + " days");
    if (kills - huntingKills > 0) reasons.push((kills - huntingKills) + " " + (reasons.length ? "other " : "") + plural(kills - huntingKills, "kill", "kills") + " in the last " + days + " days");
    const charId = fakeId("character", t.name);
    const corpId = t.corp ? fakeId("corporation", t.corp) : 0;
    const allyId = t.ally ? fakeId("alliance", t.ally) : 0;
    return {
      character_id: charId, name: t.name, resolved: true, kills, ganks, hunting_kills: huntingKills, gank_hull_kills: ganker ? ganks : 0,
      last_kill: t.last ? ago(t.last) : null, hunter, ganker, score: scoreOf(t.level, kills, ganks), level: t.level,
      reasons: reasons.slice(0, 3),
      corp_name: t.corp || "", alliance_name: t.ally || "",
      zkill_url: zkill("character", charId),
      corp_zkill_url: corpId ? zkill("corporation", corpId) : "",
      alliance_zkill_url: allyId ? zkill("alliance", allyId) : "",
    };
  }

  /** The mockup's score bands: high 70-99, caution 30-69, low 0-29. */
  function scoreOf(level, kills, ganks) {
    if (level === "high") return Math.min(99, 70 + Math.round(kills / 2));
    if (level === "caution") return 30 + Math.min(39, kills * 4 + ganks * 6);
    if (level === "low") return Math.min(29, kills * 5);
    return 0;
  }

  function threat(name, corp, ally, kills, ganks, last, level, tags) {
    return { name, corp, ally, kills, ganks, last, level, tags: tags || [] };
  }

  function lows(n) {
    const out = [];
    for (let i = 0; i < n; i++) {
      const org = pick(NPC);
      const k = rnd() < 0.7 ? 0 : Math.ceil(rnd() * 3);
      out.push(threat(pick(FIRST) + " " + pick(LAST), org[0], org[1], k, 0, k ? Math.ceil(rnd() * 80) + "d" : null, "low"));
    }
    return out;
  }

  // ---------- verdict (mirrors internal/threat/verdict.go) ----------

  const LEVEL_RANK = { low: 0, unknown: 1, caution: 2, high: 3 };

  function verdictFor(rows, space, coverage) {
    const resolved = rows.filter((r) => r.resolved);
    const unresolved = rows.length - resolved.length;
    const v = { level: "quiet", headline: "", driving: [], reasons: [], coverage_warning: coverage ? "History incomplete for this window. Kills may be missing" : "" };
    if (!resolved.length) return Object.assign(v, { level: "unknown", headline: "Unknown: no capsuleers resolved" });
    const top = resolved.reduce((t, r) => (LEVEL_RANK[r.level] > LEVEL_RANK[t] ? r.level : t), "low");
    if (top !== "high" && top !== "caution") {
      if (unresolved) {
        return Object.assign(v, {
          level: "caution", headline: "Caution: " + unresolved + " " + plural(unresolved, "capsuleer", "capsuleers") + " not resolved",
          reasons: [unresolved + " " + plural(unresolved, "capsuleer", "capsuleers") + " not resolved, no kill data for them"],
        });
      }
      if (coverage) return Object.assign(v, { level: "caution", headline: "Caution: kill history incomplete" });
      return Object.assign(v, { headline: "Looks quiet" });
    }
    const driving = resolved.filter((r) => r.level === top).sort((a, b) => b.score - a.score || a.character_id - b.character_id);
    const n = driving.length;
    if (top === "caution") {
      v.level = "caution";
      v.headline = "Caution: " + n + " " + plural(n, "capsuleer", "capsuleers") + " worth watching";
    } else {
      v.level = "danger";
      v.headline = space === "highsec" && driving.every((d) => d.ganker) ? "Danger: gankers in local" : "Danger: " + n + " likely " + plural(n, "hunter", "hunters");
    }
    for (let i = 0; i < 3 && v.reasons.length < 3; i++) {
      for (const d of driving) {
        if (!v.driving.includes(d.character_id)) v.driving.push(d.character_id);
        if (i < d.reasons.length && v.reasons.length < 3) v.reasons.push(d.name + ": " + d.reasons[i]);
      }
    }
    if (unresolved && v.reasons.length < 3) v.reasons.push(unresolved + " " + plural(unresolved, "capsuleer", "capsuleers") + " not resolved, no kill data for them");
    return v;
  }

  // ---------- the 10 sample systems from the scan mockup ----------

  // Security values match the game; the system IDs are illustrative (Tama,
  // Amamake, Uedama and 1DQ1-A are real) and only feed zKillboard links here.
  // `character` marks a desktop-app scan and names the scanning character.
  const SYSTEMS = [
    { id: 30002813, name: "Tama", security: 0.3, space: "lowsec", by: "Halvard", age: "12s", character: "Halvard Rask",
      rows: [
        threat("Korrin Thale", "Iron Wake Reavers", "Cold Meridian", 17, 0, "38m", "high", ["hunter"]),
        threat("Vexa Morrow", "Black Lantern Syndicate", "Umbral Compact", 41, 0, "2h", "high", ["hunter"]),
        threat("Ashen Kirov", "Black Lantern Syndicate", "Umbral Compact", 28, 1, "19h", "high", ["hunter"]),
        threat("Ilse Varan", "Ninth Ledger", "Cold Meridian", 7, 0, "3d", "caution"),
        threat("Drask Oyelaran", "Kessel Drift Industries", "", 2, 2, "5d", "caution", ["ganker"]),
        threat("Nyx Calloway", "Unknown corporation", "", 0, 0, null, "unknown"),
        threat("Tobben Hask", "Pator Tech School", "", 0, 0, null, "unknown"),
        { name: "Xx Pew Xx", unresolved: true },
      ].concat(lows(40)) },
    { id: 30002537, name: "Amamake", security: 0.4, space: "lowsec", by: "Teshi", age: "40s",
      rows: [
        threat("Rhea Valtari", "Snuff Lantern Co.", "Umbral Compact", 63, 0, "1h", "high", ["hunter"]),
        threat("Gorm Tavik", "Snuff Lantern Co.", "Umbral Compact", 22, 0, "6h", "high", ["hunter"]),
        threat("Pell Morrow", "Ninth Ledger", "", 3, 0, "12d", "caution"),
      ].concat(lows(61)) },
    { id: 30002768, name: "Uedama", security: 0.5, space: "highsec", by: "coop25", age: "2m", coverage: true,
      rows: [threat("Murl Gantry", "Saltgrave Collective", "", 6, 5, "1d", "caution", ["ganker"])].concat(lows(22)) },
    { id: 30003504, name: "Rancer", security: 0.4, space: "lowsec", by: "Halvard", age: "3m", character: "Halvard Rask",
      rows: [threat("Isk Harrow", "Gatecamp Gentry", "", 19, 0, "2h", "high", ["hunter"])].concat(lows(14)) },
    { id: 30004759, name: "1DQ1-A", security: -0.4, space: "nullsec", by: "coop25", age: "4m", character: "Coop Varn",
      rows: [
        threat("Ulme Brakk", "Frostline Wardens", "Cold Meridian", 6, 0, "1d", "caution"),
        threat("Sefa Lorne", "Frostline Wardens", "Cold Meridian", 4, 0, "3d", "caution"),
      ].concat(lows(118)) },
    { id: 30002053, name: "Hek", security: 0.5, space: "highsec", by: "mira.k", age: "5m",
      rows: [threat("Torv Quist", "Saltgrave Collective", "", 2, 1, "9d", "caution", ["ganker"])].concat(lows(51)) },
    { id: 30003715, name: "Niarja", security: 0.5, space: "highsec", by: "mira.k", age: "6m", rows: lows(9) },
    // No name resolved, so the server's verdict is UNKNOWN.
    { id: 31000005, name: "J123405", security: -1, space: "wormhole", by: "Teshi", age: "8m",
      rows: [{ name: "Nyx Calloway", unresolved: true }, { name: "Orsk Valko", unresolved: true }, { name: "Ghost Rider 9", unresolved: true }, { name: "xX Void Xx", unresolved: true }] },
    { id: 30003071, name: "Sivala", security: 0.6, space: "highsec", by: "Halvard", age: "11m", character: "Halvard Rask", rows: lows(31) },
    { id: 30003066, name: "Aufay", security: 0.5, space: "highsec", by: "coop25", age: "14m", rows: lows(17) },
  ];

  let scanSeq = 5000;

  /**
   * A stream "card" event for a sample system: {system_id, raised, card, scan}.
   * `over` replaces rows (mockup-shaped) or sets raised / createdAt.
   */
  function cardEvent(sys, over) {
    over = over || {};
    const rows = (over.rows || sys.rows).map(row);
    const verdict = verdictFor(rows, sys.space, sys.coverage);
    const pilots = rows.map((r) => {
      const p = Object.assign({}, r);
      for (const k of ["corp_name", "alliance_name", "zkill_url", "corp_zkill_url", "alliance_zkill_url"]) delete p[k];
      return p;
    });
    const uniq = (xs) => [...new Set(xs.filter(Boolean))];
    const submitter = sessionState.shared ? userByName(sys.by) : ME;
    const createdAt = over.createdAt || ago(sys.age);
    const card = {
      system_id: sys.id, system_name: sys.name, security: sys.security, space: sys.space,
      result: { pilots, verdict, groups: [] },
      rows,
      unresolved: rows.filter((r) => !r.resolved).map((r) => r.name),
      watch: {
        characters: uniq(rows.map((r) => r.character_id)),
        corporations: uniq(rows.map((r) => (r.corp_zkill_url ? fakeId("corporation", r.corp_name) : 0))),
        alliances: uniq(rows.map((r) => (r.alliance_zkill_url ? fakeId("alliance", r.alliance_name) : 0))),
      },
      hash: "preview-" + sys.id + "-" + createdAt,
    };
    const ev = {
      system_id: sys.id, card,
      scan: {
        id: ++scanSeq, submitted_by: submitter.user_id, submitted_by_name: submitter.username,
        scanner_character: sys.character || "",
        source: sys.character ? "desktop" : "paste", created_at: createdAt,
        expires_at: new Date(Date.parse(createdAt) + CARD_TTL_MS).toISOString(),
      },
    };
    if (over.raised) ev.raised = true; // omitempty on the server
    return ev;
  }

  // ---------- a scan being scored (mirrors live.Hub.PublishScan) ----------

  /** A row whose name the server has not looked up yet (partial cards). */
  function pendingRow(name) {
    return {
      character_id: 0, name, resolved: false, pending: true, kills: 0, ganks: 0, hunting_kills: 0, pod_kills: 0, gank_hull_kills: 0,
      last_kill: null, hunter: false, ganker: false, score: 0, level: "unknown", reasons: [],
      corp_name: "", alliance_name: "", zkill_url: "", corp_zkill_url: "", alliance_zkill_url: "",
    };
  }

  /**
   * The partial card for a final card event: the first `known` rows were in
   * the name cache, the rest are still being looked up.
   */
  function partialEvent(final, sys, known) {
    const ev = JSON.parse(JSON.stringify(final));
    const card = ev.card;
    const cached = card.rows.slice(0, known);
    const pending = card.rows.slice(known).map((r) => pendingRow(r.name));
    const verdict = verdictFor(cached, sys.space, sys.coverage);
    const n = pending.length;
    const lookingUp = n + " " + plural(n, "capsuleer", "capsuleers");
    if (!cached.length) verdict.headline = "Looking up " + lookingUp;
    else if (verdict.level === "quiet") verdict.headline = "Looks quiet so far, looking up " + lookingUp;
    card.rows = cached.concat(pending);
    card.result = { pilots: card.rows.map((r) => Object.assign({}, r)), verdict, groups: [] };
    card.unresolved = cached.filter((r) => !r.resolved).map((r) => r.name);
    card.watch.characters = card.watch.characters.filter((id) => cached.some((r) => r.character_id === id));
    card.partial = true;
    card.pending = pending.map((r) => r.name);
    card.hash = "partial-" + card.hash;
    delete ev.raised; // a partial card is never raised
    return ev;
  }

  /**
   * Plays a new scan of sys with `extra` more capsuleers than its sample rows:
   * scan_progress (names 0 of all), a partial card at partialAt ms (a third of
   * the names cached), names progress per 500-name ESI batch every step ms,
   * "history", then the final card.
   */
  function simulateScan(sys, extra, step, partialAt) {
    const createdAt = new Date().toISOString();
    const rows = sys.rows.concat(lows(extra));
    const final = cardEvent(sys, { rows, createdAt });
    const known = Math.ceil(sys.rows.length / 3);
    const lookups = rows.length - known;
    const at = (ms, type, data) => setTimeout(() => emitAll(type, data), ms);
    at(0, "scan_progress", { system_id: sys.id, stage: "names", done: 0, total: rows.length });
    at(partialAt, "card", partialEvent(final, sys, known));
    let t = partialAt;
    for (let done = 0; done < lookups;) {
      done = Math.min(lookups, done + 500);
      t += step;
      at(t, "scan_progress", { system_id: sys.id, stage: "names", done, total: lookups });
    }
    t += step;
    at(t, "scan_progress", { system_id: sys.id, stage: "history", done: 0, total: 0 });
    at(t + step, "card", final);
  }

  /** A system with no sample card, for ?scanning=new. */
  const JITA = { id: 30000142, name: "Jita", security: 0.9, space: "highsec", by: "coop25", age: "0s", rows: lows(60) };

  // ---------- session ----------

  const sessionState = {
    shared: params.get("personal") !== "1",
    personalId: "6f1c0a52-3b7e-4d0a-9a51-0c6e2b1f7a01",
    channelId: "c3a9e7d4-58b2-4f61-8e0d-2a7b9c4d1e35",
    token: "k7Qm2vXw9pLr4TzA",
  };

  function currentSession() {
    if (!sessionState.shared) return { session: sessionState.personalId, shared: false, is_owner: true, members: [] };
    const members = USERS.slice(0, MEMBERS);
    if (params.get("member") === "1") {
      // The server sends member names only to the owner.
      return {
        session: sessionState.channelId, shared: true, is_owner: false,
        owner_name: USERS[1].username, member_count: members.length,
        share_url: location.origin + "/s/" + sessionState.token, members: [],
      };
    }
    return {
      session: sessionState.channelId, shared: true, is_owner: true,
      owner_name: ME.username, member_count: members.length,
      share_url: location.origin + "/s/" + sessionState.token,
      members,
    };
  }

  // ---------- settings, tokens, admin ----------

  let settings = {
    window: "90d", space_filter: "all", include_structures: true, include_deployables: true, include_padding: true,
    high_threat_kills: 3, high_threat_ganks: 1, nearby_jumps: 0, alert_sound: false,
  };

  let tokenSeq = 10;
  const tokensByUser = new Map();
  function token(userId, name, created, used) {
    return { id: "tok-" + ++tokenSeq, user_id: userId, name, created_at: ago(created), last_used_at: used ? ago(used) : null };
  }
  if (!EMPTY) {
    tokensByUser.set(ME.user_id, [token(ME.user_id, "Desktop - main rig", "21d", "3m"), token(ME.user_id, "Laptop", "60d", "9d"), token(ME.user_id, "Old install", "120d", null)]);
    tokensByUser.set(USERS[1].user_id, [token(USERS[1].user_id, "Halvard desktop", "14d", "40s")]);
    tokensByUser.set(USERS[3].user_id, [token(USERS[3].user_id, "teshi-pc", "33d", "2d"), token(USERS[3].user_id, "teshi-laptop", "5d", null)]);
  }
  const tokensOf = (id) => tokensByUser.get(id) || [];

  const adminUsers = [
    { user_id: ME.user_id, username: ME.username, avatar_url: "", can_lookup: true, can_manage_users: true, is_super_admin: true, last_active_at: ago("12s") },
    { user_id: USERS[1].user_id, username: "Halvard", avatar_url: "", can_lookup: true, can_manage_users: true, is_super_admin: false, last_active_at: ago("40s") },
    { user_id: USERS[2].user_id, username: "mira.k", avatar_url: "", can_lookup: true, can_manage_users: false, is_super_admin: false, last_active_at: ago("5m") },
    { user_id: USERS[3].user_id, username: "Teshi", avatar_url: "", can_lookup: true, can_manage_users: false, is_super_admin: false, last_active_at: ago("2h") },
    { user_id: USERS[4].user_id, username: "Brannoch", avatar_url: "", can_lookup: false, can_manage_users: false, is_super_admin: false, last_active_at: ago("40d") },
    // Added by an admin but never signed in: no username, no last_active_at.
    { user_id: "301234567890123456", username: "", avatar_url: "", can_lookup: true, can_manage_users: false, is_super_admin: false },
  ];

  function adminChannels() {
    if (EMPTY) return [];
    const out = [];
    if (sessionState.shared) {
      const members = USERS.slice(0, MEMBERS);
      out.push({ id: sessionState.channelId, owner_id: ME.user_id, owner_name: ME.username, created_at: ago("47m"), member_count: members.length, members });
    }
    const t = [USERS[3], USERS[6], USERS[9]];
    out.push({ id: "9b2e4f60-7c1d-4e3a-b8f5-6d0a1c2e3f47", owner_id: t[0].user_id, owner_name: t[0].username, created_at: ago("3h"), member_count: t.length, members: t });
    return out;
  }

  function health() {
    return {
      live: { checkpoint: 98231457, last_success: ago("20s"), last_kill_time: ago("95s"), lag_seconds: 95, error: "", banned: false, ban_reason: "" },
      backfill: { done: 340, total: 365, partial: 6, unavailable: 1, failed: 2 },
      gaps: EMPTY ? [] : [{ from: ago("9d"), to: ago("8d") }, { from: ago("3d"), to: ago("2d") }],
      labels: { ganked_match: 0.94, padding_match: 0.88, ganked_sample: 412, padding_sample: 1290, sample: 1702 },
      labels_computing: false,
      enrichment: { queued: 37 },
    };
  }

  // ---------- fake fetch ----------

  const realFetch = window.fetch.bind(window);

  function json(status, body) {
    return new Response(body === undefined ? null : JSON.stringify(body), {
      status, headers: body === undefined ? {} : { "Content-Type": "application/json" },
    });
  }

  function readBody(init) {
    try {
      return init && init.body ? JSON.parse(String(init.body)) : {};
    } catch {
      return {};
    }
  }

  function route(method, path, query, body) {
    let m;
    if (method === "GET" && path === "/api/me") {
      return json(200, { user: { id: ME.user_id, username: ME.username, avatar_url: ME.avatar_url }, permissions: { can_lookup: true, can_manage_users: true, is_super_admin: true } });
    }
    if (path === "/api/me/settings") {
      if (method === "PUT") settings = Object.assign({}, settings, body);
      return json(200, settings);
    }
    if (method === "GET" && path === "/api/me/endpoint") return json(200, { url: location.origin + "/api/v1/scans" });
    if (method === "GET" && path === "/api/sessions/current") return json(200, currentSession());
    if (method === "POST" && path === "/api/sessions/share") {
      if (sessionState.shared) return json(409, { error: "share is only offered from your personal session; leave the channel first" });
      sessionState.shared = true;
      sessionChanged();
      return json(200, { share_url: location.origin + "/s/" + sessionState.token, session: sessionState.channelId });
    }
    if (method === "POST" && path === "/api/sessions/leave") {
      sessionState.shared = false;
      sessionChanged();
      return json(204);
    }
    if (method === "POST" && (m = /^\/api\/(?:admin\/channels|sessions)\/([^/]+)\/end$/.exec(path))) {
      if (decodeURIComponent(m[1]) === sessionState.channelId) {
        sessionState.shared = false;
        sessionChanged();
      }
      return json(204);
    }
    if (method === "GET" && path === "/api/systems") {
      const q = (query.get("q") || "").toLowerCase();
      const all = SYSTEMS.map((s) => ({ id: s.id, name: s.name, security: s.security }))
        .concat([{ id: 30000142, name: "Jita", security: 0.9 }, { id: 30000144, name: "Perimeter", security: 1.0 }]);
      const prefix = all.filter((s) => s.name.toLowerCase().startsWith(q));
      const contains = all.filter((s) => !prefix.includes(s) && s.name.toLowerCase().includes(q));
      return json(200, prefix.concat(contains).slice(0, 10));
    }
    if (method === "POST" && path === "/api/scans") return submitScan(body);
    if (path === "/api/tokens") {
      if (method === "GET") return json(200, { tokens: tokensOf(ME.user_id) });
      if (method === "POST") {
        const name = String(body.name || "").trim();
        if (!name || [...name].length > 64) return json(400, { error: "name must be 1 to 64 characters" });
        const t = { id: "tok-" + ++tokenSeq, user_id: ME.user_id, name, created_at: new Date().toISOString(), last_used_at: null };
        tokensByUser.set(ME.user_id, [t].concat(tokensOf(ME.user_id)));
        return json(201, { token: "ets_preview_" + Math.random().toString(36).slice(2, 14) + Math.random().toString(36).slice(2, 14), id: t.id, name: t.name });
      }
    }
    if (method === "DELETE" && (m = /^\/api\/(?:admin\/)?tokens\/([^/]+)$/.exec(path))) {
      const id = decodeURIComponent(m[1]);
      for (const [u, list] of tokensByUser) tokensByUser.set(u, list.filter((t) => t.id !== id));
      return json(204);
    }
    if (method === "GET" && path === "/api/admin/health") return json(200, health());
    if (method === "GET" && path === "/api/admin/channels") return json(200, { channels: adminChannels() });
    if (path === "/api/admin/users") {
      if (method === "GET") return json(200, { users: adminUsers });
      if (method === "POST") {
        if (!/^\d{17,20}$/.test(String(body.user_id || ""))) return json(400, { error: "user_id must be a Discord user ID (17 to 20 digits)" });
        if (adminUsers.some((u) => u.user_id === body.user_id)) return json(409, { error: "user already exists" });
        const u = { user_id: body.user_id, username: "", avatar_url: "", can_lookup: Boolean(body.can_lookup), can_manage_users: Boolean(body.can_manage_users), is_super_admin: false };
        adminUsers.push(u);
        return json(201, u);
      }
    }
    if ((m = /^\/api\/admin\/users\/([^/]+)(\/tokens)?$/.exec(path))) {
      const id = decodeURIComponent(m[1]);
      const i = adminUsers.findIndex((u) => u.user_id === id);
      if (m[2]) return method === "GET" ? json(200, { tokens: tokensOf(id) }) : json(405, { error: "method not allowed" });
      if (i < 0) return json(404, { error: "user not found" });
      if (adminUsers[i].is_super_admin && method !== "GET") return json(409, { error: "super-admins are managed in the server configuration and cannot be changed here" });
      if (method === "PATCH") {
        for (const k of ["can_lookup", "can_manage_users"]) if (typeof body[k] === "boolean") adminUsers[i][k] = body[k];
        return json(200, adminUsers[i]);
      }
      if (method === "DELETE") {
        adminUsers.splice(i, 1);
        return json(204);
      }
    }
    return json(404, { error: "not handled by the preview fixtures: " + method + " " + path });
  }

  function submitScan(body) {
    const text = String(body.text || "");
    if (!text.trim()) return json(400, { error: "paste at least one name" });
    const want = String(body.system || "").trim().toLowerCase();
    const sys = SYSTEMS.find((s) => s.name.toLowerCase() === want);
    if (want && !sys) return json(422, { error: "unknown system \"" + body.system + "\"" });
    const target = sys || SYSTEMS[0];
    const lines = text.split(/\r?\n/).filter((l) => l.trim()).length;
    simulateScan(target, Math.max(0, lines - target.rows.length), 700, 400);
    return json(200, { session: sessionState.shared ? sessionState.channelId : sessionState.personalId });
  }

  window.fetch = function (input, init) {
    const req = typeof input === "string" || input instanceof URL ? null : input;
    const url = new URL(req ? req.url : String(input), location.href);
    if (url.origin !== location.origin || !url.pathname.startsWith("/api/")) return realFetch(input, init);
    const method = ((init && init.method) || (req && req.method) || "GET").toUpperCase();
    const res = route(method, url.pathname, url.searchParams, readBody(init));
    return new Promise((resolve) => setTimeout(() => resolve(res), LATENCY_MS));
  };

  // ---------- fake EventSource ----------

  const sources = new Set();

  function emit(es, type, data) {
    if (es.readyState !== FakeEventSource.OPEN) return;
    es.dispatchEvent(new MessageEvent(type, { data: data === undefined ? "" : JSON.stringify(data) }));
  }

  function emitAll(type, data) {
    for (const es of sources) emit(es, type, data);
  }

  /** The initial burst the server sends on connect: every live card, oldest first. */
  function initialCards(es) {
    if (EMPTY) return;
    const evs = SYSTEMS.map((s) => {
      // Korrin Thale starts at CAUTION; a later scan raises him to HIGH.
      if (s.name !== "Tama") return cardEvent(s);
      const rows = s.rows.map((r) => (r.name === "Korrin Thale" ? Object.assign({}, r, { level: "caution", tags: [], last: "3d" }) : r));
      return cardEvent(s, { rows, createdAt: ago("4m") });
    }).sort((a, b) => Date.parse(a.scan.created_at) - Date.parse(b.scan.created_at));
    for (const ev of evs) emit(es, "card", ev);
    setTimeout(() => emit(es, "card", cardEvent(SYSTEMS[0], { raised: true })), 1500);
    if (params.get("scanning") === "1") setTimeout(() => simulateScan(SYSTEMS[0], 1200, 1500, 300), 2000);
    if (params.get("scanning") === "new") setTimeout(() => simulateScan(JITA, 3060, 1500, 6000), 2000);
  }

  function open(es) {
    es.readyState = FakeEventSource.OPEN;
    es.dispatchEvent(new Event("open"));
    initialCards(es);
  }

  /** Like the server: tell the page, then close the stream so it reconnects to the new session. */
  function sessionChanged() {
    setTimeout(() => {
      for (const es of sources) {
        emit(es, "session_changed", {});
        es.readyState = FakeEventSource.CONNECTING;
        es.dispatchEvent(new Event("error"));
        setTimeout(() => sources.has(es) && open(es), 300);
      }
    }, 20);
  }

  class FakeEventSource extends EventTarget {
    constructor(url) {
      super();
      this.url = String(url);
      this.withCredentials = false;
      this.readyState = FakeEventSource.CONNECTING;
      this.onopen = null;
      this.onmessage = null;
      this.onerror = null;
      for (const type of ["open", "message", "error"]) {
        this.addEventListener(type, (e) => {
          const fn = this["on" + type];
          if (typeof fn === "function") fn.call(this, e);
        });
      }
      sources.add(this);
      setTimeout(() => sources.has(this) && open(this), 60);
    }

    close() {
      this.readyState = FakeEventSource.CLOSED;
      sources.delete(this);
    }
  }
  FakeEventSource.CONNECTING = 0;
  FakeEventSource.OPEN = 1;
  FakeEventSource.CLOSED = 2;

  window.EventSource = FakeEventSource;
  window.__previewFixtures = { SYSTEMS, cardEvent, currentSession, emitAll };
})();
