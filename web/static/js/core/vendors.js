/**
 * Shared vendor registry for the kspcam Web UI (single source of truth).
 *
 * All 10 supported vendors with display label, default management port,
 * maximum PTZ preset index and a short Vietnamese operator hint. Views import
 * these helpers instead of re-declaring per-file vendor maps so badges,
 * dropdowns, default ports and detail-tab gating stay consistent.
 */

export const VENDORS = [
  {
    id: 'dahua',
    label: 'Dahua / KBVision / Imou',
    short: 'Dahua / KB',
    port: 37777,
    maxPreset: 300,
    hint: 'Dahua/KBVision/Imou dùng giao thức DVRIP cổng 37777.',
  },
  {
    id: 'hikvision',
    label: 'Hikvision / EZVIZ',
    short: 'Hikvision',
    port: 8000,
    maxPreset: 256,
    hint: 'Hikvision/EZVIZ dùng cổng SDK 8000 (ISAPI qua cổng 80).',
  },
  {
    id: 'tiandy',
    label: 'Tiandy (Dual-Auth :80 / :8081)',
    short: 'Tiandy',
    port: 80,
    maxPreset: 256,
    hint: 'Tiandy dùng HTTP cổng 80 (Digest hoặc SessionCheck/Logon); đầu ghi đời cũ tự chuyển sang :8081.',
  },
  {
    id: 'raysharp',
    label: 'Raysharp / Advantech / Lorex (AI)',
    short: 'Raysharp',
    port: 80,
    maxPreset: 255,
    hint: 'Raysharp/Advantech/Lorex/Swann dùng HTTP JSON API cổng 80.',
  },
  {
    id: 'xiongmai',
    label: 'Xiongmai / XMEye / iCSee',
    short: 'Xiongmai',
    port: 34567,
    maxPreset: 255,
    hint: 'Xiongmai/XMEye dùng Sofia cổng 34567 (CGI qua cổng 80).',
  },
  {
    id: 'tvt',
    label: 'TVT / Secuvision (NVMS-9000)',
    short: 'TVT',
    port: 80,
    maxPreset: 255,
    hint: 'TVT/Secuvision dùng NVMS-9000 XML và ONVIF cổng 80.',
  },
  {
    id: 'seetong',
    label: 'Seetong / Topsee (TCP 8091)',
    short: 'Seetong',
    port: 8091,
    maxPreset: 255,
    hint: 'Seetong/Topsee dùng TCP cổng 8091.',
  },
  {
    id: 'uniview',
    label: 'Uniview / Uniarch (LAPI)',
    short: 'Uniview',
    port: 80,
    maxPreset: 255,
    hint: 'Uniview/Uniarch dùng LAPI cổng 80 (Digest); camera IPC là kênh 0, đầu ghi NVR kênh 1..N tự nhận.',
  },
  {
    id: 'tplink',
    label: 'TP-Link VIGI / Tapo',
    short: 'TP-Link',
    port: 443,
    maxPreset: 255,
    hint: 'TP-Link VIGI/Tapo dùng HTTPS cổng 443, tự dự phòng ONVIF cổng 2020.',
  },
  {
    id: 'onvif',
    label: 'ONVIF Đa Hãng (Longse / HeroSpeed / Vantech / OEM)',
    short: 'ONVIF',
    port: 80,
    maxPreset: 255,
    hint: 'ONVIF đa hãng dùng cổng 80 cho Longse/HeroSpeed/Vantech/Questek và camera OEM.',
  },
];

const BY_ID = new Map(VENDORS.map(v => [v.id, v]));

/** Vendor ids in display order. */
export const VENDOR_IDS = VENDORS.map(v => v.id);

/** Wave 1 pure-Go vendors that share the generic iVMS/SmartPSS config suite. */
export const SUITE_VENDORS = new Set(['tiandy', 'raysharp', 'uniview', 'tplink', 'onvif']);

export function normVendor(vendor) {
  return String(vendor == null ? '' : vendor).trim().toLowerCase();
}

export function vendorMeta(vendor) {
  return BY_ID.get(normVendor(vendor)) || null;
}

export function isKnownVendor(vendor) {
  return BY_ID.has(normVendor(vendor));
}

/** Full display label, e.g. "TP-Link VIGI / Tapo"; falls back to the raw id. */
export function vendorLabel(vendor) {
  const m = vendorMeta(vendor);
  return m ? m.label : String(vendor || '');
}

/** Compact label used on badges/pills, e.g. "TP-Link". */
export function vendorShortLabel(vendor) {
  const m = vendorMeta(vendor);
  return m ? m.short : String(vendor || '');
}

/** Default management port for a vendor (37777 for unknown, matching legacy behaviour). */
export function defaultPortForVendor(vendor) {
  const m = vendorMeta(vendor);
  return m ? m.port : 37777;
}

/** Set of every default port as strings, so auto-fill can tell user-typed ports apart. */
export const KNOWN_DEFAULT_PORTS = new Set(VENDORS.map(v => String(v.port)));

export function maxPresetForVendor(vendor) {
  const m = vendorMeta(vendor);
  return m ? m.maxPreset : 32;
}

export function vendorHint(vendor) {
  const m = vendorMeta(vendor);
  return m ? m.hint : '';
}

/** CSS-safe badge class suffix ("vendor-<id>"); unknown vendors get "vendor-unknown". */
export function vendorBadgeClass(vendor) {
  const v = normVendor(vendor);
  return BY_ID.has(v) ? `vendor-${v}` : 'vendor-unknown';
}

export function isSuiteVendor(vendor) {
  return SUITE_VENDORS.has(normVendor(vendor));
}

/**
 * True when an API error means "the camera denied / does not implement this"
 * (HTTP 403 authority or HTTP 501 unsupported). Detail tabs render a calm
 * degraded-mode banner for these instead of a red error.
 */
export function isDegradedErr(err) {
  const status = Number(err?.status || 0);
  if (status === 403 || status === 501) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return (
    m.includes('403') ||
    m.includes('501') ||
    m.includes('forbidden') ||
    m.includes('authority') ||
    m.includes('lacks required privileges') ||
    m.includes('not implemented') ||
    m.includes('unsupported') ||
    m.includes('không hỗ trợ') ||
    m.includes('không đủ quyền')
  );
}

/** HTTP 403-like (authority denied) vs 501-like (unsupported). */
export function isAuthorityErr(err) {
  if (Number(err?.status || 0) === 403) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return m.includes('403') || m.includes('forbidden') || m.includes('authority') ||
    m.includes('lacks required privileges') || m.includes('không đủ quyền');
}

/**
 * Degraded-mode banner HTML (static strings only — callers pass trusted text).
 * kind: 'authority' (403) | 'unsupported' (501).
 */
export function degradedBannerHtml(title, kind, testid) {
  const icon = kind === 'authority' ? '🔒' : 'ℹ️';
  const body = kind === 'authority'
    ? 'Tài khoản hiện tại không đủ quyền quản trị cho mục này trên thiết bị (HTTP 403).'
    : 'Thiết bị/firmware này không hỗ trợ mục này (HTTP 501) — các mục khác vẫn dùng bình thường.';
  const tid = testid ? ` data-testid="${testid}"` : '';
  return `<div class="ivms-warn-banner"${tid}><span aria-hidden="true">${icon}</span><div><b>${title}:</b> ${body}</div></div>`;
}
