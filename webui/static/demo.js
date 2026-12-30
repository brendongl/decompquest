/* Demo: compile and check a small original game with no sign-in, game file or internet. Registers with DQ (see dq.js).

   What is real: the C compiler and the byte check run in the app (app/demo) for every try, and the game on
   screen runs the bytes that come back (see CPU below). What is recorded: the AI's answers, and the page says so.
   The demo is its own full page on top of #app, so the app's regular redraws never disturb it, and it saves nothing. */
'use strict';
(() => {
  const el = (s, root = document) => root.querySelector(s);
  const safe = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const bytesOf = hex => Uint8Array.from((hex || '').match(/../g) || [], h => parseInt(h, 16));
  const small = () => matchMedia('(max-width:760px)').matches;
  const calm = () => matchMedia('(prefers-reduced-motion: reduce)').matches;

  /* ---------- the DQ-1, a make-believe console: see app/demo/README.md ---------- */
  const NAMES = ['scroll', 'hero_y', 'speed', 'on_roof', 'button', 'ground', 'score', 'streak', 'steam'];
  const ALU = [(a, b) => a + b, (a, b) => a - b, Math.imul, (a, b) => b ? a / b : 0, (a, b) => b ? a % b : 0,
    (a, b) => a & b, (a, b) => a | b, (a, b) => a ^ b, (a, b) => a << b, (a, b) => a >> b,
    (a, b) => a < b, (a, b) => a <= b, (a, b) => a === b, (a, b) => a !== b, (a, b) => a > b, (a, b) => a >= b];
  const regs = new Int32Array(16);
  function run(code, mem, args) {
    regs.fill(0); args.forEach((v, i) => { regs[i] = v; });
    // The step limit only matters for code a visitor changed: an endless loop just ends the call.
    for (let pc = 0, steps = 0; pc >= 0 && pc + 3 < code.length && steps < 4000; steps++) {
      const op = code[pc], a = code[pc + 1] & 15, b = code[pc + 2], c = code[pc + 3], wide = (b << 8 | c) << 16 >> 16;
      pc += 4;
      if (op >= 0x40 && op < 0x50) regs[a] = ALU[op - 0x40](regs[b & 15], regs[c & 15]);
      else if (op >= 0x60 && op < 0x70) regs[a] = ALU[op - 0x60](regs[b & 15], c << 24 >> 24);
      else if (op === 0x10) regs[a] = wide;
      else if (op === 0x11) regs[a] = mem[wide];
      else if (op === 0x12) mem[wide] = regs[a];
      else if (op === 0x13) regs[a] = regs[b & 15];
      else if (op === 0x20) { if (!regs[a]) pc += wide * 4; }
      else if (op === 0x21) { if (regs[a]) pc += wide * 4; }
      else if (op === 0x22) pc += wide * 4;
      else break; // 0x2F, return
    }
    return regs[0];
  }

  /* ---------- Kettle Hop: this page draws, the rebuilt pieces decide ---------- */
  const DOT = [
    '......obbbbbbo........',
    '.....obo....obo.......',
    '.....bo..oo..ob.......',
    '.....bo.obbo.ob....oo.',
    '....oooooooooooo..obbo',
    '...ohhhbbbbbbbbbo.obo.',
    '..ohhhbbbbbbbbbbboobo.',
    '..ohhbbbbbbeebbeebbbo.',
    '.ohhbbbbbbbewbbewbbo..',
    '.ohbbbbbbbbeebbeebbo..',
    '.obbbbbbbbbbbbbbbbo...',
    '.osbbbbbbbbbboobbbo...',
    '.ossbbbbbbbbbbbbbso...',
    '..osssbbbbbbbbsso.....',
    '...ossssssssssso......',
    '....ooooooooooo.......'];
  const LEGS = [[[5, 0], [11, 0]], [[4, 1], [12, 0]], [[6, 0], [10, 1]], [[6, -1], [9, -1]]];
  const PLAIN = ['#8d94c6', '#b4b9e2', '#626aa3', '#21264d', '#3d447a', '#14172f', '#9aa0c8', '#2f3566', '#e4e7ff'];
  const TILE = 16, STREET = 26;

  class Game {
    constructor(canvas) {
      this.canvas = canvas; this.ctx = canvas.getContext('2d');
      this.code = new Map(); this.reset();
    }
    reset() {
      this.mem = new Int32Array(64); this.code.clear(); this.taken = new Set(); this.sparks = [];
      this.time = 0; this.manual = -1e9; this.held = false; this.hold = 0; this.wipe = null; this.cache = {};
      this.mem[1] = 104;
    }
    get(name) { return this.mem[NAMES.indexOf(name)]; }
    set(name, v) { this.mem[NAMES.indexOf(name)] = v; }
    has(id, without) { return id !== without && this.code.has(id); }
    call(id, ...args) { return run(this.code.get(id), this.mem, args); }
    install(id, bytes, wipe) {
      this.code.set(id, bytes); this.cache = {};
      this.wipe = wipe ? { id, x: 0 } : null;
    }
    size() {
      const box = this.canvas.parentElement.getBoundingClientRect(), dpr = window.devicePixelRatio || 1;
      if (!box.width) return;
      const s = Math.max(1, Math.round(Math.min(box.width * dpr / 240, box.height * dpr / 150)));
      this.W = Math.ceil(box.width * dpr / s); this.H = Math.ceil(box.height * dpr / s);
      this.canvas.width = this.W; this.canvas.height = this.H;
      this.canvas.style.width = this.W * s / dpr + 'px'; this.canvas.style.height = this.H * s / dpr + 'px';
      this.heroX = Math.floor(this.W * .3); this.cache = {};
    }
    roof(x) { return Math.max(0, Math.min(400, this.call('roof_height', x))); }
    chimney(tile) { return this.code.has('chimney_at') ? Math.max(0, Math.min(200, this.call('chimney_at', tile))) : 0; }
    groundAt(px) {
      if (!this.code.has('roof_height')) return 0;
      const tile = Math.floor(px / TILE), inner = px - tile * TILE;
      return this.roof(tile) + (inner > 0 && inner < 15 ? this.chimney(tile) : 0);
    }
    sugarY(tile) {
      if (!this.code.has('sugar_at') || this.taken.has(tile)) return 0;
      const up = this.call('sugar_at', tile);
      return up ? this.roof(tile) + up : 0;
    }
    tick() {
      this.time++;
      const here = this.get('scroll') + this.heroX;
      // Nobody at the controls: hop at the next chimney or step up. Any key or tap takes over for a while.
      if (this.time - this.manual > 400) {
        if (this.hold > 0) this.hold--;
        else if (this.get('on_roof')) {
          const now = this.groundAt(here), reach = this.get('streak') > 4 ? 30 : 15;
          if (this.groundAt(here + reach) > now + 4) this.hold = 22;
        }
        this.set('button', this.hold > 0 ? 1 : 0);
      } else this.set('button', this.held ? 1 : 0);
      if (this.code.has('hop')) this.call('hop');
      if (this.code.has('walk_on')) this.call('walk_on');
      this.set('ground', this.groundAt(this.get('scroll') + this.heroX));
      if (this.code.has('fall_and_land')) this.call('fall_and_land');
      if (this.get('steam') > 0) this.set('steam', this.get('steam') - 1);
      if (this.code.has('touching')) {
        const x = this.get('scroll') + this.heroX, first = Math.floor(x / TILE) - 2;
        for (let t = first; t < first + 5; t++) {
          const y = this.sugarY(t); if (!y) continue;
          const dx = t * TILE + 8 - x, dy = y - (this.get('hero_y') + 9);
          if (this.call('touching', dx, dy)) {
            this.taken.add(t);
            for (let i = 0; i < 7; i++) this.sparks.push({ x: t * TILE + 8, y, vx: Math.cos(i * .9) * 1.3, vy: Math.sin(i * .9) * 1.3 + .6, life: 20 });
            if (this.code.has('add_score')) this.call('add_score');
          } else if (dx < -24) { this.taken.add(t); this.set('streak', 0); }
        }
      }
      this.sparks = this.sparks.filter(p => { p.x += p.vx; p.y += p.vy; p.vy -= .1; return --p.life > 0; });
      if (this.wipe && (this.wipe.x += this.W / 32) > this.W) this.wipe = null;
    }
    paints(without) {
      const key = this.has('paint', without) ? 'colour' : 'plain';
      return this.cache[key] = this.cache[key] || (key === 'plain' ? PLAIN
        : PLAIN.map((_, i) => '#' + (this.call('paint', i) & 0xfff).toString(16).padStart(3, '0')));
    }
    draw() {
      if (!this.W) return;
      const g = this.ctx;
      if (!this.wipe) { this.scene(g); return; }
      this.scene(g, this.wipe.id);
      g.save(); g.beginPath(); g.rect(0, 0, this.wipe.x, this.H); g.clip(); this.scene(g); g.restore();
      g.fillStyle = '#7cf2c4'; g.fillRect(Math.floor(this.wipe.x), 0, 2, this.H);
    }
    scene(g, without) {
      const { W, H } = this, on = id => this.has(id, without), P = this.paints(without), scroll = this.get('scroll');
      const base = H - STREET; // the street; heights count up from here
      // sky
      if (on('sky_color')) {
        const rows = 12, h = Math.ceil((base - 12) / rows);
        for (let r = 0; r < rows; r++) {
          g.fillStyle = '#' + (this.call('sky_color', r) & 0xfff).toString(16).padStart(3, '0');
          g.fillRect(0, r * h, W, r === rows - 1 ? H : h);
          if (r) for (let x = r % 2; x < W; x += 2) g.fillRect(x, r * h - 1, 1, 1); // soft, dithered edge
        }
      } else {
        g.fillStyle = '#10122a'; g.fillRect(0, 0, W, H);
        g.fillStyle = '#1a1e3f';
        for (let x = TILE - scroll % TILE; x < W; x += TILE) g.fillRect(x, 0, 1, H);
        for (let y = base % TILE; y < H; y += TILE) g.fillRect(0, y, W, 1);
      }
      if (on('star_at')) {
        for (let y = 0; y < 13; y++) for (let x = 0; x < W / 6; x++) {
          if (!this.call('star_at', x, y)) continue;
          const blink = (this.time >> 4) + x * 3 + y * 5;
          g.fillStyle = blink % 11 ? '#fff6d8' : '#b9a7d8';
          g.fillRect(x * 6 + y % 3, y * 6 + 3 + x % 4, 1, 1);
        }
        const mx = Math.floor(W * .78), my = 34, r = 13;
        for (let y = -r; y <= r; y++) { const w = Math.floor(Math.sqrt(r * r - y * y)); g.fillStyle = P[8]; g.fillRect(mx - w, my + y, w * 2 + 1, 1); }
        g.fillStyle = '#d9d2c4'; g.fillRect(mx - 6, my - 5, 5, 4); g.fillRect(mx + 3, my + 2, 4, 4); g.fillRect(mx - 4, my + 5, 3, 2);
      }
      if (on('roof_height')) { this.far(g, on); this.houses(g, on, P, scroll, base); }
      if (on('sugar_at')) for (let t = Math.floor(scroll / TILE); t * TILE < scroll + W; t++) {
        const y = this.sugarY(t); if (!y) continue;
        const x = t * TILE + 4 - scroll, top = base - y - 4 + (Math.floor(this.time / 12) + t) % 3;
        g.fillStyle = P[5]; g.fillRect(x - 1, top - 1, 9, 9);
        g.fillStyle = P[8]; g.fillRect(x, top, 7, 7);
        g.fillStyle = on('paint') ? '#cbb9d6' : '#9aa0c8'; g.fillRect(x, top + 5, 7, 2); g.fillRect(x + 5, top, 2, 7);
      }
      for (const p of this.sparks) { g.fillStyle = p.life % 4 < 2 ? P[6] : P[8]; g.fillRect(Math.round(p.x - scroll), Math.round(base - p.y), 2, 2); }
      if (on('hero_frame')) this.dot(g, on, P, base);
    }
    far(g, on) {
      const shift = Math.floor(this.get('scroll') / 3), base = this.H - STREET;
      g.fillStyle = on('sky_color') ? (on('paint') ? '#5b2a5e' : '#2a2750') : '#161a38';
      for (let x = -(shift % 10); x < this.W; x += 10) {
        const t = Math.floor((x + shift) / 10), h = 34 + this.roof(t + 23) % 37;
        g.fillRect(x, base - h - 18, 10, h + 60);
      }
    }
    houses(g, on, P, scroll, base) {
      const house = TILE * 5;
      for (let n = Math.floor(scroll / house); n * house < scroll + this.W; n++) {
        const x = n * house - scroll, h = this.roof(n * 5), top = base - h;
        for (let i = 0; i < 5; i++) {
          const c = on('chimney_at') ? this.chimney(n * 5 + i) : 0;
          if (!c) continue;
          const cx = x + i * TILE + 2;
          g.fillStyle = P[7]; g.fillRect(cx, top - c, 12, c);
          g.fillStyle = P[5]; for (let y = 4; y < c; y += 4) g.fillRect(cx + (y % 8 ? 3 : 7), top - c + y, 3, 1);
          g.fillStyle = P[4]; g.fillRect(cx - 1, top - c, 14, 3);
        }
        g.fillStyle = P[5]; g.fillRect(x, top, house, this.H - top);
        g.fillStyle = P[3]; g.fillRect(x + 1, top + 4, house - 2, this.H - top);
        g.fillStyle = P[4]; g.fillRect(x - 1, top, house + 2, 5);
        g.fillStyle = P[5]; g.fillRect(x + 1, top + 5, house - 2, 1);
        for (let i = 0; i < house - 3; i += 6) g.fillRect(x + i + 3, top + 3, 1, 2);
        for (let f = 0; top + 13 + f * 18 < this.H; f++) for (let i = 0; i < 4; i++) {
          const wx = x + 9 + i * 18, wy = top + 13 + f * 18;
          const lit = on('window_lit') && this.call('window_lit', n * 4 + i, f, this.time);
          g.fillStyle = P[5]; g.fillRect(wx, wy, 9, 11);
          if (lit) { g.fillStyle = P[6]; g.fillRect(wx + 1, wy + 1, 7, 9); g.fillStyle = P[5]; g.fillRect(wx + 4, wy + 1, 1, 9); g.fillRect(wx + 1, wy + 5, 7, 1); }
        }
      }
    }
    dot(g, on, P, base) {
      const frame = ((this.call('hero_frame', this.time) % 4) + 4) % 4, x = this.heroX - 10;
      const float = this.code.has('fall_and_land') ? 0 : Math.round(Math.sin(this.time / 18) * 2);
      const feet = base - this.get('hero_y') + float, top = feet - DOT.length - 2 + (frame === 1 ? 1 : 0);
      const key = { o: P[5], b: P[0], h: P[1], s: P[2], e: P[5], w: P[8] };
      DOT.forEach((row, y) => { for (let i = 0; i < row.length; i++) if (row[i] !== '.') { g.fillStyle = key[row[i]]; g.fillRect(x + i, top + y, 1, 1); } });
      g.fillStyle = P[5];
      for (const [lx, up] of LEGS[frame]) g.fillRect(x + lx, feet - 3 - up, 3, 3);
      const steam = this.get('steam');
      if (on('steam_size') && steam > 0) {
        const age = 24 - steam;
        for (let i = 0; i < 3; i++) {
          const r = Math.max(0, Math.min(12, this.call('steam_size', Math.min(23, age + i * 3)) - i));
          const cx = x + 20 - age - i * 5, cy = top + 1 - age / 2 + i * 4;
          g.fillStyle = i === 1 ? '#cfd3ee' : '#f3f4ff';
          for (let y = -r; y <= r; y++) { const w = Math.floor(Math.sqrt(r * r - y * y)); g.fillRect(Math.round(cx - w), Math.round(cy + y), w * 2 + 1, 1); }
        }
      }
    }
  }

  /* ---------- the page ---------- */
  let page = null, game = null, data = null, stopped = true, moving = false, runId = 0, tries = 0, micros = 0, picked = null;
  const state = new Map(); // piece id -> {status, percent, code}

  const wait = ms => new Promise(done => setTimeout(done, ms));
  const paint = code => safe(code).replace(/(0x[0-9a-fA-F]+|\b\d+\b)|\b(int|void|if|else|while|return)\b|\b(\w+)(?=\()/g,
    (m, n, k, f) => n ? `<i class="n">${m}</i>` : k ? `<i class="k">${m}</i>` : `<i class="f">${m}</i>`);

  function shell() {
    const p = document.createElement('main');
    p.id = 'dq-demo'; p.tabIndex = -1; p.className = 'demo'; p.setAttribute('aria-label', 'One-minute demo');
    p.innerHTML = `<header class="demo-top"><img src="icon.svg" width="26" height="26" alt=""><b>DecompQuest</b><span class="demo-tag">One-minute demo</span>
        <button class="btn ghost sm" data-act="demodone">Close demo</button></header>
      <div class="demo-main">
        <section class="demo-left">
          <div class="demo-screen"><canvas role="img" aria-label="Kettle Hop, a small game about a kettle hopping over rooftops"></canvas>
            <div class="demo-title"><b>Kettle Hop</b><span>A small game with its code missing.<br>Let’s rebuild it.</span></div>
            <div class="demo-score mono hidden"></div><div class="demo-news" aria-live="polite"></div>
            <button class="demo-play hidden" type="button">Play the game</button></div>
          <div class="demo-maphead"><b class="demo-count"></b><span class="demo-maphint">Each block is one piece of code</span></div>
          <div class="demo-map"></div>
        </section>
        <section class="demo-work card"></section>
      </div>
      <p class="demo-honest"></p>`;
    return p;
  }

  function drawMap(landed) {
    const rows = small() ? 4 : 2, total = data.pieces.reduce((n, p) => n + p.original.length, 0);
    let out = '', used = 0, row = 0;
    data.pieces.forEach((p, i) => {
      if (i === 0) out += '<div>';
      else if (row < rows - 1 && used >= total * (row + 1) / rows - p.original.length / 2) { out += '</div><div>'; row++; }
      used += p.original.length;
      const s = state.get(p.id) || { status: '' };
      const say = { '': 'not rebuilt yet', busy: 'being rebuilt', miss: 'not matching yet', ok: 'matches', own: 'changed by you' }[s.status];
      out += `<button type="button" class="sq ${s.status} ${picked === p.id ? 'picked' : ''} ${landed === p.id ? 'land' : ''}" data-piece="${safe(p.id)}" style="flex-grow:${p.original.length};--p:${s.percent || 0}%" ${done() ? '' : 'disabled'} aria-label="${safe(p.title)}: ${say}"><span>${safe(p.short)}</span></button>`;
    });
    el('.demo-map', page).innerHTML = out + '</div>';
    const ok = data.pieces.filter(p => (state.get(p.id) || {}).status === 'ok').length;
    el('.demo-count', page).textContent = `${ok} of ${data.pieces.length} pieces match`;
  }
  const done = () => stopped && data && data.pieces.every(p => state.has(p.id));

  const cells = (rows, side) => rows.map(r => {
    const a = r[side], b = r[side === 'o' ? 'r' : 'o'];
    return `<span>${[0, 2, 4, 6].map(i => { const v = a.slice(i, i + 2); return `<i class="${v && v === b.slice(i, i + 2) ? 'same' : 'diff'}">${v || '··'}</i>`; }).join('')}</span>`;
  }).join('');
  function compareView(res) {
    if (res.error) return `<p class="demo-error">This code has a mistake in it, so it could not be built. ${safe(res.error)}</p>`;
    return `<div class="demo-bytes mono"><div><h3>Original game</h3><p>${cells(res.rows, 'o')}</p></div><div><h3>Rebuilt</h3><p>${cells(res.rows, 'r')}</p></div></div>`;
  }
  const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;

  function workPanel(piece, number, attempt) {
    const t = piece.tries[attempt];
    const before = attempt ? new Set(piece.tries[attempt - 1].code.split('\n').map(s => s.trim())) : null;
    el('.demo-work', page).innerHTML = `<div class="demo-head"><small>Piece ${number + 1} of ${data.pieces.length}</small><h1>${safe(piece.title)}</h1></div>
      <ol class="demo-steps"><li class="now">AI writes a piece</li><li>It is built</li><li>It is compared</li></ol>
      <div class="demo-from"><span class="pill warn">Recorded AI answer</span><small>${attempt ? `Try ${attempt + 1}, after seeing what was wrong` : 'Try 1'}</small></div>
      <pre class="demo-code mono">${t.code.trimEnd().split('\n').map(line => `<span class="${before && line.trim() && !before.has(line.trim()) ? 'new' : ''}">${paint(line) || ' '}</span>`).join('')}</pre>
      <div class="demo-out"></div>
      <div class="demo-verdict"><div class="bar"><b></b></div><strong class="mono"></strong><p></p></div>`;
  }
  const stage = n => page.querySelectorAll('.demo-steps li').forEach((li, i) => { li.className = i < n ? 'was' : i === n ? 'now' : ''; });

  async function playTry(piece, number, attempt, id, pace) {
    const t = piece.tries[attempt], last = attempt === piece.tries.length - 1, quiet = calm();
    workPanel(piece, number, attempt);
    const lines = [...page.querySelectorAll('.demo-code span')];
    if (!quiet) {
      lines.forEach(l => { l.style.visibility = 'hidden'; });
      for (const l of lines) { l.style.visibility = ''; await wait(pace(480) / lines.length); if (id !== runId) return; }
      await wait(pace(120));
    } else await wait(pace(600));
    if (id !== runId) return;
    stage(1);
    const [res] = await Promise.all([api('api/demo/check', { piece: piece.id, code: t.code }), wait(pace(220))]);
    if (id !== runId) return;
    tries++; micros += res.micros;
    stage(2);
    el('.demo-out', page).innerHTML = compareView(res);
    const bar = el('.demo-verdict b', page), pct = el('.demo-verdict strong', page), text = el('.demo-verdict p', page);
    if (!quiet && !res.error) { // sweep over the bytes; each one was already compared by the app
      const both = [...page.querySelectorAll('.demo-bytes p')].map(p => [...p.children]), n = both[0].length;
      both.flat().forEach(c => c.classList.add('todo'));
      const began = performance.now(), span = pace(480);
      for (let shown = 0; shown < n;) {
        const upto = Math.min(n, Math.ceil((performance.now() - began) / span * n));
        for (; shown < upto; shown++) both.forEach(side => side[shown].classList.remove('todo'));
        bar.style.width = res.percent * shown / n + '%'; pct.textContent = Math.floor(res.percent * shown / n) + '%';
        await wait(16); if (id !== runId) return;
      }
    }
    stage(3);
    bar.style.width = res.percent + '%'; pct.textContent = res.percent + '%';
    el('.demo-verdict', page).classList.add(res.ok ? 'ok' : 'miss');
    if (res.ok) {
      text.textContent = `All ${res.total} numbers are the same. This piece counts.`;
      state.set(piece.id, { status: 'ok', percent: 100, code: t.code, bytes: res.bytes });
      el('.demo-title', page).classList.add('gone');
      game.install(piece.id, bytesOf(res.bytes), !quiet);
      if (piece.id === 'add_score') el('.demo-score', page).classList.remove('hidden');
      news(piece.effect);
      if (!moving) game.draw();
    } else {
      text.textContent = res.error ? 'It could not be built, so it does not count.' : `Close, but ${plural(res.wrong, 'number')} ${res.wrong === 1 ? 'is' : 'are'} wrong, so it does not count.${last ? '' : ' The AI tries again.'}`;
      state.set(piece.id, { status: 'miss', percent: res.percent });
    }
    drawMap(res.ok ? piece.id : '');
    await wait(pace(res.ok ? 420 : 1650));
  }

  function news(text) {
    const n = el('.demo-news', page); n.innerHTML = `<span>${safe(text)}</span>`;
  }

  async function play() {
    const id = ++runId, began = performance.now();
    stopped = false; tries = 0; micros = 0; picked = null; state.clear(); game.reset(); drawMap();
    // Slow computer or busy browser: shorten the pauses so the whole demo still ends well inside a minute.
    const pace = ms => performance.now() - began > 48000 ? ms / 6 : ms;
    el('.demo-work', page).innerHTML = `<div class="demo-head"><h1>Sit back and watch</h1></div>
      <p class="demo-lead">An old game is one long row of numbers. How it was written is lost.</p>
      <p class="demo-lead">The AI writes it again, one piece at a time, and we compare the numbers with the original.</p>
      <p class="demo-lead">Green means exactly the same. This plays by itself and takes less than a minute.</p>`;
    await wait(2800);
    for (let i = 0; i < data.pieces.length; i++) {
      const piece = data.pieces[i];
      for (let a = 0; a < piece.tries.length; a++) {
        if (id !== runId) return;
        if (!a) { state.set(piece.id, { status: 'busy' }); drawMap(); }
        await playTry(piece, i, a, id, pace);
      }
    }
    if (id !== runId) return;
    stopped = true;
    finish();
  }

  function finish() {
    picked = null; drawMap();
    const all = data.pieces.every(p => ['ok', 'own'].includes(state.get(p.id).status));
    const own = data.pieces.filter(p => state.get(p.id).status === 'own').length;
    el('.demo-maphint', page).textContent = 'Pick a block to change its code';
    news(own ? 'Running your version' : !moving ? 'The whole game runs again' : small() ? 'Your turn: tap to hop' : 'Your turn: press Space or click to hop');
    const time = micros < 1000 ? 'less than a thousandth of a second' : `${(micros / 1000).toFixed(1)} thousandths of a second`;
    el('.demo-work', page).innerHTML = all ? `<div class="demo-end">${own ? `<h1>This is your version now.</h1>
      <p class="demo-lead">You changed ${plural(own, 'piece')}, so the game no longer matches the original. Pick an amber block to put it back.</p>` : `<h1>The whole game matches.</h1>
      <p class="demo-lead">All ${data.pieces.length} pieces are the same as the original. It took the AI ${tries} tries.</p>
      <p class="demo-lead">The game you see is running on the pieces that were just built.</p>`}
      <button class="btn demo-go" data-act="demoreal">Now do it for a real game</button>
      <div class="demo-more"><h2>Do not take our word for it</h2>
      <p>Pick any block and change a number. You will see the check fail, and the game change.</p>
      <div class="pills"><button type="button" class="btn ghost sm" data-try="hop">Change the hop</button><button type="button" class="btn ghost sm" data-try="paint">Change the colours</button><button type="button" class="btn ghost sm" data-try="*">Watch again</button></div></div>
      <small>Building and comparing took ${time}. Kettle Hop is our own little game. A real one takes much longer and needs your own copy.</small></div>`
      : `<div class="demo-end"><h1>Something did not match.</h1><p class="demo-lead">The demo should end with every block green, and it did not. Your setup is not affected. Please watch it again, and report it if it happens twice.</p>
      <div class="pills"><button type="button" class="btn" data-try="*">Watch again</button><button class="btn ghost" data-act="demodone">Close demo</button></div></div>`;
  }

  function edit(id) {
    const piece = data.pieces.find(p => p.id === id), s = state.get(id); if (!piece || !s) return;
    picked = id; drawMap();
    el('.demo-work', page).innerHTML = `<div class="demo-head"><small>Your turn</small><h1>${safe(piece.title)}</h1></div>
      <label class="demo-from" for="demo-edit"><small>Change a number, then check it. ${id === 'paint' ? 'These numbers are colours.' : ''}</small></label>
      <textarea id="demo-edit" class="demo-code mono" spellcheck="false" autocapitalize="off" autocomplete="off" maxlength="4000">${safe(s.code)}</textarea>
      <div class="pills"><button type="button" class="btn" data-try="check">Check my change</button><button type="button" class="btn ghost" data-try="undo">Put the original back</button></div>
      <div class="demo-out"></div><div class="demo-verdict"><div class="bar"><b></b></div><strong class="mono"></strong><p role="status"></p></div>
      <div class="demo-back"><button type="button" class="btn ghost sm" data-try="back">Back</button><button class="btn sm" data-act="demodone">Now do it for a real game</button></div>`;
  }
  async function check(code) {
    const id = picked, piece = data.pieces.find(p => p.id === id), token = runId;
    const res = await api('api/demo/check', { piece: id, code });
    if (token !== runId || picked !== id || !page) return;
    el('.demo-out', page).innerHTML = compareView(res);
    const v = el('.demo-verdict', page); v.className = 'demo-verdict ' + (res.ok ? 'ok' : 'miss');
    el('b', v).style.width = res.percent + '%'; el('strong', v).textContent = res.percent + '%';
    el('p', v).textContent = res.ok ? `All ${res.total} numbers are the same as the original.`
      : res.error ? 'The game keeps the last version that worked.'
        : `${plural(res.wrong, 'number')} different, so it no longer matches the original. It still runs: look at the game.`;
    if (!res.error) {
      state.set(id, { status: res.ok ? 'ok' : 'own', percent: res.percent, code });
      game.install(id, bytesOf(res.bytes), !calm()); if (!moving) game.draw();
      news(res.ok ? piece.effect : 'Running your version');
      if (small()) setTimeout(() => { if (page && picked === id) scrollTo({ top: 0, behavior: calm() ? 'auto' : 'smooth' }); }, 1300);
    }
    drawMap();
  }

  function showError(err) {
    if (!page) return;
    runId++; stopped = true;
    el('.demo-work', page).innerHTML = `<div class="demo-end"><h1>The demo stopped</h1><p class="demo-lead">${safe(err.message || 'Something unexpected happened. Your setup is not affected.')}</p>
      <div class="pills"><button type="button" class="btn" data-try="*">Try again</button><button class="btn ghost" data-act="demodone">Close demo</button></div></div>`;
  }
  const start = () => play().catch(showError);

  function loop() {
    let last = performance.now(), owed = 0, token = page;
    const frame = now => {
      if (page !== token || !page) return;
      if (moving) {
        owed = Math.min(owed + (now - last) * .06, 6); // 60 game steps a second on any screen
        for (; owed >= 1; owed--) game.tick();
        game.draw();
        const s = el('.demo-score', page); s.textContent = String(game.get('score')).padStart(5, '0');
      }
      last = now; requestAnimationFrame(frame);
    };
    requestAnimationFrame(frame);
  }

  const onKey = e => {
    if (!page) return;
    if (e.key === 'Escape' && e.type === 'keydown' && e.target.tagName !== 'TEXTAREA') { DQ.actions.demodone(); return; }
    if (e.key !== ' ' || /^(TEXTAREA|BUTTON|INPUT)$/.test(e.target.tagName)) return;
    e.preventDefault(); game.held = e.type === 'keydown'; if (game.held) game.manual = game.time;
  };
  const onSize = () => { if (page) { game.size(); game.draw(); drawMap(); } };

  function wire() {
    page.addEventListener('click', e => {
      const sq = e.target.closest('[data-piece]'), t = e.target.closest('[data-try]');
      if (sq && done()) edit(sq.dataset.piece);
      if (e.target.closest('.demo-play')) { moving = true; e.target.classList.add('hidden'); }
      if (!t) return;
      const what = t.dataset.try;
      if (what === '*') { if (!stopped) return; el('.demo-title', page).classList.remove('gone'); el('.demo-score', page).classList.add('hidden'); el('.demo-news', page).innerHTML = ''; el('.demo-maphint', page).textContent = 'Each block is one piece of code'; start(); }
      else if (what === 'back') finish();
      else if (what === 'check') check(el('#demo-edit').value).catch(showError);
      else if (what === 'undo') { const p = data.pieces.find(x => x.id === picked), code = p.tries[p.tries.length - 1].code; el('#demo-edit').value = code; check(code).catch(showError); }
      else edit(what);
    });
    const c = el('.demo-screen', page);
    c.addEventListener('pointerdown', e => { if (e.target.closest('button')) return; page.focus({ preventScroll: true }); game.held = true; game.manual = game.time; });
    window.addEventListener('pointerup', letGo); window.addEventListener('pointercancel', letGo);
    window.addEventListener('keydown', onKey); window.addEventListener('keyup', onKey); window.addEventListener('resize', onSize);
  }
  const letGo = () => { if (game) game.held = false; };

  function styles() {
    if (el('link[href="demo.css"]')) return Promise.resolve();
    return new Promise(ready => {
      const l = document.createElement('link'); l.rel = 'stylesheet'; l.href = 'demo.css'; l.onload = l.onerror = ready;
      document.head.append(l);
    });
  }

  async function open() {
    if (page) return;
    const [fresh] = await Promise.all([api('api/demo'), styles()]);
    if (page) return;
    data = fresh; page = shell(); document.body.append(page); document.body.classList.add('in-demo');
    el('#app').inert = true; scrollTo(0, 0);
    const honest = el('.demo-honest', page); honest.textContent = 'The AI’s answers were recorded earlier, mistakes included. The building and comparing happen now. Nothing on this computer is changed.';
    honest.title = `Written by ${data.model} on ${new Date(data.recorded + 'T12:00').toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: 'numeric' })}`;
    game = new Game(el('canvas', page)); game.size(); moving = !calm();
    el('.demo-play', page).classList.toggle('hidden', moving);
    wire(); page.focus({ preventScroll: true }); game.draw(); loop(); start();
  }
  function close() {
    runId++; stopped = true;
    if (page) page.remove();
    page = null; game = null; document.body.classList.remove('in-demo'); el('#app').inert = false;
    window.removeEventListener('pointerup', letGo); window.removeEventListener('pointercancel', letGo);
    window.removeEventListener('keydown', onKey); window.removeEventListener('keyup', onKey); window.removeEventListener('resize', onSize);
  }

  DQ.actions.demo = open;
  // Close and show the first setup screen (or the dashboard when setup is already finished).
  // "Now do it for a real game" means just that: straight to looking for games.
  DQ.actions.demoreal = async () => {
    await DQ.actions.demodone();
    if (S.config.setupDone) { W.forceWizard = true; W.showDone = false; W.selected = null; }
    return S.canConfigure ? wizardActions.findgames() : undefined;
  };
  DQ.actions.demodone = async () => { close(); W.err = ''; wizardActions.demodone(); scrollTo(0, 0); await refresh(); };
})();
