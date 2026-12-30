/* Fight scene: every function the AI is rebuilding is a creature made of code squares.
   Rules, so the scene never claims more than happened:
   - a creature is one function; a bigger function is a bigger creature
   - a landed combo is one real check by the AI, and squares turn green by the match % it measured
   - all green = byte-for-byte match, creature beaten; it runs away when the AI gives up on it
   - the lit windows in the skyline (floor tiles, in a place from the game) are the functions of the same part
     of the game that are rebuilt
   Between checks the fighters only circle and guard. Replays are labelled. Registers with DQ (see dq.js).
   The characters and places come from the player's own copy of the game when the app can read them (api/art).
   Without them, or for people watching through a link, the scene draws its own. */
'use strict';
(() => {
const DARK = '#0c0d1c', GREEN = ['#7cf2c4', '#4fd3a2', '#2fae84'];
const FONT = '"JetBrains Mono", ui-monospace, monospace';
const HEROES = [
  { skin: '#e8b48c', shirt: '#7cf2c4', pants: '#29406b', glove: '#ffb547', band: '#ff6fa8', hair: '#3a2340' },
  { skin: '#8c5a3c', shirt: '#6fa8ff', pants: '#e4e6f5', glove: '#ff6fa8', band: '#ffb547', hair: '#15121f' },
  { skin: '#f0cba6', shirt: '#b18cff', pants: '#26313f', glove: '#7cf2c4', band: '#eef0ff', hair: '#b4532a' },
];
// sky top, sky bottom, far towers, near wall, floor, floor line
const STAGES = [
  ['#151233', '#4a2b63', '#221c46', '#191536', '#2b2450', '#4b3f7d'],
  ['#0b1c30', '#1f5563', '#143043', '#0f2434', '#1b3a48', '#33606b'],
  ['#1f1224', '#7a3a3f', '#331c30', '#251424', '#44263a', '#744352'],
  ['#0f1738', '#35509a', '#1a2450', '#131b3e', '#25305f', '#43549a'],
];
const BEASTS = [['#ff6fa8', '#d94b86', '#a93468'], ['#ff9a5a', '#dc7238', '#a84f22'], ['#b18cff', '#8b63e0', '#6443ae'], ['#ffd15c', '#dba932', '#a67b1c'], ['#ff7070', '#d64a52', '#a02f3c']];
const calm = matchMedia('(prefers-reduced-motion: reduce)');
const DONE = ['ready', 'sent', 'accepted'];

const hash = s => { let h = 2166136261; for (const c of String(s)) h = Math.imul(h ^ c.charCodeAt(0), 16777619); return h >>> 0; };
const dice = seed => () => { seed = seed + 0x6D2B79F5 | 0; let t = Math.imul(seed ^ seed >>> 15, 1 | seed); t = t + Math.imul(t ^ t >>> 7, 61 | t) ^ t; return ((t ^ t >>> 14) >>> 0) / 4294967296; };
const mix = (a, b, t) => a + (b - a) * t;
const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
const num = v => v.toLocaleString('en-US');
const pctWords = v => v >= 100 ? '100%' : v > 99 ? '99%' : Math.round(v) + '%';

/* ---------- the hero: a jointed figure drawn in whole pixels ---------- */
// Angles in degrees: 0 hangs down, 90 points at the enemy, 180 is straight up. a = arms, l = legs, f = front, b = back.
const POSE = {
  idle:   { lean: 8, up: 0, dx: 0, fa: [38, 138], ba: [18, 122], fl: [24, -8], bl: [-24, -38] },
  low:    { lean: 12, up: -2, dx: 0, fa: [42, 142], ba: [22, 126], fl: [34, -14], bl: [-26, -48] },
  wind:   { lean: -10, up: -1, dx: -3, fa: [20, 130], ba: [-50, 60], fl: [20, -10], bl: [-34, -44] },
  jab:    { lean: 16, up: 0, dx: 5, fa: [92, 92], ba: [10, 128], fl: [38, 0], bl: [-34, -40] },
  cross:  { lean: 26, up: -1, dx: 9, fa: [24, 140], ba: [96, 90], fl: [46, 2], bl: [-42, -48] },
  kick:   { lean: -24, up: 1, dx: 8, fa: [10, 120], ba: [-30, 70], fl: [98, 92], bl: [-6, -10] },
  duck:   { lean: 30, up: -7, dx: 2, fa: [30, 140], ba: [10, 120], fl: [70, -30], bl: [-20, -80] },
  upper:  { lean: -6, up: 9, dx: 9, fa: [160, 176], ba: [-20, 70], fl: [20, -40], bl: [-10, -50] },
  block:  { lean: -6, up: -1, dx: -4, fa: [62, 160], ba: [50, 158], fl: [18, -12], bl: [-30, -42] },
  win:    { lean: 0, up: 0, dx: 0, fa: [158, 178], ba: [-158, -178], fl: [12, 2], bl: [-12, -4] },
  rest:   { lean: 14, up: -15, dx: 0, fa: [42, 80], ba: [30, 74], fl: [84, 6], bl: [70, 0] },
  runA:   { lean: 18, up: 1, dx: 0, fa: [-40, 50], ba: [60, 140], fl: [52, 6], bl: [-30, -84] },
  runB:   { lean: 18, up: -1, dx: 0, fa: [10, 95], ba: [10, 95], fl: [4, -60], bl: [6, -4] },
  runC:   { lean: 18, up: 1, dx: 0, fa: [60, 140], ba: [-40, 50], fl: [-30, -84], bl: [52, 6] },
};
const blend = (a, b, t) => { const o = {}; for (const k in a) o[k] = Array.isArray(a[k]) ? a[k].map((v, i) => mix(v, b[k][i], t)) : mix(a[k], b[k], t); return o; };
const reach = (x, y, deg, len) => { const r = deg * Math.PI / 180; return [x + Math.sin(r) * len, y + Math.cos(r) * len]; };

function drawHero(c, x, ground, p, look, t, face) {
  const px = (color, a, b, w, h) => { c.fillStyle = color; c.fillRect(Math.round(a), Math.round(b), w, h); };
  const limb = (from, to, w, color) => {
    const n = Math.max(Math.abs(to[0] - from[0]), Math.abs(to[1] - from[1]), 1);
    for (let i = 0; i <= n; i++) px(color, mix(from[0], to[0], i / n) - w / 2, mix(from[1], to[1], i / n) - w / 2, w, w);
  };
  const hip = [x + p.dx, ground - 17 - p.up], neck = reach(hip[0], hip[1], 180 - p.lean, 13), head = reach(neck[0], neck[1], 180 - p.lean * .6, 5);
  const arm = a => { const s = [neck[0], neck[1] + 2], e = reach(...s, a[0], 6); return [s, e, reach(...e, a[1], 7)]; };
  const leg = a => { const k = reach(...hip, a[0], 8); return [hip, k, reach(...k, a[1], 9)]; };
  const ba = arm(p.ba), fa = arm(p.fa), bl = leg(p.bl), fl = leg(p.fl);
  for (const o of [2, 0]) { // the outline first, then the figure on top of it
    const k = col => o ? DARK : col;
    limb(ba[0], ba[1], 4 + o, k(look.shirt)); limb(ba[1], ba[2], 3 + o, k(look.skin)); limb(ba[2], ba[2], 6 + o, k(look.glove));
    for (const l of [bl, fl]) { limb(l[0], l[1], 5 + o, k(look.pants)); limb(l[1], l[2], 4 + o, k(look.pants)); px(k(look.glove), l[2][0] - 2 - o / 2, l[2][1] - 1 - o / 2, 7 + o, 3 + o); }
    limb(hip, neck, 8 + o, k(look.shirt));
    if (face) { if (!o) face(head[0], head[1]); } else px(k(look.skin), head[0] - 4 - o / 2, head[1] - 4 - o / 2, 9 + o, 9 + o);
    if (!o && !face) {
      px(look.hair, head[0] - 5, head[1] - 6, 9, 4); px(look.hair, head[0] - 5, head[1] - 3, 3, 5);
      px(look.band, head[0] - 5, head[1] - 2, 10, 2); px(DARK, head[0] + 2, head[1] + 1, 2, 2);
      const wave = Math.sin(t / 140) * 1.5; px(look.band, head[0] - 9, head[1] - 2 + wave, 5, 2); px(look.band, head[0] - 12, head[1] - wave, 4, 2);
      px('#0c0d1c55', hip[0] - 4, hip[1] - 3, 8, 2);
    }
    limb(fa[0], fa[1], 4 + o, k(look.shirt)); limb(fa[1], fa[2], 3 + o, k(look.skin)); limb(fa[2], fa[2], 6 + o, k(look.glove));
  }
}

/* ---------- creatures: symmetric bodies grown from the function's own name ---------- */
function breed(piece, boss) {
  const r = dice(hash(piece.function || piece.id)), half = clamp(Math.round(2.6 + Math.sqrt(piece.size || 60) / 7), 3, boss ? 9 : 7);
  const rows = clamp(half + 2 + Math.floor(r() * 3), 5, 12), w = half * 2, cells = [], shade = BEASTS[Math.floor(r() * BEASTS.length)];
  const grid = Array.from({ length: rows }, () => Array(half).fill(0));
  for (let y = 0; y < rows; y++) for (let x = 0; x < half; x++) {
    const dx = (half - x - .5) / half, dy = (y - rows * .45) / (rows * .55), d = dx * dx + dy * dy;
    if (y < rows - 1 ? d < .72 || d < 1.15 && r() < .55 : (half - x) % 3 === 1 + (half > 4 ? 0 : 1)) grid[y][x] = 1; // last row: feet
  }
  if (boss) { grid[0][0] = grid[0][1] = grid[1][1] = 1; } else if (r() < .5) grid[0][Math.floor(r() * half)] = 1;
  const ey = Math.max(1, Math.round(rows * .36)), ex = Math.max(0, half - 2 - Math.floor(r() * (half - 3)));
  grid[ey][ex] = 2;
  for (let y = 0; y < rows; y++) for (let x = 0; x < w; x++) { const k = grid[y][x < half ? x : w - 1 - x]; if (k) cells.push({ x, y, eye: k === 2, tone: Math.floor(r() * 3), order: x + r() * 3.5 }); }
  cells.sort((a, b) => a.order - b.order); // the side facing the hero is rebuilt first
  return { cells, w, rows, size: boss ? 5 : 4, shade };
}

/* ---------- characters and places from the player's own disc ---------- */
const art = {};
function artOf(id) { // asks once per game, and again later when the game was not ready yet
  if (!id || !S.canControl) return null;
  const a = art[id] = art[id] || { at: -1e9 };
  if (!a.set && !a.busy && performance.now() - a.at > 120000) {
    a.busy = true; a.at = performance.now();
    const q = '?p=' + encodeURIComponent(id);
    fetch('api/art' + q).then(r => r.ok ? r.json() : null).then(set => set && new Promise((ok, no) => {
      const img = new Image(); img.onload = () => ok({ set, img }); img.onerror = no; img.src = 'api/art/sheet' + q;
    })).then(got => { if (got) { Object.assign(a, got); sky = null; } }).catch(() => {}).finally(() => { a.busy = false; });
  }
  return a.set ? a : null;
}
const BIG = 900; // bytes: a function this large sends in one of the game's bosses
function cast(f) { // who plays this fight
  if (f.cast) return f.cast;
  const a = artOf(f.piece.project); if (!a) return null;
  const { heroes, enemies, bosses } = a.set, pick = l => l.length ? l[hash(f.piece.function || f.id) % l.length] : null;
  const size = f.piece.size || 0, big = f.boss || size >= BIG, foe = big && pick(bosses) || pick(enemies) || pick(bosses);
  const grow = !foe || bosses.includes(foe) ? 1 : size < 120 ? 1 : size < 400 ? 1.5 : 2;
  return f.cast = { a, hero: heroes.length ? heroes[f.look % heroes.length] : null, foe, grow, cells: foe && squaresOf(a, foe) };
}
// The squares that turn green lie over the creature's own shape.
function squaresOf(a, foe) {
  if (foe.squares) return foe.squares;
  const z = Math.max(1, Math.round(4 / foe.scale)), seen = new Map(), cv = document.createElement('canvas'), c = cv.getContext('2d', { willReadFrequently: true });
  for (const [x, y, w, h, ax, ay] of foe.frames.idle) {
    cv.width = w; cv.height = h; c.drawImage(a.img, x, y, w, h, 0, 0, w, h);
    const d = c.getImageData(0, 0, w, h).data;
    for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) if (d[(j * w + i) * 4 + 3] > 128) { const k = Math.floor((ax + i) / z) + ',' + Math.floor((ay + j) / z); seen.set(k, (seen.get(k) || 0) + 1); }
  }
  const list = [...seen].filter(([, n]) => n > z * z * .3).map(([k]) => { const [x, y] = k.split(',').map(Number), r = hash(k); return { x: x * z, y: y * z, tone: r % 3, order: x + r % 1000 / 1000 * 5 }; });
  list.sort((p, q) => p.order - q.order); // the side facing the hero is rebuilt first
  return foe.squares = { list, z };
}
const paper = document.createElement('canvas');
function stamp(c, a, frame, scale, x, y, o = {}) { // one picture, standing with its feet at x, y
  const [sx, sy, w, h, ax, ay] = frame, p = paper.getContext('2d');
  let from = a.img, fx = sx, fy = sy;
  if (o.green || o.white) {
    paper.width = w; paper.height = h; p.drawImage(a.img, sx, sy, w, h, 0, 0, w, h); p.globalCompositeOperation = 'source-atop';
    if (o.white) { p.fillStyle = '#fff'; p.fillRect(0, 0, w, h); } else {
      const { list, z } = o.cells, gap = z > 2 ? 1 : 0; p.globalAlpha = .86;
      for (let i = 0; i < o.green; i++) { p.fillStyle = GREEN[list[i].tone]; p.fillRect(list[i].x - ax, list[i].y - ay, z - gap, z - gap); }
    }
    from = paper; fx = fy = 0;
  }
  c.save(); c.translate(x, y); if (o.turn) c.rotate(o.turn * Math.PI / 180); c.scale(o.flip ? -scale : scale, scale); c.globalAlpha = o.alpha ?? 1;
  c.imageSmoothingEnabled = !!o.smooth; c.imageSmoothingQuality = 'high'; c.drawImage(from, fx, fy, w, h, ax, ay, w, h); c.restore();
}
// Which of the game's own moves stands for each step of a combo, and how much of it is played.
const MOVES = { wind: ['slash', 0, .2], jab: ['slash', .2, 1], cross: ['stab', 0, 1], kick: ['spin', 0, 1], duck: ['duck', 0, 1], upper: ['spin', 0, 1], win: ['win', 0, 2.5], rest: ['rest', 0, 1] };
function drawLead(c, x, y, f, pose, t) {
  const cs = f && cast(f), a = cs ? cs.a : artOf((project() || {}).id), h = cs ? cs.hero : a && a.set.heroes[0];
  if (!h) return drawHero(c, x, y, pose, HEROES[f ? f.look % HEROES.length : 0], t);
  if (h.head) return drawHero(c, x, y, pose, { ...HEROES[0], ...h.look }, t, (hx, hy) => stamp(c, a, h.head, h.scale, hx + 1, hy + h.head[3] * h.scale / 2 - 3, { flip: h.flip, smooth: h.smooth }));
  const m = f && f.moves[0], name = f ? m ? m.name : f.running ? 'run' : 'idle' : 'rest', move = MOVES[name], list = h.frames[move ? move[0] : name] || h.frames.idle;
  const part = m && move ? mix(move[1], move[2], clamp((f.clock || 0) / m.ms, 0, .999)) : 0;
  const i = name === 'run' ? Math.floor(t / 95) % list.length : Math.min(list.length - 1, Math.floor(part * list.length));
  const still = Object.keys(h.frames).length === 1; // one picture only: it moves like a paper figure
  stamp(c, a, list[i], h.scale, x + pose.dx * (still ? 2 : 1), y - (still ? Math.max(0, pose.up) : name === 'upper' ? pose.up : 0), { turn: still ? pose.lean * .5 : 0, flip: h.flip, smooth: h.smooth });
}
function foeScale(f) { // as big as the function asks for, as long as it fits the stage
  const { foe, grow } = f.cast, [, , w, h] = foe.frames.idle[0], s = foe.scale * grow, fit = Math.min(1, (ground - 24) / (h * s), slotWidth() * .62 / (w * s));
  return s * fit;
}
function drawFoe(c, f) {
  const { a, foe, cells } = f.cast, s = foeScale(f), b = enemyBox(f), at = place(f), dead = f.mode === 'beaten', fled = f.mode === 'fled', since = scene.t - (f.endAt || 0);
  if (dead && (!foe.frames.dead || since > 700)) return;
  const hurt = scene.t - (f.hurtAt ?? -1e9) < 320 && foe.frames.hurt, hit = f.attack && scene.t - f.attack < 420 && foe.frames.attack, list = dead ? foe.frames.dead : hurt || hit || foe.frames.idle;
  const age = dead ? since / 700 : hurt ? (scene.t - f.hurtAt) / 320 : hit ? (scene.t - f.attack) / 420 : 0;
  const i = dead || hurt || hit ? Math.min(list.length - 1, Math.floor(age * list.length)) : calm.matches ? 0 : Math.floor((scene.t + f.seed) / (list.length > 6 ? 90 : 170)) % list.length;
  const bob = calm.matches ? 0 : fled ? -Math.abs(Math.sin(scene.t / 70)) * 9 : foe.fly ? Math.sin((scene.t + f.seed * 9) / 300) * 3 : 0;
  const lunge = f.attack ? Math.sin(clamp((scene.t - f.attack) / 420, 0, 1) * Math.PI) * -13 : 0, x = Math.round(b.left + b.w / 2 + lunge + f.squash * 5), y = Math.round(at.y - (foe.fly || 0) + bob);
  c.fillStyle = '#0006'; c.fillRect(Math.round(x - b.w * .35), at.y - 1, Math.round(b.w * .7), 3);
  stamp(c, a, list[i], s, x, y, { white: f.white > 0 && !dead, green: Math.round(cells.list.length * (dead ? 1 : f.shown / 100)), cells, flip: fled !== !!foe.flip, smooth: foe.smooth, alpha: dead ? 1 - age : 1 });
  if (f.boss && !dead) { c.fillStyle = '#ffd15c'; const y0 = Math.round(b.y - 4 + bob); c.fillRect(x - 8, y0 - 4, 16, 4); for (const d of [-8, -2, 4]) c.fillRect(x + d, y0 - 8, 4, 4); }
}

/* ---------- state shared by both views ---------- */
const scene = { list: [], seen: {}, cam: 0, camTo: 0, bits: [], pops: [], shake: 0, stop: 0, replay: null, t: 0 };
let box = null, canvas = null, view = null, last = 0, sky = null, squares = null;

const project = () => { const l = S.live || {}; return S.projects.find(p => p.selected && p.id === l.project) || S.projects.find(p => p.selected && p.enabled) || S.projects.find(p => p.selected); };
const games = () => S.projects.filter(p => p.selected && (p.working || S.pieces.some(x => x.status === 'working' && x.project === p.id)));
const nameOf = id => (S.projects.find(p => p.id === id) || {}).game || '';
const mapOf = p => { const g = p && DQ.map && DQ.map.store[p.id]; return g && g.m ? g : null; };
const markFor = (g, id) => g && g.m.marks.find(k => k.p === id);

// The part of the game the fights are in: where the newest working piece is, else where the last one was.
function area() {
  const piece = (scene.list[scene.list.length - 1] || {}).piece, p = piece ? S.projects.find(x => x.id === piece.project) : project(), g = mapOf(p);
  if (!g) return null;
  const mark = piece && markFor(g, piece.id), units = scene.units = scene.units || {};
  if (mark) units[p.id] = g.m.unitOf[mark.i];
  const u = g.m.units[units[p.id]] ? units[p.id] : 0;
  return { g, u, unit: g.m.units[u] };
}
function rebuilt(m, i) { const k = m.markAt.get(i); return m.match[i] === 100 || !!k && ['rebuilt', 'sent', 'accepted'].includes(k.s); }

function addFight(piece, hits) {
  const g = mapOf(S.projects.find(p => p.id === piece.project)), mark = markFor(g, piece.id);
  const boss = !!mark && g.m.units[g.m.unitOf[mark.i]].from === mark.i && piece.size > 200;
  const used = scene.list.map(f => f.look), look = [0, 1, 2, 3].find(k => !used.includes(k)) ?? scene.list.length % 4;
  const f = { id: piece.id, piece, boss, look, beast: breed(piece, boss), pct: 0, shown: 0, hits: 0, come: 1, moves: [], pose: POSE.idle, from: POSE.idle, squash: 0, flash: 0, white: 0, mode: 'fight', born: scene.t, seed: hash(piece.id) % 1000 };
  if (hits) { f.hits = hits.n; f.pct = f.shown = Math.floor(hits.best); }
  else if (piece.match > 0) f.pct = f.shown = Math.floor(piece.match); // the words say how much is right, so the squares must too
  scene.list.push(f);
  return f;
}
const play = (f, ...steps) => { for (const [pose, ms, on] of steps) f.moves.push({ name: pose, pose: POSE[pose], ms: cast(f) && f.cast.hero && !f.cast.hero.head && MOVES[pose] ? ms * 1.9 : ms, on }); }; // a sword swing needs a little longer than a punch

function land(f, power) { // a blow arrives
  f.squash = power; f.white = 90; f.hurtAt = scene.t; scene.stop = power > 1 ? 90 : 45;
  if (!calm.matches) scene.shake = Math.max(scene.shake, power * 2);
  const at = enemyBox(f);
  for (let i = 0; i < 5 * power; i++) scene.bits.push({ x: at.x, y: at.y + at.h * .45, vx: 40 + Math.random() * 90, vy: -60 + Math.random() * 90, life: 260, c: i % 2 ? '#fff' : '#ffb547', z: 2 });
}
const pop = (f, text, color) => scene.pops.push({ f, text, color, at: scene.t });

function check(f, pct, better) { // one real check came back
  const before = f.pct;
  play(f, ['wind', 110], ['jab', 90, () => land(f, 1)], ['idle', 70], ['cross', 100, () => land(f, 1)], ['idle', 60]);
  if (!better) { play(f, ['wind', 90], ['jab', 90, () => { pop(f, pctWords(pct), '#c9cdf0'); }], ['block', 260], ['idle', 120]); return; }
  f.pct = pct;
  play(f, ['duck', 130], ['kick', 130, () => { land(f, 2); f.shown = pct; pop(f, before ? `${pctWords(before)} to ${pctWords(pct)}` : pctWords(pct), '#7cf2c4'); }], ['idle', 200]);
}
function beat(f) {
  f.pct = 100; f.mode = 'ending';
  play(f, ['wind', 140], ['cross', 90, () => land(f, 1)], ['duck', 180], ['upper', 160, () => {
    f.shown = 100; land(f, 3); burst(f); f.mode = 'beaten'; f.endAt = scene.t; pop(f, 'Rebuilt!', '#7cf2c4');
  }], ['idle', 260], ['win', 1500]);
}
function flee(f) {
  f.mode = 'ending';
  play(f, ['block', 260, () => { f.mode = 'fled'; f.endAt = scene.t; pop(f, f.pct ? `Got away at ${pctWords(f.pct)}` : 'Got away', '#ffb547'); }], ['idle', 1500]);
}
function burst(f) { // its squares fly up to become a lit window
  const at = enemyBox(f), own = cast(f) && f.cast.foe, z = own ? 4 : f.beast.size;
  if (own) {
    const { list, z: side } = f.cast.cells, s = foeScale(f), mid = at.left + at.w / 2, foot = at.y + at.h, every = Math.ceil(list.length / 160);
    list.forEach((q, i) => { if (i % every === 0) scene.bits.push({ x: mid + q.x * s, y: foot + q.y * s, vx: -50 + Math.random() * 170, vy: -150 + Math.random() * 90, life: 1100, c: GREEN[q.tone], z: Math.max(2, Math.round(side * s) - 1), home: true }); });
  } else for (const s of f.beast.cells) scene.bits.push({ x: at.left + s.x * z, y: at.y + s.y * z, vx: -50 + Math.random() * 170, vy: -150 + Math.random() * 90, life: 1100, c: GREEN[s.tone], z: z - 1, home: true });
  while (scene.bits.length > 420) scene.bits.shift();
}

// Compare the newest answer from the app with what is on stage.
function sync() {
  if (!S || !S.pieces) return;
  const on = !S.shift || S.shift.active, working = on ? S.pieces.filter(x => x.status === 'working' && (S.projects.find(p => p.id === x.project) || {}).enabled !== false).reverse() : [], hits = S.fights || {};
  if (scene.replay && scene.auto && working.length) { scene.replay = null; scene.auto = false; scene.list = []; } // live work always comes first
  if (scene.replay) return;
  scene.list = scene.list.filter(f => f.mode !== 'fight' || on && (S.projects.find(p => p.id === f.piece.project) || {}).enabled !== false); // paused: the fighter rests, the piece waits
  for (const piece of working) {
    const h = hits[piece.id]; let f = scene.list.find(x => x.id === piece.id);
    if (!f) { f = addFight(piece, h); continue; }
    f.piece = piece;
    if (h && h.n > f.hits) { const better = Math.floor(h.best) > f.pct; f.hits = h.n; if (h.best < 100) check(f, better ? Math.floor(h.best) : h.m, better); }
  }
  for (const f of scene.list) {
    if (f.mode !== 'fight' || working.some(x => x.id === f.id)) continue;
    const now = S.pieces.find(x => x.id === f.id);
    if (now) f.piece = now;
    if (now && DONE.includes(now.status)) beat(f);
    else { if (now) f.pct = Math.floor(Math.max(f.pct, now.bestMatch || now.match || 0)); f.shown = f.pct; flee(f); }
  }
}

/* ---------- replay of finished work ---------- */
const finished = () => S.pieces.filter(x => DONE.includes(x.status));
DQ.actions.fightreplay = () => {
  if (scene.replay && !scene.auto) { scene.replay = null; scene.list = []; sync(); words(); return; }
  scene.auto = false;
  scene.queue = finished().slice(0, 12).reverse(); scene.list = [];
  nextReplay(); words();
};
function nextReplay() {
  const piece = scene.replay = (scene.queue || []).shift() || null;
  if (!piece) { scene.list = []; scene.auto = false; scene.idle = 0; sync(); words(); return; }
  sky = null;
  const f = addFight(piece);
  play(f, ['idle', 900]); beat(f); words();
}

/* ---------- drawing ---------- */
let W = 0, H = 0, K = 2, ground = 0;
const slotWidth = () => W / clamp(scene.list.length, 1, room());
const room = () => Math.max(1, Math.floor(W / 94));
// With every game paused the fighter rests too, even while the shift itself is still on.
const awake = () => S.shift.active && (!(S.projects || []).some(x => x.selected) || S.projects.some(x => x.selected && x.enabled));
const shownFights = () => scene.list.slice(0, room());
function place(f) { const list = shownFights(), i = list.indexOf(f), w = slotWidth(); return { x: Math.round(w * (i + .5)), y: ground + (i % 2 ? 7 : 0), i }; }
function enemyBox(f) {
  const at = place(f), z = f.beast.size, own = cast(f) && f.cast.foe, s = own && foeScale(f);
  const w = own ? own.frames.idle[0][2] * s : f.beast.w * z, h = own ? own.frames.idle[0][3] * s + (own.fly || 0) : f.beast.rows * z;
  let left = at.x + 6 + f.come * 90, top = at.y - h;
  if (f.mode === 'fled') left += (scene.t - f.endAt) * .13;
  return { left, x: left + 2, y: top, w, h };
}

function drawSky() {
  const a = area(), own = artOf(a ? a.g.view.id : (project() || {}).id), key = [a ? [a.g.view.id, a.u, a.g.stamp] : 'none', W, H, !!own].join();
  if (sky && sky.key === key) return sky;
  const pick = a ? hash(a.unit.name + a.u) : 0, scenes = own ? own.set.stages : [], stage = scenes.length ? scenes[pick % scenes.length] : null;
  const look = STAGES[pick % STAGES.length].slice(), back = document.createElement('canvas'), far = document.createElement('canvas');
  back.width = Math.ceil(W); back.height = Math.ceil(H);
  let c = back.getContext('2d');
  const rgb = h => [1, 3, 5].map(i => parseInt(h.slice(i, i + 2), 16)), A = rgb(look[0]), B = rgb(look[1]), bands = 9;
  for (let y = 0; y < ground; y += 2) for (let x = 0; x < back.width; x += 2) { // banded sky with a woven edge, no smooth gradient
    const v = y / ground * bands, n = Math.min(bands, Math.floor(v) + (v % 1 > ((x / 2 + y / 2) % 2 ? .4 : .8) ? 1 : 0)) / bands;
    c.fillStyle = `rgb(${A.map((q, i) => Math.round(mix(q, B[i], n))).join()})`; c.fillRect(x, y, 2, 2);
  }
  if (stage) { // a place from the game itself, cut to the shape of the stage
    const [x, y, w, h] = stage.at, fit = Math.max(W / w, ground / h), cw = W / fit, ch = ground / fit; back.width = Math.ceil(W * 2); back.height = Math.ceil(H * 2); c = back.getContext('2d');
    c.fillStyle = '#0a0b16'; c.fillRect(0, 0, back.width, back.height); c.imageSmoothingQuality = 'high'; c.drawImage(own.img, x + (w - cw) / 2, y + (h - ch) * stage.y, cw, ch, 0, 0, W * 2, ground * 2);
    const dot = document.createElement('canvas'); dot.width = dot.height = 1; const d = dot.getContext('2d', { willReadFrequently: true }); d.imageSmoothingQuality = 'high';
    d.drawImage(own.img, x, y + h * .7, w, h * .3, 0, 0, 1, 1); const q = [...d.getImageData(0, 0, 1, 1).data].slice(0, 3), tone = v => `rgb(${q.map(n => Math.round(clamp(n * v + 8, 0, 200))).join()})`;
    look[4] = tone(.42); look[5] = tone(.95); look.tile = tone(.62); // the floor takes its colour from the place
  } else if (own && own.set.banner && ground > 84) { // the disc's own small banner, as a sign in the sky
    const [x, y, w, h] = own.set.banner, left = Math.round(W / 2 - w / 2), top = 7; c.fillStyle = DARK; c.fillRect(left - 3, top - 3, w + 6, h + 6); c.drawImage(own.img, x, y, w, h, left, top, w, h);
  }
  // towers: each window is one function of this part of the game
  const r = dice(a ? 77 + a.u : 5), total = a ? a.unit.to - a.unit.from : 240; let i = 0, x = 6; const towers = [];
  while (!stage && i < total && x < 4000) {
    const cols = 4 + Math.floor(r() * 5), max = Math.max(5, Math.floor((ground - 34) / 5)), rows = Math.min(Math.ceil((total - i) / cols), Math.floor(max * (.45 + r() * .55)));
    towers.push({ x, cols, rows, from: i }); i += cols * rows; x += cols * 5 + 7 + Math.floor(r() * 12);
  }
  far.width = Math.max(40, x); far.height = Math.ceil(H); c = far.getContext('2d');
  for (const t of towers) {
    const w = t.cols * 5 + 3, h = t.rows * 5 + 8, y = ground - h; c.fillStyle = look[2]; c.fillRect(t.x, y, w, h); c.fillRect(t.x + 3, y - 3, w - 6, 3);
    for (let k = 0; k < t.cols * t.rows && t.from + k < total; k++) {
      const s = a ? a.unit.from + t.from + k : 0, on = a && rebuilt(a.g.m, s), mine = on && a.g.m.markAt.has(s) && a.g.m.markAt.get(s).s !== 'tried';
      c.fillStyle = mine ? '#7cf2c4' : on ? '#2f9f7c' : look[3]; c.fillRect(t.x + 2 + k % t.cols * 5, y + 4 + Math.floor(k / t.cols) * 5, 3, 3);
    }
  }
  let floor = null;
  if (stage) { // no town in someone else's world: the floor tiles are the functions instead
    const rows = 3, cols = Math.max(1, Math.ceil(total / rows)); floor = document.createElement('canvas'); floor.width = cols * 6; floor.height = rows * 6; c = floor.getContext('2d');
    for (let k = 0; k < cols * rows; k++) {
      const s = a ? a.unit.from + k : 0, on = k < total && a && rebuilt(a.g.m, s), mine = on && a.g.m.markAt.has(s) && a.g.m.markAt.get(s).s !== 'tried';
      c.fillStyle = mine ? '#7cf2c4' : on ? '#2f9f7c' : look.tile; c.fillRect(Math.floor(k / rows) * 6, k % rows * 6, 5, 5);
    }
  }
  return sky = { key, back, far, floor, look };
}

function drawBeast(c, f) {
  if (cast(f) && f.cast.foe) return drawFoe(c, f);
  const b = enemyBox(f), { cells, w, rows, size: z, shade } = f.beast, dead = f.mode === 'beaten';
  if (dead) return;
  const fled = f.mode === 'fled', bob = calm.matches ? 0 : fled ? -Math.abs(Math.sin(scene.t / 70)) * 9 : Math.sin((scene.t + f.seed * 9) / 260) * 1.6;
  const lunge = f.attack ? Math.sin(clamp((scene.t - f.attack) / 420, 0, 1) * Math.PI) * -13 : 0, push = f.squash * 5;
  const x0 = Math.round(b.left + lunge + push), y0 = Math.round(b.y + bob), green = Math.round(cells.length * f.shown / 100), foot = place(f).y;
  c.fillStyle = '#0006'; c.fillRect(x0 + 2, foot - 1, w * z - 4, 3);
  const at = s => [x0 + (fled ? w - 1 - s.x : s.x) * z, y0 + s.y * z + (s.y < rows - 1 && f.squash > .3 ? 2 : 0)];
  c.fillStyle = DARK; for (const s of cells) { const [x, y] = at(s); c.fillRect(x - 1, y - 1, z + 2, z + 2); }
  cells.forEach((s, i) => {
    const [x, y] = at(s), done = i < green, jump = !done && !calm.matches && hash(i + ':' + Math.floor(scene.t / 220) + f.seed) % 23 === 0;
    c.fillStyle = f.white > 0 ? '#fff' : done ? GREEN[s.tone] : shade[(s.tone + (jump ? 1 : 0)) % 3];
    c.fillRect(x, y, z - 1, z - 1);
    if (s.eye) { c.fillStyle = '#fff'; c.fillRect(x - 1, y - 1, z + 1, z + 1); c.fillStyle = DARK; c.fillRect(x + (fled ? z - 2 : -1), y + 1, 2, 2); }
  });
  if (f.boss) { c.fillStyle = '#ffd15c'; const cx = x0 + w * z / 2; c.fillRect(cx - 8, y0 - 6, 16, 4); for (const d of [-8, -2, 4]) c.fillRect(cx + d, y0 - 10, 4, 4); }
}

function heroPose(f, dt) {
  const m = f.moves[0]; f.running = false;
  if (m) {
    f.clock = (f.clock || 0) + dt;
    const t = clamp(f.clock / Math.min(m.ms, 110), 0, 1);
    if (t >= 1 && !m.done) { m.done = true; if (m.on) m.on(); }
    const pose = blend(f.from, m.pose, 1 - (1 - t) * (1 - t));
    if (f.clock >= m.ms) { f.from = pose; f.moves.shift(); f.clock = 0; }
    return pose;
  }
  if (f.come > 0 || Math.abs(scene.camTo - scene.cam) > 2) { f.running = !calm.matches; const k = scene.t / 85 % 4, set = [POSE.runA, POSE.runB, POSE.runC, POSE.runB]; f.from = POSE.idle; return calm.matches ? POSE.idle : blend(set[Math.floor(k)], set[(Math.floor(k) + 1) % 4], k % 1); }
  const wait = scene.t + f.seed * 13; // circling: guard up, and block when the creature lunges
  if (!calm.matches && f.mode === 'fight' && wait % 5200 < dt) { f.attack = scene.t; play(f, ['idle', 130], ['block', 330], ['idle', 160]); }
  f.from = calm.matches ? POSE.idle : blend(POSE.idle, POSE.low, .5 + .5 * Math.sin(wait / 210));
  return f.from;
}

function step(dt) {
  scene.t += dt;
  if (!scene.list.length && !calm.matches && S && S.shift && awake()) scene.camTo += dt * .03; // on the way to the next piece
  scene.cam = mix(scene.cam, scene.camTo, 1 - Math.pow(.12, dt / 1000 * 2));
  scene.shake = Math.max(0, scene.shake - dt / 40);
  for (const f of scene.list) {
    f.come = Math.max(0, f.come - dt / 900); f.squash = Math.max(0, f.squash - dt / 130); f.white = Math.max(0, f.white - dt);
    f.pose = heroPose(f, dt); // also for fights that do not fit on a narrow screen, so they end too
  }
  // Nothing to fight for a while: show earlier wins, marked as a replay, until real work comes back.
  if (scene.list.length || calm.matches) scene.idle = 0; else if ((scene.idle = (scene.idle || 0) + dt) > 4000 && finished().length && (!S.shift || awake())) {
    scene.idle = 0; scene.auto = true; scene.queue = finished().slice(0, 12).reverse(); nextReplay();
  }
  const gone = scene.list.filter(f => f.endAt && scene.t - f.endAt > 2000 && !f.moves.length);
  if (gone.length) {
    scene.list = scene.list.filter(f => !gone.includes(f)); scene.camTo += 70 * gone.length;
    if (scene.replay) nextReplay(); else words();
  }
  for (const b of scene.bits) {
    const s = dt / 1000; b.life -= dt;
    if (b.home && b.life < 620) { b.vx *= .9; b.vy = mix(b.vy, -150, .14); } else b.vy += 420 * s;
    b.x += b.vx * s; b.y += b.vy * s; if (!b.home && b.y > ground + 6 || b.home && b.life > 620 && b.y > ground + 6) { b.y = ground + 6; b.vy *= -.4; b.vx *= .6; }
  }
  scene.bits = scene.bits.filter(b => b.life > 0); scene.pops = scene.pops.filter(p => scene.t - p.at < 1700 && scene.list.includes(p.f));
}

function draw(dt) {
  const w = canvas.clientWidth, h = canvas.clientHeight, dpr = Math.min(2, devicePixelRatio || 1);
  if (!w || !h) return;
  K = h > 560 ? 4 : h > 330 ? 3 : 2;
  if (canvas.width !== Math.round(w * dpr) || canvas.height !== Math.round(h * dpr)) { canvas.width = Math.round(w * dpr); canvas.height = Math.round(h * dpr); sky = null; }
  W = w / K; H = h / K; ground = Math.floor(H - 22);
  const c = canvas.getContext('2d'); c.setTransform(dpr * K, 0, 0, dpr * K, 0, 0); c.imageSmoothingEnabled = false;
  const s = drawSky(), shake = scene.shake > .2 ? Math.round((Math.random() - .5) * scene.shake) : 0;
  c.drawImage(s.back, 0, 0, s.back.width > W + 1 ? W : s.back.width, s.back.width > W + 1 ? H : s.back.height);
  const span = s.far.width; if (!s.floor) for (let x = -Math.floor(scene.cam * .35 % span); x < W; x += span) c.drawImage(s.far, x, 0);
  c.translate(shake, 0);
  c.fillStyle = s.look[4]; c.fillRect(-4, ground - 3, W + 8, H - ground + 3); c.fillStyle = s.look[5]; c.fillRect(-4, ground - 3, W + 8, 1);
  if (s.floor) for (let x = -Math.floor(scene.cam % s.floor.width); x < W; x += s.floor.width) c.drawImage(s.floor, x, ground + 1);
  else { c.fillStyle = s.look[3]; for (let x = -Math.floor(scene.cam % 34); x < W + 34; x += 34) { c.fillRect(x, ground + 3, 20, 1); c.fillRect(x + 15, ground + 10, 26, 1); c.fillRect(x + 4, ground + 17, 30, 1); } }
  const list = shownFights();
  if (!list.length) { c.fillStyle = '#0006'; c.fillRect(W / 2 - 14, ground + 2, 34, 3); 
    const on = S && S.shift && awake(), at = scene.t / 120, run = ['runA', 'runB', 'runC', 'runB'];
    drawLead(c, Math.round(W / 2), ground + 3, null, !on || calm.matches ? POSE.rest : blend(POSE[run[Math.floor(at) % 4]], POSE[run[Math.floor(at + 1) % 4]], at % 1), calm.matches ? 0 : scene.t);
    if (!on) { c.fillStyle = '#0c0d1c77'; c.fillRect(-4, 0, W + 8, H); c.fillStyle = '#fff'; c.textAlign = 'center'; c.font = `700 ${22 / K}px ${FONT}`; c.fillText('Paused', W / 2, ground - 42); }
  }
  for (const f of list.slice().sort((a, b) => place(a).y - place(b).y)) {
    const at = place(f), pose = f.pose, run = f.come * -34;
    c.fillStyle = '#0006'; c.fillRect(at.x - 30 + run, at.y - 1, 26, 3);
    drawBeast(c, f); drawLead(c, at.x - 17 + run, at.y, f, pose, calm.matches ? 0 : scene.t);
  }
  for (const b of scene.bits) { c.fillStyle = b.c; c.fillRect(Math.round(b.x), Math.round(b.y), b.z, b.z); }
  c.textAlign = 'center'; c.lineJoin = 'round';
  for (const p of scene.pops) {
    if (!list.includes(p.f)) continue; // its fight does not fit on this screen; the cards below still tell the result
    const b = enemyBox(p.f), age = (scene.t - p.at) / 1700, mid = place(p.f).x + 8;
    c.globalAlpha = age > .75 ? (1 - age) * 4 : 1; c.font = `700 ${(slotWidth() * K < 260 ? 16 : 22) / K}px ${FONT}`; c.lineWidth = 6 / K; c.strokeStyle = DARK;
    const half = c.measureText(p.text).width / 2 + 3, x = clamp(mid, half, Math.max(half, W - half));
    const y = Math.max(74 / K, b.y - 10 - (calm.matches ? 0 : age * 12)); c.strokeText(p.text, x, y); c.fillStyle = p.color; c.fillText(p.text, x, y); c.globalAlpha = 1;
  }
}

function frame(now) {
  requestAnimationFrame(frame);
  if (!canvas || !canvas.isConnected || document.hidden || now - last < (calm.matches ? 200 : 30)) return;
  let dt = Math.min(80, now - last); last = now;
  if (S && S !== scene.from) { scene.from = S; sync(); words(); } // follow new data at once, whether or not the page was redrawn
  if (scene.stop > 0) { scene.stop -= dt; dt = 0; } // the short freeze that gives a hit its weight
  step(dt); draw(dt);
  if (view && now - view.at > 500) { view.at = now; drawSquares(); }
}

/* ---------- words around the picture ---------- */
function words() {
  if (!box || !S) return;
  const now = games(), many = now.length > 1 && !scene.replay, a = area(), live = S.live || {}, today = new Date().toDateString(), mine = S.pieces.filter(x => new Date(x.updated).toDateString() === today);
  const front = scene.list[scene.list.length - 1], p = front ? S.projects.find(x => x.id === front.piece.project) : project();
  const won = mine.filter(x => DONE.includes(x.status)).length;
  let place = p ? p.game : front ? nameOf(front.piece.project) : '', under = '';
  if (a) {
    let done = 0; for (let i = a.unit.from; i < a.unit.to; i++) if (rebuilt(a.g.m, i)) done++;
    under = `${a.unit.name}: ${num(done)} of ${num(a.unit.to - a.unit.from)} beaten`;
  }
  const hud = `<div><b>${esc(place)}</b><span>${esc(under)}</span></div><div><b>${scene.replay ? 'Replay' : `${num(won)} finished today`}</b><span>${scene.replay ? (scene.auto ? 'Earlier wins, until the next piece' : 'Not happening now') : ''}</span></div>`;
  set('.fighthud', hud);
  const none = S.shift.active && !S.projects.some(x => x.selected && x.enabled);
  const told = !view && !scene.replay && (!S.shift.active || none || scene.list.length === 1 && scene.list[0].mode === 'fight'); // the card above says the same
  const cards = told ? '' : scene.list.map(f => {
    const x = f.piece, done = f.mode === 'beaten' || f.mode === 'ending' && f.pct === 100;
    const how = scene.replay ? 'Already rebuilt' : done ? 'Rebuilt, exactly like the original' : f.mode === 'fled' || f.mode === 'ending' ? `Not solved yet${f.pct ? ', ' + pctWords(f.pct) + ' right' : ''}. It gets another turn later` : f.hits ? `${pctWords(f.pct)} right so far` : x.match > 0 ? `${pctWords(x.match)} right so far` : 'Your AI is having a first look';
    return `<div><b>${esc(x.emoji || '')} ${esc(x.title)}${f.boss ? ' (boss)' : ''}</b><small>${many ? esc(nameOf(x.project)) + '. ' : ''}${how}.</small></div>`;
  }).join('') || `<div><b>${!S.shift.active || none ? 'Resting' : S.pieces.length ? 'Choosing the next piece' : 'Choosing the first piece'}</b><small>${esc(!S.shift.active ? 'Press Start to carry on.' : none ? 'Start a game to see it here.' : live.mode === 'off' ? 'It shows up here soon.' : live.reason || 'It shows up here by itself.')}</small></div>`;
  const soon = now.filter(g => g.mode === 'setup' && !S.pieces.some(x => x.status === 'working' && x.project === g.id)).map(g => `<div><b>${esc(g.game)}</b><small>Getting ready. ${esc(g.reason || '')}</small></div>`).join('');
  set('.fightcards', cards + (scene.list.length ? soon : ''));
  set('.fightfoot', `${scene.list.some(f => f.mode === 'fight') || scene.replay ? '<small>Each creature is one small piece of the game. Squares turn green as your AI gets it right.</small>' : '<small></small>'}
    ${finished().length ? `<button class="btn ghost sm" id="fight-replay" data-act="fightreplay">${scene.replay && !scene.auto ? 'Back to live' : 'Replay last wins'}</button>` : ''}<button class="btn ghost sm" id="fight-open" data-act="fightopen">Watch full screen</button>`);
  canvas.setAttribute('aria-label', scene.list.length ? `Fighting ${scene.list.map(f => f.piece.title).join(', ')}` : 'The fighter is resting');
}
const old = {};
function set(sel, html) { const el = box.querySelector(sel); if (old[sel] === html && el.firstChild) return; old[sel] = html; const id = el.contains(document.activeElement) && document.activeElement.id; el.innerHTML = html; if (id) { const b = document.getElementById(id); if (b) b.focus(); } }

/* ---------- full screen: the fight on top, every piece of the game as a square below ---------- */
DQ.actions.fightopen = () => {
  const d = document.createElement('dialog');
  d.id = 'fightview'; d.setAttribute('aria-label', 'Fight scene');
  d.innerHTML = `<div class="fv"><button class="fv-close" data-act="fightclose" aria-label="Close">×</button><div class="squares"><div class="squaretabs"></div><canvas role="img" aria-label="Every piece of the game as a square. Brighter green is closer to a match."></canvas></div><div class="squareinfo"></div></div>`;
  document.body.append(d); view = { el: d, at: 0 };
  d.querySelector('.fv').prepend(box);
  d.addEventListener('close', () => { view = null; squares = null; d.remove(); attach(); const b = document.getElementById('fight-open'); if (b) b.focus(); });
  const cv = d.querySelector('.squares canvas');
  const point = e => { const L = squares; if (!L) return; const b = cv.getBoundingClientRect(), i = Math.floor((e.clientY - b.top) / L.z) * L.cols + Math.floor((e.clientX - b.left) / L.z); L.sel = i >= 0 && i < L.n ? i : null; legend(); };
  cv.addEventListener('pointermove', point); cv.addEventListener('pointerdown', point); cv.addEventListener('pointerleave', e => { if (e.pointerType === 'mouse' && squares) { squares.sel = null; legend(); } });
  d.showModal(); sky = null; words(); drawSquares();
};
DQ.actions.fightclose = () => view && view.el.close();

const withMap = () => S.projects.filter(p => p.selected && mapOf(p));
const shownGame = () => withMap().find(p => view && p.id === view.game) || withMap().find(p => p.working) || project();
DQ.actions.fightgame = el => { if (view) { view.game = el.dataset.id; drawSquares(); } };
const SQUARE = { none: '#232743', done: '#2f9f7c', mine: '#7cf2c4', now: '#ffffff' };
const partly = p => { const t = clamp(p, 0, 99) / 100; return `rgb(${Math.round(mix(35, 45, t))},${Math.round(mix(52, 112, t))},${Math.round(mix(72, 92, t))})`; };
function drawSquares() {
  const cv = view.el.querySelector('.squares canvas'), g = mapOf(shownGame()), tabs = withMap(), bar = view.el.querySelector('.squaretabs'), w = cv.clientWidth, h = cv.clientHeight, dpr = Math.min(2, devicePixelRatio || 1);
  const row = tabs.length > 1 ? tabs.map(p => `<button class="pill ${p === shownGame() ? 'ok' : ''}" data-act="fightgame" data-id="${esc(p.id)}" aria-pressed="${p === shownGame()}">${esc(p.game)}</button>`).join('') : '';
  if (view.tabs !== row) { view.tabs = row; bar.innerHTML = row; }
  if (!g || !w || !h) { view.el.querySelector('.squareinfo').textContent = ''; view.el.classList.toggle('nomap', !g); return; }
  view.el.classList.remove('nomap');
  const n = g.m.sizes.length, key = [g.view.id, w, h, n].join();
  if (!squares || squares.key !== key) { let z = Math.floor(Math.sqrt(w * h / n)); while (z > 2 && Math.ceil(n / Math.floor(w / z)) * z > h) z--; z = clamp(z, 2, 26); squares = { key, z, cols: Math.floor(w / z), n, sel: null }; }
  cv.width = Math.round(w * dpr); cv.height = Math.round(h * dpr);
  const c = cv.getContext('2d'), { z, cols } = squares, gap = z > 4 ? 1 : 0; c.setTransform(dpr, 0, 0, dpr, 0, 0);
  for (let i = 0; i < n; i++) {
    const k = g.m.markAt.get(i), p = Math.max(g.m.match[i] > 100 ? 50 : g.m.match[i], k && k.s === 'tried' ? k.m : 0);
    c.fillStyle = k && k.s === 'working' ? SQUARE.now : k && k.s !== 'tried' ? SQUARE.mine : g.m.match[i] === 100 ? SQUARE.done : p > 0 ? partly(p) : SQUARE.none;
    c.fillRect(i % cols * z, Math.floor(i / cols) * z, z - gap, z - gap);
  }
  const pulse = calm.matches ? 3 : 2 + Math.floor(performance.now() / 500) % 3; c.strokeStyle = '#fff'; c.lineWidth = 1.5;
  for (const k of g.m.marks) if (k.s === 'working') c.strokeRect(k.i % cols * z - pulse, Math.floor(k.i / cols) * z - pulse, z + pulse * 2 - gap, z + pulse * 2 - gap);
  legend();
}
function legend() {
  const g = mapOf(shownGame()), el = view && view.el.querySelector('.squareinfo'); if (!g || !el || !squares) return;
  const i = squares.sel, k = i != null && g.m.markAt.get(i); let text = `${num(g.m.sizes.length)} pieces in ${shownGame().game}. Point at a square to see what it is.`;
  if (i != null) {
    const state = k && k.s === 'working' ? 'being fought now' : k && k.s !== 'tried' ? 'rebuilt by your AI' : g.m.match[i] === 100 ? 'rebuilt by the community' : k && k.m ? `your AI got it to ${k.m}%` : g.m.match[i] > 100 ? 'started' : g.m.match[i] ? `${g.m.match[i]}% matching` : 'not rebuilt yet';
    text = `${k ? k.t : g.names ? g.names.names[i] : 'Piece ' + num(i + 1)}: ${num(g.m.sizes[i])} bytes in ${g.m.units[g.m.unitOf[i]].name}, ${state}.`;
  }
  const html = `<p>${esc(text)}</p>${[['none', 'Not rebuilt'], ['part', 'Partly'], ['done', 'Community'], ['mine', 'Your AI'], ['now', 'Fighting now']].map(([s, t]) => `<span><i style="background:${s === 'part' ? partly(60) : SQUARE[s]}"></i>${t}</span>`).join('')}`;
  if (squares.html !== html) { squares.html = html; el.innerHTML = html; }
}

/* ---------- joining the page ---------- */
// The dashboard rebuilds its HTML every few seconds; the scene lives here and moves into the new HTML.
function build() {
  box = document.createElement('div'); box.className = 'fightbox';
  box.innerHTML = '<div class="fightstage"><canvas role="img"></canvas><div class="fighthud"></div></div><div class="fightcards"></div><div class="fightfoot"></div>';
  canvas = box.querySelector('canvas'); requestAnimationFrame(frame);
}
function attach() {
  if (view) return;
  const slot = [...document.querySelectorAll('#app .fight')].find(el => el.clientWidth);
  if (!slot) return;
  if (!box) build();
  if (box.parentNode !== slot) slot.append(box);
}
const section = () => S.projects.some(p => p.selected) ? '<section class="fight" aria-label="Fight scene"></section>' : '';
DQ.on('dashboardTop', section);
DQ.on('phoneShift', section);
DQ.on('bind', () => { attach(); if (box) { sync(); words(); } });
DQ.fight = { scene, POSE, parts: { drawHero, breed, blend, POSE, HEROES, STAGES, GREEN, DARK } };
})();
