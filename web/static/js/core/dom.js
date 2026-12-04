/**
 * Centralized DOM, escaping, formatting, dialog confirm, and clipboard helpers.
 */

const VIET_FROM = 'àáạảãâầấậẩẫăằắặẳẵèéẹẻẽêềếệểễìíịỉĩòóọỏõôồốộổỗơờớợởỡùúụủũưừứựửữỳýỵỷỹđÀÁẠẢÃÂẦẤẬẨẪĂẰẮẶẲẴÈÉẸẺẼÊỀẾỆỂỄÌÍỊỈĨÒÓỌỎÕÔỒỐỘỔỖƠỜỚỢỞỠÙÚỤỦŨƯỪỨỰỬỮỲÝỴỶỸĐ';
const VIET_TO   = 'aaaaaaaaaaaaaaaaaeeeeeeeeeeeiiiiiooooooooooooooooouuuuuuuuuuuyyyyydAAAAAAAAAAAAAAAAAEEEEEEEEEEEIIIIIOOOOOOOOOOOOOOOOOUUUUUUUUUUUYYYYYD';

/** @param {unknown} s @returns {string} */
export function escapeHtml(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, ch => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[ch]));
}

/** @param {string} s @returns {string} */
export function cssEscape(s) {
  return String(s).replace(/[^a-zA-Z0-9_-]/g, '_');
}

/** @param {string} s @param {ParentNode} [root] */
export function qs(s, root = document) {
  return root.querySelector(s);
}

/** @param {string} s @param {ParentNode} [root] */
export function qsa(s, root = document) {
  return Array.from(root.querySelectorAll(s));
}

/**
 * Create a DOM element with attributes and children safely.
 * @param {string} tag
 * @param {Record<string, any>} [attrs]
 * @param {...(Node|string|null|undefined|false)} children
 * @returns {HTMLElement}
 */
export function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      if (v === undefined || v === null || v === false) continue;
      if (k === 'className') node.className = String(v);
      else if (k === 'dataset' && typeof v === 'object') Object.assign(node.dataset, v);
      else if (k.startsWith('on') && typeof v === 'function') node.addEventListener(k.slice(2).toLowerCase(), v);
      else if (v === true) node.setAttribute(k, '');
      else node.setAttribute(k, String(v));
    }
  }
  for (const ch of children.flat()) {
    if (ch === undefined || ch === null || ch === false) continue;
    node.append(ch instanceof Node ? ch : document.createTextNode(String(ch)));
  }
  return node;
}

/** Fold Vietnamese diacritics for case-insensitive search and hashtag generation. */
export function foldVietnamese(str) {
  let out = '';
  const src = String(str || '');
  for (let i = 0; i < src.length; i++) {
    const idx = VIET_FROM.indexOf(src[i]);
    out += idx >= 0 ? VIET_TO[idx] : src[i];
  }
  return out.normalize('NFD').replace(/[\u0300-\u036f]/g, '');
}

/** Format ISO/Date timestamp cleanly in local display (`YYYY-MM-DD HH:mm:ss` or `HH:mm:ss`). */
export function formatDateTime(ts, timeOnly = false) {
  if (!ts) return '—';
  const d = ts instanceof Date ? ts : new Date(ts);
  if (Number.isNaN(d.getTime())) return String(ts);
  const pad = n => String(n).padStart(2, '0');
  const hh = `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  if (timeOnly) return hh;
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hh}`;
}

export function setBusy(btn, busy, busyLabel) {
  if (!btn) return;
  if (busy) {
    btn.dataset.label = btn.dataset.label || btn.textContent || '';
    btn.disabled = true;
    btn.innerHTML = `<span class="spinner"></span>${escapeHtml(busyLabel || btn.dataset.label)}`;
  } else {
    btn.disabled = false;
    if (btn.dataset.label) btn.textContent = btn.dataset.label;
  }
}

export function showConfirm(title, message, opts = {}) {
  const dlg = document.getElementById('confirm-dialog');
  if (!dlg) return Promise.resolve(false);
  const tEl = document.getElementById('confirm-title');
  const mEl = document.getElementById('confirm-message');
  const okBtn = document.getElementById('confirm-ok');
  const cancelBtn = document.getElementById('confirm-cancel');
  if (tEl) tEl.textContent = title;
  if (mEl) mEl.textContent = message;
  okBtn.textContent = opts.okLabel || 'Xác nhận';
  okBtn.className = 'btn' + (opts.danger ? ' btn-danger' : '');
  dlg.showModal();
  okBtn.focus();
  return new Promise(resolve => {
    function cleanup(result) {
      okBtn.removeEventListener('click', onOk);
      cancelBtn.removeEventListener('click', onCancel);
      dlg.removeEventListener('cancel', onCancel);
      if (dlg.open) dlg.close();
      resolve(result);
    }
    function onOk() { cleanup(true); }
    function onCancel(ev) { if (ev) ev.preventDefault(); cleanup(false); }
    okBtn.addEventListener('click', onOk);
    cancelBtn.addEventListener('click', onCancel);
    dlg.addEventListener('cancel', onCancel);
  });
}

export async function copyText(text) {
  if (navigator.clipboard && window.isSecureContext) {
    await navigator.clipboard.writeText(String(text));
    return true;
  }
  const ta = document.createElement('textarea');
  ta.value = String(text);
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  const ok = document.execCommand('copy');
  ta.remove();
  return ok;
}
