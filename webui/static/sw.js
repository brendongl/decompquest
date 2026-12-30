'use strict';

const CACHE = 'spare-cycles-shell-v22';
const SHELL = [
  './',
  'index.html',
  'app.css',
  'map.css',
  'fight.css',
  'pwa.js',
  'dq.js',
  'demo.css',
  'demo.js',
  'map.js',
  'fight.js',
  'scene.js',
  'handin.js',
  'report.js',
  'app.js',
  'qrcode.min.js',
  'manifest.json',
  'icon.svg',
  'logo.svg',
  'favicon.ico',
  'apple-touch-icon.png',
  'icon-maskable-512.png',
  'icon-192.png',
  'icon-512.png',
  'fonts/space-grotesk.woff2',
  'fonts/jetbrains-mono.woff2'
];

self.addEventListener('install', event => {
  event.waitUntil(caches.open(CACHE).then(cache => cache.addAll(SHELL.map(file => new Request(file, { cache: 'reload' })))).then(() => self.skipWaiting()));
});

self.addEventListener('activate', event => {
  event.waitUntil(caches.keys().then(async keys => {
    const old = keys.filter(key => key.startsWith('spare-cycles-shell-') && key !== CACHE);
    await Promise.all(old.map(key => caches.delete(key)));
    await self.clients.claim();
    if (!old.length) return; // first visit: the page is already the current one
    // After an app update, a page that is open still runs the previous version. Load it again. Not awaited:
    // the new page waits for this step to end.
    for (const page of await self.clients.matchAll({ type: 'window' })) page.navigate(page.url).catch(() => {});
  }));
});

self.addEventListener('fetch', event => {
  const req = event.request;
  if (req.method !== 'GET') return;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin || url.pathname.includes('/api/')) return;

  if (req.mode === 'navigate') {
    event.respondWith(fetch(req).catch(() => caches.match('index.html')));
    return;
  }
  // The running app always wins; the saved copy is only for when it cannot be reached.
  event.respondWith(fetch(req, { cache: 'no-cache' }).catch(async err => {
    const saved = await caches.match(req);
    if (saved) return saved;
    throw err;
  }));
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(clients => {
    const here = new URL(self.registration.scope);
    const open = clients.find(client => new URL(client.url).origin === here.origin);
    return open ? open.focus() : self.clients.openWindow(self.registration.scope);
  }));
});
