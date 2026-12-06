(() => {
  const page = document.querySelector('main[data-page="registry"]');
  const sourceLabels = { read: 'ECU read', virtual: 'Virtual ECU read', tune: 'Saved tune' };
  let data;
  let generation = 0;

  function node(tag, classes, value) {
    const el = document.createElement(tag);
    el.className = classes;
    if (value) el.textContent = value;
    return el;
  }
  function row(entry, details, action) {
    const item = node('li', 'flex flex-wrap items-center justify-between gap-2 rounded-box border border-base-content/10 p-3');
    const info = node('div', 'min-w-0');
    info.append(node('div', 'break-all font-medium', entry.name),
      node('div', 'text-xs text-base-content/60', details.join(' · ')),
      node('code', 'break-all font-mono text-xs', entry.sha256));
    item.append(info);
    if (action) item.append(action);
    return item;
  }
  function render() {
    if (!data) return;
    const query = $('registry-search').value.trim().toLowerCase();
    const matches = (...terms) => terms.join(' ').toLowerCase().includes(query);
    const refs = data.references || [];
    const byHash = new Map(refs.map(ref => [ref.sha256, ref]));
    const savedRows = [];
    for (const bin of data.saved || []) {
      const match = byHash.get(bin.sha256);
      const details = [sourceLabels[bin.source], bin.module, fmtBytes(bin.size),
        new Date(bin.savedAt).toLocaleString(),
        match ? match.label + ' · ' + match.name : 'No known fingerprint'].filter(Boolean);
      if (!matches(bin.name, bin.sha256, ...details)) continue;
      const link = node('a', 'btn btn-soft btn-sm', 'Export BIN');
      link.download = bin.name;
      link.title = 'Uses your browser’s download settings. Choose “Ask where to save” to pick a folder each time.';
      link.href = '/api/registry/download?' + new URLSearchParams({ sha256: bin.sha256, source: bin.source, token: TOKEN });
      savedRows.push(row(bin, details, link));
    }
    const refRows = [];
    for (const ref of refs) {
      const details = [ref.format, ref.label, ...(ref.calibrations || [])];
      if (matches(ref.name, ref.sha256, ...details)) refRows.push(row(ref, details));
    }
    $('registry-saved').replaceChildren(...savedRows);
    $('registry-references').replaceChildren(...refRows);
    $('registry-saved-count').textContent = savedRows.length;
    $('registry-reference-count').textContent = refRows.length;
    $('registry-saved-empty').textContent = savedRows.length ? '' : query ? 'No matching saved BINs.' :
      'Completed reads appear here automatically. In Tune, choose Save BIN, then Save to Registry.';
    $('registry-reference-empty').textContent = refRows.length ? '' : 'No matching fingerprints.';
  }
  async function refresh() {
    if (page.hidden) return;
    const request = ++generation;
    const status = $('registry-status');
    try {
      const response = await api('/api/registry?token=' + encodeURIComponent(TOKEN));
      const result = await response.json();
      if (request !== generation) return;
      if (!response.ok) throw new Error(result.error || response.statusText);
      data = result;
      $('registry-location').textContent = result.temporary
        ? 'This demo stores BINs in this tab. Export a BIN before closing or reloading.'
        : 'Saved on disk in ' + result.directory;
      status.textContent = result.warning || '';
      status.hidden = !result.warning;
      render();
    } catch (error) {
      if (request !== generation) return;
      status.textContent = 'Could not load the registry. ' + error.message;
      status.hidden = false;
    }
  }
  $('registry-search').addEventListener('input', render);
  $('registry-refresh').addEventListener('click', refresh);
  document.addEventListener('pagechange', refresh);
  document.addEventListener('registrychange', refresh);
  refresh();
})();
