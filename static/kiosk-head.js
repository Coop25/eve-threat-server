// @ts-check
// Loaded first in <head> on the kiosk pages (/, /map, /kills): puts the kiosk
// class on <html> before first paint, so the account chrome never flashes.
// Same rule as kioskFromSearch in common.js: a kiosk param that is not "0".
(function () {
  if (typeof document === "undefined" || !document.documentElement || typeof location === "undefined") return;
  const k = new URLSearchParams(location.search).get("kiosk");
  if (k !== null && k !== "0") document.documentElement.classList.add("kiosk");
})();
