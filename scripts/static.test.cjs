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
