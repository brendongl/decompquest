/* DecompQuest UI: setup wizard + dashboard (desktop + phone). Plain JS, relative URLs so it also works
   behind the relay at /s/<code>/. */
'use strict';
const $ = (s, el = document) => el.querySelector(s);
const col = c => /^#[0-9a-fA-F]{3,8}$/.test(String(c || '')) ? c : '#2980b9';
const num = v => (Number.isFinite(+v) ? +v : 0);
const safeUrl = u => /^https:\/\/github\.com\//.test(String(u || '')) ? u : '';
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const LOGO = (s = 22) => `<img src="${s <= 32 ? 'icon.svg' : 'logo.svg'}" width="${s}" height="${s}" alt="" style="object-fit:contain;flex-shrink:0">`;

// The page is alive but the program behind it does not answer. On the same computer that nearly always means it was closed.
const HERE = ['127.0.0.1', 'localhost', '[::1]'].includes(location.hostname);
const REOPEN = !HERE ? 'Make sure the computer is on and DecompQuest is open there.' : /Win/.test(navigator.platform) ? 'Open DecompQuest from the Start menu to carry on.' : 'Open DecompQuest again to carry on.';
const LOST = 'DecompQuest did not answer. Check the connection and try again.';
const keepLogo = new Image(); keepLogo.src = 'logo.svg'; // loaded now, because a closed app cannot send it any more
const closedPage = () => `<div class="wiz closed" role="status"><div style="margin-bottom:6px">${LOGO(56)}</div><h1>${HERE ? 'DecompQuest is closed' : 'DecompQuest is offline'}</h1><p class="sub">${REOPEN} Your finished work is safe. This page comes back by itself.</p></div>`;
async function api(path, body, signal) {
  const opt = body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-SC': '1' }, body: JSON.stringify(body) };
  let r;
  try { r = await fetch(path, { ...opt, signal }); }
  catch (err) { throw new Error(LOST); }
  const j = await r.json().catch(err => { if (signal) throw err; return {}; });
  if (!r.ok) throw new Error(j.error || `DecompQuest could not finish that action. Reload the page and try again. The service returned error ${r.status}.`);
  return j;
}

let S = null;            // /api/state
let offline = false, lostAt = 0; // lostAt: when it stopped answering
let stateUnavailable = null; // ping succeeded, but we cannot show current shift data
let step = 'first';      // wizard screen, see wizard()
let tab = 'shift';       // phone tab
let W = { provider: null, hw: null, projects: null, filter: 'All', search: '', selected: null, games: {}, err: '', trail: [], team: {}, folders: null, library: null };
let modal = null;
const STEPS = 4;
// Small pixel pictures in the same style as the fighter: one letter is one square.
const PX = { a: '#ffb547', d: '#c77f1c', g: '#7cf2c4', e: '#2f9f7c', w: '#eef0ff', m: '#9aa0c8', p: '#ff6fa8' };
const art = rows => `<svg class="art" viewBox="0 0 ${rows[0].length} ${rows.length}" shape-rendering="crispEdges" aria-hidden="true">${rows.map((r, y) => [...r].map((k, x) => PX[k] ? `<rect x="${x}" y="${y}" width="1.02" height="1.02" fill="${PX[k]}"/>` : '').join('')).join('')}</svg>`;
const ART = {
  folder: art(['............', '.aaaa.......', '.aaaaaaaaaa.', '.dddddddddd.', '.aaaaaaaaaa.', '.aaaaaaaaaa.', '.aaaaaaaaaa.', '.aaaaaaaaaa.', '.dddddddddd.', '............']),
  disc: art(['....wwww....', '..wwwwwwmm..', '.wwwwwwmmmm.', '.wwwwmmmmmm.', 'wwwwm..mmmmm', 'wwwww..mggmm', '.wwwwwwgggg.', '.wwwwwwwggg.', '..wwwwwwww..', '....wwww....']),
  chat: art(['.gggggggggg.', 'gggggggggggg', 'ggeegeegeegg', 'ggeegeegeegg', 'gggggggggggg', '.gggggggggg.', '..ggg.......', '..gg........', '..g.........', '............']),
  bot: art(['.....gg.....', '.....gg.....', '..gggggggg..', '.gggggggggg.', '.ggeeggeegg.', '.ggeeggeegg.', '.gggggggggg.', '.ggeeeeeegg.', '..gggggggg..', '............']),
  pad: art(['............', '............', '..pppppppp..', '.pppppppppp.', 'ppwpppppppwp', 'pwwwppppwppp', 'ppwppppppppp', 'ppppp..ppppp', 'pppp....pppp', '.pp......pp.']),
  down: art(['.....gg.....', '.....gg.....', '.....gg.....', '..gggggggg..', '...gggggg...', '....gggg....', '.....gg.....', '............', '.gggggggggg.', '.gggggggggg.']),
  key: art(['............', '..aaa.......', '.aa.aa......', '.a...aaaaaaa', '.a...aaaaaaa', '.aa.aa..a.a.', '..aaa...a.a.', '............', '............', '............']),
  gauge: art(['............', '............', '..........g.', '.......g..g.', '.......g..g.', '....g..g..g.', '....g..g..g.', '.g..g..g..g.', '.g..g..g..g.', '............']),
};
// Drawn, because the pause sign is missing or tiny in many fonts.
const ICON = { pause: '<svg class="ic" viewBox="0 0 16 16" aria-hidden="true"><rect x="3" y="2" width="4" height="12" rx="1"/><rect x="9" y="2" width="4" height="12" rx="1"/></svg>', play: '<svg class="ic" viewBox="0 0 16 16" aria-hidden="true"><path d="M4 2.2v11.6a.8.8 0 0 0 1.2.7l9-5.8a.8.8 0 0 0 0-1.4l-9-5.8A.8.8 0 0 0 4 2.2z"/></svg>' };

let statePoll = null;
async function refresh() {
  const started = Date.now();
  statePoll?.abort(); // a user action needs a new reading, even during a slow poll
  let poll = statePoll = new AbortController();
  const timeout = setTimeout(() => poll.abort(), 5000);
  try {
    const next = await api('api/state', undefined, poll.signal);
    if (poll !== statePoll) return;
    S = next; stateUnavailable = null; offline = false; lostAt = 0; if (W.err === LOST) W.err = '';
  } catch (e) {
    if (poll !== statePoll) return;
    clearTimeout(timeout);
    poll = statePoll = new AbortController();
    const deadline = setTimeout(() => poll.abort(), 2000);
    const ping = await api('api/ping', undefined, poll.signal).catch(() => null);
    clearTimeout(deadline);
    if (poll !== statePoll) return;
    stateUnavailable = ping?.app === 'sparecycles' ? {canControl: ping.canControl, paused: stateUnavailable?.paused} : null;
    offline = !stateUnavailable;
    lostAt = offline ? lostAt || started : 0;
    render(); return;
  } finally {
    clearTimeout(timeout);
    if (poll === statePoll) statePoll = null;
  }
  window.SpareCyclesPWA?.observe(S);
  if (S.canConfigure && S.usage.refreshDue) api('api/usage/auto', {}).catch(() => {}); // the next poll shows the result
  if (modal === settingsModal) { try { W.update = await api('api/update'); } catch (e) { W.update = {message: e.message}; } }
  if (['done', 'files'].includes(step) && S.canConfigure) { try { W.library = await api('api/library/status', {}); } catch (e) { W.err = e.message; } }
  render();
}

// Text the user is typing but hasn't saved yet survives re-renders (keyed by input id).
const typed = {};
// It listens first (capture), because a field's own handler may redraw the page straight away.
document.addEventListener('input', e => {
  const t = e.target; if (!t.id || t.type === 'range' || t.type === 'file') return;
  const was = typed[t.id]; typed[t.id] = t.value;
  if (t.id === 'apiKey' && !was !== !t.value) render(); // the bottom button wakes up with the first letter
}, true);
// Settings and the other pop-ups: Escape closes, Tab stays inside.
document.addEventListener('keydown', e => {
  const box = modal && $('.modal-bg .modal'); if (!box || $('dialog[open]')) return;
  if (e.key === 'Escape') { modal = null; render(); return; }
  if (e.key !== 'Tab') return;
  const all = [...box.querySelectorAll('button:not([disabled]), input:not([disabled]), select, textarea, a[href]')].filter(el => el.getClientRects().length);
  const at = all.indexOf(document.activeElement), to = e.shiftKey ? (at <= 0 ? all.length - 1 : -1) : (at < 0 || at === all.length - 1 ? 0 : -1);
  if (to >= 0 && all[to]) { e.preventDefault(); all[to].focus(); }
});
function html() {
  let page = '';
  // An update restarts the program within a few seconds, so wait a little before saying it is closed.
  // An open pop-up stays: it may hold a report or something half typed.
  if (offline && (!S || !modal && Date.now() - lostAt > 8000)) return closedPage();
  if (stateUnavailable && !modal) page = `<div class="wiz closed" role="status"><h1>Dashboard unavailable</h1>
    <p class="sub">DecompQuest is running, but its status could not load. This page will retry automatically.</p>
    <p>${stateUnavailable.paused ? 'DecompQuest confirmed your Pause request.' : 'Your shift may still be using AI.'}</p>
    ${stateUnavailable.canControl ? `<button class="btn" data-act="pause">${ICON.pause}Pause</button>` : '<p>To pause, use the computer running DecompQuest.</p>'}</div>`;
  else if (!S) page = '';
  else if (S && ((!S.config.setupDone && S.canConfigure) || W.showDone || W.forceWizard)) page = wizard();
  else if (S) page = `${offline ? '<div class="offline">Reconnecting…</div>' : ''}${dashboard()}${modal ? modal() : ''}`;
  const problem = W.err ? `<div class="app-error" role="alert"><div><b>DecompQuest could not finish that action</b><p>${esc(W.err)}</p></div><div class="err-acts"><button class="btn ghost sm" data-act="report">Report this</button><button class="btn ghost sm" data-act="dismiss-error">Dismiss</button></div></div>` : '';
  return problem + page;
}
let lastPage = '';
// Redrawing between press and release would swallow the click, so a redraw waits for the release.
let pressedAt = -1e9;
document.addEventListener('pointerdown', () => { pressedAt = performance.now(); }, true);
document.addEventListener('click', () => { pressedAt = -1e9; }, true);
document.addEventListener('pointerup', () => setTimeout(() => { if (pressedAt > 0) { pressedAt = -1e9; render(); } }), true);
function render() {
  if (performance.now() - pressedAt < 1000) return;
  if (!!modal !== popUp) { popUp = !!modal; popUp ? remember() : forget(); }
  const app = $('#app'), next = html();
  if (step === 'first' && next === lastPage) return; // let the first screen's animation finish
  lastPage = next;
  const a = document.activeElement, focus = a && a.id, caret = a && a.selectionStart;
  if (a) a.onchange = null; // taking a half-typed field away must not save it (it cut off API keys)
  const pop = app.querySelector('.modal'), popTop = pop ? pop.scrollTop : 0, backTop = pop ? pop.parentNode.scrollTop : 0;
  const opened = [...app.querySelectorAll('details[open]>summary')].map(e => e.textContent);
  app.innerHTML = next;
  app.querySelectorAll('details>summary').forEach(e => { if (opened.includes(e.textContent)) e.parentNode.open = true; }); // a redraw must not fold it again
  for (const [id, v] of Object.entries(typed)) { const el = $('#' + id); if (el && el.value !== v) el.value = v; }
  if (focus && $('#' + focus)) { const el = $('#' + focus); el.focus({ preventScroll: true }); try { if (caret != null) el.setSelectionRange(caret, caret); } catch (e) { } }
  const now = app.querySelector('.modal');
  if (pop && now && now.getAttribute('aria-label') === pop.getAttribute('aria-label')) { now.scrollTop = popTop; now.parentNode.scrollTop = backTop; } // a redraw must not jump to the top
  bind();
}
// While a slider is dragged, only its labels and bars update (re-creating it would end the drag).
function softRender() {
  const t = document.createElement('div'); t.innerHTML = html();
  t.querySelectorAll('[id^="lv-"]').forEach(n => { const o = $('#' + n.id); if (o) o.innerHTML = n.innerHTML; });
  t.querySelectorAll('[id^="lb-"]').forEach(n => { const o = $('#' + n.id); if (o) o.style.width = n.style.width; });
}

/* =================== WIZARD ===================
   Game first: first -> find -> matches -> ai -> limits -> done. Side roads: none (nothing found),
   list + files (pick by hand), later (what does not work yet). "Add another game" uses the same
   screens and stops after matches. */
const PHASE = { find: 1, matches: 2, none: 2, list: 2, files: 2, later: 2, ai: 3, limits: 4 };
const stepsBar = () => W.forceWizard ? '<p class="homelink"><button class="linkbtn" data-act="endwiz">← Main screen</button></p>' : `<div class="steps" role="img" aria-label="Step ${PHASE[step]} of ${STEPS}">${Array.from({ length: STEPS }, (_, i) => `<i class="${i < PHASE[step] ? 'on' : ''}"></i>`).join('')}</div>`;
const foot = (next, label = 'Next →', back = true, disabled = false) =>
  bar(back ? '<button class="btn ghost" data-act="back">Back</button>' : '<span></span>', `<button class="btn" data-act="${next}" ${disabled ? 'disabled' : ''}>${label}</button>`);
// The main button sits in the same place on every setup screen.
const bar = (left, right) => `<div class="game-nav"><div class="foot ${left === '<span></span>' ? 'only' : ''}">${left}${right}</div></div>`;
// The fighter from the first screen asks every question, so each step looks and reads the same.
const askRow = (title, sub = '', pose = '') => `<div class="askrow">${DQ.scene('ask', pose)}<div class="bubble"><h1>${title}</h1>${sub ? `<p>${sub}</p>` : ''}</div></div>`;
const plural = (n, one, many = one + 's') => `${n} ${n === 1 ? one : many}`;

function wizard() {
  const screens = { first: wFirst, find: wFind, matches: wMatches, none: wNone, list: wList, files: wFiles, later: wLater, ai: wAI, limits: wLimits, done: wDone };
  if (!screens[step] || (step === 'first' && W.forceWizard)) step = W.forceWizard ? 'find' : 'first';
  return `<div class="wiz wiz-${step} ${step === 'first' ? '' : 'wiz-games'}">${screens[step]()}</div>`;
}

// go() remembers the way so Back always returns to the screen the player came from.
// The browser's or phone's own Back does the same as our Back: one step, never out of the app.
// Closing a pop-up with its own button leaves its history entry to be used again: calling history.back() here
// cancelled a page reload that started at the same moment.
let spare = 0, popUp = false;
const ours = () => !!(history.state && history.state.dq);
const remember = () => { if (spare) spare--; else history.pushState({ dq: 1 }, ''); };
const forget = () => { if (ours()) spare++; };
window.addEventListener('popstate', () => {
  if (modal) { popUp = false; modal = null; render(); } else if (W.trail.length) stepBack();
  else if (ours()) { spare = Math.max(0, spare - 1); history.back(); } // nothing left to close: keep going back
});
function go(name) { if (step !== name) { W.trail.push(step); remember(); } step = name; W.err = ''; render(); window.scrollTo(0, 0); return loadStepData(); }
function goBack() { if (W.trail.length) forget(); return stepBack(); }
function stepBack() {
  const was = W.trail.pop();
  if (!was && W.forceWizard) return leaveWizard();
  W.apiOpen = false;
  if (step === 'list' && was === 'matches' && W.kept) { W.selected = W.kept.selected; W.team = W.kept.team; } // Back undoes what was ticked in the full list
  step = was || 'first'; W.err = ''; render(); window.scrollTo(0, 0); return loadStepData();
}

/* ---------- first screen ---------- */
// The start of almost every GameCube function: "make room, remember where to return". Not game data.
const MATCH_BYTES = ['94', '21', 'FF', 'F0', '7C', '08', '02', 'A6'];
function howItKnows() {
  const row = (label, cls) => `<div class="bytes ${cls}"><small>${label}</small><div class="mono">${MATCH_BYTES.map((b, i) => `<i style="--i:${i}">${b}</i>`).join('')}</div></div>`;
  return `<details class="how"><summary>How does it know a piece is right?</summary>
  <div class="card match" aria-hidden="true">${row('The original game', 'want')}${row('The piece your AI wrote', 'got')}</div>
  <p class="first-note">A piece only counts when it is exactly the same as the original, down to the last number. DecompQuest checks that on your computer, against your own copy.</p></details>`;
}
function wFirst() {
  return `<div class="hello">${DQ.scene('fight')}<div><div class="first-logo">${LOGO(56)}</div>
  <h1>Help bring classic games back</h1>
  <p class="sub">Your AI rebuilds them, piece by piece, while you do other things.</p>
  <div class="first-go"><button class="btn" data-act="findgames">Find my games</button>${DQ.actions.demo ? '<button class="btn ghost" data-act="demo">Try the demo</button>' : ''}</div><div class="need"><b>You need</b><span><i>${ART.disc}</i>Your own copy of a game</span><span><i>${ART.chat}</i>A paid Claude or ChatGPT plan</span></div></div></div>
  <p class="legal">Not affiliated with or endorsed by Anthropic or OpenAI.</p>`;
}

/* ---------- find: which folders to look in ---------- */
// A folder is shown by name and place; the full path is there for screen readers and on hover.
const folderArt = f => f.source === 'dolphin' || /cube|wii|iso|disc/i.test(folderName(f.path)) ? ART.disc : /download/i.test(folderName(f.path)) ? ART.down : /game|rom|emulat/i.test(folderName(f.path)) ? ART.pad : ART.folder;
const pathParts = path => path.split(/[\\/]/).filter(Boolean);
const folderName = path => pathParts(path).pop() || path;
const folderPlace = path => { const up = pathParts(path).slice(0, -1); return !up.length ? 'Drive' : /^(home|Users)$/i.test(up[up.length - 2] || '') || up[up.length - 1] === 'home' ? '' : 'In ' + up.slice(-2).join(' › '); };
function wFind() {
  const L = W.library || {}, F = W.folders;
  const n = F ? F.filter(f => f.on).length : 0;
  if (L.running) return `${stepsBar()}
  ${DQ.scene('run')}<h1>Looking for your games</h1><p class="sub">This is quick. Your files are not changed.</p>
  <div class="card scan" role="status"><div class="scan-n"><b class="mono">${num(L.checked)}</b> ${num(L.checked) === 1 ? 'file' : 'files'} checked<br><b class="mono hit">${num(L.matched)}</b> ${num(L.matched) === 1 ? 'game' : 'games'} you can help</div>
    <p>${esc(L.message || '')}</p><small class="mono clip">${esc(L.current || '')}</small>${W.helper && !W.helper.ready ? `<small>The first time, it also gets a small free disc reader (about ${num(W.helper.mb)} MB).</small>` : ''}</div>
  ${bar('<button class="btn ghost" data-act="librarycancel">Stop looking</button>', '<span></span>')}`;
  const rows = !F ? `<div class="card folder ghosted" role="status"><span class="ico">${ART.folder}</span><span class="names"><b>Looking for your game folders…</b></span></div>` : F.map((f, i) => `<button class="card click folder ${f.on ? 'sel' : ''}" data-act="togglefolder" data-i="${i}" role="checkbox" aria-checked="${!!f.on}"><span class="chk ${f.on ? 'on' : ''}">${f.on ? '✓' : ''}</span><span class="ico">${folderArt(f)}</span><span class="names" title="${esc(f.path)}"><b>${esc(folderName(f.path))}</b><small>${f.source === 'dolphin' ? 'Your Dolphin games' : esc(folderPlace(f.path))}</small><small class="path sr">${esc(f.path)}</small></span></button>`).join('');
  const typePath = W.typePath || S.isRemote;
  return `${stepsBar()}
  ${askRow('Where are your games?', 'We only look. Nothing is changed or uploaded.', 'wave')}
  <div class="folders">${rows}${S.isRemote ? '' : `<button class="card click folder other" data-act="librarypick"><span class="ico">${ART.folder}</span><span class="names"><b>Somewhere else…</b></span></button>`}</div>
  ${F && !F.length ? '<p class="hint">No usual game folder was found on this computer. Choose the one that holds your disc images.</p>' : ''}
  <p class="hint links">${typePath ? '' : '<button class="linkbtn" data-act="typepath">Type a folder path</button>'}<button class="linkbtn" data-act="showlist">See which games work today</button></p>
  ${typePath ? `<div class="row typepath"><input id="library-path" class="field mono" placeholder="Full folder path" aria-label="Game folder path"><button class="btn ghost sm" data-act="addpath">Add folder</button></div>${W.pathNote ? `<p class="pwanote" role="alert">${esc(W.pathNote)}</p>` : ''}${S.isRemote ? '<small class="hint">This is a folder on the computer running DecompQuest. With Docker, share the folder with the container first.</small>' : ''}` : ''}
  ${L.message && !L.done ? `<p class="hint" role="status">${esc(L.message)}</p>` : ''}
  ${foot('libraryscan', n > 1 ? `Look in ${n} folders` : n || !F ? 'Look for my games' : 'Tick a folder first', true, !n)}`;
}

/* ---------- projects as one row per game ---------- */
function consoleOf(p) { return p.console || '?'; }
const REGION = { USA: 'American', EUR: 'European', JPN: 'Japanese' };
const versionWords = p => `${REGION[p.region] || p.region || 'Any'} version${p.revision ? `, disc revision ${p.revision}` : ''}`;
// Ticked games that are not in the player's list yet.
const newlyTicked = () => [...(W.selected || [])].filter(id => { const p = S.projects.find(x => x.id === id); return !(W.forceWizard && p && p.selected && p.gameOk); }).length;
const isAvailable = p => p.available ?? !!(p.supported && !p.finished && num(p.progressPct) < 99.995);
const teamOf = p => String(p.repo || '').split('/')[0];
// Several teams may rebuild the same game version. Best first: one the player already helps, then
// teams that openly welcome AI, then the most recently active, then the furthest along.
function gameGroups(ps) {
  const groups = new Map();
  for (const p of ps) { const k = p.sha1 || p.id; groups.set(k, [...(groups.get(k) || []), p]); }
  const rank = p => (p.selected ? 2 : 0) + (p.gameOk ? 1 : 0);
  for (const g of groups.values()) g.sort((a, b) => rank(b) - rank(a) || (b.aiPolicy === 'welcomes') - (a.aiPolicy === 'welcomes') || activityTime(b) - activityTime(a) || num(b.progressPct) - num(a.progressPct) || a.id.localeCompare(b.id));
  return [...groups].map(([key, teams]) => ({ key, teams, best: teams.find(p => W.team[key] === p.id) || teams[0] }));
}
const matchFor = id => ((W.library || {}).matches || []).find(m => m.id === id);
const foundGroups = () => gameGroups(S.projects.filter(p => isAvailable(p) && matchFor(p.id)));

function projRow(p, group) {
  const on = W.selected.has(p.id);
  const added = W.forceWizard && p.selected && p.gameOk;
  const experimental = ['ps2-stretch-panic', 'n64-gex'].includes(p.template);
  const unsure = p.aiPolicy !== 'welcomes' && p.aiPolicy !== 'assisted';
  const m = matchFor(p.id), done = num(p.nowPct ?? p.progressPct);
  const others = group ? group.teams.filter(t => t.id !== p.id) : [];
  const open = group && W.open === group.key;
  const pills = (added ? '<span class="pill ok">✓ Already added</span>' : '') + (unsure ? '<span class="pill">AI permission unconfirmed</span>' : '') + (experimental ? '<span class="pill warn">Still being tested</span>' : '');
  return `<div class="card proj ${on ? 'sel' : ''}"><button class="proj-main" ${added ? 'disabled' : `data-act="toggleproj" data-id="${esc(p.id)}"`} role="checkbox" aria-checked="${on}">
      ${added ? '' : `<span class="chk ${on ? 'on' : ''}">${on ? '✓' : ''}</span>`}<span class="cover" style="background:${col(p.color)}">${esc(p.emoji || '🎮')}</span>
      <span class="proj-t"><b>${esc(p.game.replace(/ \(AI-assisted fork\)$/, ''))}</b><small>${esc(consoleOf(p))} · ${esc(versionWords(p))}</small></span>
      <span class="proj-pct"><b class="mono">${done >= 99.95 ? 100 : done.toFixed(0)}%</b><small>rebuilt so far</small></span></button>
    <div class="proj-more ${added ? 'nochk' : ''}">${pills}${group && (step !== 'list' || on || open) ? `<button class="linkbtn" data-act="otherteams" data-k="${esc(group.key)}" aria-expanded="${!!open}">${open ? 'Hide' : others.length ? `Who rebuilds this? (${group.teams.length} teams)` : 'Who rebuilds this?'}</button>` : ''}</div>
    ${m && !m.exact ? '<small class="proj-note">The label is right. The exact version is checked when the game is copied in.</small>' : ''}
    ${experimental ? '<small class="proj-note">This one may not work on every computer.</small>' : ''}
    ${open ? `<div class="teams"><small>${others.length ? 'These teams rebuild the same game separately. Your work goes to the one you pick.' : S.handInDisabled ? 'A team of fans. For now, your finished pieces stay on this computer.' : 'A team of fans. Your work goes to them.'}</small><div><span><b>${esc(teamOf(p))}</b><small>${m ? `Your file: ${esc(m.file)} · ` : ''}${esc(activityLabel(p))}${experimental && p.supportNote ? ' · ' + esc(p.supportNote) : ''}</small></span><a class="btn ghost sm" href="https://github.com/${esc(p.repo)}" target="_blank" rel="noopener">Their page ↗</a></div>${others.map(t => `<div><span><b>${esc(teamOf(t))}</b><small>${num(t.nowPct ?? t.progressPct).toFixed(0)}% rebuilt · ${esc(activityLabel(t))}</small></span><button class="btn ghost sm" data-act="useteam" data-k="${esc(group.key)}" data-id="${esc(t.id)}">Help this team</button></div>`).join('')}</div>` : ''}</div>`;
}

function activityTime(p) { const t = Date.parse(p.lastActivity); return Number.isFinite(t) ? t : 0; }
function activityLabel(p) { return activityTime(p) ? `team last active ${new Date(activityTime(p)).toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' })}` : 'last worked on: not known'; }
function sortedProjects(ps) { return [...ps].sort((a, b) => activityTime(b) - activityTime(a) || a.game.localeCompare(b.game) || a.id.localeCompare(b.id)); }
function formatClock(value) { return new Date(value).toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', hourCycle: S.config.timeFormat === '12h' ? 'h12' : 'h23' }); }
function copyETA(g) {
  if (!Number.isFinite(g.etaSeconds) || Date.now() - g.progressAt > 10000) return 'Estimating time remaining…';
  return g.etaSeconds < 60 ? `About ${Math.max(1, Math.ceil(g.etaSeconds))}s remaining` : `About ${Math.ceil(g.etaSeconds / 60)} min remaining`;
}

/* ---------- matches: what the scan found ---------- */
function wMatches() {
  const gs = foundGroups(), L = W.library || {}, n = newlyTicked();
  if (!W.selected) W.selected = new Set();
  const unused = L.problems || [], had = W.forceWizard && gs.every(g => g.teams.some(p => p.selected && p.gameOk));
  return `${stepsBar()}
  ${DQ.scene('ready')}<h1>${had ? 'You already added ' + (gs.length === 1 ? 'this game' : 'these games') : `You can help ${gs.length === 1 ? 'this game' : `these ${gs.length} games`}`}</h1><p class="sub">${had ? 'No other game was found there that works today.' : `Found on this computer, and it is the right version.${S.handInDisabled && !W.forceWizard ? ' This early version keeps finished pieces on your computer.' : ''}`}${gs.length > 1 ? ' Untick any you want to leave out.' : ''}</p>
  <div class="games">${gs.map(g => projRow(g.best, g)).join('')}</div>
  <p class="hint links">${unused.length ? `<button class="linkbtn" data-act="unused" aria-expanded="${!!W.unused}">${unused.length === 1 ? '1 other file was left out. See why' : `${unused.length} other files were left out. See why`}</button>` : ''}<button class="linkbtn" data-act="showlist">All games that work today</button></p>
  ${W.unused ? leftOut(unused) : ''}
  ${howItKnows()}
  ${had && !n ? foot('findgames', 'Look somewhere else') : foot('usematches', n ? `${W.forceWizard ? 'Add' : 'Help with'} ${n === 1 ? 'this game' : `these ${n} games`} →` : 'Tick at least one', true, !n)}`;
}
const leftOut = ps => `<div class="card leftout">${ps.map(p => `<p><b class="mono clip">${esc(p.file)}</b><small>${p.game ? esc(p.game) + ': ' : ''}${esc(p.message)}</small></p>`).join('')}</div>`;

/* ---------- none: nothing matched ---------- */
const DISC_GUIDE = 'https://dolphin-emu.org/docs/guides/ripping-games/';
function worksTable() {
  const gs = gameGroups(S.projects.filter(isAvailable)).map(g => g.best).sort((a, b) => a.game.localeCompare(b.game));
  return `<ul class="works">${gs.map(p => `<li><b>${esc(p.game.replace(/ \(AI-assisted fork\)$/, ''))}</b><small>${esc(consoleOf(p))} · ${esc(versionWords(p))}</small></li>`).join('')}</ul>`;
}
function wNone() {
  const L = W.library || {}, close = (L.problems || []).filter(p => p.game);
  return `${stepsBar()}
  ${askRow(S.projects.some(p => p.selected) ? 'No new game found' : 'No game to help with yet', `${num(L.checked) ? `${plural(num(L.checked), 'file')} checked, and none is a game and version that works today.` : 'There were no game files in that folder.'} You need your own copy, in exactly the version listed below.`)}
  ${close.length ? `<h2 class="gap">Close, but not the right version</h2>${leftOut(close)}` : ''}
  <div class="card guide"><div><h2>Do you own one of these on disc?</h2><small>Dolphin's official guide shows how to copy your own GameCube and Wii discs to your computer.</small></div><a class="btn ghost sm" href="${DISC_GUIDE}" target="_blank" rel="noopener">Read Dolphin's guide ↗</a></div>
  ${DQ.actions.demo ? '<div class="card guide"><div><h2>See it work without a game</h2><small>The demo rebuilds a small game made for DecompQuest. It takes about a minute.</small></div><button class="btn ghost sm" data-act="demo">Try the demo</button></div>' : ''}
  <h2 class="gap">Games that work today</h2>${worksTable()}
  ${bar('<button class="btn ghost" data-act="showlist">Pick a file</button>', '<button class="btn" data-act="findgames">Look in another folder</button>')}`;
}

/* ---------- list + files: pick by hand ---------- */
function wList() {
  if (!W.selected) W.selected = new Set(S.projects.filter(p => p.selected).map(p => p.id));
  const all = gameGroups(sortedProjects(S.projects.filter(isAvailable))), later = laterProjects().filter(p => p.later !== FINISHED).length;
  const consoles = ['All', ...new Set(all.map(g => consoleOf(g.best)))];
  const q = W.search.toLowerCase(), here = g => g.teams.some(p => matchFor(p.id) || p.gameOk);
  const shown = all.filter(g => (W.filter === 'All' || consoleOf(g.best) === W.filter) && (!q || g.best.game.toLowerCase().includes(q))).sort((a, b) => here(b) - here(a));
  const n = newlyTicked();
  return `${stepsBar()}
  ${askRow('Games that work today', 'Tick the ones you own. You add your copy next.')}
  <div class="filters">${consoles.map(cn => `<button class="pill ${W.filter === cn ? 'ok' : ''}" data-act="filter" data-c="${esc(cn)}" aria-pressed="${W.filter === cn}">${esc(cn)}</button>`).join('')}<input id="search" class="field" type="search" placeholder="Search games" aria-label="Search games" value="${esc(W.search)}"></div>
  <div class="games">${shown.map(g => projRow(g.teams.find(p => W.selected.has(p.id)) || g.best, g)).join('') || '<div class="card"><small>No game with that name works yet.</small></div>'}</div>
  ${later ? `<p class="hint"><button class="linkbtn" data-act="showlater">Games that are not ready yet (${later})</button></p>` : ''}
  ${foot('savegames', n ? `Continue with ${plural(n, 'game')} →` : 'Tick at least one', true, !n)}`;
}

function laterRow(p, why = '') {
  const unsure = p.aiPolicy !== 'welcomes' && p.aiPolicy !== 'assisted';
  return `<li><b>${esc(p.game)}</b><small>${esc(why.startsWith(consoleOf(p)) ? 'Team ' + teamOf(p) : consoleOf(p))}${unsure ? ' · AI permission unconfirmed' : ''}</small></li>`;
}
// A game one team already made ready is not "later", even when another team's version is.
const FINISHED = 'Already fully rebuilt';
function laterProjects() {
  const key = p => p.game + '|' + consoleOf(p), ready = new Set(S.projects.filter(isAvailable).map(key));
  return S.projects.filter(p => !isAvailable(p) && !ready.has(key(p)));
}
function wLater() {
  const groups = new Map();
  for (const p of laterProjects()) { const k = p.later || 'Not supported yet'; groups.set(k, [...(groups.get(k) || []), p]); }
  const order = [...groups].sort((a, b) => (a[0] === FINISHED) - (b[0] === FINISHED) || b[1].length - a[1].length);
  return `${stepsBar()}
  ${askRow('Coming later', 'These do not work here yet.')}
  ${order.map(([why, ps]) => (why === FINISHED ? '<h2 class="gap">Already finished</h2>' : '') + `<details class="card latergroup"><summary>${esc(why === FINISHED ? 'Nothing left to do' : why.replace(/^(.*) games DecompQuest cannot build yet$/, (_, c) => `${S.projects.some(p => isAvailable(p) && consoleOf(p) === c) ? 'Other ' : ''}${c} games`))} <small>${plural(ps.length, 'game')}</small></summary><ul class="works">${ps.sort((a, b) => a.game.localeCompare(b.game)).map(p => laterRow(p, why)).join('')}</ul></details>`).join('')}
  <p class="hint">Rebuilding a game yourself? <a href="https://decompquest.com/add.html" target="_blank" rel="noopener">Add your project ↗</a></p>
  ${bar('<button class="btn ghost" data-act="back">Back</button>', '<span></span>')}`;
}

function wFiles() {
  const runs = c => S.projects.some(p => isAvailable(p) && p.console === c);
  const sel = S.projects.filter(p => p.selected);
  const allOK = sel.length && sel.every(p => p.gameOk);
  const row = p => {
    const g = W.games[p.id] || {};
    let pill;
    if (g.busy) pill = `<span class="pill warn big-pill" role="status">${g.phase === 'checking' ? `Checking disc… ${Math.max(0, Math.floor((Date.now() - g.checkStarted) / 1000))}s` : `Copying file… ${g.pct || 0}%`}</span>`;
    else if (p.gameOk) pill = '<span class="pill ok big-pill">✓ Correct version</span>';
    else pill = `<button class="btn ghost sm" data-act="choosefile" data-id="${esc(p.id)}">${g.msg ? 'Choose another file' : 'Choose file'}</button>`;
    const file = g.name || p.gameFile;
    const checking = g.busy ? (g.phase === 'checking' ? '<small class="check-explanation">File copied. Now opening the disc and checking its exact version. Keep this page open. No result is known yet.</small>' : `<small class="check-explanation">${copyETA(g)} for the copy. The disc is checked after that.</small>`) : '';
    const problem = g.msg ? `<div class="game-error" role="alert"><b>${esc(g.title || 'This file cannot be used')}</b><span>${esc(g.msg)}</span></div>` : '';
    return `<div class="card filerow" data-drop="${esc(p.id)}"><div class="filerow-top"><span class="cover" style="background:${col(p.color)}">${esc(p.emoji)}</span>
      <div class="proj-t"><b>${esc(p.game)}</b><small>${esc(consoleOf(p))} · ${esc(versionWords(p))}</small>${file ? `<small class="mono clip">${esc(file)}${g.size ? ' · ' + esc(g.size) : ''}</small>` : ''}</div>${pill}</div>${checking}${problem}</div>`;
  };
  return `${stepsBar()}
  ${askRow('Add your copy of the games', 'Your AI compares its work with your copy. It stays on this computer.')}
  <button class="card drop" id="drop" data-act="choosefile"><h2>Drop a game file here</h2><small>or click to choose it. ZIP, RAR and 7z files work too.</small><small class="kinds">GameCube and Wii disc images${runs('N64') ? ' · N64 .z64/.v64/.n64' : ''}${runs('PS2') ? ' · PS2 .iso or .elf' : ''}</small></button>
  <input type="file" id="file" class="hidden">
  <div class="games">${sel.map(row).join('')}</div>
  ${W.forceWizard ? foot('endwiz', allOK ? 'Done →' : 'Add your file first', true, !allOK) : foot('next', allOK ? 'Next →' : 'Add your file first', true, !allOK)}`;
}

/* ---------- connect AI ---------- */
// One tap picks the AI and signs in, like the "Continue with …" buttons everyone knows.
function provCard(id, name, plan, icon) {
  const P = W.provider || {}, st = P[id] || {}, ins = (P.install || {})[id] || {}, lg = P.login || {}, mine = S.config.provider === id && !W.apiOpen;
  const installing = ins.step && !ins.done && !ins.error, signing = lg.provider === id && lg.running, busy = W.aiBusy || installing || signing;
  const state = st.loggedIn ? W.aiOnly && mine ? '<span class="pill ok">✓ In use now</span>' : `<span class="pill ok">✓ Connected${st.account && st.account.length < 40 ? ' as ' + esc(st.account) : ''}</span>`
    : mine && busy ? `<span class="pill warn" role="status">${installing ? esc(ins.step) + '…' : signing ? 'Finish in your browser…' : 'One moment…'}</span>` : '';
  // The warning sits outside the button: a tap on it, to read it, must not connect.
  return `<button class="card click prov ${mine && (busy || W.aiOnly && st.loggedIn) ? 'sel' : ''}" data-act="${st.loggedIn ? 'useprov' : st.installed ? 'login' : 'install'}" data-p="${id}" ${W.aiBusy || installing ? 'disabled' : ''}><span class="ico">${icon}</span><span class="names"><b>Continue with ${name}</b><small>${plan}</small></span>${state || '<span class="chev" aria-hidden="true">›</span>'}</button>${id === 'claude' ? '<p class="risk">' + (S.config.consentAt ? 'A grey area: Anthropic has not approved this app, and could limit or close your account.' : 'A grey area for your account. You decide on the next screen.') + '</p>' : ''}${ins.error ? `<div class="err">${esc(ins.error)}</div>` : ''}`;
}
function aiButton() {
  if (!usesApi()) return bar('<button class="btn ghost" data-act="back">Back</button>', '<span></span>');
  return foot('next', aiReady() || typed.apiKey ? W.aiOnly ? 'Use this one' : 'Next →' : 'Paste your key first', true, !aiReady() && !typed.apiKey);
}

function loginBox() {
  const lg = (W.provider || {}).login || {};
  if (!lg.running && !lg.error) return '';
  const wantsCode = (lg.lines || []).some(l => /code|paste/i.test(l));
  return `<div class="card" style="margin-top:14px"><h2 style="font-size:16px;margin-bottom:6px">Signing in</h2>
    <small>Your browser should have opened. ${lg.url ? `If not, <a href="${esc(lg.url)}" target="_blank" rel="noopener">open the sign-in page</a>.` : ''}</small>
    ${wantsCode ? `<div class="row" style="margin-top:12px"><input id="code" class="field" aria-label="Sign-in code" placeholder="Paste the code from the browser"><button class="btn sm" data-act="sendcode">Send</button></div>` : ''}
    ${lg.error ? `<div class="err">${esc(lg.error)}</div>` : ''}</div>`;
}

function modelPicker(c, settings = false) {
  if (c.provider === 'api') return '';
  const key = c.provider === 'codex' ? 'codexModel' : 'claudeModel';
  const value = c[key] || 'auto';
  const options = c.provider === 'codex'
    ? [['gpt-6.2-sol', 'GPT-6.2 Sol'], ['gpt-6.2-astra', 'GPT-6.2 Astra'], ['gpt-6-luna', 'GPT-6 Luna']]
    : [['sonnet', 'Sonnet'], ['opus', 'Opus'], ['haiku', 'Haiku']];
  const items = [['auto', 'Choose for me (recommended)'], ['default', 'Whatever my AI app is set to'], ...options];
  if (!items.some(([id]) => id === value)) items.push([value, value]);
  return `<div style="margin-top:14px"><label class="lbl" for="${settings ? 's_' : ''}aiModel">AI model</label><select class="field" id="${settings ? 's_' : ''}aiModel" data-key="${key}">${items.map(([id, label]) => `<option value="${esc(id)}" ${id === value ? 'selected' : ''}>${esc(label)}</option>`).join('')}</select><small style="display:block;margin-top:6px">“Choose for me” starts with a cheaper model and saves the strongest one for hard pieces.</small></div>`;
}

// Looking at the key form does not change the AI: that happens when a key is there.
const usesApi = () => S.config.provider === 'api' || !!W.apiOpen;
function aiReady() {
  const c = S.config;
  return usesApi() ? !!c.apiKey && !!c.apiModel : !!((W.provider || {})[c.provider] || {}).loggedIn;
}
function wAI() {
  const c = S.config, api = usesApi();
  return `${stepsBar()}
  ${askRow('Which AI do you have?', 'We never see your password.', 'wave')}
  <div class="provs">${provCard('claude', 'Claude', 'Pro or Max plan', ART.chat.replaceAll(PX.g, PX.a).replaceAll(PX.e, PX.d))}${provCard('codex', 'ChatGPT', 'Plus or Pro plan', ART.bot)}<button class="card click prov ${api ? 'sel' : ''}" data-act="pickprov" data-p="api"><span class="ico">${ART.key}</span><span class="names"><b>Use an API key</b><small>Pay as you go</small></span>${api ? '' : '<span class="chev" aria-hidden="true">›</span>'}</button></div>
  ${api ? `<div class="card gap-s">${apiForm(c)}</div>` : loginBox() || `<p class="next1">${['claude', 'codex'].some(id => ((W.provider || {})[id] || {}).installed) ? '' : 'The first time, this adds a free helper app: Claude Code or Codex.'}</p>`}
  ${aiButton()}`;
}

// Services with a page where a key is made, and models that are known to do well here. First = suggested.
const VENDORS = [
  ['openrouter', 'OpenRouter', 'https://openrouter.ai/settings/keys', ['anthropic/claude-sonnet-5.6', 'openai/gpt-6.2-sol', 'anthropic/claude-opus-5.6', 'anthropic/claude-haiku-5.5']],
  ['anthropic', 'Anthropic (Claude)', 'https://platform.claude.com/settings/keys', ['claude-sonnet-5-6', 'claude-opus-5-6', 'claude-haiku-5-5']],
  ['openai', 'OpenAI (ChatGPT)', 'https://platform.openai.com/api-keys', ['gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6-luna']],
  ['google', 'Google (Gemini)', 'https://aistudio.google.com/apikey', ['gemini-4-hydrogen', 'gemini-4-neon']],
  ['deepseek', 'DeepSeek', 'https://platform.deepseek.com/api_keys', ['deepseek-v4-pro', 'deepseek-v4-flash']],
  ['custom', 'Another service', '', []]];
const vendorOf = c => VENDORS.find(([v]) => v === c.apiVendor) || VENDORS[0];
function apiForm(c) {
  const [, name, keys, models] = vendorOf(c), custom = c.apiVendor === 'custom', more = custom || W.apiMore;
  return `<div class="grid2">
    <div><label class="lbl" for="apiVendor">Who is the key from?</label><div class="selwrap"><div class="field">${esc(name)} ▾</div><select id="apiVendor">${VENDORS.map(([v, n]) => `<option value="${v}" ${c.apiVendor === v ? 'selected' : ''}>${n}</option>`).join('')}</select></div></div>
    <div><label class="lbl" for="moneyCap">Most to spend each week (US$)</label><input id="moneyCap" class="field mono" type="number" min="1" step="1" value="${c.moneyCap}"></div>
    <div style="grid-column:1/-1"><label class="lbl" for="apiKey">Your key${keys ? ` · <a href="${keys}" target="_blank" rel="noopener">where do I get one? ↗</a>` : ''}</label><input id="apiKey" class="field mono ${c.apiKey ? 'has' : ''}" type="password" autocomplete="off" placeholder="${c.apiKey ? esc(c.apiKey) : 'Paste it here'}"></div>
    ${more ? `<div style="grid-column:1/-1"><label class="lbl" for="apiModel">AI model</label><input id="apiModel" class="field mono" list="apiModels" value="${esc(c.apiModel)}" placeholder="${esc(models[0] || 'Model name')}"><datalist id="apiModels">${models.map(m => `<option value="${m}">`).join('')}</datalist></div>` : ''}
    ${custom ? `<div style="grid-column:1/-1"><label class="lbl" for="apiBase">Web address of the service</label><input id="apiBase" class="field" value="${esc(c.apiBase)}" placeholder="https://…/v1"></div>` : ''}
  </div><small style="display:block;margin-top:10px">Your key stays on this computer. You pay the service for what it uses, on top of any plan. It is tried for the first time when your AI starts.${more ? '' : ` <button class="linkbtn" id="apimore" data-act="apimore">Choose the AI model</button>`}</small>`;
}

/* ---------- limits: one screen, one click ---------- */
const TIMERS = [[1, '1 hour'], [3, '3 hours'], [5, '5 hours'], [0, 'Until I stop it']];
const share = p => ({ 25: 'a quarter of', 50: 'half', 75: 'three quarters of', 100: 'all of' }[p] || p + '% of');
function limitsSentence(c) {
  const who = { claude: 'Claude', codex: 'ChatGPT', api: 'Key' }[c.provider];
  return `<span>${c.provider === 'api' ? `Spends <b>at most $${(+c.moneyCap).toFixed(2)} a week</b>` : `Uses up to <b>${100 - c.reservePct}%</b>, leaves you <b>${c.reservePct}% of your ${who} plan each week</b>`}</span>`;
}
// "Normal" is what the app advises for this computer. None of them goes below the memory a build needs.
function presets() {
  const A = W.advice || {}, cpu = num(A.cpuPct) || 50, ram = num(A.ramPct) || 25;
  return [{ name: 'Light', text: 'You barely notice it', cpu: Math.max(10, Math.round(cpu / 10) * 5), ram }, { name: 'Normal', text: 'Fine while you use the computer', cpu, ram }, { name: 'Full', text: 'For when you are away', cpu: 100, ram: Math.max(50, ram) }];
}
function wLimits() {
  const c = S.config, H = (W.hw || {}).hw || {}, A = W.advice || {}, api = c.provider === 'api';
  const free = num(A.freeGB), consent = S.config.consentAt || W.consent;
  return `${stepsBar()}
  ${S.config.consentAt ? askRow('Ready to start?', '', 'cheer') : consentCard()}
  <div class="quiet"><span id="lv-sentence" class="two">${limitsSentence(c)}</span><button class="linkbtn" id="advanced" data-act="advanced" aria-expanded="${!!W.adv}">${W.adv ? 'Done' : 'Change'}</button></div>
  ${A.tooFull ? `<div class="game-error" role="alert"><b>This drive is nearly full</b><span>Your games need about ${num(A.needGB)} GB and only ${free} GB is free. Free some space, pick fewer games, or press Change and choose another drive.</span></div>` : ''}
  ${W.adv ? advanced(c, H) : ''}
  ${foot('startfirst', W.starting ? 'Starting…' : consent ? 'Start' : c.provider === 'claude' ? 'Choose one' : 'Tick the box to start', true, !consent || !!W.starting)}`;
}
function howHard(c) {
  const P = presets(), now = P.find(p => p.cpu === c.cpuPct && p.ram === c.ramPct);
  return `<h2 class="ask">How hard may your computer work?</h2>
  <div class="presets" role="radiogroup" aria-label="How hard may your computer work">${P.map((p, i) => `<button class="card click ${now === p ? 'sel' : ''}" data-act="preset" data-i="${i}" role="radio" aria-checked="${now === p}"><b>${p.name}</b><small>${p.text}</small></button>`).join('')}</div>`;
}
function consentCard() {
  const api = S.config.provider === 'api';
  const risk = !api && S.config.provider === 'claude'
    ? ['Use your Claude plan?', '<b>This is a grey area.</b> You use Anthropic’s own Claude Code, signed in as you. But Anthropic has not approved this app, and could limit or close your account.']
    : ['Ready to start?', `<b>The AI company could limit your account</b> if it does not allow this use. ${api ? 'It spends your own money, up to your weekly limit.' : 'It uses part of your own AI plan.'}`];
  return `<div class="consent">${askRow(risk[0], `✓ ${{ claude: 'Claude is connected', codex: 'ChatGPT is connected', api: 'Your key is saved' }[S.config.provider]}`)}
    <div class="warnbox" role="note"><i aria-hidden="true">!</i><p>${risk[1]}</p></div>
    ${!api && S.config.provider === 'claude' ? `<button class="tick" id="consent" data-act="consent" role="checkbox" aria-checked="${!!W.consent}"><span class="ico">${ART.chat.replaceAll(PX.g, PX.a).replaceAll(PX.e, PX.d)}</span><span>Use my Claude plan<small>I accept the risk</small></span><span class="dotmark"></span></button>
    <button class="tick other" data-act="otherai"><span class="ico">${ART.bot}</span><span>Use something else<small>ChatGPT, or an API key (the safest)</small></span><span class="dotmark"></span></button>` : `<button class="tick" id="consent" data-act="consent" role="checkbox" aria-checked="${!!W.consent}"><span class="chk ${W.consent ? 'on' : ''}">${W.consent ? '✓' : ''}</span><span>I understand and accept</span></button>`}
    <small>You also confirm that you own these games. <a href="https://decompquest.com/terms.html" target="_blank" rel="noopener" style="text-decoration:underline">Full terms ↗</a></small></div>`;
}
function consentModal() {
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" role="dialog" aria-label="Good to know first">${consentCard()}
    <div class="foot"><button class="btn ghost" data-act="closemodal">Cancel</button><button class="btn" data-act="consentstart" ${W.consent ? '' : 'disabled'}>Start</button></div></div></div>`;
}
function advanced(c, H) {
  const cores = Math.max(1, Math.round((H.cores || 1) * c.cpuPct / 100));
  const ram = ((H.ramGB || 0) * c.ramPct / 100).toFixed(1);
  const free = num((W.advice || {}).freeGB), maxDisk = free ? Math.max(10, Math.min(500, free - 5)) : 200;
  const custom = !TIMERS.some(([h]) => h === c.shiftHours);
  return `<div class="card adv">
    ${c.provider === 'api' ? '' : `<div class="kv"><span>Keep for me (drag the bar)</span><b class="mono" id="lv-reserve">${c.reservePct}% of my AI week</b></div>
    <div class="range"><div class="bar"><b id="lb-reserve" style="width:${c.reservePct / .95}%"></b></div><input type="range" id="reserve" aria-label="Share of my AI week to keep for me" min="0" max="95" step="5" value="${c.reservePct}"></div>`}
    ${howHard(c)}
    ${W.advMore ? '' : '<button class="linkbtn" id="advmore" data-act="advmore">More options</button>'}
    <div class="${W.advMore ? '' : 'hidden'}">
    ${slider('cpuPct', 'Processor', c.cpuPct, 10, 100, 5, H.cores ? `${c.cpuPct}% · ${cores} of ${H.cores} cores` : `${c.cpuPct}%`)}
    ${slider('ramPct', 'Memory', c.ramPct, 10, 75, 5, H.ramGB ? `${c.ramPct}% · ${ram} GB` : `${c.ramPct}%`)}
    ${slider('diskGB', 'Disk space', Math.min(c.diskGB, maxDisk), 10, maxDisk, 5, `${c.diskGB} GB`)}
    ${modelPicker(c)}
    <label class="lbl" for="workDir">Work folder</label><div class="row folderpick"><input id="workDir" class="field mono" value="${esc(c.workDir)}">${S.isRemote ? '' : '<button class="btn ghost sm" data-act="pickfolder">Choose…</button>'}</div>
    <span class="lbl">Stop by itself after</span>
    <div class="pills">${TIMERS.map(([h, n]) => `<button class="pill big-pill ${c.shiftHours === h ? 'ok' : ''}" data-act="timer" data-h="${h}" aria-pressed="${c.shiftHours === h}">${n}</button>`).join('')}<button class="pill big-pill ${custom ? 'ok' : ''}" data-act="timercustom">${custom ? c.shiftHours + ' hours' : 'Custom…'}</button></div>
    <button class="tick" data-act="autostart" role="checkbox" aria-checked="${!!c.autoStart}"><span class="chk ${c.autoStart ? 'on' : ''}">${c.autoStart ? '✓' : ''}</span>Open DecompQuest when my computer starts (it stays paused)</button>
    <button class="tick" data-act="stats" role="checkbox" aria-checked="${!!c.statsOptIn}"><span class="chk ${c.statsOptIn ? 'on' : ''}">${c.statsOptIn ? '✓' : ''}</span>Share anonymous progress counts. No game files, chats or personal details.</button>
    </div></div>`;
}

function slider(id, label, val, min, max, stepv, text) {
  const pct = (val - min) / (max - min) * 100;
  return `<div style="margin-bottom:18px"><div class="kv"><span>${label}</span><b class="mono" id="lv-${id}" style="color:var(--acc)">${text}</b></div>
  <div class="range"><div class="bar"><b id="lb-${id}" style="width:${pct}%"></b></div><input type="range" id="${id}" aria-label="${label}" min="${min}" max="${max}" step="${stepv}" value="${val}"></div></div>`;
}

function qrSVG(text) {
  if (!text || typeof qrcode === 'undefined') return '';
  const q = qrcode(0, 'M'); q.addData(text); q.make();
  const n = q.getModuleCount(); let r = '';
  for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) if (q.isDark(y, x)) r += `<rect x="${x}" y="${y}" width="1.02" height="1.02"/>`;
  return `<svg viewBox="0 0 ${n} ${n}" fill="#111" shape-rendering="crispEdges">${r}</svg>`;
}

/* ---------- done: on shift, games being copied in ---------- */
function importRows() {
  const items = ((W.library || {}).import || {}).items || [];
  if (!items.length) return '';
  return `<div class="card imports" role="status">${items.map(it => {
    const p = S.projects.find(x => x.id === it.id) || { game: it.id };
    const s = Math.max(0, Math.floor((Date.now() - new Date(it.started)) / 1000));
    const state = { waiting: '<span class="pill">Next</span>', copying: `<span class="pill warn">Copying in… ${s}s</span>`, done: '<span class="pill ok">✓ Ready</span>', failed: '<span class="pill pink">Not added</span>' }[it.status] || '';
    return `<div><span><b>${esc(p.game)}</b><small class="mono clip">${esc(it.file)}</small></span>${state}${it.status === 'failed' ? `<p><b>${esc(it.title)}</b> ${esc(it.message)}</p>` : ''}</div>`;
  }).join('')}</div>`;
}
function wDone() {
  const imp = (W.library || {}).import || {}, failed = (imp.items || []).some(i => i.status === 'failed');
  const again = failed && !imp.running ? '<button class="btn ghost" data-act="addgame">Choose another game</button>' : '';
  if (W.forceWizard) return `<h1>${imp.running ? 'Adding your games' : failed ? 'Some games were not added' : (imp.items || []).length === 1 ? esc((S.projects.find(p => p.id === imp.items[0].id) || { game: 'Your game' }).game) + ' is ready' : 'Your games are ready'}</h1>
    <p class="sub">${imp.running ? 'DecompQuest copies what it needs and checks it again. You can leave this page; it carries on.' : S.shift.active ? 'Your AI gets to it by itself.' : 'Press Start on the main screen when you are ready.'}</p>${importRows()}
    ${bar(again || '<span></span>', '<button class="btn" data-act="endwiz">Done</button>')}`;
  const full = S.remote.fullLink || S.remote.link;
  return `${DQ.scene('win')}<div class="done"><div><h1>You're all set!</h1>
    <p class="sub">${imp.running ? 'Your game is being copied in. Then your AI starts by itself.' : 'Your AI is picking its first piece. You can close this window; open DecompQuest again to see it or pause it.'}</p>
    ${imp.running || failed ? importRows() : ''}${again}</div>
    ${full ? `<div class="card qr">${qrSVG(full)}<b>Scan with your phone</b><br><small>to check in from anywhere</small></div>` : ''}</div>
    ${bar(full ? `<button class="btn ghost" data-act="copy" data-v="${esc(full)}">Copy phone link</button>` : '<span></span>', '<button class="btn" data-act="opendash">See it work →</button>')}`;
}

/* ---------- wizard actions ---------- */
async function loadFolders() {
  const r = await api('api/library/folders', {});
  const dolphin = r.folders.some(f => f.source === 'dolphin');
  const kept = (W.folders || []).filter(f => f.source === 'chosen');
  // The list may already be on screen from an earlier scan: a slow answer must not undo the player's ticks.
  const ticked = new Map((W.folders || []).map(f => [f.path, f.on]));
  W.folders = [...kept, ...r.folders.filter(f => !kept.some(k => k.path === f.path)).map((f, i) => ({ ...f, on: ticked.get(f.path) ?? (!kept.length && (dolphin ? f.source === 'dolphin' : i === 0)) }))];
  W.helper = { ready: r.helperReady, mb: r.helperMB };
}
function addFolder(path) {
  path = path.trim(); if (!path) return;
  W.folders = (W.folders || []).filter(f => f.path !== path).map(f => ({ ...f, on: f.source !== 'common' && f.on }));
  W.folders.unshift({ path, source: 'chosen', on: true });
}
// Follows a scan closely, then opens the screen that fits the result.
async function watchScan() {
  while (W.library && W.library.running) {
    await new Promise(r => setTimeout(r, 400));
    try { W.library = await api('api/library/status', {}); } catch (e) { W.err = e.message; }
    if (step === 'find') render();
  }
  if (step !== 'find' || !W.library || !W.library.done) return;
  await refresh();
  const gs = foundGroups();
  if (!gs.length) return go('none');
  W.team = {}; W.open = null; W.unused = false;
  W.selected = new Set(gs.map(g => g.best).filter(p => !(W.forceWizard && p.selected && p.gameOk)).map(p => p.id));
  return go('matches');
}
const chosenIds = () => [...new Set([...(W.forceWizard ? S.projects.filter(p => p.selected).map(p => p.id) : []), ...W.selected])];
async function agree() {
  if (S.config.consentAt) return;
  S.config = await api('api/setup/consent', { agree: !!W.consent });
}
// Another AI picked from Settings: back to the main screen, nothing else changes.
// Leaving "Change AI" half-way keeps the AI that worked.
async function leaveWizard() {
  const back = W.aiOnly && W.wasAI && (W.apiOpen = false, S.config.provider !== W.wasAI) && !aiReady();
  if (back) await setCfg({ provider: W.wasAI });
  W.forceWizard = W.aiOnly = W.apiOpen = false; step = 'first'; W.trail = []; return refresh();
}
function aiChanged() {
  if (S.config.provider !== W.wasAI) { // say it on the main screen for a while
    W.aiNote = { claude: 'Claude', codex: 'ChatGPT', api: 'your API key' }[S.config.provider];
    setTimeout(() => { W.aiNote = ''; render(); }, 12000);
  }
  W.aiOnly = W.forceWizard = false; step = 'first'; W.trail = []; return refresh(); }
const wizardActions = {
  back: goBack,
  useprov: async el => { W.apiOpen = false; if (S.config.provider !== el.dataset.p) await setCfg({ provider: el.dataset.p }); return wizardActions.next(); },
  changeai: () => { modal = null; W.forceWizard = W.aiOnly = true; W.apiOpen = false; W.wasAI = S.config.provider; W.trail = []; step = 'ai'; W.err = ''; render(); window.scrollTo(0, 0); return loadStepData(); },
  otherai: () => { modal = null; W.consent = false; return S.config.setupDone ? wizardActions.changeai() : step === 'limits' && W.trail[W.trail.length - 1] === 'ai' ? goBack() : go('ai'); },
  apimore: () => { W.apiMore = true; render(); },
  next: async () => {
    if (step === 'ai' && typed.apiKey) { const apiKey = typed.apiKey.trim(); delete typed.apiKey; await setCfg({ apiKey }); }
    if (step === 'ai' && !aiReady()) return render();
    if (step === 'ai' && W.apiOpen) { await setCfg({ provider: 'api' }); W.apiOpen = false; }
    if (W.aiOnly) return aiChanged();
    return go({ files: 'ai', ai: 'limits' }[step] || 'find');
  },
  findgames: () => { W.library = null; return go('find'); },
  demodone: () => { step = 'first'; W.trail = []; W.forceWizard = false; render(); },
  togglefolder: el => { const f = W.folders[+el.dataset.i]; f.on = !f.on; render(); },
  typepath: () => { W.typePath = true; render(); $('#library-path').focus(); },
  addpath: () => {
    const path = $('#library-path').value.trim();
    if (!/^(\/|[a-z]:[\\/]|\\\\)/i.test(path)) { W.pathNote = 'Type the whole path, for example /media/disk/Games or C:\\Games.'; return render(); }
    W.pathNote = ''; addFolder(path); delete typed['library-path']; $('#library-path').value = ''; render(); },
  librarypick: async () => { const r = await api('api/folder/pick', {}); if (r.path) addFolder(r.path); else W.typePath = true; render(); },
  libraryscan: async () => { W.library = await api('api/library/start', { paths: W.folders.filter(f => f.on).map(f => f.path) }); render(); await watchScan(); },
  librarycancel: async () => { W.library = await api('api/library/cancel', {}); render(); },
  showlist: () => { W.kept = step === 'matches' ? { selected: W.selected, team: W.team } : null; W.selected = W.kept ? new Set(W.selected) : null; W.team = W.kept ? { ...W.team } : {}; return go('list'); },
  showlater: () => go('later'),
  unused: () => { W.unused = !W.unused; render(); },
  otherteams: el => { W.open = W.open === el.dataset.k ? null : el.dataset.k; render(); },
  useteam: el => {
    const g = gameGroups(S.projects.filter(isAvailable)).find(g => g.key === el.dataset.k);
    g.teams.forEach(p => W.selected.delete(p.id)); W.selected.add(el.dataset.id);
    W.team[el.dataset.k] = el.dataset.id; W.open = null; render();
  },
  toggleproj: el => {
    const id = el.dataset.id, g = gameGroups(S.projects.filter(isAvailable)).find(g => g.teams.some(p => p.id === id));
    const on = W.selected.has(id);
    (g ? g.teams : []).forEach(p => W.selected.delete(p.id)); // one team per game
    on ? W.selected.delete(id) : W.selected.add(id); render();
  },
  usematches: async () => {
    await api('api/projects/select', { ids: chosenIds() });
    if (!W.forceWizard) { await refresh(); return go('ai'); }
    W.library = await api('api/library/import', { ids: [...W.selected] });
    await refresh(); return go('done');
  },
  savegames: async () => { await api('api/projects/select', { ids: chosenIds() }); await refresh(); return go('files'); },
  advmore: () => { W.advMore = true; render(); },
  advanced: () => { W.adv = !W.adv; render(); if (W.adv) scrollTo({ top: $('#advanced').getBoundingClientRect().top + scrollY - 24, behavior: 'smooth' }); }, // it opens below the edge of the screen
  consent: () => { W.consent = !W.consent; render(); },
  consentstart: async () => { await agree(); modal = null; await api('api/shift', { action: 'start' }); await refresh(); },
  startfirst: async () => {
    W.starting = true; render();
    try {
      await agree();
      W.library = await api('api/library/import', { ids: S.projects.filter(p => p.selected && !p.gameOk).map(p => p.id) });
      await api('api/setup/finish', {});
      W.showDone = true; step = 'done'; W.trail = [];
    } finally { W.starting = false; }
    await refresh();
  },
};

/* =================== DASHBOARD =================== */
const mtext = m => m >= 100 ? '100' : m >= 99 ? (Math.floor(m * 100) / 100).toFixed(2) : Math.floor(m).toFixed(0);
const pct = (v, d = 2) => (v >= 0 ? '+' : '') + (+v).toFixed(d) + '%';
function statusPill(p) {
  const own = DQ.slot('pieceStatus', p); if (own) return own;
  if (p.status === 'tricky') {
    const paused = /Paused|Interrupted|usage mid-way/i.test(p.note || '');
    const cooling = !p.retryRequested && !p.improved && p.attempts >= 2 && !/session failed/i.test(p.note || '') && Date.now() < new Date(p.updated).getTime() + 6 * 3600000;
    return `<span class="pill pink">${paused ? 'Interrupted' : cooling ? 'Later' : 'Not solved yet'}</span>`;
  }
  return {
    working: S.shift.active && (S.projects.find(x => x.id === p.project) || {}).enabled !== false ? '<span class="pill warn">Working on it</span>' : '<span class="pill">Paused</span>', ready: S.handInDisabled ? '<span class="pill ok">✓ Finished</span>' : '<span class="pill ok">✓ Ready to hand in</span>',
    sent: '<span class="pill">Sent to the team</span>', accepted: '<span class="pill ok">✓ Accepted by team</span>',
    declined: '<span class="pill">Closed by team</span>',
  }[p.status] || `<span class="pill">${esc(p.status)}</span>`;
}
function pieceNote(p, gameName) {
  const own = DQ.slot('pieceNote', p); if (own) return own;
  const g = p.gainPct.toFixed(2);
  if (p.status === 'accepted') return `Added +${g}% to ${esc(gameName)} · ${ago(p.updated)}`;
  if (p.status === 'sent') return `Adds +${g}% to ${esc(gameName)} once the team says yes`;
  if (p.status === 'ready') return S.handInDisabled ? 'Exactly the same as the original. Saved on this computer.' : `Exactly the same as the original. Adds +${g}% when the team accepts it.`;
  if (p.status === 'working') return 'Not finished yet';
  if (p.status !== 'tricky') return esc(p.note || '');
  const cut = /Paused|Interrupted|usage mid-way/i.test(p.note || '');
  return (cut ? 'Stopped halfway. It carries on from here.' : p.improved ? 'It got closer, so your AI carries on with it.' : `${p.attempts > 1 ? `Tried ${p.attempts} times. ` : ''}It gets another turn later.`) + (num(p.startMatch) && p.startMatch <= Math.max(p.match, p.bestMatch || 0) ? ` It was at ${mtext(p.startMatch)}% before your AI began.` : '');
}
function ago(t) {
  const s = (Date.now() - new Date(t)) / 1000;
  if (s < 3600) return Math.max(1, Math.round(s / 60)) + ' min ago';
  if (s < 86400) return Math.round(s / 3600) + ' h ago';
  const d = Math.round(s / 86400);
  return d === 1 ? '1 day ago' : d + ' days ago';
}
function taskCard(p) {
  const proj = S.projects.find(x => x.id === p.project) || { game: p.project };
  const m = p.status === 'tricky' ? Math.max(p.match, p.bestMatch || 0) : p.status === 'working' || p.status === 'declined' ? p.match : 100;
  return `<div class="card" style="padding:14px 16px"><div class="task-top"><div style="font-size:22px">${esc(p.emoji || '🧩')}</div>
    <div style="flex:1;min-width:0"><div class="t">${esc(p.title)}</div><small>${esc(proj.game)}</small></div>${statusPill(p)}</div>
    <div style="display:flex;gap:10px;align-items:center;margin-top:10px"><div class="bar" style="flex:1"><b style="width:${Math.max(2, Math.min(100, m))}%"></b></div>
    <span class="mono" style="font-size:13px;min-width:40px;text-align:right">${mtext(m)}%</span></div>
    <div style="font-size:12px;color:var(--mute);margin-top:6px"><span ${p.status === 'tricky' && p.note ? `title="${esc(p.note)}"` : ''}>${pieceNote(p, proj.game)}</span>${safeUrl(p.prUrl) ? ` · <a href="${esc(safeUrl(p.prUrl))}" target="_blank" rel="noopener">view</a>` : ''}</div>
    ${p.status === 'tricky' && S.canControl ? `<button class="btn ghost sm" data-act="retrypiece" data-id="${esc(p.id)}" ${p.retryRequested ? 'disabled' : ''}>${p.retryRequested ? 'Will be tried again' : 'Try again now'}</button>` : ''}</div>`;
}

// What is being worked on comes first: a retried piece keeps its old place in the history.
const workFirst = () => S.pieces.slice().sort((a, b) => (b.status === 'working') - (a.status === 'working'));

function liveInfo() {
  const L = S.live, sh = S.shift;
  const several = sh.active ? S.pieces.filter(p => p.status === 'working').length : 0;
  const none = !S.projects.some(p => p.selected && p.enabled);
  const cur = !none && several < 2 && ['working', 'verifying'].includes(L.mode) ? S.pieces.find(p => p.id === L.pieceId) : null;
  const proj = S.projects.find(p => p.id === L.project);
  let title, sub, dot, label;
  if (!sh.active) { dot = 'off'; label = 'Paused'; title = 'Taking a break'; sub = 'Press Start and your AI carries on where it stopped.'; }
  else if (none) { const n = S.projects.filter(p => p.selected).length; dot = 'off'; label = 'Paused'; title = n === 1 ? 'Your game is paused' : n ? 'Your games are paused' : 'No game yet'; sub = n ? 'Your AI is not being used. Press Start to carry on.' : 'Add a game and your AI starts on it.'; }
  else if (L.mode === 'working' || L.mode === 'verifying') {
    dot = ''; label = 'Working'; title = several > 1 ? `Working on ${several} pieces` : cur ? cur.title : (proj ? 'Working on ' + proj.game : 'Working');
    sub = L.mode === 'verifying' ? 'Double-checking the work with a clean rebuild of the game.' : cur && cur.match > 0 ? `${mtext(cur.match)}% right so far.` : 'Your AI is writing this piece and comparing it with your copy of the game.';
  } else if (L.mode === 'setup') { dot = ''; label = 'Working'; title = L.reason; sub = 'Getting this game ready. The first time can take a while.'; }
  else if (L.mode === 'off') { dot = ''; label = 'On'; title = S.pieces.length ? 'Carrying on' : 'Getting started'; const min = sh.start ? Math.floor((Date.now() - new Date(sh.start)) / 60000) : 0; sub = `${S.pieces.length ? 'Your AI picks up where it stopped.' : 'Your AI is picking a piece to work on.'} ${min < 1 ? 'This can take a few minutes.' : min < 15 ? `${min} min so far; that is normal.` : `${min} min so far, which is long. Try Pause and Start, or report a problem.`}`; } // the last reason belongs to the pause before
  else { dot = 'wait'; label = 'On, but waiting'; title = L.reason || 'Waiting for the next piece'; sub = 'You do not need to do anything. It carries on by itself.'; }
  if (sh.active && L.buildStage && S.projects.some(p => p.selected && p.enabled)) {
    const elapsed = Math.max(0, Math.floor((Date.now() - new Date(L.buildStarted)) / 1000));
    const remaining = Math.ceil((L.buildEstimate || 0) - elapsed);
    sub = 'Building the game and checking the result. ' + (remaining > 0 ? `About ${remaining < 90 ? remaining + ' seconds' : Math.ceil(remaining / 60) + ' minutes'} to go, going by last time.` : L.buildEstimate > 0 ? 'It takes a bit longer than last time.' : elapsed < 90 ? 'The first time can take a while.' : `Busy for ${Math.floor(elapsed / 60)} min so far.`);
  }
  const busy = S.projects.filter(p => p.selected && p.working);
  if (sh.active && busy.length > 1) { dot = ''; label = 'Working'; title = `Working on ${busy.length} games`; sub = busy.map(p => p.game + (p.mode === 'setup' ? ' (getting ready)' : '')).join(', ') + '.'; }
  const since = sh.start && !none ? formatClock(sh.start) : '';
  return { title, sub, dot, label, since, cur };
}

// Three plain lines about the AI allowance. The rest waits behind "More numbers".
function aiBox(title = '') {
  const c = S.config, u = S.usage, M = S.machine, isApi = c.provider === 'api', stop = 100 - c.reservePct;
  const date = v => !v || v.startsWith('0001') ? '' : new Date(v);
  const reset = date(u.resetAt), known = isApi || u.weeklyPct >= 0 && !(reset && reset < Date.now()), seen = date(u.observedAt), used = isApi ? (c.moneyCap ? Math.min(100, u.spendWeek / c.moneyCap * 100) : 0) : Math.max(0, Math.min(100, u.weeklyPct));
  const who = c.provider === 'codex' ? 'ChatGPT' : 'Claude';
  const line = isApi ? `$${u.spendWeek.toFixed(2)} of your $${(+c.moneyCap).toFixed(2)} limit spent this week.`
    : !known && c.provider === 'codex' ? 'Waiting for ChatGPT usage before starting work. DecompQuest will retry automatically. ' + (S.canConfigure ? 'You can also use Settings → Check now.' : 'To check now, use the computer running DecompQuest.')
    : !known ? `How much of your week is used shows here after the next piece.`
    : seen && Date.now() - seen > 864e5 ? `${used.toFixed(0)}% of your week was used when last checked, ${ago(u.observedAt)}.`
    : used >= stop ? `${used.toFixed(0)}% of your week is used, so DecompQuest has stopped. The rest is yours.` : `${used.toFixed(0)}% of your week is used, by all your apps together.`;
  const rule = isApi ? 'DecompQuest stops when the limit is reached.' : `DecompQuest stops at ${stop}%, so ${c.reservePct}% stays yours.${reset && known ? ` A new week starts ${reset.toLocaleDateString(undefined, { weekday: 'long' })} at ${formatClock(u.resetAt)}.` : ''}`;
  const row = (k, v) => `<div class="kv"><span>${k}</span><b class="mono">${v}</b></div>`, gb = b => (b / 2 ** 30).toFixed(1);
  return `<div class="card aibox">${title}<p>${esc(line)}</p>${`<div class="bar gauge"><b style="width:${known ? used : 0}%"></b>${isApi ? '' : `<i style="left:${stop}%" title="DecompQuest stops here"></i>`}</div>`}<p class="soft">${esc(rule)}</p>
    <button class="linkbtn" id="morenumbers" data-act="morenumbers" aria-expanded="${!!W.numbers}">${W.numbers ? 'Fewer numbers' : 'More numbers'}</button>
    ${W.numbers ? `<div class="numbers">${isApi ? row('AI model', esc(c.apiModel)) : row('Last checked', seen && known ? ago(u.observedAt) : 'Not yet')}${row('Processor', `${M.cpuPct.toFixed(0)}% now, ${M.cpuLimit}% at most`)}${row('Memory', `${gb(M.ramBytes)} GB now, ${gb(M.ramLimit)} GB at most`)}</div>` : ''}</div>`;
}

const aiNote = () => W.aiNote ? `<p class="ainote" role="status">✓ DecompQuest now uses ${W.aiNote}.</p>` : '';
function gameCard(p) {
  const my = S.stats.myPct[p.id] || 0;
  const on = S.shift.active && p.enabled, status = on && p.mode === 'setup' ? '<span class="pill ok">● Getting ready</span>' : on && (p.working || S.pieces.some(x => x.status === 'working' && x.project === p.id)) ? '<span class="pill ok">● Working</span>' : on && S.live.mode === 'off' ? '<span class="pill ok">● Starting</span>' : on && S.projects.some(x => x !== p && x.enabled && x.working) ? '<span class="pill">Next in line</span>' : on ? '<span class="pill warn">● Waiting</span>' : p.enabled ? `<span class="pill">Paused</span>` : '<span class="pill">Paused</span>';
  const doing = on && p.reason && (p.mode === 'setup' || p.mode === 'waiting') ? `<small style="display:block;margin-top:12px;line-height:1.45">${esc(p.reason)}</small>` : '';
  const now = p.nowPct || 0;
  return `<div class="card"><div style="display:flex;gap:14px;align-items:center"><div class="cover" style="background:${col(p.color)}">${esc(p.emoji)}</div>
    <div style="flex:1"><h2 style="font-size:17px">${esc(p.game)} <span class="pill">${esc(p.console)}</span></h2><small>Whole game rebuilt: <b class="mono" style="color:var(--ink)">${now.toFixed(1)}%</b></small></div>${status}</div>
    <div class="bar" style="margin-top:14px;height:10px"><u style="width:${now}%"></u><b style="left:${Math.max(0, now - Math.max(my, .4))}%;width:${Math.max(my, .4)}%;background:var(--acc)"></b></div>
    <div style="display:flex;justify-content:space-between;font-size:12px;color:var(--mute);margin-top:6px"><span>rebuilt by everyone</span><span style="color:var(--acc)">▮ by you ${pct(my)}</span></div>
    ${doing}<div class="row" style="margin-top:14px">${p.enabled && !S.shift.active && S.projects.filter(x => x.selected && x.enabled).length < 2 ? '' : p.enabled ? `<button class="btn ghost sm" data-act="gametoggle" data-id="${esc(p.id)}" data-on="0">${S.shift.active ? ICON.pause + 'Pause this game' : 'Skip this game'}</button>` : `<button class="btn sm" data-act="gametoggle" data-id="${esc(p.id)}" data-on="1">${ICON.play}Start this game</button>`}
    <a class="btn ghost sm" href="https://github.com/${esc(p.repo)}" target="_blank" rel="noopener">Team page ↗</a></div>${DQ.slot('gameCard', p)}</div>`;
}

function dashboard() {
  const c = S.config, I = liveInfo(), st = S.stats;
  const mine = S.projects.filter(p => p.selected).sort((a, b) => b.enabled - a.enabled); // the game being worked on first
  const top = mine.slice().sort((a, b) => (st.myPct[b.id] || 0) - (st.myPct[a.id] || 0))[0];
  const myTop = top ? st.myPct[top.id] || 0 : 0;
  const pieces = workFirst().slice(0, 12);
  const ctl = S.canControl;
  const idle = !mine.some(p => p.enabled) && mine[0];
  const shiftBtn = !ctl ? '' : idle ? `<button class="btn" data-act="gametoggle" data-id="${esc(idle.id)}" data-on="1" data-all="1">${ICON.play}Start my game</button>` : S.shift.active
    ? `<button class="btn" data-act="pause">${ICON.pause}Pause</button>` : `<button class="btn" data-act="start">${ICON.play}Start</button>`;
  const M = S.machine;
  const left = S.shift.timeLeft ? `${S.shift.timeLeft} left` : (S.shift.active ? 'until you stop it' : 'off');
  const link = S.remote.link ? esc(S.remote.link.replace(/^https?:\/\//, '')) : '';
  const d = `<div class="dash d">
  <div class="top">${LOGO(26)}<b class="brand">DecompQuest</b>${link ? `<button class="pill" style="margin-left:6px" data-act="share" title="${link}">📱 Open on my phone</button>` : ''}<span style="flex:1"></span>
    ${S.canConfigure ? `<button class="btn ghost sm" data-act="settings">⚙ Settings</button>` : `<span class="who">Hi, ${esc(c.githubUser || c.nickname)}</span>`}</div>
  ${aiNote()}<div class="sec">
    <div class="card hero"><div style="display:flex;align-items:center;gap:10px"><span class="dot ${I.dot}"></span><b style="color:${I.dot === 'off' ? 'var(--mute)' : I.dot === 'wait' ? 'var(--acc)' : 'var(--acc2)'}">${I.label}</b>${S.shift.active && I.since ? `<small>· since ${I.since}</small>` : ''}</div>
      <h1 style="font-size:34px;margin:12px 0 4px">${esc(I.title)}</h1><p class="sub" style="margin-bottom:18px">${esc(I.sub)}</p>
      <div class="row">${shiftBtn}${S.canConfigure && S.shift.active && /^Wait mode/.test(S.live.reason || '') ? '<button class="btn ghost" data-act="nowait">Turn off wait mode</button>' : ''}${ctl ? `<button class="btn ghost" data-act="schedule">${S.shift.timeLeft && !idle ? '⏱ ' + esc(left) : c.shiftHours ? `Stops after ${plural(c.shiftHours, 'hour')}` : 'Stop after…'}</button>` : ''}</div></div>
    ${aiBox('<h2>Your AI this week</h2>')}
  </div>
  ${DQ.slot('dashboardTop')}
  ${st.finished || st.accepted ? `<div class="stats4">
    <div class="card"><small>Pieces finished</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px">${st.finished}</div><small>${st.thisWeek ? st.thisWeek + ' this week' : 'so far'}</small></div>
    ${S.handInDisabled && !st.accepted ? '' : `<div class="card"><small>Accepted by game teams</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px;color:var(--acc2)">${st.accepted}</div><small>${st.waiting ? st.waiting + ' waiting for a look' : 'so far'}</small></div>`}
    ${DQ.slot('communityStat')}
  </div>` : ''}
  ${DQ.slot('dashboard')}
  <div class="cols">
    <div><h2 style="margin-bottom:14px">My games</h2><div class="list">${mine.map(gameCard).join('')}
      ${S.canConfigure ? `<button class="card" style="border-style:dashed;text-align:center;color:var(--mute);font-size:16px" data-act="addgame">＋ Add another game</button>` : ''}</div></div>
    <div><h2 style="margin-bottom:14px">What my AI worked on</h2><div class="list">${pieces.map(taskCard).join('') || `<div class="card"><small>Nothing yet. Your AI's work shows up here, piece by piece.</small></div>`}</div></div>
  </div></div>`;
  return d + phone(I, myTop, top, pieces, shiftBtn);
}

function phone(I, myTop, top, pieces, shiftBtn) {
  const st = S.stats, c = S.config, cm = S.community || {};
  const cur = I.cur;
  const head = `<div class="head">${LOGO(26)}<b>DecompQuest</b><span style="flex:1"></span><span class="pill ${I.dot === 'off' ? '' : I.dot === 'wait' ? 'warn' : 'ok'}">● ${I.dot === 'off' ? 'Paused' : I.dot === 'wait' ? 'Waiting' : I.label === 'On' ? 'Starting' : 'Working'}</span>${S.canConfigure ? '<button class="pill gear" data-act="settings" aria-label="Settings">⚙</button>' : ''}</div>`;
  let body;
  if (tab === 'shift') body = `${aiNote()}<div class="card" style="padding:18px;background:linear-gradient(135deg,#232650,#171a30)"><small>Right now</small><div style="font-size:20px;font-weight:700;margin:4px 0 ${cur ? 12 : 8}px;line-height:1.25">${esc(I.title)}</div>
      ${cur ? `<div class="bar" style="height:10px"><b style="width:${Math.max(2, cur.match)}%"></b></div><div style="display:flex;justify-content:space-between;font-size:12px;color:var(--mute);margin:6px 0 14px"><span>${mtext(cur.match)}% right so far</span></div>`
      : `<p style="color:var(--mute);font-size:13px;margin-bottom:14px">${esc(I.sub)}</p>`}
      ${shiftBtn.replace('class="btn"', 'class="btn" style="width:100%;justify-content:center"')}${S.canControl ? `<button class="btn ghost sm stopafter" data-act="schedule">${S.shift.timeLeft && I.label !== 'Paused' ? '⏱ ' + esc(S.shift.timeLeft) + ' left' : c.shiftHours ? `Stops after ${plural(c.shiftHours, 'hour')}` : 'Stop after…'}</button>` : ''}</div>
    ${DQ.slot('phoneShift')}
    ${st.finished || st.accepted ? `<div style="display:grid;grid-template-columns:1fr 1fr;gap:10px"><div class="card"><small>Finished</small><div class="mono" style="font-size:26px;font-weight:700">${st.finished}</div></div>
      <div class="card"><small>Accepted by teams</small><div class="mono" style="font-size:26px;font-weight:700;color:var(--acc2)">${st.accepted}</div></div></div>` : ''}
    ${aiBox('<b>Your AI this week</b>')}
    ${`<h2 style="font-size:16px;margin-top:4px">What my AI worked on</h2>${pieces.slice(0, 4).map(taskCard).join('') || '<div class="card"><small>Nothing yet.</small></div>'}`}`;
  else if (tab === 'games') body = `<h2 style="font-size:16px">My games</h2>${S.projects.filter(p => p.selected).map(gameCard).join('')}${S.canConfigure ? '<button class="card addgame" data-act="addgame">＋ Add another game</button>' : ''}${DQ.slot('dashboard')}`;
  else if (tab === 'work') body = `<h2 style="font-size:16px">Everything my AI worked on</h2>${workFirst().map(taskCard).join('') || '<div class="card"><small>Nothing yet.</small></div>'}
    ${S.live.log && S.live.log.length ? `<div class="card"><small>Live activity</small><div class="loglines">${esc(S.live.log.slice(-15).join('\n'))}</div></div>` : ''}`;
  else body = `${DQ.slot('communityPanel')}
    <h2 style="font-size:16px;margin-top:4px">How far each game is</h2>${(S.projects.some(p => p.selected) ? S.projects.filter(p => p.selected) : S.projects.filter(p => p.supported)).sort((a, b) => (b.selected ? 1 : 0) - (a.selected ? 1 : 0)).slice(0, 6).map(p => {
      const now = num(p.nowPct ?? p.progressPct), g = cm.byGame && Number.isFinite(+cm.byGame[p.id]) ? pct(+cm.byGame[p.id], 1) : now.toFixed(1) + '%';
      return `<div class="card"><div style="display:flex;gap:12px;align-items:center"><div class="cover" style="background:${col(p.color)};width:44px;height:44px;font-size:20px">${esc(p.emoji)}</div><div style="flex:1;min-width:0"><b style="font-size:15px;display:block">${esc(p.game)}</b><div class="bar" style="margin-top:8px"><u style="width:${Math.min(100, now)}%"></u></div></div><b class="mono" style="font-size:13px">${g}</b></div></div>`;
    }).join('')}`;
  const tabs = [['shift', '⌂', 'Home'], ['games', '🎮', 'Games'], ['work', '☰', 'Work'], ...(DQ.together && DQ.together() ? [['community', '🌍', 'Everyone']] : [])];
  return `<div class="m">${head}<div class="body">${body}</div><nav class="tabbar">${tabs.map(([k, i, n]) => `<button class="${tab === k ? 'on' : ''}" data-act="tab" data-t="${k}">${i}<br>${n}</button>`).join('')}</nav></div>`;
}

/* ---------- modals ---------- */
const REMOTE_MODES = [['relay', 'On (recommended)'], ['tunnel', 'On, through Cloudflare'], ['off', 'Off']];
// The sum behind wait mode, with the user's own numbers.
function paceWords() {
  const c = S.config, u = S.usage, top = 100 - c.reservePct, P = S.pace || {}, spread = typed.s_paceWeek ? typed.s_paceWeek === '1' : c.paceWeek, ok = c.paceWeek && P.reset && !P.reset.startsWith('0001');
  const reset = new Date(u.resetAt), from = ok ? P.used : u.weeklyPct, since = ok ? new Date(P.since) : new Date();
  if (u.weeklyPct < 0 || !(reset > new Date())) return spread ? 'It does a bit every day, then waits for the next day.' : 'It works until your limit is reached, then waits for the new week.';
  if (!spread) return 'It works until your limit is reached, then waits for the new week.';
  if (from >= top) return `Your limit is ${top}% and ${from}% is already used, so there is nothing left to spread this week.`;
  const days = (reset - since) / 864e5, each = (top - from) / days;
  return `About ${each.toFixed(1)}% of your week each day, then it waits for the next day. It never goes past ${top}%.`;
}
function settingsModal() {
  const c = S.config, rm = typed.s_remoteMode || c.remoteMode;
  const update = W.update || {message: 'Checking for a new version…'};
  const noUpdater = /not configured in this build/.test(update.message);
  const quota = W.quota?.provider === c.provider ? W.quota : null;
  const remoteModes = c.relayUrl ? REMOTE_MODES : [['tunnel', 'On'], ['off', 'Off']];
  const ps = window.SpareCyclesPWA?.status() || { notifications: 'Unavailable', enabled: false, canInstall: false };
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" role="dialog" aria-label="Settings" style="padding:26px">
    <h1 style="font-size:24px">Settings</h1>
    <div class="card setcard airow"><span>Your AI: <b>${{ claude: 'Claude', codex: 'ChatGPT', api: 'API key' }[c.provider] || 'none'}</b></span>${S.canConfigure ? '<button class="btn ghost sm" data-act="changeai">Change</button>' : ''}</div>
    <div class="grid2">
      ${c.provider === 'api' ? `<div><label class="lbl">Spend at most per week (USD)</label><input id="s_moneyCap" class="field mono" type="number" min="1" value="${c.moneyCap}"></div>`
      : `<div><label class="lbl">Keep for myself (% of my AI week)</label><input id="s_reservePct" class="field mono" type="number" min="0" max="95" value="${c.reservePct}"></div>
        <div style="grid-column:1/-1"><label class="lbl" for="s_paceWeek">When it uses the rest</label><select id="s_paceWeek" class="field"><option value="0" ${c.paceWeek ? '' : 'selected'}>As soon as it can</option><option value="1" ${c.paceWeek ? 'selected' : ''}>Spread it over the week</option></select><small style="display:block;margin-top:6px;line-height:1.45">${esc(paceWords())}</small></div>`}
      <div><label class="lbl" for="s_remoteMode">Use it from my phone</label><div class="selwrap"><div class="field">${esc(remoteModes.find(([v]) => v === rm)?.[1] || remoteModes[0][1])} ▾</div><select id="s_remoteMode">
        ${remoteModes.map(([v, n]) => `<option value="${v}" ${rm === v ? 'selected' : ''}>${n}</option>`).join('')}</select></div>${rm === 'tunnel' ? '<small style="display:block;margin-top:6px">Makes a private link for your phone, free through Cloudflare. Keep it to yourself: anyone with the link can get in.</small>' : ''}</div>
    </div>
    <div class="card setcard"><b>Tell me when a piece is finished</b><small id="pwaStatus">${ps.enabled ? 'Notifications are on.' : ps.notifications === 'Blocked by browser' ? 'Your browser blocks notifications for this page. To allow them, click the icon left of the page address, then turn on Notifications.' : 'Notifications are off.'}</small>${W.pwaNote ? `<p class="pwanote" role="status">${esc(W.pwaNote)}</p>` : ''}
      <div class="pills">${ps.notifications === 'Blocked by browser' ? '' : `<button class="btn ghost sm" data-act="${ps.enabled ? 'disablenotify' : 'enablenotify'}">${ps.enabled ? 'Turn off' : 'Turn on'}</button>`}</div></div>
    <div class="card setcard"><b>Open it like an app</b><small>In its own window, with its own icon.</small>${W.appNote ? `<p class="pwanote" role="status">${esc(W.appNote)}</p>` : ''}<div class="pills"><button class="btn ghost sm" data-act="installpwa">${ps.canInstall ? 'Install' : 'Show me how'}</button></div></div>
    <div class="card setcard"><b>Updates</b><p role="status">${esc(noUpdater ? `Version ${S.version.replace(/-preview.*/, ' (preview)')}. New versions are on decompquest.com.` : update.message)}${update.available ? ' · ' + esc(update.version) : ''}</p>${update.recovery ? `<p role="alert">${esc(update.recovery)}</p>` : ''}<div class="row"><button class="btn ghost sm" data-act="checkupdate" ${update.checking || update.installing ? 'disabled' : ''}>${update.checking ? 'Checking…' : noUpdater ? 'See new versions ↗' : 'Check for updates'}</button>${update.available && !update.docker && !S.isRemote ? `<button class="btn sm" data-act="installupdate" ${S.shift.active || update.installing ? 'disabled' : ''}>${update.installing ? 'Installing…' : 'Install and restart'}</button>` : ''}</div>${update.docker ? '<small>You run DecompQuest in Docker, so update it there.</small>' : update.available ? '<small>Pause first. Your settings and work are kept.</small>' : ''}</div>
    ${DQ.slot('settings')}
    <p style="margin-top:16px"><button class="linkbtn" id="moresettings" data-act="moresettings" aria-expanded="${!!W.moreSettings}">${W.moreSettings ? 'Hide the detailed settings' : 'Detailed settings'}</button></p>
    <div class="${W.moreSettings ? '' : 'hidden'}">
    ${modelPicker(c, true)}
    <div class="grid2" style="margin-top:10px">
      <div><label class="lbl">Processor limit (%)</label><input id="s_cpuPct" class="field mono" type="number" min="10" max="100" value="${c.cpuPct}"></div>
      <div><label class="lbl">Memory limit (%)</label><input id="s_ramPct" class="field mono" type="number" min="10" max="75" value="${c.ramPct}"></div>
      <div><label class="lbl">Disk limit (GB)</label><input id="s_diskGB" class="field mono" type="number" min="5" value="${c.diskGB}"></div>
      <div><label class="lbl" for="s_workers">Pieces at the same time</label><input id="s_workers" class="field mono" type="number" min="1" max="32" value="${Math.max(1, c.workers || 1)}" ${c.provider === 'api' ? 'disabled' : ''}><small style="display:block;margin-top:6px;line-height:1.45">More is faster, but uses up your AI sooner.</small></div>
      <div><label class="lbl" for="s_timeFormat">Time format</label><select id="s_timeFormat" class="field"><option value="24h" ${c.timeFormat !== '12h' ? 'selected' : ''}>24-hour (23:10)</option><option value="12h" ${c.timeFormat === '12h' ? 'selected' : ''}>AM/PM (11:10 PM)</option></select></div>
    </div>
    <div style="margin-top:14px"><label class="lbl" for="settings-work-folder">Work folder</label>
      <textarea id="settings-work-folder" class="field mono" rows="3" readonly spellcheck="false" aria-describedby="settings-work-folder-help" style="resize:vertical;overflow-wrap:anywhere">${esc(c.workDir || '')}</textarea>
      <small id="settings-work-folder-help" style="display:block;margin-top:6px">Where the work is kept, on the computer running DecompQuest. It was chosen during setup. With Docker, this is inside the container.</small></div>
    <div class="card" style="margin-top:14px;padding:14px"><b>What your plan has left</b><p><small>${c.provider === 'codex' ? 'See what your ChatGPT plan has left. This does not use any of it.' : c.provider === 'api' ? 'DecompQuest adds up what it spends.' : 'Claude reports your usage while it works.'}</small></p>${c.provider === 'codex' ? `<button class="btn ghost sm" data-act="refreshquota" ${W.quotaBusy ? 'disabled' : ''}>${W.quotaBusy ? 'Checking usage…' : 'Check now'}</button>` : ''}${quota ? `<small style="display:block;margin-top:8px">Checked ${esc(ago(quota.observedAt))} · Codex account limits across Codex apps</small>${quota.windows.map(w => `<p><b>${esc(w.bucket)} · ${w.windowDurationMins === 10080 ? 'weekly' : esc(w.windowDurationMins) + '-minute'} allowance</b><br>${Math.max(0,100-w.usedPercent).toFixed(0)}% remaining${w.resetsAt ? ' · resets ' + esc(new Date(w.resetsAt*1000).toLocaleDateString()) + ' ' + esc(formatClock(new Date(w.resetsAt*1000))) : ''}</p>`).join('')}` : ''}</div>
    <small style="display:block;margin-top:10px">When does it work? Only when you press Start.${S.handInDisabled ? ' Finished work stays on this computer: this version sends nothing to any game team.' : ''} · Version ${esc(S.version)}</small>
    </div>
    <p class="quitline"><button class="btn ghost sm" data-act="quit">Quit DecompQuest</button></p>
    <div class="foot stick"><button class="btn ghost" data-act="closemodal">Cancel</button><div class="row"><button class="btn" data-act="savesettings">Save</button></div></div>
  </div></div>`;
}

function scheduleModal() {
  const c = S.config;
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" style="padding:26px">
    <h1 style="font-size:24px">Stop by itself after</h1><p class="sub">${S.shift.timeLeft ? esc(S.shift.timeLeft) + ' left.' : 'Pick a time, or let it run.'}</p>
    <div class="pills">${TIMERS.map(([h, n]) => `<button class="pill ${c.shiftHours === h ? 'ok' : ''}" style="font-size:14px;padding:7px 14px" data-act="settimer" data-h="${h}">${n}</button>`).join('')}</div>
    <div class="row" style="margin-top:14px;align-items:center"><input id="customh" class="field" type="number" min="0.5" step="0.5" placeholder="Other: hours" aria-label="Hours" style="max-width:180px"><button class="btn ghost sm" data-act="settimercustom">Set</button></div>
    <label style="display:flex;gap:10px;align-items:center;margin-top:16px;font-size:14px;cursor:pointer" data-act="autostart"><span class="chk ${c.autoStart ? 'on' : ''}">${c.autoStart ? '✓' : ''}</span>Open DecompQuest when my computer starts (it stays paused)</label>
    <div class="foot"><span></span><button class="btn" data-act="closemodal">Done</button></div></div></div>`;
}

function shareModal() {
  const full = S.remote.fullLink || S.remote.link;
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" style="padding:26px;display:flex;gap:24px;flex-wrap:wrap;align-items:center">
    <div style="flex:1;min-width:240px"><h1 style="font-size:24px">Open on your phone</h1><p class="sub">${full ? 'Scan the code, or copy the link. Anyone with this link can pause and start your AI, so keep it to yourself.' : 'The online link is off or still connecting (' + esc(S.remote.status) + ').'}</p>
    ${full ? `<button class="btn ghost sm" data-act="copy" data-v="${esc(full)}">Copy link</button>` : ''}</div>
    ${full ? `<div class="card qr">${qrSVG(full)}<b>Scan with your phone</b></div>` : ''}</div></div>`;
}

/* ---------- events ---------- */
async function setCfg(patch) { try { S.config = await api('api/config', patch); } catch (e) { W.err = e.message; } render(); }

async function loadStepData() {
  const at = step;
  if (at === 'find' && !W.library) await loadFolders().catch(e => { W.folders = W.folders || []; W.err = e.message; });
  if (at === 'ai') {
    W.provider = await api('api/provider').catch(() => W.provider);
    // Someone already signed in to the other tool should not have to pick it.
    const P = W.provider || {}, c = S.config.provider, other = { claude: 'codex', codex: 'claude' }[c];
    if (other && !(P[c] || {}).loggedIn && (P[other] || {}).loggedIn && !(P.login || {}).running) await setCfg({ provider: other });
  }
  if (at === 'limits') {
    W.hw = await api('api/hardware').catch(() => W.hw);
    W.advice = await api('api/setup/limits', { ids: S.projects.filter(p => p.selected).map(p => p.id) }).catch(() => W.advice);
    if (W.advice && !W.advised && !S.config.setupDone) { W.advised = true; await setCfg({ cpuPct: W.advice.cpuPct, ramPct: W.advice.ramPct, diskGB: W.advice.diskGB }); }
  }
  if (step === at) render();
}

function uploadGame(id, file) {
  W.games[id] = { busy: true, copyStarted: Date.now(), name: file.name, size: (file.size / 2 ** 30 >= 1 ? (file.size / 2 ** 30).toFixed(1) + ' GB' : (file.size / 2 ** 20).toFixed(0) + ' MB') };
  render();
  const x = new XMLHttpRequest();
  x.open('POST', `api/game/upload?project=${encodeURIComponent(id)}&name=${encodeURIComponent(file.name)}`);
  x.setRequestHeader('X-SC', '1');
  x.upload.onprogress = e => { if (e.lengthComputable && e.total > 0) {
    const g = W.games[id], elapsed = (Date.now() - g.copyStarted) / 1000;
    g.pct = Math.min(99, Math.floor(e.loaded / e.total * 100));
    g.progressAt = Date.now();
    g.etaSeconds = elapsed >= 1 && e.loaded > 0 && e.loaded < e.total ? (e.total - e.loaded) * elapsed / e.loaded : undefined;
    render();
  } };
  x.upload.onload = () => { W.games[id].phase = 'checking'; W.games[id].checkStarted = Date.now(); render(); };
  x.onload = async () => {
    let r = {}; try { r = JSON.parse(x.responseText); } catch (e) { }
    W.games[id] = { ...W.games[id], busy: false, title: r.title || '', msg: r.ok ? '' : (r.message || r.error || 'DecompQuest received the file but could not check it. Choose the file again. If this keeps happening, restart DecompQuest and retry.') };
    await refresh();
  };
  x.onerror = () => { W.games[id] = { ...W.games[id], busy: false, title: 'The upload did not finish', msg: 'The game file could not reach the DecompQuest computer. Keep this page open, check that both devices are still connected to the same network, then choose the file again.' }; render(); };
  x.send(file);
}

let pendingFileFor = null;
function pendingGame() { const p = S.projects.find(p => p.selected && !p.gameOk); return p && p.id; }

function bind() {
  DQ.slot('bind');
  const am = $('#aiModel'); if (am) am.onchange = () => { delete typed.aiModel; setCfg({[am.dataset.key]: am.value}); };
  const r = $('#reserve'); if (r) r.oninput = e => { S.config.reservePct = +e.target.value; softRender(); }, r.onchange = e => setCfg({ reservePct: +e.target.value });
  ['cpuPct', 'ramPct', 'diskGB'].forEach(id => {
    const el = $('#' + id); if (!el) return;
    el.oninput = e => { S.config[id] = +e.target.value; softRender(); };
    el.onchange = e => setCfg({ [id]: +e.target.value });
  });
  const pace = $('#s_paceWeek'); if (pace) pace.onchange = () => render(); // the line below it explains the picked choice
  const rmode = $('#s_remoteMode'); if (rmode) rmode.onchange = () => { typed.s_remoteMode = rmode.value; rmode.previousElementSibling.textContent = rmode.selectedOptions[0].text + ' ▾'; };
  const wd = $('#workDir'); if (wd) wd.onchange = e => (delete typed.workDir, setCfg({ workDir: e.target.value.trim() }));
  const nn = $('#nickname'); if (nn) nn.onchange = e => setCfg({ nickname: e.target.value.trim().slice(0, 32) || S.config.nickname });
  const se = $('#search'); if (se) se.oninput = e => { W.search = e.target.value; render(); };
  for (const id of ['apiVendor', 'apiModel', 'apiKey', 'moneyCap', 'apiBase']) {
    const el = $('#' + id); if (!el) continue;
    el.onchange = e => { delete typed[id]; const v = id === 'moneyCap' ? +e.target.value : e.target.value.trim(); if (id === 'apiKey' && !v) return; setCfg({ [id]: v, ...(id === 'apiVendor' ? { apiModel: (VENDORS.find(x => x[0] === v) || VENDORS[0])[3][0] || '' } : {}) }); }; // each service has its own model names
  }
  const f = $('#file');
  if (f) f.onchange = e => { const file = e.target.files[0]; const id = pendingFileFor || pendingGame(); if (file && id) uploadGame(id, file); f.value = ''; };
  const drop = $('#drop');
  const dropTargets = [drop, ...document.querySelectorAll('[data-drop]')].filter(Boolean);
  for (const el of dropTargets) {
    el.ondragover = e => { e.preventDefault(); el.classList.add('over'); };
    el.ondragleave = () => el.classList.remove('over');
    el.ondrop = e => { e.preventDefault(); el.classList.remove('over'); const file = e.dataTransfer.files[0]; const id = el.dataset.drop || pendingGame(); if (file && id) uploadGame(id, file); };
  }
}

document.addEventListener('click', async e => {
  const el = e.target.closest('[data-act]'); if (!el) return;
  const a = el.dataset.act;
  try {
    switch (a) {
      case 'dismiss-error': W.err = ''; render(); break;
      case 'morenumbers': W.numbers = !W.numbers; render(); break;
      case 'moresettings': W.moreSettings = !W.moreSettings; render(); break;
      case 'preset': { const p = presets()[+el.dataset.i]; await setCfg({ cpuPct: p.cpu, ramPct: p.ram }); break; }
      case 'pickprov': if (el.dataset.p !== 'api') { if (S.config.provider !== el.dataset.p) await setCfg({ provider: el.dataset.p }); } else if (!usesApi()) { W.apiOpen = true; render(); if (!S.config.apiKey) await setCfg({ apiModel: vendorOf(S.config)[3][0] || S.config.apiModel }); } if (el.dataset.p === 'api') api('api/provider/install', { provider: 'opencode' }); break;
      case 'install': case 'login': e.stopPropagation(); W.aiBusy = true; render(); // the button answers at once
        try { await setCfg({ provider: el.dataset.p }); await api('api/provider/' + a, { provider: el.dataset.p }); pollProvider(a === 'install'); } catch (err) { W.aiBusy = false; throw err; } break;
      case 'sendcode': await api('api/provider/code', { code: $('#code').value }); break;
      case 'pickfolder': { const r = await api('api/folder/pick', {}); if (r.path) await setCfg({ workDir: r.path }); await loadStepData(); break; }
      case 'timer': await setCfg({ shiftHours: +el.dataset.h }); break;
      case 'timercustom': { const h = parseFloat(window.prompt ? (prompt('How many hours?', '2') || '') : ''); if (h > 0) await setCfg({ shiftHours: h }); break; }
      case 'autostart': await setCfg({ autoStart: !S.config.autoStart }); break;
      case 'filter': W.filter = el.dataset.c; render(); break;
      case 'choosefile': pendingFileFor = el.dataset.id || null; $('#file').click(); break;
      case 'handin': if (S.config.handIn !== el.dataset.v) await setCfg({ handIn: el.dataset.v }); break;
      case 'ghstart': e.stopPropagation(); W.ghErr = ''; try { await api('api/github/start', {}); pollGitHub(); } catch (err) { W.ghErr = err.message; } await loadStepData(); break;
      case 'stats': await setCfg({ statsOptIn: !S.config.statsOptIn }); break;
      case 'opendash': W.showDone = false; step = 'first'; await refresh(); break;
      case 'copy': { let ok = false; try { if (navigator.clipboard && window.isSecureContext) { await navigator.clipboard.writeText(el.dataset.v); ok = true; } } catch (err) { }
        if (!ok) { const ta = document.createElement('textarea'); ta.value = el.dataset.v; document.body.appendChild(ta); ta.select(); try { ok = document.execCommand('copy'); } catch (err) { } ta.remove(); }
        el.textContent = ok ? 'Copied ✓' : 'Select and copy the link'; break; }
      case 'pause':
        await api('api/shift', { action: 'stop' });
        if (stateUnavailable) { stateUnavailable.paused = true; render(); }
        await refresh(); break;
      case 'start': if (!S.config.consentAt && S.canConfigure) { W.consent = false; modal = consentModal; render(); break; } await api('api/shift', { action: 'start' }); await refresh(); break;
      case 'retrypiece': await api('api/piece/retry',{id:el.dataset.id}); await refresh(); break;
      case 'gametoggle': await api('api/project/toggle', { id: el.dataset.id, enabled: el.dataset.on === '1' }); await refresh(); if (el.dataset.all && !S.shift.active) $('[data-act="start"]').click(); break;
      case 'tab': tab = el.dataset.t; render(); window.scrollTo(0, 0); break;
      case 'settings': for (const k in typed) if (k.startsWith('s_')) delete typed[k]; modal = settingsModal; W.moreSettings = false; W.pwaNote = W.appNote = ''; render(); break;
      case 'checkupdate': if (/not configured in this build/.test((W.update || {}).message)) { window.open('https://decompquest.com', '_blank', 'noopener'); break; } await api('api/update/check', {}); await refresh(); break;
      case 'refreshquota': W.quotaBusy = true; render(); try { W.quota = await api('api/usage/refresh', {}); await refresh(); } finally { W.quotaBusy = false; render(); } break;
      case 'installupdate': if (confirm('Pause is required. Install the signed update and restart DecompQuest now? Your saved settings and work will stay.')) { const r = await api('api/update/install', {}); W.update = {installing:true,message:r.message}; render(); } break;
      case 'schedule': modal = scheduleModal; render(); break;
      case 'share': modal = shareModal; render(); break;
      case 'installpwa': { const r = await window.SpareCyclesPWA.install(); W.appNote = r.message; render(); break; }
      case 'enablenotify': { const r = await window.SpareCyclesPWA.enableNotifications(); W.pwaNote = r.ok ? '' : r.message; render(); break; }
      case 'disablenotify': { window.SpareCyclesPWA.disableNotifications(); W.pwaNote = ''; render(); break; }
      case 'closemodal': if (e.target === el || el.tagName === 'BUTTON') { modal = null; render(); } break;
      case 'settimer': await api('api/shift', { action: 'timer', hours: +el.dataset.h }); await refresh(); break;
      case 'settimercustom': { const h = parseFloat($('#customh').value); if (h > 0) { await api('api/shift', { action: 'timer', hours: h }); await refresh(); } break; }
      case 'nowait': await setCfg({ paceWeek: false }); await refresh(); break;
      case 'savesettings': {
        const p = {};
        for (const k of ['cpuPct', 'ramPct', 'diskGB', 'reservePct', 'moneyCap', 'workers']) { const el2 = $('#s_' + k); if (el2) p[k] = +el2.value; }
        p.remoteMode = $('#s_remoteMode').value;
        p.timeFormat = $('#s_timeFormat').value;
        const pace = $('#s_paceWeek'); if (pace) p.paceWeek = pace.value === '1';
        const model = $('#s_aiModel'); if (model) p[model.dataset.key] = model.value;
        await setCfg(p); modal = null; await refresh(); break;
      }
      case 'addgame': W.forceWizard = true; W.showDone = false; W.selected = null; W.library = null; W.trail = []; step = 'find'; render(); await loadStepData(); break;
      case 'endwiz': await leaveWizard(); break;
      case 'quit': await api('api/quit', {}); document.body.innerHTML = '<div class="wiz"><h1>DecompQuest is closed</h1><p class="sub">Start it again any time from the app icon.</p></div>'; clearInterval(timer); break;
      default: { const act = DQ.actions[a] || wizardActions[a]; if (act) await act(el, e); }
    }
  } catch (err) { W.err = err.message || 'An unexpected problem stopped this action. Nothing was changed. Reload the page and try again.'; render(); }
});

let providerPoll = 0;
function pollProvider(install) {
  let n = 0;
  const p = S.config.provider;
  clearInterval(providerPoll);
  const t = providerPoll = setInterval(async () => {
    if (S.config.provider !== p) { clearInterval(t); W.aiBusy = W._loginStarted = false; return; } // given up: another AI was chosen
    W.provider = await api('api/provider').catch(() => W.provider); W.aiBusy = false;
    const st = (W.provider || {})[p] || {}, ins = ((W.provider || {}).install || {})[p] || {};
    if (install && ins.done && !st.loggedIn && !(W.provider.login || {}).running && !W._loginStarted) {
      W._loginStarted = true; api('api/provider/login', { provider: p }).catch(() => { });
    }
    render();
    if (st.loggedIn || ins.error || ++n > 400) { clearInterval(t); W._loginStarted = false; if (st.loggedIn && step === 'ai') W.aiOnly ? aiChanged() : go('limits'); }
  }, 1500);
}
function pollGitHub() {
  let n = 0;
  const t = setInterval(async () => { W.github = await api('api/github').catch(() => W.github); render(); if ((W.github || {}).user || ++n > 200) clearInterval(t); }, 3000);
}

const timer = setInterval(() => { if (!statePoll && !document.hidden && !(document.activeElement && document.activeElement.type === 'range')) refresh(); }, 3000);
// a file dropped outside a drop zone must not navigate away from the dashboard
window.addEventListener('dragover', e => e.preventDefault()); window.addEventListener('drop', e => e.preventDefault());
refresh().then(loadStepData);
