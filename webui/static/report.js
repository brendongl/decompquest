/* Report a problem, and the opt-in community counter. Registers with DQ (see dq.js).
   The form lives in its own <dialog>, outside #app, so the dashboard's refresh never disturbs what is being typed. */
'use strict';
(() => {
  const FACTS = [['version', 'App version'], ['system', 'System'], ['project', 'Project']];
  const TEXTS = [['error', 'Error message', 3], ['log', 'Recent app log', 6]];
  const EMPTY = { version: '', system: '', project: '', error: '', log: '' };
  let info = null, loading = false;    // {service, sent: [{link, sent}]}
  let box = null;                      // the <dialog>
  // No field here has an id: app.js restores typed text by id, which would undo a removed private word.
  let F = { what: '' };                // the open form; `what` survives closing it by accident

  async function loadInfo() {
    if (loading) return;
    loading = true;
    try { info = await api('api/report'); } catch (e) { info = info || { service: false, sent: [] }; }
    loading = false;
    render();
  }
  DQ.on('bind', () => { if (S && S.canControl && !info) loadInfo(); });

  /* ---------- the form ---------- */
  async function open(error) {
    F = { what: F.what || '', full: { ...EMPTY }, now: { ...EMPTY }, note: '', bad: false, busy: false, link: '', service: false };
    try {
      const d = await api('api/report/draft', { error: error || '' });
      F.full = { ...EMPTY, ...d.report }; F.service = d.service;
    } catch (e) {
      // The app itself is out of reach. The report can still be written and copied.
      F.full.error = 'The dashboard could not reach DecompQuest on this computer.'; F.offline = true;
    }
    F.now = { ...F.full };
    if (!box) {
      box = document.createElement('dialog');
      box.className = 'report';
      box.setAttribute('aria-labelledby', 'report-title');
      box.addEventListener('close', () => { if (F.link) F = { what: '' }; else keep(); });
      document.body.appendChild(box);
    }
    draw();
    if (!box.open) box.showModal();
    box.querySelector('[data-part=what]').focus();
  }

  // Copy what is in the fields back into F.
  function keep() {
    if (!box) return;
    box.querySelectorAll('[data-part]').forEach(el => { if (el.dataset.part === 'what') F.what = el.value; else F.now[el.dataset.part] = el.value; });
    F.open = !!(box.querySelector('.added') || {}).open;
  }
  const current = () => { keep(); return { what: F.what, ...F.now }; };

  function draw() { box.innerHTML = F.link ? sentView() : formView(); }

  function formView() {
    const facts = FACTS.filter(([k]) => F.now[k]);
    const removed = Object.keys(EMPTY).some(k => F.full[k] && !F.now[k]);
    const intro = F.service
      ? 'Everything that will be sent is on this page. Nothing leaves this computer until you press Send.'
      : `Everything in the report is on this page. ${F.offline ? 'Copy it and send it to us when DecompQuest runs again.' : 'This version cannot send it for you. Post it on GitHub with a free account, or paste a copy in our Discord (the link is on decompquest.com).'}`;
    return `<h1 id="report-title">Report a problem</h1><p class="sub">${intro}</p>
      <label><span class="part">What happened?</span><textarea class="field" data-part="what" rows="4" maxlength="2000" placeholder="What did you do, and what went wrong?">${esc(F.what)}</textarea></label>
      <details class="added" ${F.open ? 'open' : ''}><summary>See what we add to help us find it</summary>
      <div class="part"><span>About your app</span>${removed ? '<button class="rm" data-act="report-restore">Put everything back</button>' : ''}</div>
      ${facts.length ? `<ul>${facts.map(([k, n]) => `<li><span>${n}</span><b>${esc(F.now[k])}</b><button class="rm" data-act="report-drop" data-k="${k}" aria-label="Remove ${n.toLowerCase()}">Remove</button></li>`).join('')}</ul>` : ''}
      ${TEXTS.filter(([k]) => F.now[k]).map(([k, n, rows]) => `<div class="part"><span>${n}</span><button class="rm" data-act="report-drop" data-k="${k}" aria-label="Remove ${n.toLowerCase()}">Remove</button></div>
        <textarea class="field mono" aria-label="${n}" data-part="${k}" rows="${rows}" spellcheck="false" maxlength="${k === 'error' ? 600 : 2000}">${esc(F.now[k])}</textarea>`).join('')}
      ${facts.length || F.now.error || F.now.log ? '' : '<small>Nothing. Only your own words will be sent.</small>'}
      </details>
      <p style="margin-top:14px"><small>Names, folders, game files, keys and addresses are taken out for you. ${F.service ? 'The report becomes a public page on GitHub, without your name, so leave out anything private.' : 'Anything you post on GitHub is public.'}</small></p>
      <div class="end">${F.note ? `<div class="note ${F.bad ? 'bad' : ''}" role="alert">${esc(F.note)}</div>` : ''}
      <div class="foot"><button class="btn ghost" data-act="report-close">Cancel</button><div class="row">
        ${F.service && !F.bad ? '' : `<button class="btn ghost" data-act="report-copy">Copy the report</button>${F.offline ? '' : `<button class="btn ${F.service ? 'ghost' : ''}" data-act="report-github">Post on GitHub ↗</button>`}`}
        ${F.service ? `<button class="btn" data-act="report-send" ${F.busy ? 'disabled' : ''}>${F.busy ? 'Sending…' : F.bad ? 'Try again' : 'Send'}</button>` : ''}</div></div></div>`;
  }

  function sentView() {
    return `<h1 id="report-title">Sent. Thank you!</h1><p class="sub">Follow your report on the page below, up to the version that fixes it. You can find the link again in Settings.</p>
      <p class="mono" style="font-size:14px;overflow-wrap:anywhere"><a href="${esc(F.link)}" target="_blank" rel="noopener">${esc(F.link)}</a></p>
      <div class="foot" style="margin-top:24px"><button class="btn ghost" data-act="report-copylink">Copy link</button><button class="btn" data-act="report-close">Done</button></div>`;
  }

  function show(note, bad) { F.note = note; F.bad = !!bad; F.busy = false; draw(); }

  // The cleaned text replaces the text on screen first, so what is sent is always what was shown.
  function showCleaned(r) {
    const { what = '', ...rest } = r;
    F.what = what; F.now = { ...EMPTY, ...rest };
    show('Something that looked private was taken out, or the text was shortened. Check the report, then press the button again.');
  }
  async function checked() {
    if (F.offline) return { text: Object.entries(current()).filter(([, v]) => v).map(([k, v]) => `${k}: ${v}`).join('\n') };
    const r = await api('api/report/check', current());
    if (r.changed) { showCleaned(r.report); return null; }
    return r;
  }
  async function copyText(text, el) {
    let ok = false;
    try { await navigator.clipboard.writeText(text); ok = true; } catch (e) {
      // Pages opened over plain http on a home network have no clipboard access; selecting inside the dialog works.
      const t = document.createElement('textarea'); t.value = text; box.appendChild(t); t.select();
      try { ok = document.execCommand('copy'); } catch (err) { } t.remove();
    }
    if (ok) el.textContent = 'Copied ✓'; else show('The text could not be copied by itself. Select it in the fields above and copy it.', true);
  }

  Object.assign(DQ.actions, {
    'report': async () => { const e = W.err; W.err = ''; modal = null; render(); await open(e); },
    'report-close': () => box.close(),
    'report-drop': el => { keep(); F.now[el.dataset.k] = ''; draw(); },
    'report-restore': () => { keep(); for (const k in EMPTY) if (!F.now[k]) F.now[k] = F.full[k]; draw(); },
    'report-copylink': el => copyText(F.link, el),
    'report-copy': async el => { try { const r = await checked(); if (r) await copyText(r.text, el); } catch (e) { show(e.message, true); } },
    'report-github': async () => {
      const w = window.open('', '_blank'); // opened during the click, or the browser would block it
      try {
        const r = await checked();
        if (r && /^https:\/\/github\.com\//.test(r.github)) { if (w) { w.opener = null; w.location.replace(r.github); } else location.assign(r.github); } else if (w) w.close();
      } catch (e) { if (w) w.close(); show(e.message, true); }
    },
    'report-send': async () => {
      const body = current();
      if (body.what.trim().length < 5 && !body.error.trim()) { show('Say in a few words what happened, then press Send.'); box.querySelector('[data-part=what]').focus(); return; }
      F.busy = true; F.note = ''; draw();
      try {
        const r = await api('api/report/send', body);
        if (r.changed) { showCleaned(r.report); return; }
        F.link = r.link; F.busy = false; draw(); loadInfo();
      } catch (e) { show(e.message, true); }
    },
  });

  /* ---------- totals ---------- */
  const n = v => num(v).toLocaleString();
  const some = (v, one, many) => `${n(v)} ${num(v) === 1 ? one : many}`;
  const mine = () => ({ games: new Set(S.pieces.filter(p => ['ready', 'sent', 'accepted'].includes(p.status)).map(p => p.project)).size, verified: num(S.stats.finished), accepted: num(S.stats.accepted) });
  const everyone = () => S.community && S.community.known ? S.community : null;
  const join = () => info && info.service && !S.config.statsOptIn && S.canConfigure;

  DQ.together = () => !!(everyone() || join()); // is there anything to show about other players?
  DQ.on('communityStat', () => {
    const c = everyone();
    const [label, value, sub] = c
      ? ['Everyone together', n(c.pieces), `pieces by ${some(c.helpers, 'person', 'people')} in ${some(c.games, 'game', 'games')}`]
      : ['Games you helped', n(mine().games), join() ? '<button class="textlink" data-act="settings">See everyone’s total</button>' : 'with finished pieces'];
    return `<div class="card"><small>${label}</small><div class="mono" style="font-size:34px;font-weight:700;margin-top:6px">${value}</div><small>${sub}</small></div>`;
  });
  DQ.on('communityPanel', () => {
    const c = everyone(), m = mine();
    const card = (label, value, sub, color) => `<div class="card"><small>${label}</small><div class="mono" style="font-size:30px;font-weight:700;${color ? 'color:' + color : ''}">${value}</div><small>${sub}</small></div>`;
    return card('Your finished pieces', n(m.verified), `${n(m.accepted)} accepted by game teams`, 'var(--acc)')
      + (c ? card('Everyone together', n(c.pieces), `${n(c.accepted)} accepted · ${some(c.helpers, 'person', 'people')} · ${some(c.games, 'game', 'games')}`, 'var(--acc2)')
        : join() ? '<div class="card"><p style="font-size:14px;margin-bottom:10px">Share your totals to see what everyone has done together.</p><button class="btn ghost sm" data-act="settings">Open settings</button></div>' : '');
  });

  DQ.on('dashboard', () => S.canControl ? '<div class="report-line">Something not working? <button class="textlink" data-act="report">Report a problem</button></div>' : '');

  DQ.on('settings', () => {
    const m = mine(), c = everyone(), on = S.config.statsOptIn;
    const sent = (info && info.sent || []).slice(0, 5).filter(r => /^https?:\/\//.test(r.link));
    return `<div class="card" style="margin-top:14px;padding:14px"><b>Something not working?</b><p><small>${info && info.service ? 'Tell us what happened. You see the whole report before it is sent, and you do not need an account.' : 'Tell us what happened. You see the whole report before you share it.'}</small></p>
        <button class="btn ghost sm" data-act="report" style="margin-top:8px">Report a problem</button>
        ${sent.length ? `<p style="margin-top:12px;font-size:14px">${sent.map(r => `<a href="${esc(r.link)}" target="_blank" rel="noopener">Report from ${esc(new Date(r.sent).toLocaleDateString())}</a>`).join('<br>')}</p>` : ''}</div>
      ${!(info && info.service) ? '' : `<div class="card" style="margin-top:14px;padding:14px"><b>Totals</b>
        <p style="font-size:14px;margin-top:4px">You: ${some(m.verified, 'verified piece', 'verified pieces')}, ${n(m.accepted)} accepted${c ? `<br>Everyone: ${some(c.pieces, 'verified piece', 'verified pieces')}, ${n(c.accepted)} accepted, ${some(c.helpers, 'person', 'people')}` : ''}</p>
        ${info && info.service ? `<button style="display:flex;gap:12px;align-items:flex-start;margin-top:12px;text-align:left" role="checkbox" aria-checked="${on}" data-act="stats"><span class="chk ${on ? 'on' : ''}">${on ? '✓' : ''}</span><span style="font-size:14px;line-height:1.5"><b>Add my totals to the community count</b><br><small>Sends, for each project: pieces verified, pieces accepted and the percentage they make up. A random number keeps you from being counted twice. When this is off, nothing is sent.</small></span></button>` : ''}</div>`}`;
  });
})();
