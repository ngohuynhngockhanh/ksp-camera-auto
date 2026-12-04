/**
 * RedBida 1-Click Onboarding Preset Generator, Live Canvas Preview & Gradient Swatches.
 */
import { escapeHtml } from '../../core/dom.js';
import {
  redbidaState,
  redbidaHooks,
  getEffectiveValue,
  generateSmartHashtags,
  redbidaMeta,
  redbidaValueText,
  redbidaSetMessage,
  redbidaUpdateMetrics,
} from './hub.js';

export function redbidaUpdateLiveCanvas(title, bg, logoUrl, slogan, hashtagsStr) {
  const preview = document.getElementById('redbida-preset-bg-preview');
  if (!preview) return;

  if (bg) {
    preview.style.background = bg.replace(/[;\s]+$/, '').trim();
  }

  const effTitle = title || document.getElementById('redbida-preset-title')?.value || getEffectiveValue('ui_title') || 'CX King Luxury';
  const titleEl = document.getElementById('redbida-canvas-title') || preview.querySelector('.redbida-preview-title');
  if (titleEl) titleEl.textContent = effTitle;

  const effSlogan = slogan || getEffectiveValue('logo_header_text') || 'Billiard Live - Tải clip bàn bida và livestream';
  const subEl = document.getElementById('redbida-canvas-sub') || preview.querySelector('.redbida-preview-sub');
  if (subEl) subEl.textContent = effSlogan;

  const effLogo = logoUrl || getEffectiveValue('logo_header') || 'logo.png';
  const logoEl = document.getElementById('redbida-canvas-logo') || preview.querySelector('.redbida-canvas-logo-img');
  if (logoEl && effLogo) logoEl.src = effLogo;

  const effHashtags = hashtagsStr || generateSmartHashtags(effTitle);
  const tags = effHashtags.split(/\s+/).filter(Boolean);

  const hashtagsWrap = document.getElementById('redbida-canvas-hashtags');
  if (hashtagsWrap) {
    hashtagsWrap.innerHTML = tags.map(t => `<span class="badge" style="background:rgba(255,255,255,0.18);backdrop-filter:blur(4px);color:#fff;font-size:0.7rem;font-weight:600;">${escapeHtml(t)}</span>`).join('');
  }

  const presetHashtags = document.getElementById('redbida-preset-hashtags-preview');
  if (presetHashtags) {
    presetHashtags.innerHTML = tags.map(t => `<span class="badge redbida-hashtag-badge">${escapeHtml(t)}</span>`).join(' ');
  }

  const tabsWrap = document.getElementById('redbida-canvas-tabs');
  if (tabsWrap && !tabsWrap.children.length) {
    let tabsHtml = '';
    for (let i = 1; i <= 20; i++) {
      const pad = String(i).padStart(2, '0');
      tabsHtml += `<button type="button" class="redbida-tab-sim-item ${i === 1 ? 'active' : ''}" data-sim-tab="C${pad}">Bàn ${pad}</button>`;
    }
    tabsWrap.innerHTML = tabsHtml;
    tabsWrap.querySelectorAll('.redbida-tab-sim-item').forEach(btn => {
      btn.addEventListener('click', () => {
        tabsWrap.querySelectorAll('.redbida-tab-sim-item').forEach(b => b.classList.remove('active'));
        btn.classList.add('active');
        redbidaHooks.select20Tab?.(btn.dataset.simTab);
      });
    });
  }
}

export function redbidaUpdatePresetPreview(title, bg) {
  redbidaUpdateLiveCanvas(title, bg);
}

export function redbidaRenderPresetDiff(changes) {
  const diffEl = document.getElementById('redbida-preset-diff');
  if (!diffEl) return;

  const entries = Object.entries(changes);
  const rowsHtml = entries.map(([key, val]) => {
    let displayVal = redbidaValueText(val);
    if (typeof val === 'string' && val.length > 80) {
      displayVal = val.slice(0, 77) + '…';
    }
    const meta = redbidaMeta(key);
    const riskBadge = meta ? `<span class="badge redbida-risk-${escapeHtml(meta.risk)}">${escapeHtml(meta.risk)}</span>` : '';
    return `<tr>
      <td><code>${escapeHtml(key)}</code></td>
      <td>${riskBadge}</td>
      <td><code class="redbida-diff-val">${escapeHtml(displayVal)}</code></td>
    </tr>`;
  }).join('');

  diffEl.innerHTML = `
    <div class="card redbida-diff-card" style="margin-top:1rem;">
      <div class="card-head-row">
        <div>
          <div class="card-title" style="font-size:0.95rem;font-weight:600;">📋 Bản Nháp Preset Sẵn Sàng (${entries.length} tham số)</div>
          <div class="card-sub" style="font-size:0.8rem;">Các giá trị dưới đây đã được nạp vào bản nháp (drafts) và sẵn sàng submit lên MQTT /private/i_sets.</div>
        </div>
        <div style="display:flex;gap:0.5rem;flex-wrap:wrap;">
          <button class="btn btn-sm" id="redbida-preset-submit-now" type="button">🚀 Áp Dụng Ngay</button>
          <button class="btn btn-secondary btn-sm" id="redbida-preset-diff-close" type="button">Đóng</button>
        </div>
      </div>
      <div class="table-wrap" style="max-height:260px;overflow-y:auto;margin-top:0.5rem;">
        <table class="redbida-table" style="font-size:0.82rem;">
          <thead><tr><th>Key</th><th>Risk</th><th>Giá trị chuẩn mới</th></tr></thead>
          <tbody>${rowsHtml}</tbody>
        </table>
      </div>
    </div>
  `;
  diffEl.style.display = 'block';

  document.getElementById('redbida-preset-submit-now')?.addEventListener('click', () => {
    redbidaHooks.apply?.().catch(err => redbidaSetMessage(err.message, 'err'));
  });
  document.getElementById('redbida-preset-diff-close')?.addEventListener('click', () => {
    diffEl.style.display = 'none';
  });
}

export function redbidaGeneratePreset() {
  const titleInput = document.getElementById('redbida-preset-title');
  const countInput = document.getElementById('redbida-preset-count');
  const bgInput = document.getElementById('redbida-preset-bg');

  const title = (titleInput?.value || 'CX King Luxury').trim();
  const count = parseInt(countInput?.value, 10) || 8;
  const rawBg = (bgInput?.value || 'linear-gradient(135deg, #0b192c 0%, #1e3e62 50%, #000000 100%)').trim();
  const bg = rawBg.replace(/[;\s]+$/, '').trim();
  const customHashtags = generateSmartHashtags(title);

  const sections = [];
  for (let i = 1; i <= 20; i++) {
    const pad = String(i).padStart(2, '0');
    sections.push(
      `[C${pad}]\n` +
      `stream_label=Video Trực tiếp\n` +
      `vid_list_label=Danh sách highlight\n` +
      `vid_play_label=${title}\n` +
      `list_refresh_label=Cập nhật highlight`
    );
  }
  const iniTabs = sections.join('\n\n');

  // Populate 17 standard Golden Template parameters
  const presetChanges = {
    ui_title: title,
    company_name: title,
    ui_bg: bg,
    custom_hashtags: customHashtags,
    ui_tabs_links: iniTabs,
    camera_count: count,
    toolbar_show_count: count,
    video_config: 'range=72',
    hls_using_go2rtc: true,
    hls_using_go2rtc_livestream: true,
    hls_using_go2rtc_tiktok: true,
    ui_scoreboard: true,
    logo_header: '/logo.png',
    logo_header_text: 'Billiard Live - Tải clip bàn bida và livestream',
    button_generate_go2rtc_stream: true,
    api_count: 0,
    api_model_count: 0,
  };

  Object.entries(presetChanges).forEach(([key, val]) => {
    redbidaState.drafts.set(key, val);
    redbidaState.results.delete(key);
  });

  redbidaHooks.render?.();
  redbidaUpdateMetrics();
  redbidaHooks.audit?.();
  redbidaRenderPresetDiff(presetChanges);
  redbidaUpdateLiveCanvas(title, bg, null, null, customHashtags);
  redbidaHooks.sync20Tab?.();

  redbidaSetMessage(`Đã sinh preset 1-click thành công cho "${title}" (${Object.keys(presetChanges).length} tham số). Bấm "Submit thay đổi" để áp dụng lên OTA-MQTT.`, 'ok');
}

export function redbidaResetPresetForm() {
  const titleInput = document.getElementById('redbida-preset-title');
  const countInput = document.getElementById('redbida-preset-count');
  const groupKeyInput = document.getElementById('redbida-preset-groupkey');
  const bgInput = document.getElementById('redbida-preset-bg');
  const ggcodeInput = document.getElementById('redbida-preset-ggcode');

  if (titleInput) titleInput.value = 'CX King Luxury';
  if (countInput) countInput.value = '8';
  if (groupKeyInput) groupKeyInput.value = 'CX_KING_LUXURY';
  if (ggcodeInput) ggcodeInput.value = 'G-SFSDZPR95Z';
  const defaultBg = 'linear-gradient(135deg, #0b192c 0%, #1e3e62 50%, #000000 100%)';
  if (bgInput) bgInput.value = defaultBg;

  document.querySelectorAll('#redbida-preset-swatches .redbida-swatch').forEach((swatch, idx) => {
    swatch.classList.toggle('active', idx === 0);
  });

  redbidaUpdateLiveCanvas('CX King Luxury', defaultBg);
  const diffEl = document.getElementById('redbida-preset-diff');
  if (diffEl) diffEl.style.display = 'none';
}

export function redbidaInitSwatches() {
  const swatchesWrap = document.getElementById('redbida-preset-swatches');
  if (!swatchesWrap) return;
  swatchesWrap.addEventListener('click', (e) => {
    const swatch = e.target.closest('.redbida-swatch');
    if (!swatch) return;
    const bg = swatch.dataset.bg;
    if (!bg) return;

    const bgInput = document.getElementById('redbida-preset-bg');
    if (bgInput) bgInput.value = bg;

    swatchesWrap.querySelectorAll('.redbida-swatch').forEach(s => s.classList.remove('active'));
    swatch.classList.add('active');

    const title = document.getElementById('redbida-preset-title')?.value || 'CX King Luxury';
    redbidaUpdateLiveCanvas(title, bg);
  });
}

export function redbidaInitPresetInputs() {
  const bgInput = document.getElementById('redbida-preset-bg');
  const titleInput = document.getElementById('redbida-preset-title');

  bgInput?.addEventListener('input', () => {
    const bg = bgInput.value.trim().replace(/[;\s]+$/, '');
    const title = titleInput?.value || 'CX King Luxury';
    redbidaUpdateLiveCanvas(title, bg);
    document.querySelectorAll('#redbida-preset-swatches .redbida-swatch').forEach(swatch => {
      swatch.classList.toggle('active', swatch.dataset.bg === bg);
    });
  });

  titleInput?.addEventListener('input', () => {
    const title = titleInput.value.trim() || 'CX King Luxury';
    const bg = bgInput?.value || '';
    redbidaUpdateLiveCanvas(title, bg, null, null, generateSmartHashtags(title));
  });
}

export function redbidaTriggerGo2RTCStream() {
  redbidaState.drafts.set('button_generate_go2rtc_stream', true);
  redbidaHooks.render?.();
  redbidaUpdateMetrics();
  redbidaSetMessage('Đã thêm button_generate_go2rtc_stream=true vào bản nháp. Bấm "Submit thay đổi" để áp dụng lên OTA-MQTT.', 'ok');
}
