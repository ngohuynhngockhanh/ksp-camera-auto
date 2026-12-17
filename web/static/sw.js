/* ksp-camera-auto Standalone PWA v2 Service Worker.
 * Security & Caching Invariants:
 * 1. Strict cache-version pruning on `activate` (deletes all older cache buckets).
 * 2. Network-first (pass-through, NEVER stored in Cache Storage) for `/api/*`.
 * 3. NEVER caches video/media streams, snapshots, SSE, WebSockets, login/logout,
 *    or any response bearing Authorization headers / sensitive query parameters.
 * 4. Strictly cookie / Authorization: Bearer auth — never query-string token auth,
 *    ZERO localStorage secret tokens.
 */
'use strict';

var CACHE_VERSION = 'kspcam-pwa-v2.0.0';
var STATIC_CACHE = CACHE_VERSION + '-static';

var APP_SHELL_ASSETS = [
  './',
  './index.html',
  './manifest.webmanifest',
  './css/tokens.css',
  './css/base.css',
  './css/shell.css',
  './css/components.css',
  './css/live-wall.css',
  './style.css',
  './ui-core.js',
  './app.js',
  './js/phase1-boot.js',
];

var STATIC_EXT_RE = /\.(?:css|js|mjs|svg|png|jpg|jpeg|webp|ico|woff2?|webmanifest)$/i;

var NEVER_CACHE_PATH_FRAGMENTS = [
  '/login',
  '/logout',
  '/mcp',
  '/api/live',
  '/api/playback',
  '/api/events/stream',
  '/api/events/snapshot',
  '/api/snapshot',
  '/api/network/traffic/stream',
  '/api/talk/',
  '/api/vms/',
  '/api/v1/bridge/',
  '/api/forensic/download',
  '/api/support/bundle',
  '/api/backup/',
];

var SENSITIVE_QUERY_KEYS = [
  'token',
  'access_token',
  'auth',
  'key',
  'api_key',
  'password',
  'pass',
  'secret',
];

function isSameOrigin(url) {
  return url.origin === self.location.origin;
}

function hasSensitiveQuery(url) {
  for (var i = 0; i < SENSITIVE_QUERY_KEYS.length; i++) {
    if (url.searchParams.has(SENSITIVE_QUERY_KEYS[i])) {
      return true;
    }
  }
  return false;
}

function isApiPath(pathname) {
  return pathname.indexOf('/api/') !== -1 || pathname === '/api';
}

function isNeverCachePath(pathname) {
  for (var i = 0; i < NEVER_CACHE_PATH_FRAGMENTS.length; i++) {
    if (pathname.indexOf(NEVER_CACHE_PATH_FRAGMENTS[i]) !== -1) {
      return true;
    }
  }
  return false;
}

function isMediaOrStreamRequest(req) {
  if (req.headers.has('Range')) return true;
  var accept = (req.headers.get('Accept') || '').toLowerCase();
  if (accept.indexOf('text/event-stream') !== -1) return true;
  if (accept.indexOf('multipart/x-mixed-replace') !== -1) return true;
  var dest = req.destination || '';
  if (dest === 'video' || dest === 'audio') return true;
  return false;
}

function responseAllowsCaching(res) {
  if (!res || !res.ok || res.status !== 200) return false;
  if (res.type !== 'basic' && res.type !== 'default') return false;
  if (res.redirected) return false;
  var cc = (res.headers.get('Cache-Control') || '').toLowerCase();
  if (cc.indexOf('no-store') !== -1 || cc.indexOf('private') !== -1) return false;
  var ct = (res.headers.get('Content-Type') || '').toLowerCase();
  if (ct.indexOf('text/event-stream') !== -1 || ct.indexOf('video/') === 0 || ct.indexOf('audio/') === 0 || ct.indexOf('multipart/') === 0) {
    return false;
  }
  return true;
}

function precacheShell() {
  return caches.open(STATIC_CACHE).then(function (cache) {
    return Promise.all(APP_SHELL_ASSETS.map(function (asset) {
      return fetch(asset, { credentials: 'same-origin', cache: 'no-cache' })
        .then(function (res) {
          if (responseAllowsCaching(res)) {
            return cache.put(asset, res.clone());
          }
          return null;
        })
        .catch(function () {
          return null;
        });
    }));
  });
}

function pruneOldCaches() {
  return caches.keys().then(function (keys) {
    return Promise.all(keys.map(function (key) {
      if (key.indexOf(CACHE_VERSION) !== 0) {
        return caches.delete(key);
      }
      return false;
    }));
  });
}

self.addEventListener('install', function (event) {
  event.waitUntil(
    precacheShell().then(function () {
      return self.skipWaiting();
    })
  );
});

self.addEventListener('activate', function (event) {
  event.waitUntil(
    pruneOldCaches().then(function () {
      return self.clients.claim();
    })
  );
});

self.addEventListener('message', function (event) {
  var data = event && event.data;
  if (!data || typeof data !== 'object') return;
  if (data.type === 'SKIP_WAITING') {
    self.skipWaiting();
  } else if (data.type === 'PURGE_CACHES') {
    event.waitUntil(
      caches.keys().then(function (keys) {
        return Promise.all(keys.map(function (k) { return caches.delete(k); }));
      })
    );
  }
});

self.addEventListener('fetch', function (event) {
  var req = event.request;
  if (!req || req.method !== 'GET') return;

  var url;
  try {
    url = new URL(req.url);
  } catch (_) {
    return;
  }

  if (!isSameOrigin(url)) return;

  // Strictly never intercept or cache video streams, SSE, auth endpoints, or requests carrying Authorization / sensitive query params.
  if (
    req.headers.has('Authorization') ||
    hasSensitiveQuery(url) ||
    isNeverCachePath(url.pathname) ||
    isMediaOrStreamRequest(req)
  ) {
    return;
  }

  // Network-first for /api/* — NEVER writes API responses or credentials into Cache Storage.
  if (isApiPath(url.pathname)) {
    event.respondWith(
      fetch(req).catch(function () {
        return new Response(
          JSON.stringify({ ok: false, offline: true, error: 'Mất kết nối tới máy chủ camera.' }),
          {
            status: 503,
            statusText: 'Service Unavailable',
            headers: {
              'Content-Type': 'application/json; charset=utf-8',
              'Cache-Control': 'no-store',
            },
          }
        );
      })
    );
    return;
  }

  // Network-first for HTML page navigations (falls back to cached shell when offline, never caches /login redirects).
  if (req.mode === 'navigate') {
    event.respondWith(
      fetch(req)
        .then(function (res) {
          if (responseAllowsCaching(res) && url.pathname.indexOf('/login') === -1) {
            var copy = res.clone();
            caches.open(STATIC_CACHE).then(function (cache) {
              cache.put(req, copy).catch(function () {});
            });
          }
          return res;
        })
        .catch(function () {
          return caches.match(req).then(function (cached) {
            if (cached) return cached;
            return caches.match('./index.html').then(function (fallback) {
              return fallback || new Response('Offline', { status: 503, headers: { 'Content-Type': 'text/plain; charset=utf-8' } });
            });
          });
        })
    );
    return;
  }

  // Stale-while-revalidate for static UI shell assets only.
  if (STATIC_EXT_RE.test(url.pathname)) {
    event.respondWith(
      caches.match(req).then(function (cached) {
        var netFetch = fetch(req)
          .then(function (res) {
            if (responseAllowsCaching(res)) {
              var copy = res.clone();
              caches.open(STATIC_CACHE).then(function (cache) {
                cache.put(req, copy).catch(function () {});
              });
            }
            return res;
          })
          .catch(function () {
            return cached || new Response('', { status: 504 });
          });
        return cached || netFetch;
      })
    );
  }
});
