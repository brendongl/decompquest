/* Runs the app's own demo (demo.js) on the website. The compiler and the byte check are the app's Go code, built
   for the browser; only the two calls demo.js makes to the app are answered here. Nothing is sent anywhere. */
'use strict';
const status = document.querySelector('#try-status');

// eslint-disable-next-line no-unused-vars -- demo.js calls this by name
async function api(path, body) {
  const answer = JSON.parse(path === 'api/demo' ? dqDemoLoad() : dqDemoCheck(body.piece, body.code));
  if (answer.fail) throw new Error(answer.fail); // answer.error is the compiler talking, demo.js shows it
  return answer;
}

DQ.actions.demodone = async () => { location.href = '../'; };
DQ.actions.demoreal = async () => { location.href = 'https://github.com/brendongl/decompquest#downloads'; };
document.addEventListener('click', e => {
  const button = e.target.closest('[data-act]');
  if (button && DQ.actions[button.dataset.act]) DQ.actions[button.dataset.act](button, e);
});

(async () => {
  try {
    const go = new Go();
    const file = await fetch('demo.wasm');
    if (!file.ok) throw new Error(String(file.status));
    const { instance } = await WebAssembly.instantiate(await file.arrayBuffer(), go.importObject);
    go.run(instance);
    await DQ.actions.demo();
    const ask = top => `<a class="btn ghost sm${top ? ' try-top' : ''}" href="https://discord.gg/2g5baCEQGQ">Tell us what confused you</a>`;
    document.querySelector('.demo-top [data-act=demodone]').insertAdjacentHTML('beforebegin', ask(true));
    document.querySelector('#dq-demo').insertAdjacentHTML('beforeend', `<div class="try-ask">${ask(false)}</div>`);
  } catch (err) {
    console.error(err);
    status.textContent = 'The demo could not start in this browser. It is also in the app, under “Try the demo”.';
  }
})();
