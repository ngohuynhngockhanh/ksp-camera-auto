/**
 * Unified Toast notifications (`#toast-container`).
 */

export function showToast(message, type = '', durationMs = 4000) {
  const box = document.getElementById('toast-container');
  if (!box) return;
  const node = document.createElement('div');
  node.className = 'toast' + (type ? ' ' + type : '');
  node.textContent = String(message || '');
  box.appendChild(node);
  setTimeout(() => node.remove(), durationMs);
}
