// Dev-only preview server: serves the pages in static/ with fixture data so
// they can be viewed and screenshotted without Discord login or a database.
//
//   node scripts/preview.cjs [port=5180]
//
// /, /kills, /profile and /admin are the static pages with
// <script src="/preview-fixtures.js"></script> inserted before their first
// script tag; scripts/preview-fixtures.js fakes fetch and EventSource. Query
// switches (?members=14, ?personal=1, ?member=1, ?empty=1, ?noread=1, ?paused=1, ?collapsed=1) are read by the fixtures.
// Plain Node http, no dependencies; never part of the Go binary.
const http = require("node:http");
const fs = require("node:fs");
const path = require("node:path");

const root = path.resolve(__dirname, "..");
const staticDir = path.join(root, "static");
const fixtures = path.join(__dirname, "preview-fixtures.js");
const port = Number(process.argv[2] || 5180);

const pages = { "/": "index.html", "/map": "map.html", "/kills": "kills.html", "/profile": "profile.html", "/admin": "admin.html", "/login": "login.html" };
// Same asset types the Go server serves under /static/.
const types = {
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".woff2": "font/woff2",
  ".svg": "image/svg+xml",
  ".png": "image/png",
};

/** Inserts the fixtures script before the page's first <script tag. */
function withFixtures(html) {
  const tag = '<script src="/preview-fixtures.js"></script>\n  ';
  const i = html.indexOf("<script");
  return i < 0 ? html.replace("</body>", tag + "</body>") : html.slice(0, i) + tag + html.slice(i);
}

function send(res, status, type, body) {
  res.writeHead(status, { "Content-Type": type, "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff" });
  res.end(body);
}

function sendFile(res, file, type, transform) {
  fs.readFile(file, (err, buf) => {
    if (err) return send(res, 404, "text/plain; charset=utf-8", "not found");
    send(res, 200, type, transform ? transform(buf.toString("utf8")) : buf);
  });
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url || "/", "http://localhost");
  const p = url.pathname;
  if (pages[p] && req.method === "GET") {
    return sendFile(res, path.join(staticDir, pages[p]), "text/html; charset=utf-8", withFixtures);
  }
  // The access-needed page with its placeholders filled as the server would
  // (?eve=1 for an EVE character).
  if (p === "/access-needed" && req.method === "GET") {
    const eve = url.searchParams.get("eve") === "1";
    return sendFile(res, path.join(staticDir, "access-needed.html"), "text/html; charset=utf-8", (html) =>
      html.replaceAll("{{ID_KIND}}", eve ? "EVE character ID" : "Discord user ID").replaceAll("{{USER_ID}}", eve ? "eve:2117654321" : "412345678901234567"));
  }
  if (p === "/preview-fixtures.js") return sendFile(res, fixtures, types[".js"]);
  if (p.startsWith("/static/")) {
    const name = p.slice("/static/".length);
    const type = types[path.extname(name)];
    if (!type || path.basename(name) !== name) return send(res, 404, "text/plain; charset=utf-8", "not found");
    return sendFile(res, path.join(staticDir, name), type);
  }
  // Sign-in, sign-out and invite links just land back on the scan page.
  if (p.startsWith("/auth/") || p.startsWith("/s/")) {
    res.writeHead(302, { Location: "/" });
    return res.end();
  }
  send(res, 404, "text/plain; charset=utf-8", "not found (preview server)");
});

server.listen(port, "127.0.0.1", () => {
  console.log("Preview: http://localhost:" + port + "/  (also /map (a small fake map), /kills, /profile, /admin, /login, /access-needed; ?eve=1, ?members=14, ?personal=1, ?member=1, ?empty=1, ?noread=1, ?paused=1, ?collapsed=1, ?breakdown=anti|hunter)");
});
