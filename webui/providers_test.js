'use strict';

const assert = require('node:assert/strict');
const { test } = require('node:test');
const { readFileSync } = require('node:fs');
const vm = require('node:vm');

function wizard() {
  const app = {}, timers = [], requests = [];
  const page = {
    document: { addEventListener() {}, querySelector: id => id === '#app' ? app : null, querySelectorAll: () => [] },
    window: { addEventListener() {} },
    fetch: () => new Promise(() => {}), // Hold the initial dashboard refresh.
    setInterval() {},
    setTimeout: callback => timers.push(callback),
    request: path => new Promise(resolve => requests.push({ path, resolve })),
  };
  vm.runInNewContext(readFileSync('static/app.js', 'utf8') + `
    S = {canConfigure: true, config: {provider: 'codex'}};
    step = 2;
    api = request;
  `, page);
  return { app, timers, requests, poll: page.pollProvider, checkAgain: page.loadStepData };
}

test('browser sign-in remains visible and finishes after a timed-out status check', async () => {
  const { app, timers, requests, poll } = wizard();
  const first = poll(false);
  assert.equal(requests.length, 1);
  assert.equal(timers.length, 0, 'no overlapping poll during a slow probe');
  requests.shift().resolve({ codex: { note: 'Timed out' }, login: { provider: 'codex', running: true } });
  await first;
  assert.match(app.innerHTML, /Finish signing in/);
  assert.doesNotMatch(app.innerHTML, /Check again/);
  assert.equal(timers.length, 1);
  const next = timers.shift()();
  requests.shift().resolve({ codex: { loggedIn: true }, login: { provider: 'codex', done: true } });
  await next;
  assert.match(app.innerHTML, /Signed in/);
  assert.equal(timers.length, 0);
  assert.equal(requests.length, 0);
});

test('late install response cannot overwrite a newer timeout or start login', async () => {
  const { app, timers, requests, poll, checkAgain } = wizard();
  const old = poll(true);
  const recent = checkAgain();
  requests.pop().resolve({ codex: { note: 'Timed out' } });
  await recent;
  assert.match(app.innerHTML, /Check again/);
  requests.shift().resolve({ codex: { installed: true }, install: { codex: { done: true } } });
  await old;
  assert.match(app.innerHTML, /Check again/);
  assert.equal(requests.length, 0);
  assert.equal(timers.length, 0);
});

test('a probe that times out as login finishes gets one fresh check', async () => {
  const { app, timers, requests, poll } = wizard();
  const first = poll(false);
  const stale = { codex: { note: 'Timed out' }, login: { provider: 'codex', done: true } };
  requests.shift().resolve(stale);
  await first;
  const retry = timers.shift()();
  requests.shift().resolve(stale);
  await retry;
  assert.match(app.innerHTML, /Check again/);
  assert.equal(timers.length, 0);
});
