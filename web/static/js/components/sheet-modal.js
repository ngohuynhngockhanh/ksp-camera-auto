/**
 * SheetModal: unified <dialog> lifecycle (centered modal on desktop <-> bottom sheet on mobile).
 */

export function openSheetModal(dlg, opts = {}) {
  if (!dlg) return;
  if (opts.size) dlg.dataset.size = opts.size;
  if (opts.mobileSheet !== false) dlg.dataset.mobileSheet = 'true';
  if (!dlg.dataset.dlgWired) {
    dlg.dataset.dlgWired = '1';
    dlg.addEventListener('click', ev => {
      if (ev.target === dlg && dlg.dataset.dlgBackdrop === '1') closeSheetModal(dlg);
    });
    dlg.addEventListener('close', () => {
      const fn = dlg._sheetOnClose;
      dlg._sheetOnClose = null;
      if (fn) fn();
    });
  }
  dlg.dataset.dlgBackdrop = opts.backdropClose === false ? '0' : '1';
  dlg._sheetOnClose = opts.onClose || null;
  if (!dlg.open) dlg.showModal();
  const focusTarget = dlg.querySelector('[autofocus], input:not([type="hidden"]), select, textarea, button');
  if (focusTarget) focusTarget.focus();
}

export function closeSheetModal(dlg) {
  if (dlg && dlg.open) dlg.close();
}
