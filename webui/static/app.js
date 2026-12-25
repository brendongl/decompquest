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
let step = 1;            // wizard step
let tab = 'shift';       // phone tab
let W = { provider: null, hw: null, projects: null, filter: 'All', search: '', selected: null, games: {}, err: '' };
let modal = null;
const STEPS = 6;

async function refresh() {
  try { S = await api('api/state'); offline = false; } catch (e) { offline = true; render(); return; }
  window.SpareCyclesPWA?.observe(S);
  if (modal === settingsModal) { try { W.update = await api('api/update'); } catch (e) { W.update = {message: e.message}; } }
  if (step === 5 && S.canConfigure) { try { W.library = await api('api/library/status', {}); } catch (e) { W.err = e.message; } }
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
  const problem = W.err ? `<div class="app-error" role="alert"><div><b>DecompQuest could not finish that action</b><p>${esc(W.err)}</p></div><button class="btn ghost sm" data-act="dismiss-error">Dismiss</button></div>` : '';
  return problem + page;
}
function render() {
  const app = $('#app');
  const a = document.activeElement, focus = a && a.id, caret = a && a.selectionStart;
  app.innerHTML = html();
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

/* =================== WIZARD =================== */
const stepsBar = n => `<div class="steps">${Array.from({ length: STEPS }, (_, i) => `<i class="${i < n ? 'on' : ''}"></i>`).join('')}</div>`;
const foot = (next, label = 'Next →', back = true, disabled = false) =>
  `<div class="foot">${back ? `<button class="btn ghost" data-act="back">Back</button>` : '<span></span>'}<button class="btn" data-act="${next}" ${disabled ? 'disabled' : ''}>${label}</button></div>`;

function wizard() {
  const f = [null, wWelcome, wAI, wComputer, wGames, wFiles, wHandIn, wDone][step];
  return `<div class="wiz ${step === 4 ? 'wiz-games' : ''}">${f()}</div>`;
}

function wWelcome() {
  return `${stepsBar(1)}
  <div style="margin-bottom:6px">${LOGO(56)}</div>
  <h1>Hey gamer 👋</h1>
  <p class="sub">You pay for an AI and probably have usage left at the end of the week. DecompQuest spends that leftover on
  open-source projects that are rebuilding the code of classic games, so they can be preserved and run anywhere.</p>
  <div class="grid3">
    <div class="card"><div style="font-size:26px">🔌</div><h2 style="margin:8px 0 6px;font-size:17px">Connect your AI</h2><small>Claude, ChatGPT or an API key</small></div>
    <div class="card"><div style="font-size:26px">🎮</div><h2 style="margin:8px 0 6px;font-size:17px">Pick your games</h2><small>Teams that welcome AI help</small></div>
    <div class="card"><div style="font-size:26px">📈</div><h2 style="margin:8px 0 6px;font-size:17px">Watch it move</h2><small>See your % on PC or phone</small></div>
  </div>
  <p class="sub" style="margin:22px 0 0;font-size:14px">You choose when it runs. Press Start even while using your computer, and Pause whenever you want. Your usage reserve and computer limits still apply.</p>
  ${foot('next', "Let's go →", false)}`;
}

function provCard(id, name, plan, color, glyph) {
  const P = W.provider || {};
  const st = P[id] || {};
  const ins = (P.install || {})[id] || {};
  const lg = P.login || {};
  const sel = S.config.provider === id;
  let action;
  if (st.loggedIn) action = `<span class="pill ok">✓ Signed in${st.account && st.account.length < 40 ? ' as ' + esc(st.account) : ' as you'}</span>`;
  else if (ins.step && !ins.done && !ins.error) action = `<span class="pill warn">${esc(ins.step)}…</span>`;
  else if (lg.provider === id && lg.running) action = `<span class="pill warn">Finish signing in in your browser…</span>`;
  else if (!st.installed) action = `<button class="btn ghost sm" data-act="install" data-p="${id}">Install &amp; sign in</button>`;
  else action = `<button class="btn ghost sm" data-act="login" data-p="${id}">Sign in</button>`;
  return `<div class="card click ${sel ? 'sel' : ''}" style="flex:1" data-act="pickprov" data-p="${id}">
    <div style="display:flex;gap:12px;align-items:center;margin-bottom:12px"><div class="cover" style="background:${color}">${glyph}</div>
    <div><h2>${name}</h2><small>${plan}</small></div></div>${action}
    ${ins.error ? `<div class="err">${esc(ins.error)}</div>` : ''}</div>`;
}

function loginBox() {
  const lg = (W.provider || {}).login || {};
  if (!lg.running && !lg.error) return '';
  const wantsCode = (lg.lines || []).some(l => /code|paste/i.test(l));
  return `<div class="card" style="margin-top:14px"><h2 style="font-size:16px;margin-bottom:6px">Signing in</h2>
    <small>Your browser should have opened. ${lg.url ? `If not, <a href="${esc(lg.url)}" target="_blank" rel="noopener">open the sign-in page</a>.` : ''}</small>
    ${wantsCode ? `<div class="row" style="margin-top:12px"><input id="code" class="field" placeholder="Paste the code from the browser"><button class="btn sm" data-act="sendcode">Send</button></div>` : ''}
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

function wAI() {
  const c = S.config;
  const api = c.provider === 'api';
  const games = 100 - c.reservePct;
  const ready = api ? !!c.apiKey && !!c.apiModel : !!((W.provider || {})[c.provider] || {}).loggedIn;
  return `${stepsBar(2)}
  <h1>Connect your AI</h1><p class="sub">We use the AI subscription you already pay for. Pick one — your browser opens, you sign in, done.<br>We never see your password.</p>
  <div class="row">${provCard('claude', 'Claude', 'Pro or Max plan', '#d97757', '✳')}${provCard('codex', 'ChatGPT', 'Plus or Pro plan', '#10a37f', '◎')}</div>
  ${loginBox()}
  ${modelPicker(c)}
  <div class="card click ${api ? 'sel' : ''}" style="margin-top:14px;padding:14px 18px" data-act="pickprov" data-p="api">
    <div style="display:flex;align-items:center;gap:12px"><div style="font-size:20px">🔑</div><div style="flex:1;font-size:13.3333px"><b style="font-size:16px">Use an API key instead</b> <small style="font-size:13.3333px">· OpenRouter, Anthropic, OpenAI, Google, DeepSeek or any OpenAI-compatible service</small></div>${api ? '<span class="pill ok">Selected</span>' : ''}</div>
    ${api ? apiForm(c) : ''}
  </div>
  <div class="card" style="margin-top:18px"><h2 style="margin-bottom:6px">Only use what's left over</h2><p style="color:var(--mute);font-size:14px;margin-bottom:14px">Start and pause manually, even while using your computer. DecompQuest still stops at your usage limits.</p>
    <div class="kv"><span>When it runs</span><b>When you press Start</b></div>
    ${api ? `<div class="kv"><span>Weekly spending cap</span><b class="mono" style="color:var(--acc)">$${(+c.moneyCap).toFixed(2)}</b></div>` : `
    <div class="kv"><span>Always keep for myself</span><b class="mono" id="lv-reserve" style="color:var(--acc)">${c.reservePct}% of my week</b></div>
    <div class="range"><div class="bar"><b id="lb-reserve" style="width:${games}%"></b></div><input type="range" id="reserve" min="0" max="95" step="5" value="${games}"></div>
    <div class="scale"><span>games can use</span><span>yours</span></div>`}
  </div>
  ${foot('next', 'Next →', true, !ready)}`;
}

function apiForm(c) {
  const vendors = [['openrouter', 'OpenRouter'], ['anthropic', 'Anthropic'], ['openai', 'OpenAI'], ['google', 'Google'], ['deepseek', 'DeepSeek'], ['custom', 'Other (OpenAI-compatible URL)']];
  return `<div class="grid2" style="margin-top:6px" onclick="event.stopPropagation()">
    <div><label class="lbl" for="apiVendor">Service</label><div class="selwrap"><div class="field">${esc((vendors.find(([v]) => v === c.apiVendor) || vendors[0])[1])} ▾</div><select id="apiVendor">${vendors.map(([v, n]) => `<option value="${v}" ${c.apiVendor === v ? 'selected' : ''}>${n}</option>`).join('')}</select></div></div>
    <div><label class="lbl">Model</label><input id="apiModel" class="field mono" value="${esc(c.apiModel)}" placeholder="e.g. anthropic/claude-sonnet-4.5"></div>
    <div><label class="lbl">API key</label><input id="apiKey" class="field mono ${c.apiKey ? 'has' : ''}" type="password" placeholder="${c.apiKey ? esc(c.apiKey) : 'paste your key'}"></div>
    <div><label class="lbl">Weekly money cap (USD)</label><input id="moneyCap" class="field mono" type="number" min="1" step="1" value="${c.moneyCap}"></div>
    ${c.apiVendor === 'custom' ? `<div style="grid-column:1/-1"><label class="lbl">Base URL</label><input id="apiBase" class="field" value="${esc(c.apiBase)}" placeholder="https://…/v1"></div>` : ''}
  </div><small style="display:block;margin-top:10px">Your key stays on this computer. DecompQuest stops when the cap is reached.</small>`;
}

const TIMERS = [[1, '1 hour'], [3, '3 hours'], [5, '5 hours'], [0, 'Until I stop it']];
function wComputer() {
  const c = S.config, H = (W.hw || {}).hw || { cores: '…', ramGB: 0, drives: [] };
  const cores = Math.max(1, Math.round((H.cores || 1) * c.cpuPct / 100));
  const ram = (H.ramGB * c.ramPct / 100).toFixed(1);
  const drive = (H.drives || []).find(d => c.workDir.toLowerCase().startsWith(d.path.toLowerCase())) || (H.drives || [])[0];
  const maxDisk = drive ? Math.max(10, Math.min(500, drive.freeGB - 5)) : 200;
  const custom = !TIMERS.some(([h]) => h === c.shiftHours);
  return `${stepsBar(3)}
  <h1>Your computer, your limits</h1><p class="sub">The games are rebuilt on your computer. Choose how much of it DecompQuest may use. It never goes over.</p>
  <div class="grid3">
    <div class="card"><small>Processor</small><div class="stat mono">${H.cores} cores</div></div>
    <div class="card"><small>Memory</small><div class="stat mono">${H.ramGB ? H.ramGB.toFixed(0) : '…'} GB</div></div>
    <div class="card"><small>Free space here</small><div class="stat mono">${drive ? drive.freeGB + ' GB' : '…'}</div></div>
  </div>
  <div class="card" style="margin-top:14px"><h2 style="margin-bottom:10px">Work folder</h2>
    <div class="row" style="align-items:center"><input id="workDir" class="field mono" value="${esc(c.workDir)}"><button class="btn ghost sm" data-act="pickfolder">Choose…</button></div>
    <small style="display:block;margin-top:8px">Projects and build tools go here. Needs about ${c.diskGB} GB.</small></div>
  <div class="card" style="margin-top:14px">
    ${slider('cpuPct', 'Processor', c.cpuPct, 10, 100, 5, `${c.cpuPct}% · ${cores} of ${H.cores} cores`)}
    ${slider('ramPct', 'Memory', c.ramPct, 10, 75, 5, `${c.ramPct}% · ${ram} GB`)}
    ${slider('diskGB', 'Disk space', Math.min(c.diskGB, maxDisk), 10, maxDisk, 5, `${c.diskGB} GB`, true)}
    <small>${esc((W.hw || {}).limitMethod || '')}</small>
  </div>
  <div class="card" style="margin-top:14px"><h2 style="margin-bottom:12px">How long should each shift run?</h2>
    <div class="pills">${TIMERS.map(([h, n]) => `<button class="pill ${c.shiftHours === h ? 'ok' : ''}" style="font-size:14px;padding:7px 14px" data-act="timer" data-h="${h}">${n}</button>`).join('')}
    <button class="pill ${custom ? 'ok' : ''}" style="font-size:14px;padding:7px 14px" data-act="timercustom">${custom ? c.shiftHours + ' hours' : 'Custom…'}</button></div>
    <small style="display:block;margin-top:10px">"Until I stop it" keeps going until you pause, turn off the PC, or run out of AI usage.</small>
    <label style="display:flex;gap:10px;align-items:center;margin-top:14px;font-size:14px;cursor:pointer" data-act="autostart"><span class="chk ${c.autoStart ? 'on' : ''}">${c.autoStart ? '✓' : ''}</span>Open DecompQuest when my computer starts (shift stays paused)</label>
  </div>
  ${foot('next')}`;
}

function slider(id, label, val, min, max, stepv, text, last) {
  const pct = (val - min) / (max - min) * 100;
  return `<div style="margin-bottom:18px"><div class="kv"><span>${label}</span><b class="mono" id="lv-${id}" style="color:var(--acc)">${text}</b></div>
  <div class="range"><div class="bar"><b id="lb-${id}" style="width:${pct}%"></b></div><input type="range" id="${id}" min="${min}" max="${max}" step="${stepv}" value="${val}"></div></div>`;
}

function consoleOf(p) { return p.console || '?'; }
function projRow(p) {
  const on = W.selected.has(p.id);
  const done = p.finished || p.progressPct >= 99.995;
  const available = p.supported && !done;
  const experimental = ['ps2-stretch-panic', 'n64-gex'].includes(p.template);
  const badge = done ? `<span class="pill">Finished 🎉</span>`
    : p.aiPolicy === 'welcomes' ? `<span class="pill ok">✓ Welcomes AI</span>` : p.aiPolicy === 'assisted' ? `<span class="pill warn">AI-assisted</span>` : `<span class="pill">AI permission unconfirmed</span>`;
  const soon = !p.supported && !done ? `<span class="pill">Not supported yet</span>` : experimental && !done ? `<span class="pill warn">Experimental adapter</span>` : '';
  const note = (!p.supported || experimental) && !done && p.supportNote ? `<small style="display:block;margin-top:7px">${esc(p.supportNote)}</small>` : '';
  const pct = p.nowPct ?? p.progressPct ?? 0;
  return `<div class="card proj ${on ? 'sel' : ''} ${available ? 'click' : ''}" style="display:flex;gap:14px;align-items:center;padding:14px;${available ? '' : 'opacity:.55'}" ${available ? `data-act="toggleproj" data-id="${esc(p.id)}"` : ''}>
    <div class="chk ${on ? 'on' : ''}">${on ? '✓' : ''}</div><div class="cover" style="background:${col(p.color)}">${esc(p.emoji || '🎮')}</div>
    <div style="flex:1;min-width:0"><div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap"><h2 style="font-size:16px">${esc(p.game)}</h2><span class="pill">${esc(consoleOf(p))}</span>${badge}${soon}
    <a class="pill gh" href="https://github.com/${esc(p.repo)}" target="_blank" rel="noopener" onclick="event.stopPropagation()">GitHub ↗</a></div>
    <div class="bar" style="margin-top:9px"><u style="width:${Math.min(100, pct)}%"></u></div><small>${esc(activityLabel(p))}</small>${note}</div><b class="mono" style="width:52px;text-align:right">${pct >= 99.95 ? 100 : pct.toFixed(0)}%</b></div>`;
}

function activityTime(p) { const t = Date.parse(p.lastActivity); return Number.isFinite(t) ? t : 0; }
function activityLabel(p) { return activityTime(p) ? `Last code push: ${new Date(activityTime(p)).toISOString().slice(0, 10)}` : 'Last code push: not known'; }
function sortedProjects(ps) { return [...ps].sort((a, b) => activityTime(b) - activityTime(a) || a.game.localeCompare(b.game) || a.id.localeCompare(b.id)); }
function formatClock(value) { return new Date(value).toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', hourCycle: S.config.timeFormat === '12h' ? 'h12' : 'h23' }); }
function copyETA(g) {
  if (!Number.isFinite(g.etaSeconds) || Date.now() - g.progressAt > 10000) return 'Estimating time remaining…';
  return g.etaSeconds < 60 ? `About ${Math.max(1, Math.ceil(g.etaSeconds))}s remaining` : `About ${Math.ceil(g.etaSeconds / 60)} min remaining`;
}

function wGames() {
  const ps = sortedProjects(S.projects);
  if (!W.selected) W.selected = new Set(ps.filter(p => p.selected).map(p => p.id));
  const consoles = ['All', ...new Set(ps.map(consoleOf))];
  const q = W.search.toLowerCase();
  const shown = ps.filter(p => (W.filter === 'All' || consoleOf(p) === W.filter) && (!q || p.game.toLowerCase().includes(q)));
  const n = W.selected.size;
  return `${stepsBar(4)}
  <h1>Pick games to help</h1><p class="sub">These teams are rebuilding classic games' code so it can be preserved and run anywhere. Every project here either clearly welcomes AI help or already uses AI. Projects that say no to AI are never listed.</p>
  <div style="display:flex;gap:8px;margin-bottom:14px;flex-wrap:wrap;align-items:center">${consoles.map(cn => `<button class="pill ${W.filter === cn ? 'ok' : ''}" data-act="filter" data-c="${esc(cn)}">${esc(cn)}</button>`).join('')}
    <span style="flex:1"></span><input id="search" class="pill" style="border:none;outline:none;width:76px;font-size:12px" placeholder="🔎 Search" value="${esc(W.search)}"></div>
  <small style="display:block;margin-bottom:10px">Newest code pushes first · unknown dates last. This does not measure discussion or guarantee a team is accepting work.</small>
  <div style="display:grid;gap:10px">${shown.map(projRow).join('') || '<div class="card"><small>No games match.</small></div>'}</div>
  <p style="color:var(--mute);font-size:13px;margin-top:12px">Bar = how much of the game is rebuilt so far. Every unavailable game now says exactly what DecompQuest still needs.</p>
  <div class="game-nav">${foot('savegames', n ? `Continue: ${n} game${n > 1 ? 's' : ''} →` : 'Pick at least one', true, !n)}</div>`;
}

function wFiles() {
  const sel = S.projects.filter(p => p.selected);
  const allOK = sel.length && sel.every(p => p.gameOk);
  const row = p => {
    const g = W.games[p.id] || {};
    let pill;
    if (g.busy) pill = `<span class="pill warn" role="status" style="font-size:14px;padding:6px 12px">${g.phase === 'checking' ? `Checking disc… ${Math.max(0, Math.floor((Date.now() - g.checkStarted) / 1000))}s` : `Copying file… ${g.pct || 0}%`}</span>`;
    else if (p.gameOk) pill = `<span class="pill ok" style="font-size:14px;padding:6px 12px">✓ Correct version</span>`;
    else if (g.msg) pill = '';
    else pill = `<button class="btn ghost sm" data-act="choosefile" data-id="${esc(p.id)}">Choose file</button>`;
    const file = g.name || p.gameFile;
    const checking = g.busy ? (g.phase === 'checking' ? '<small class="check-explanation">File copied. Now opening the disc and checking its exact version. Time remaining is not available from the disc checker yet. Keep this page open. No result is known yet.</small>' : `<small class="check-explanation">${copyETA(g)} for file transfer; disc checking follows.</small>`) : '';
    const problem = g.msg ? `<div class="game-error" role="alert"><b>${esc(g.title || 'This file cannot be used')}</b><span>${esc(g.msg)}</span></div>` : '';
    return `<div class="card" style="padding:14px" data-drop="${esc(p.id)}"><div style="display:flex;gap:14px;align-items:center"><div class="cover" style="background:${col(p.color)}">${esc(p.emoji)}</div>
      <div style="flex:1;min-width:0"><h2 style="font-size:16px">${esc(p.game)} <span class="pill">${esc(p.console)} · ${esc(p.region || '')}${p.revision ? ' Rev ' + esc(p.revision) : ''}</span></h2>
      <small class="mono">${file ? esc(file) + (g.size ? ' · ' + g.size : '') : 'needs your copy of the ' + esc(p.region || '') + (p.revision ? ' Rev ' + esc(p.revision) : '') + ' version'}</small></div>${pill}</div>${checking}${problem}</div>`;
  };
  return `${stepsBar(5)}
  <h1>Add your copy of the games</h1><p class="sub">Projects can't share the game itself, so the AI compares its work against <b>your</b> copy. It stays on this computer and is never uploaded.</p>
  <div class="card drop" id="drop" data-act="choosefile"><div style="font-size:34px;margin-bottom:6px">⤓</div><h2>Drop game files here</h2><small>or click to browse · GameCube/Wii images · N64 .z64/.v64/.n64 · PS2 .iso/.elf or serial-named executable · ZIP, RAR, 7z, TAR, gzip</small></div>
  <input type="file" id="file" class="hidden">
  <div class="card"><h2>Or scan a game folder</h2><small>Choose a folder on the computer running DecompQuest. Docker needs the folder mounted first. Subfolders are included; shortcuts and DecompQuest's work folder are skipped. Original files stay unchanged. Supports game images and ZIP, RAR, TAR or gzip archives. 7z also works when 7-Zip is installed (included in Docker). Extract password-protected, multi-part and nested archives first.</small><input id="library-path" placeholder="Full folder path" aria-label="Game library folder"><div style="display:flex;gap:8px;flex-wrap:wrap;margin-top:8px"><button class="btn ghost" data-act="librarypick">Browse folders</button><button class="btn" data-act="libraryscan" ${W.library?.running ? 'disabled' : ''}>Scan folder</button>${W.library?.running ? '<button class="btn ghost" data-act="librarycancel">Cancel scan</button>' : ''}</div>${W.library ? `<p role="status">${esc(W.library.message || '')} · ${W.library.checked} files checked · ${W.library.matched} games matched${W.library.current ? ' · Checking ' + esc(W.library.current) : ''}</p>${W.library.problems?.length ? `<details><summary>Recent files that did not match</summary>${W.library.problems.map(p => `<p><b>${esc(p.file)} · ${esc(p.game)}</b><br><small>${esc(p.message)}</small></p>`).join('')}</details>` : ''}` : ''}</div>
  <div style="display:grid;gap:10px">${sel.map(row).join('')}</div>
  ${W.forceWizard ? foot('endwiz', 'Done →', true, !allOK) : foot('next', 'Next →', true, !allOK)}`;
}

function wHandIn() {
  const c = S.config;
  if (S.handInDisabled) return `${stepsBar(6)}
  <h1>Preview: your work stays here</h1><p class="sub">This preview can build and independently verify matching code, but it cannot send anything to a game project yet.</p>
  <div class="card" style="padding:20px"><div style="font-size:30px;margin-bottom:8px">🛡️</div><h2>Nothing is uploaded</h2>
    <p style="color:var(--mute);font-size:14px;margin-top:8px;line-height:1.5">Verified pieces are saved in your DecompQuest work folder. A future release will add reviewed GitHub hand-in after that path has been tested end to end.</p></div>
  ${foot('finish', 'Start my preview shift 🌙', true, false)}`;
  const gh = W.github || {};
  const flow = gh.flow || {};
  let ghExtra = '<span class="pill">Needs a free GitHub account</span>';
  if (gh.user) ghExtra = `<span class="pill ok">✓ Signed in as ${esc(gh.user)}</span>`;
  else if (flow.status === 'waiting') ghExtra = `<div style="background:var(--panel2);border-radius:8px;padding:10px 12px;font-size:14px">Type this code on GitHub: <b class="mono" style="color:var(--acc)">${esc(flow.userCode)}</b></div>`;
  else if (c.handIn === 'github') ghExtra = `<button class="btn ghost sm" data-act="ghstart">Sign in with GitHub</button>`;
  return `${stepsBar(6)}
  <h1>How should we hand in your work?</h1><p class="sub">When your AI finishes a piece and it checks out perfectly, it gets sent to the game's team.</p>
  <div class="row">
    <div class="card click ${c.handIn === 'github' ? 'sel' : ''}" style="flex:1" data-act="handin" data-v="github"><div style="font-size:28px;margin-bottom:8px">🐙</div><h2>Under my GitHub name</h2>
      <p style="color:var(--mute);font-size:14px;margin:8px 0 14px;line-height:1.45">Your name shows up in the game's project history. Takes 20 seconds: we show a code, you type it on GitHub.</p>${ghExtra}
      ${W.ghErr ? `<div class="err">${esc(W.ghErr)}</div>` : ''}</div>
    <div class="card click ${c.handIn === 'bot' ? 'sel' : ''}" style="flex:1" data-act="handin" data-v="bot"><div style="margin-bottom:8px">${LOGO(32)}</div><h2>Let DecompQuest send it</h2>
      <p style="color:var(--mute);font-size:14px;margin:8px 0 14px;line-height:1.45">No account needed. Our bot submits it and credits you by nickname.</p>
      <div style="background:var(--panel2);border-radius:8px;padding:10px 12px;font-size:14px;display:flex;gap:4px;align-items:center" onclick="event.stopPropagation()">Nickname: <input id="nickname" class="mono" style="background:none;border:none;outline:none;font-weight:700;flex:1;min-width:0" value="${esc(c.nickname)}"></div></div>
  </div>
  <div class="card click" style="margin-top:16px;display:flex;gap:12px;align-items:flex-start" data-act="stats"><div class="chk ${c.statsOptIn ? 'on' : ''}">${c.statsOptIn ? '✓' : ''}</div><div style="font-size:14px;line-height:1.5"><b>Share anonymous progress stats</b><br><small>Only used to show how much our community has moved each game forward. No game files, no chats, no personal info.</small></div></div>
  ${foot('finish', 'Start my shift 🌙', true, c.handIn === 'github' && !gh.user)}`;
}

function qrSVG(text) {
  if (!text || typeof qrcode === 'undefined') return '';
  const q = qrcode(0, 'M'); q.addData(text); q.make();
  const n = q.getModuleCount(); let r = '';
  for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) if (q.isDark(y, x)) r += `<rect x="${x}" y="${y}" width="1.02" height="1.02"/>`;
  return `<svg viewBox="0 0 ${n} ${n}" fill="#111" shape-rendering="crispEdges">${r}</svg>`;
}

function wDone() {
  const games = S.projects.filter(p => p.selected).map(p => p.game);
  const link = S.remote.link || location.origin;
  const full = S.remote.fullLink || link;
  return `<div style="display:flex;gap:34px;align-items:center;flex-wrap:wrap">
    <div style="flex:1;min-width:280px"><div>${LOGO(56)}</div><h1>You're on shift!</h1>
    <p class="sub">Your AI will help ${esc(games.join(' and ') || 'your games')} during shifts you start, even while you use your computer. You can close this window; DecompQuest keeps working until you pause it or reach your limits.</p>
    <div class="card" style="padding:14px"><small>Your dashboard</small><div class="mono" style="font-size:17px;margin:6px 0 10px;color:var(--acc);word-break:break-all">${esc(link.replace(/^https?:\/\//, ''))}</div>
    <div class="row"><button class="btn sm" style="padding:9px 16px;font-size:14px" data-act="opendash">Open dashboard</button><button class="btn ghost sm" style="padding:9px 16px;font-size:14px" data-act="copy" data-v="${esc(full)}">Copy link</button></div></div></div>
    <div class="card qr">${qrSVG(full)}<b>Scan with your phone</b><br><small style="color:#666">to check in from anywhere</small></div></div>`;
}

/* =================== DASHBOARD =================== */
const mtext = m => m >= 100 ? '100' : m >= 99 ? (Math.floor(m * 100) / 100).toFixed(2) : Math.floor(m).toFixed(0);
const pct = (v, d = 2) => (v >= 0 ? '+' : '') + (+v).toFixed(d) + '%';
function statusPill(p) {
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
function taskCard(p, worker) {
  const proj = S.projects.find(x => x.id === p.project) || { game: p.project };
  const m = p.status === 'tricky' ? Math.max(p.match, p.bestMatch || 0) : p.status === 'working' || p.status === 'declined' ? p.match : 100;
  return `<div class="card" style="padding:14px 16px"><div class="task-top"><div style="font-size:22px">${esc(p.emoji || '🧩')}</div>
    <div style="flex:1;min-width:0"><div class="t">${esc(p.title)}</div><small>${esc(proj.game)}</small></div>${worker?.mode === 'verifying' ? '<span class="pill warn">Verifying</span>' : statusPill(p)}</div>
    ${worker ? `<div style="overflow-wrap:anywhere"><small class="mono">${esc(p.function)}</small>
      ${worker.log?.length ? `<div class="loglines">${esc(worker.log.slice(-4).join('\n'))}</div>` : ''}</div>` : ''}
    ${p.status === 'tricky' && S.canControl ? `<button class="btn ghost sm" data-act="retrypiece" data-id="${esc(p.id)}" ${p.retryRequested ? 'disabled' : ''}>${p.retryRequested ? 'Queued for an active shift' : 'Retry without waiting'}</button><small>Does not start a paused shift or bypass your usage limits.</small>` : ''}
    <div style="display:flex;gap:10px;align-items:center;margin-top:10px"><div class="bar" style="flex:1"><b style="width:${Math.max(2, Math.min(100, m))}%"></b></div>
    <span class="mono" style="font-size:13px;min-width:40px;text-align:right">${mtext(m)}%</span></div>
    <div style="font-size:12px;color:var(--mute);margin-top:6px">${pieceNote(p, proj.game)}${safeUrl(p.prUrl) ? ` · <a href="${esc(safeUrl(p.prUrl))}" target="_blank" rel="noopener">view</a>` : ''}</div>${p.modelReason ? `<small>Model requested: ${esc(p.model || 'CLI default')} · ${esc(p.modelReason)}</small>` : ''}</div>`;
}

function workCards(workers, limit) {
  // Retried functions can be far back in history. Always show every active worker first.
  const active = new Map(workers.map(w => [w.pieceId, w]));
  const current = workers.map(w => S.pieces.find(p => p.id === w.pieceId)).filter(Boolean);
  const history = active.size ? S.pieces.filter(p => !active.has(p.id)) : S.pieces;
  return current.concat(history.slice(0, limit)).map(p => taskCard(p, active.get(p.id))).join('');
}

function poolActivity() {
  const lines = S.live.poolLog;
  return S.canControl && lines?.length ? `<div class="card"><small>Shift messages</small><div class="loglines">${esc(lines.slice(-15).join('\n'))}</div></div>` : '';
}

function liveInfo() {
  const L = S.live, sh = S.shift;
  const parallel = L.workers?.length > 1 || L.poolSize > 1;
  const workers = sh.active && parallel ? L.workers || [] : [];
  const cur = workers.length < 2 && ['working', 'verifying'].includes(L.mode) ? S.pieces.find(p => p.id === L.pieceId) : null;
  const proj = S.projects.find(p => p.id === L.project);
  let title, sub, dot, label;
  if (!sh.active) { dot = 'off'; label = 'Off shift'; title = 'Taking a break'; sub = 'Press Start shift and your AI will pick up where it left off.'; }
  else if (workers.length > 1) {
    dot = ''; label = 'On shift'; title = L.reason;
    sub = proj ? 'Working on ' + proj.game : 'Your AI is working on several functions at once.';
  } else if (L.mode === 'working' || L.mode === 'verifying') {
    dot = ''; label = 'On shift'; title = cur ? cur.title : (proj ? 'Working on ' + proj.game : 'Working');
    sub = L.mode === 'verifying' ? 'Double-checking the work with a clean rebuild of the game.' : 'Your AI is writing code and checking it against your copy of the game, piece by piece.';
  } else if (L.mode === 'setup') { dot = ''; label = 'On shift'; title = L.reason; sub = 'Preparing this project. Time remaining is not available yet.'; }
  else { dot = 'wait'; label = 'On shift · waiting'; title = L.reason || 'Waiting'; sub = 'It will carry on by itself as soon as it can.'; }
  if (sh.active && L.buildStage) {
    const elapsed = Math.max(0, Math.floor((Date.now() - new Date(L.buildStarted)) / 1000));
    const remaining = Math.ceil((L.buildEstimate || 0) - elapsed);
    sub = `${L.buildStage === 'python' || L.buildStage === 'python.exe' ? 'Configuring build' : 'Building and checking'} · ${elapsed}s elapsed. ` + (remaining > 0 ? `About ${remaining}s remaining for this stage, based on its previous successful run. Estimates can change.` : L.buildEstimate > 0 ? 'Taking longer than the previous run; still working. Updated estimate unavailable.' : 'First timed run of this stage; measuring its duration for future estimates.');
  }
  const since = sh.start ? formatClock(sh.start) : '';
  return { title, sub, dot, label, since, cur, workers };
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
  const status = p.working ? '<span class="pill ok">● Working</span>' : p.enabled ? '<span class="pill">○ Up next</span>' : '<span class="pill">Paused</span>';
  const now = p.nowPct || 0;
  return `<div class="card"><div style="display:flex;gap:14px;align-items:center"><div class="cover" style="background:${col(p.color)}">${esc(p.emoji)}</div>
    <div style="flex:1"><h2 style="font-size:17px">${esc(p.game)} <span class="pill">${esc(p.console)}</span></h2><small>Whole game rebuilt: <b class="mono" style="color:var(--ink)">${now.toFixed(1)}%</b></small></div>${status}</div>
    <div class="bar" style="margin-top:14px;height:10px"><u style="width:${now}%"></u><b style="left:${Math.max(0, now - Math.max(my, .4))}%;width:${Math.max(my, .4)}%;background:var(--acc)"></b></div>
    <div style="display:flex;justify-content:space-between;font-size:12px;color:var(--mute);margin-top:6px"><span>community</span><span style="color:var(--acc)">▮ your ${pct(my)}</span></div>
    <div class="row" style="margin-top:14px">${p.enabled ? `<button class="btn ghost sm" data-act="gametoggle" data-id="${esc(p.id)}" data-on="0">⏸ Stop this game</button>` : `<button class="btn sm" data-act="gametoggle" data-id="${esc(p.id)}" data-on="1">▶ Start this game</button>`}
    <a class="btn ghost sm" href="https://github.com/${esc(p.repo)}" target="_blank" rel="noopener">↗ Project page</a></div></div>`;
}

function dashboard() {
  const c = S.config, I = liveInfo(), U = usageRows(), st = S.stats, cm = S.community || {};
  const mine = S.projects.filter(p => p.selected);
  const top = mine.slice().sort((a, b) => (st.myPct[b.id] || 0) - (st.myPct[a.id] || 0))[0];
  const myTop = top ? st.myPct[top.id] || 0 : 0;
  const ctl = S.canControl;
  const shiftBtn = !ctl ? '' : S.shift.active
    ? `<button class="btn" data-act="pause">⏸ Pause shift</button>` : `<button class="btn" data-act="start">▶ Start shift</button>`;
  const M = S.machine;
  const left = S.shift.timeLeft ? `${S.shift.timeLeft} left` : (S.shift.active ? 'until you stop it' : 'off');
  const link = S.remote.link ? esc(S.remote.link.replace(/^https?:\/\//, '')) : 'local only';
  const d = `<div class="dash d">
  <div class="top">${LOGO(26)}<b class="brand">DecompQuest</b><button class="pill mono" style="margin-left:6px" data-act="share">${link}</button><span style="flex:1"></span>
    ${S.canConfigure ? `<button class="who" data-act="settings">Hi, ${esc(c.githubUser || c.nickname)} ⚙</button>` : `<span class="who">Hi, ${esc(c.githubUser || c.nickname)}</span>`}</div>
  <div class="sec">
    <div class="card hero"><div style="display:flex;align-items:center;gap:10px"><span class="dot ${I.dot}"></span><b style="color:${I.dot === 'off' ? 'var(--mute)' : I.dot === 'wait' ? 'var(--acc)' : 'var(--acc2)'}">${I.label}</b>${S.shift.active && I.since ? `<small>· since ${I.since}</small>` : ''}</div>
      <h1 style="font-size:34px;margin:12px 0 4px">${esc(I.title)}</h1><p class="sub" style="margin-bottom:18px">${esc(I.sub)}</p>
      <div class="row">${shiftBtn}${ctl ? `<button class="btn ghost" data-act="schedule">${S.shift.timeLeft ? '⏱ ' + esc(left) : 'Schedule'}</button>` : ''}</div></div>
    <div class="card" style="padding:22px"><h2 style="margin-bottom:14px">Your AI this week</h2>
      <div class="kv"><span>${c.provider === 'api' ? 'Money cap used' : 'Account weekly usage · last reported'}</span><b class="mono">${c.provider !== 'api' && S.usage.weeklyPct < 0 ? 'Unknown' : U.used.toFixed(0) + '%'}</b></div><div class="bar" style="height:12px;margin-bottom:16px"><b style="width:${U.used}%"></b></div>
      ${U.rows.map(([k, v, col], i) => `<div class="kv" style="margin-top:${i ? 10 : 0}px;margin-bottom:0"><span>${k}</span><b class="mono" style="${col ? 'color:' + col : ''}">${v}</b></div>`).join('')}
      <div class="kv" style="margin-top:10px;margin-bottom:0"><span>Computer · CPU / RAM</span><b class="mono">${M.cpuPct.toFixed(0)}% of ${M.cpuLimit}% · ${(M.ramBytes / 2 ** 30).toFixed(1)} of ${(M.ramLimit / 2 ** 30).toFixed(1)} GB</b></div></div>
  </div>
  <div class="stats4">
    <div class="card"><small>Pieces finished</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px">${st.finished}</div><small>${st.thisWeek} this week</small></div>
    <div class="card"><small>Accepted by game teams</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px;color:var(--acc2)">${st.accepted}</div><small>${st.waiting} waiting for review</small></div>
    <div class="card"><small>You moved ${esc(top ? top.game : 'your games')}</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px;color:var(--acc)">${pct(myTop)}</div><small>of the whole game</small></div>
    <div class="card"><small>Community helpers</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px">${num(cm.helpers).toLocaleString()}</div><small>moved ${num(cm.games)} games ${pct(num(cm.gainPct), 1)} so far</small></div>
  </div>
  <div class="cols">
    <div><h2 style="margin-bottom:14px">My games</h2><div class="list">${mine.map(gameCard).join('')}
      ${S.canConfigure ? `<button class="card" style="border-style:dashed;text-align:center;color:var(--mute);font-size:16px" data-act="addgame">＋ Add another game</button>` : ''}</div></div>
    <div><h2 style="margin-bottom:14px">What my AI worked on</h2><div class="list">${poolActivity()}${workCards(I.workers, 12) || `<div class="card"><small>Nothing yet. Your AI's work shows up here, piece by piece.</small></div>`}</div></div>
  </div></div>`;
  return d + phone(I, U, myTop, top, shiftBtn);
}

function machineCard() {
  const M = S.machine, gb = b => (b / 2 ** 30).toFixed(1);
  const cpu = M.cpuLimit ? Math.min(100, M.cpuPct / M.cpuLimit * 100) : 0, ram = M.ramLimit ? Math.min(100, M.ramBytes / M.ramLimit * 100) : 0;
  return `<div class="card"><div style="display:flex;justify-content:space-between;font-size:13px;margin-bottom:8px"><span>Computer · CPU</span><b class="mono">${M.cpuPct.toFixed(0)}% of ${M.cpuLimit}%</b></div><div class="bar"><b style="width:${cpu}%"></b></div>
    <div style="display:flex;justify-content:space-between;font-size:13px;margin:10px 0 8px"><span>Memory</span><b class="mono">${gb(M.ramBytes)} of ${gb(M.ramLimit)} GB</b></div><div class="bar"><b style="width:${ram}%"></b></div></div>`;
}

function phone(I, U, myTop, top, shiftBtn) {
  const st = S.stats, c = S.config, cm = S.community || {};
  const cur = I.cur;
  const head = `<div class="head">${LOGO(26)}<b>DecompQuest</b><span style="flex:1"></span><span class="pill ${I.dot === 'off' ? '' : I.dot === 'wait' ? 'warn' : 'ok'}">● ${I.dot === 'off' ? 'Off shift' : I.dot === 'wait' ? 'Waiting' : 'On shift'}</span>${S.canConfigure ? '<button class="pill gear" data-act="settings" aria-label="Settings">⚙</button>' : ''}</div>`;
  let body;
  if (tab === 'shift') body = `
    <div class="card" style="padding:18px;background:linear-gradient(135deg,#232650,#171a30)"><small>Right now</small><div style="font-size:20px;font-weight:700;margin:4px 0 ${cur ? 12 : 8}px;line-height:1.25">${esc(I.title)}</div>
      ${cur ? `<div class="bar" style="height:10px"><b style="width:${Math.max(2, cur.match)}%"></b></div><div style="display:flex;justify-content:space-between;font-size:12px;color:var(--mute);margin:6px 0 14px"><span>${mtext(cur.match)}% matching</span><span>+${cur.gainPct.toFixed(2)}% when done</span></div>`
      : `<p style="color:var(--mute);font-size:13px;margin-bottom:14px">${esc(I.sub)}</p>`}
      ${shiftBtn.replace('class="btn"', 'class="btn" style="width:100%;justify-content:center"')}</div>
    <div style="display:grid;grid-template-columns:1fr 1fr;gap:10px"><div class="card"><small>Finished</small><div class="mono" style="font-size:26px;font-weight:700">${st.finished}</div></div>
      <div class="card"><small>${esc(top ? top.game : 'Your games')}</small><div class="mono" style="font-size:26px;font-weight:700;color:var(--acc)">${pct(myTop)}</div></div></div>
    <div class="card"><div style="display:flex;justify-content:space-between;font-size:13px;margin-bottom:8px"><span>${c.provider === 'api' ? 'Money cap used' : 'Account weekly usage · last reported'}</span><b class="mono">${c.provider !== 'api' && S.usage.weeklyPct < 0 ? 'Unknown' : U.used.toFixed(0) + '%'}</b></div><div class="bar"><b style="width:${U.used}%"></b></div>
      ${U.rows.map(([label, value]) => `<div class="kv"><span>${esc(label)}</span><b>${value}</b></div>`).join('')}
      ${S.shift.timeLeft ? `<div style="display:flex;justify-content:space-between;font-size:13px;margin-top:10px"><span>Shift time left</span><b class="mono">${esc(S.shift.timeLeft)}</b></div>` : ''}</div>
    ${poolActivity()}
    ${I.dot === 'wait' ? machineCard() : `<h2 style="font-size:16px;margin-top:4px">What my AI worked on</h2>${workCards(I.workers, 4) || '<div class="card"><small>Nothing yet.</small></div>'}`}`;
  else if (tab === 'games') body = `<h2 style="font-size:16px">My games</h2>${S.projects.filter(p => p.selected).map(gameCard).join('')}`;
  else if (tab === 'work') body = `<h2 style="font-size:16px">Everything my AI worked on</h2>${poolActivity()}${workCards(I.workers) || '<div class="card"><small>Nothing yet.</small></div>'}
    ${!I.workers.length && S.live.log && S.live.log.length ? `<div class="card"><small>Live activity</small><div class="loglines">${esc(S.live.log.slice(-15).join('\n'))}</div></div>` : ''}`;
  else body = `<div class="card"><small>Community helpers</small><div class="mono" style="font-size:30px;font-weight:700">${num(cm.helpers).toLocaleString()}</div><small>moved ${num(cm.games)} games ${pct(num(cm.gainPct), 1)} together</small></div>
    <div class="card"><small>Pieces finished by everyone</small><div class="mono" style="font-size:30px;font-weight:700;color:var(--acc2)">${num(cm.pieces).toLocaleString()}</div></div>
    <h2 style="font-size:16px;margin-top:4px">Games we are moving</h2>${S.projects.filter(p => p.supported).sort((a, b) => (b.selected ? 1 : 0) - (a.selected ? 1 : 0)).slice(0, 6).map(p => {
      const now = num(p.nowPct ?? p.progressPct), g = cm.byGame && Number.isFinite(+cm.byGame[p.id]) ? pct(+cm.byGame[p.id], 1) : now.toFixed(1) + '%';
      return `<div class="card"><div style="display:flex;gap:12px;align-items:center"><div class="cover" style="background:${col(p.color)};width:44px;height:44px;font-size:20px">${esc(p.emoji)}</div><div style="flex:1;min-width:0"><b style="font-size:15px;display:block">${esc(p.game)}</b><div class="bar" style="margin-top:8px"><u style="width:${Math.min(100, now)}%"></u></div></div><b class="mono" style="font-size:13px">${g}</b></div></div>`;
    }).join('')}`;
  const tabs = [['shift', '⌂', 'Shift'], ['games', '🎮', 'Games'], ['work', '☰', 'Work'], ['community', '🌍', 'Community']];
  return `<div class="m">${head}<div class="body">${body}</div><nav class="tabbar">${tabs.map(([k, i, n]) => `<button class="${tab === k ? 'on' : ''}" data-act="tab" data-t="${k}">${i}<br>${n}</button>`).join('')}</nav></div>`;
}

/* ---------- modals ---------- */
const REMOTE_MODES = [['relay', 'DecompQuest link (recommended)'], ['tunnel', 'Cloudflare quick tunnel'], ['off', 'Off (this network only)']];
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
      ${S.projects.some(p => p.selected && p.template === 'decompdecomp') ? `<div>
        <label class="lbl" for="s_workers">Workers</label>
        <input id="s_workers" class="field mono" type="number" min="1" max="16" step="1" required value="${c.provider === 'api' ? 1 : Math.max(1, Math.min(16, c.workers || 1))}" ${c.provider === 'api' ? 'disabled' : ''}>
        <small>${c.provider === 'api' ? 'API keys use one worker to protect your spending cap.' : 'Functions to work on at once for decompdecomp saves only. Pause and restart the shift to apply a change right away.'}</small></div>` : ''}
      <div><label class="lbl">When it runs</label><p>Only when you press Start. You can keep using your computer.</p></div>
      <div><label class="lbl" for="s_timeFormat">Time format</label><select id="s_timeFormat" class="field"><option value="24h" ${c.timeFormat !== '12h' ? 'selected' : ''}>24-hour (23:10)</option><option value="12h" ${c.timeFormat === '12h' ? 'selected' : ''}>AM/PM (11:10 PM)</option></select></div>
      ${c.provider === 'api' ? `<div><label class="lbl">Weekly money cap (USD)</label><input id="s_moneyCap" class="field mono" type="number" min="1" value="${c.moneyCap}"></div>`
      : `<div><label class="lbl">Keep for myself (% of week)</label><input id="s_reservePct" class="field mono" type="number" min="0" max="95" value="${c.reservePct}"></div>`}
      <div><label class="lbl" for="s_remoteMode">Online link</label><div class="selwrap"><div class="field">${esc(remoteModes.find(([v]) => v === rm)?.[1] || remoteModes[0][1])} ▾</div><select id="s_remoteMode">
        ${remoteModes.map(([v, n]) => `<option value="${v}" ${rm === v ? 'selected' : ''}>${n}</option>`).join('')}</select></div></div>
    </div>
    <div class="card" style="margin-top:14px;padding:14px 16px"><div class="kv" style="margin:0"><span><b>App &amp; notifications</b><br><small>Install this page and get local updates while DecompQuest is running.</small></span><span class="row">
      <button class="btn ghost sm" data-act="installpwa">${ps.canInstall ? 'Install app' : 'How to install'}</button>
      <button class="btn ghost sm" data-act="${ps.enabled ? 'disablenotify' : 'enablenotify'}">${ps.enabled ? 'Turn off' : 'Enable notifications'}</button></span></div>
      <small id="pwaStatus" style="display:block;margin-top:8px">Notifications: ${esc(ps.notifications)}</small></div>
    <div class="card" style="margin-top:14px;padding:14px"><b>Software updates</b><p role="status">${esc(update.message)}${update.available ? ' · ' + esc(update.version) : ''}</p>${update.recovery ? `<p role="alert">${esc(update.recovery)}</p>` : ''}<div class="row"><button class="btn ghost sm" data-act="checkupdate" ${update.checking || update.installing ? 'disabled' : ''}>${update.checking ? 'Checking…' : 'Check for updates'}</button>${update.available && !update.docker && !S.isRemote ? `<button class="btn sm" data-act="installupdate" ${S.shift.active || update.installing ? 'disabled' : ''}>${update.installing ? 'Installing…' : 'Install and restart'}</button>` : ''}</div><small>Install only while paused. Signed downloads are checked before replacement. Docker updates use your Docker manager.</small></div>
    <div class="card" style="margin-top:14px;padding:14px"><b>Account usage</b><p><small>${c.provider === 'codex' ? 'Ask your installed Codex app for the account limits it reports. No AI task is started, and no login is changed.' : 'Claude usage is shown when its CLI reports it. API spending is tracked by this app. A missing reading means unknown, not unlimited.'}</small></p>${c.provider === 'codex' ? `<button class="btn ghost sm" data-act="refreshquota" ${W.quotaBusy ? 'disabled' : ''}>${W.quotaBusy ? 'Checking usage…' : 'Refresh account usage'}</button>` : ''}${quota ? `<small style="display:block;margin-top:8px">Checked ${esc(ago(quota.observedAt))} · Codex account limits across Codex apps</small>${quota.windows.map(w => `<p><b>${esc(w.bucket)} · ${w.windowDurationMins === 10080 ? 'weekly' : esc(w.windowDurationMins) + '-minute'} allowance</b><br>${Math.max(0,100-w.usedPercent).toFixed(0)}% remaining${w.resetsAt ? ' · resets ' + esc(new Date(w.resetsAt*1000).toLocaleDateString()) + ' ' + esc(formatClock(new Date(w.resetsAt*1000))) : ''}</p>`).join('')}` : ''}</div>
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
  if (step === 2) { W.provider = await api('api/provider').catch(() => W.provider); }
  if (step === 3 && !W.hw) { W.hw = await api('api/hardware').catch(() => null); }
  if (step === 6) { W.github = await api('api/github').catch(() => W.github); }
  render();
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
      case 'next': step = Math.min(7, step + 1); W.err = ''; render(); loadStepData(); break;
      case 'dismiss-error': W.err = ''; render(); break;
      case 'back': step = Math.max(1, step - 1); render(); loadStepData(); break;
      case 'pickprov': if (S.config.provider !== el.dataset.p) await setCfg({ provider: el.dataset.p }); if (el.dataset.p === 'api') api('api/provider/install', { provider: 'opencode' }); break;
      case 'install': e.stopPropagation(); await setCfg({ provider: el.dataset.p }); await api('api/provider/install', { provider: el.dataset.p }); pollProvider(true); break;
      case 'login': e.stopPropagation(); await setCfg({ provider: el.dataset.p }); await api('api/provider/login', { provider: el.dataset.p }); pollProvider(false); break;
      case 'sendcode': await api('api/provider/code', { code: $('#code').value }); break;
      case 'pickfolder': { const r = await api('api/folder/pick', {}); if (r.path) await setCfg({ workDir: r.path }); W.hw = await api('api/hardware'); render(); break; }
      case 'timer': await setCfg({ shiftHours: +el.dataset.h }); break;
      case 'timercustom': { const h = parseFloat(window.prompt ? (prompt('How many hours?', '2') || '') : ''); if (h > 0) await setCfg({ shiftHours: h }); break; }
      case 'autostart': await setCfg({ autoStart: !S.config.autoStart }); break;
      case 'filter': W.filter = el.dataset.c; render(); break;
      case 'toggleproj': { const id = el.dataset.id; W.selected.has(id) ? W.selected.delete(id) : W.selected.add(id); render(); break; }
      case 'savegames': await api('api/projects/select', { ids: [...W.selected] }); await refresh(); step = 5; render(); break;
      case 'choosefile': pendingFileFor = el.dataset.id || null; $('#file').click(); break;
      case 'librarypick': { const r = await api('api/folder/pick', {}); if (r.path) {typed['library-path'] = r.path; render();} break; }
      case 'libraryscan': W.library = await api('api/library/start', {path: $('#library-path').value}); render(); break;
      case 'librarycancel': W.library = await api('api/library/cancel', {}); render(); break;
      case 'handin': if (S.config.handIn !== el.dataset.v) await setCfg({ handIn: el.dataset.v }); break;
      case 'ghstart': e.stopPropagation(); W.ghErr = ''; try { await api('api/github/start', {}); pollGitHub(); } catch (err) { W.ghErr = err.message; } await loadStepData(); break;
      case 'stats': await setCfg({ statsOptIn: !S.config.statsOptIn }); break;
      case 'finish': await api('api/setup/finish', {}); W.showDone = true; step = 7; await refresh(); break;
      case 'opendash': W.showDone = false; step = 1; await refresh(); break;
      case 'copy': { let ok = false; try { if (navigator.clipboard && window.isSecureContext) { await navigator.clipboard.writeText(el.dataset.v); ok = true; } } catch (err) { }
        if (!ok) { const ta = document.createElement('textarea'); ta.value = el.dataset.v; document.body.appendChild(ta); ta.select(); try { ok = document.execCommand('copy'); } catch (err) { } ta.remove(); }
        el.textContent = ok ? 'Copied ✓' : 'Select and copy the link'; break; }
      case 'pause': await api('api/shift', { action: 'stop' }); await refresh(); break;
      case 'start': await api('api/shift', { action: 'start' }); await refresh(); break;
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
      case 'savesettings': {
        const p = {};
        const workers = $('#s_workers');
        if (workers && !workers.disabled) {
          if (!workers.reportValidity()) return;
          p.workers = workers.valueAsNumber;
        }
        for (const k of ['cpuPct', 'ramPct', 'diskGB', 'reservePct', 'moneyCap']) { const el2 = $('#s_' + k); if (el2) p[k] = +el2.value; }
        p.remoteMode = $('#s_remoteMode').value;
        p.timeFormat = $('#s_timeFormat').value;
        const model = $('#s_aiModel'); if (model) p[model.dataset.key] = model.value;
        await setCfg(p); modal = null; await refresh(); break;
      }
      case 'addgame': W.forceWizard = true; W.selected = null; step = 4; render(); break;
      case 'endwiz': W.forceWizard = false; step = 1; await refresh(); break;
      case 'quit': await api('api/quit', {}); document.body.innerHTML = '<div class="wiz"><h1>DecompQuest is closed</h1><p class="sub">Start it again any time from the app icon.</p></div>'; clearInterval(timer); break;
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
    if (st.loggedIn || ins.error || ++n > 400) { clearInterval(t); W._loginStarted = false; }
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
