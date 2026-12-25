// @ts-check
// Admin page: users and their tokens, open channels and data health.
//
// The render* functions return HTML strings (every server string escaped) and
// are tested by scripts/admin.test.cjs.

const HEALTH_REFRESH_MS = 30000;
/** Live feed lag above this is shown as a problem. */
const LAG_WARN_SECONDS = 600;
const USER_ID_RE = /^(?:[0-9]{17,20}|(?:eve:)?[1-9][0-9]{7,9})$/;

/**
 * Client-side check of the add-user form's Discord or EVE ID; "" when valid.
 * @param {string} id
 * @returns {string}
 */
function addUserError(id) {
  if (!USER_ID_RE.test(String(id).trim())) return "Enter a Discord user ID (17 to 20 digits) or an EVE character ID.";
  return "";
}

/**
 * "2h 5m" style duration.
 * @param {number} secs
 * @returns {string}
 */
function formatDuration(secs) {
  const s = Math.max(0, Math.round(secs));
  if (s < 60) return s + "s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + "m " + (s % 60) + "s";
  const h = Math.floor(m / 60);
  if (h < 48) return h + "h " + (m % 60) + "m";
  return Math.floor(h / 24) + "d " + (h % 24) + "h";
}

/**
 * @param {string | null | undefined} iso
 * @returns {string}
 */
function formatWhen(iso) {
  if (!iso) return "never";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString().replace("T", " ").slice(0, 16) + " UTC";
}

/** Failed corp refresh waves in a row before data health warns. */
const AFF_FAILURES_WARN = 3;

/** @param {number} n */
function fmtCount(n) {
  return (Number(n) || 0).toLocaleString("en-US");
}

/** formatDuration without a trailing zero part: "5m", "24h". @param {number} secs */
function shortDuration(secs) {
  return formatDuration(secs).replace(/ 0[sm]$/, "");
}

/** @param {number} x fraction 0..1 */
function percent(x) {
  return (x * 100).toFixed(1) + "%";
}

/** Used within this many seconds counts as "recent" (green) in the users table. */
const RECENT_SECONDS = 3600;

/**
 * Seconds since an ISO time, or null when unknown.
 * @param {string | null | undefined} iso
 * @param {number} [now]
 * @returns {number | null}
 */
function ageSeconds(iso, now) {
  if (!iso) return null;
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return null;
  return Math.max(0, ((now == null ? Date.now() : now) - t) / 1000);
}

/**
 * Initials avatar; the colour comes from the id so a user keeps theirs.
 * @param {string} id
 * @param {string} name
 * @param {string} [size] extra class
 * @param {string} [url] profile picture URL (Discord or EVE portrait), shown over the initials
 * @returns {string}
 */
function avatar(id, name, size, url) {
  const cls = "av adm-av" + (size ? " " + size : "");
  if (!name) return '<span class="' + cls + ' none" aria-hidden="true">?</span>';
  let h = 0;
  for (const ch of String(id)) h = (h * 31 + ch.charCodeAt(0)) % 8;
  return '<span class="' + cls + " av-" + h + '" aria-hidden="true">' + escapeHtml(Array.from(name).slice(0, 2).join("").toUpperCase()) + avatarImg(url, 64) + "</span>";
}

/**
 * The "6 users · 5 can look up" line above the users table.
 * @param {any[]} users
 * @returns {string}
 */
function usersSummary(users) {
  const list = users || [];
  const look = list.filter((u) => u.can_lookup || u.is_super_admin).length;
  return list.length + (list.length === 1 ? " user" : " users") + " · " + look + " can look up · changing access signs the user out";
}

/**
 * A zKillboard link around already-escaped HTML.
 * @param {string} url
 * @param {string} inner
 * @returns {string}
 */
function zkLink(url, inner) {
  return '<a href="' + escapeHtml(url) + '" target="_blank" rel="noopener">' + inner + "</a>";
}

/**
 * @param {any[]} users
 * @param {Record<string, any[]>} tokensByUser
 * @param {string} [meId] the signed-in admin, who cannot remove themselves here
 * @param {number} [now]
 * @returns {string}
 */
function renderUsers(users, tokensByUser, meId, now) {
  return (users || [])
    .map((u) => {
      const id = escapeHtml(u.user_id);
      const name = u.username || "";
      const label = name || u.user_id;
      const you = u.user_id === meId;
      const zk = zkillCharacterURL(u.user_id);
      const nameHtml = name ? escapeHtml(name) : '<span class="adm-pending">not signed in yet</span>';
      const who =
        '<div class="adm-user">' + avatar(u.user_id, name, "", u.avatar_url) + "<div>" +
        '<div class="adm-uname">' + (zk && name ? zkLink(zk, nameHtml) : nameHtml) +
        (zk ? ' <span class="adm-badge-you adm-badge-eve">EVE</span>' : "") +
        (u.is_super_admin ? ' <span class="adm-badge-super">super-admin</span>' : "") +
        (you ? ' <span class="adm-badge-you">you</span>' : "") +
        (!u.can_lookup && !u.is_super_admin ? ' <span class="adm-badge-you">no lookup</span>' : "") +
        '</div><div class="adm-uid">' + (zk && !name ? zkLink(zk, id) : id) + "</div>" + renderLinkedLogins(u, label) + "</div></div>";
      const toks = (tokensByUser && tokensByUser[u.user_id]) || [];
      const tokenCell = toks.length
        ? '<div class="adm-tokens">' + toks.map((t) => {
          const used = ageSeconds(t.last_used_at, now);
          return '<span class="adm-tok"><b>' + escapeHtml(t.name) + "</b>" + (t.can_read_kills ? '<span class="tag">Kill activity</span>' : "") + "<span" + (used !== null && used < RECENT_SECONDS ? ' class="used-recent"' : "") + ">" +
            escapeHtml(t.last_used_at ? "used " + formatAge(t.last_used_at, now) : "never used") + "</span>" +
            '<button type="button" data-revoke-token="' + escapeHtml(t.id) + '" aria-label="Revoke token ' + escapeHtml(t.name) + " of " + escapeHtml(label) +
            '" title="Revoke">×</button></span>';
        }).join("") + "</div>"
        : '<span class="adm-none">none</span>';
      const last = ageSeconds(u.last_active_at, now);
      const lastCell = '<td class="' + (last === null ? "last-none" : last < RECENT_SECONDS ? "last-recent" : "last-old") + '">' + escapeHtml(formatAge(u.last_active_at, now)) + "</td>";
      if (u.is_super_admin) {
        return (
          '<tr class="row-super"><td>' + who + '</td><td colspan="3" class="c"><span class="adm-cfg">Managed in the server configuration</span></td>' +
          lastCell + "<td>" + tokenCell + '</td><td class="c"></td></tr>'
        );
      }
      const sw = (/** @type {string} */ perm, /** @type {boolean} */ on, /** @type {string} */ what) =>
        '<label class="switch"><input type="checkbox" data-perm="' + perm + '" data-user="' + id + '"' + (on ? " checked" : "") +
        ' aria-label="' + escapeHtml(what + " for " + label) + '"><span class="tr" aria-hidden="true"></span></label>';
      const remove = you ? "" : '<button type="button" class="btn btn-danger btn-sm" data-remove="' + id + '">Remove</button>';
      return (
        '<tr class="' + (u.can_lookup ? "" : "row-nolook") + '"><td>' + who + '</td><td class="c">' + sw("can_lookup", u.can_lookup, "Can look up") +
        '</td><td class="c">' + sw("can_manage_users", u.can_manage_users, "Can manage users") +
        '</td><td class="c">' + sw("can_read_api", u.can_read_api, "Can share kill activity") + "</td>" +
        lastCell + "<td>" + tokenCell + '</td><td class="c">' + remove + "</td></tr>"
      );
    })
    .join("");
}

/**
 * An account's linked logins (not its own), each with an unlink button.
 * @param {any} u a user from /api/admin/users
 * @param {string} label the account's display name
 * @returns {string}
 */
function renderLinkedLogins(u, label) {
  const linked = (u.logins || []).filter((/** @type {any} */ l) => !l.primary);
  if (!linked.length) return "";
  return '<div class="adm-logins"><span>also signs in as</span>' + linked.map((/** @type {any} */ l) => {
    const eve = l.provider === "eve";
    const name = escapeHtml(l.username || l.id);
    const zk = eve ? zkillCharacterURL(l.id) : "";
    return '<span class="adm-tok"><b>' + (zk ? zkLink(zk, name) : name) + "</b><span>" + (eve ? "EVE" : "Discord") + "</span>" +
      '<button type="button" data-unlink-login="' + escapeHtml(l.id) + '" data-account="' + escapeHtml(u.user_id) +
      '" aria-label="Unlink ' + name + " from " + escapeHtml(label) + '" title="Unlink">×</button></span>';
  }).join("") + "</div>";
}

/**
 * People who signed in without access, each with Add and Dismiss buttons.
 * @param {any[]} reqs from /api/admin/access-requests, newest first
 * @param {number} [now]
 * @returns {string}
 */
function renderAccessRequests(reqs, now) {
  return (reqs || [])
    .map((r) => {
      const id = escapeHtml(r.user_id);
      const name = r.username || "";
      const zk = zkillCharacterURL(r.user_id);
      const nameHtml = escapeHtml(name || r.user_id);
      const tries = r.attempts === 1 ? "1 try" : (r.attempts || 0) + " tries";
      return (
        '<li class="adm-req">' + avatar(r.user_id, name || "?", "", r.avatar_url) +
        '<div class="adm-req-who"><div class="adm-uname">' + (zk ? zkLink(zk, nameHtml) : nameHtml) +
        (zk ? ' <span class="adm-badge-you adm-badge-eve">EVE</span>' : ' <span class="adm-badge-you">Discord</span>') +
        '</div><div class="adm-uid">' + (name ? id + " · " : "") + escapeHtml(tries + " · last " + formatAge(r.last_seen_at, now)) + "</div></div>" +
        '<div class="adm-req-act"><button type="button" class="btn btn-primary btn-sm" data-grant="' + id + '" aria-label="Add ' + nameHtml + '">Add</button>' +
        '<button type="button" class="btn btn-ghost btn-sm" data-dismiss="' + id + '" aria-label="Dismiss ' + nameHtml + '">Dismiss</button></div></li>'
      );
    })
    .join("");
}

/**
 * @param {any[]} channels
 * @param {number} [now]
 * @returns {string}
 */
function renderChannels(channels, now) {
  return (channels || [])
    .map((c) => {
      const owner = c.owner_name || c.owner_id;
      const ownerRow = (c.members || []).find((/** @type {any} */ m) => m.user_id === c.owner_id);
      const ownerAvatar = ownerRow ? ownerRow.avatar_url : "";
      const members = (c.members || [])
        .map((/** @type {any} */ m) => {
          const n = m.username || m.user_id;
          return "<li>" + avatar(m.user_id, m.username || "", "adm-av-sm", m.avatar_url) + escapeHtml(n) +
            (m.user_id === c.owner_id ? ' <span class="adm-own">owner</span>' : "") + "</li>";
        })
        .join("");
      return (
        '<div class="adm-chan"><div class="adm-chan-top">' + avatar(c.owner_id, c.owner_name || "", "", ownerAvatar) +
        '<div class="adm-chan-who"><b>' + escapeHtml(owner) + "'s channel</b><span>" + escapeHtml(c.member_count) +
        (c.member_count === 1 ? " member" : " members") + " · started " + escapeHtml(formatAge(c.created_at, now)) + "</span></div>" +
        '<button type="button" class="btn btn-danger btn-sm" data-end-channel="' + escapeHtml(c.id) + '">End</button></div>' +
        (members ? '<ul class="adm-members" aria-label="Members">' + members + "</ul>" : "") + "</div>"
      );
    })
    .join("");
}

const ADMIN_WARN_ICON =
  '<svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 1.5L15 14H1z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round"/><path d="M8 6v4M8 11.5v1.2" stroke="currentColor" stroke-width="1.6"/></svg>';

/**
 * One health tile. `level` is quiet | caution | danger | unknown.
 * @param {string} level
 * @param {string} name
 * @param {string} chip status word shown next to the name
 * @param {string} body inner HTML
 * @param {string} foot
 * @returns {string}
 */
function healthTile(level, name, chip, body, foot) {
  return (
    '<li class="htile v-' + level + (level === "caution" || level === "danger" ? " warn" : "") + '">' +
    '<div class="ht-top"><span class="adm-lbl">' + escapeHtml(name) + '</span><span class="adm-chip">' + escapeHtml(chip) + "</span></div>" +
    body + '<div class="ht-foot">' + foot + "</div></li>"
  );
}

/**
 * @param {string} k
 * @param {string} v already-escaped HTML
 * @param {string} [cls]
 */
function healthRow(k, v, cls) {
  return "<div><dt>" + escapeHtml(k) + "</dt><dd" + (cls ? ' class="' + cls + '"' : "") + ">" + v + "</dd></div>";
}

/**
 * Seconds a coverage gap spans; 0 when its times do not parse.
 * @param {any} g
 */
function gapSeconds(g) {
  return Math.max(0, (new Date(g.to).getTime() - new Date(g.from).getTime()) / 1000) || 0;
}

/**
 * What is wrong with data health, worst first: one entry per alert line.
 * @param {any} h the /api/admin/health response
 * @returns {{level: string, title: string, html: string}[]}
 */
function healthProblems(h) {
  const live = (h && h.live) || {};
  const bf = (h && h.backfill) || { done: 0, total: 0 };
  const gaps = (h && h.gaps) || [];
  const lag = live.lag_seconds;
  const bfBad = Boolean(bf.partial || bf.unavailable || bf.failed);
  /** @type {{level: string, title: string, html: string}[]} */
  const problems = [];
  if (live.banned) {
    problems.push({
      level: "danger", title: "zKillboard has banned this server",
      html: "<b>Ingest is STOPPED: zKillboard has banned this server.</b> Reason: " + escapeHtml(live.ban_reason || "unknown") + ". No new kills arrive until this is resolved.",
    });
  }
  if (live.error) {
    problems.push({ level: "caution", title: "The last ingest run failed", html: "<b>Last ingest error:</b> " + escapeHtml(live.error) });
  }
  if (lag == null) {
    problems.push({ level: "caution", title: "No kills ingested yet", html: "<b>No kills ingested yet.</b> The live feed has not delivered anything." });
  } else if (lag > LAG_WARN_SECONDS) {
    problems.push({
      level: "caution", title: "The live feed is behind",
      html: "<b>Live feed is " + escapeHtml(formatDuration(lag)) + " behind</b> (newest kill " + escapeHtml(formatWhen(live.last_kill_time)) +
        "). It warns above " + Math.round(LAG_WARN_SECONDS / 60) + "m.",
    });
  }
  for (const g of gaps) {
    const secs = gapSeconds(g);
    problems.push({
      level: "caution", title: "Killmail history has a coverage gap",
      html: "<b>Coverage gap: " + escapeHtml(formatWhen(g.from)) + " to " + escapeHtml(formatWhen(g.to)) + ".</b> No killmails were stored for those " +
        escapeHtml(formatDuration(secs)) + ". Verdicts on capsuleers active then may be too low until the gap is refilled.",
    });
  }
  /** @type {string[]} */
  const bfExtra = [];
  if (bf.partial) bfExtra.push(escapeHtml(bf.partial) + " partial");
  if (bf.unavailable) bfExtra.push(escapeHtml(bf.unavailable) + " unavailable");
  if (bf.failed) bfExtra.push(escapeHtml(bf.failed) + " failed");
  if (bfBad) {
    problems.push({ level: "caution", title: "Backfill needs attention", html: "<b>Backfill needs attention:</b> " + bfExtra.join(", ") + " days." });
  }
  const aff = h && h.affiliations;
  if (aff && aff.failures >= AFF_FAILURES_WARN) {
    problems.push({
      level: "caution", title: "Corp refresh keeps failing",
      html: "<b>Corp refresh has failed " + escapeHtml(aff.failures) + " waves in a row:</b> " + escapeHtml(aff.last_error || "unknown error") +
        ". It waits longer after each failure, up to 2h.",
    });
  }
  return problems;
}

/**
 * The summary level of a problem list: danger, caution or quiet.
 * @param {{level: string}[]} problems
 */
function healthWorst(problems) {
  return problems.some((p) => p.level === "danger") ? "danger" : problems.length ? "caution" : "quiet";
}

/**
 * The toast for a change of data health's worst level ("error" when it could
 * not load), or null when nothing should be said: the level is unchanged, or
 * the first load only has warnings (it is on screen; a stop or a failed load
 * is still announced). The block itself is not a live region, so its
 * 30-second refresh is never read out.
 * @param {string | null} prev the level last shown, null before the first load
 * @param {string} next
 * @returns {{msg: string, bad: boolean} | null}
 */
function healthNotice(prev, next) {
  if (prev === next || (prev === null && (next === "quiet" || next === "caution"))) return null;
  if (next === "danger") return { msg: "Data health: ingest stopped.", bad: true };
  if (next === "error") return { msg: "Could not load data health.", bad: true };
  if (next === "caution") return { msg: "Data health: something needs attention.", bad: true };
  return { msg: "Data health: healthy again.", bad: false };
}

/**
 * The data health block: summary bar, one alert line per problem, five tiles.
 * Warning rules are the ones the page always had (LAG_WARN_SECONDS, an ingest
 * error, a ban, open coverage gaps, backfill partial/unavailable/failed).
 * @param {any} h the /api/admin/health response
 * @param {string} [updatedAt] time of the refresh, shown in the summary
 * @returns {string}
 */
function renderHealth(h, updatedAt) {
  const live = (h && h.live) || {};
  const bf = (h && h.backfill) || { done: 0, total: 0 };
  const gaps = (h && h.gaps) || [];
  const lag = live.lag_seconds;
  const lagBad = lag == null || lag > LAG_WARN_SECONDS;
  const bfBad = Boolean(bf.partial || bf.unavailable || bf.failed);
  const problems = healthProblems(h);
  const missing = gaps.reduce((/** @type {number} */ sum, /** @type {any} */ g) => sum + gapSeconds(g), 0);

  const worst = healthWorst(problems);
  const n = problems.length;
  const levelText = worst === "danger" ? "Ingest stopped" : worst === "caution" ? n + (n === 1 ? " warning" : " warnings") : "Healthy";
  const head = worst === "danger" ? problems[0].title : n === 0 ? "Ingest is running and killmail history is complete" : n === 1 ? problems[0].title : n + " things need attention";
  const sub =
    "Live feed <b>" + (lag == null ? "no kills yet" : escapeHtml(formatDuration(lag))) + "</b> behind · backfill <b>" + escapeHtml(bf.done) + " / " + escapeHtml(bf.total) +
    "</b> days · <b>" + gaps.length + "</b> open coverage " + (gaps.length === 1 ? "gap" : "gaps");

  let html =
    '<div class="adm-overall v-' + worst + '"><div class="adm-level">' + escapeHtml(levelText) + '</div><div><div class="adm-head">' + escapeHtml(head) +
    '</div><div class="adm-sub">' + sub + '</div></div><div class="adm-refresh"><span class="live' + (worst === "quiet" ? "" : " bad") + '">Live</span>' +
    (updatedAt ? "<span>updated " + escapeHtml(updatedAt) + "</span>" : "") + "</div></div>";
  for (const p of problems) {
    html += '<p class="adm-alert' + (p.level === "danger" ? " adm-alert-danger" : "") + '">' + ADMIN_WARN_ICON + "<span>" + p.html + "</span></p>";
  }

  // Tiles.
  const liveLevel = live.banned ? "danger" : lagBad || live.error ? "caution" : "quiet";
  const liveChip = live.banned ? "Banned" : lag == null ? "No data" : lagBad ? "Lagging" : live.error ? "Error" : "Healthy";
  const liveTile = healthTile(
    liveLevel, "Live feed", liveChip,
    '<div class="ht-val">' + (lag == null ? "—" : escapeHtml(formatDuration(lag))) + "<small>" + (lag == null ? "no kills yet" : "behind") + "</small></div>" +
      '<dl class="ht-rows">' +
      healthRow("Newest kill", live.last_kill_time ? escapeHtml(formatWhen(live.last_kill_time)) : "none yet") +
      healthRow("Last success", live.last_success ? escapeHtml(formatWhen(live.last_success)) : "none yet") +
      healthRow("Checkpoint", live.checkpoint == null ? "none yet" : escapeHtml(live.checkpoint), "adm-mono") +
      healthRow("Last error", live.error ? escapeHtml(live.error) : "none", live.error ? "bad" : "ok") +
      healthRow("zKillboard", live.banned ? "banned" : "not banned", live.banned ? "bad" : "ok") +
      "</dl>",
    "Warns when lag exceeds " + Math.round(LAG_WARN_SECONDS / 60) + "m.",
  );

  const done = Number(bf.done) || 0;
  const total = Number(bf.total) || 0;
  const bfChip = total === 0 ? "Not started" : bfBad ? "Needs attention" : done >= total ? "Complete" : "In progress";
  const backfillTile = healthTile(
    total === 0 ? "unknown" : bfBad ? "caution" : "quiet", "Backfill", bfChip,
    '<div class="ht-val">' + escapeHtml(done) + "<small>of " + escapeHtml(total) + " days</small></div>" +
      '<div class="adm-bar" role="progressbar" aria-label="Backfill days done" aria-valuemin="0" aria-valuemax="' + escapeHtml(total) +
      '" aria-valuenow="' + escapeHtml(done) + '"><i style="flex:' + Math.min(done, total) + '"></i></div>' +
      '<dl class="ht-rows">' +
      healthRow("Partial", escapeHtml(bf.partial || 0) + " partial", bf.partial ? "bad" : "ok") +
      healthRow("Unavailable", escapeHtml(bf.unavailable || 0) + " unavailable", bf.unavailable ? "bad" : "ok") +
      healthRow("Failed", escapeHtml(bf.failed || 0) + " failed", bf.failed ? "bad" : "ok") +
      healthRow("Rechecking", bf.rechecking ? escapeHtml(bf.rechecking) + " " + (bf.rechecking === 1 ? "day" : "days") + " for CONCORD kills" : "none",
        bf.rechecking ? "" : "ok") +
      "</dl>",
    "One year of daily zKillboard history.",
  );

  const gapTile = healthTile(
    gaps.length ? "caution" : "quiet", "Coverage gaps", gaps.length ? gaps.length + " open" : "None",
    gaps.length
      ? '<div class="ht-val vc">' + escapeHtml(formatDuration(missing)) + "<small>missing</small></div>" +
        '<ul class="adm-gaps">' + gaps.map((/** @type {any} */ g) =>
          "<li><span>" + escapeHtml(formatWhen(g.from)) + " → " + escapeHtml(formatWhen(g.to)) + "</span><b>" +
          escapeHtml(formatDuration(gapSeconds(g))) + "</b></li>").join("") + "</ul>"
      : '<div class="ht-val">0<small>gaps</small></div>',
    gaps.length ? "Verdicts on capsuleers active then may be too low." : "Every stretch of history has killmails.",
  );

  const lb = h && h.labels;
  const meter = (/** @type {string} */ name, /** @type {number} */ frac, /** @type {number} */ sample) =>
    '<div class="adm-meter"><span class="adm-dim adm-m-name">' + name + '</span><span class="track"><i style="width:' +
    Math.max(0, Math.min(100, frac * 100)).toFixed(1) + '%"></i></span><b>' + escapeHtml(percent(frac)) + '</b><span class="adm-dim adm-m-n">' +
    escapeHtml(sample) + " kills</span></div>";
  const labelsTile = lb
    ? healthTile("quiet", "Label match", "Measured", meter("Ganked", lb.ganked_match, lb.ganked_sample) + meter("Padding", lb.padding_match, lb.padding_sample),
      lb.cards_warn ? "Cards warn: below " + Math.round((lb.warn_below || 0) * 100) + "%" : "Approximate, over recent kills.")
    : healthTile(
      "unknown", "Label match", h && h.labels_computing ? "Computing" : "Pending",
      '<div class="ht-val adm-soft">' + (h && h.labels_computing ? "computing…" : "not available yet") + "</div>", "Approximate, recomputed periodically.",
    );

  const queued = (h && h.enrichment && h.enrichment.queued) || 0;
  const enrichTile = healthTile(
    "quiet", "Enrichment queue", queued ? "Draining" : "Idle",
    '<div class="ht-val">' + escapeHtml(queued) + "<small>capsuleers waiting</small></div>", "Names, corps and alliances being looked up from ESI.",
  );

  return html + '<ul class="htiles">' + liveTile + backfillTile + gapTile + labelsTile + enrichTile + affiliationTile(h && h.affiliations, Date.now()) + feedNamesTile(h && h.feed_names) +
    cacheTile(h && h.cache) + databaseTile(h && h.database) + esiTile(h && h.esi, Date.now()) + "</ul>";
}

/**
 * "in 7m 12s" until the next corp refresh wave, or "due now" once it is.
 * @param {string} iso
 * @param {number} now ms
 * @returns {string}
 */
function nextWaveText(iso, now) {
  const s = (new Date(iso).getTime() - now) / 1000;
  return s >= 1 ? "in " + formatDuration(s) : "due now";
}

/**
 * Updates every next-wave countdown on the page to now.
 * @param {number} now ms
 */
function tickCountdowns(now) {
  for (const el of document.querySelectorAll("time.aff-next[data-at]")) {
    const text = nextWaveText(el.getAttribute("data-at") || "", now);
    if (el.textContent !== text) el.textContent = text;
  }
}

/**
 * The corp refresh tile: how many cached capsuleers are due for a fresh
 * corporation and alliance, and what the waves are doing. a is null when the
 * refresh is off.
 * @param {any} a the health response's affiliations
 * @param {number} now ms
 * @returns {string}
 */
function affiliationTile(a, now) {
  if (!a) {
    return healthTile("unknown", "Corp refresh", "Off", '<div class="ht-val adm-soft">off</div>', "ETS_AFFILIATION_REFRESH=false");
  }
  const total = Number(a.total) || 0;
  const stale = Number(a.stale) || 0;
  const fresh = Math.max(0, total - stale);
  const failing = Number(a.failures) > 0;
  // Held back while Tranquility is down: a wait, not a failure.
  const offline = Boolean(a.offline);
  const chip = offline ? "Tranquility offline" : failing ? "Failing" : total === 0 ? "Empty" : stale === 0 ? "Up to date" : "Catching up";
  // A live countdown: tickCountdowns updates it every second between loads.
  const next = a.next_wave
    ? '<time class="aff-next" data-at="' + escapeHtml(a.next_wave) + '" datetime="' + escapeHtml(a.next_wave) + '">' +
      escapeHtml(nextWaveText(a.next_wave, now)) + "</time>"
    : "not scheduled";
  const last = a.last_wave
    ? formatWhen(a.last_wave) + " · " + (a.last_error ? "failed" : fmtCount(a.last_checked) + " checked")
    : "none since startup";
  // Each wave takes up to `batch`, on average every (min + max) / 2.
  const batch = Number(a.batch) || 1;
  const avgWait = ((Number(a.min_wait_seconds) || 0) + (Number(a.max_wait_seconds) || 0)) / 2;
  const caughtUp = stale === 0 ? "now" : "about " + formatDuration(Math.ceil(stale / batch) * avgWait);
  const staleAfter = shortDuration(Number(a.stale_after_seconds) || 0);
  const minAge = shortDuration(Number(a.min_age_seconds) || 0);
  return healthTile(
    offline ? "unknown" : failing ? "caution" : total === 0 ? "unknown" : "quiet", "Corp refresh", chip,
    '<div class="ht-val">' + escapeHtml(fmtCount(stale)) + "<small>of " + escapeHtml(fmtCount(total)) + " due</small></div>" +
      '<div class="adm-bar" role="progressbar" aria-label="Capsuleers with fresh corp data" aria-valuemin="0" aria-valuemax="' + escapeHtml(total) +
      '" aria-valuenow="' + escapeHtml(fresh) + '"><i style="flex:' + fresh + '"></i></div>' +
      '<dl class="ht-rows">' +
      (offline ? healthRow("Tranquility", "offline \u00b7 " + escapeHtml(a.offline)) : "") +
      healthRow("Next wave", next) +
      healthRow("Last wave", escapeHtml(last), a.last_error ? "bad" : "") +
      healthRow("Caught up", escapeHtml(caughtUp), stale === 0 ? "ok" : "") +
      healthRow("Oldest data", a.oldest ? escapeHtml(formatWhen(a.oldest)) : "none") +
      healthRow("Since startup", escapeHtml(fmtCount(a.checked)) + " checked") +
      (a.last_error ? healthRow("Last error", escapeHtml(a.last_error), "bad") : "") +
      "</dl>",
    "Up to " + escapeHtml(fmtCount(a.batch)) + " every " + escapeHtml(shortDuration(a.min_wait_seconds)) + "–" + escapeHtml(shortDuration(a.max_wait_seconds)) +
      ", once any is over " + escapeHtml(staleAfter) + " old; oldest first, never data under " + escapeHtml(minAge) + " old.",
  );
}

/**
 * The feed names tile: names the kill feed looked up on ESI and cached. fn is
 * null when the server does not look them up.
 * @param {any} fn the health response's feed_names
 * @returns {string}
 */
function feedNamesTile(fn) {
  if (!fn) return healthTile("unknown", "Feed names", "Off", '<div class="ht-val adm-soft">off</div>', "Live kills are named from the cache only.");
  const lookups = Number(fn.lookups) || 0;
  const failures = Number(fn.failures) || 0;
  // A lookup that fails now and then is fine; most of them failing is not.
  const failing = failures > 0 && failures * 2 > lookups;
  const chip = failing ? "Failing" : lookups === 0 ? "Waiting" : "Working";
  const last = fn.last_lookup ? formatWhen(fn.last_lookup) : "none since startup";
  return healthTile(
    failing ? "caution" : lookups === 0 ? "unknown" : "quiet", "Feed names", chip,
    '<div class="ht-val">' + escapeHtml(fmtCount(fn.saved)) + "<small>names added since startup</small></div>" +
      '<dl class="ht-rows">' +
      healthRow("Since startup", escapeHtml(fmtCount(lookups)) + " lookups") +
      healthRow("Last lookup", escapeHtml(last)) +
      healthRow("Skipped", Number(fn.skipped) ? escapeHtml(fmtCount(fn.skipped)) + " while ESI was limiting" : "none", Number(fn.skipped) ? "" : "ok") +
      healthRow("Unknown IDs", escapeHtml(fmtCount(fn.invalid)) + " unknown · " + escapeHtml(fmtCount(fn.bad_ids)) + " skipped for a day") +
      (failures ? healthRow("Failures", escapeHtml(fmtCount(failures)), "bad") : "") +
      (fn.last_error ? healthRow("Last error", escapeHtml(fn.last_error), "bad") : "") +
      "</dl>",
    "Victims' and attackers' names on live kills: the cache first, then one ESI call per batch.",
  );
}

/**
 * "49.0 GiB" style size.
 * @param {number} n bytes
 * @returns {string}
 */
function formatBytes(n) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = Math.max(0, Number(n) || 0);
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return (i === 0 ? String(Math.round(v)) : v.toFixed(1)) + " " + units[i];
}

/**
 * The name cache tile: capsuleers, corporations and alliances the server
 * knows by name. Unclassified are corps or alliances whose kind is not known.
 * @param {any} c the health response's cache
 * @returns {string}
 */
function cacheTile(c) {
  const chars = Number(c && c.characters) || 0;
  const total = chars + (Number(c && c.corporations) || 0) + (Number(c && c.alliances) || 0) + (Number(c && c.unclassified) || 0);
  if (!c || total === 0) {
    return healthTile("unknown", "Name cache", "Empty", '<div class="ht-val adm-soft">empty</div>', "Names fill in as kills arrive.");
  }
  return healthTile(
    "quiet", "Name cache", "Live",
    '<div class="ht-val">' + escapeHtml(fmtCount(chars)) + "<small>capsuleers</small></div>" +
      '<dl class="ht-rows">' +
      healthRow("Corporations", escapeHtml(fmtCount(c.corporations))) +
      healthRow("Alliances", escapeHtml(fmtCount(c.alliances))) +
      healthRow("Unclassified", escapeHtml(fmtCount(c.unclassified)), "adm-dim") +
      "</dl>",
    "Unclassified: corp or alliance not known yet.",
  );
}

/**
 * The database tile: killmails stored, how many arrived in the last day, the
 * oldest and the database's size on disk.
 * @param {any} d the health response's database
 * @returns {string}
 */
function databaseTile(d) {
  if (!d) return healthTile("unknown", "Database", "No data", '<div class="ht-val adm-soft">no data</div>', "");
  const est = Number(d.killmails_estimate) || 0;
  const last = Number(d.last_24h) || 0;
  return healthTile(
    est || last ? "quiet" : "unknown", "Database", est || last ? "Live" : "Empty",
    '<div class="ht-val">' + (est ? "~" + escapeHtml(formatIsk(est)) : "�") + "<small>killmails</small></div>" +
      '<dl class="ht-rows">' +
      healthRow("Last 24h", escapeHtml(fmtCount(last)) + " kills") +
      healthRow("Oldest kill", d.oldest ? escapeHtml(formatWhen(d.oldest)) : "none yet") +
      healthRow("Size", escapeHtml(formatBytes(d.size_bytes))) +
      "</dl>",
    "The killmail count is Postgres's estimate.",
  );
}

/** ESI error budget left below which the ESI tile warns; feed name lookups stop under it too. */
const ESI_BUDGET_LOW = 50;

/**
 * The ESI tile: the error budget ESI reported last and the requests made
 * since startup. e is null when the server has no ESI client.
 * @param {any} e the health response's esi
 * @param {number} now ms
 * @returns {string}
 */
function esiTile(e, now) {
  if (!e) return healthTile("unknown", "ESI", "Off", '<div class="ht-val adm-soft">off</div>', "");
  const known = e.budget_remain != null;
  const low = known && Number(e.budget_remain) < ESI_BUDGET_LOW;
  const chip = e.paused ? "Limited" : low ? "Low" : "Healthy";
  const resets = e.budget_resets
    ? '<time class="aff-next" data-at="' + escapeHtml(e.budget_resets) + '" datetime="' + escapeHtml(e.budget_resets) + '">' +
      escapeHtml(nextWaveText(e.budget_resets, now)) + "</time>"
    : "�";
  const bad = (/** @type {number} */ n) => (Number(n) ? "bad" : "ok");
  return healthTile(
    e.paused || low ? "caution" : "quiet", "ESI", chip,
    (known
      ? '<div class="ht-val">' + escapeHtml(e.budget_remain) + "<small>of 100 errors left</small></div>"
      : '<div class="ht-val adm-soft">not reported<small>error budget</small></div>') +
      '<dl class="ht-rows">' +
      healthRow("Budget resets", resets) +
      healthRow("Paused", e.paused ? "yes, rate limited" : "no", e.paused ? "bad" : "ok") +
      healthRow("OK", escapeHtml(fmtCount(e.ok)) + " requests") +
      healthRow("Client errors", escapeHtml(fmtCount(e.client_errors)), bad(e.client_errors)) +
      healthRow("Server errors", escapeHtml(fmtCount(e.server_errors)), bad(e.server_errors)) +
      healthRow("No response", escapeHtml(fmtCount(e.no_response)), bad(e.no_response)) +
      "</dl>",
    "Requests since startup. ESI blocks every call for a while once 100 errors are spent.",
  );
}

// ---------------------------------------------------------------------------
// Page wiring. Runs only on the admin page.

const adminState = {
  /** Data health's worst level last shown ("error" when it failed to load); null before the first load. @type {string | null} */
  healthLevel: null,
  /** @type {any} */
  me: null,
  /** @type {any} */
  timer: null,
};

async function loadHealth() {
  let level;
  try {
    const h = await api("/api/admin/health");
    byId("health").innerHTML = renderHealth(h, new Date().toLocaleTimeString());
    level = healthWorst(healthProblems(h));
  } catch (e) {
    byId("health").innerHTML = '<p class="adm-alert adm-alert-danger">' + ADMIN_WARN_ICON + "<span><b>Could not load data health:</b> " +
      escapeHtml(/** @type {Error} */ (e).message) + "</span></p>";
    level = "error";
  }
  const say = healthNotice(adminState.healthLevel, level);
  adminState.healthLevel = level;
  if (say) notify(say.msg, say.bad);
}

async function loadUsers() {
  const data = await api("/api/admin/users");
  const users = (data && data.users) || [];
  /** @type {Record<string, any[]>} */
  const tokensByUser = {};
  await Promise.all(
    users.map(async (/** @type {any} */ u) => {
      try {
        tokensByUser[u.user_id] = ((await api("/api/admin/users/" + encodeURIComponent(u.user_id) + "/tokens")) || {}).tokens || [];
      } catch {
        tokensByUser[u.user_id] = [];
      }
    }),
  );
  const rows = byId("user-rows");
  rows.innerHTML = renderUsers(users, tokensByUser, adminState.me && adminState.me.user.id);
  byId("user-meta").textContent = usersSummary(users);
  wireUserActions(rows);
}

async function loadAccessRequests() {
  const data = await api("/api/admin/access-requests");
  const reqs = (data && data.requests) || [];
  byId("req-rows").innerHTML = renderAccessRequests(reqs);
  byId("req-empty").hidden = reqs.length > 0;
  byId("req-count").textContent = reqs.length ? reqs.length + " waiting" : "";
}

/** @param {string} id */
async function grantAccess(id) {
  try {
    await api("/api/admin/users", { method: "POST", body: JSON.stringify({ user_id: id, can_lookup: true, can_manage_users: false }) });
    notify("Added with lookup access. They need to sign in again.");
  } catch (e) {
    notify("Could not add the user: " + /** @type {Error} */ (e).message, true);
  }
  await Promise.all([loadAccessRequests(), loadUsers()]);
}

/** @param {string} id */
async function dismissRequest(id) {
  try {
    await api("/api/admin/access-requests/" + encodeURIComponent(id), { method: "DELETE" });
  } catch (e) {
    notify("Could not dismiss the request: " + /** @type {Error} */ (e).message, true);
  }
  await loadAccessRequests();
}

async function loadChannels() {
  const data = await api("/api/admin/channels");
  const channels = (data && data.channels) || [];
  const rows = byId("channel-rows");
  rows.innerHTML = renderChannels(channels);
  byId("channel-empty").hidden = channels.length > 0;
  byId("ch-count").textContent = channels.length + " open";
  wireChannelActions(rows);
}

async function submitAddUser() {
  const id = byId("add-id").value.trim();
  const err = addUserError(id);
  byId("add-error").textContent = err;
  if (err) {
    byId("add-id").setAttribute("aria-invalid", "true");
    byId("add-id").focus();
    return;
  }
  byId("add-id").removeAttribute("aria-invalid");
  byId("add-submit").disabled = true;
  try {
    await api("/api/admin/users", {
      method: "POST",
      body: JSON.stringify({ user_id: id, can_lookup: byId("add-lookup").checked, can_manage_users: byId("add-manage").checked }),
    });
    byId("add-id").value = "";
    notify("User added. They appear by name after their first sign-in.");
    await Promise.all([loadUsers(), loadAccessRequests()]);
  } catch (e) {
    byId("add-error").textContent = "Could not add the user: " + /** @type {Error} */ (e).message;
  } finally {
    byId("add-submit").disabled = false;
  }
}

/** @param {HTMLInputElement} box */
async function togglePermission(box) {
  const id = box.getAttribute("data-user") || "";
  const perm = box.getAttribute("data-perm") || "";
  try {
    await api("/api/admin/users/" + encodeURIComponent(id), { method: "PATCH", body: JSON.stringify({ [perm]: box.checked }) });
    notify("Permissions updated. The user was signed out and must log in again.");
  } catch (e) {
    notify("Could not update permissions: " + /** @type {Error} */ (e).message, true);
  }
  await loadUsers();
}

/** @param {string} id */
async function removeUser(id) {
  try {
    await api("/api/admin/users/" + encodeURIComponent(id), { method: "DELETE" });
    notify("User removed.");
  } catch (e) {
    notify("Could not remove the user: " + /** @type {Error} */ (e).message, true);
  }
  await Promise.all([loadUsers(), loadChannels()]);
}

/** @param {string} id */
async function revokeUserToken(id) {
  try {
    await api("/api/admin/tokens/" + encodeURIComponent(id), { method: "DELETE" });
    notify("Token revoked.");
  } catch (e) {
    notify("Could not revoke the token: " + /** @type {Error} */ (e).message, true);
  }
  await loadUsers();
}

/** @param {string} id */
async function endAnyChannel(id) {
  try {
    await api("/api/admin/channels/" + encodeURIComponent(id) + "/end", { method: "POST", body: "{}" });
    notify("Channel ended.");
  } catch (e) {
    notify("Could not end the channel: " + /** @type {Error} */ (e).message, true);
  }
  await loadChannels();
}

/**
 * Puts the two-click confirmation on the Remove and revoke buttons that were
 * just rendered into root (the buttons are replaced on every render).
 * @param {{querySelectorAll: (sel: string) => ArrayLike<any>}} root
 */
function wireUserActions(root) {
  for (const btn of Array.from(root.querySelectorAll("[data-remove]"))) {
    confirmButton(btn, "Click again to remove", () => void removeUser(btn.dataset.remove || ""));
  }
  for (const btn of Array.from(root.querySelectorAll("[data-revoke-token]"))) {
    confirmButton(btn, "Click again to revoke", () => void revokeUserToken(btn.dataset.revokeToken || ""));
  }
  for (const btn of Array.from(root.querySelectorAll("[data-unlink-login]"))) {
    confirmButton(btn, "Click again to unlink", () => void unlinkUserLogin(btn.dataset.account || "", btn.dataset.unlinkLogin || ""));
  }
}

/**
 * @param {string} account
 * @param {string} login
 */
async function unlinkUserLogin(account, login) {
  try {
    await api("/api/admin/users/" + encodeURIComponent(account) + "/logins/" + encodeURIComponent(login), { method: "DELETE" });
    notify("Login unlinked.");
  } catch (e) {
    notify("Could not unlink the login: " + /** @type {Error} */ (e).message, true);
  }
  await loadUsers();
}

/** @param {{querySelectorAll: (sel: string) => ArrayLike<any>}} root */
function wireChannelActions(root) {
  for (const btn of Array.from(root.querySelectorAll("[data-end-channel]"))) {
    confirmButton(btn, "Click again to end", () => void endAnyChannel(btn.dataset.endChannel || ""));
  }
}

async function startAdmin() {
  byId("add-user").addEventListener("submit", (/** @type {Event} */ e) => {
    e.preventDefault();
    void submitAddUser();
  });
  byId("req-rows").addEventListener("click", (/** @type {Event} */ e) => {
    const btn = /** @type {HTMLElement} */ (e.target).closest("button");
    if (!btn) return;
    if (btn.dataset.grant) void grantAccess(btn.dataset.grant);
    else if (btn.dataset.dismiss) void dismissRequest(btn.dataset.dismiss);
  });
  byId("user-rows").addEventListener("change", (/** @type {Event} */ e) => {
    const box = /** @type {HTMLInputElement} */ (e.target);
    if (box.matches && box.matches("input[data-perm]")) void togglePermission(box);
  });

  try {
    adminState.me = await api("/api/me");
    mountTabBar(true);
    const name = String(adminState.me.user.username || "");
    byId("who").textContent = name;
    byId("top-av").innerHTML = escapeHtml(name.slice(0, 1).toUpperCase()) + avatarImg(adminState.me.user.avatar_url, 64);
  } catch (e) {
    notify("Could not load your account: " + /** @type {Error} */ (e).message, true);
  }
  adminState.timer = setInterval(() => {
    if (!document.hidden) void loadHealth();
  }, HEALTH_REFRESH_MS);
  setInterval(() => {
    if (!document.hidden) tickCountdowns(Date.now());
  }, 1000);
  try {
    await Promise.all([loadHealth(), loadUsers(), loadChannels(), loadAccessRequests()]);
  } catch (e) {
    notify("Could not load the admin data: " + /** @type {Error} */ (e).message, true);
  }
}

if (typeof document !== "undefined" && document.body && document.body.dataset && document.body.dataset.page === "admin") {
  wireStandingsBlock(byId("standings"), "server");
  void startAdmin();
}
