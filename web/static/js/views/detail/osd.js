/**
 * Camera Detail — Tên & OSD tab (#ce-panel-osd).
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';

const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);
let ctx = null;

function setMsg(text, cls) {
  const el = $('ce-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

export function reset() {
  setMsg('');
  if ($('ce-name')) $('ce-name').value = '';
  if ($('ce-osd-fields')) $('ce-osd-fields').innerHTML = '';
  if ($('ce-osd-hint')) $('ce-osd-hint').textContent = '';
}

export async function load(tile) {
  if (!tile) return;
  const nameInput = $('ce-name');
  const osdFields = $('ce-osd-fields');
  const osdHint = $('ce-osd-hint');
  if (!nameInput || !osdFields || !osdHint) return;
  nameInput.value = '';
  osdFields.innerHTML = '';
  osdHint.textContent = '';
  setMsg('Đang tải...');
  try {
    const info = await api.get('api/channel-info', {
      id: tile.camId, channel: tile.channel, timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    nameInput.value = info.name || '';
    if (info.osdSupported) {
      const lines = (info.osdLines && info.osdLines.length) ? info.osdLines : ['', '', '', ''];
      const osdEnabled = info.osdEnabled || [];
      osdFields.innerHTML = lines.map((line, i) => {
        const on = i < osdEnabled.length ? osdEnabled[i] : !!line;
        return `<div class="field field-sm ce-osd-row">
          <label for="ce-osd-line-${i}">Dòng OSD ${i + 1}</label>
          <div class="ce-osd-controls">
            <input class="ce-osd-line" id="ce-osd-line-${i}" value="${escapeHtml(line || '')}">
            <label class="checkbox-row" title="Hiện trên hình">
              <input type="checkbox" class="ce-osd-enable" ${on ? 'checked' : ''}><span class="muted">Hiện</span>
            </label>
          </div>
        </div>`;
      }).join('');
    } else {
      osdHint.textContent = 'Camera này không hỗ trợ (hoặc chưa xác minh) chỉnh OSD qua API — xem docs/GOTCHAS.md.';
    }
    setMsg('');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setMsg('Lỗi tải: ' + e.message, 'err');
  }
}

async function onSave() {
  const tile = ctx && ctx.tile;
  if (!tile) return;
  const btn = $('ce-save');
  const name = $('ce-name').value;
  const lines = Array.from(document.querySelectorAll('.ce-osd-line')).map(el => el.value);
  const enabled = Array.from(document.querySelectorAll('.ce-osd-enable')).map(el => el.checked);
  setBusy(btn, true, 'Đang lưu...');
  setMsg('');
  try {
    const timeoutSeconds = store.timeoutSec();
    await api.post('api/channel-name', { id: tile.camId, channel: tile.channel, name, timeoutSeconds });
    if (lines.length) {
      const res = await api.post('api/osd', { id: tile.camId, channel: tile.channel, lines, enabled, timeoutSeconds });
      setMsg(`Đã lưu tên. OSD: áp dụng ${res.appliedLines}/${lines.length} dòng.`, 'ok');
    } else {
      setMsg('Đã lưu tên.', 'ok');
    }
    showToast('Đã lưu xuống camera.', 'ok');
    const cache = bridge().getProbeCache?.();
    if (cache) delete cache[tile.camId];
  } catch (e) {
    setMsg('Lỗi: ' + e.message, 'err');
    showToast('Lỗi lưu: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
  $('ce-save')?.addEventListener('click', onSave);
}
