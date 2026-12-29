/* Hand-in: GitHub sign-in at the first verified piece, waiting and paused states. Registers with DQ (see dq.js). */
'use strict';
(() => {
  let asking = null;      // game whose question was opened by hand
  let problem = '';       // plain-language error shown on the card
  let busy = false;

  const H = () => (S && S.handIn) || { projects: [], pieces: {} };
  const pieces = n => n === 1 ? '1 piece' : `${n} pieces`;
  const repoLink = p => `<a href="https://github.com/${esc(p.repo)}" target="_blank" rel="noopener" class="mono" style="color:var(--acc);overflow-wrap:anywhere">${esc(p.repo)}</a>`;
  const seenKey = id => 'dq-handin-seen-' + id;
  const seen = id => { try { return localStorage.getItem(seenKey(id)) === '1'; } catch (e) { return false; } };
  const setSeen = id => { try { localStorage.setItem(seenKey(id), '1'); } catch (e) { /* private window: the card shows again */ } };

  // The one question worth asking now, or nothing.
  function focus() {
    const list = H().projects.filter(p => p.ready > 0);
    return (asking && list.find(p => p.id === asking && p.code !== 'consent' && p.code !== 'disabled'))
      || list.find(p => p.code === 'ask') || list.find(p => p.code === 'signin')
      || list.find(p => p.code === 'consent' && !seen(p.id)) || null;
  }

  function title(p, question) {
    const first = p.ready === 1 && !p.sent && !p.accepted;
    if (first) return 'Your first piece is verified.' + (question ? ' Send it to the team?' : '');
    return question ? `${pieces(p.ready)} verified. Send ${p.ready === 1 ? 'it' : 'them'} to the team?` : `${pieces(p.ready)} verified.`;
  }

  const shell = (head, body) => `<section class="card handin" aria-label="Sending your work"><h2>${head}</h2>${body}</section>`;

  function signIn(p) {
    const h = H(), flow = h.flow || {};
    if (!h.configured) return `<p>GitHub sign-in is not set up in this version yet. Your work is safe on this computer and can be sent after an update.</p>${keep(p, 'OK, keep it here')}`;
    if (flow.status === 'waiting') return `<p>Open GitHub, type this code and confirm. This page continues by itself.</p>
      <div class="handin-code"><b class="mono">${esc(flow.userCode)}</b><button class="btn ghost sm" data-act="copy" data-v="${esc(flow.userCode)}">Copy code</button></div>
      <div class="handin-row"><a class="btn" style="text-decoration:none" href="https://github.com/login/device" target="_blank" rel="noopener">Open GitHub</a>${keepButton(p, 'Not now')}</div>`;
    const failed = flow.status === 'error' ? `<p class="err" role="alert">The sign-in ${flow.error === 'expired_token' ? 'code ran out of time' : 'was not confirmed on GitHub'}. Nothing was sent. You can try again.</p>` : '';
    return `${failed}<div class="handin-row"><button class="btn" data-act="handin-signin" ${busy ? 'disabled' : ''}>Sign in with GitHub</button>${keepButton(p, 'Keep it here for now')}</div>
      <small>Free account, no password typed here. You see where it goes before anything is sent.</small>`;
  }
  const keepButton = (p, text) => `<button class="btn ghost" data-act="handin-keep" data-id="${esc(p.id)}">${text}</button>`;
  const keep = (p, text) => `<div class="handin-row">${keepButton(p, text)}</div>`;

  function card() {
    if (!S.canControl) return '';
    const p = focus(), h = H();
    if (!p) return '';
    const err = problem ? `<p class="err" role="alert">${esc(problem)}</p>` : '';
    if (p.code === 'consent') return shell(title(p, false), `<p>It matches the original game exactly. The team rebuilding ${esc(p.game)} has not agreed to receive DecompQuest work yet, so it stays on this computer and nothing is sent. If they say yes, you will be asked here first.</p>
      <div class="handin-row"><button class="btn ghost" data-act="handin-seen" data-id="${esc(p.id)}">Got it</button></div>`);
    if (p.code === 'signin') return shell('Sign in again to send your work', `<p>${pieces(p.ready)} for ${esc(p.game)} ${p.ready === 1 ? 'is' : 'are'} waiting. Your GitHub sign-in has ended.</p>${S.canConfigure ? signIn(p) : elsewhere()}${err}`);
    if (p.code !== 'ask' && p.code !== 'kept') return '';
    const intro = `<p>The team rebuilding ${esc(p.game)} takes finished pieces on GitHub. Yours goes in under your own GitHub name, so the credit is yours.</p>`;
    if (!S.canConfigure) return shell(title(p, true), intro + elsewhere());
    if (!h.signedIn) return shell(title(p, true), intro + signIn(p) + err);
    const rules = (p.rules || []).length ? `<div><dt>The team asks</dt><dd>${p.rules.map(esc).join('<br>')}</dd></div>` : '';
    return shell(title(p, true), `<dl>
        <div><dt>Goes to</dt><dd>${repoLink(p)}${safeUrl(p.consentUrl) ? ` · <a href="${esc(safeUrl(p.consentUrl))}" target="_blank" rel="noopener">the team said yes here</a>` : ''}</dd></div>
        <div><dt>Sent as</dt><dd><b>${esc(h.user)}</b> on GitHub · <button class="handin-link" data-act="handin-signout">use another account</button></dd></div>${rules}</dl>
      <p>Anyone can see it there. Later pieces for this game are then sent by themselves, at most ${p.batch} at a time. You can stop this in Settings.</p>${err}
      <div class="handin-row"><button class="btn" data-act="handin-send" data-id="${esc(p.id)}" data-repo="${esc(p.repo)}" data-user="${esc(h.user)}" ${busy ? 'disabled' : ''}>Yes, send ${p.ready === 1 ? 'it' : 'them'} as ${esc(h.user)}</button>${keepButton(p, p.ready === 1 ? 'Keep it here for now' : 'Keep them here for now')}</div>`);
  }
  const elsewhere = () => '<p>To choose, open DecompQuest on the computer it runs on. Nothing is sent until then.</p>';

  // One quiet line on each game: what is waiting and why.
  function gameLine(g) {
    const p = H().projects.find(x => x.id === g.id);
    if (!p || (!p.ready && !p.sent)) return '';
    const lines = [];
    if (p.changes) lines.push(['var(--pink)', `The team asked for changes on ${pieces(p.changes)}.`, '']);
    else if (p.sent) lines.push(['var(--acc2)', `${pieces(p.sent)} sent, waiting for the team to look.`, '']);
    if (p.ready) {
      const link = safeUrl(p.url) ? ` <a href="${esc(safeUrl(p.url))}" target="_blank" rel="noopener">Open it</a>` : '';
      const send = p.code === 'kept' && S.canConfigure ? ` <button class="handin-link" data-act="handin-ask" data-id="${esc(p.id)}">Send…</button>` : '';
      lines.push([['ask', 'kept', 'disabled', 'consent'].includes(p.code) ? 'var(--mute)' : 'var(--acc)', `<b>${pieces(p.ready)} finished.</b> ${esc(p.text)}${link}${send}`, '']);
    }
    return `<div class="handin-lines">${lines.map(([c, t]) => `<div><i style="background:${c}"></i><span>${t}</span></div>`).join('')}</div>`;
  }

  function settings() {
    const h = H();
    if (h.disabled) return `<div class="card" style="margin-top:14px;padding:14px"><b>Sending finished work</b><p><small>This version keeps all finished work on this computer. Nothing is sent to any game team.</small></p></div>`;
    const yes = h.projects.filter(p => p.saidYes);
    return `<div class="card" style="margin-top:14px;padding:14px"><b>Sending finished work</b>
      <p style="margin-top:6px"><small>${h.signedIn ? `Signed in to GitHub as ${esc(h.user)}.` : 'Not signed in to GitHub. You are asked when your first piece is ready.'}</small></p>
      ${yes.map(p => `<div class="kv" style="margin:10px 0 0;align-items:center"><span>${esc(p.game)}<br><small>${repoLink(p)}</small></span><button class="btn ghost sm" data-act="handin-keep" data-id="${esc(p.id)}">Stop sending</button></div>`).join('')}
      ${h.signedIn && S.canConfigure ? '<div class="handin-row"><button class="btn ghost sm" data-act="handin-signout">Sign out of GitHub</button></div>' : ''}</div>`;
  }

  DQ.on('dashboard', card);
  DQ.on('phoneShift', card);
  DQ.on('gameCard', gameLine);
  DQ.on('settings', settings);
  DQ.on('pieceStatus', p => {
    const x = (H().pieces || {})[p.id];
    if (!x) return '';
    if (x.state === 'changes') return '<span class="pill pink">Needs changes</span>';
    if (x.state === 'waiting') return '<span class="pill warn">Verified · waiting</span>';
    if (x.state === 'verified') return '<span class="pill ok">✓ Verified</span>';
    return '';
  });
  DQ.on('pieceNote', p => { const x = (H().pieces || {})[p.id]; return x && x.text && p.status !== 'accepted' ? esc(x.text) : ''; });

  async function run(f) {
    busy = true; problem = ''; render();
    try { await f(); } catch (e) { problem = e.message; }
    busy = false; await refresh();
  }
  DQ.actions['handin-signin'] = () => run(() => api('api/github/start', {}));
  DQ.actions['handin-signout'] = () => run(() => api('api/github/signout', {}));
  DQ.actions['handin-send'] = el => run(async () => { await api('api/handin/send', { project: el.dataset.id, repo: el.dataset.repo, user: el.dataset.user }); asking = null; });
  DQ.actions['handin-keep'] = el => run(async () => { await api('api/handin/keep', { project: el.dataset.id }); asking = null; });
  DQ.actions['handin-seen'] = el => { setSeen(el.dataset.id); render(); };
  DQ.actions['handin-ask'] = el => { asking = el.dataset.id; problem = ''; tab = 'shift'; render(); const c = [...document.querySelectorAll('.handin')].find(x => x.offsetParent); if (c) c.scrollIntoView({ block: 'center' }); };
})();
