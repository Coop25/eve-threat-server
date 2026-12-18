// Draws static/apple-touch-icon.png (180×180), the Home Screen icon, from the
// same shapes as static/favicon.svg. No dependencies: a small rasteriser with
// 4×4 supersampling and a hand-written PNG encoder. iOS rounds the corners
// itself, so the background fills the whole square.
//
//   node scripts/make-touch-icon.cjs
const fs = require("node:fs");
const path = require("node:path");
const zlib = require("node:zlib");

const SIZE = 180;
const SS = 4; // samples per pixel side
const BG = [0x0a, 0x0e, 0x13];
const ACCENT = [0x52, 0xc4, 0xe2];
const BLIP = [0xff, 0x6a, 0x5f];
const SWEEP_END = [54.6, 21.4];

/** Distance from p to the segment a-b. */
function segDist(px, py, ax, ay, bx, by) {
  const dx = bx - ax, dy = by - ay;
  const t = Math.max(0, Math.min(1, ((px - ax) * dx + (py - ay) * dy) / (dx * dx + dy * dy)));
  return Math.hypot(px - (ax + t * dx), py - (ay + t * dy));
}

/** Layers in favicon order, each [colour, alpha, hit(x, y)] in 64-unit coordinates. */
const layers = [
  [ACCENT, 0.28, (x, y) => {
    // The sweep sector: from straight up, clockwise to the sweep line, radius 25.
    const r = Math.hypot(x - 32, y - 32);
    if (r > 25) return false;
    const a = Math.atan2(x - 32, 32 - y); // 0 = up, clockwise positive
    const end = Math.atan2(SWEEP_END[0] - 32, 32 - SWEEP_END[1]);
    return a >= 0 && a <= end;
  }],
  [ACCENT, 1, (x, y) => Math.abs(Math.hypot(x - 32, y - 32) - 25) <= 2],
  [ACCENT, 0.6, (x, y) => Math.abs(Math.hypot(x - 32, y - 32) - 13) <= 1.5],
  [ACCENT, 0.35, (x, y) => (Math.abs(x - 32) <= 1 && y >= 7 && y <= 57) || (Math.abs(y - 32) <= 1 && x >= 7 && x <= 57)],
  [ACCENT, 1, (x, y) => segDist(x, y, 32, 32, SWEEP_END[0], SWEEP_END[1]) <= 1.75],
  [BLIP, 1, (x, y) => Math.hypot(x - 43, y - 18) <= 6],
];

function render() {
  const rows = Buffer.alloc(SIZE * (SIZE * 3 + 1));
  for (let py = 0; py < SIZE; py++) {
    const row = py * (SIZE * 3 + 1);
    rows[row] = 0; // filter: none
    for (let px = 0; px < SIZE; px++) {
      const sum = [0, 0, 0];
      for (let sy = 0; sy < SS; sy++) {
        for (let sx = 0; sx < SS; sx++) {
          const x = ((px + (sx + 0.5) / SS) * 64) / SIZE;
          const y = ((py + (sy + 0.5) / SS) * 64) / SIZE;
          const c = [...BG];
          for (const [col, a, hit] of layers) {
            if (!hit(x, y)) continue;
            for (let i = 0; i < 3; i++) c[i] = c[i] * (1 - a) + col[i] * a;
          }
          for (let i = 0; i < 3; i++) sum[i] += c[i];
        }
      }
      for (let i = 0; i < 3; i++) rows[row + 1 + px * 3 + i] = Math.round(sum[i] / (SS * SS));
    }
  }
  return rows;
}

const CRC_TABLE = Array.from({ length: 256 }, (_, n) => {
  let c = n;
  for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  return c >>> 0;
});

function crc32(buf) {
  let c = 0xffffffff;
  for (const b of buf) c = CRC_TABLE[(c ^ b) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function chunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const body = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(body));
  return Buffer.concat([len, body, crc]);
}

const ihdr = Buffer.alloc(13);
ihdr.writeUInt32BE(SIZE, 0);
ihdr.writeUInt32BE(SIZE, 4);
ihdr[8] = 8; // bit depth
ihdr[9] = 2; // truecolour RGB
const png = Buffer.concat([
  Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
  chunk("IHDR", ihdr),
  chunk("IDAT", zlib.deflateSync(render(), { level: 9 })),
  chunk("IEND", Buffer.alloc(0)),
]);
const out = path.join(__dirname, "..", "static", "apple-touch-icon.png");
fs.writeFileSync(out, png);
console.log("wrote " + out + " (" + png.length + " bytes)");
