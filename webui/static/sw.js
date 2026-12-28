'use strict';

const CACHE = 'spare-cycles-shell-v19';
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
  event.waitUntil(caches.open(CACHE).then(cache => cache.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', event => {
  event.waitUntil(caches.keys()
    .then(keys => Promise.all(keys.filter(key => key.startsWith('spare-cycles-shell-') && key !== CACHE).map(key => caches.delete(key))))
    .then(() => self.clients.claim()));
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
  event.respondWith(caches.match(req).then(cached => cached || fetch(req)));
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(clients => {
    const here = new URL(self.registration.scope);
    const open = clients.find(client => new URL(client.url).origin === here.origin);
    return open ? open.focus() : self.clients.openWindow(self.registration.scope);
  }));
});
