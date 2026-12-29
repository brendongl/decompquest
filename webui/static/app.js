/* DecompQuest UI: setup wizard + dashboard (desktop + phone). Plain JS, relative URLs so it also works
   behind the relay at /s/<code>/. */
'use strict';
const $ = (s, el = document) => el.querySelector(s);
const col = c => /^#[0-9a-fA-F]{3,8}$/.test(String(c || '')) ? c : '#2980b9';
const num = v => (Number.isFinite(+v) ? +v : 0);
const safeUrl = u => /^https:\/\/github\.com\//.test(String(u || '')) ? u : '';
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const LOGO = (s = 22) => `<img src="${s <= 32 ? 'icon.svg' : 'logo.svg'}" width="${s}" height="${s}" alt="" style="object-fit:contain;flex-shrink:0">`;

async function api(path, body) {
  const opt = body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-SC': '1' }, body: JSON.stringify(body) };
  let r;
  try { r = await fetch(path, opt); }
  catch (err) { throw new Error('DecompQuest could not reach the service running on this computer. Check that it is still running and that this device is connected to the same network, then try again.'); }
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j.error || `DecompQuest could not finish that action. Reload the page and try again. The service returned error ${r.status}.`);
  return j;
}

let S = null;            // /api/state
let offline = false;
let step = 'first';      // wizard screen, see wizard()
let tab = 'shift';       // phone tab
let W = { provider: null, hw: null, projects: null, filter: 'All', search: '', selected: null, games: {}, err: '', trail: [], team: {}, folders: null, library: null };
let modal = null;
const STEPS = 4;

async function refresh() {
  try { S = await api('api/state'); offline = false; } catch (e) { offline = true; render(); return; }
  window.SpareCyclesPWA?.observe(S);
  if (modal === settingsModal) { try { W.update = await api('api/update'); } catch (e) { W.update = {message: e.message}; } }
  if (['done', 'files'].includes(step) && S.canConfigure) { try { W.library = await api('api/library/status', {}); } catch (e) { W.err = e.message; } }
  render();
}

// Text the user is typing but hasn't saved yet survives re-renders (keyed by input id).
const typed = {};
document.addEventListener('input', e => { const t = e.target; if (t.id && t.type !== 'range' && t.type !== 'file') typed[t.id] = t.value; });
function html() {
  let page = '';
  if (!S && offline) page = `<div class="wiz"><div style="margin-bottom:6px">${LOGO(56)}</div><h1>DecompQuest is offline</h1><p class="sub">This page is saved on your device, but it cannot reach DecompQuest on the computer. Make sure the computer is on and DecompQuest is running. This page will reconnect by itself.</p></div>`;
  else if (S && ((!S.config.setupDone && S.canConfigure) || W.showDone || W.forceWizard)) page = wizard();
  else if (S) page = `${offline ? '<div class="offline">Connection lost · trying again automatically…</div>' : ''}${dashboard()}${modal ? modal() : ''}`;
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
  const app = $('#app'), next = html();
  if (step === 'first' && next === lastPage) return; // let the first screen's animation finish
  lastPage = next;
  const a = document.activeElement, focus = a && a.id, caret = a && a.selectionStart;
  app.innerHTML = next;
  for (const [id, v] of Object.entries(typed)) { const el = $('#' + id); if (el && el.value !== v) el.value = v; }
  if (focus && $('#' + focus)) { const el = $('#' + focus); el.focus(); try { if (caret != null) el.setSelectionRange(caret, caret); } catch (e) { } }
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
const stepsBar = () => W.forceWizard ? '' : `<div class="steps" role="img" aria-label="Step ${PHASE[step]} of ${STEPS}">${Array.from({ length: STEPS }, (_, i) => `<i class="${i < PHASE[step] ? 'on' : ''}"></i>`).join('')}</div>`;
const foot = (next, label = 'Next →', back = true, disabled = false) =>
  `<div class="foot">${back ? `<button class="btn ghost" data-act="back">Back</button>` : '<span></span>'}<button class="btn" data-act="${next}" ${disabled ? 'disabled' : ''}>${label}</button></div>`;
const plural = (n, one, many = one + 's') => `${n} ${n === 1 ? one : many}`;

function wizard() {
  const screens = { first: wFirst, find: wFind, matches: wMatches, none: wNone, list: wList, files: wFiles, later: wLater, ai: wAI, limits: wLimits, done: wDone };
  if (!screens[step] || (step === 'first' && W.forceWizard)) step = W.forceWizard ? 'find' : 'first';
  return `<div class="wiz wiz-${step} ${step === 'list' || step === 'matches' ? 'wiz-games' : ''}">${screens[step]()}</div>`;
}

// go() remembers the way so Back always returns to the screen the player came from.
function go(name) { if (step !== name) W.trail.push(step); step = name; W.err = ''; render(); window.scrollTo(0, 0); return loadStepData(); }
function goBack() {
  const was = W.trail.pop();
  if (!was && W.forceWizard) { W.forceWizard = false; step = 'first'; return refresh(); }
  step = was || 'first'; W.err = ''; render(); window.scrollTo(0, 0); return loadStepData();
}

/* ---------- first screen ---------- */
// The start of almost every GameCube function: "make room, remember where to return". Not game data.
const MATCH_BYTES = ['94', '21', 'FF', 'F0', '7C', '08', '02', 'A6'];
function wFirst() {
  const row = (label, cls) => `<div class="bytes ${cls}"><small>${label}</small><div class="mono">${MATCH_BYTES.map((b, i) => `<i style="--i:${i}">${b}</i>`).join('')}</div></div>`;
  return `<div class="first-logo">${LOGO(56)}</div>
  <h1>Hey gamer 👋</h1>
  <p class="sub">Fans are rebuilding the code of classic games, one small piece at a time, so the games can be preserved and run anywhere. Your AI can rebuild pieces too, in its leftover time.</p>
  <div class="row first-go"><button class="btn" data-act="findgames">Find my games</button>${DQ.actions.demo ? '<button class="btn ghost" data-act="demo">Try the demo</button>' : ''}</div>
  <div class="card match" aria-hidden="true">${row('The original game', 'want')}${row('The piece your AI wrote', 'got')}</div>
  <p class="first-note">A piece only counts when every byte is the same as the original. DecompQuest checks that on your computer, against your own copy of the game. Your game files are never uploaded.</p>`;
}

/* ---------- find: which folders to look in ---------- */
function wFind() {
  const L = W.library || {}, F = W.folders;
  const n = F ? F.filter(f => f.on).length : 0;
  if (L.running) return `${stepsBar()}
  <h1>Looking for your games</h1><p class="sub">Only the label of each disc is read, so this is quick. Your files are not changed.</p>
  <div class="card scan" role="status"><div class="scan-n"><b class="mono">${num(L.checked)}</b> ${num(L.checked) === 1 ? 'file' : 'files'} checked<br><b class="mono hit">${num(L.matched)}</b> ${num(L.matched) === 1 ? 'game' : 'games'} you can help</div>
    <p>${esc(L.message || '')}</p><small class="mono clip">${esc(L.current || '')}</small></div>
  <div class="foot"><button class="btn ghost" data-act="librarycancel">Stop looking</button></div>`;
  const rows = !F ? '<div class="card"><small>Checking where games are usually kept…</small></div>' : F.map((f, i) => `<button class="card click folder ${f.on ? 'sel' : ''}" data-act="togglefolder" data-i="${i}" role="checkbox" aria-checked="${!!f.on}"><span class="chk ${f.on ? 'on' : ''}">${f.on ? '✓' : ''}</span><span class="mono path">${esc(f.path)}</span>${f.source === 'dolphin' ? '<span class="pill ok">Your Dolphin games</span>' : ''}</button>`).join('');
  const typePath = W.typePath || S.isRemote;
  return `${stepsBar()}
  <h1>Where are your games?</h1><p class="sub">Tick the folders DecompQuest may look in, subfolders included. It opens nothing else, and it never changes or uploads your files.</p>
  <div class="folders">${rows}</div>
  ${F && !F.length ? '<p class="hint">No usual game folder was found on this computer. Choose the one that holds your disc images.</p>' : ''}
  <div class="row folder-more">${S.isRemote ? '' : '<button class="btn ghost sm" data-act="librarypick">Choose another folder…</button>'}${typePath ? '' : '<button class="linkbtn" data-act="typepath">Type a folder path</button>'}</div>
  ${typePath ? `<div class="row typepath"><input id="library-path" class="field mono" placeholder="Full folder path" aria-label="Game folder path"><button class="btn ghost sm" data-act="addpath">Add folder</button></div>${S.isRemote ? '<small class="hint">This is a folder on the computer running DecompQuest. With Docker, share the folder with the container first.</small>' : ''}` : ''}
  ${L.message && !L.done ? `<p class="hint" role="status">${esc(L.message)}</p>` : ''}
  ${W.helper && !W.helper.ready ? `<p class="hint">If a GameCube or Wii disc turns up, DecompQuest first gets a small free disc reader (about ${num(W.helper.mb)} MB, one time).</p>` : ''}
  <p class="hint"><button class="linkbtn" data-act="showlist">See which games work today</button></p>
  ${foot('libraryscan', n > 1 ? `Scan ${n} folders` : 'Scan this folder', true, !n)}`;
}

/* ---------- projects as one row per game ---------- */
function consoleOf(p) { return p.console || '?'; }
const REGION = { USA: 'American', EUR: 'European', JPN: 'Japanese' };
const versionWords = p => `${REGION[p.region] || p.region || 'Any'} version${p.revision ? `, disc revision ${p.revision}` : ''}`;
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
  const badge = p.aiPolicy === 'welcomes' ? '<span class="pill ok">Welcomes AI</span>' : p.aiPolicy === 'assisted' ? '' : '<span class="pill">AI permission unconfirmed</span>';
  const m = matchFor(p.id), done = num(p.nowPct ?? p.progressPct);
  const others = group ? group.teams.filter(t => t.id !== p.id) : [];
  const open = group && W.open === group.key;
  return `<div class="card proj ${on ? 'sel' : ''}"><button class="proj-main" ${added ? 'disabled' : `data-act="toggleproj" data-id="${esc(p.id)}"`} role="checkbox" aria-checked="${on}">
      ${added ? '' : `<span class="chk ${on ? 'on' : ''}">${on ? '✓' : ''}</span>`}<span class="cover" style="background:${col(p.color)}">${esc(p.emoji || '🎮')}</span>
      <span class="proj-t"><b>${esc(p.game)}</b><small>${esc(consoleOf(p))} · ${esc(versionWords(p))}</small>${m ? `<small class="mono clip">${esc(m.file)}</small>` : ''}</span>
      <span class="proj-pct"><b class="mono">${done >= 99.95 ? 100 : done.toFixed(0)}%</b><small>rebuilt</small></span></button>
    <div class="proj-more ${added ? 'nochk' : ''}">${added ? '<span class="pill ok">✓ Already added</span>' : ''}${badge}${experimental ? '<span class="pill warn">Experimental adapter</span>' : ''}<a href="https://github.com/${esc(p.repo)}" target="_blank" rel="noopener" title="${esc(activityLabel(p))}">Team ${esc(teamOf(p))} ↗</a>
      ${others.length ? `<button class="linkbtn" data-act="otherteams" data-k="${esc(group.key)}" aria-expanded="${!!open}">Other teams (${others.length})</button>` : ''}</div>
    ${m && !m.exact ? '<small class="proj-note">The label is right. The exact version is checked when the game is copied in.</small>' : ''}
    ${experimental && p.supportNote ? `<small class="proj-note">${esc(p.supportNote)}</small>` : ''}
    ${open ? `<div class="teams"><small>These teams rebuild the same game separately. Your work goes to the one you pick.</small>${others.map(t => `<div><span><b>${esc(teamOf(t))}</b><small>${num(t.nowPct ?? t.progressPct).toFixed(0)}% rebuilt · ${esc(activityLabel(t))}</small></span><button class="btn ghost sm" data-act="useteam" data-k="${esc(group.key)}" data-id="${esc(t.id)}">Help this team</button></div>`).join('')}</div>` : ''}</div>`;
}

function activityTime(p) { const t = Date.parse(p.lastActivity); return Number.isFinite(t) ? t : 0; }
function activityLabel(p) { return activityTime(p) ? `Last code push: ${new Date(activityTime(p)).toISOString().slice(0, 10)}` : 'Last code push: not known'; }
function sortedProjects(ps) { return [...ps].sort((a, b) => activityTime(b) - activityTime(a) || a.game.localeCompare(b.game) || a.id.localeCompare(b.id)); }
function formatClock(value) { return new Date(value).toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', hourCycle: S.config.timeFormat === '12h' ? 'h12' : 'h23' }); }
function copyETA(g) {
  if (!Number.isFinite(g.etaSeconds) || Date.now() - g.progressAt > 10000) return 'Estimating time remaining…';
  return g.etaSeconds < 60 ? `About ${Math.max(1, Math.ceil(g.etaSeconds))}s remaining` : `About ${Math.ceil(g.etaSeconds / 60)} min remaining`;
}

/* ---------- matches: what the scan found ---------- */
function wMatches() {
  const gs = foundGroups(), L = W.library || {}, n = W.selected ? W.selected.size : 0;
  if (!W.selected) W.selected = new Set();
  const unused = L.problems || [];
  return `${stepsBar()}
  <h1>You can help ${gs.length === 1 ? 'this game' : `these ${gs.length} games`}</h1><p class="sub">Found on this computer, and the right version for the team. Untick any you want to leave out.</p>
  <div class="games">${gs.map(g => projRow(g.best, g)).join('')}</div>
  <p class="hint links">${unused.length ? `<button class="linkbtn" data-act="unused" aria-expanded="${!!W.unused}">Why other files were left out</button>` : ''}<button class="linkbtn" data-act="showlist">All games that work today</button></p>
  ${W.unused ? leftOut(unused) : ''}
  <div class="game-nav">${foot('usematches', n ? `${W.forceWizard ? 'Add' : 'Help with'} ${n === 1 ? 'this game' : `these ${n} games`} →` : 'Tick at least one', true, !n)}</div>`;
}
const leftOut = ps => `<div class="card leftout">${ps.map(p => `<p><b class="mono clip">${esc(p.file)}</b><small>${p.game ? esc(p.game) + ': ' : ''}${esc(p.message)}</small></p>`).join('')}</div>`;

/* ---------- none: nothing matched ---------- */
const DISC_GUIDE = 'https://dolphin-emu.org/docs/guides/ripping-games/';
function worksTable() {
  const gs = gameGroups(S.projects.filter(isAvailable)).map(g => g.best).sort((a, b) => a.game.localeCompare(b.game));
  return `<ul class="works">${gs.map(p => `<li><b>${esc(p.game)}</b><small>${esc(consoleOf(p))} · ${esc(versionWords(p))}</small></li>`).join('')}</ul>`;
}
function wNone() {
  const L = W.library || {}, close = (L.problems || []).filter(p => p.game);
  return `${stepsBar()}
  <h1>No game to help with yet</h1><p class="sub">${num(L.checked) ? `${plural(num(L.checked), 'file')} checked, and none is a game and version that works today.` : 'There were no game files in that folder.'} It has to be your own copy, in exactly the version listed below.</p>
  ${close.length ? `<h2 class="gap">Close, but not the right version</h2>${leftOut(close)}` : ''}
  <div class="card guide"><div><h2>Do you own one of these on disc?</h2><small>Dolphin's official guide shows how to copy your own GameCube and Wii discs to your computer.</small></div><a class="btn ghost sm" href="${DISC_GUIDE}" target="_blank" rel="noopener">Read Dolphin's guide ↗</a></div>
  ${DQ.actions.demo ? '<div class="card guide"><div><h2>See it work without a game</h2><small>The demo rebuilds a small game made for DecompQuest. It takes about a minute.</small></div><button class="btn ghost sm" data-act="demo">Try the demo</button></div>' : ''}
  <h2 class="gap">Games that work today</h2>${worksTable()}
  <div class="foot"><button class="btn ghost" data-act="showlist">Pick a file</button><button class="btn" data-act="findgames">Look in another folder</button></div>`;
}

/* ---------- list + files: pick by hand ---------- */
function wList() {
  if (!W.selected) W.selected = new Set(S.projects.filter(p => p.selected).map(p => p.id));
  const all = gameGroups(sortedProjects(S.projects.filter(isAvailable))), later = S.projects.length - S.projects.filter(isAvailable).length;
  const consoles = ['All', ...new Set(all.map(g => consoleOf(g.best)))];
  const q = W.search.toLowerCase(), here = g => g.teams.some(p => matchFor(p.id) || p.gameOk);
  const shown = all.filter(g => (W.filter === 'All' || consoleOf(g.best) === W.filter) && (!q || g.best.game.toLowerCase().includes(q))).sort((a, b) => here(b) - here(a));
  const n = W.selected.size;
  return `${stepsBar()}
  <h1>Games that work today</h1><p class="sub">Every team here welcomes AI help or already uses AI. Tick the games you own, then add your copy.</p>
  <div class="filters">${consoles.map(cn => `<button class="pill ${W.filter === cn ? 'ok' : ''}" data-act="filter" data-c="${esc(cn)}" aria-pressed="${W.filter === cn}">${esc(cn)}</button>`).join('')}<input id="search" class="field" type="search" placeholder="Search games" aria-label="Search games" value="${esc(W.search)}"></div>
  <div class="games">${shown.map(g => projRow(g.teams.find(p => W.selected.has(p.id)) || g.best, g)).join('') || '<div class="card"><small>No games match.</small></div>'}</div>
  ${later ? `<p class="hint"><button class="linkbtn" data-act="showlater">Coming later: ${plural(later, 'more project')}</button></p>` : ''}
  <div class="game-nav">${foot('savegames', n ? `Continue with ${plural(n, 'game')} →` : 'Tick at least one', true, !n)}</div>`;
}

function laterRow(p, why = '') {
  const unsure = p.aiPolicy !== 'welcomes' && p.aiPolicy !== 'assisted';
  return `<li><b>${esc(p.game)}</b><small>${esc(why.startsWith(consoleOf(p)) ? 'Team ' + teamOf(p) : consoleOf(p))}${unsure ? ' · AI permission unconfirmed' : ''}</small></li>`;
}
function wLater() {
  const groups = new Map();
  for (const p of S.projects.filter(p => !isAvailable(p))) { const k = p.later || 'Not supported yet'; groups.set(k, [...(groups.get(k) || []), p]); }
  const rebuilt = 'Already fully rebuilt';
  const order = [...groups].sort((a, b) => (a[0] === rebuilt) - (b[0] === rebuilt) || b[1].length - a[1].length);
  return `${stepsBar()}
  <h1>Coming later</h1><p class="sub">These projects do not run on this computer yet. Each group says what is missing.</p>
  ${order.map(([why, ps]) => `<h2 class="gap">${esc(why)}</h2><ul class="works">${ps.sort((a, b) => a.game.localeCompare(b.game)).map(p => laterRow(p, why)).join('')}</ul>`).join('')}
  <p class="hint">Rebuilding a game yourself? <a href="https://decompquest.com/add.html" target="_blank" rel="noopener">Add your project</a></p>
  <div class="foot"><button class="btn ghost" data-act="back">Back</button></div>`;
}

function wFiles() {
  const sel = S.projects.filter(p => p.selected);
  const allOK = sel.length && sel.every(p => p.gameOk);
  const runs = c => S.projects.some(p => isAvailable(p) && p.console === c);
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
  <h1>Add your copy of the games</h1><p class="sub">The teams cannot share the game itself, so your AI compares its work with <b>your</b> copy. It stays on this computer and is never uploaded.</p>
  <button class="card drop" id="drop" data-act="choosefile"><h2>Drop a game file here</h2><small>or click to browse · GameCube and Wii disc images${runs('N64') ? ' · N64 .z64/.v64/.n64' : ''}${runs('PS2') ? ' · PS2 .iso or .elf' : ''} · ZIP, RAR, 7z, TAR or gzip archives</small></button>
  <input type="file" id="file" class="hidden">
  <div class="games">${sel.map(row).join('')}</div>
  ${W.forceWizard ? foot('endwiz', 'Done →', true, !allOK) : foot('next', 'Next →', true, !allOK)}`;
}

/* ---------- connect AI ---------- */
function provCard(id, name, plan, tool) {
  const P = W.provider || {}, st = P[id] || {}, ins = (P.install || {})[id] || {}, lg = P.login || {};
  const sel = S.config.provider === id;
  let action;
  if (st.loggedIn) action = `<span class="pill ok">✓ ${tool} is signed in${st.account && st.account.length < 40 ? ' as ' + esc(st.account) : ''}</span>`;
  else if (ins.step && !ins.done && !ins.error) action = `<span class="pill warn" role="status">${esc(ins.step)}…</span>`;
  else if (lg.provider === id && lg.running) action = '<span class="pill warn" role="status">Finish in your browser…</span>';
  else if (!st.installed) action = `<button class="btn ghost sm" data-act="install" data-p="${id}">Install ${tool} and sign in there</button>`;
  else action = `<button class="btn ghost sm" data-act="login" data-p="${id}">Sign in to ${tool}</button>`;
  return `<div class="card click prov ${sel ? 'sel' : ''}" data-act="pickprov" data-p="${id}"><h2>${name}</h2><small>${plan}</small><div class="prov-act">${action}</div>${ins.error ? `<div class="err">${esc(ins.error)}</div>` : ''}</div>`;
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
  const items = [['auto', 'Auto · balance quality and usage'], ['default', 'Use my CLI default'], ...options];
  if (!items.some(([id]) => id === value)) items.push([value, value]);
  return `<div style="margin-top:14px"><label class="lbl" for="${settings ? 's_' : ''}aiModel">AI model</label><select class="field" id="${settings ? 's_' : ''}aiModel" data-key="${key}">${items.map(([id, label]) => `<option value="${esc(id)}" ${id === value ? 'selected' : ''}>${esc(label)}</option>`).join('')}</select><small style="display:block;margin-top:6px">Auto tries to make your quota go further: Sonnet / Sol first, Opus / Astra for retries or larger functions. Near your reserve it stays with the balanced model. This is a rule of thumb, not guaranteed savings. Model access depends on your plan and CLI version. Changes apply to the next attempt.</small></div>`;
}

function aiReady() {
  const c = S.config;
  return c.provider === 'api' ? !!c.apiKey && !!c.apiModel : !!((W.provider || {})[c.provider] || {}).loggedIn;
}
function wAI() {
  const c = S.config, api = c.provider === 'api';
  return `${stepsBar()}
  <h1>Connect your AI</h1><p class="sub">Pick what you already have. DecompQuest never sees your password.</p>
  <div class="provs">${provCard('claude', 'Claude plan', 'Pro or Max, through Claude Code', 'Claude Code')}${provCard('codex', 'ChatGPT plan', 'Plus or Pro, through Codex', 'Codex')}
    <div class="card click prov ${api ? 'sel' : ''}" data-act="pickprov" data-p="api"><h2>API key</h2><small>Pay per use, with a weekly cap you set. The clearest option under Anthropic's rules.</small><div class="prov-act">${api ? (aiReady() ? '<span class="pill ok">✓ Key saved</span>' : '<span class="pill warn">Add your key below</span>') : '<button class="btn ghost sm" data-act="pickprov" data-p="api">Use an API key</button>'}</div></div></div>
  ${api ? `<div class="card gap-s">${apiForm(c)}</div>` : loginBox()}
  <p class="hint">Runs the official Claude Code or Codex tool on your PC, signed in by you. Not affiliated with or endorsed by Anthropic or OpenAI.</p>
  ${foot('next', 'Next →', true, !aiReady())}`;
}

function apiForm(c) {
  const vendors = [['openrouter', 'OpenRouter'], ['anthropic', 'Anthropic'], ['openai', 'OpenAI'], ['google', 'Google'], ['deepseek', 'DeepSeek'], ['custom', 'Other (OpenAI-compatible URL)']];
  return `<div class="grid2">
    <div><label class="lbl" for="apiVendor">Service</label><div class="selwrap"><div class="field">${esc((vendors.find(([v]) => v === c.apiVendor) || vendors[0])[1])} ▾</div><select id="apiVendor">${vendors.map(([v, n]) => `<option value="${v}" ${c.apiVendor === v ? 'selected' : ''}>${n}</option>`).join('')}</select></div></div>
    <div><label class="lbl" for="apiModel">Model</label><input id="apiModel" class="field mono" value="${esc(c.apiModel)}" placeholder="e.g. anthropic/claude-sonnet-4.5"></div>
    <div><label class="lbl" for="apiKey">API key</label><input id="apiKey" class="field mono ${c.apiKey ? 'has' : ''}" type="password" placeholder="${c.apiKey ? esc(c.apiKey) : 'paste your key'}"></div>
    <div><label class="lbl" for="moneyCap">Weekly money cap (USD)</label><input id="moneyCap" class="field mono" type="number" min="1" step="1" value="${c.moneyCap}"></div>
    ${c.apiVendor === 'custom' ? `<div style="grid-column:1/-1"><label class="lbl" for="apiBase">Base URL</label><input id="apiBase" class="field" value="${esc(c.apiBase)}" placeholder="https://…/v1"></div>` : ''}
  </div><small style="display:block;margin-top:10px">Your key stays on this computer. DecompQuest stops when the cap is reached.</small>`;
}

/* ---------- limits: one screen, one click ---------- */
const TIMERS = [[1, '1 hour'], [3, '3 hours'], [5, '5 hours'], [0, 'Until I stop it']];
const share = p => ({ 25: 'a quarter of', 50: 'half', 75: 'three quarters of', 100: 'all of' }[p] || p + '% of');
function limitsSentence(c) {
  return `Uses up to ${share(c.cpuPct)} your processor and ${share(c.ramPct)} your memory, and ${c.provider === 'api' ? `spends at most $${(+c.moneyCap).toFixed(2)} a week` : `keeps ${c.reservePct}% of your AI week for you`}.`;
}
function wLimits() {
  const c = S.config, H = (W.hw || {}).hw || {}, A = W.advice || {}, api = c.provider === 'api';
  const cores = H.cores ? `${Math.max(1, Math.round(H.cores * c.cpuPct / 100))} of ${H.cores} cores` : c.cpuPct + '%';
  const ram = H.ramGB ? `${(H.ramGB * c.ramPct / 100).toFixed(0)} of ${H.ramGB.toFixed(0)} GB` : c.ramPct + '%';
  const free = num(A.freeGB), consent = S.config.consentAt || W.consent;
  const split = (id, label, pct, text) => `<div class="split"><span>${label}</span><div class="bar" aria-hidden="true"><b id="lb-s${id}" style="width:${Math.max(2, Math.min(100, pct))}%"></b></div><b class="mono" id="lv-s${id}">${text}</b></div>`;
  return `${stepsBar()}
  <h1>Ready to start</h1><p class="sub" id="lv-sentence">${limitsSentence(c)}</p>
  <div class="card">
    ${split('cpu', 'Processor', c.cpuPct, cores)}${split('ram', 'Memory', c.ramPct, ram)}${split('disk', 'Disk', free ? c.diskGB / free * 100 : 0, `${c.diskGB} GB${free ? ` of ${free} free` : ''}`)}
    ${api ? '' : split('ai', 'AI week', 100 - c.reservePct, `${100 - c.reservePct}% at most`)}
    <small>The coloured part is the most DecompQuest may use. The rest stays yours. It works only while a shift is on, ${c.shiftHours ? `for ${plural(c.shiftHours, 'hour')} at a time` : 'and you can pause any time'}.</small></div>
  ${A.tooFull ? `<div class="game-error" role="alert"><b>This drive is nearly full</b><span>Your games need about ${num(A.needGB)} GB and only ${free} GB is free. Free some space, pick fewer games, or choose another drive under Advanced.</span></div>` : ''}
  <p class="hint"><button class="linkbtn" id="advanced" data-act="advanced" aria-expanded="${!!W.adv}">${W.adv ? 'Hide advanced settings' : 'Advanced settings'}</button></p>
  ${W.adv ? advanced(c, H) : ''}
  ${S.config.consentAt ? '' : consentCard()}
  <p class="hint">Finished pieces stay on this computer${S.handInDisabled ? '.' : ' until you choose to send them.'}</p>
  ${foot('startfirst', W.starting ? 'Starting…' : 'Start', true, !consent || !!W.starting)}`;
}
function consentCard() {
  const api = S.config.provider === 'api';
  return `<div class="card consent"><h2>Before the first shift</h2><ul>
    <li>DecompQuest works by itself while a shift is on.</li>
    <li>${api ? 'It spends money on your own API key, up to your weekly cap.' : 'It uses up the limits of your own AI plan.'}</li>
    ${!api && S.config.provider === 'claude' ? '<li>Using a Claude plan this way is a grey area. Anthropic may or may not allow it, and can restrict your account. An API key is the clearest choice.</li>' : '<li>The AI company can restrict accounts that break its rules.</li>'}
    <li>Use only games you own.</li></ul>
    <small><a href="https://decompquest.com/terms.html" target="_blank" rel="noopener" style="text-decoration:underline">Read the full terms ↗</a></small>
    <button class="tick" id="consent" data-act="consent" role="checkbox" aria-checked="${!!W.consent}"><span class="chk ${W.consent ? 'on' : ''}">${W.consent ? '✓' : ''}</span>I understand, and the games are mine</button></div>`;
}
function consentModal() {
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" role="dialog" aria-label="Before the first shift">${consentCard()}
    <div class="foot"><button class="btn ghost" data-act="closemodal">Cancel</button><button class="btn" data-act="consentstart" ${W.consent ? '' : 'disabled'}>Start shift</button></div></div></div>`;
}
function advanced(c, H) {
  const cores = Math.max(1, Math.round((H.cores || 1) * c.cpuPct / 100));
  const ram = ((H.ramGB || 0) * c.ramPct / 100).toFixed(1);
  const free = num((W.advice || {}).freeGB), maxDisk = free ? Math.max(10, Math.min(500, free - 5)) : 200;
  const custom = !TIMERS.some(([h]) => h === c.shiftHours);
  return `<div class="card adv">
    ${slider('cpuPct', 'Processor', c.cpuPct, 10, 100, 5, `${c.cpuPct}% · ${cores} of ${H.cores || '…'} cores`)}
    ${slider('ramPct', 'Memory', c.ramPct, 10, 75, 5, `${c.ramPct}% · ${ram} GB`)}
    ${slider('diskGB', 'Disk space', Math.min(c.diskGB, maxDisk), 10, maxDisk, 5, `${c.diskGB} GB`)}
    ${c.provider === 'api' ? '' : `<div class="kv"><span>Always keep for myself</span><b class="mono" id="lv-reserve">${c.reservePct}% of my AI week</b></div>
    <div class="range"><div class="bar"><b id="lb-reserve" style="width:${100 - c.reservePct}%"></b></div><input type="range" id="reserve" aria-label="Share of the AI week DecompQuest may use" min="0" max="95" step="5" value="${100 - c.reservePct}"></div>`}
    ${modelPicker(c)}
    <label class="lbl" for="workDir">Work folder</label><div class="row folderpick"><input id="workDir" class="field mono" value="${esc(c.workDir)}">${S.isRemote ? '' : '<button class="btn ghost sm" data-act="pickfolder">Choose…</button>'}</div>
    <span class="lbl">Length of a shift</span>
    <div class="pills">${TIMERS.map(([h, n]) => `<button class="pill big-pill ${c.shiftHours === h ? 'ok' : ''}" data-act="timer" data-h="${h}" aria-pressed="${c.shiftHours === h}">${n}</button>`).join('')}<button class="pill big-pill ${custom ? 'ok' : ''}" data-act="timercustom">${custom ? c.shiftHours + ' hours' : 'Custom…'}</button></div>
    <button class="tick" data-act="autostart" role="checkbox" aria-checked="${!!c.autoStart}"><span class="chk ${c.autoStart ? 'on' : ''}">${c.autoStart ? '✓' : ''}</span>Open DecompQuest when my computer starts (the shift stays paused)</button>
    <button class="tick" data-act="stats" role="checkbox" aria-checked="${!!c.statsOptIn}"><span class="chk ${c.statsOptIn ? 'on' : ''}">${c.statsOptIn ? '✓' : ''}</span>Share anonymous progress counts. No game files, chats or personal details.</button>
    <small>Limits are ${esc((W.hw || {}).limitMethod || 'applied while a shift runs')}.</small></div>`;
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
  if (W.forceWizard) return `<h1>${imp.running ? 'Adding your games' : failed ? 'Some games were not added' : 'Your games are ready'}</h1>
    <p class="sub">${imp.running ? 'DecompQuest copies what it needs and checks it again. You can leave this page; it carries on.' : 'Start one or more of them on the dashboard. They share your AI workers.'}</p>${importRows()}
    <div class="foot">${again || '<span></span>'}<button class="btn" data-act="endwiz">Open dashboard</button></div>`;
  const full = S.remote.fullLink || S.remote.link;
  return `<div class="done"><div>${LOGO(56)}<h1>You're on shift!</h1>
    <p class="sub">${imp.running ? 'Your game is being copied in. After that, ' : ''}${imp.running ? 'your' : 'Your'} AI starts on its first piece. You can close this window; DecompQuest carries on until you pause it or a limit is reached.</p>
    ${importRows()}
    <div class="row gap-s"><button class="btn" data-act="opendash">Open dashboard</button>${full ? `<button class="btn ghost" data-act="copy" data-v="${esc(full)}">Copy link</button>` : ''}${again}</div></div>
    ${full ? `<div class="card qr">${qrSVG(full)}<b>Scan with your phone</b><br><small>to check in from anywhere</small></div>` : ''}</div>`;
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
const wizardActions = {
  back: goBack,
  next: () => go({ files: 'ai', ai: 'limits' }[step] || 'find'),
  findgames: () => { W.library = null; return go('find'); },
  demodone: () => { step = 'first'; W.trail = []; W.forceWizard = false; render(); },
  togglefolder: el => { const f = W.folders[+el.dataset.i]; f.on = !f.on; render(); },
  typepath: () => { W.typePath = true; render(); $('#library-path').focus(); },
  addpath: () => { addFolder($('#library-path').value); delete typed['library-path']; $('#library-path').value = ''; render(); },
  librarypick: async () => { const r = await api('api/folder/pick', {}); if (r.path) addFolder(r.path); else W.typePath = true; render(); },
  libraryscan: async () => { W.library = await api('api/library/start', { paths: W.folders.filter(f => f.on).map(f => f.path) }); render(); await watchScan(); },
  librarycancel: async () => { W.library = await api('api/library/cancel', {}); render(); },
  showlist: () => { W.selected = null; W.team = {}; return go('list'); },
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
  advanced: () => { W.adv = !W.adv; render(); },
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
    return `<span class="pill pink">${paused ? 'Attempt interrupted' : cooling ? 'Resting · will revisit' : 'No match yet'}</span>`;
  }
  return {
    working: '<span class="pill warn">AI working now</span>', ready: S.handInDisabled ? '<span class="pill ok">✓ Verified · saved locally</span>' : '<span class="pill ok">✓ Ready to hand in</span>',
    sent: '<span class="pill">Sent · waiting for review</span>', accepted: '<span class="pill ok">✓ Accepted by team</span>',
    declined: '<span class="pill">Closed by team</span>',
  }[p.status] || `<span class="pill">${esc(p.status)}</span>`;
}
function pieceNote(p, gameName) {
  const own = DQ.slot('pieceNote', p); if (own) return own;
  const g = p.gainPct.toFixed(2);
  if (p.status === 'accepted') return `Added +${g}% to ${esc(gameName)} · ${ago(p.updated)}`;
  if (p.status === 'sent') return `Will add +${g}% to ${esc(gameName)} once the team says yes`;
  if (p.status === 'ready') return `Matches 100% · adds +${g}% when the team accepts it`;
  if (p.status === 'working') return `Matches ${mtext(p.match)}% · adds +${g}% when perfect`;
  return esc(p.note || '') + (p.attempts ? ` · ${p.attempts} AI sessions` : '') + ` · Started at ${mtext(p.startMatch ?? p.match)}% before our work` + (p.bestMatch ? ` · Best saved draft ${mtext(p.bestMatch)}%` : '') + (p.status === 'tricky' && !/Paused|Interrupted|usage mid-way/i.test(p.note || '') ? (p.improved ? ' · Improved: eligible to continue this shift.' : ' · Not completed. After two sessions, other pieces get a turn; this one becomes eligible again after six hours while a shift is running.') : '');
}
function ago(t) {
  const s = (Date.now() - new Date(t)) / 1000;
  if (s < 3600) return Math.max(1, Math.round(s / 60)) + ' min ago';
  if (s < 86400) return Math.round(s / 3600) + ' h ago';
  return Math.round(s / 86400) + ' days ago';
}
function taskCard(p) {
  const proj = S.projects.find(x => x.id === p.project) || { game: p.project };
  const m = p.status === 'tricky' ? Math.max(p.match, p.bestMatch || 0) : p.status === 'working' || p.status === 'declined' ? p.match : 100;
  return `<div class="card" style="padding:14px 16px"><div class="task-top"><div style="font-size:22px">${esc(p.emoji || '🧩')}</div>
    <div style="flex:1;min-width:0"><div class="t">${esc(p.title)}</div><small>${esc(proj.game)}</small></div>${statusPill(p)}</div>
    ${p.status === 'tricky' && S.canControl ? `<button class="btn ghost sm" data-act="retrypiece" data-id="${esc(p.id)}" ${p.retryRequested ? 'disabled' : ''}>${p.retryRequested ? 'Queued for an active shift' : 'Retry without waiting'}</button><small>Does not start a paused shift or bypass your usage limits.</small>` : ''}
    <div style="display:flex;gap:10px;align-items:center;margin-top:10px"><div class="bar" style="flex:1"><b style="width:${Math.max(2, Math.min(100, m))}%"></b></div>
    <span class="mono" style="font-size:13px;min-width:40px;text-align:right">${mtext(m)}%</span></div>
    <div style="font-size:12px;color:var(--mute);margin-top:6px">${pieceNote(p, proj.game)}${safeUrl(p.prUrl) ? ` · <a href="${esc(safeUrl(p.prUrl))}" target="_blank" rel="noopener">view</a>` : ''}</div>${p.modelReason ? `<small>Model requested: ${esc(p.model || 'CLI default')} · ${esc(p.modelReason)}</small>` : ''}</div>`;
}

// What is being worked on comes first: a retried piece keeps its old place in the history.
const workFirst = () => S.pieces.slice().sort((a, b) => (b.status === 'working') - (a.status === 'working'));

function liveInfo() {
  const L = S.live, sh = S.shift;
  const several = sh.active ? S.pieces.filter(p => p.status === 'working').length : 0;
  const cur = several < 2 && ['working', 'verifying'].includes(L.mode) ? S.pieces.find(p => p.id === L.pieceId) : null;
  const proj = S.projects.find(p => p.id === L.project);
  let title, sub, dot, label;
  if (!sh.active) { dot = 'off'; label = 'Off shift'; title = 'Taking a break'; sub = 'Press Start shift and your AI will pick up where it left off.'; }
  else if (L.mode === 'working' || L.mode === 'verifying') {
    dot = ''; label = 'On shift'; title = several > 1 ? `Working on ${several} pieces` : cur ? cur.title : (proj ? 'Working on ' + proj.game : 'Working');
    sub = L.mode === 'verifying' ? 'Double-checking the work with a clean rebuild of the game.' : 'Your AI is writing code and checking it against your copy of the game, piece by piece.';
  } else if (L.mode === 'setup') { dot = ''; label = 'On shift'; title = L.reason; sub = 'Preparing this project. Time remaining is not available yet.'; }
  else { dot = 'wait'; label = 'On shift · waiting'; title = L.reason || 'Waiting'; sub = 'It will carry on by itself as soon as it can.'; }
  if (sh.active && L.buildStage) {
    const elapsed = Math.max(0, Math.floor((Date.now() - new Date(L.buildStarted)) / 1000));
    const remaining = Math.ceil((L.buildEstimate || 0) - elapsed);
    sub = `${L.buildStage === 'python' || L.buildStage === 'python.exe' ? 'Configuring build' : 'Building and checking'} · ${elapsed}s elapsed. ` + (remaining > 0 ? `About ${remaining}s remaining for this stage, based on its previous successful run. Estimates can change.` : L.buildEstimate > 0 ? 'Taking longer than the previous run; still working. Updated estimate unavailable.' : 'First timed run of this stage; measuring its duration for future estimates.');
  }
  const busy = S.projects.filter(p => p.selected && p.working);
  if (sh.active && busy.length > 1) { dot = ''; label = 'On shift'; title = `Working on ${busy.length} games`; sub = busy.map(p => p.game + (p.mode === 'setup' ? ' (getting ready)' : '')).join(', ') + '.'; }
  const since = sh.start ? formatClock(sh.start) : '';
  return { title, sub, dot, label, since, cur };
}

function usageRows() {
  const c = S.config, u = S.usage;
  if (c.provider === 'api') {
    const used = c.moneyCap ? Math.min(100, u.spendWeek / c.moneyCap * 100) : 0;
    return { used, rows: [['Spent this week', `$${u.spendWeek.toFixed(2)} of $${(+c.moneyCap).toFixed(2)}`, ''], ['Model', esc(c.apiModel), '']] };
  }
  const wk = u.weeklyPct;
  const allowed = 100 - c.reservePct;
  const used = wk < 0 ? 0 : Math.max(0, Math.min(100, wk));
  return { used, rows: [
    ['Weekly allowance remaining', wk < 0 ? 'Not reported by provider yet' : `${Math.max(0, 100 - wk).toFixed(0)}% · last reported`, 'var(--acc2)'],
    ['Reserve target', `${c.reservePct}%${wk < 0 ? ' · cannot verify yet' : wk >= allowed ? ' · reached' : ''}`, 'var(--acc2)'],
    ['Usage checked', wk < 0 || !u.observedAt || u.observedAt.startsWith('0001') ? 'No recent reading' : ago(u.observedAt), ''],
    ['Weekly reset', wk < 0 || !u.resetAt || u.resetAt.startsWith('0001') ? 'Not reported' : new Date(u.resetAt).toLocaleDateString() + ' ' + formatClock(u.resetAt), ''],
    ['Usage scope', 'Provider account · not just DecompQuest', ''],
    ['Start / Pause', 'Manual', 'var(--acc2)'],
  ] };
}

function gameCard(p) {
  const my = S.stats.myPct[p.id] || 0;
  const on = S.shift.active && p.enabled, status = on && p.mode === 'setup' ? '<span class="pill ok">● Getting ready</span>' : on && p.working ? '<span class="pill ok">● Working</span>' : on ? '<span class="pill warn">● Waiting</span>' : p.enabled ? '<span class="pill">Starts with the shift</span>' : '<span class="pill">Stopped</span>';
  const doing = on && p.reason && (p.mode === 'setup' || p.mode === 'waiting') ? `<small style="display:block;margin-top:12px;line-height:1.45">${esc(p.reason)}</small>` : '';
  const now = p.nowPct || 0;
  return `<div class="card"><div style="display:flex;gap:14px;align-items:center"><div class="cover" style="background:${col(p.color)}">${esc(p.emoji)}</div>
    <div style="flex:1"><h2 style="font-size:17px">${esc(p.game)} <span class="pill">${esc(p.console)}</span></h2><small>Whole game rebuilt: <b class="mono" style="color:var(--ink)">${now.toFixed(1)}%</b></small></div>${status}</div>
    <div class="bar" style="margin-top:14px;height:10px"><u style="width:${now}%"></u><b style="left:${Math.max(0, now - Math.max(my, .4))}%;width:${Math.max(my, .4)}%;background:var(--acc)"></b></div>
    <div style="display:flex;justify-content:space-between;font-size:12px;color:var(--mute);margin-top:6px"><span>community</span><span style="color:var(--acc)">▮ your ${pct(my)}</span></div>
    ${doing}<div class="row" style="margin-top:14px">${p.enabled ? `<button class="btn ghost sm" data-act="gametoggle" data-id="${esc(p.id)}" data-on="0">⏸ Stop this game</button>` : `<button class="btn sm" data-act="gametoggle" data-id="${esc(p.id)}" data-on="1">▶ Start this game</button>`}
    <a class="btn ghost sm" href="https://github.com/${esc(p.repo)}" target="_blank" rel="noopener">↗ Project page</a></div>${DQ.slot('gameCard', p)}</div>`;
}

function dashboard() {
  const c = S.config, I = liveInfo(), U = usageRows(), st = S.stats;
  const mine = S.projects.filter(p => p.selected).sort((a, b) => b.enabled - a.enabled); // the game being worked on first
  const top = mine.slice().sort((a, b) => (st.myPct[b.id] || 0) - (st.myPct[a.id] || 0))[0];
  const myTop = top ? st.myPct[top.id] || 0 : 0;
  const pieces = workFirst().slice(0, 12);
  const ctl = S.canControl;
  const shiftBtn = !ctl ? '' : S.shift.active
    ? `<button class="btn" data-act="pause">⏸ Pause shift</button>` : `<button class="btn" data-act="start">▶ Start shift</button>`;
  const M = S.machine;
  const left = S.shift.timeLeft ? `${S.shift.timeLeft} left` : (S.shift.active ? 'until you stop it' : 'off');
  const link = S.remote.link ? esc(S.remote.link.replace(/^https?:\/\//, '')) : 'local only';
  const d = `<div class="dash d">
  <div class="top">${LOGO(26)}<b class="brand">DecompQuest</b><button class="pill mono" style="margin-left:6px" data-act="share">${link}</button><span style="flex:1"></span>
    ${S.canConfigure ? `<button class="who" data-act="settings">Hi, ${esc(c.githubUser || c.nickname)} ⚙</button>` : `<span class="who">Hi, ${esc(c.githubUser || c.nickname)}</span>`}</div>
  ${DQ.slot('dashboardTop')}
  <div class="sec">
    <div class="card hero"><div style="display:flex;align-items:center;gap:10px"><span class="dot ${I.dot}"></span><b style="color:${I.dot === 'off' ? 'var(--mute)' : I.dot === 'wait' ? 'var(--acc)' : 'var(--acc2)'}">${I.label}</b>${S.shift.active && I.since ? `<small>· since ${I.since}</small>` : ''}</div>
      <h1 style="font-size:34px;margin:12px 0 4px">${esc(I.title)}</h1><p class="sub" style="margin-bottom:18px">${esc(I.sub)}</p>
      <div class="row">${shiftBtn}${S.canConfigure && S.shift.active && /^Wait mode/.test(S.live.reason || '') ? '<button class="btn ghost" data-act="nowait">Turn off wait mode</button>' : ''}${ctl ? `<button class="btn ghost" data-act="schedule">${S.shift.timeLeft ? '⏱ ' + esc(left) : 'Schedule'}</button>` : ''}</div></div>
    <div class="card" style="padding:22px"><h2 style="margin-bottom:14px">Your AI this week</h2>
      <div class="kv"><span>${c.provider === 'api' ? 'Money cap used' : 'Account weekly usage · last reported'}</span><b class="mono">${c.provider !== 'api' && S.usage.weeklyPct < 0 ? 'Unknown' : U.used.toFixed(0) + '%'}</b></div><div class="bar" style="height:12px;margin-bottom:16px"><b style="width:${U.used}%"></b></div>
      ${U.rows.map(([k, v, col], i) => `<div class="kv" style="margin-top:${i ? 10 : 0}px;margin-bottom:0"><span>${k}</span><b class="mono" style="${col ? 'color:' + col : ''}">${v}</b></div>`).join('')}
      <div class="kv" style="margin-top:10px;margin-bottom:0"><span>Computer · CPU / RAM</span><b class="mono">${M.cpuPct.toFixed(0)}% of ${M.cpuLimit}% · ${(M.ramBytes / 2 ** 30).toFixed(1)} of ${(M.ramLimit / 2 ** 30).toFixed(1)} GB</b></div></div>
  </div>
  <div class="stats4">
    <div class="card"><small>Pieces finished</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px">${st.finished}</div><small>${st.thisWeek} this week</small></div>
    <div class="card"><small>Accepted by game teams</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px;color:var(--acc2)">${st.accepted}</div><small>${st.waiting} waiting for review</small></div>
    <div class="card"><small>You moved ${esc(top ? top.game : 'your games')}</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px;color:var(--acc)">${pct(myTop)}</div><small>of the whole game</small></div>
    ${DQ.slot('communityStat')}
  </div>
  ${DQ.slot('dashboard')}
  <div class="cols">
    <div><h2 style="margin-bottom:14px">My games</h2><div class="list">${mine.map(gameCard).join('')}
      ${S.canConfigure ? `<button class="card" style="border-style:dashed;text-align:center;color:var(--mute);font-size:16px" data-act="addgame">＋ Add another game</button>` : ''}</div></div>
    <div><h2 style="margin-bottom:14px">What my AI worked on</h2><div class="list">${pieces.map(taskCard).join('') || `<div class="card"><small>Nothing yet. Your AI's work shows up here, piece by piece.</small></div>`}</div></div>
  </div></div>`;
  return d + phone(I, U, myTop, top, pieces, shiftBtn);
}

function machineCard() {
  const M = S.machine, gb = b => (b / 2 ** 30).toFixed(1);
  const cpu = M.cpuLimit ? Math.min(100, M.cpuPct / M.cpuLimit * 100) : 0, ram = M.ramLimit ? Math.min(100, M.ramBytes / M.ramLimit * 100) : 0;
  return `<div class="card"><div style="display:flex;justify-content:space-between;font-size:13px;margin-bottom:8px"><span>Computer · CPU</span><b class="mono">${M.cpuPct.toFixed(0)}% of ${M.cpuLimit}%</b></div><div class="bar"><b style="width:${cpu}%"></b></div>
    <div style="display:flex;justify-content:space-between;font-size:13px;margin:10px 0 8px"><span>Memory</span><b class="mono">${gb(M.ramBytes)} of ${gb(M.ramLimit)} GB</b></div><div class="bar"><b style="width:${ram}%"></b></div></div>`;
}

function phone(I, U, myTop, top, pieces, shiftBtn) {
  const st = S.stats, c = S.config, cm = S.community || {};
  const cur = I.cur;
  const head = `<div class="head">${LOGO(26)}<b>DecompQuest</b><span style="flex:1"></span><span class="pill ${I.dot === 'off' ? '' : I.dot === 'wait' ? 'warn' : 'ok'}">● ${I.dot === 'off' ? 'Off shift' : I.dot === 'wait' ? 'Waiting' : 'On shift'}</span>${S.canConfigure ? '<button class="pill gear" data-act="settings" aria-label="Settings">⚙</button>' : ''}</div>`;
  let body;
  if (tab === 'shift') body = `${DQ.slot('phoneShift')}
    <div class="card" style="padding:18px;background:linear-gradient(135deg,#232650,#171a30)"><small>Right now</small><div style="font-size:20px;font-weight:700;margin:4px 0 ${cur ? 12 : 8}px;line-height:1.25">${esc(I.title)}</div>
      ${cur ? `<div class="bar" style="height:10px"><b style="width:${Math.max(2, cur.match)}%"></b></div><div style="display:flex;justify-content:space-between;font-size:12px;color:var(--mute);margin:6px 0 14px"><span>${mtext(cur.match)}% matching</span><span>+${cur.gainPct.toFixed(2)}% when done</span></div>`
      : `<p style="color:var(--mute);font-size:13px;margin-bottom:14px">${esc(I.sub)}</p>`}
      ${shiftBtn.replace('class="btn"', 'class="btn" style="width:100%;justify-content:center"')}</div>
    <div style="display:grid;grid-template-columns:1fr 1fr;gap:10px"><div class="card"><small>Finished</small><div class="mono" style="font-size:26px;font-weight:700">${st.finished}</div></div>
      <div class="card"><small>${esc(top ? top.game : 'Your games')}</small><div class="mono" style="font-size:26px;font-weight:700;color:var(--acc)">${pct(myTop)}</div></div></div>
    <div class="card"><div style="display:flex;justify-content:space-between;font-size:13px;margin-bottom:8px"><span>${c.provider === 'api' ? 'Money cap used' : 'Account weekly usage · last reported'}</span><b class="mono">${c.provider !== 'api' && S.usage.weeklyPct < 0 ? 'Unknown' : U.used.toFixed(0) + '%'}</b></div><div class="bar"><b style="width:${U.used}%"></b></div>
      ${U.rows.map(([label, value]) => `<div class="kv"><span>${esc(label)}</span><b>${value}</b></div>`).join('')}
      ${S.shift.timeLeft ? `<div style="display:flex;justify-content:space-between;font-size:13px;margin-top:10px"><span>Shift time left</span><b class="mono">${esc(S.shift.timeLeft)}</b></div>` : ''}</div>
    ${I.dot === 'wait' ? machineCard() : `<h2 style="font-size:16px;margin-top:4px">What my AI worked on</h2>${pieces.slice(0, 4).map(taskCard).join('') || '<div class="card"><small>Nothing yet.</small></div>'}`}`;
  else if (tab === 'games') body = `${DQ.slot('dashboard')}<h2 style="font-size:16px">My games</h2>${S.projects.filter(p => p.selected).map(gameCard).join('')}${S.canConfigure ? '<button class="card addgame" data-act="addgame">＋ Add another game</button>' : ''}`;
  else if (tab === 'work') body = `<h2 style="font-size:16px">Everything my AI worked on</h2>${workFirst().map(taskCard).join('') || '<div class="card"><small>Nothing yet.</small></div>'}
    ${S.live.log && S.live.log.length ? `<div class="card"><small>Live activity</small><div class="loglines">${esc(S.live.log.slice(-15).join('\n'))}</div></div>` : ''}`;
  else body = `${DQ.slot('communityPanel')}
    <h2 style="font-size:16px;margin-top:4px">Games we are moving</h2>${S.projects.filter(p => p.supported).sort((a, b) => (b.selected ? 1 : 0) - (a.selected ? 1 : 0)).slice(0, 6).map(p => {
      const now = num(p.nowPct ?? p.progressPct), g = cm.byGame && Number.isFinite(+cm.byGame[p.id]) ? pct(+cm.byGame[p.id], 1) : now.toFixed(1) + '%';
      return `<div class="card"><div style="display:flex;gap:12px;align-items:center"><div class="cover" style="background:${col(p.color)};width:44px;height:44px;font-size:20px">${esc(p.emoji)}</div><div style="flex:1;min-width:0"><b style="font-size:15px;display:block">${esc(p.game)}</b><div class="bar" style="margin-top:8px"><u style="width:${Math.min(100, now)}%"></u></div></div><b class="mono" style="font-size:13px">${g}</b></div></div>`;
    }).join('')}`;
  const tabs = [['shift', '⌂', 'Shift'], ['games', '🎮', 'Games'], ['work', '☰', 'Work'], ['community', '🌍', 'Community']];
  return `<div class="m">${head}<div class="body">${body}</div><nav class="tabbar">${tabs.map(([k, i, n]) => `<button class="${tab === k ? 'on' : ''}" data-act="tab" data-t="${k}">${i}<br>${n}</button>`).join('')}</nav></div>`;
}

/* ---------- modals ---------- */
const REMOTE_MODES = [['relay', 'DecompQuest link (recommended)'], ['tunnel', 'Cloudflare quick tunnel'], ['off', 'Off (this network only)']];
// The sum behind wait mode, with the user's own numbers.
function paceWords() {
  const c = S.config, u = S.usage, top = 100 - c.reservePct, P = S.pace || {}, ok = c.paceWeek && P.reset && !P.reset.startsWith('0001');
  const reset = new Date(u.resetAt), from = ok ? P.used : u.weeklyPct, since = ok ? new Date(P.since) : new Date();
  if (u.weeklyPct < 0 || !(reset > new Date())) return 'Wait mode counts from what is used when you switch it on. The numbers appear after the first usage reading.';
  if (from >= top) return `Your limit is ${top}% and ${from}% is already used, so there is nothing left to spread this week.`;
  const days = (reset - since) / 864e5, each = (top - from) / days;
  return `Wait mode started at ${from}% used. Up to your limit of ${top}% that leaves ${top - from}% for ${days.toFixed(1)} days: about ${each.toFixed(1)}% a day, then it waits for the next day's share.`.replace('Wait mode started at', ok ? 'Wait mode started at' : 'Wait mode would start at');
}
function settingsModal() {
  const c = S.config, rm = typed.s_remoteMode || c.remoteMode;
  const update = W.update || {message: 'Open Settings to check update availability.'};
  const quota = W.quota?.provider === c.provider ? W.quota : null;
  const remoteModes = c.relayUrl ? REMOTE_MODES : REMOTE_MODES.filter(([v]) => v !== 'relay');
  const ps = window.SpareCyclesPWA?.status() || { notifications: 'Unavailable', enabled: false, canInstall: false };
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" style="padding:26px">
    <h1 style="font-size:24px">Settings</h1>
    ${modelPicker(c, true)}
    <div style="margin-top:14px"><label class="lbl" for="settings-work-folder">Work folder</label>
      <textarea id="settings-work-folder" class="field mono" rows="3" readonly spellcheck="false" aria-describedby="settings-work-folder-help" style="resize:vertical;overflow-wrap:anywhere">${esc(c.workDir || '')}</textarea>
      <small id="settings-work-folder-help" style="display:block;margin-top:6px">This is the folder chosen during setup on the computer running DecompQuest. You can select and copy the path; viewing it does not move or change your files. In Docker, this path is inside the container.</small></div>
    <div class="grid2" style="margin-top:10px">
      <div><label class="lbl">Processor limit (%)</label><input id="s_cpuPct" class="field mono" type="number" min="10" max="100" value="${c.cpuPct}"></div>
      <div><label class="lbl">Memory limit (%)</label><input id="s_ramPct" class="field mono" type="number" min="10" max="75" value="${c.ramPct}"></div>
      <div><label class="lbl">Disk limit (GB)</label><input id="s_diskGB" class="field mono" type="number" min="5" value="${c.diskGB}"></div>
      <div><label class="lbl">When it runs</label><p>Only when you press Start. You can keep using your computer.</p></div>
      <div><label class="lbl" for="s_timeFormat">Time format</label><select id="s_timeFormat" class="field"><option value="24h" ${c.timeFormat !== '12h' ? 'selected' : ''}>24-hour (23:10)</option><option value="12h" ${c.timeFormat === '12h' ? 'selected' : ''}>AM/PM (11:10 PM)</option></select></div>
      ${c.provider === 'api' ? `<div><label class="lbl">Weekly money cap (USD)</label><input id="s_moneyCap" class="field mono" type="number" min="1" value="${c.moneyCap}"></div>`
      : `<div><label class="lbl">Keep for myself (% of week)</label><input id="s_reservePct" class="field mono" type="number" min="0" max="95" value="${c.reservePct}"></div>
        <div style="grid-column:1/-1"><label class="lbl" for="s_paceWeek">How it uses its share</label><select id="s_paceWeek" class="field"><option value="0" ${c.paceWeek ? '' : 'selected'}>Keep going until the limit</option><option value="1" ${c.paceWeek ? 'selected' : ''}>Wait mode: spread it over the week</option></select><small style="display:block;margin-top:6px;line-height:1.45">${esc(paceWords())}</small></div>`}
      <div><label class="lbl" for="s_workers">AI workers at once</label><input id="s_workers" class="field mono" type="number" min="1" max="32" value="${Math.max(1, c.workers || 1)}" ${c.provider === 'api' ? 'disabled' : ''}><small style="display:block;margin-top:6px;line-height:1.45">Shared by all games you start.</small></div>
      <div><label class="lbl" for="s_remoteMode">Online link</label><div class="selwrap"><div class="field">${esc(remoteModes.find(([v]) => v === rm)?.[1] || remoteModes[0][1])} ▾</div><select id="s_remoteMode">
        ${remoteModes.map(([v, n]) => `<option value="${v}" ${rm === v ? 'selected' : ''}>${n}</option>`).join('')}</select></div></div>
    </div>
    <div class="card" style="margin-top:14px;padding:14px 16px"><div class="kv" style="margin:0"><span><b>App &amp; notifications</b><br><small>Install this page and get local updates while DecompQuest is running.</small></span><span class="row">
      <button class="btn ghost sm" data-act="installpwa">${ps.canInstall ? 'Install app' : 'How to install'}</button>
      <button class="btn ghost sm" data-act="${ps.enabled ? 'disablenotify' : 'enablenotify'}">${ps.enabled ? 'Turn off' : 'Enable notifications'}</button></span></div>
      <small id="pwaStatus" style="display:block;margin-top:8px">Notifications: ${esc(ps.notifications)}</small></div>
    <div class="card" style="margin-top:14px;padding:14px"><b>Software updates</b><p role="status">${esc(update.message)}${update.available ? ' · ' + esc(update.version) : ''}</p>${update.recovery ? `<p role="alert">${esc(update.recovery)}</p>` : ''}<div class="row"><button class="btn ghost sm" data-act="checkupdate" ${update.checking || update.installing ? 'disabled' : ''}>${update.checking ? 'Checking…' : 'Check for updates'}</button>${update.available && !update.docker && !S.isRemote ? `<button class="btn sm" data-act="installupdate" ${S.shift.active || update.installing ? 'disabled' : ''}>${update.installing ? 'Installing…' : 'Install and restart'}</button>` : ''}</div><small>Install only while paused. Signed downloads are checked before replacement. Docker updates use your Docker manager.</small></div>
    <div class="card" style="margin-top:14px;padding:14px"><b>Account usage</b><p><small>${c.provider === 'codex' ? 'Ask your installed Codex app for the account limits it reports. No AI task is started, and no login is changed.' : 'Claude usage is shown when its CLI reports it. API spending is tracked by this app. A missing reading means unknown, not unlimited.'}</small></p>${c.provider === 'codex' ? `<button class="btn ghost sm" data-act="refreshquota" ${W.quotaBusy ? 'disabled' : ''}>${W.quotaBusy ? 'Checking usage…' : 'Refresh account usage'}</button>` : ''}${quota ? `<small style="display:block;margin-top:8px">Checked ${esc(ago(quota.observedAt))} · Codex account limits across Codex apps</small>${quota.windows.map(w => `<p><b>${esc(w.bucket)} · ${w.windowDurationMins === 10080 ? 'weekly' : esc(w.windowDurationMins) + '-minute'} allowance</b><br>${Math.max(0,100-w.usedPercent).toFixed(0)}% remaining${w.resetsAt ? ' · resets ' + esc(new Date(w.resetsAt*1000).toLocaleDateString()) + ' ' + esc(formatClock(new Date(w.resetsAt*1000))) : ''}</p>`).join('')}` : ''}</div>
    ${DQ.slot('settings')}
    <small style="display:block;margin-top:10px">Link status: ${esc(S.remote.status)} · Limits ${esc(S.machine.method)} · v${esc(S.version)}</small>
    <div class="foot"><button class="btn ghost" data-act="quit">Quit DecompQuest</button><div class="row"><button class="btn ghost" data-act="closemodal">Cancel</button><button class="btn" data-act="savesettings">Save</button></div></div>
  </div></div>`;
}

function scheduleModal() {
  const c = S.config;
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" style="padding:26px">
    <h1 style="font-size:24px">Shift timer</h1><p class="sub">${S.shift.timeLeft ? esc(S.shift.timeLeft) + ' left on this shift.' : 'No timer: runs until you stop it.'}</p>
    <div class="pills">${TIMERS.map(([h, n]) => `<button class="pill ${c.shiftHours === h ? 'ok' : ''}" style="font-size:14px;padding:7px 14px" data-act="settimer" data-h="${h}">${n}</button>`).join('')}</div>
    <div class="row" style="margin-top:14px;align-items:center"><input id="customh" class="field" type="number" min="0.5" step="0.5" placeholder="Custom hours" style="max-width:180px"><button class="btn ghost sm" data-act="settimercustom">Set</button></div>
    <label style="display:flex;gap:10px;align-items:center;margin-top:16px;font-size:14px;cursor:pointer" data-act="autostart"><span class="chk ${c.autoStart ? 'on' : ''}">${c.autoStart ? '✓' : ''}</span>Open DecompQuest when my computer starts (shift stays paused)</label>
    <div class="foot"><span></span><button class="btn" data-act="closemodal">Done</button></div></div></div>`;
}

function shareModal() {
  const full = S.remote.fullLink || S.remote.link;
  return `<div class="modal-bg" data-act="closemodal"><div class="card modal" style="padding:26px;display:flex;gap:24px;flex-wrap:wrap;align-items:center">
    <div style="flex:1;min-width:240px"><h1 style="font-size:24px">Open on your phone</h1><p class="sub">${full ? 'Scan the code, or copy the link. Anyone with this link can pause and start your shift, so keep it to yourself.' : 'The online link is off or still connecting (' + esc(S.remote.status) + ').'}</p>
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
  const r = $('#reserve'); if (r) r.oninput = e => { const games = +e.target.value; S.config.reservePct = 100 - games; softRender(); }, r.onchange = e => setCfg({ reservePct: 100 - +e.target.value });
  ['cpuPct', 'ramPct', 'diskGB'].forEach(id => {
    const el = $('#' + id); if (!el) return;
    el.oninput = e => { S.config[id] = +e.target.value; softRender(); };
    el.onchange = e => setCfg({ [id]: +e.target.value });
  });
  const rmode = $('#s_remoteMode'); if (rmode) rmode.onchange = () => { typed.s_remoteMode = rmode.value; rmode.previousElementSibling.textContent = rmode.selectedOptions[0].text + ' ▾'; };
  const wd = $('#workDir'); if (wd) wd.onchange = e => (delete typed.workDir, setCfg({ workDir: e.target.value.trim() }));
  const nn = $('#nickname'); if (nn) nn.onchange = e => setCfg({ nickname: e.target.value.trim().slice(0, 32) || S.config.nickname });
  const se = $('#search'); if (se) se.oninput = e => { W.search = e.target.value; render(); };
  for (const id of ['apiVendor', 'apiModel', 'apiKey', 'moneyCap', 'apiBase']) {
    const el = $('#' + id); if (!el) continue;
    el.onchange = e => { delete typed[id]; const v = id === 'moneyCap' ? +e.target.value : e.target.value.trim(); if (id === 'apiKey' && !v) return; setCfg({ [id]: v }); };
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
      case 'pickprov': if (S.config.provider !== el.dataset.p) await setCfg({ provider: el.dataset.p }); if (el.dataset.p === 'api') api('api/provider/install', { provider: 'opencode' }); break;
      case 'install': e.stopPropagation(); await setCfg({ provider: el.dataset.p }); await api('api/provider/install', { provider: el.dataset.p }); pollProvider(true); break;
      case 'login': e.stopPropagation(); await setCfg({ provider: el.dataset.p }); await api('api/provider/login', { provider: el.dataset.p }); pollProvider(false); break;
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
      case 'pause': await api('api/shift', { action: 'stop' }); await refresh(); break;
      case 'start': if (!S.config.consentAt && S.canConfigure) { W.consent = false; modal = consentModal; render(); break; } await api('api/shift', { action: 'start' }); await refresh(); break;
      case 'retrypiece': await api('api/piece/retry',{id:el.dataset.id}); await refresh(); break;
      case 'gametoggle': await api('api/project/toggle', { id: el.dataset.id, enabled: el.dataset.on === '1' }); await refresh(); break;
      case 'tab': tab = el.dataset.t; render(); break;
      case 'settings': for (const k in typed) if (k.startsWith('s_')) delete typed[k]; modal = settingsModal; render(); break;
      case 'checkupdate': await api('api/update/check', {}); await refresh(); break;
      case 'refreshquota': W.quotaBusy = true; render(); try { W.quota = await api('api/usage/refresh', {}); await refresh(); } finally { W.quotaBusy = false; render(); } break;
      case 'installupdate': if (confirm('Pause is required. Install the signed update and restart DecompQuest now? Your saved settings and work will stay.')) { const r = await api('api/update/install', {}); W.update = {installing:true,message:r.message}; render(); } break;
      case 'schedule': modal = scheduleModal; render(); break;
      case 'share': modal = shareModal; render(); break;
      case 'installpwa': { const r = await window.SpareCyclesPWA.install(); alert(r.message); render(); break; }
      case 'enablenotify': { const r = await window.SpareCyclesPWA.enableNotifications(); alert(r.message); render(); break; }
      case 'disablenotify': { const r = window.SpareCyclesPWA.disableNotifications(); alert(r.message); render(); break; }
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
      case 'endwiz': W.forceWizard = false; step = 'first'; W.trail = []; await refresh(); break;
      case 'quit': await api('api/quit', {}); document.body.innerHTML = '<div class="wiz"><h1>DecompQuest is closed</h1><p class="sub">Start it again any time from the app icon.</p></div>'; clearInterval(timer); break;
      default: { const act = DQ.actions[a] || wizardActions[a]; if (act) await act(el, e); }
    }
  } catch (err) { W.err = err.message || 'An unexpected problem stopped this action. Nothing was changed. Reload the page and try again.'; render(); }
});

function pollProvider(install) {
  let n = 0;
  const t = setInterval(async () => {
    W.provider = await api('api/provider').catch(() => W.provider);
    const p = S.config.provider, st = (W.provider || {})[p] || {}, ins = ((W.provider || {}).install || {})[p] || {};
    if (install && ins.done && !st.loggedIn && !(W.provider.login || {}).running && !W._loginStarted) {
      W._loginStarted = true; api('api/provider/login', { provider: p }).catch(() => { });
    }
    render();
    if (st.loggedIn || ins.error || ++n > 400) { clearInterval(t); W._loginStarted = false; if (st.loggedIn && step === 'ai') go('limits'); }
  }, 1500);
}
function pollGitHub() {
  let n = 0;
  const t = setInterval(async () => { W.github = await api('api/github').catch(() => W.github); render(); if ((W.github || {}).user || ++n > 200) clearInterval(t); }, 3000);
}

const timer = setInterval(() => { if (!document.hidden && !(document.activeElement && document.activeElement.type === 'range')) refresh(); }, 3000);
// a file dropped outside a drop zone must not navigate away from the dashboard
window.addEventListener('dragover', e => e.preventDefault()); window.addEventListener('drop', e => e.preventDefault());
refresh().then(loadStepData);
