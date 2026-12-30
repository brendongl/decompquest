/* Small pixel scenes for the setup screens, drawn with the fighters from fight.js.
   They are decoration: no real work is shown, so they never carry numbers or claims. */
'use strict';
(() => {
const { drawHero, breed, blend, POSE, HEROES, STAGES, GREEN, DARK } = DQ.fight.parts;
const calm = matchMedia('(prefers-reduced-motion: reduce)');
const beast = breed({ id: 'welcome', function: 'welcome', size: 700 }, false);
const CHEER = { lean: 0, up: 0, dx: 0, fa: [120, 150], ba: [-120, -150], fl: [14, 2], bl: [-14, -4] }, HOP = { ...CHEER, up: 5, fa: [135, 165], ba: [-135, -165] };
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
  const K = Math.max(1.4, h / 105), W = w / K, H = h / K, ground = Math.round(H - 14), kind = cv.dataset.scene, look = STAGES[0], t = calm.matches ? 0 : now;
  const c = cv.getContext('2d'); c.setTransform(dpr * K, 0, 0, dpr * K, 0, 0); c.imageSmoothingEnabled = false;
  if (kind === 'ask') { c.setTransform(1, 0, 0, 1, 0, 0); c.clearRect(0, 0, cv.width, cv.height); const z = h / 66; c.setTransform(dpr * z, 0, 0, dpr * z, 0, 0); c.fillStyle = '#0006'; c.fillRect(w / z / 2 - 15, h / z - 7, 32, 3); drawHero(c, Math.round(w / z / 2), Math.round(h / z - 5), blend(POSE.rest, POSE.idle, .5 - .5 * Math.cos(t / 900)), HEROES[0], t); return; }
  const sky = c.createLinearGradient(0, 0, 0, ground); sky.addColorStop(0, look[0]); sky.addColorStop(1, look[1]); c.fillStyle = sky; c.fillRect(0, 0, W, H);
  const lit = { fight: 4, run: 2, ready: 4, win: 9 }[kind] ?? 3, drift = kind === 'run' ? t / 40 % 260 : 0;
  for (let i = 0, x = -drift; x < W; i++, x += 24 + i % 3 * 8 + 6) tower(c, Math.round(x), ground, 24 + i % 3 * 8, Math.min(ground - 16, 26 + i * 37 % 38), look, lit);
  c.fillStyle = look[4]; c.fillRect(0, ground, W, H - ground); c.fillStyle = look[5]; c.fillRect(0, ground, W, 1);
  const steps = LOOP[kind] || LOOP.ready, each = kind === 'run' ? 110 : kind === 'fight' ? 260 : 900, at = t / each, pose = kind === 'win' ? blend(CHEER, HOP, calm.matches ? 0 : Math.abs(Math.sin(t / 240))) : blend(POSE[steps[Math.floor(at) % steps.length]], POSE[steps[(Math.floor(at) + 1) % steps.length]], at % 1);
  const mid = Math.round(W / 2), bob = Math.sin(t / 260) * 1.5;
  const z = W < 175 ? 4 : 5, wide = 34 + 12 * z, side = Math.max(16, Math.round((W - wide) / 2)); // both always fit in the picture
  if (kind === 'fight') creature(c, beast, side + 26, ground, z, .25 + .5 * (.5 - .5 * Math.cos(t / 2600)), bob);
  if (kind === 'ready') creature(c, small, mid + 26, ground, 5, 0, bob);
  if (kind === 'win') creature(c, beast, mid + 14, ground, 5, 1, Math.min(0, bob * 2));
  if (kind === 'win') for (let i = 0; i < 46; i++) { const x = (i * 53 + 11) % W, y = (i * 37 + (calm.matches ? 0 : now / (28 + i % 5 * 6))) % ground; c.fillStyle = ['#ffb547', '#7cf2c4', '#ff6fa8', '#6fa8ff'][i % 4]; c.fillRect(Math.round(x), Math.round(y), 2, 2); }
  drawHero(c, kind === 'run' ? mid : kind === 'fight' ? side : mid - 22, ground, pose, HEROES[0], t);
}
let last = 0;
function frame(now) { if (now - last > 40) { last = now; if (!document.hidden) document.querySelectorAll('canvas.pix').forEach(cv => paint(cv, now)); } requestAnimationFrame(frame); }
DQ.on('bind', () => document.querySelectorAll('canvas.pix').forEach(cv => paint(cv, performance.now())));
requestAnimationFrame(frame);
DQ.scene = kind => `<canvas class="pix" data-scene="${kind}" aria-hidden="true"></canvas>`;
})();
