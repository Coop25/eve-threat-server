const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const staticDir = path.join(__dirname, "..", "static");
const jsFiles = fs.readdirSync(staticDir).filter((f) => f.endsWith(".js"));

test("static has at least one JS file", () => {
  assert.ok(jsFiles.length > 0);
});

for (const f of jsFiles) {
  test(`static/${f} starts with // @ts-check`, () => {
    const src = fs.readFileSync(path.join(staticDir, f), "utf8");
    assert.ok(src.startsWith("// @ts-check"), `${f} must start with // @ts-check`);
  });
}

// Ad blockers (EasyList, used by uBlock Origin) hide elements whose class or
// id looks like an ad: `.ad-main`, `.ad-head` and friends made the whole admin
// user-management area disappear. Never use the "ad-" or "ads-" prefix.
test("no class or id in static/ starts with ad- or ads-", () => {
  const files = fs.readdirSync(staticDir).filter((f) => /\.(html|js|css)$/.test(f));
  const found = [];
  for (const f of files) {
    const src = fs.readFileSync(path.join(staticDir, f), "utf8");
    // A class/id token that is "ad" or "ads", alone or as a prefix ("ad-main").
    const token = String.raw`(ads?(?:-[\w-]*)?)(?![\w-])`;
    const re = f.endsWith(".css")
      ? new RegExp(String.raw`[.#]` + token, "g")
      : new RegExp(String.raw`(?:class|id)=\\?["'][^"']*?(?<![\w-])` + token, "g");
    for (const m of src.matchAll(re)) found.push(f + ": " + m[1]);
  }
  assert.deepStrictEqual(found, []);
});

// Every page links the radar favicon (served from /static/, which needs no
// login, so the login and access-needed pages get it too).
const htmlFiles = fs.readdirSync(staticDir).filter((f) => f.endsWith(".html"));
for (const f of htmlFiles) {
  test(`static/${f} links the favicon`, () => {
    const src = fs.readFileSync(path.join(staticDir, f), "utf8");
    assert.ok(src.includes('<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">'), `${f} must link /static/favicon.svg`);
  });
}

test("static/favicon.svg is an SVG", () => {
  const src = fs.readFileSync(path.join(staticDir, "favicon.svg"), "utf8");
  assert.match(src, /^<svg [^>]*xmlns="http:\/\/www\.w3\.org\/2000\/svg"/);
});

// Kiosk pages set the kiosk class before first paint with the exact snippet
// common.js documents; other pages have no kiosk mode.
{
  const { loadPage } = require("./app-source.cjs");
  const snippet = require("node:vm").runInContext("KIOSK_HEAD_SCRIPT", loadPage(["common.js"], { URLSearchParams }));
  for (const [f, want] of [["index.html", true], ["map.html", true], ["kills.html", true], ["profile.html", false], ["admin.html", false]]) {
    test(`static/${f} ${want ? "has" : "lacks"} the kiosk head script`, () => {
      assert.strictEqual(typeof snippet, "string");
      const src = fs.readFileSync(path.join(staticDir, f), "utf8");
      assert.strictEqual(src.includes(snippet), want);
    });
  }
}
