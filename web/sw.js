const CACHE = 'chat-shell-0.8.0-alpha.93d2578ec7076314';
const SHELL = ['/', '/dist/app.js', '/dist/app.css', '/vendor/katex/katex.mjs', '/manifest.webmanifest', '/icon-192.png', '/icon-512.png'];
self.addEventListener('install', event => {
  event.waitUntil(caches.open(CACHE).then(cache => cache.addAll(SHELL.map(path => new Request(path, { cache: 'reload' })))));
});
self.addEventListener('activate', event => {
  event.waitUntil(caches.keys().then(keys =>
    Promise.all(keys.filter(key => key.startsWith('chat-shell-') && key !== CACHE).map(key => caches.delete(key)))
  ).then(() => self.clients.claim()));
});
self.addEventListener('message', event => {
  if (event.data === 'apply-shell-update') event.waitUntil(self.skipWaiting());
});
self.addEventListener('fetch', event => {
  const request = event.request;
  const url = new URL(request.url);
  // Never store authenticated requests, API responses, or conversation history.
  if (request.method !== 'GET' || url.origin !== self.location.origin || request.headers.has('Authorization') || !SHELL.includes(url.pathname)) return;
  // An installed worker serves one complete shell. A newer worker waits until
  // open clients leave, so a live draft keeps its original JS and CSS together.
  event.respondWith(caches.open(CACHE).then(async cache =>
    (await cache.match(url.pathname)) || fetch(request)
  ));
});
