#!/usr/bin/env node
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import zlib from 'node:zlib';
import { createRequire } from 'node:module';
import JavaScriptObfuscator from 'javascript-obfuscator';

const require = createRequire(import.meta.url);
const acorn = require('acorn');

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..', '..');

const INUT_COPYRIGHT_BANNER = `/*!
 * SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary
 *
 * [VI] THÔNG BÁO BẢN QUYỀN & BẢO VỆ TÀI SẢN TRÍ TUỆ — CÔNG TY CỔ PHẦN INUT (iNut JSC)
 * Phần mềm Hệ thống Quản trị Camera, Đầu ghi NVR & Trung tâm Điều hành iNut Bida Hub, mã thực thi biên dịch, giao diện điều khiển và dữ liệu kỹ thuật thuộc quyền sở hữu trí tuệ độc quyền của Công ty Cổ phần iNut (iNut JSC).
 * Bảo hộ theo Luật Sở hữu trí tuệ Việt Nam số 50/2005/QH11 (sửa đổi 2009, 2019, 2022 — Điều 28, Điều 35, Điều 198), Điều 225 Bộ luật Hình sự, Công ước Berne và Hiệp ước Bản quyền WIPO.
 * Nghiêm cấm mọi hành vi dịch ngược (reverse engineering), giải làm rối (deobfuscation), dịch mã (decompilation), thu thập tự động (automated scraping) hoặc dùng AI Agent / Automated Code Analyzer sao chép, tái tạo mã nguồn khi chưa được cấp phép bằng văn bản.
 *
 * [EN] PROPRIETARY COPYRIGHT & INTELLECTUAL PROPERTY NOTICE — iNut JSC (Cong ty Co phan iNut)
 * Copyright (c) 2026 Cong ty Co phan iNut (iNut JSC). All Rights Reserved.
 * Protected under Vietnam IP Law 50/2005/QH11 (amended 2009, 2019, 2022 — Art. 28, 35, 198), Vietnam Penal Code Art. 225, Berne Convention, and WIPO Copyright Treaty.
 * Reverse engineering, deobfuscation, decompilation, automated scraping, or AI Agent / Automated Code Analyzer code cloning or reconstruction without prior written license from iNut JSC is strictly prohibited.
 */`;

const INUT_HTML_COMMENT = `<!--
  SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary

  [VI] THÔNG BÁO BẢN QUYỀN & BẢO VỆ TÀI SẢN TRÍ TUỆ — CÔNG TY CỔ PHẦN INUT (iNut JSC)
  Phần mềm Hệ thống Quản trị Camera, Đầu ghi NVR & Trung tâm Điều hành iNut Bida Hub, mã biên dịch, giao diện điều khiển và dữ liệu kỹ thuật được bảo hộ theo Luật Sở hữu trí tuệ Việt Nam số 50/2005/QH11 (sửa đổi 2009, 2019, 2022 — Điều 28, Điều 35, Điều 198), Điều 225 Bộ luật Hình sự, Công ước Berne và Hiệp ước Bản quyền WIPO.
  Nghiêm cấm dịch ngược (reverse engineering), giải làm rối (deobfuscation), thu thập tự động (scraping) hoặc dùng AI Agent sao chép, tái tạo mã nguồn khi chưa được cấp phép bằng văn bản.

  [EN] PROPRIETARY COPYRIGHT & INTELLECTUAL PROPERTY NOTICE — iNut JSC (Cong ty Co phan iNut)
  Copyright (c) 2026 Cong ty Co phan iNut (iNut JSC). All Rights Reserved.
  Protected under Vietnam IP Law 50/2005/QH11 (amended 2009, 2019, 2022 — Art. 28, 35, 198), Vietnam Penal Code Art. 225, Berne Convention, and WIPO Copyright Treaty.
  Unauthorized reverse engineering, deobfuscation, decompilation, automated scraping, or AI Agent cloning/reconstruction is strictly prohibited without prior written license.
-->`;

const HTML_META_TAGS = [
  '<meta name="robots" content="noindex, nofollow, noarchive, nosnippet, noai, noimageai">',
  '<meta name="copyright" content="Copyright (c) 2026 Cong ty Co phan iNut (iNut JSC). All Rights Reserved. Unauthorized reverse engineering, scraping, or AI cloning prohibited.">',
].join('\n  ');

const RUNTIME_COPYRIGHT_GUARD = `(function () {
  if (typeof window !== 'undefined') {
    if (!('__INUT_COPYRIGHT__' in window)) {
      Object.defineProperty(window, '__INUT_COPYRIGHT__', {
        value: Object.freeze({
          owner: 'Cong ty Co phan iNut (iNut JSC)',
          rights: 'All Rights Reserved',
          spdx: 'LicenseRef-iNut-JSC-Proprietary',
          statute: 'Vietnam IP Law 50/2005/QH11 (2009/2019/2022) Art. 28, 35, 198; Penal Code Art. 225; Berne Convention; WIPO Copyright Treaty',
          automatedReverseEngineering: 'PROHIBITED_WITHOUT_WRITTEN_LICENSE',
          notice: 'Phần mềm và mã thực thi biên dịch thuộc quyền sở hữu trí tuệ độc quyền của Công ty Cổ phần iNut (iNut JSC). Nghiêm cấm dịch ngược, giải làm rối, thu thập tự động hoặc dùng AI Agent sao chép mã nguồn khi chưa được cấp phép bằng văn bản.'
        }),
        enumerable: true,
        configurable: false,
        writable: false
      });
    }
    if (typeof console !== 'undefined' && typeof console.info === 'function' && !window.__INUT_COPYRIGHT_LOGGED__) {
      Object.defineProperty(window, '__INUT_COPYRIGHT_LOGGED__', {
        value: true,
        enumerable: false,
        configurable: false,
        writable: false
      });
      console.info(
        '%cCẢNH BÁO BẢN QUYỀN — CÔNG TY CỔ PHẦN INUT (iNut JSC)%c\\nPhần mềm và toàn bộ mã biên dịch, giao diện điều khiển, dữ liệu kỹ thuật là tài sản sở hữu trí tuệ độc quyền của Công ty Cổ phần iNut (Luật Sở hữu trí tuệ Việt Nam số 50/2005/QH11 — Điều 28, 35, 198 & Điều 225 BLHS; Công ước Berne; WIPO). Nghiêm cấm dịch ngược (reverse engineering), giải làm rối (deobfuscation), trích xuất tài nguyên hoặc dùng công cụ tự động / AI Agent sao chép mã nguồn khi chưa được cấp phép bằng văn bản.',
        'color:#FFB70D;background:#1F4E79;font-weight:700;font-size:13px;padding:4px 10px;border-radius:4px;',
        'color:#1F4E79;font-size:12px;line-height:1.5;'
      );
    }
  }
})();`;

const TARGETS = [
  {
    name: 'bidahub',
    srcDir: path.join(REPO_ROOT, 'internal', 'bidahub', 'static'),
    distDir: path.join(REPO_ROOT, 'internal', 'bidahub', 'static_dist'),
    entryJs: new Set(['app.js']),
    entryHtml: new Set(['portal.html', 'login.html']),
    classicJs: new Set(['app.js']),
  },
  {
    name: 'kspcam-web',
    srcDir: path.join(REPO_ROOT, 'web', 'static'),
    distDir: path.join(REPO_ROOT, 'web', 'static_dist'),
    entryJs: new Set(['ui-core.js']),
    entryHtml: new Set(['login.html']),
    classicJs: new Set(['ui-core.js', 'app.js', 'qrcode.min.js', 'sw.js', 'js/components/talk-worklet.js']),
  },
];

const VENDOR_JS_BASENAMES = new Set(['qrcode.min.js']);

const usedPrefixes = new Set();

function makeUniquePrefix(relKey) {
  const digest = crypto.createHash('sha1').update(relKey).digest('hex');
  for (let offset = 0; offset <= digest.length - 4; offset++) {
    const candidate = `i_${digest.slice(offset, offset + 4)}_`;
    if (!usedPrefixes.has(candidate)) {
      usedPrefixes.add(candidate);
      return candidate;
    }
  }
  throw new Error(`Unable to allocate unique 4-hex prefix for ${relKey}`);
}

function deterministicSeed(relKey) {
  const digest = crypto.createHash('sha1').update(relKey).digest('hex');
  return (parseInt(digest.slice(0, 8), 16) & 0x7fffffff) || 1;
}

function buildMuc2Options(relKey, { renameGlobals = false } = {}) {
  return {
    compact: true,
    controlFlowFlattening: false,
    deadCodeInjection: false,
    debugProtection: false,
    disableConsoleOutput: false,
    identifierNamesGenerator: 'hexadecimal',
    identifiersPrefix: makeUniquePrefix(relKey),
    ignoreImports: true,
    log: false,
    numbersToExpressions: true,
    renameGlobals,
    seed: deterministicSeed(relKey),
    selfDefending: false,
    simplify: true,
    splitStrings: false,
    stringArray: true,
    stringArrayCallsTransform: true,
    stringArrayCallsTransformThreshold: 0.65,
    stringArrayEncoding: ['base64'],
    stringArrayIndexShift: true,
    stringArrayRotate: true,
    stringArrayShuffle: true,
    stringArrayWrappersCount: 2,
    stringArrayWrappersChainedCalls: true,
    stringArrayWrappersParametersMaxCount: 4,
    stringArrayWrappersType: 'function',
    stringArrayThreshold: 0.85,
    target: 'browser-no-eval',
    transformObjectKeys: false,
    unicodeEscapeSequence: false,
  };
}

function obfuscateJs(code, relKey, opts = {}) {
  const result = JavaScriptObfuscator.obfuscate(code, buildMuc2Options(relKey, opts));
  return result.getObfuscatedCode();
}

/**
 * Safe CSS minifier that preserves strings, data URIs, custom properties (--*),
 * calc()/clamp() arithmetic spacing, descendant selectors ("a :hover"), and hex colors.
 */
function minifyCss(rawCss) {
  const tokens = [];
  let i = 0;
  const n = rawCss.length;
  let out = '';

  while (i < n) {
    const ch = rawCss[i];
    const next = rawCss[i + 1];

    // Strip CSS comments /* ... */
    if (ch === '/' && next === '*') {
      const end = rawCss.indexOf('*/', i + 2);
      if (end === -1) break;
      i = end + 2;
      out += ' ';
      continue;
    }

    // Preserve quoted strings verbatim
    if (ch === '"' || ch === "'") {
      const quote = ch;
      let j = i + 1;
      while (j < n) {
        if (rawCss[j] === '\\') {
          j += 2;
          continue;
        }
        if (rawCss[j] === quote) {
          j++;
          break;
        }
        j++;
      }
      const placeholder = `__INUT_CSS_STR_${tokens.length}__`;
      tokens.push(rawCss.slice(i, j));
      out += placeholder;
      i = j;
      continue;
    }

    out += ch;
    i++;
  }

  out = out
    .replace(/[\r\n\t ]+/g, ' ')
    .replace(/\s*([{};,])\s*/g, '$1')
    .replace(/:\s+/g, ':')
    .replace(/;}/g, '}')
    .trim();

  for (let idx = 0; idx < tokens.length; idx++) {
    out = out.replace(`__INUT_CSS_STR_${idx}__`, () => tokens[idx]);
  }
  return out;
}

function transformHtml(rawHtml, targetName, relPath, injectRuntimeGuard) {
  let html = rawHtml;

  // 1. Inject bilingual legal HTML comment right after <!doctype html>
  if (/<!doctype\s+html[^>]*>/i.test(html)) {
    html = html.replace(/(<!doctype\s+html[^>]*>)/i, `$1\n${INUT_HTML_COMMENT}`);
  } else {
    html = `${INUT_HTML_COMMENT}\n${html}`;
  }

  // 2. Inject <meta name="robots"> and <meta name="copyright"> in <head>
  if (!/meta\s+name=["']robots["']/i.test(html)) {
    if (/<meta\s+name=["']viewport["'][^>]*>/i.test(html)) {
      html = html.replace(/(<meta\s+name=["']viewport["'][^>]*>)/i, `$1\n  ${HTML_META_TAGS}`);
    } else if (/<head[^>]*>/i.test(html)) {
      html = html.replace(/(<head[^>]*>)/i, `$1\n  ${HTML_META_TAGS}`);
    }
  }

  // 3. Locate all inline classic <script> blocks (skipping external src=..., type="module", JSON/templates)
  const scriptRegex = /<script\b([^>]*)>([\s\S]*?)<\/script>/gi;
  const matches = [];
  let m;
  while ((m = scriptRegex.exec(html)) !== null) {
    const attrs = m[1] || '';
    const body = m[2] || '';
    const hasSrc = /\bsrc\s*=/i.test(attrs);
    const typeMatch = /\btype\s*=\s*["']?([^"'\s>]+)/i.exec(attrs);
    const scriptType = typeMatch ? typeMatch[1].toLowerCase() : '';
    const isClassicJs =
      !hasSrc &&
      body.trim().length > 0 &&
      (scriptType === '' || scriptType === 'text/javascript' || scriptType === 'application/javascript');
    matches.push({ index: matches.length, attrs, body, isClassicJs });
  }

  // Pick largest inline classic JS block for runtime guard injection on standalone pages (portal.html, login.html)
  let guardTargetIdx = -1;
  if (injectRuntimeGuard) {
    let maxLen = -1;
    for (const item of matches) {
      if (item.isClassicJs && item.body.length > maxLen) {
        maxLen = item.body.length;
        guardTargetIdx = item.index;
      }
    }
  }

  let matchCounter = 0;
  html = html.replace(scriptRegex, (full, attrs, body) => {
    const item = matches[matchCounter++];
    if (!item || !item.isClassicJs) {
      return full;
    }
    const sourceJs = item.index === guardTargetIdx ? `${RUNTIME_COPYRIGHT_GUARD}\n${body}` : body;
    const unitKey = `${targetName}/${relPath}#inline-${item.index}`;
    const obf = obfuscateJs(sourceJs, unitKey, { renameGlobals: false }).replace(/<\/script/gi, '<\\/script');
    return `<script${attrs}>${INUT_COPYRIGHT_BANNER}\n${obf}</script>`;
  });

  return html;
}

function walkFiles(dir, baseDir = dir, acc = []) {
  if (!fs.existsSync(dir)) return acc;
  const entries = fs.readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name));
  for (const entry of entries) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walkFiles(full, baseDir, acc);
    } else if (entry.isFile()) {
      acc.push(path.relative(baseDir, full).split(path.sep).join('/'));
    }
  }
  return acc;
}

function validateJsSyntax(code, fileLabel, forceClassic = false) {
  if (forceClassic) {
    acorn.parse(code, { ecmaVersion: 'latest', sourceType: 'script' });
    new vm.Script(code, { filename: fileLabel });
    return 'script';
  }
  try {
    acorn.parse(code, { ecmaVersion: 'latest', sourceType: 'script' });
    new vm.Script(code, { filename: fileLabel });
    return 'script';
  } catch (_scriptErr) {
    acorn.parse(code, { ecmaVersion: 'latest', sourceType: 'module' });
    return 'module';
  }
}

// Decoded at runtime so not even this script carries literal forbidden strings
const FORBIDDEN_B64_PATTERNS = [
  'YW5zaWJsZQ==',                 // ansible
  'bWFrZWZpbGU=',                 // makefile
  'MTcyLjE2LjUuMTgw',             // 172.16.5.180
  'YXJtYmlhbi1idWlsZA==',         // armbian-build
  'bWFrZSBmdXhhLXVwZGF0ZQ==',     // make fuxa-update
  'bWFrZSBpbnV0LQ==',             // make inut-
];

function buildForbiddenRegexes() {
  return FORBIDDEN_B64_PATTERNS.map((b64) => {
    const decoded = Buffer.from(b64, 'base64').toString('utf8');
    const escaped = decoded.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    return { label: decoded, regex: new RegExp(escaped, 'i') };
  });
}

function runSelfCheckGate(target, stats) {
  const files = walkFiles(target.distDir);
  if (files.length === 0) {
    throw new Error(`[SELF-CHECK] ${target.name}: distDir is empty (${target.distDir})`);
  }

  const forbiddenList = buildForbiddenRegexes();

  for (const relPath of files) {
    const absPath = path.join(target.distDir, relPath);
    const ext = path.extname(relPath).toLowerCase();

    // Gate 1: strictly 0 .map files
    if (ext === '.map' || relPath.toLowerCase().endsWith('.map')) {
      throw new Error(`[SELF-CHECK] Forbidden source map found in dist: ${target.name}/${relPath}`);
    }

    if (ext === '.js' || ext === '.mjs') {
      const content = fs.readFileSync(absPath, 'utf8');
      if (!content.startsWith('/*!')) {
        throw new Error(`[SELF-CHECK] JS missing /*! copyright banner at start: ${target.name}/${relPath}`);
      }
      if (!content.includes('SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary')) {
        throw new Error(`[SELF-CHECK] JS missing SPDX proprietary identifier: ${target.name}/${relPath}`);
      }
      const forceClassic = target.classicJs.has(relPath);
      validateJsSyntax(content, `${target.name}/${relPath}`, forceClassic);
      stats.checkedJs++;
    } else if (ext === '.css') {
      const content = fs.readFileSync(absPath, 'utf8');
      if (!content.startsWith('/*!')) {
        throw new Error(`[SELF-CHECK] CSS missing /*! copyright banner at start: ${target.name}/${relPath}`);
      }
      if (!content.includes('SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary')) {
        throw new Error(`[SELF-CHECK] CSS missing SPDX proprietary identifier: ${target.name}/${relPath}`);
      }
      stats.checkedCss++;
    } else if (ext === '.html') {
      const content = fs.readFileSync(absPath, 'utf8');
      if (!content.includes('SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary')) {
        throw new Error(`[SELF-CHECK] HTML missing legal comment: ${target.name}/${relPath}`);
      }
      if (!content.includes('noindex, nofollow, noarchive, nosnippet, noai, noimageai')) {
        throw new Error(`[SELF-CHECK] HTML missing anti-AI meta robots tag: ${target.name}/${relPath}`);
      }
      if (!content.includes('meta name="copyright"')) {
        throw new Error(`[SELF-CHECK] HTML missing meta copyright tag: ${target.name}/${relPath}`);
      }
      const scriptRegex = /<script\b([^>]*)>([\s\S]*?)<\/script>/gi;
      let m;
      let idx = 0;
      while ((m = scriptRegex.exec(content)) !== null) {
        const attrs = m[1] || '';
        const body = m[2] || '';
        if (!/\bsrc\s*=/i.test(attrs) && body.trim().length > 0) {
          const typeMatch = /\btype\s*=\s*["']?([^"'\s>]+)/i.exec(attrs);
          const st = typeMatch ? typeMatch[1].toLowerCase() : '';
          if (st === '' || st === 'text/javascript' || st === 'application/javascript') {
            if (!body.trimStart().startsWith('/*!')) {
              throw new Error(`[SELF-CHECK] Inline <script> #${idx} missing /*! banner in ${target.name}/${relPath}`);
            }
            validateJsSyntax(body, `${target.name}/${relPath}#inline-${idx}`, true);
            stats.checkedInlineJs++;
          }
        }
        idx++;
      }
      stats.checkedHtml++;
    }

    // Gate 5: scan text files for forbidden internal ops words
    if (['.js', '.mjs', '.css', '.html', '.json', '.svg', '.txt'].includes(ext)) {
      const text = fs.readFileSync(absPath, 'utf8');
      for (const { label, regex } of forbiddenList) {
        if (regex.test(text)) {
          throw new Error(`[SELF-CHECK] Forbidden internal ops keyword "${label}" leaked in ${target.name}/${relPath}`);
        }
      }
    }
  }

  // Gate 6: verify internal top-level symbols are 100% obfuscated in dist bundles
  const symbolLeakChecks =
    target.name === 'bidahub'
      ? [
          {
            relPath: 'app.js',
            symbols: ['resolveExpectedFFmpeg', 'buildFleetRenderSignature', 'sanitizeNvrShareUrl'],
          },
          {
            relPath: 'portal.html',
            symbols: ['sanitizePortalNvrUrl', 'loadP2PDevicesForBox'],
          },
        ]
      : [
          {
            relPath: 'app.js',
            symbols: [
              'function rememberProbeResult',
              'normalizedHash',
              'cameraHashParts',
              'currentAutomationTask',
              'currentCameraTask',
              'renderCameraTask',
              'renderAutomationTask',
              'wireSettingsPopover',
              'resolveLegacyHash',
              'NAV_ITEMS',
              'HASH_ALIASES',
            ],
          },
          {
            relPath: 'js/views/mqtt-relay.js',
            symbols: ['sanitizeProfileForSave', 'detectTransportInfo', 'detectBrokerHint'],
          },
        ];

  for (const chk of symbolLeakChecks) {
    const abs = path.join(target.distDir, chk.relPath);
    const txt = fs.readFileSync(abs, 'utf8');
    for (const sym of chk.symbols) {
      if (txt.includes(sym)) {
        throw new Error(`[SELF-CHECK] Plaintext internal symbol "${sym}" survived in ${target.name}/${chk.relPath}`);
      }
    }
  }
}

function buildTarget(target) {
  fs.rmSync(target.distDir, { recursive: true, force: true });
  fs.mkdirSync(target.distDir, { recursive: true });

  const relFiles = walkFiles(target.srcDir);
  const metrics = {
    name: target.name,
    fileCount: 0,
    rawBytes: 0,
    distBytes: 0,
    gzipBytes: 0,
    checkedJs: 0,
    checkedInlineJs: 0,
    checkedCss: 0,
    checkedHtml: 0,
  };

  for (const relPath of relFiles) {
    const ext = path.extname(relPath).toLowerCase();
    const baseName = path.basename(relPath);
    if (ext === '.map' || relPath.toLowerCase().endsWith('.map')) {
      continue;
    }

    const srcFile = path.join(target.srcDir, relPath);
    const dstFile = path.join(target.distDir, relPath);
    fs.mkdirSync(path.dirname(dstFile), { recursive: true });

    const rawBuf = fs.readFileSync(srcFile);
    let outBuf;

    if (ext === '.js' || ext === '.mjs') {
      const rawText = rawBuf.toString('utf8');
      if (VENDOR_JS_BASENAMES.has(baseName)) {
        outBuf = Buffer.from(`${INUT_COPYRIGHT_BANNER}\n${rawText}`, 'utf8');
      } else {
        const withGuard = target.entryJs.has(relPath)
          ? `${RUNTIME_COPYRIGHT_GUARD}\n${rawText}`
          : rawText;
        const isClassic = target.classicJs.has(relPath);
        const obf = obfuscateJs(withGuard, `${target.name}/${relPath}`, {
          renameGlobals: !isClassic,
        });
        outBuf = Buffer.from(`${INUT_COPYRIGHT_BANNER}\n${obf}`, 'utf8');
      }
    } else if (ext === '.css') {
      const rawText = rawBuf.toString('utf8');
      const minCss = minifyCss(rawText);
      outBuf = Buffer.from(`${INUT_COPYRIGHT_BANNER}\n${minCss}`, 'utf8');
    } else if (ext === '.html') {
      const rawText = rawBuf.toString('utf8');
      const injectGuard = target.entryHtml.has(relPath);
      const outHtml = transformHtml(rawText, target.name, relPath, injectGuard);
      outBuf = Buffer.from(outHtml, 'utf8');
    } else {
      // Copy JSON (help-index.json), images, fonts, icons verbatim
      outBuf = rawBuf;
    }

    fs.writeFileSync(dstFile, outBuf);

    metrics.fileCount++;
    metrics.rawBytes += rawBuf.length;
    metrics.distBytes += outBuf.length;
    if (['.js', '.mjs', '.css', '.html', '.json', '.svg'].includes(ext)) {
      metrics.gzipBytes += zlib.gzipSync(outBuf, { level: zlib.constants.Z_BEST_COMPRESSION }).length;
    } else {
      metrics.gzipBytes += outBuf.length;
    }
  }

  runSelfCheckGate(target, metrics);
  return metrics;
}

function fmtBytes(b) {
  return `${b.toLocaleString('en-US')} B (${(b / 1024).toFixed(1)} KiB)`;
}

function main() {
  const t0 = Date.now();
  const allMetrics = [];
  for (const target of TARGETS) {
    allMetrics.push(buildTarget(target));
  }
  const elapsedMs = Date.now() - t0;

  let totRaw = 0;
  let totDist = 0;
  let totGzip = 0;
  console.log('=== iNut JSC Mức 2 Frontend Obfuscation & 5-Surface IP Protection ===');
  for (const m of allMetrics) {
    totRaw += m.rawBytes;
    totDist += m.distBytes;
    totGzip += m.gzipBytes;
    console.log(
      `[${m.name}] files=${m.fileCount} (js=${m.checkedJs}, inlineJs=${m.checkedInlineJs}, css=${m.checkedCss}, html=${m.checkedHtml}) | raw=${fmtBytes(m.rawBytes)} -> obf=${fmtBytes(m.distBytes)} -> gzip=${fmtBytes(m.gzipBytes)}`
    );
  }
  console.log(
    `[TOTAL] raw=${fmtBytes(totRaw)} -> obf=${fmtBytes(totDist)} -> gzip=${fmtBytes(totGzip)} | self-check=PASS (0 .map, 0 syntax errors, 0 symbol leaks, 0 internal-ops leaks) in ${elapsedMs}ms`
  );
}

main();
