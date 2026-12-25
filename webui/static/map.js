/* Game map and share card. Registers with DQ (see dq.js). */
'use strict';
(() => {
const NONE = 0, PART = 1, DONE = 2, UNKNOWN_PART = 101;
const COLORS = { none: '#2a2f55', part: '#7a5ad0', done: '#1f9c7c', mine: '#ffb547', back: '#121428' }; // keep in step with map.css
const MINE = ['rebuilt', 'sent', 'accepted'];
const FONT = '"Space Grotesk", system-ui, sans-serif';
const store = {};          // game id -> what the server told us
let site = '', busy = false, last = 0;

/* ---------- data ---------- */
const picked = () => (typeof S !== 'undefined' && S && S.projects || []).filter(p => p.selected);
const game = id => picked().find(p => p.id === id);

async function poll() {
  const ids = picked().map(p => p.id);
  if (busy || document.hidden || !ids.length || Date.now() - last < 2500) return;
  busy = true; last = Date.now();
  try {
    const r = await api('api/map?p=' + ids.map(id => { const g = store[id]; return id + (g && g.m ? ':' + g.m.layout + '-' + g.m.rev : ''); }).join(','));
    site = r.site;
    for (const v of r.maps) await take(v);
  } catch (e) { /* the dashboard already says when the connection is lost; the last map stays on screen */ }
  busy = false;
}

async function take(v) {
  const g = store[v.id] = store[v.id] || { stamp: 0 };
  const before = g.sig, first = !g.m;
  g.view = v;
  if (v.state === 'ready') {
    if (g.m && g.m.layout === v.layout && g.m.rev !== v.rev && v.changes) {
      for (const [i, p] of v.changes) g.m.match[i] = p;
      g.m.rev = v.rev;
    } else if (!g.m || g.m.layout !== v.layout || g.m.rev !== v.rev) g.m = index(await api('api/map/data?p=' + v.id));
  }
  if (g.m) {
    g.m.marks = v.pieces || [];
    g.m.markAt = new Map(g.m.marks.map(k => [k.i, k]));
  }
  g.sig = JSON.stringify([v.state, v.note, g.m && g.m.layout, g.m && g.m.rev, v.pieces, v.mine]);
  if (g.sig !== before) { g.stamp++; g.sum = g.m && count(g.m, g.m.sizes.length); if (first && g.m) render(); else attach(); if (open && open.id === v.id) updateOpen(); }
}

function index(d) {
  const m = { layout: d.layout, rev: d.rev, folders: d.folders.map(name => ({ name, units: [], bytes: 0 })), units: [], sizes: d.sizes, match: Uint8Array.from(d.match), unitOf: new Uint32Array(d.sizes.length), marks: [], markAt: new Map(), bytes: 0 };
  let at = 0;
  d.units.forEach((u, k) => {
    let bytes = 0;
    for (let i = at; i < at + u.c; i++) { bytes += d.sizes[i]; m.unitOf[i] = k; }
    m.units.push({ name: u.n, folder: u.d, from: at, to: at + u.c, bytes });
    m.folders[u.d].units.push(k); m.folders[u.d].bytes += bytes; m.bytes += bytes; at += u.c;
  });
  for (const f of m.folders) f.units.sort((a, b) => m.units[b].bytes - m.units[a].bytes);
  m.order = m.folders.map((_, k) => k).sort((a, b) => m.folders[b].bytes - m.folders[a].bytes);
  return m;
}

const isMine = k => !!k && MINE.includes(k.s);
function stateOf(m, i) {
  const k = m.markAt.get(i);
  if (k && k.s !== 'tried') return k.s;
  return m.match[i] === 100 ? 'done' : m.match[i] > 0 || (k && k.m > 0) ? 'part' : 'none';
}
// Totals for a run of squares: pieces and code size per state.
function count(m, to, from = 0) {
  const c = { n: to - from, bytes: 0, none: [0, 0], part: [0, 0], done: [0, 0], working: [0, 0], rebuilt: [0, 0], sent: [0, 0], accepted: [0, 0] };
  for (let i = from; i < to; i++) { const s = c[stateOf(m, i)]; s[0]++; s[1] += m.sizes[i]; c.bytes += m.sizes[i]; }
  c.mine = c.rebuilt[0] + c.sent[0] + c.accepted[0];
  c.full = c.done[0] + c.mine;
  c.fullPct = c.bytes ? (c.done[1] + c.rebuilt[1] + c.sent[1] + c.accepted[1]) * 100 / c.bytes : 0;
  return c;
}
function countScope(m, scope) {
  const add = (a, b) => { for (const k in b) if (Array.isArray(b[k])) { a[k][0] += b[k][0]; a[k][1] += b[k][1]; } else a[k] += b[k]; return a; };
  const units = scope.u != null ? [scope.u] : m.folders[scope.d].units;
  const c = units.map(k => count(m, m.units[k].to, m.units[k].from)).reduce(add);
  c.fullPct = c.bytes ? (c.done[1] + c.rebuilt[1] + c.sent[1] + c.accepted[1]) * 100 / c.bytes : 0;
  return c;
}

/* ---------- words ---------- */
const n = v => v.toLocaleString('en-US');
const pieces = v => `${n(v)} ${v === 1 ? 'piece' : 'pieces'}`;
const round1 = v => (v >= 100 ? '100' : v > 0 && v < .1 ? '<0.1' : v < 100 && v > 99.9 ? '99.9' : v.toFixed(1)) + '%';
function share(p) {
  if (!(p > 0)) return '0%';
  if (p < .001) return 'less than 0.001%';
  return (p < 1 ? String(+p.toPrecision(2)) : p.toFixed(1)) + '%';
}
const me = () => S && S.canControl ? 'you' : 'this player';
const my = () => S && S.canControl ? 'Your' : "This player's";
function sentence(m, i) {
  const k = m.markAt.get(i), p = m.match[i];
  switch (stateOf(m, i)) {
    case 'working': return `${my()} AI is working on this now`;
    case 'rebuilt': return `Rebuilt by ${me()} and checked, not sent yet`;
    case 'sent': return `Rebuilt by ${me()}, sent to the team`;
    case 'accepted': return `Rebuilt by ${me()}, accepted by the team`;
    case 'done': return 'Rebuilt by the community';
    case 'part': return k && k.m > p ? `${my()} AI got this to ${k.m}%, not a match yet` : p === UNKNOWN_PART ? 'Started, not a match yet' : `Partly matching, ${p}% so far`;
  }
  return 'Not rebuilt yet';
}
function summary(g) {
  const c = g.sum, mine = g.view.mine.rebuilt;
  return `${n(c.full)} of ${pieces(c.n)} rebuilt, ${round1(c.fullPct)} of the code.` + (mine ? ` ${n(mine)} by ${me()}.` : '') + (c.working[0] ? ` ${n(c.working[0])} being worked on now.` : '');
}

/* ---------- layout: a squarified treemap, folder > file > function ---------- */
function squarify(vals, x, y, w, h, put) {
  let left = 0; for (const v of vals) left += v;
  let i = 0;
  while (i < vals.length && w > 0 && h > 0) {
    const side = Math.min(w, h), scale = w * h / left;
    let sum = 0, j = i, worst = Infinity;
    const top = vals[i] * scale;
    while (j < vals.length) {
      const v = vals[j] * scale, s2 = (sum + v) * (sum + v), a = side * side;
      const bad = Math.max(a * top / s2, s2 / (a * v));
      if (bad > worst) break;
      worst = bad; sum += v; j++;
    }
    const thick = sum / side;
    let at = 0;
    for (let k = i; k < j; k++) {
      const len = vals[k] * scale / thick;
      if (w >= h) put(k, x, y + at, thick, len); else put(k, x + at, y, len, thick);
      at += len; left -= vals[k];
    }
    if (w >= h) { x += thick; w -= thick; } else { y += thick; h -= thick; }
    i = j;
  }
}
// scope: {} whole game, {d} one folder, {d,u} one file. roomy adds gutters and headings for the big view.
function arrange(m, W, H, scope, roomy) {
  const N = m.sizes.length, L = { x: new Float32Array(N), y: new Float32Array(N), w: new Float32Array(N), h: new Float32Array(N), boxes: [], W, H };
  const file = (k, x, y, w, h) => {
    const u = m.units[k];
    squarify(m.sizes.slice(u.from, u.to), x, y, w, h, (i, a, b, c, d) => { i += u.from; L.x[i] = a; L.y[i] = b; L.w[i] = c; L.h[i] = d; });
  };
  const box = (kind, id, name, x, y, w, h) => {
    const head = roomy && w > 64 && h > 44 ? 20 : 0, gap = !roomy ? 0 : w > 24 && h > 24 ? (kind === 'd' ? 2 : 1) : w > 8 && h > 8 ? .5 : 0;
    L.boxes.push({ kind, id, name, x, y, w, h, head });
    return [x + gap, y + gap + head, w - gap * 2, h - gap * 2 - head];
  };
  if (scope.u != null) file(scope.u, 0, 0, W, H);
  else if (scope.d != null) {
    const f = m.folders[scope.d].units;
    squarify(f.map(k => m.units[k].bytes), 0, 0, W, H, (i, ...r) => file(f[i], ...box('u', f[i], m.units[f[i]].name, ...r)));
  } else squarify(m.order.map(k => m.folders[k].bytes), 0, 0, W, H, (i, ...r) => {
    const d = m.order[i], [x, y, w, h] = box('d', d, m.folders[d].name, ...r), f = m.folders[d].units;
    squarify(f.map(k => m.units[k].bytes), x, y, w, h, (j, a, b, c, e) => file(f[j], a, b, c - (roomy && c > 12 ? 1 : 0), e - (roomy && e > 12 ? 1 : 0)));
  });
  return L;
}

/* ---------- drawing ---------- */
// The user's pieces are a shape as well as a colour: a tile with two cut corners, like the DQ mark.
function piecePath(c, x, y, w, h) {
  const k = Math.min(w, h) * .34;
  c.beginPath(); c.moveTo(x, y); c.lineTo(x + w - k, y); c.lineTo(x + w, y + k); c.lineTo(x + w, y + h); c.lineTo(x + k, y + h); c.lineTo(x, y + h - k); c.closePath();
}
function symbol(c, s, cx, cy, z) { // what tells the three kinds of "yours" apart without colour
  c.fillStyle = c.strokeStyle = COLORS.back;
  if (s === 'sent') { const q = z * .4; c.fillRect(cx - q / 2, cy - q / 2, q, q); }
  else if (s === 'accepted') { c.lineWidth = Math.max(1.4, z * .15); c.beginPath(); c.moveTo(cx - z * .26, cy); c.lineTo(cx - z * .06, cy + z * .2); c.lineTo(cx + z * .28, cy - z * .2); c.stroke(); }
}
function paint(c, m, L, marker, plain) { // plain: the share card, where every piece of yours looks the same
  L.pad = marker + 3;
  c.fillStyle = COLORS.back; c.fillRect(0, 0, L.W, L.H);
  const { x, y, w, h } = L, N = m.sizes.length;
  const kinds = [[], [], []];
  for (let i = 0; i < N; i++) if (w[i] > 0) { const p = m.match[i]; kinds[p === 100 ? DONE : p > 0 && !plain ? PART : NONE].push(i); }
  [COLORS.none, COLORS.part, COLORS.done].forEach((color, kind) => {
    c.fillStyle = color;
    for (const i of kinds[kind]) {
      const t = Math.min(w[i], h[i]), gap = t > 7 ? 1 : t > 3 ? .5 : 0;
      c.fillRect(x[i], y[i], w[i] - gap, h[i] - gap);
    }
  });
  for (const k of m.marks) {
    const i = k.i;
    if (!(w[i] > 0) || k.s === 'tried' || (plain && k.s === 'working')) continue;
    if (k.s === 'working') { c.fillStyle = '#fff'; const z = Math.max(4, marker * .5), s = spot(L, i); c.fillRect(s[0] - z / 2, s[1] - z / 2, z, z); continue; }
    const big = Math.min(w[i], h[i]) >= marker * 1.5;
    const [cx, cy] = spot(L, i), z = big ? Math.min(marker * 1.6, Math.min(w[i], h[i]) * .6) : marker;
    if (big) { piecePath(c, x[i] + .5, y[i] + .5, w[i] - 2, h[i] - 2); c.fillStyle = COLORS.mine; c.fill(); }
    else {
      piecePath(c, cx - z / 2, cy - z / 2, z, z);
      c.lineWidth = Math.max(2, z * .3); c.strokeStyle = COLORS.back; c.stroke(); c.fillStyle = COLORS.mine; c.fill();
    }
    if (!plain) symbol(c, k.s, cx, cy, z);
  }
}
const clampTo = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
// Where a small piece's marker goes: on the piece, but never over the edge or into a cut corner of the picture.
function spot(L, i) {
  const z = L.pad || 16;
  let x = clampTo(L.x[i] + L.w[i] / 2, z / 2, L.W - z / 2), y = clampTo(L.y[i] + L.h[i] / 2, z / 2, L.H - z / 2);
  const low = (L.cutLow || 0) + z - x - (L.H - y), high = (L.cutHigh || 0) + z - (L.W - x) - y;
  if (L.cutLow && low > 0) { x += low / 2; y -= low / 2; }
  if (L.cutHigh && high > 0) { x -= high / 2; y += high / 2; }
  return [x, y];
}
function labels(c, L, m) {
  c.textBaseline = 'middle';
  for (const b of L.boxes) {
    if (!b.head) continue;
    c.font = `600 13px ${FONT}`; c.fillStyle = '#eef0ff';
    const name = shorten(c, b.name, b.w - 10), nameW = c.measureText(name).width;
    c.fillText(name, b.x + 5, b.y + 12);
    const pct = Math.floor(countScope(m, b.kind === 'd' ? { d: b.id } : { u: b.id }).fullPct) + '%';
    c.font = `500 12px ${FONT}`; c.fillStyle = '#9aa0c8';
    if (nameW + c.measureText(pct).width + 20 < b.w) c.fillText(pct, b.x + 12 + nameW, b.y + 12);
  }
}
function shorten(c, text, width) {
  if (c.measureText(text).width <= width) return text;
  let k = text.length;
  while (k > 1 && c.measureText(text.slice(0, k) + '…').width > width) k--;
  return text.slice(0, k) + '…';
}
function pieceNames(c, L, m, names) { // inside one file there is room to name the pieces
  c.textBaseline = 'middle'; c.font = `500 13px ${FONT}`;
  const u = m.units[open.scope.u];
  for (let i = u.from; i < u.to; i++) {
    if (L.w[i] < 92 || L.h[i] < 30) continue;
    const s = stateOf(m, i);
    c.fillStyle = MINE.includes(s) ? '#1b1300' : s === 'none' || s === 'working' ? '#c3c8ea' : '#fff';
    c.fillText(shorten(c, names[i], L.w[i] - (MINE.includes(s) ? 34 : 18)), L.x[i] + 9, L.y[i] + 15);
  }
}
function fit(canvas, W, H) {
  const dpr = Math.min(2, window.devicePixelRatio || 1);
  canvas.width = Math.round(W * dpr); canvas.height = Math.round(H * dpr);
  const c = canvas.getContext('2d'); c.setTransform(dpr, 0, 0, dpr, 0, 0);
  return c;
}
const markerSize = (m, base) => { const k = m.marks.filter(isMine).length; return k > 600 ? base * .5 : k > 200 ? base * .7 : base; };

// One pulsing ring per piece being worked on. Animations share the page clock, so re-attaching never makes them jump.
function rings(el, m, L) {
  el.querySelectorAll('.mappulse').forEach(r => r.remove());
  const calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
  for (const k of m.marks) {
    if (k.s !== 'working' || !(L.w[k.i] > 0)) continue;
    const r = document.createElement('i'), [x, y] = spot(L, k.i);
    r.className = 'mappulse'; r.style.left = x + 'px'; r.style.top = y + 'px';
    el.append(r);
    if (!calm) r.animate([{ transform: 'scale(.55)', opacity: 1 }, { transform: 'scale(1.5)', opacity: 0 }], { duration: 1500, iterations: Infinity, easing: 'ease-out' }).startTime = 0;
  }
}

/* ---------- on each game card ---------- */
// The dashboard rebuilds its HTML every 3 seconds. The drawn canvases live here and move into the new HTML.
const hosts = {};
function attach() {
  document.querySelectorAll('#app .maphost').forEach(slot => {
    const id = slot.dataset.map, g = store[id];
    if (!g || !g.m || !slot.clientWidth) return;
    const key = id + (slot.closest('.m') ? '|m' : '|d'), W = slot.clientWidth, H = slot.clientHeight;
    let h = hosts[key];
    if (!h) { h = hosts[key] = { el: document.createElement('span'), canvas: document.createElement('canvas') }; h.el.style.cssText = 'display:block;position:absolute;inset:0'; h.el.append(h.canvas); }
    if (h.el.parentNode !== slot) slot.append(h.el);
    if (h.W === W && h.H === H && h.stamp === g.stamp) return;
    if (h.W !== W || h.H !== H || h.layout !== g.m.layout) h.L = Object.assign(arrange(g.m, W, H, {}, false), { cutLow: 18, cutHigh: 18 });
    Object.assign(h, { W, H, stamp: g.stamp, layout: g.m.layout });
    paint(fit(h.canvas, W, H), g.m, h.L, markerSize(g.m, 9));
    rings(h.el, g.m, h.L);
  });
}
DQ.on('bind', () => { attach(); poll(); });
addEventListener('resize', () => { attach(); if (open) redraw(); });

DQ.on('gameCard', p => {
  const g = store[p.id];
  if (!g) return '';
  if (!g.m) return `<div class="mapnote">${esc(g.view.note || 'Drawing the map…')}</div>`;
  const mine = g.view.mine.rebuilt;
  return `<button class="mapcard" id="map-open-${esc(p.id)}" data-act="openmap" data-id="${esc(p.id)}" aria-label="Open the map of ${esc(p.game)}. ${esc(summary(g))}">
    <span class="maphost" data-map="${esc(p.id)}"></span>
    <span class="mapline"><span>${n(g.sum.full)} of ${pieces(g.sum.n)} rebuilt${mine ? `, ${n(mine)} by ${me()}` : ''}</span><b>Open map</b></span></button>`;
});

/* ---------- the big map ---------- */
let open = null; // {id, el, scope, L, sel, names}
const $m = s => open.el.querySelector(s);
const G = () => store[open.id];

DQ.actions.openmap = async el => {
  const id = el.dataset.id, p = game(id);
  if (!p || !store[id] || !store[id].m) return;
  const d = document.createElement('dialog');
  d.id = 'mapview'; d.setAttribute('aria-labelledby', 'maptitle');
  document.body.append(d);
  open = { id, title: p.game, el: d, scope: {}, sel: null };
  d.addEventListener('close', () => { open = null; d.remove(); const b = document.getElementById('map-open-' + id); if (b) b.focus(); });
  d.addEventListener('click', e => { if (e.target === d) d.close(); });
  mapPane();
  d.showModal();
  redraw();
  $m('canvas').focus();
  loadNames();
};
async function loadNames() {
  const g = G();
  if (g.names && g.names.layout === g.m.layout) return;
  try { g.names = await api('api/map/names?p=' + open.id); if (open) redraw(); } catch (e) { /* the map still works; squares just stay unnamed */ }
}
DQ.actions.mapclose = () => open && open.el.close();
DQ.actions.mapscope = el => { zoom(JSON.parse(el.dataset.scope)); };
DQ.actions.mapback = () => { mapPane(); redraw(); $m('canvas').focus(); };
DQ.actions.mapzoom = () => zoomInto(open.sel);
DQ.actions.mapmine = () => { // step through the user's own pieces, opening the file each one is in
  const m = G().m, mine = m.marks.filter(k => k.s !== 'tried');
  if (!mine.length) return;
  open.mineAt = ((open.mineAt ?? -1) + 1) % mine.length;
  const i = mine[open.mineAt].i, u = m.unitOf[i];
  open.scope = { d: m.units[u].folder, u }; open.sel = { fn: i };
  redraw();
};

const swatch = s => {
  const cut = 'M0 0H9L14 5V14H5L0 9Z', mine = COLORS.mine, dark = COLORS.back;
  const art = { none: `<path fill="${COLORS.none}" stroke="#565d92" d="M.5 .5H13.5V13.5H.5Z"/>`, part: `<path fill="${COLORS.part}" d="M0 0H14V14H0Z"/>`, done: `<path fill="${COLORS.done}" d="M0 0H14V14H0Z"/>`,
    working: '<path fill="none" stroke="#fff" stroke-width="2" d="M1 1H13V13H1Z"/><path fill="#fff" d="M5 5H9V9H5Z"/>', rebuilt: `<path fill="${mine}" d="${cut}"/>`,
    sent: `<path fill="${mine}" d="${cut}"/><path fill="${dark}" d="M4.2 4.2H9.8V9.8H4.2Z"/>`, accepted: `<path fill="${mine}" d="${cut}"/><path fill="none" stroke="${dark}" stroke-width="2" d="M3.4 7L6.2 9.8L10.8 4.2"/>` };
  return `<svg viewBox="0 0 14 14" aria-hidden="true">${art[s]}</svg>`;
};
function legend(c) {
  const rows = [['none', 'Not rebuilt'], ['part', 'Partly matching'], ['done', 'Rebuilt by the community'], ['working', 'Being worked on now'], ['rebuilt', `Rebuilt by ${me()}`], ['sent', 'Sent to the team'], ['accepted', 'Accepted']];
  return `<table class="maplegend"><caption class="sr">What the colours mean, and how many pieces are in each state</caption><tbody>${rows.map(([k, label]) => `<tr>${`<td>${swatch(k)}</td>`}<th scope="row">${label}</th><td>${n(c[k][0])}</td></tr>`).join('')}</tbody></table>`;
}
function sourceLine(v) {
  const day = new Date(v.asOf).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
  if (v.source === 'public') return `From the progress the project publishes, read on ${day}. Your own builds take over once a shift has run.`;
  return v.source === 'save' ? `From the project's saved work, downloaded on ${day}.` : `From the last build on ${S.canControl ? 'your' : 'their'} computer, ${day}.`;
}

function mapPane() {
  open.pane = open.el.dataset.pane = 'map';
  open.el.innerHTML = `<div class="mv"><div class="mv-head"><div><h2 id="maptitle">${esc(open.title)}</h2><p data-m="sum"></p></div><button class="mv-close" data-act="mapclose" aria-label="Close the map">×</button></div>
    <div class="mv-bar" data-m="bar"></div>
    <div class="mapwrap"><canvas id="mapcanvas" tabindex="0" role="application" aria-describedby="maphelp"></canvas><div class="mapsel"></div><div class="maptip"></div></div>
    <p class="sr" id="maphelp">Arrow keys move, Enter zooms in, Backspace zooms out, Escape closes.</p>
    <div class="mapinfo" data-m="info" role="status"></div><div data-m="legend"></div><p class="mapsource" data-m="source"></p></div>`;
  const cv = $m('canvas');
  cv.addEventListener('pointermove', e => { if (e.pointerType === 'mouse') hover(e); });
  cv.addEventListener('pointerleave', () => { if (open && open.pane === 'map') $m('.maptip').style.display = 'none'; });
  cv.addEventListener('pointerup', e => {
    const hit = at(e);
    if (!hit) return;
    open.sel = hit;
    if (e.pointerType === 'mouse' && zoomInto(hit)) return;
    info();
  });
  cv.addEventListener('keydown', keys);
}

function updateOpen() { if (open.pane === 'map') redraw(); else if (open.pane === 'share') drawShare(); }
function redraw() {
  if (!open || open.pane !== 'map') return;
  const g = G(), m = g.m, wrap = $m('.mapwrap'), s = open.scope;
  if (s.u != null && !m.units[s.u] || s.d != null && !m.folders[s.d]) open.scope = {};
  if (m.folders.length === 1 && open.scope.d == null) open.scope = { d: 0 };
  $m('[data-m=sum]').textContent = summary(g);
  $m('[data-m=legend]').innerHTML = legend(g.sum);
  $m('[data-m=source]').textContent = sourceLine(g.view);
  bar();
  const W = wrap.clientWidth, H = wrap.clientHeight;
  const L = open.L = arrange(m, W, H, open.scope, true), c = fit($m('canvas'), W, H);
  paint(c, m, L, markerSize(m, 13)); labels(c, L, m); rings(wrap, m, L);
  if (open.scope.u != null && g.names && g.names.layout === m.layout) pieceNames(c, L, m, g.names.names);
  wrap.classList.toggle('leaf', open.scope.u != null);
  $m('.maptip').style.display = 'none';
  $m('canvas').setAttribute('aria-label', `Map of ${open.title}. ${summary(g)}`);
  info();
}
function bar() {
  const m = G().m, s = open.scope, one = m.folders.length === 1, out = [];
  const crumb = (name, scope, here) => out.push(here ? `<span class="here" aria-current="true">${esc(name)}</span>` : `<button class="crumb" data-act="mapscope" data-scope='${JSON.stringify(scope)}'>${esc(name)}</button>`);
  crumb('Whole game', one ? { d: 0 } : {}, one ? s.u == null : s.d == null);
  if (s.d != null && !one) crumb(m.folders[s.d].name, { d: s.d }, s.u == null);
  if (s.u != null) crumb(m.units[s.u].name, s, true);
  const own = m.marks.filter(k => k.s !== 'tried').length;
  $m('[data-m=bar]').innerHTML = `<nav aria-label="Where you are on the map">${out.join('<span class="sep" aria-hidden="true">/</span>')}</nav><div>`
    + (own ? `<button class="btn ghost sm" id="mapmine" data-act="mapmine">${own === 1 ? `Find ${me() === 'you' ? 'my' : 'their'} piece` : `Step through ${me() === 'you' ? 'my' : 'their'} pieces`}</button>` : '')
    + (S.canControl ? '<button class="btn sm" id="mapshare" data-act="mapshare">Share picture</button>' : '') + '</div>';
}
const refocus = id => { const b = document.getElementById(id); if (b) b.focus(); };
function zoom(scope) { open.scope = scope; open.sel = null; redraw(); $m('canvas').focus(); }
function zoomInto(hit) {
  if (!hit) return false;
  const m = G().m, u = hit.u != null ? hit.u : hit.fn != null ? m.unitOf[hit.fn] : null, d = hit.d != null ? hit.d : u != null ? m.units[u].folder : null;
  if (open.scope.u != null) return false;
  zoom(open.scope.d == null ? { d } : { d: open.scope.d, u });
  return true;
}
function at(e) {
  const r = $m('canvas').getBoundingClientRect(), x = e.clientX - r.left, y = e.clientY - r.top, L = open.L;
  for (const k of G().m.marks) { // small pieces have a bigger marker; let people hit that
    if (k.s === 'tried' || !(L.w[k.i] > 0)) continue;
    const [cx, cy] = spot(L, k.i);
    if (Math.abs(cx - x) < 8 && Math.abs(cy - y) < 8) return { fn: k.i };
  }
  for (let i = 0; i < L.w.length; i++) if (L.w[i] > 0 && x >= L.x[i] && x < L.x[i] + L.w[i] && y >= L.y[i] && y < L.y[i] + L.h[i]) return { fn: i };
  const b = L.boxes.find(b => x >= b.x && x < b.x + b.w && y >= b.y && y < b.y + b.h);
  return b ? { [b.kind]: b.id } : null;
}
function rectOf(hit) {
  const L = open.L;
  if (hit.fn != null) return L.w[hit.fn] > 0 ? { x: L.x[hit.fn], y: L.y[hit.fn], w: L.w[hit.fn], h: L.h[hit.fn] } : null;
  return L.boxes.find(b => hit[b.kind] === b.id);
}
function describe(hit, code) {
  const g = G(), m = g.m;
  if (hit.fn != null) {
    const i = hit.fn, k = m.markAt.get(i), u = m.units[m.unitOf[i]], N = g.names && g.names.layout === m.layout ? g.names : null;
    return `<b>${esc(k && k.t || N && N.names[i] || 'One piece of the game')}</b><span>${esc(sentence(m, i))}</span><span>${share(m.sizes[i] * 100 / m.bytes)} of the game, in ${esc(u.name)}</span>` + (code && N && N.code ? `<code>${esc(N.code[i].slice(0, 160))}</code>` : '');
  }
  const c = countScope(m, hit), name = hit.u != null ? m.units[hit.u].name : m.folders[hit.d].name;
  return `<b>${esc(name)}</b><span>${n(c.full)} of ${pieces(c.n)} rebuilt, ${round1(c.fullPct)} of this part</span><span>${share(c.bytes * 100 / m.bytes)} of the game${c.mine ? `, ${n(c.mine)} by ${me()}` : ''}</span>`;
}
function hover(e) {
  const tip = $m('.maptip'), hit = at(e), wrap = $m('.mapwrap');
  if (!hit) { tip.style.display = 'none'; return; }
  tip.innerHTML = describe(hit, true); tip.style.display = 'block';
  const r = wrap.getBoundingClientRect(), x = e.clientX - r.left, y = e.clientY - r.top, w = tip.offsetWidth, h = tip.offsetHeight;
  tip.style.transform = `translate(${Math.round(x + 16 + w > r.width ? Math.max(0, x - w - 12) : x + 16)}px,${Math.round(clampTo(y + 14, 0, Math.max(0, r.height - h)))}px)`;
}
function info() {
  if (!open || open.pane !== 'map') return;
  const box = $m('[data-m=info]'), sel = $m('.mapsel'), hit = open.sel, r = hit && rectOf(hit);
  sel.style.display = r ? 'block' : 'none';
  if (!r) {
    const s = open.scope;
    box.innerHTML = s.d == null || G().m.folders.length === 1 && s.u == null
      ? `<div><b>Every square is one piece of the game's code.</b><span>Bigger squares are more code. ${matchMedia('(pointer: coarse)').matches ? 'Tap' : 'Point at'} one to see what it is.</span></div>` : `<div>${describe(s.u != null ? { u: s.u } : { d: s.d })}</div>`;
    return;
  }
  Object.assign(sel.style, { left: r.x - 2 + 'px', top: r.y - 2 + 'px', width: Math.max(8, r.w + 4) + 'px', height: Math.max(8, r.h + 4) + 'px' });
  const m = G().m, into = open.scope.u != null ? '' : open.scope.d != null ? (hit.u != null ? m.units[hit.u].name : m.units[m.unitOf[hit.fn]].name) : (hit.d != null ? m.folders[hit.d].name : m.folders[m.units[m.unitOf[hit.fn]].folder].name);
  box.innerHTML = `<div>${describe(hit)}</div>${into ? `<button class="btn ghost sm" id="mapzoom" data-act="mapzoom">Zoom in on ${esc(into)}</button>` : ''}`;
}

/* Arrow keys move between what you can see at this zoom: folders, then files, then single pieces. */
function targets() {
  const L = open.L;
  if (L.boxes.length) return L.boxes.map(b => ({ hit: { [b.kind]: b.id }, x: b.x + b.w / 2, y: b.y + b.h / 2 }));
  const u = G().m.units[open.scope.u], out = [];
  for (let i = u.from; i < u.to; i++) out.push({ hit: { fn: i }, x: L.x[i] + L.w[i] / 2, y: L.y[i] + L.h[i] / 2 });
  return out;
}
function keys(e) {
  const dir = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key], s = open.scope;
  if (e.key === 'Enter' && open.sel) { e.preventDefault(); zoomInto(open.sel); if (open.scope !== s) keys({ key: 'Home', preventDefault() { } }); return; }
  if (e.key === 'Backspace' && s.d != null) {
    e.preventDefault();
    const back = s.u != null ? { u: s.u } : { d: s.d };
    if (s.u == null && G().m.folders.length === 1) return;
    zoom(s.u != null ? { d: s.d } : {}); open.sel = back; info(); return;
  }
  if (!dir && e.key !== 'Home') return;
  e.preventDefault();
  const all = targets(), r = open.sel && rectOf(open.sel);
  if (!all.length) return;
  if (!r || e.key === 'Home') { open.sel = all[0].hit; info(); return; }
  const cx = r.x + r.w / 2, cy = r.y + r.h / 2;
  let best = null, cost = Infinity;
  for (const t of all) {
    const along = (t.x - cx) * dir[0] + (t.y - cy) * dir[1], off = Math.abs((t.x - cx) * dir[1]) + Math.abs((t.y - cy) * dir[0]);
    if (along > .5 && along + off * 2 < cost) { cost = along + off * 2; best = t; }
  }
  if (best) { open.sel = best.hit; info(); }
}

/* ---------- share card ---------- */
const LOGO_PATHS = [['#08DDB0', 'M0 0H170L230 60L114 176V247H0Z M68 66V174H83L160 92L134 66Z'], ['#08DDB0', 'M126 188L197 117H303L369 183V254L333 290L390 354H304L280 330H163L126 293Z M201 190V280H250L230 254H291V190Z'], ['#A865F5', 'M205 105L254 56H330L377 103V170L310 105Z M270 32L292 10H350L400 60V98L334 32Z']];
function headline(count) {
  if (!count) return "I'm helping rebuild";
  return count === 1 ? 'I rebuilt my first piece of' : `I rebuilt ${n(count)} pieces of`;
}
function subline(mine, sum) {
  return [mine.rebuilt ? `That moved it forward by ${share(mine.pct)}.` : 'Just getting started.', `So far ${round1(sum.fullPct)} of its code is rebuilt.`];
}
function wrapText(c, text, width) {
  const lines = []; let line = '';
  for (const word of text.split(/\s+/)) { const next = line ? line + ' ' + word : word; if (line && c.measureText(next).width > width) { lines.push(line); line = word; } else line = next; }
  return line ? [...lines, line] : lines;
}
function fitText(c, text, width, maxLines, size, min) { // biggest size that fits
  for (; ; size -= 2) {
    c.font = `700 ${size}px ${FONT}`;
    const lines = wrapText(c, text, width);
    if (size <= min || (lines.length <= maxLines && lines.every(l => c.measureText(l).width <= width))) return { size, lines: lines.slice(0, maxLines) };
  }
}
function shareCard(canvas, tall, data) {
  const W = tall ? 1080 : 1200, H = tall ? 1350 : 630, c = canvas.getContext('2d');
  canvas.width = W; canvas.height = H;
  c.fillStyle = COLORS.back; c.fillRect(0, 0, W, H);
  // The map runs off the edges of the picture; the corners next to the words are cut like the DQ mark.
  const box = tall ? { x: 0, y: 0, w: W, h: 760 } : { x: 500, y: 0, w: 700, h: H }, cut = tall ? 90 : 80;
  c.save(); c.beginPath();
  if (tall) { c.moveTo(0, 0); c.lineTo(W, 0); c.lineTo(W, box.h); c.lineTo(cut, box.h); c.lineTo(0, box.h - cut); }
  else { c.moveTo(box.x, 0); c.lineTo(W, 0); c.lineTo(W, H); c.lineTo(box.x + cut, H); c.lineTo(box.x, H - cut); }
  c.closePath(); c.clip(); c.translate(box.x, box.y);
  paint(c, data.m, Object.assign(arrange(data.m, box.w, box.h, {}, false), { cutLow: cut }), markerSize(data.m, tall ? 34 : 27), true);
  c.restore();

  const x = tall ? 64 : 48, width = tall ? W - 128 : 412;
  c.textBaseline = 'alphabetic';
  const title = fitText(c, data.title, width, tall ? 2 : 3, tall ? 84 : 56, 28);
  let y = tall ? 850 : 92;
  if (data.name && !tall) { c.font = `500 20px ${FONT}`; c.fillStyle = '#b9bee0'; c.fillText(shorten(c, data.name, width), x, 62); y = 102; }
  c.fillStyle = '#eef0ff'; c.font = `500 ${tall ? 38 : 28}px ${FONT}`;
  for (const l of wrapText(c, headline(data.mine.rebuilt), width)) { c.fillText(l, x, y); y += tall ? 46 : 34; }
  y += title.size * .78 - (tall ? 22 : 12);
  c.fillStyle = COLORS.mine; c.font = `700 ${title.size}px ${FONT}`;
  for (const l of title.lines) { c.fillText(l, x, y); y += title.size * 1.04; }
  c.fillStyle = '#eef0ff'; c.font = `400 ${tall ? 30 : 21}px ${FONT}`;
  for (const part of subline(data.mine, data.sum)) {
    for (const l of wrapText(c, part, width)) { c.fillText(l, x, y); y += tall ? 40 : 29; }
    y += tall ? 6 : 8;
  }

  // Key, then who made it.
  const key = [['mine', data.mine.rebuilt ? 'My pieces' : ''], ['done', 'Rebuilt by the community'], ['none', 'Still to do']].filter(k => k[1]);
  const small = tall ? 25 : 18, foot = H - (tall ? 62 : 44);
  c.font = `400 ${small}px ${FONT}`;
  let kx = x, ky = foot - (tall ? 100 : 74) - (tall ? 0 : (key.length - 1) * 28);
  for (const [k, label] of key) {
    c.fillStyle = COLORS[k];
    if (k === 'mine') { piecePath(c, kx, ky - small * .8, small, small); c.fill(); } else c.fillRect(kx, ky - small * .8, small, small);
    c.fillStyle = '#b9bee0'; c.fillText(label, kx + small + 10, ky);
    if (tall) kx += small + 46 + c.measureText(label).width; else ky += 28;
  }
  const z = tall ? 58 : 44;
  c.save(); c.translate(x, foot - z * .76); c.scale(z / 400, z / 400);
  for (const [color, d] of LOGO_PATHS) { c.fillStyle = color; c.fill(new Path2D(d), 'evenodd'); }
  c.restore();
  const tx = x + z + 14;
  c.fillStyle = '#faf7f0'; c.font = `700 ${tall ? 32 : 23}px ${FONT}`; c.fillText('DecompQuest', tx, foot - (tall ? 12 : 9));
  c.fillStyle = '#9aa0c8'; c.font = `400 ${tall ? 23 : 16}px ${FONT}`; c.fillText(data.site, tx, foot + (tall ? 18 : 13));
  if (data.name && tall) { c.font = `500 28px ${FONT}`; c.fillStyle = '#b9bee0'; c.textAlign = 'right'; c.fillText(shorten(c, data.name, 420), W - 64, foot + 4); c.textAlign = 'left'; }
}

DQ.actions.mapshare = async () => {
  open.pane = open.el.dataset.pane = 'share';
  open.el.innerHTML = `<div class="mv"><div class="mv-head"><div><h2 id="maptitle">Share your progress</h2><p>The picture shows the game's title, your piece count and the map. Nothing else about you is in it.</p></div><button class="mv-close" data-act="mapclose" aria-label="Close">×</button></div>
    <div class="sharepane"><div class="sharepic"><canvas role="img"></canvas></div>
    <div class="shareopts"><fieldset><legend>Shape</legend>
      <label class="shapeopt"><input type="radio" name="mapshape" value="wide" checked>Wide, for posts</label>
      <label class="shapeopt"><input type="radio" name="mapshape" value="tall">Tall, for phones</label></fieldset>
      <div><label class="lbl" for="mapname" style="margin-top:0">Add a name (optional)</label><input id="mapname" class="field" maxlength="24" autocomplete="off" placeholder="Leave empty to stay anonymous"></div>
      <button class="btn" data-act="mapsave" id="mapsave">Save picture</button>
      ${canShare() ? '<button class="btn ghost" data-act="mapsend">Share</button>' : ''}
      <small data-m="said" role="status"></small>
      <button class="btn ghost sm" data-act="mapback">Back to the map</button></div></div></div>`;
  open.el.querySelectorAll('[name=mapshape]').forEach(r => r.addEventListener('change', drawShare));
  $m('#mapname').addEventListener('input', drawShare);
  drawShare(); refocus('mapsave');
  // Without this the first picture could be drawn before the font has loaded.
  try { await Promise.all([400, 500, 700].map(w => document.fonts.load(`${w} 30px "Space Grotesk"`))); } catch (e) { }
  if (open && open.pane === 'share') drawShare();
};
const isTall = () => $m('[name=mapshape]:checked').value === 'tall';
function drawShare() {
  const g = G(), cv = $m('.sharepic canvas');
  shareCard(cv, isTall(), { m: g.m, title: open.title, mine: g.view.mine, sum: g.sum, site, name: $m('#mapname').value.trim() });
  cv.setAttribute('aria-label', `${headline(g.view.mine.rebuilt)} ${open.title}. ${subline(g.view.mine, g.sum).join(' ')}`);
}
function canShare() {
  try { return !!navigator.canShare && navigator.canShare({ files: [new File(['x'], 'x.png', { type: 'image/png' })] }); } catch (e) { return false; }
}
async function picture() {
  drawShare();
  const blob = await new Promise(done => $m('.sharepic canvas').toBlob(done, 'image/png'));
  if (!blob) throw new Error('Your browser could not make the picture. Nothing was changed. Try again, or open DecompQuest in another browser.');
  const slug = open.title.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'game';
  return new File([blob], `decompquest-${slug}${isTall() ? '-tall' : ''}.png`, { type: 'image/png' });
}
const say = text => { if (open && open.pane === 'share') $m('[data-m=said]').textContent = text; };
DQ.actions.mapsave = async () => {
  try {
    const file = await picture(), a = document.createElement('a');
    a.href = URL.createObjectURL(file); a.download = file.name; a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 10000);
    say('Saved to your downloads.');
  } catch (e) { say(e.message); }
};
DQ.actions.mapsend = async () => {
  try { await navigator.share({ files: [await picture()] }); say('Shared.'); }
  catch (e) { if (e.name !== 'AbortError') say('Your browser would not share the picture. Use Save picture and post it from your downloads.'); }
};
DQ.map = { index, arrange, paint, shareCard, store }; // for measuring from the browser console
})();
