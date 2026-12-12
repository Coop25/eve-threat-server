// Loads the browser scripts under static/ into a vm context with minimal DOM
// stubs, so tests can call the app's pure functions. Top-level function
// declarations become properties of the returned context.
const { readFileSync } = require("node:fs");
const { resolve } = require("node:path");
const vm = require("node:vm");

const staticDir = resolve(__dirname, "../static");

// appScriptPaths lists the scripts index.html loads, in order.
function appScriptPaths() {
  const html = readFileSync(resolve(staticDir, "index.html"), "utf8");
  const paths = [...html.matchAll(/<script src="\/static\/([^"?]+\.js)"/g)].map((m) => m[1]);
  if (paths.length === 0) throw new Error("index.html loads no app scripts");
  return paths.map((p) => resolve(staticDir, p));
}

// readAppSource returns every app script joined in load order.
function readAppSource() {
  return appScriptPaths().map((p) => readFileSync(p, "utf8")).join("\n");
}

// loadApp runs the app scripts against a stub DOM (a body that is not the main
// page, so no network or timers start) and returns the vm context.
function loadApp(overrides = {}) {
  const ctx = {
    document: { body: { dataset: {} }, getElementById: () => null, querySelectorAll: () => [], addEventListener() {} },
    window: {},
    navigator: {},
    console,
    ...overrides,
  };
  vm.createContext(ctx);
  for (const path of appScriptPaths()) {
    vm.runInContext(readFileSync(path, "utf8"), ctx, { filename: path });
  }
  return ctx;
}

// loadPage runs the named static scripts (e.g. ["common.js", "admin.js"]) in a
// stub-DOM vm context, like loadApp, and returns the context.
function loadPage(files, overrides = {}) {
  const ctx = {
    document: { body: { dataset: {} }, getElementById: () => null, querySelectorAll: () => [], addEventListener() {} },
    window: {},
    navigator: {},
    console,
    ...overrides,
  };
  vm.createContext(ctx);
  for (const f of files) {
    const path = resolve(staticDir, f);
    vm.runInContext(readFileSync(path, "utf8"), ctx, { filename: path });
  }
  return ctx;
}

module.exports = { appScriptPaths, readAppSource, loadApp, loadPage };
