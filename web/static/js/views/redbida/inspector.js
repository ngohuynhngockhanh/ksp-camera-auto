/**
 * RedBida 17-Rule Golden Standard Inspector & 1-Click Auto-Fix Engine.
 */
import { escapeHtml } from '../../core/dom.js';
import {
  redbidaState,
  REDBIDA_GRADIENT_PALETTE,
  redbidaHooks,
  getEffectiveValue,
  generateSmartHashtags,
  redbidaValueText,
  redbidaSetMessage,
  redbidaUpdateMetrics,
} from './hub.js';
import { parse20TabsIni, serialize20TabsIni } from './matrix20.js';

// 17 Golden Standard Rules Specification
export const GOLDEN_STANDARD_RULES = [
  {
    key: 'ui_title',
    label: 'Tên Quán Bida (ui_title)',
    desc: 'Tên quán bida không được rỗng',
    group: 'UI / Display',
    check: (val) => typeof val === 'string' && val.trim().length > 0,
    fix: (cur) => {
      const presetTitle = document.getElementById('redbida-preset-title')?.value?.trim();
      return presetTitle || (typeof cur === 'string' && cur.trim()) || 'CX King Luxury';
    },
  },
  {
    key: 'company_name',
    label: 'Tên Công Ty (company_name)',
    desc: 'Tên công ty / thương hiệu (có thể trùng hoặc khác ui_title)',
    group: 'Branding / Logo',
    check: () => true,
    fix: () => getEffectiveValue('ui_title') || 'CX King Luxury',
  },
  {
    key: 'ui_bg',
    label: 'Theme Gradient (ui_bg)',
    desc: 'CSS Gradient hợp lệ, KHÔNG có dấu ";" ở cuối',
    group: 'UI / Display',
    check: (val) => typeof val === 'string' && val.includes('gradient') && !/;\s*$/.test(val.trim()),
    fix: (cur) => {
      if (typeof cur === 'string' && cur.includes('gradient')) {
        return cur.replace(/[;\s]+$/, '').trim();
      }
      return REDBIDA_GRADIENT_PALETTE[0].css;
    },
  },
  {
    key: 'custom_hashtags',
    label: 'Hashtag Chuẩn (custom_hashtags)',
    desc: 'Bắt đầu "Tìm hiểu thêm tại BilliardLive.IO.VN\\n", không dấu tiếng Việt, chứa #BILLIARDSlive/#PICKLEBALLlive #INUTlive #highlightsports',
    group: 'Branding / Logo',
    check: (val) => {
      if (typeof val !== 'string' || !val.trim()) return false;
      const stripped = val.replace(/Tìm hiểu thêm tại BilliardLive\.IO\.VN/gi, '');
      const hasVN = /[àáạảãâầấậẩẫăằắặẳẵèéẹẻẽêềếệểễìíịỉĩòóọỏõôồốộổỗơờớợởỡùúụủũưừứựửữỳýỵỷỹđ]/i.test(stripped);
      return !hasVN && (val.includes('#BILLIARDSlive') || val.includes('#PICKLEBALLlive')) && val.includes('#INUTlive') && val.includes('#highlightsports');
    },
    fix: () => {
      const title = getEffectiveValue('ui_title') || 'CX King Luxury';
      return generateSmartHashtags(title);
    },
  },
  {
    key: 'ui_tabs_links',
    label: '20 Tab INI (ui_tabs_links)',
    desc: 'Đầy đủ 20 section [C01]..[C20] và vid_play_label khớp tên quán',
    group: 'UI / Display',
    check: (val) => typeof val === 'string' && val.includes('[C01]') && val.includes('[C20]') && val.includes('vid_play_label='),
    fix: (cur) => {
      const title = getEffectiveValue('ui_title') || 'CX King Luxury';
      const tabs = parse20TabsIni(cur, title);
      tabs.forEach(t => { t.vid_play_label = title; });
      return serialize20TabsIni(tabs);
    },
  },
  {
    key: 'camera_count',
    label: 'Số Camera Bida (camera_count)',
    desc: 'Số nguyên dương từ 1 đến 20',
    group: 'Livestream',
    check: (val) => typeof val === 'number' && Number.isInteger(val) && val >= 1 && val <= 20,
    fix: (cur) => (typeof cur === 'number' && cur >= 1 && cur <= 20 ? cur : 8),
  },
  {
    key: 'toolbar_show_count',
    label: 'Số Camera Toolbar (toolbar_show_count)',
    desc: 'Phải bằng chính xác camera_count',
    group: 'Livestream',
    check: (val) => {
      const cc = getEffectiveValue('camera_count');
      return typeof val === 'number' && (cc == null || val === Number(cc));
    },
    fix: () => Number(getEffectiveValue('camera_count')) || 8,
  },
  {
    key: 'video_config',
    label: 'Cấu Hình Video (video_config)',
    desc: 'Giới hạn tra cứu highlight ("range=24" hoặc "range=72")',
    group: 'Livestream',
    check: (val) => typeof val === 'string' && /^range=\d+$/.test(val.trim()),
    fix: (cur) => (typeof cur === 'string' && /^range=\d+$/.test(cur.trim()) ? cur.trim() : 'range=72'),
  },
  {
    key: 'hls_using_go2rtc',
    label: 'Go2RTC Core (hls_using_go2rtc)',
    desc: 'Bật HLS Go2RTC độ trễ thấp (<1s)',
    group: 'Livestream',
    check: (val) => val === true,
    fix: () => true,
  },
  {
    key: 'hls_using_go2rtc_livestream',
    label: 'Go2RTC Live (hls_using_go2rtc_livestream)',
    desc: 'Bật Go2RTC Livestream Passthrough',
    group: 'Livestream',
    check: (val) => val === true,
    fix: () => true,
  },
  {
    key: 'hls_using_go2rtc_tiktok',
    label: 'Go2RTC TikTok (hls_using_go2rtc_tiktok)',
    desc: 'Bật Go2RTC luồng dọc TikTok',
    group: 'Livestream',
    check: (val) => val === true,
    fix: () => true,
  },
  {
    key: 'ui_scoreboard',
    label: 'Bảng Điểm Bida (ui_scoreboard)',
    desc: 'Widget bảng điểm trận đấu (/live hoặc bật/tắt)',
    group: 'UI / Display',
    check: () => true,
    fix: () => true,
  },
  {
    key: 'logo_header',
    label: 'Logo Header (logo_header)',
    desc: 'URL hoặc data URL hình ảnh hợp lệ',
    group: 'Branding / Logo',
    check: (val) => typeof val === 'string' && (val.startsWith('http://') || val.startsWith('https://') || val.startsWith('data:image/') || val.startsWith('/') || val === 'logo.png'),
    fix: () => '/logo.png',
  },
  {
    key: 'logo_header_text',
    label: 'Slogan Quán (logo_header_text)',
    desc: 'Slogan chuẩn "Billiard Live - Tải clip bàn bida và livestream"',
    group: 'Branding / Logo',
    check: (val) => typeof val === 'string' && val.trim().length > 0,
    fix: () => 'Billiard Live - Tải clip bàn bida và livestream',
  },
  {
    key: 'button_generate_go2rtc_stream',
    label: 'Trigger Go2RTC (button_generate_go2rtc_stream)',
    desc: 'Cờ kích hoạt sinh luồng Go2RTC (tự động reset sau khi sinh)',
    group: 'Livestream',
    check: () => true,
    fix: () => true,
  },
  {
    key: 'api_count',
    label: 'API Count (api_count)',
    desc: 'Bộ đếm API (mặc định = 0 khi onboarding)',
    group: 'Livestream',
    check: (val) => val === 0 || typeof val === 'number' || typeof val === 'string',
    fix: () => 0,
  },
  {
    key: 'api_model_count',
    label: 'API Model Count (api_model_count)',
    desc: 'Bộ đếm API Model (mặc định = 0 khi onboarding)',
    group: 'Livestream',
    check: (val) => val === 0 || typeof val === 'number' || typeof val === 'string',
    fix: () => 0,
  },
];

export function redbidaAuditGoldenStandard() {
  let passedCount = 0;
  const auditResults = GOLDEN_STANDARD_RULES.map(rule => {
    const val = getEffectiveValue(rule.key);
    const passed = rule.check(val);
    if (passed) passedCount++;
    return { rule, value: val, passed };
  });

  const total = GOLDEN_STANDARD_RULES.length;
  const score = Math.round((passedCount / total) * 100);

  const scoreMetric = document.getElementById('redbida-standard-score');
  if (scoreMetric) scoreMetric.textContent = `${score}%`;
  const subMetric = document.getElementById('redbida-standard-sub');
  if (subMetric) subMetric.textContent = `${passedCount}/${total} key đạt chuẩn`;

  const scoreText = document.getElementById('redbida-inspector-score-text');
  if (scoreText) scoreText.textContent = `${passedCount} / ${total} Key Đạt Chuẩn (${score}%)`;

  const progressBar = document.getElementById('redbida-inspector-progress-bar');
  if (progressBar) {
    progressBar.style.width = `${score}%`;
    if (score === 100) {
      progressBar.style.background = 'linear-gradient(90deg, #10b981, #059669)';
    } else if (score >= 70) {
      progressBar.style.background = 'linear-gradient(90deg, #f59e0b, #d97706)';
    } else {
      progressBar.style.background = 'linear-gradient(90deg, #ef4444, #dc2626)';
    }
  }

  const badge = document.getElementById('redbida-inspector-badge');
  if (badge) {
    if (score === 100) {
      badge.className = 'badge badge-success';
      badge.textContent = '100% Chuẩn Bida (Hoàn Hảo)';
    } else if (score >= 70) {
      badge.className = 'badge badge-warning';
      badge.textContent = `${score}% Chuẩn Bida (Cần Hiệu Chỉnh)`;
    } else {
      badge.className = 'badge badge-danger';
      badge.textContent = `${score}% Chuẩn Bida (Lệch Chuẩn)`;
    }
  }

  const checklistWrap = document.getElementById('redbida-checklist-items');
  if (checklistWrap) {
    checklistWrap.innerHTML = auditResults.map(item => {
      const valStr = redbidaValueText(item.value);
      const isPass = item.passed;
      const statusBadge = isPass
        ? '<span class="badge badge-success" style="font-size:0.72rem;">✅ Đạt chuẩn</span>'
        : '<span class="badge badge-danger" style="font-size:0.72rem;">❌ Lệch chuẩn</span>';
      const fixButton = isPass
        ? ''
        : `<button class="btn btn-sm redbida-autofix-btn" data-autofix-key="${escapeHtml(item.rule.key)}" type="button" style="font-size:0.72rem;padding:2px 8px;">⚡ Sửa nhanh</button>`;

      return `
        <div class="redbida-checklist-row ${isPass ? 'passed' : 'failed'}" data-check-key="${escapeHtml(item.rule.key)}">
          <div class="redbida-check-col-info">
            <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap;">
              <code>${escapeHtml(item.rule.key)}</code>
              ${statusBadge}
            </div>
            <div class="muted" style="font-size:0.74rem;margin-top:2px;">${escapeHtml(item.rule.desc)}</div>
          </div>
          <div class="redbida-check-col-val">
            <span class="muted" style="font-size:0.7rem;">Hiện tại:</span>
            <code class="redbida-check-cur-val" title="${escapeHtml(valStr)}">${escapeHtml(valStr.length > 30 ? valStr.slice(0, 27) + '…' : valStr)}</code>
          </div>
          <div class="redbida-check-col-action">${fixButton}</div>
        </div>
      `;
    }).join('');

    checklistWrap.querySelectorAll('.redbida-autofix-btn').forEach(btn => {
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        redbidaAutoFixKey(btn.dataset.autofixKey);
      });
    });
  }

  return { score, passedCount, total, auditResults };
}

export function redbidaAutoFixKey(key) {
  const rule = GOLDEN_STANDARD_RULES.find(r => r.key === key);
  if (!rule) return;
  const cur = getEffectiveValue(key);
  const fixedVal = rule.fix(cur);
  redbidaState.drafts.set(key, fixedVal);
  redbidaState.results.delete(key);

  if (key === 'ui_title') {
    redbidaState.drafts.set('company_name', fixedVal);
    redbidaState.drafts.set('custom_hashtags', generateSmartHashtags(fixedVal));
    const tabs = parse20TabsIni(getEffectiveValue('ui_tabs_links'), fixedVal);
    tabs.forEach(t => { t.vid_play_label = fixedVal; });
    redbidaState.drafts.set('ui_tabs_links', serialize20TabsIni(tabs));
  }

  redbidaHooks.render?.();
  redbidaUpdateMetrics();
  redbidaAuditGoldenStandard();
  redbidaSetMessage(`Đã sửa nhanh key "${key}" về giá trị chuẩn Golden Template.`, 'ok');
}

export function redbidaAutoFixAll() {
  let fixCount = 0;
  GOLDEN_STANDARD_RULES.forEach(rule => {
    const cur = getEffectiveValue(rule.key);
    if (!rule.check(cur)) fixCount++;
    redbidaState.drafts.set(rule.key, rule.fix(cur));
    redbidaState.results.delete(rule.key);
  });

  const titleVal = getEffectiveValue('ui_title') || 'CX King Luxury';
  redbidaState.drafts.set('company_name', titleVal);
  redbidaState.drafts.set('custom_hashtags', generateSmartHashtags(titleVal));
  const tabs = parse20TabsIni(getEffectiveValue('ui_tabs_links'), titleVal);
  tabs.forEach(t => { t.vid_play_label = titleVal; });
  redbidaState.drafts.set('ui_tabs_links', serialize20TabsIni(tabs));

  const cc = Number(getEffectiveValue('camera_count')) || 8;
  redbidaState.drafts.set('camera_count', cc);
  redbidaState.drafts.set('toolbar_show_count', cc);

  redbidaHooks.render?.();
  redbidaUpdateMetrics();
  redbidaAuditGoldenStandard();
  redbidaHooks.renderPresetDiff?.(Object.fromEntries(redbidaState.drafts.entries()));
  redbidaSetMessage(`⚡ Đã tự động sửa ${fixCount} key lệch chuẩn về 100% Golden Standard. Sẵn sàng Submit!`, 'ok');
}
