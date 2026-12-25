'use strict';
// "Add your decomp project". Everything a repository says is shown with textContent, never as HTML.
// This page keeps nothing and sends one thing: the repository's name.
(() => {
  const SERVICE = 'https://api.decompquest.com';
  const FILE = 'decompquest.json';
  const $ = id => document.getElementById(id);
  const app = $('add-app');
  if (!app) return;
  app.hidden = false;
  const terms = $('terms');
  let repo = '', branch = '', facts = null, there = false;

  const say = (id, text, bad = false) => { const el = $(id); el.hidden = !text; el.textContent = text; el.classList.toggle('bad', bad); };
  const wait = ms => new Promise(done => setTimeout(done, ms));
  const repoFrom = text => {
    const m = text.trim().replace(/^(https?:\/\/)?(www\.)?github\.com\//i, '').replace(/[?#].*$/, '').split('/');
    const name = `${m[0] || ''}/${(m[1] || '').replace(/\.git$/i, '')}`;
    return /^[a-z0-9][a-z0-9-]{0,38}\/[a-z0-9_.-]{1,100}$/i.test(name) && !/\/\.{1,2}$/.test(name) ? name : '';
  };

  async function ask(path, body) {
    for (let tries = 0; tries < 8; tries++) {
      let answer, data;
      try {
        answer = await fetch(SERVICE + path, body ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), credentials: 'omit' } : { credentials: 'omit' });
        data = await answer.json();
      } catch {
        return { code: 'offline', error: 'Our server cannot be reached just now. You can still fill in the file by hand below. Send in the project later.' };
      }
      if (answer.status !== 202) return answer.ok ? data : { code: data.code || 'error', error: data.error || 'Our server could not do that just now. Try again in a few minutes.', until: data.until };
      await wait(1500);
    }
    return { code: 'slow', error: 'This repository takes long to read. Try again in a minute, or fill in the file by hand below.' };
  }

  // ---------- 1. the repository ----------

  $('find').addEventListener('submit', async e => {
    e.preventDefault();
    const typed = repoFrom($('repo').value);
    if (!typed) { say('find-message', 'Enter the address of a GitHub repository, such as https://github.com/owner/name.', true); $('repo').focus(); return; }
    const button = $('find').querySelector('button');
    button.disabled = true;
    say('find-message', 'Reading the repository. This can take half a minute.');
    const r = await ask('/v1/projects/check?repo=' + encodeURIComponent(typed));
    button.disabled = false;
    if (r.code === 'missing' || r.code === 'address') { say('find-message', r.error, true); return; }
    say('send-message', '');
    if (r.error) {
      const at = r.until ? ` GitHub answers again after ${new Date(r.until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}.` : '';
      say('find-message', r.error + at, true);
      show(typed, null, r);
    } else {
      say('find-message', '');
      show(r.facts.repo, r.facts, r);
    }
    $('read-heading').scrollIntoView({ block: 'start' });
  });

  const progress = f => f.progressUrl ? `${f.progressPct}% on decomp.dev` : '';
  const policy = { welcomes: 'Your documents welcome it', assisted: 'Your project already uses AI', banned: 'Your documents say no', none: '' };

  function show(name, f, r) {
    repo = name; facts = f; branch = f ? f.branch : ''; there = !!(r && r.fileFound);
    $('rest').hidden = false;
    const list = $('facts');
    list.replaceChildren();
    const rows = f ? [
      ['Game', f.game], ['Console', f.console], ['Region', f.region], ['Version', f.version + (f.revision ? ` Rev ${f.revision}` : '')],
      ['Original program (SHA-1)', f.sha1], ['Default branch', f.branch], ['Progress', progress(f)], ['Licence', f.licence],
      ['Contribution guide', f.guide], ['AI help', policy[f.aiPolicy] || ''],
    ] : [];
    for (const [k, v] of rows) {
      const row = document.createElement('div'), dt = document.createElement('dt'), dd = document.createElement('dd');
      dt.textContent = k; dd.textContent = v || 'Not found';
      row.classList.toggle('missing', !v);
      row.append(dt, dd); list.append(row);
    }
    const found = rows.filter(([, v]) => v).length;
    $('read-lead').textContent = f ? `${found} of ${rows.length} facts, all from ${repo} itself. If one is wrong, correct it in the repository: we read it again before listing. A missing one does not stop you.`
      : 'We could not read the repository for you this time. That is fine: we read it again before listing. Fill in your answers below.';
    const o = r && r.outlook, status = r && r.status;
    $('outlook').textContent = status ? `Already sent in. ${status.title}: ${status.text}`
      : r && r.fileProblem ? `There is a ${FILE} already, but ${r.fileProblem}.`
      : !o ? '' : o.state === 'listed' ? 'The build files match the public template, so people could work on it soon after you agree.'
      : o.state === 'waiting' ? '' : o.reason;
    const details = $('outlook-details');
    details.replaceChildren(...(!status && o && o.details || []).map(t => { const li = document.createElement('li'); li.textContent = t; return li; }));
    details.hidden = !details.childElementCount;

    const versions = f && f.versions || [], select = $('version');
    $('version-field').hidden = versions.length < 2;
    select.replaceChildren(...versions.map(v => new Option(v, v, false, v === f.version)));
    if (!$('contact').value) $('contact').value = '';
    $('file-branch').textContent = branch || 'your default branch';
    refresh();
  }

  // ---------- 2. the file ----------

  const value = name => (terms.elements[name].value || '').trim();
  const lines = name => value(name).split('\n').map(s => s.trim()).filter(Boolean);
  const number = name => { const v = value(name); return /^\d{1,3}$/.test(v) ? Number(v) : NaN; };

  /** The file's text, and what is still missing before it can be used. */
  function build() {
    const todo = [], ai = value('acceptsAI'), yes = ai === 'yes';
    const file = { $schema: 'https://decompquest.com/decompquest.schema.json', schema: 1, repo: repo || 'owner/name', acceptsAI: yes, noGameFiles: $('noGameFiles').checked, contact: value('contact') || repo.split('/')[0] };
    const need = (ok, text) => { if (!ok) todo.push(text); };
    need(ai, 'Say whether you take AI-assisted pull requests.');
    need($('noGameFiles').checked, 'Confirm that the repository holds no game files.');
    if (yes) {
      need(/^[a-z0-9][a-z0-9-]{0,38}$/i.test(value('contact')), 'Name a GitHub account we can ask.');
      file.maxOpen = number('maxOpen'); file.batch = number('batch');
      need(file.maxOpen >= 0 && file.maxOpen <= 10, 'Open pull requests must be from 0 to 10.');
      need(file.batch >= 1 && file.batch <= 50, 'Functions in one pull request must be from 1 to 50.');
      if (!$('version-field').hidden) file.version = value('version');
      file.claim = value('claim');
      if (file.claim === 'issue') { file.claimTitle = value('claimTitle'); need(file.claimTitle.includes('{file}'), 'The issue title needs {file} in it.'); }
      for (const k of ['aiConditions', 'pullTitle', 'branchPrefix', 'targetBranch', 'extraCheck', 'progressUrl']) if (value(k)) file[k] = value(k);
      for (const k of ['doNotTouch', 'rules']) if (lines(k).length) file[k] = lines(k);
      need(!file.branchPrefix || /^[a-z][a-z0-9-]{0,19}\/$/.test(file.branchPrefix), 'The start of branch names must be one lowercase word and a slash, such as unit/.');
      need(!file.targetBranch || /^\w[\w./-]*$/.test(file.targetBranch) && !file.targetBranch.includes('..'), 'The branch name to send to does not look right.');
      need(!file.progressUrl || /^https:\/\/[^\s/]+/.test(file.progressUrl), 'The progress page must start with https://.');
      need(!file.doNotTouch || file.doNotTouch.length <= 30 && file.doNotTouch.every(p => /^\w[\w.*+/ -]{0,119}$/.test(p) && !p.includes('..')), 'Files to leave alone must be paths inside your repository, such as src/dolphin/.');
      need(!file.rules || file.rules.length <= 10 && file.rules.every(p => p.length <= 200), 'Up to 10 wishes for pull requests, each at most 200 characters.');
      need(!/[{}]/.test((file.pullTitle || '').replace(/\{(file|count)\}/g, '')), 'The pull request title can only use {file} and {count}.');
    }
    return { text: JSON.stringify(file, null, 2) + '\n', todo };
  }

  let last = [];
  function refresh() {
    const yes = value('acceptsAI') === 'yes';
    $('terms-more').hidden = !yes;
    $('ai-no').hidden = value('acceptsAI') !== 'no';
    $('claim-more').hidden = value('claim') !== 'issue';
    const { text, todo } = build();
    // Light up the lines that just changed, so people see which answer writes what.
    const rows = text.trimEnd().split('\n');
    $('file').replaceChildren(...rows.map(t => {
      const span = document.createElement('span');
      span.textContent = t;
      if (last.length && !last.includes(t)) span.className = 'fresh';
      return span;
    }));
    last = rows;
    $('todo').replaceChildren(...todo.map(t => { const li = document.createElement('li'); li.textContent = t; return li; }));
    const ready = !todo.length, create = $('create');
    // GitHub has no address that opens an existing file with new text in it, so then people copy it over.
    create.textContent = there ? 'Open the file on GitHub' : 'Create this file on GitHub';
    const path = repo.split('/').map(encodeURIComponent).join('/'), b = (branch || 'HEAD').split('/').map(encodeURIComponent).join('/');
    if (ready) create.href = there ? `https://github.com/${path}/edit/${b}/${FILE}` : `https://github.com/${path}/new/${b}?filename=${FILE}&value=${encodeURIComponent(text)}`;
    else create.removeAttribute('href');
    create.setAttribute('aria-disabled', String(!ready));
    $('copy').disabled = $('download').disabled = !ready;
    $('send').disabled = !yes;
  }
  terms.addEventListener('input', refresh);
  terms.addEventListener('change', refresh);
  terms.addEventListener('submit', e => e.preventDefault());

  $('copy').addEventListener('click', async () => {
    const text = build().text, b = $('copy');
    try { await navigator.clipboard.writeText(text); b.textContent = 'Copied'; } catch {
      getSelection().selectAllChildren($('file')); b.textContent = 'Press Ctrl+C';
    }
    setTimeout(() => { b.textContent = 'Copy'; }, 2500);
  });
  $('download').addEventListener('click', () => {
    const a = document.createElement('a');
    a.href = URL.createObjectURL(new Blob([build().text], { type: 'application/json' }));
    a.download = FILE;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  });

  // ---------- 3. tell us ----------

  $('send').addEventListener('click', async () => {
    const button = $('send'), sent = repo;
    button.disabled = true;
    say('send-message', 'Sending…');
    const r = await ask('/v1/projects', { repo: sent });
    button.disabled = false;
    if (sent !== repo) return;
    if (r.error) { say('send-message', r.error, true); return; }
    say('send-message', `Sent in. ${r.title}: ${r.text} `);
    const a = document.createElement('a');
    a.href = SERVICE + '/p/' + r.repo.split('/').map(encodeURIComponent).join('/');
    a.textContent = 'Follow it here';
    $('send-message').append(a);
  });

  const asked = new URLSearchParams(location.search).get('repo');
  if (asked) $('repo').value = asked.slice(0, 300);
})();
