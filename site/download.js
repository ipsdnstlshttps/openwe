// A local preview can provide the installer before the public release.
(async () => {
  const contribution = document.getElementById('local-download');
  if (location.protocol !== 'http:' && location.protocol !== 'https:') return;
  try {
    const response = await fetch(contribution.href, { method: 'HEAD' });
    if (response.ok && !response.headers.get('content-type')?.includes('text/html')) contribution.hidden = false;
  } catch {
    // Installation instructions remain available.
  }
})();

const copyInstall = document.getElementById('copy-install');
copyInstall.hidden = false;
copyInstall.addEventListener('click', async () => {
  const example = document.getElementById('install-example');
  const status = document.getElementById('copy-status');
  try {
    await navigator.clipboard.writeText(example.textContent);
    copyInstall.textContent = 'Скопировано';
    status.textContent = 'Команда скопирована';
  } catch {
    const selection = window.getSelection();
    const range = document.createRange();
    range.selectNodeContents(example);
    selection.removeAllRanges();
    selection.addRange(range);
    copyInstall.textContent = 'Выделено';
    status.textContent = 'Команда выделена. Скопируй её сочетанием клавиш.';
  }
});
