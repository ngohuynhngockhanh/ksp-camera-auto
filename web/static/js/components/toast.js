/**
 * Unified Toast notifications (`#toast-container`).
 */

export function showToast(message, type = '', durationMs = 4000) {
  const box = document.getElementById('toast-container');
  if (!box) return;
  const maxVisible = (typeof window !== 'undefined' && window.innerWidth <= 767) ? 2 : 3;
  while (box.children.length >= maxVisible) {
    box.firstElementChild?.remove();
  }
  const node = document.createElement('div');
  node.className = 'toast' + (type ? ' ' + type : '');
  node.textContent = String(message || '');
  box.appendChild(node);
  setTimeout(() => node.remove(), durationMs);
}
