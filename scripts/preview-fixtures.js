// Dev-only fixtures for scripts/preview.cjs. Loaded before the page's own
// scripts, it replaces window.fetch and window.EventSource with fakes that
// answer every API the pages call with data in the server's real JSON shapes
// (see internal/web handlers and sse.go streamEventJSON), so the pages can be
// viewed and screenshotted without Discord login or a database.
//
// Query switches: ?members=14 (a 14-member channel), ?personal=1 (personal
// session, no channel), ?member=1 (in Halvard's channel, not the owner: no
// member names), ?empty=1 (no cards, tokens, channels or gaps),
// ?noread=1 (a user who may not share kill activity),
// ?collapsed=1 / ?collapsed=0 (start with the live-systems column collapsed or
// expanded; stored in localStorage like the page's own toggle), ?scanning=1
// (two seconds in, a 1,248-name scan of Tama starts: card_start, names
// progress, row batches, card_done), ?scanning=new (the same for Jita, which
// has no card yet), ?breakdown=anti /
// ?breakdown=hunter (opens the kill breakdown of Sera Valkyr, an anti-ganker
// in Uedama, or of Korrin Thale, a hunter in Tama; ?breakdown=ganker: Murl
// Gantry, who lost ships to CONCORD), ?kill=1 (three seconds in, a capsuleer
// nobody scanned kills someone in Tama). Submitting the paste box plays such
// a scan too.
// Never served by the Go binary.
(function () {
  "use strict";

  const params = new URLSearchParams(location.search);
  const EMPTY = params.get("empty") === "1";
  const PAUSED = params.get("paused") === "1"; // tokens that read kills, whose owner no longer may
  const NOREAD = PAUSED || params.get("noread") === "1";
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
    // Where they kill: gankers in highsec, hunters mostly lowsec with some
    // J-space, everyone else nullsec (the server's rule: 3+ kills and a
    // quarter of them).
    const spaceKills = {};
    if (ganks) spaceKills.highsec = ganks;
    const rest = kills - ganks;
    if (hunter) {
      spaceKills.lowsec = Math.ceil(rest * 0.7);
      if (rest - spaceKills.lowsec > 0) spaceKills.wormhole = rest - spaceKills.lowsec;
    } else if (rest > 0) spaceKills.nullsec = rest;
    const areas = Object.keys(spaceKills)
      .filter((k) => spaceKills[k] >= 3 && spaceKills[k] >= kills / 4)
      .sort((a, b) => spaceKills[b] - spaceKills[a]);
    const charId = fakeId("character", t.name);
    const corpId = t.corp ? fakeId("corporation", t.corp) : 0;
    const allyId = t.ally ? fakeId("alliance", t.ally) : 0;
    return {
      character_id: charId, name: t.name, resolved: true, kills, ganks, hunting_kills: huntingKills, gank_hull_kills: ganker ? ganks : 0,
      last_kill: t.last ? ago(t.last) : null, hunter, ganker, score: scoreOf(t.level, kills, ganks), level: t.level,
      reasons: reasons.slice(0, 3),
      space_kills: spaceKills, areas,
      corp_name: t.corp || "", alliance_name: t.ally || "",
      zkill_url: zkill("character", charId),
      corp_zkill_url: corpId ? zkill("corporation", corpId) : "",
      alliance_zkill_url: allyId ? zkill("alliance", allyId) : "",
      corporation_id: corpId, alliance_id: allyId,
      standing: t.standing,
      concord_losses: t.concord ? t.concord[0] : undefined, concord_no_kill: t.concord ? t.concord[1] : undefined,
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
      // Compared with the previous scan of Tama (card intel): two arrivals, three left.
      diff: { compared: true, arrived: ["Vexa Morrow", "Tobben Hask"],
        left: [{ name: "Merrit Sol", character_id: 93000001 }, { name: "Quill Ashby", character_id: 93000002 }, { name: "Odo Frane", character_id: 0 }] },
      rows: [
        threat("Korrin Thale", "Iron Wake Reavers", "Cold Meridian", 17, 0, "38m", "high", ["hunter"]),
        threat("Vexa Morrow", "Black Lantern Syndicate", "Umbral Compact", 41, 0, "2h", "high", ["hunter"]),
        threat("Ashen Kirov", "Black Lantern Syndicate", "Umbral Compact", 28, 1, "19h", "high", ["hunter"]),
        threat("Ilse Varan", "Ninth Ledger", "Cold Meridian", 7, 0, "3d", "caution"),
        Object.assign(threat("Sorrel Quade", "Ninth Ledger", "", 0, 0, null, "high"),
          { standing: { standing: "watch", level: "high", note: "known Tama gank alt", scope: "server", kind: "character" } }),
        Object.assign(threat("Lia Brenn", "Harlequin Holdings", "", 12, 0, "4h", "low"),
          { standing: { standing: "blue", note: "corp mate", scope: "server", kind: "corporation" } }),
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
      rows: [Object.assign(threat("Murl Gantry", "Saltgrave Collective", "", 6, 5, "1d", "caution", ["ganker"]), { concord: [9, 4] }),
        threat("Sera Valkyr", "Highway Patrol Watch", "Safe Lanes Accord", 19, 0, "3h", "low")].concat(lows(22)) },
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
    if (sys.diff) Object.assign(card, sys.diff);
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

  /** Rows per card_rows batch (scan.BatchSize). */
  const BATCH = 100;

  /**
   * Plays a new scan of sys with `extra` more capsuleers than its sample rows:
   * card_start (the card opens; a shown system keeps its rows), names
   * progress per 250-name ESI chunk every step ms until firstAt, then one
   * card_rows per 100 names every step ms, then card_done.
   */
  function simulateScan(sys, extra, step, firstAt) {
    const createdAt = new Date().toISOString();
    const rows = sys.rows.concat(lows(extra));
    const final = cardEvent(sys, { rows, createdAt });
    const c = final.card;
    for (const r of c.rows) r.key = String(r.name).toLowerCase();
    const total = c.rows.length;
    const at = (ms, type, data) => setTimeout(() => emitAll(type, data), ms);
    const header = { system_id: sys.id, system_name: sys.name, security: sys.security, space: sys.space, compared: false, arrived: [], left: [], total, scanning: true };
    at(0, "card_start", { system_id: sys.id, card: header, scan: final.scan });
    at(0, "scan_progress", { system_id: sys.id, stage: "names", done: 0, total });
    let t = 0;
    for (let done = 0; t + step < firstAt;) {
      done = Math.min(total, done + 250);
      t += step;
      at(t, "scan_progress", { system_id: sys.id, stage: "names", done, total });
    }
    t = firstAt;
    for (let scored = 0; scored < total; t += step) {
      const batch = c.rows.slice(scored, scored + BATCH);
      scored += batch.length;
      const verdict = verdictFor(c.rows.slice(0, scored), sys.space, sys.coverage);
      at(t, "card_rows", { system_id: sys.id, rows: batch, verdict, groups: [], scored, total, raised: false });
    }
    at(t, "card_done", { system_id: sys.id, verdict: c.result.verdict, groups: c.result.groups, unresolved: c.unresolved, watch: c.watch, hash: c.hash, raised: false });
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
  function token(userId, name, created, used, scan = true, read = false) {
    return { id: "tok-" + ++tokenSeq, user_id: userId, name, created_at: ago(created), last_used_at: used ? ago(used) : null, can_scan: scan, can_read_kills: read };
  }
  if (!EMPTY) {
    tokensByUser.set(ME.user_id, [token(ME.user_id, "Desktop - main rig", "21d", "3m"), token(ME.user_id, "Laptop", "60d", "9d"), token(ME.user_id, "Old install", "120d", null)]
      .concat(PAUSED ? [token(ME.user_id, "Chain mapper", "30d", "2d", false, true), token(ME.user_id, "Both", "31d", "2m", true, true)] : []));
    tokensByUser.set(USERS[1].user_id, [token(USERS[1].user_id, "Halvard desktop", "14d", "40s"), token(USERS[1].user_id, "Chain mapper", "6d", "1m", false, true)]);
    tokensByUser.set(USERS[3].user_id, [token(USERS[3].user_id, "teshi-pc", "33d", "2d"), token(USERS[3].user_id, "teshi-laptop", "5d", null), token(USERS[3].user_id, "wh-tool", "8d", "3d", true, true)]);
  }
  const tokensOf = (id) => tokensByUser.get(id) || [];

  // People who signed in without access (the admin page's "Waiting for access").
  let accessRequests = [
    { user_id: "eve:2117654321", username: "Vexa Morrow", avatar_url: "", provider: "eve", attempts: 3, first_seen_at: new Date(Date.now() - 86400000).toISOString(), last_seen_at: new Date(Date.now() - 7200000).toISOString() },
    { user_id: "412345678901234567", username: "korrin", avatar_url: "", provider: "discord", attempts: 1, first_seen_at: new Date(Date.now() - 300000).toISOString(), last_seen_at: new Date(Date.now() - 300000).toISOString() },
  ];
  const adminUsers = [
    { user_id: ME.user_id, username: ME.username, avatar_url: "", can_lookup: true, can_manage_users: true, can_read_api: true, is_super_admin: true, last_active_at: ago("12s") },
    { user_id: USERS[1].user_id, username: "Halvard", avatar_url: "", can_lookup: true, can_manage_users: true, can_read_api: true, is_super_admin: false, last_active_at: ago("40s") },
    { user_id: USERS[2].user_id, username: "mira.k", avatar_url: "", can_lookup: true, can_manage_users: false, can_read_api: false, is_super_admin: false, last_active_at: ago("5m") },
    { user_id: USERS[3].user_id, username: "Teshi", avatar_url: "", can_lookup: true, can_manage_users: false, can_read_api: false, is_super_admin: false, last_active_at: ago("2h") },
    { user_id: USERS[4].user_id, username: "Brannoch", avatar_url: "", can_lookup: false, can_manage_users: false, can_read_api: false, is_super_admin: false, last_active_at: ago("40d") },
    // Added by an admin but never signed in: no username, no last_active_at.
    { user_id: "301234567890123456", username: "", avatar_url: "", can_lookup: true, can_manage_users: false, can_read_api: false, is_super_admin: false },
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
      backfill: { done: 340, total: 365, partial: 6, unavailable: 1, failed: 2, rechecking: 28 },
      gaps: EMPTY ? [] : [{ from: ago("9d"), to: ago("8d") }, { from: ago("3d"), to: ago("2d") }],
      labels: { ganked_match: 0.94, padding_match: 0.88, ganked_sample: 412, padding_sample: 1290, sample: 1702 },
      labels_computing: false,
      enrichment: { queued: 37 },
      feed_names: { lookups: 1284, saved: 18452, invalid: 3, bad_ids: 2, skipped: 4, failures: 1, last_error: "", last_lookup: new Date(Date.now() - 4000).toISOString() },
      cache: { characters: 1284511, corporations: 48210, alliances: 3172, unclassified: 41 },
      database: { killmails_estimate: 98765432, last_24h: 41234, oldest: ago("365d"), size_bytes: 52613349376 },
      esi: { ok: 15234, client_errors: 3, server_errors: 2, no_response: 0, budget_remain: 97, budget_resets: new Date(Date.now() + 45000).toISOString(), paused: false },
      affiliations: {
        total: 48213, stale: 11840, oldest: ago("3d"), stale_after_seconds: 21600, min_age_seconds: 3600, batch: 1000,
        min_wait_seconds: 300, max_wait_seconds: 1200, next_wave: new Date(Date.now() + 7 * 60 * 1000).toISOString(),
        last_wave: ago("6m"), last_checked: 1000, last_error: "", failures: 0, checked: 36000,
      },
    };
  }

  // ---------- kill breakdowns (GET /api/capsuleers/{id}/breakdown) ----------

  // Category labels and texts as internal/threat/breakdown.go words them.
  const CATEGORY = {
    filtered: ["Left out by your settings", "Not counted by your settings (window, space, structures, deployables or shuttles and rookie ships)"],
    gank: ["Ganks", "Gank: CONCORD responded"],
    gank_hull: ["Highsec kills in gank ships", "Highsec kill in a Catalyst, Talos, Tornado or other attack battlecruiser"],
    fleet: ["Fleet fights", "Fleet fight (50+ capsuleers): barely counts"],
    hunting_pve: ["Hunting PvE ships", "Hunting: killed a miner, hauler or other PvE ship solo or in a small gang"],
    hunting_hull: ["Hunting in hunter hulls", "Hunting: flew a covert ops, bomber, recon, T3 cruiser or dictor"],
    pod: ["Pods on their own", "Killed a pod on its own: finishes the player"],
    pod_followup: ["Pods after their ships", "Pod of a ship they had just killed: part of that kill"],
    anti_gank: ["Shooting gankers", "Shot a ganker: victim flew a gank ship in highsec (criminal, legal to shoot)"],
    legal_highsec: ["Legal highsec kills", "Legal highsec kill: the victim was shootable (war target, suspect, criminal, duel or kill right)"],
    pvp: ["PvP", "PvP against a combat ship: not hunting"],
  };
  const COUNTS = { gank: true, gank_hull: true, hunting_pve: true, hunting_hull: true, pod: true };
  const KB_SYSTEMS = {
    Jita: [30000142, 0.946, "highsec"], Perimeter: [30000144, 0.906, "highsec"], Uedama: [30002768, 0.5, "highsec"],
    Tama: [30002813, 0.3, "lowsec"], Nourvukaiken: [30002812, 0.3, "lowsec"], Kedama: [30002811, 0.3, "lowsec"],
  };
  let kbSeq = 128800000;

  // The checks internal/threat/steps.go asks, in order, with sample evidence: [category, check, no, yes].
  const KB_RULES = [
    ["gank", "Did CONCORD respond (a gank)?", 'No: zKillboard\'s labels for it (loc:highsec, #:2+, pvp) have no "ganked". zKillboard adds that label when one of the attackers loses their ship to CONCORD right after the kill, so CONCORD did not respond', 'Yes: zKillboard labelled it "ganked": one of its attackers lost their ship to CONCORD right after, so the attack was illegal'],
    ["anti_gank", "Shot a ganker in highsec?", "No: the victim's ship is not a gank ship (Catalyst, Talos, Tornado, Thrasher or attack battlecruiser)", "Yes: the victim flew a Tornado in highsec. A ganker turns criminal the moment they shoot, so anyone may shoot them"],
    ["gank_hull", "Highsec kill flown in a gank ship?", "No: their ship is not a Catalyst, Talos, Tornado or attack battlecruiser", "Yes: in highsec, flying a Catalyst, a ship built for ganking"],
    ["fleet", "A fleet fight of 50+ capsuleers?", 'No: a small gang (2-9), from zKillboard\'s "#:5+" label', 'Yes: a fleet of 50+, from zKillboard\'s "#:100+" label'],
    ["hunting_pve", "A PvE ship killed solo or in a small gang?", "No: the victim's ship is not a miner, hauler, freighter, transport or expedition frigate", 'Yes: the victim flew a Mining Barge, and they were solo, from zKillboard\'s "solo" label'],
    ["hunting_hull", "Flew a hunter hull?", "No: their ship is not a covert ops, bomber, recon, strategic cruiser or (heavy) interdictor", "Yes: they flew an Interdictor, a ship built for hunting"],
    ["pod", "A pod killed on its own outside highsec?", "No: the victim was not a pod", "Yes: a pod in lowsec, solo, with no kill of theirs on its ship just before"],
    ["pod_followup", "The pod of a ship they had just killed?", "No: the victim was not a pod", "Yes: they killed this capsuleer's ship at most 5 minutes before, so the pod is part of that kill"],
    ["legal_highsec", "Any other highsec kill: was the victim legal to shoot?", "No: in lowsec, where there is no CONCORD and any kill is legal", "Yes: a highsec kill where CONCORD did not respond, so the victim must have been legal to shoot: a war target, a suspect or criminal, a duel or a kill right. Killmails carry no such flag, so this is inferred from CONCORD staying away"],
    ["pvp", "Otherwise: PvP", "", "Yes: a fight against a combat ship, in no hunter hull: not hunting"],
  ];

  // Sample confidence per category, as internal/threat/confidence.go rates them.
  const KB_CONFIDENCE = {
    filtered: ["high", "Your own settings leave it out"],
    gank: ["high", "zKillboard matched the kill to an attacker's loss to CONCORD: proof the attack was illegal"],
    anti_gank: ["medium", "A gank ship dying in highsec is almost always a ganker, but it could have been lost in a war or a duel"],
    gank_hull: ["medium", "A ship built for ganking, but no CONCORD response was found: it may have been a war, a duel or a suspect, or a gank whose CONCORD kill is missing"],
    fleet: ["high", "The gang size is on the killmail"],
    hunting_pve: ["high", "The victim's ship and the gang size are on the killmail"],
    hunting_hull: ["high", "Their ship is on the killmail, and it is built for hunting"],
    pod: ["high", "A pod, with no kill of theirs on its ship in the 5 minutes before"],
    pod_followup: ["high", "Their kill on this capsuleer's ship is in the 5 minutes before"],
    legal_highsec: ["medium", "Inferred: no CONCORD response was found, and killmails carry no war, suspect or duel flag"],
    pvp: ["high", "None of the threat signs apply: no PvE victim hunted, no hunter hull, no highsec"],
  };

  /** A kill's sample trail up to its category. */
  function trailOf(category) {
    if (category === "filtered") return [{ check: "Left out by your settings?", matched: true, detail: "Yes: shuttle and rookie ship kills are off" }];
    const out = [{ check: "Left out by your settings?", matched: false, detail: "No: inside your window, and no space, structure, deployable or shuttle filter leaves it out" }];
    for (const [cat, check, no, yes] of KB_RULES) {
      const hit = cat === category;
      out.push({ check, matched: hit, detail: hit ? yes : no });
      if (hit) break;
    }
    return out;
  }

  /** One breakdown kill: [age, system, victim ship, victim group, their ship, attackers, category, explanation?, note?]. */
  function bkill(age, sys, victim, group, theirs, attackers, category, explanation, note) {
    const s = KB_SYSTEMS[sys];
    const id = kbSeq++;
    return {
      killmail_id: id, time: ago(age), system_id: s[0], system_name: sys, security: s[1], space: s[2],
      victim_ship_type: 0, victim_ship_name: victim, victim_group_name: group, attacker_ship_name: theirs, attackers,
      category, counts: Boolean(COUNTS[category]), explanation: explanation || CATEGORY[category][1], note: note || "",
      steps: trailOf(category), confidence: { level: KB_CONFIDENCE[category][0], why: KB_CONFIDENCE[category][1] }, zkill_url: zkill("kill", id),
    };
  }

  /** The summary the server builds: counting categories first, then the biggest. */
  function breakdownOf(r, kills, level) {
    const order = Object.keys(CATEGORY);
    const by = {};
    for (const k of kills) by[k.category] = (by[k.category] || 0) + 1;
    const cats = Object.keys(by).map((c) => ({ category: c, label: CATEGORY[c][0], count: by[c], counts: Boolean(COUNTS[c]), explanation: CATEGORY[c][1] }))
      .sort((a, b) => (a.counts !== b.counts ? (a.counts ? -1 : 1) : b.count - a.count || order.indexOf(a.category) - order.indexOf(b.category)));
    kills.sort((a, b) => Date.parse(b.time) - Date.parse(a.time));
    return {
      capsuleer: { character_id: r.character_id, name: r.name, corp_name: r.corp_name, alliance_name: r.alliance_name, zkill_url: r.zkill_url, corp_zkill_url: r.corp_zkill_url, alliance_zkill_url: r.alliance_zkill_url },
      system_id: 0,
      summary: { kills: kills.length, counted: kills.filter((k) => k.counts).length, level: level || r.level, hunter: r.hunter, ganker: r.ganker, window_days: 90, by_category: cats },
      kills,
      hulls: hullsOf(kills),
      hours: hoursOf(kills),
      concord: concordOf(r),
      losses: level === "high"
        ? [{ killmail_id: 9100001, time: ago("3d"), system_id: 30002813, system_name: "Tama", security: 0.3, space: "lowsec", ship_type_id: 22456, ship_name: "Sabre", attackers: 7, value: 74300000, zkill_url: "https://zkillboard.com/kill/9100001/" },
          { killmail_id: 9100002, time: ago("3d"), system_id: 30002813, system_name: "Tama", security: 0.3, space: "lowsec", ship_type_id: 670, ship_name: "Capsule", attackers: 7, value: 1200000, zkill_url: "https://zkillboard.com/kill/9100002/" }]
        : [],
    };
  }

  /** Ships lost to CONCORD: the failed attempts newest, as scan.breakdownConcord lists them. */
  function concordOf(r) {
    const n = r.concord_losses || 0;
    const noKill = r.concord_no_kill || 0;
    const list = [];
    for (let i = 0; i < n; i++) {
      const id = 9200001 + i;
      list.push({
        killmail_id: id, time: ago(5 + i * 31 + "h"), system_id: 30002768, system_name: "Uedama", security: 0.5, space: "highsec",
        ship_type_id: 16240, ship_name: "Catalyst", attackers: 3, value: i % 3 ? 9400000 : 0, zkill_url: zkill("kill", id),
        kill_ship_name: i % 2 === 0 || i >= noKill * 2 ? "Retriever" : "", kill_url: i % 2 === 0 || i >= noKill * 2 ? zkill("kill", id - 100) : "",
      });
    }
    return { losses: n, no_kill: noKill, list };
  }

  /** Top attacking hulls of the sample kills, as scan.topHulls counts them. */
  function hullsOf(kills) {
    const n = {};
    for (const k of kills) n[k.attacker_ship_name] = (n[k.attacker_ship_name] || 0) + 1;
    const tags = { Sabre: "hunter", Catalyst: "gank" };
    return Object.keys(n).map((name, i) => ({ ship_type_id: i + 1, name, count: n[name], tag: tags[name] || "" }))
      .sort((a, b) => b.count - a.count || (a.name < b.name ? -1 : 1)).slice(0, 5);
  }

  /** Kills by UTC hour. */
  function hoursOf(kills) {
    const h = new Array(24).fill(0);
    for (const k of kills) h[new Date(k.time).getUTCHours()]++;
    return h;
  }

  /** An anti-ganker in Jita: Tornadoes and Thrashers shot with their pods, and one rookie ship. */
  function antiGankerKills() {
    const out = [];
    const ships = [["Tornado", "Attack Battlecruiser"], ["Thrasher", "Destroyer"], ["Tornado", "Attack Battlecruiser"], ["Thrasher", "Destroyer"], ["Tornado", "Attack Battlecruiser"],
      ["Catalyst", "Destroyer"], ["Tornado", "Attack Battlecruiser"], ["Thrasher", "Destroyer"], ["Tornado", "Attack Battlecruiser"]];
    ships.forEach(([ship, group], i) => {
      const hours = 3 + i * 19;
      out.push(bkill(hours + "h", i % 4 ? "Jita" : "Perimeter", ship, group, i % 3 ? "Vexor Navy Issue" : "Brutix Navy Issue", 4 + (i % 5), "anti_gank"));
      out.push(bkill(hours - 1 + "h", i % 4 ? "Jita" : "Perimeter", "Capsule", "Capsule", i % 3 ? "Vexor Navy Issue" : "Brutix Navy Issue", 2 + (i % 3), "anti_gank"));
    });
    out.push(bkill("12d", "Jita", "Ibis", "Corvette", "Vexor Navy Issue", 1, "legal_highsec"));
    return out;
  }

  /** A lowsec hunter around Tama. */
  function hunterKills() {
    const near = (age) => "in this system, " + age + " ago: counts as a nearby kill";
    return [
      bkill("38m", "Tama", "Procurer", "Mining Barge", "Sabre", 2, "hunting_pve", "Hunting: killed a Mining Barge in a small gang", near("38m")),
      bkill("37m", "Tama", "Capsule", "Capsule", "Sabre", 2, "pod_followup"),
      bkill("5h", "Nourvukaiken", "Retriever", "Mining Barge", "Sabre", 1, "hunting_pve", "Hunting: killed a Mining Barge solo"),
      bkill("19h", "Tama", "Capsule", "Capsule", "Sabre", 1, "pod"),
      bkill("2d", "Kedama", "Hulk", "Exhumer", "Sabre", 3, "hunting_pve", "Hunting: killed an Exhumer in a small gang"),
      bkill("2d", "Kedama", "Capsule", "Capsule", "Sabre", 3, "pod_followup"),
      bkill("3d", "Tama", "Buzzard", "Covert Ops", "Sabre", 1, "hunting_hull", "Hunting: flew an Interdictor"),
      bkill("4d", "Tama", "Capsule", "Capsule", "Sabre", 1, "pod"),
      bkill("6d", "Nourvukaiken", "Iteron Mark V", "Hauler", "Sabre", 2, "hunting_pve", "Hunting: killed a Hauler in a small gang"),
      bkill("9d", "Tama", "Rifter", "Frigate", "Svipul", 1, "pvp"),
      bkill("11d", "Tama", "Capsule", "Capsule", "Svipul", 1, "pod_followup"),
      bkill("14d", "Kedama", "Vexor", "Cruiser", "Hurricane", 6, "pvp"),
      bkill("20d", "Tama", "Drake", "Combat Battlecruiser", "Hurricane", 84, "fleet"),
      bkill("27d", "Nourvukaiken", "Caracal", "Cruiser", "Svipul", 2, "pvp"),
      bkill("33d", "Tama", "Capsule", "Capsule", "Sabre", 1, "pod"),
      bkill("45d", "Tama", "Venture", "Frigate", "Sabre", 1, "pvp"),
      bkill("61d", "Kedama", "Merlin", "Frigate", "Sabre", 1, "pvp"),
    ];
  }

  /** Every capsuleer row in the samples, by character ID. */
  function rowByCharacter(id) {
    for (const s of SYSTEMS) {
      for (const t of s.rows) {
        if (!t.unresolved && fakeId("character", t.name) === id) return row(t);
      }
    }
    return null;
  }

  function breakdownFor(id) {
    const r = rowByCharacter(id);
    if (!r) return null;
    if (r.name === "Sera Valkyr") return breakdownOf(r, antiGankerKills());
    if (r.name === "Korrin Thale") return breakdownOf(r, hunterKills(), "high");
    const kills = [];
    for (let i = 0; i < r.kills; i++) kills.push(bkill(3 + i * 4 + "d", "Tama", "Rifter", "Frigate", "Svipul", 1 + (i % 3), "pvp"));
    return breakdownOf(r, kills);
  }

  /** ?breakdown=anti or ?breakdown=hunter: open that capsuleer's breakdown once the cards are in. */
  function openBreakdownOnLoad() {
    const which = params.get("breakdown");
    if (!which) return;
    const [sysId, name] = which === "hunter" ? [30002813, "Korrin Thale"] : which === "ganker" ? [30002768, "Murl Gantry"] : [30002768, "Sera Valkyr"];
    setTimeout(() => {
      const tile = document.querySelector('.tile[data-system="' + sysId + '"]');
      if (tile) tile.click();
      const badge = document.querySelector('[data-breakdown="' + fakeId("character", name) + '"]');
      if (badge) badge.click();
      // Headless screenshots capture the top of the page; the dialog is fixed.
      window.scrollTo(0, 0);
    }, 1800);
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
      return json(200, { user: { id: ME.user_id, username: ME.username, avatar_url: ME.avatar_url, provider: params.get("eve") === "1" ? "eve" : "discord" }, permissions: { can_lookup: true, can_manage_users: true, can_read_api: !NOREAD, is_super_admin: !NOREAD } });
    }
    if (path === "/api/me/settings") {
      if (method === "PUT") settings = Object.assign({}, settings, body);
      return json(200, settings);
    }
    if (method === "GET" && path === "/api/kills/today") {
      const only = query.get("systems");
      return json(200, killsToday(only ? new Set(only.split(",").map(Number)) : null));
    }
    if (method === "GET" && path === "/api/standings") return json(200, {
      server: [{ kind: "alliance", id: 99000007, name: "Pandemic Legion", standing: "watch", level: "high", note: "Hunts Uedama", created_at: new Date().toISOString() }],
      personal: [{ kind: "character", id: 91234567, name: "Kael Drift", standing: "watch", level: "caution", note: "", created_at: new Date().toISOString() }],
      can_edit_server: true,
    });
    if (method === "GET" && path === "/api/me/endpoint") return json(200, Object.assign({ url: location.origin + "/api/v1/scans" }, NOREAD ? {} : { activity_url: location.origin + "/api/v1/systems/activity" }));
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
    if (method === "DELETE" && (m = /^\/api\/sessions\/current\/systems\/(\d+)$/.exec(path))) {
      if (!currentSession().is_owner) return json(403, { error: "only the board's owner can remove a system" });
      const id = Number(m[1]);
      setTimeout(() => emitAll("card_expired", { system_id: id }), 50);
      return json(204);
    }
    // A small fake map: the kill feed's systems in a ring with a spur of
    // filler systems off each, enough to look at heat, popups and war mode.
    if (method === "GET" && path === "/api/map/systems") return json(200, previewMap());
    if (method === "GET" && path === "/api/map/heat") {
      const systems = KF_SYSTEMS.map((s, i) => ({ system_id: s[0], kills: 1 + (i * 5) % 9, ganks: i % 3 }));
      return json(200, { window: query.get("window"), since: ago("1h"), systems, recent_since: new Date().toISOString(), recent: [] });
    }
    if (method === "GET" && (m = /^\/api\/map\/systems\/(\d+)\/kills$/.exec(path))) {
      return json(200, { kills: killsToday(new Set([Number(m[1])])).kills.slice(0, 25) });
    }
    // War mode: each fixture system is linked to the next two in KF_SYSTEMS.
    if (method === "GET" && path === "/api/systems/near") {
      const i = KF_SYSTEMS.findIndex((s) => s[0] === Number(query.get("id")));
      if (i < 0) return json(404, { error: "unknown system" });
      const jumps = Number(query.get("jumps") || 1);
      const systems = KF_SYSTEMS.map((s, j) => ({ id: s[0], name: s[1], security: s[2], jumps: Math.ceil(((j - i + KF_SYSTEMS.length) % KF_SYSTEMS.length) / 2) }))
        .filter((s) => s.jumps <= jumps).sort((a, b) => a.jumps - b.jumps || a.name.localeCompare(b.name));
      return json(200, { systems, truncated: false });
    }
    if (method === "GET" && path === "/api/systems") {
      const q = (query.get("q") || "").toLowerCase();
      const all = SYSTEMS.map((s) => ({ id: s.id, name: s.name, security: s.security })).concat([{ id: 30000144, name: "Perimeter", security: 1.0 }]);
      for (const [id, name, security] of KF_SYSTEMS) if (!all.some((s) => s.name === name)) all.push({ id, name, security });
      const prefix = all.filter((s) => s.name.toLowerCase().startsWith(q));
      const contains = all.filter((s) => !prefix.includes(s) && s.name.toLowerCase().includes(q));
      return json(200, prefix.concat(contains).slice(0, 10));
    }
    if (method === "POST" && path === "/api/scans") return submitScan(body);
    if (method === "GET" && (m = /^\/api\/capsuleers\/(\d+)\/breakdown$/.exec(path))) {
      const b = breakdownFor(Number(m[1]));
      if (!b) return json(404, { error: "capsuleer not known to this server" });
      b.system_id = Number(query.get("system")) || 0;
      return json(200, b);
    }
    if (path === "/api/tokens") {
      if (method === "GET") return json(200, { tokens: tokensOf(ME.user_id) });
      if (method === "POST") {
        const name = String(body.name || "").trim();
        if (!name || [...name].length > 64) return json(400, { error: "name must be 1 to 64 characters" });
        const scan = body.can_scan !== false;
        const read = body.can_read_kills === true;
        if (!scan && !read) return json(422, { error: "a token must be able to do something" });
        if (read && NOREAD) return json(403, { error: "you do not have permission to create this kind of token" });
        const t = { id: "tok-" + ++tokenSeq, user_id: ME.user_id, name, created_at: new Date().toISOString(), last_used_at: null, can_scan: scan, can_read_kills: read };
        tokensByUser.set(ME.user_id, [t].concat(tokensOf(ME.user_id)));
        return json(201, { token: (scan ? "ets_" : "etsr_") + "preview_" + Math.random().toString(36).slice(2, 14) + Math.random().toString(36).slice(2, 14), id: t.id, name: t.name });
      }
    }
    if (method === "DELETE" && (m = /^\/api\/(?:admin\/)?tokens\/([^/]+)$/.exec(path))) {
      const id = decodeURIComponent(m[1]);
      for (const [u, list] of tokensByUser) tokensByUser.set(u, list.filter((t) => t.id !== id));
      return json(204);
    }
    if (method === "GET" && path === "/api/admin/health") return json(200, health());
    if (method === "GET" && path === "/api/admin/channels") return json(200, { channels: adminChannels() });
    if (method === "GET" && path === "/api/admin/access-requests") return json(200, { requests: EMPTY ? [] : accessRequests });
    if (method === "DELETE" && (m = /^\/api\/admin\/access-requests\/([^/]+)$/.exec(path))) {
      const id = decodeURIComponent(m[1]);
      accessRequests = accessRequests.filter((r) => r.user_id !== id);
      return json(204);
    }
    if (path === "/api/admin/users") {
      if (method === "GET") return json(200, { users: adminUsers });
      if (method === "POST") {
        if (!/^(?:\d{17,20}|(?:eve:)?[1-9]\d{7,9})$/.test(String(body.user_id || ""))) return json(400, { error: "user_id must be a Discord user ID (17 to 20 digits) or an EVE character ID" });
        if (adminUsers.some((u) => u.user_id === body.user_id)) return json(409, { error: "user already exists" });
        const u = { user_id: body.user_id, username: "", avatar_url: "", can_lookup: Boolean(body.can_lookup), can_manage_users: Boolean(body.can_manage_users), can_read_api: false, is_super_admin: false };
        const req = accessRequests.find((r) => r.user_id === u.user_id || r.user_id === "eve:" + u.user_id);
        if (req) Object.assign(u, { user_id: req.user_id, username: req.username, avatar_url: req.avatar_url });
        accessRequests = accessRequests.filter((r) => r.user_id !== u.user_id);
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
        for (const k of ["can_lookup", "can_manage_users", "can_read_api"]) if (typeof body[k] === "boolean") adminUsers[i][k] = body[k];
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
    simulateScan(target, Math.max(0, lines - target.rows.length), 400, 800);
    return json(200, { session: sessionState.shared ? sessionState.channelId : sessionState.personalId });
  }

  // ---------- kill feed (GET /api/kills/today, kills on /api/map/stream) ----------

  const KF_SHIPS = [
    [587, "Rifter", "Frigate", 9e6], [17480, "Procurer", "Mining Barge", 38e6], [670, "Capsule", "Capsule", 15e3],
    [16240, "Catalyst", "Destroyer", 6e6], [17738, "Machariel", "Battleship", 1.1e9], [29984, "Tengu", "Strategic Cruiser", 612e6],
    [20185, "Charon", "Freighter", 4.8e9], [11176, "Crow", "Interceptor", 55e6], [12005, "Ishtar", "Heavy Assault Cruiser", 310e6],
    [17478, "Retriever", "Mining Barge", 42e6], [23919, "Aeon", "Supercarrier", 31e9],
  ];
  const KF_SYSTEMS = [
    [30000142, "Jita", 0.946, "The Forge"], [30002187, "Amarr", 1.0, "Domain"], [30045349, "Uedama", 0.5, "The Forge"], [30002813, "Tama", 0.3, "The Citadel"],
    [30002537, "Amamake", 0.4, "Heimatar"], [30004759, "1DQ1-A", -0.4, "Delve"], [30003504, "Niarja", 0.5, "Domain"], [30002086, "Rancer", 0.4, "Sinq Laison"], [30000848, "M-OEE8", -0.5, "Tribute"],
  ];
  const KF_PEOPLE = [
    ["Mara Vesk", "Deep Core Mining Inc.", ""], ["Thorne Akari", "Karmafleet", "Goonswarm Federation"], [null, "Brave Newbies Inc.", "Brave Collective"],
    ["Lia Okon", "School of Applied Knowledge", ""], [null, "Snuffed Out", "Snuffed Out"], ["Haulin Hank", "Hank Logistics", ""],
    ["Jax Morrow", "Pandemic Horde Inc.", "Pandemic Horde"], ["Sable Quinn", "Sniggerdly", "Pandemic Legion"],
  ];
  function previewMap() {
    const systems = [];
    const gates = [];
    KF_SYSTEMS.forEach((s, i) => {
      const a = (i / KF_SYSTEMS.length) * 2 * Math.PI;
      systems.push({ id: s[0], name: s[1], security: s[2], region_id: 1, x: 500 + 120 * Math.cos(a), y: 300 + 120 * Math.sin(a) });
      for (const step of [1, 2]) gates.push([s[0], KF_SYSTEMS[(i + step) % KF_SYSTEMS.length][0]]);
      for (let j = 0; j < 12; j++) {
        const id = 30100000 + i * 100 + j;
        const r = 160 + j * 26;
        systems.push({ id, name: "F" + i + "-" + j, security: ((i + j) % 10) / 10, region_id: 2, x: 500 + r * Math.cos(a + j * 0.05), y: 300 + r * Math.sin(a + j * 0.05) });
        gates.push([j ? id - 1 : s[0], id]);
      }
    });
    return { systems, regions: [{ id: 1, name: "Preview Core" }, { id: 2, name: "Preview Rim" }], gates };
  }
  let kfNextId = 140500000;
  function kfFake(at, seed) {
    const r = (n) => Math.floor((Math.sin(seed * 9301 + n * 49297) * 0.5 + 0.5) * 233280) % 1000 / 1000;
    const ship = KF_SHIPS[Math.floor(r(1) * (r(9) < 0.97 ? KF_SHIPS.length - 1 : KF_SHIPS.length))];
    const sys = KF_SYSTEMS[Math.floor(r(2) * KF_SYSTEMS.length)];
    const who = KF_PEOPLE[Math.floor(r(3) * KF_PEOPLE.length)];
    const hi = sys[2] >= 0.45;
    const ganked = hi && r(4) < 0.35;
    const solo = !ganked && r(5) < 0.2;
    const charId = 90000000 + Math.floor(r(6) * 9000000);
    return {
      killmail_id: kfNextId++, time: new Date(at).toISOString(), system_id: sys[0], system_name: sys[1], system_security: sys[2], region_name: sys[3],
      victim: {
        character_id: ship[1] === "Aeon" || r(7) > 0.05 ? charId : 0, character_name: who[0] || undefined,
        corporation_id: 98000000 + KF_PEOPLE.indexOf(who), corporation_name: who[1],
        alliance_id: who[2] ? 99000000 + KF_PEOPLE.indexOf(who) : 0, alliance_name: who[2] || undefined,
        ship_type_id: ship[0], ship_name: ship[1], ship_group: ship[2],
      },
      total_value: Math.round(ship[3] * (0.6 + r(8) * 0.9)), attacker_count: ganked ? 6 + Math.floor(r(10) * 20) : solo ? 1 : 1 + Math.floor(r(11) * 40),
      labels: ganked ? ["ganked"] : solo ? ["solo"] : [], ganked,
      attacker_ids: r(12) < 0.1 ? [91234567, 98000042] : [],
    };
  }
  /** @param only a Set of war systems: real totals of the fake kills there; null for all of New Eden */
  function killsToday(only) {
    const now = Date.now();
    const day = Math.floor(now / 86400000) * 86400000;
    const hours = Array.from({ length: 24 }, () => ({ kills: 0, isk: 0 }));
    const kills = [];
    if (!EMPTY) {
      for (let i = 0; i < 400; i++) {
        const at = now - i * 47000;
        if (at < day) break;
        const k = kfFake(at, i + 1);
        if (!only || only.has(k.system_id)) kills.push(k);
      }
      const nowH = new Date(now).getUTCHours();
      const shape = [620, 480, 410, 380, 350, 440, 580, 710, 830, 960, 1040, 1180, 1310, 1490, 1660, 1580, 1410, 1370, 1290, 1150, 990, 880, 760, 690];
      for (let h = 0; h <= nowH; h++) {
        const frac = h === nowH ? new Date(now).getUTCMinutes() / 60 : 1;
        hours[h] = { kills: Math.round(shape[h] * frac), isk: shape[h] * frac * 1.4e8 * (h === 14 ? 3.2 : 1) };
      }
    }
    const tot = hours.reduce((a, h) => ({ kills: a.kills + h.kills, isk: a.isk + h.isk }), { kills: 0, isk: 0 });
    const biggest = EMPTY ? null : Object.assign(kfFake(day + 14 * 3600000 + 22 * 60000, 77), { total_value: 78.4e9, attacker_count: 212, system_id: 30004759, system_name: "1DQ1-A", system_security: -0.4, region_name: "Delve" });
    if (biggest) Object.assign(biggest.victim, { ship_name: "Nyx", ship_group: "Supercarrier", ship_type_id: 23913 });
    const recentSince = Math.max(day, now - 3600000);
    const recent = kills.filter((k) => Date.parse(k.time) >= recentSince).map((k) => ({ killmail_id: k.killmail_id, time: k.time, total_value: k.total_value, ganked: k.ganked, ship_group: k.victim.ship_group }));
    if (only) {
      const warHours = hours.map(() => ({ kills: 0, isk: 0 }));
      const groups = new Map();
      for (const k of kills) {
        const h = warHours[new Date(k.time).getUTCHours()];
        h.kills++;
        h.isk += k.total_value;
        groups.set(k.victim.ship_group, (groups.get(k.victim.ship_group) || 0) + 1);
      }
      return {
        day_start: new Date(day).toISOString(),
        totals: { kills: kills.length, ganks: kills.filter((k) => k.ganked).length, isk: kills.reduce((a, k) => a + k.total_value, 0) },
        hours: warHours,
        groups: [...groups].map(([name, n]) => ({ name, kills: n })).sort((a, b) => b.kills - a.kills).slice(0, 6),
        biggest: kills.reduce((a, k) => (!a || k.total_value > a.total_value ? k : a), null),
        kills, recent_since: new Date(recentSince).toISOString(), recent,
      };
    }
    return {
      day_start: new Date(day).toISOString(),
      totals: { kills: tot.kills, ganks: Math.round(tot.kills * 0.043), isk: tot.isk },
      hours,
      groups: EMPTY ? [] : [["Frigate", 3412], ["Capsule", 2655], ["Destroyer", 2108], ["Cruiser", 1730], ["Mining Barge", 902], ["Battlecruiser", 611]].map(([name, kills]) => ({ name, kills })),
      biggest,
      kills: kills.slice(0, 300),
      recent_since: new Date(recentSince).toISOString(),
      recent,
    };
  }
  function streamKills(es) {
    if (EMPTY) return;
    let n = 1000;
    const tick = () => {
      if (!sources.has(es)) return;
      emit(es, "kill", kfFake(Date.now() - Math.floor(Math.random() * 60000), n++));
      setTimeout(tick, 1200 + Math.random() * 2500);
    };
    setTimeout(tick, 800);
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

  /** A kill in Tama by Korrin Thale and a stranger, who joins the card as the server's re-score adds them. */
  function killInTama(es) {
    const sys = SYSTEMS[0];
    const stranger = row(threat("Sable Renn", "Pator Tech School", "", 1, 0, "20s", "low"));
    const victim = fakeId("character", "Dorn Vask");
    emit(es, "kill_here", {
      system_id: sys.id, quiet: false,
      kill: {
        killmail_id: 9300001, time: ago("20s"), victim_id: victim, victim_name: "Dorn Vask", ship_name: "Vexor", value: 31000000,
        killers: [stranger, row(sys.rows[0])].map((r) => ({ character_id: r.character_id, name: r.name })), killer_count: 2, zkill_url: zkill("kill", 9300001),
      },
    });
    setTimeout(() => {
      const c = cardEvent(sys).card;
      emit(es, "card_rows", { system_id: sys.id, rows: [Object.assign({ key: "sable renn" }, stranger)], verdict: c.result.verdict, groups: [], scored: c.rows.length + 1, total: c.rows.length + 1, raised: false });
    }, 2000);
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
    if (params.get("kill") === "1") setTimeout(() => killInTama(es), 3000);
    if (params.get("scanning") === "1") setTimeout(() => simulateScan(SYSTEMS[0], 1200, 500, 1500), 2000);
    if (params.get("scanning") === "new") setTimeout(() => simulateScan(JITA, 3060, 500, 3000), 2000);
  }

  function open(es) {
    es.readyState = FakeEventSource.OPEN;
    es.dispatchEvent(new Event("open"));
    if (es.url.endsWith("/api/map/stream")) streamKills(es);
    else initialCards(es);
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
  openBreakdownOnLoad();
  window.__previewFixtures = { SYSTEMS, cardEvent, currentSession, emitAll };
})();
