// @ts-check
// Kill feed page logic. The functions up to the page boot are pure (no DOM)
// so scripts/kills.test.cjs can load them in node.

const KF_DAY_MS = 24 * 3600 * 1000;
const KF_HOUR_MS = 3600 * 1000;
/** The list keeps this many kills. */
const KF_LIST_MAX = 500;
/** How long a new row flashes (keep in step with .kf-fresh in styles.css). */
const KF_FRESH_MS = 10000;
/** The chime for new kills plays at most once in this long. */
const KF_DING_GAP_MS = 5000;
/** Kills of at least this value are shown in gold. */
const KF_HUGE_ISK = 1e9;
/** How many ship groups the chart shows. */
const KF_TOP_GROUPS = 6;
/**
 * zKill labels that aren't drawn as chips: the row shows them already
 * (attacker count, security, value), nearly every kill has them (pvp, item
 * category), or they say little (time zone, which the EVE clock implies).
 * The labels cell's tooltip still explains every label.
 */
const KF_QUIET_LABEL = /^(tz:|cat:|#:|loc:|isk:|pvp$)/i;
const KF_SETTINGS_KEY = "kills-settings";
const KF_DEFAULT_SETTINGS = { sort: "newest", minM: 0, ganksOnly: false, watchOnly: false, sec: "all", chartsOpen: true, sound: false };
/** The hot systems strip looks at kills this recent. */
const KF_HOT_WINDOW_MS = 15 * 60 * 1000;
/** A system needs this many kills in the window to count as hot. */
const KF_HOT_MIN = 2;
/** How many hot systems the strip shows. */
const KF_HOT_MAX = 6;
const KF_REFRESH_MS = 10 * 60 * 1000;
const KF_TICK_MS = 30 * 1000;
const KF_RETRY_MS = 30 * 1000;

/**
 * @typedef {{kills:number, ganks:number, isk:number}} KfTotals
 * @typedef {{time:number, value:number, ganked:boolean, group:string, hour:number, counted:boolean}} KfKnown
 */

function kfNewState() {
  return {
    seeded: false,
    dayStart: 0,
    /** @type {KfTotals} */
    totals: { kills: 0, ganks: 0, isk: 0 },
    /** @type {{kills:number, isk:number}[]} */
    hours: kfEmptyHours(),
    /** @type {Map<string, number>} ship group name -> kills ("" = unknown) */
    groups: new Map(),
    /** @type {any} */
    biggest: null,
    /** @type {Map<number, KfKnown>} kills counted (or seen) recently, for repeat deliveries */
    known: new Map(),
    /** @type {any[]} newest first */
    kills: [],
    /** @type {Set<number>} new kills waiting behind the "new" badge */
    held: new Set(),
    /** @type {Map<number, number>} killmail id -> when its row started to flash */
    fresh: new Map(),
    /** @type {any[]} kills that arrived before the first seed */
    buffer: [],
  };
}

function kfEmptyHours() {
  return Array.from({ length: 24 }, () => ({ kills: 0, isk: 0 }));
}

/** @param {string} time ISO time @returns {number} UTC hour */
function kfHourOf(time) {
  return new Date(time).getUTCHours();
}

/** @param {string} time ISO time @returns {string} HH:MM:SS in EVE time (UTC) */
function kfClock(time) {
  const d = new Date(time);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString().slice(11, 19);
}

/**
 * kfSecBand names a security status's band: "high", "low", "null", or "" when
 * unknown.
 * @param {number | undefined | null} sec
 */
function kfSecBand(sec) {
  if (typeof sec !== "number") return "";
  const r = secRound(sec);
  if (r >= 0.5) return "high";
  if (r > 0) return "low";
  return "null";
}

/** @param {any} kill */
function kfGroupOf(kill) {
  return (kill.victim && kill.victim.ship_group) || "";
}

/**
 * @param {Map<string, number>} groups @param {string} name @param {number} by
 */
function kfBumpGroup(groups, name, by) {
  const n = (groups.get(name) || 0) + by;
  if (n > 0) groups.set(name, n);
  else groups.delete(name);
}

/**
 * kfInsert puts a kill into the newest-first list, replacing one with the same
 * id, and trims the list. Returns whether it was already listed.
 * @param {ReturnType<typeof kfNewState>} s @param {any} kill
 */
function kfInsert(s, kill) {
  const idx = s.kills.findIndex((x) => x.killmail_id === kill.killmail_id);
  if (idx >= 0) {
    s.kills[idx] = kill;
    return true;
  }
  const t = Date.parse(kill.time);
  let at = s.kills.findIndex((x) => {
    const xt = Date.parse(x.time);
    return xt < t || (xt === t && x.killmail_id < kill.killmail_id);
  });
  if (at < 0) at = s.kills.length;
  s.kills.splice(at, 0, kill);
  if (s.kills.length > KF_LIST_MAX) {
    for (const dropped of s.kills.splice(KF_LIST_MAX)) {
      s.held.delete(dropped.killmail_id);
      s.fresh.delete(dropped.killmail_id);
    }
  }
  return false;
}

/** @param {any} kill @param {number} dayStart @returns {KfKnown} */
function kfKnownOf(kill, dayStart) {
  const t = Date.parse(kill.time);
  return {
    time: t, value: kill.total_value || 0, ganked: !!kill.ganked, group: kfGroupOf(kill),
    hour: kfHourOf(kill.time), counted: t >= dayStart && t < dayStart + KF_DAY_MS,
  };
}

/**
 * kfSeed loads /api/kills/today into the state. Totals come from the server;
 * the list keeps live kills the server's list lacks. Kills that arrived before
 * the first seed are applied afterwards.
 * @param {ReturnType<typeof kfNewState>} s @param {any} data @param {number} now
 */
function kfSeed(s, data, now) {
  s.dayStart = Date.parse(data.day_start);
  const t = data.totals || {};
  s.totals = { kills: t.kills || 0, ganks: t.ganks || 0, isk: t.isk || 0 };
  s.hours = kfEmptyHours();
  (data.hours || []).slice(0, 24).forEach((h, i) => {
    s.hours[i] = { kills: h.kills || 0, isk: h.isk || 0 };
  });
  s.groups = new Map();
  for (const g of data.groups || []) s.groups.set(g.name || "", g.kills || 0);
  s.biggest = data.biggest || null;

  s.known = new Map();
  for (const r of data.recent || []) {
    const rt = Date.parse(r.time);
    s.known.set(r.killmail_id, {
      time: rt, value: r.total_value || 0, ganked: !!r.ganked, group: r.ship_group || "",
      hour: kfHourOf(r.time), counted: rt >= s.dayStart && rt < s.dayStart + KF_DAY_MS,
    });
  }
  const live = s.kills;
  s.kills = [];
  for (const k of data.kills || []) kfInsert(s, k);
  for (const k of live) if (!s.kills.some((x) => x.killmail_id === k.killmail_id)) kfInsert(s, k);
  // Everything listed was committed before the query ran, so the server
  // counted it: a repeat delivery is a change, not a new kill.
  for (const k of s.kills) if (!s.known.has(k.killmail_id)) s.known.set(k.killmail_id, kfKnownOf(k, s.dayStart));

  s.seeded = true;
  const buffered = s.buffer;
  s.buffer = [];
  for (const k of buffered) kfApply(s, k, now);
}

/**
 * kfInFeed says whether a live kill belongs in the feed: the shared map stream
 * also carries wormhole kills, and the feed is known space only. In war mode
 * only kills in the war systems belong.
 * @param {any} kill @param {Set<number> | null} [ids] the war systems (warIds)
 */
function kfInFeed(kill, ids) {
  if (kill.system_id >= 31000000 && kill.system_id <= 31999999) return false;
  return !ids || ids.has(Number(kill.system_id));
}

/**
 * kfApply takes one streamed kill: a new one is counted (when it is from
 * today) and listed; a repeat delivery applies only what changed. Returns
 * "buffered" before the first seed, "update" for a kill already listed, else
 * "new".
 * @param {ReturnType<typeof kfNewState>} s @param {any} kill @param {number} now
 */
function kfApply(s, kill, now) {
  void now;
  if (!s.seeded) {
    s.buffer.push(kill);
    return "buffered";
  }
  const next = kfKnownOf(kill, s.dayStart);
  const prev = s.known.get(kill.killmail_id);
  if (prev) {
    if (prev.counted) {
      const d = next.value - prev.value;
      s.totals.isk += d;
      s.hours[prev.hour].isk += d;
      if (next.ganked !== prev.ganked) s.totals.ganks += next.ganked ? 1 : -1;
      if (next.group !== prev.group) {
        kfBumpGroup(s.groups, prev.group, -1);
        kfBumpGroup(s.groups, next.group, 1);
      }
    }
    s.known.set(kill.killmail_id, { ...next, hour: prev.hour, counted: prev.counted });
  } else {
    if (next.counted) {
      s.totals.kills++;
      s.totals.isk += next.value;
      if (next.ganked) s.totals.ganks++;
      s.hours[next.hour].kills++;
      s.hours[next.hour].isk += next.value;
      kfBumpGroup(s.groups, next.group, 1);
    }
    s.known.set(kill.killmail_id, next);
  }
  const counted = prev ? prev.counted : next.counted;
  if (counted && (!s.biggest || s.biggest.killmail_id === kill.killmail_id || next.value > (s.biggest.total_value || 0))) {
    s.biggest = kill;
  }
  return kfInsert(s, kill) ? "update" : "new";
}

/**
 * kfPrune forgets kills too old to be delivered again (the feed only sends
 * kills up to an hour old), keeping the last-hour figure's input.
 * @param {ReturnType<typeof kfNewState>} s @param {number} now
 */
function kfPrune(s, now) {
  for (const [id, k] of s.known) if (k.time < now - 2 * KF_HOUR_MS) s.known.delete(id);
}

/** @param {ReturnType<typeof kfNewState>} s @param {number} now */
function kfLastHour(s, now) {
  let kills = 0, isk = 0;
  for (const k of s.known.values()) {
    if (k.time >= now - KF_HOUR_MS && k.time <= now + 5 * 60 * 1000) {
      kills++;
      isk += k.value;
    }
  }
  return { kills, isk };
}

/** @param {ReturnType<typeof kfNewState>} s @param {number} n */
function kfTopGroups(s, n) {
  return [...s.groups.entries()]
    .sort((a, b) => b[1] - a[1] || (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0))
    .slice(0, n)
    .map(([name, kills]) => ({ name: name || "Unknown", kills }));
}

/**
 * @typedef {{kind:string, id:number, name:string, level:string, note:string, scope:string}} KfWatchEntry
 * @typedef {Map<number, KfWatchEntry>} KfWatch
 */

/**
 * kfWatchIndex builds the watched IDs from /api/standings. As in scoring, a
 * server entry wins over a personal one for the same ID, and an ID marked blue
 * is not watched.
 * @param {any} data @returns {KfWatch}
 */
function kfWatchIndex(data) {
  /** @type {Map<number, any>} */
  const all = new Map();
  for (const scope of ["server", "personal"]) {
    for (const e of (data && data[scope]) || []) {
      const id = Number(e.id);
      if (id && !all.has(id)) all.set(id, { ...e, scope });
    }
  }
  /** @type {KfWatch} */
  const out = new Map();
  for (const [id, e] of all) {
    if (e.standing !== "watch") continue;
    out.set(id, {
      kind: String(e.kind || ""), id, name: String(e.name || ""),
      level: e.level === "caution" ? "caution" : "high", note: String(e.note || ""), scope: e.scope,
    });
  }
  return out;
}

/**
 * kfWatchMatch finds the watched capsuleers, corporations and alliances on a
 * kill, as victim or attacker. Returns null when there are none; level is
 * "high" when any match is High.
 * @param {any} kill @param {KfWatch} watch
 * @returns {{level:string, hits:{side:string, entry:KfWatchEntry}[]} | null}
 */
function kfWatchMatch(kill, watch) {
  if (!watch || !watch.size) return null;
  /** @type {{side:string, entry:KfWatchEntry}[]} */
  const hits = [];
  const v = kill.victim || {};
  for (const id of [v.character_id, v.corporation_id, v.alliance_id]) {
    const e = id && watch.get(Number(id));
    if (e) hits.push({ side: "victim", entry: e });
  }
  for (const id of kill.attacker_ids || []) {
    const e = watch.get(Number(id));
    if (e) hits.push({ side: "attacker", entry: e });
  }
  if (!hits.length) return null;
  return { level: hits.some((h) => h.entry.level === "high") ? "high" : "caution", hits };
}

/**
 * kfWatchTitle is the WATCH tag's tooltip: one line per match.
 * @param {{hits:{side:string, entry:KfWatchEntry}[]}} m
 */
function kfWatchTitle(m) {
  return m.hits.map((h) => {
    const what = h.entry.kind === "character" ? "capsuleer" : h.entry.kind;
    const who = h.entry.name || what + " #" + h.entry.id;
    const side = h.side === "victim" ? "Lost a ship" : "Attacker";
    return `${side}: ${who} (watched ${what}${h.entry.note ? ": " + h.entry.note : ""})`;
  }).join("\n");
}

/**
 * @param {any[]} kills
 * @param {{minM:number, ganksOnly:boolean, sec:string, watchOnly?:boolean, system?:number}} f
 * @param {KfWatch} [watch]
 */
function kfFilter(kills, f, watch) {
  const min = (f.minM || 0) * 1e6;
  return kills.filter(
    (k) => (k.total_value || 0) >= min && (!f.ganksOnly || k.ganked) && (f.sec === "all" || !f.sec || kfSecBand(k.system_security) === f.sec) &&
      (!f.watchOnly || !!kfWatchMatch(k, /** @type {KfWatch} */ (watch))) && (!f.system || Number(k.system_id) === f.system),
  );
}

/**
 * kfHotSystems counts the listed kills of the last KF_HOT_WINDOW_MS per
 * system and returns the busiest (at least KF_HOT_MIN kills), most kills
 * first, then most ISK.
 * @param {any[]} kills @param {number} now
 */
function kfHotSystems(kills, now) {
  /** @type {Map<number, {system_id:number, system_name:string, system_security:any, region_name:string, kills:number, isk:number, last:number}>} */
  const by = new Map();
  for (const k of kills) {
    const t = Date.parse(k.time);
    if (!(t >= now - KF_HOT_WINDOW_MS && t <= now + 5 * 60 * 1000)) continue;
    const id = Number(k.system_id);
    let h = by.get(id);
    if (!h) {
      h = { system_id: id, system_name: k.system_name || "System " + id, system_security: k.system_security, region_name: k.region_name || "", kills: 0, isk: 0, last: 0 };
      by.set(id, h);
    }
    h.kills++;
    h.isk += k.total_value || 0;
    h.last = Math.max(h.last, t);
  }
  return [...by.values()]
    .filter((h) => h.kills >= KF_HOT_MIN)
    .sort((a, b) => b.kills - a.kills || b.isk - a.isk || b.last - a.last)
    .slice(0, KF_HOT_MAX);
}

/**
 * kfHotHtml renders the hot systems as buttons that filter the list; the
 * selected one is pressed.
 * @param {ReturnType<typeof kfHotSystems>} hot @param {number} selected
 */
function kfHotHtml(hot, selected) {
  if (!hot.length) return `<span class="kf-hot-none">Quiet: no system has ${KF_HOT_MIN}+ kills in the last 15 minutes.</span>`;
  return hot.map((h) => {
    const sec = typeof h.system_security === "number"
      ? ` <span class="kf-sec" style="color:${secColor(h.system_security)}">${secRound(h.system_security).toFixed(1)}</span>`
      : "";
    return `<button type="button" class="kf-hot-sys" data-sys="${h.system_id}" aria-pressed="${h.system_id === selected}"` +
      ` title="${escapeHtml(h.system_name)}: ${h.kills} kills, ${formatIsk(h.isk)} ISK in the last 15 minutes. Click to show only this system.">` +
      `<span class="kf-hot-n">${h.kills}</span><span class="kf-hot-name">${escapeHtml(h.system_name)}${sec}</span>` +
      `<span class="kf-hot-sub">${escapeHtml(h.region_name)}${h.region_name ? " · " : ""}${formatIsk(h.isk)}</span></button>`;
  }).join("");
}

/** @param {any[]} kills @param {string} sort */
function kfSort(kills, sort) {
  const newest = (/** @type {any} */ a, /** @type {any} */ b) => Date.parse(b.time) - Date.parse(a.time) || b.killmail_id - a.killmail_id;
  const by = {
    value: (/** @type {any} */ a, /** @type {any} */ b) => (b.total_value || 0) - (a.total_value || 0) || newest(a, b),
    attackers: (/** @type {any} */ a, /** @type {any} */ b) => (b.attacker_count || 0) - (a.attacker_count || 0) || newest(a, b),
  };
  return kills.slice().sort(/** @type {any} */ (by)[sort] || newest);
}

/** @param {string} path @param {string} text */
function kfLink(path, text) {
  return `<a href="https://zkillboard.com/${path}/" target="_blank" rel="noopener">${escapeHtml(text)}</a>`;
}

/**
 * kfRow renders one kill as a table row. freshAge is how long ago the row
 * started to flash, or -1; a negative animation delay lets a re-render carry
 * on the flash instead of restarting it. watch marks kills involving the
 * watchlist.
 * @param {any} kill @param {number} freshAge @param {KfWatch} [watch]
 */
function kfRow(kill, freshAge, watch) {
  const v = kill.victim || {};
  const id = Number(kill.killmail_id);
  const ship = v.ship_name || (v.ship_type_id ? "Type " + v.ship_type_id : "Unknown ship");
  const cls = ["kf-row"];
  if (kill.ganked) cls.push("kf-gank");
  const wm = kfWatchMatch(kill, /** @type {KfWatch} */ (watch));
  if (wm) cls.push("kf-watch", "kf-watch-" + wm.level);
  let style = "";
  if (freshAge >= 0) {
    cls.push("kf-fresh");
    style = ` style="animation-delay:-${Math.round(freshAge)}ms"`;
  }
  const value = kill.total_value || 0;
  const sysName = kill.system_name || "System " + kill.system_id;
  // Security is only in the system column when it is known; without it the
  // loc: label is the only hint of highsec, lowsec, nullsec or w-space.
  const hasSec = typeof kill.system_security === "number";
  const sec = hasSec
    ? ` <span class="kf-sec" style="color:${secColor(kill.system_security)}">${secRound(kill.system_security).toFixed(1)}</span>`
    : "";
  const who = v.character_id ? kfLink("character/" + Number(v.character_id), v.character_name || "capsuleer #" + v.character_id) : "&mdash;";
  const org = [];
  if (v.corporation_id) org.push(kfLink("corporation/" + Number(v.corporation_id), v.corporation_name || "corporation #" + v.corporation_id));
  if (v.alliance_id) org.push(kfLink("alliance/" + Number(v.alliance_id), v.alliance_name || "alliance #" + v.alliance_id));
  const watchTag = wm ? `<span class="kf-lab kf-lab-watch kf-lab-watch-${wm.level}" title="${escapeHtml(kfWatchTitle(wm))}">watch</span>` : "";
  const all = /** @type {string[]} */ (kill.labels || []);
  const labels = watchTag + all.filter((l) => !KF_QUIET_LABEL.test(l) || (!hasSec && /^loc:/i.test(l)))
    .map((l) => {
      const info = labelInfo(l);
      return `<span class="kf-lab kf-lab-${escapeHtml(l)}" title="${escapeHtml(info.desc)}">${escapeHtml(info.text)}</span>`;
    }).join("");
  // The cell's tooltip explains every label, including the ones without a chip.
  const labTitle = all.length ? ` title="${escapeHtml(all.map((l) => { const i = labelInfo(l); return i.text + " (" + l + "): " + i.desc; }).join("\n"))}"` : "";
  return `<tr class="${cls.join(" ")}"${style}>` +
    `<td class="kf-t" data-label="Time">${kfClock(kill.time)}</td>` +
    `<td class="kf-ship" data-label="Ship">${kfLink("kill/" + id, ship)}<div class="kf-sub">${escapeHtml(v.ship_group || "")}</div></td>` +
    `<td class="kf-r kf-val${value >= KF_HUGE_ISK ? " kf-huge" : ""}" data-label="Value">${formatIsk(value)}</td>` +
    `<td class="kf-sys" data-label="System">${kfLink("system/" + Number(kill.system_id), sysName)}${sec}` +
    (kill.region_name ? `<div class="kf-sub">${escapeHtml(kill.region_name)}</div>` : "") + `</td>` +
    `<td class="kf-who" data-label="Victim"><div class="kf-c${v.character_name ? "" : " kf-unk"}">${who}</div><div class="kf-sub">${org.join(" &middot; ")}</div></td>` +
    `<td class="kf-r kf-att" data-label="Attackers">${Number(kill.attacker_count) || 0}</td>` +
    `<td class="kf-labs" data-label="Labels"${labTitle}>${labels}</td></tr>`;
}

/**
 * kfBigSub is the biggest-kill tile's second line: system, security, region,
 * EVE time and attackers.
 * @param {any} kill
 */
function kfBigSub(kill) {
  const sec = typeof kill.system_security === "number" ? " " + secRound(kill.system_security).toFixed(1) : "";
  const parts = [(kill.system_name || "System " + kill.system_id) + sec];
  if (kill.region_name) parts.push(kill.region_name);
  const n = Number(kill.attacker_count) || 0;
  parts.push(kfClock(kill.time).slice(0, 5), n + (n === 1 ? " attacker" : " attackers"));
  return parts.join(" · ");
}

/**
 * kfNiceMax rounds a chart maximum up to 1, 2 or 5 times a power of ten.
 * @param {number} v
 */
function kfNiceMax(v) {
  if (!(v > 0)) return 1;
  const p = Math.pow(10, Math.floor(Math.log10(v)));
  for (const m of [1, 2, 5, 10]) if (m * p >= v) return m * p;
  return 10 * p;
}

/**
 * kfHoursSvg draws ISK destroyed per UTC hour as bars; the current hour is
 * highlighted. Each bar has a full-height hit area for its tooltip.
 * @param {{kills:number, isk:number}[]} hours @param {number} width @param {number} nowHour
 */
function kfHoursSvg(hours, width, nowHour) {
  const H = 150, padL = 44, padB = 18, padT = 8;
  const w = Math.max(200, width);
  const max = kfNiceMax(Math.max(...hours.map((h) => h.isk)));
  const plotH = H - padB - padT;
  const bw = (w - padL) / 24;
  let s = `<svg class="kf-hours-svg" width="${w}" height="${H}" viewBox="0 0 ${w} ${H}" role="img" aria-label="ISK destroyed per hour today">`;
  for (const f of [0, 0.5, 1]) {
    const y = H - padB - f * plotH;
    s += `<line class="kf-grid" x1="${padL}" x2="${w}" y1="${y}" y2="${y}"/><text class="kf-ax" x="${padL - 6}" y="${y + 3}" text-anchor="end">${formatIsk(max * f)}</text>`;
  }
  hours.forEach((h, i) => {
    const x = padL + i * bw;
    const bh = (h.isk / max) * plotH;
    if (bh > 0) {
      const top = H - padB - bh;
      const r = Math.min(4, bh, (bw - 2) / 2);
      const x0 = x + 1, x1 = x + bw - 1;
      s += `<path class="kf-bar${i === nowHour ? " kf-now" : ""}" d="M${x0} ${H - padB}V${top + r}Q${x0} ${top} ${x0 + r} ${top}H${x1 - r}Q${x1} ${top} ${x1} ${top + r}V${H - padB}Z"/>`;
    }
    s += `<rect class="kf-hit" data-h="${i}" x="${x}" y="${padT}" width="${bw}" height="${plotH}" fill="transparent"/>`;
    if (i % 3 === 0) s += `<text class="kf-ax" x="${x + bw / 2}" y="${H - 4}" text-anchor="middle">${String(i).padStart(2, "0")}</text>`;
  });
  return s + "</svg>";
}

/** @param {{name:string, kills:number}[]} groups */
function kfGroupsHtml(groups) {
  if (!groups.length) return `<p class="kf-empty">No losses yet today.</p>`;
  const max = groups[0].kills || 1;
  return groups
    .map((g) => `<div class="kf-gbar" title="${escapeHtml(g.name)}: ${g.kills.toLocaleString("en-US")} lost">` +
      `<span class="kf-gname">${escapeHtml(g.name)}</span>` +
      `<span class="kf-gtrack"><span class="kf-gfill" style="width:${Math.max(1, (g.kills / max) * 100).toFixed(1)}%"></span></span>` +
      `<span class="kf-gn">${g.kills.toLocaleString("en-US")}</span></div>`)
    .join("");
}

/** @param {Storage} storage */
function kfLoadSettings(storage) {
  let s = {};
  try {
    s = JSON.parse(storage.getItem(KF_SETTINGS_KEY) || "{}") || {};
  } catch {
    s = {};
  }
  const out = { ...KF_DEFAULT_SETTINGS, ...s };
  if (!["newest", "value", "attackers"].includes(out.sort)) out.sort = "newest";
  if (!["all", "high", "low", "null"].includes(out.sec)) out.sec = "all";
  out.minM = Math.max(0, Number(out.minM) || 0);
  out.ganksOnly = !!out.ganksOnly;
  out.watchOnly = !!out.watchOnly;
  out.chartsOpen = out.chartsOpen !== false;
  out.sound = !!out.sound;
  return out;
}

/**
 * kfShouldDing says whether a new kill may chime: sound is on, the kill passes
 * the list's filters, and the last chime was at least KF_DING_GAP_MS ago, so a
 * batch of kills chimes once.
 * @param {any} kill @param {{minM:number, ganksOnly:boolean, sec:string, sound:boolean, watchOnly?:boolean, system?:number}} settings
 * @param {number} lastDing when the last chime played, or 0 @param {number} now
 * @param {KfWatch} [watch]
 */
function kfShouldDing(kill, settings, lastDing, now, watch) {
  if (!settings.sound) return false;
  if (lastDing && now - lastDing < KF_DING_GAP_MS) return false;
  return kfFilter([kill], settings, watch).length === 1;
}

// ---------- page ----------

const kf = {
  state: kfNewState(),
  settings: { ...KF_DEFAULT_SETTINGS },
  /** whether the charts show now (kfChartsStart) */
  chartsOpen: true,
  renderQueued: false,
  /** @type {EventSource | null} */
  stream: null,
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  streamRetry: undefined,
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  loadRetry: undefined,
  lastLoad: 0,
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  freshTimer: undefined,
  /** @type {AudioContext | null} */
  audio: null,
  lastDing: 0,
  /** @type {KfWatch} */
  watch: new Map(),
  /** system the list is narrowed to from the hot strip, or 0 (not saved) */
  system: 0,
  /** the war the feed is narrowed to; off means all of known space */
  war: warParse(null),
  /** counts loads of today's figures, so only the newest one's answer is used */
  loadSeq: 0,
};

/**
 * kfAudio makes (or wakes) the page's AudioContext. Browsers only let it play
 * after a click or key press, so this is also called from those.
 */
function kfAudio() {
  const Ctx = window.AudioContext || /** @type {any} */ (window).webkitAudioContext;
  if (!Ctx) return null;
  if (!kf.audio) kf.audio = new Ctx();
  if (kf.audio.state === "suspended") void kf.audio.resume().catch(() => {});
  return kf.audio;
}

/**
 * kfDing plays a short two-tone chime; a kill involving the watchlist gets a
 * lower three-tone alert instead.
 * @param {boolean} [watched]
 */
function kfDing(watched) {
  const ctx = kfAudio();
  if (!ctx || ctx.state !== "running") return;
  const t = ctx.currentTime;
  const notes = watched ? [[523, 0], [392, 0.14], [523, 0.28]] : [[880, 0], [1320, 0.09]];
  notes.forEach(([freq, at]) => {
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();
    osc.type = "sine";
    osc.frequency.value = freq;
    gain.gain.setValueAtTime(0.0001, t + at);
    gain.gain.exponentialRampToValueAtTime(0.18, t + at + 0.01);
    gain.gain.exponentialRampToValueAtTime(0.0001, t + at + 0.35);
    osc.connect(gain).connect(ctx.destination);
    osc.start(t + at);
    osc.stop(t + at + 0.4);
  });
}

/** How many filters hide kills: the phone's folded "Filters" button says so. @param {any} s kf.settings */
function kfFilterCount(s) {
  return [s.minM > 0, s.ganksOnly, s.watchOnly, s.sec !== "all"].filter(Boolean).length;
}

function kfRenderFilterCount() {
  const n = kfFilterCount(kf.settings);
  byId("kf-more").textContent = n ? "Filters (" + n + ")" : "Filters";
}

/** Whether the charts start open: as saved, but always folded on a phone. @param {boolean} saved @param {boolean} phone */
function kfChartsStart(saved, phone) {
  return saved && !phone;
}

function kfApplyFold() {
  const open = kf.chartsOpen;
  byId("kf-charts").hidden = !open;
  const btn = byId("kf-fold");
  btn.textContent = open ? "Hide charts" : "Show charts";
  btn.setAttribute("aria-expanded", String(open));
}

function kfScheduleRender() {
  if (kf.renderQueued) return;
  kf.renderQueued = true;
  requestAnimationFrame(() => {
    kf.renderQueued = false;
    kfRender();
  });
}

/** Whether the top of the list is in view (new kills can go straight in). */
function kfAtTop() {
  const table = byId("kf-table");
  return !table || table.getBoundingClientRect().top >= -40;
}

function kfRelease() {
  const now = Date.now();
  for (const id of kf.state.held) kf.state.fresh.set(id, now);
  kf.state.held.clear();
  kfScheduleRender();
}

function kfRenderTiles() {
  const s = kf.state;
  const now = Date.now();
  if (!s.seeded) {
    // Nothing is known yet (or the load failed): a 0 would be a lie.
    for (const id of ["kf-kills", "kf-isk", "kf-big", "kf-hour"]) byId(id).textContent = "\u2013";
    for (const id of ["kf-gank-total", "kf-avg", "kf-big-sub", "kf-hour-isk"]) byId(id).textContent = "";
    return;
  }
  byId("kf-kills").textContent = s.totals.kills.toLocaleString("en-US");
  byId("kf-gank-total").textContent = s.totals.ganks.toLocaleString("en-US") + (s.totals.ganks === 1 ? " gank" : " ganks");
  byId("kf-isk").textContent = formatIsk(s.totals.isk);
  byId("kf-avg").textContent = s.totals.kills ? "avg " + formatIsk(s.totals.isk / s.totals.kills) + " per kill" : "";
  const b = s.biggest;
  if (b) {
    const v = b.victim || {};
    byId("kf-big").innerHTML = kfLink("kill/" + Number(b.killmail_id), (v.ship_name || "Kill") + " · " + formatIsk(b.total_value || 0));
    byId("kf-big-sub").textContent = kfBigSub(b);
  } else {
    byId("kf-big").textContent = "None yet";
    byId("kf-big-sub").textContent = "";
  }
  const lh = kfLastHour(s, now);
  byId("kf-hour").textContent = lh.kills.toLocaleString("en-US");
  byId("kf-hour-isk").textContent = formatIsk(lh.isk) + " destroyed";
}

function kfRenderCharts() {
  if (!kf.chartsOpen) return;
  const s = kf.state;
  const box = byId("kf-hours");
  box.innerHTML = kfHoursSvg(s.hours, box.clientWidth, new Date().getUTCHours());
  byId("kf-groups").innerHTML = !s.seeded ? `<p class="kf-empty">Loading…</p>` : kfGroupsHtml(kfTopGroups(s, KF_TOP_GROUPS));
}

function kfRenderList() {
  const s = kf.state;
  const now = Date.now();
  for (const [id, at] of s.fresh) if (now - at > KF_FRESH_MS) s.fresh.delete(id);
  const visible = s.kills.filter((k) => !s.held.has(k.killmail_id));
  const rows = kfSort(kfFilter(visible, kfListFilter(), kf.watch), kf.settings.sort);
  byId("kf-rows").innerHTML = rows.map((k) => kfRow(k, s.fresh.has(k.killmail_id) ? now - /** @type {number} */ (s.fresh.get(k.killmail_id)) : -1, kf.watch)).join("");
  byId("kf-empty").hidden = rows.length > 0 || !s.seeded;
  byId("kf-count").textContent = s.seeded ? `Showing ${rows.length.toLocaleString("en-US")} of the newest ${s.kills.length.toLocaleString("en-US")} kills` : "Loading…";
  const badge = byId("kf-new");
  badge.hidden = s.held.size === 0;
  badge.textContent = "↑ " + s.held.size + " new";
  // Render once more when the flash is over, to drop the flash class.
  if (s.fresh.size && !kf.freshTimer) {
    kf.freshTimer = setTimeout(() => {
      kf.freshTimer = undefined;
      kfScheduleRender();
    }, KF_FRESH_MS);
  }
}

/** The saved filters plus the hot-strip system, if one is picked. */
function kfListFilter() {
  return { ...kf.settings, system: kf.system };
}

function kfRenderHot() {
  if (!kf.state.seeded) {
    byId("kf-hot-list").innerHTML = `<span class="kf-hot-none">Loading…</span>`;
    return;
  }
  const hot = kfHotSystems(kf.state.kills, Date.now());
  // Keep a picked system in the strip while it is picked, even once it cools.
  if (kf.system && !hot.some((h) => h.system_id === kf.system)) {
    const k = kf.state.kills.find((x) => Number(x.system_id) === kf.system);
    if (k) hot.push({ system_id: kf.system, system_name: k.system_name || "System " + kf.system, system_security: k.system_security, region_name: k.region_name || "", kills: 0, isk: 0, last: 0 });
  }
  byId("kf-hot-list").innerHTML = kfHotHtml(hot, kf.system);
}

function kfRender() {
  kfRenderTiles();
  kfRenderHot();
  kfRenderCharts();
  kfRenderList();
}

/** @param {any} kill */
function kfOnKill(kill) {
  if (!kfInFeed(kill, warIds(kf.war))) return;
  const s = kf.state;
  const r = kfApply(s, kill, Date.now());
  if (r === "new") {
    const now = Date.now();
    if (kfShouldDing(kill, kfListFilter(), kf.lastDing, now, kf.watch)) {
      kf.lastDing = now;
      kfDing(!!kfWatchMatch(kill, kf.watch));
    }
    if (kf.settings.sort === "newest" && !kfAtTop()) s.held.add(kill.killmail_id);
    else s.fresh.set(kill.killmail_id, Date.now());
  }
  if (r !== "buffered") kfScheduleRender();
}

/** @param {boolean} ok */
function kfSetLive(ok) {
  const el = byId("kf-live");
  el.hidden = false;
  el.classList.toggle("bad", !ok);
  el.textContent = ok ? "Live" : "Reconnecting";
}

function kfOpenStream() {
  if (kf.stream) kf.stream.close();
  clearTimeout(kf.streamRetry);
  const es = new EventSource("/api/map/stream");
  kf.stream = es;
  es.addEventListener("kill", (e) => {
    let kill;
    try {
      kill = JSON.parse(/** @type {MessageEvent} */ (e).data);
    } catch {
      return;
    }
    if (kill && typeof kill === "object") kfOnKill(kill);
  });
  es.addEventListener("open", () => kfSetLive(true));
  es.addEventListener("error", () => {
    if (kf.stream !== es) return;
    kfSetLive(false);
    if (es.readyState !== EventSource.CLOSED) return;
    // The browser gave up: check who we are (api() sends a 401 to the login
    // page), then reopen the stream and reload today's figures.
    kf.streamRetry = setTimeout(async () => {
      try {
        await api("/api/me");
      } catch (err) {
        if (/** @type {any} */ (err).status === 403) {
          accessLost(403);
          return;
        }
      }
      if (accessIsLost()) return;
      kfOpenStream();
      void kfLoadToday();
    }, KF_RETRY_MS);
  });
}

/** kfLoadWatch loads the watchlist; without one (or on error) it keeps the last. */
async function kfLoadWatch() {
  try {
    kf.watch = kfWatchIndex(await api("/api/standings"));
  } catch {
    // Lists off on this server, or a blip: carry on with what we have.
  }
  kfApplyWatchCtl();
  kfScheduleRender();
}

function kfApplyWatchCtl() {
  /** @type {HTMLInputElement} */
  const box = byId("kf-watch-only");
  const empty = kf.watch.size === 0;
  box.disabled = empty && !box.checked;
  box.closest("label")?.setAttribute("title", empty
    ? "Your watchlist is empty: watch capsuleers, corporations or alliances on the Profile page"
    : "Only kills where a watched capsuleer, corporation or alliance lost a ship or was on the attack");
}

async function kfLoadToday() {
  clearTimeout(kf.loadRetry);
  const seq = ++kf.loadSeq;
  void kfLoadWatch();
  try {
    const data = await api("/api/kills/today" + warQuery(kf.war));
    if (seq !== kf.loadSeq) return; // a newer load, maybe for another war area
    kf.lastLoad = Date.now();
    kfSeed(kf.state, data || {}, Date.now());
    kfScheduleRender();
  } catch (e) {
    if (seq !== kf.loadSeq) return;
    notify("Could not load today's kills: " + /** @type {Error} */ (e).message + ". Trying again in 30 seconds.", true);
    kf.loadRetry = setTimeout(kfLoadToday, KF_RETRY_MS);
  }
}

/** Names the page after the war, or after all of known space. */
function kfRenderTitle() {
  const on = !!warIds(kf.war);
  byId("kf-title").textContent = on ? warTitle(kf.war) : "Kill Feed";
  byId("kf-about").textContent = on
    ? "Only kills in the war systems count here. Capsuleer kills only: no NPC kills or padding."
    : "Today in EVE time (UTC), across known space. Capsuleer kills only: no NPC kills or padding.";
}

/**
 * kfSetWar takes a changed war. A different area starts the feed over: the
 * figures come from the server, and kills that stream in meanwhile wait for
 * them.
 * @param {War} war
 */
function kfSetWar(war) {
  const same = warKey(war) === warKey(kf.war);
  kf.war = war;
  kfRenderTitle();
  if (same) return;
  kf.state = kfNewState();
  kf.system = 0;
  kfScheduleRender();
  void kfLoadToday();
}

function kfTick() {
  const s = kf.state;
  const now = Date.now();
  kfPrune(s, now);
  if (s.seeded && (now >= s.dayStart + KF_DAY_MS || now - kf.lastLoad >= KF_REFRESH_MS)) {
    void kfLoadToday();
    return;
  }
  kfScheduleRender();
}

async function kfLoadTopbar() {
  try {
    const me = await api("/api/me");
    const name = String(me.user.username || "");
    byId("who").textContent = name;
    byId("top-av").innerHTML = escapeHtml(name.slice(0, 1).toUpperCase()) + avatarImg(me.user.avatar_url, 64);
    byId("admin-link").hidden = !(me.permissions && me.permissions.can_manage_users);
    mountTabBar(!!(me.permissions && me.permissions.can_manage_users));
  } catch (e) {
    notify("Could not load your account: " + /** @type {Error} */ (e).message, true);
  }
}

function kfSaveSettings() {
  try {
    window.localStorage.setItem(KF_SETTINGS_KEY, JSON.stringify(kf.settings));
  } catch {
    // private mode: settings last for this visit only
  }
}

function kfWireControls() {
  const form = byId("kf-controls");
  const s = kf.settings;
  /** @type {HTMLInputElement | null} */
  const sortIn = form.querySelector(`input[name="kf-sort"][value="${s.sort}"]`);
  if (sortIn) sortIn.checked = true;
  /** @type {HTMLInputElement | null} */
  const secIn = form.querySelector(`input[name="kf-sec"][value="${s.sec}"]`);
  if (secIn) secIn.checked = true;
  byId("kf-min").value = String(s.minM);
  byId("kf-ganks").checked = s.ganksOnly;
  byId("kf-sound").checked = s.sound;
  byId("kf-watch-only").checked = s.watchOnly;
  form.addEventListener("submit", (/** @type {Event} */ e) => e.preventDefault());
  form.addEventListener("change", () => {
    const fd = new FormData(form);
    s.sort = String(fd.get("kf-sort") || "newest");
    s.sec = String(fd.get("kf-sec") || "all");
    s.minM = Math.max(0, Number(byId("kf-min").value) || 0);
    s.ganksOnly = byId("kf-ganks").checked;
    s.watchOnly = byId("kf-watch-only").checked;
    const sound = byId("kf-sound").checked;
    // Turning sound on is a click, so the browser lets the chime play now.
    if (sound && !s.sound) {
      kfAudio();
      kf.lastDing = 0;
    }
    s.sound = sound;
    // Held kills only wait while sorted by newest.
    if (s.sort !== "newest") kfRelease();
    kfSaveSettings();
    kfRenderFilterCount();
    kfScheduleRender();
  });
  wireFold(byId("kf-more"), form);
  kfRenderFilterCount();
  byId("kf-min").addEventListener("input", () => form.dispatchEvent(new Event("change")));
  byId("kf-new").addEventListener("click", () => {
    kfRelease();
    byId("kf-table").scrollIntoView({ block: "start", behavior: "smooth" });
  });
  byId("kf-hot-list").addEventListener("click", (/** @type {MouseEvent} */ e) => {
    const btn = /** @type {Element} */ (e.target).closest && /** @type {Element} */ (e.target).closest(".kf-hot-sys");
    if (!btn) return;
    const id = Number(btn.getAttribute("data-sys"));
    kf.system = kf.system === id ? 0 : id;
    if (kf.system) kfRelease();
    kfScheduleRender();
  });
  byId("kf-fold").addEventListener("click", () => {
    kf.chartsOpen = !kf.chartsOpen;
    kfApplyFold();
    if (!isPhone()) {
      s.chartsOpen = kf.chartsOpen;
      kfSaveSettings();
    }
    kfScheduleRender();
  });
  kfApplyFold();
  // With sound on from a past visit, the chime can only start after the
  // first click or key press on the page.
  const wake = () => {
    if (s.sound) kfAudio();
  };
  window.addEventListener("pointerdown", wake, { passive: true });
  window.addEventListener("keydown", wake);
  window.addEventListener("scroll", () => {
    if (kf.state.held.size && kfAtTop()) kfRelease();
  }, { passive: true });
}

function kfWireHoursTip() {
  const box = byId("kf-hours");
  const tip = byId("kf-hours-tip");
  // Pointer events: a finger tap or drag over the bars shows the tip too.
  const onPointer = (/** @type {PointerEvent} */ e) => {
    const hit = /** @type {Element} */ (e.target).closest && /** @type {Element} */ (e.target).closest(".kf-hit");
    if (!hit || !kf.state.seeded) {
      tip.hidden = true;
      return;
    }
    const i = Number(hit.getAttribute("data-h"));
    const h = kf.state.hours[i];
    const label = String(i).padStart(2, "0") + ":00–" + String((i + 1) % 24).padStart(2, "0") + ":00";
    const now = i === new Date().getUTCHours() ? " (so far)" : "";
    tip.innerHTML = `<b>${label}${now}</b><br>${formatIsk(h.isk)} ISK · ${h.kills.toLocaleString("en-US")} kills`;
    tip.hidden = false;
    const r = box.getBoundingClientRect();
    tip.style.left = Math.min(e.clientX - r.left + 14, r.width - 170) + "px";
    tip.style.top = Math.max(0, e.clientY - r.top - 40) + "px";
  };
  box.addEventListener("pointermove", onPointer);
  box.addEventListener("pointerdown", onPointer);
  // A tapped bar keeps its tip until a tap outside the chart or a scroll.
  document.addEventListener("pointerdown", (e) => {
    if (!box.contains(/** @type {Node} */ (e.target))) tip.hidden = true;
  });
  document.addEventListener("scroll", () => (tip.hidden = true), true);
  box.addEventListener("pointerleave", (/** @type {PointerEvent} */ e) => {
    // A finger lifting also "leaves": keep the tapped bar's tip until the next tap.
    if (e.pointerType === "mouse") tip.hidden = true;
  });
}

function startKills() {
  kf.settings = kfLoadSettings(window.localStorage);
  kf.chartsOpen = kfChartsStart(kf.settings.chartsOpen, isPhone());
  kfWireControls();
  wireKioskButton(byId("kiosk-btn"));
  kfWireHoursTip();
  kf.war = mountWarBar(kfSetWar);
  kfRenderTitle();
  new ResizeObserver(() => kfScheduleRender()).observe(byId("kf-hours"));
  kfRender();
  void kfLoadTopbar();
  // Open the stream first: kills that arrive before today's figures load are
  // held and applied after, so none are lost or counted twice.
  kfOpenStream();
  void kfLoadToday();
  setInterval(kfTick, KF_TICK_MS);
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "kills") {
  startKills();
}
