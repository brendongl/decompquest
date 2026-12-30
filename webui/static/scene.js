/* Small pixel scenes for the setup screens, drawn with the fighters from fight.js.
   They are decoration: no real work is shown, so they never carry numbers or claims. */
'use strict';
(() => {
const { drawHero, breed, blend, POSE, HEROES, STAGES, GREEN, DARK } = DQ.fight.parts;
const calm = matchMedia('(prefers-reduced-motion: reduce)');
const beast = breed({ id: 'welcome', function: 'welcome', size: 700 }, false);
const CHEER = { lean: 0, up: 0, dx: 0, fa: [104, 150], ba: [-104, -150], fl: [14, 2], bl: [-14, -4] }, HOP = { ...CHEER, up: 5, fa: [112, 160], ba: [-112, -160] };
const CALM = { lean: 0, up: 0, dx: 0, fa: [22, 8], ba: [-22, -8], fl: [10, 2], bl: [-10, -2] };
const ASK = { wave: t => ({ ...CALM, fa: [105, 150 + 22 * Math.sin(t / 170)] }), cheer: t => ({ ...CHEER, up: calm.matches ? 0 : 3 * Math.abs(Math.sin(t / 300)) }) };
const small = breed({ id: 'little', function: 'little', size: 60 }, false);
// what each screen shows: the hero's moves, and how much of the creature is rebuilt (0 to 1)
const LOOP = { fight: ['idle', 'wind', 'jab', 'cross', 'idle', 'wind', 'kick', 'idle'], run: ['runA', 'runB', 'runC', 'runB'], ready: ['idle', 'low'], win: ['win', 'win', 'idle', 'win'] };

function tower(c, x, ground, w, h, look, on) {
  c.fillStyle = look[2]; c.fillRect(x, ground - h, w, h);
  for (let y = ground - h + 4, r = 0; y < ground - 6; y += 6, r++) for (let i = x + 3, k = 0; i < x + w - 4; i += 6, k++) { c.fillStyle = (r * 7 + k * 5 + x) % 11 < on ? GREEN[2] : look[3]; c.fillRect(i, y, 3, 3); }
}
function creature(c, b, x, ground, z, done, bob) {
  const y = Math.round(ground - b.rows * z + bob), green = Math.round(b.cells.length * done);
  c.fillStyle = DARK; for (const s of b.cells) c.fillRect(x + s.x * z - 1, y + s.y * z - 1, z + 2, z + 2);
  b.cells.forEach((s, i) => { c.fillStyle = s.eye ? '#fff' : i < green ? GREEN[s.tone] : b.shade[s.tone]; c.fillRect(x + s.x * z, y + s.y * z, z - 1, z - 1); if (s.eye) { c.fillStyle = DARK; c.fillRect(x + s.x * z, y + s.y * z + 1, 2, 2); } });
}
function paint(cv, now) {
  const w = cv.clientWidth, h = cv.clientHeight; if (!w || !h) return;
  const dpr = Math.min(2, devicePixelRatio || 1); if (cv.width !== Math.round(w * dpr)) { cv.width = Math.round(w * dpr); cv.height = Math.round(h * dpr); }
  const K = Math.max(1.4, h / (cv.dataset.scene === 'fight' ? 88 : 105)), W = w / K, H = h / K, ground = Math.round(H - 14), kind = cv.dataset.scene, look = STAGES[0], t = calm.matches ? 0 : now;
  const c = cv.getContext('2d'); c.setTransform(dpr * K, 0, 0, dpr * K, 0, 0); c.imageSmoothingEnabled = false;
  if (kind === 'ask') { c.setTransform(1, 0, 0, 1, 0, 0); c.clearRect(0, 0, cv.width, cv.height); const z = h / 66; c.setTransform(dpr * z, 0, 0, dpr * z, 0, 0); c.fillStyle = '#0006'; c.fillRect(w / z / 2 - 15, h / z - 7, 32, 3); drawHero(c, Math.round(w / z / 2), Math.round(h / z - 5), ASK[cv.dataset.pose] ? ASK[cv.dataset.pose](t) : blend(CALM, { ...CALM, up: -1 }, .5 - .5 * Math.cos(t / 700)), HEROES[0], t, front(HEROES[0]).bind(c)); return; }
  const sky = c.createLinearGradient(0, 0, 0, ground); sky.addColorStop(0, look[0]); sky.addColorStop(1, look[1]); c.fillStyle = sky; c.fillRect(0, 0, W, H);
  const lit = { fight: 4, run: 2, ready: 4, win: 9 }[kind] ?? 3, drift = kind === 'run' ? t / 40 % 260 : 0;
  for (let i = 0, x = -drift; x < W; i++, x += 24 + i % 3 * 8 + 6) if (kind !== 'fight') tower(c, Math.round(x), ground, 24 + i % 3 * 8, Math.min(ground - 16, 26 + i * 37 % 38), look, lit);
  c.fillStyle = look[4]; c.fillRect(0, ground, W, H - ground); c.fillStyle = look[5]; c.fillRect(0, ground, W, 1);
  const steps = LOOP[kind] || LOOP.ready, each = kind === 'run' ? 110 : kind === 'fight' ? 260 : 900, at = t / each, pose = kind === 'win' ? blend(CHEER, HOP, calm.matches ? 0 : Math.abs(Math.sin(t / 240))) : blend(POSE[steps[Math.floor(at) % steps.length]], POSE[steps[(Math.floor(at) + 1) % steps.length]], at % 1);
  const mid = Math.round(W / 2), bob = Math.sin(t / 260) * 1.5;
  const built = kind === 'fight' ? world(c, W, Math.round(H - 14), t) : 0;
  if (kind === 'ready') creature(c, small, mid + 26, ground, 5, 0, bob);
  if (kind === 'win') creature(c, beast, mid + 14, ground, 5, 1, Math.min(0, bob * 2));
  if (kind === 'win') for (let i = 0; i < 46; i++) { const x = (i * 53 + 11) % W, y = (i * 37 + (calm.matches ? 0 : now / (28 + i % 5 * 6))) % ground; c.fillStyle = ['#ffb547', '#7cf2c4', '#ff6fa8', '#6fa8ff'][i % 4]; c.fillRect(Math.round(x), Math.round(y), 2, 2); }
  if (kind === 'fight') { c.save(); c.translate(Math.round(W * .3), ground + 6); c.scale(1.4, 1.4); drawHero(c, 0, 0, built >= 1 ? ASK.cheer(t) : ASK.wave(t), HEROES[0], t, front(HEROES[0]).bind(c)); c.restore(); return; }
  drawHero(c, kind === 'run' ? mid : mid - 22, ground, pose, HEROES[0], t, kind === 'win' ? front(HEROES[0]).bind(c) : undefined);
}
// Seen from the front, so the fighter looks at the player.
const front = look => function (x, y) { const px = (col, a, b, w, h) => { this.fillStyle = col; this.fillRect(Math.round(x + a), Math.round(y + b), w, h); }; px(DARK, -6, -6, 13, 12); px(look.skin, -5, -4, 11, 9); px(look.hair, -5, -6, 11, 4); px(look.band, -5, -2, 11, 2); px(DARK, -3, 0, 2, 2); px(DARK, 2, 0, 2, 2); px('#b3475f', -1, 3, 3, 1); px(look.band, -9, -2, 4, 2); };

/* The welcome picture: a little game world that comes back block by block. Drawn here, not taken from a game. */
const WORLD = (x, y, cols) => { // y counts up from the ground; returns a colour or nothing
  const c = x - Math.round(cols * .62), a = Math.abs(c), sun = Math.hypot(x - cols + 4, y - 16), tree = Math.hypot(x - 3, y - 6);
  if (y < 0) return y === -1 ? '#7cf2c4' : (x + y) % 3 ? '#8a5a3c' : '#6f4530';
  if (a >= 4 && a <= 6 && y <= 9) return y === 9 ? (a === 5 ? '' : '#c9cdf0') : a === 5 && y === 6 ? '#ffb547' : y % 3 === 2 ? '#7f86b8' : '#9aa0c8';
  if (a === 5 && y >= 10 && y <= 12) return '#6b4a2f'; if (a === 5 + (c > 0 ? 1 : -1) && y >= 11 && y <= 12) return '#ff6fa8';
  if (a <= 3 && y <= 6) return y === 6 ? (a % 2 ? '#c9cdf0' : '') : a <= 1 && y <= 2 ? '#6b4a2f' : y % 3 === 2 ? '#7f86b8' : '#b4b9de';
  if (x === 3 && y <= 3) return '#8a5a3c'; if (tree < 3) return (x + y) % 4 ? '#2f9f7c' : '#7cf2c4';
  if (sun < 2.6) return '#ffb547'; if (y === 14 && x > 4 && x < 10 || y === 15 && x > 5 && x < 9) return '#eef0ff';
  return '';
};
const luck = (x, y) => { const n = Math.sin(x * 127.1 + y * 311.7) * 43758.5453; return n - Math.floor(n); };
function world(c, W, ground, t) {
  const z = 5, cols = Math.ceil(W / z), at = calm.matches ? .62 : Math.min(1, .3 + (t % 13000) / 10000 * .8);
  for (let y = -3; y < Math.floor(ground / z); y++) for (let x = 0; x < cols; x++) {
    const col = WORLD(x, y, cols); if (!col) continue;
    const when = x / cols * .55 + luck(x, y) * .45, px = x * z, py = ground - (y + 1) * z, fresh = at - when;
    if (fresh < 0) { c.fillStyle = '#ffffff0b'; c.fillRect(px + 1, py + 1, z - 2, z - 2); continue; }
    c.fillStyle = fresh < .02 && !calm.matches ? '#ffffff' : col; c.fillRect(px, py, z, z);
  }
  return at;
}
let last = 0;
function frame(now) { if (now - last > 40) { last = now; if (!document.hidden) document.querySelectorAll('canvas.pix').forEach(cv => paint(cv, now)); } requestAnimationFrame(frame); }
DQ.on('bind', () => document.querySelectorAll('canvas.pix').forEach(cv => paint(cv, performance.now())));
requestAnimationFrame(frame);
DQ.scene = (kind, pose = '') => `<canvas class="pix" data-scene="${kind}" data-pose="${pose}" aria-hidden="true"></canvas>`;
})();
