(() => {
  const page = document.querySelector('main[data-page="registry"]');
  const sourceLabels = { read: 'ECU read', virtual: 'Virtual ECU read', tune: 'Saved tune' };
  const expanded = new Map();
  const collapsedMatches = new Set();
  const collator = new Intl.Collator('en', { numeric: true, sensitivity: 'base' });
  const unclassified = 'Unclassified';
  let files = [];
  let vehicles = [];
  let fileApplications = [];
  let generation = 0;
  let scanIncomplete = false;
  let opening = false;

  function node(tag, classes, value) {
    const el = document.createElement(tag);
    el.className = classes;
    if (value) el.textContent = value;
    return el;
  }

  function catalog(result) {
    const families = new Map();
    for (const family of result.ecuFamilies || []) {
      for (const id of family.calibrations) families.set(id, family.name);
    }
    const models = new Map();
    for (const { make, model, engine_calibrations = [], transmission_calibrations = [] } of vehicles) {
      for (const id of [...engine_calibrations, ...transmission_calibrations]) {
        if (!models.has(id)) models.set(id, []);
        models.get(id).push({ make, model });
      }
    }
    function describe(entry, ids) {
      const applications = [...new Set(ids.filter(Boolean))].flatMap(id =>
        (models.get(id) || [{}]).map(vehicle => ({ ...vehicle, id, family: families.get(id) })));
      return { entry, applications: applications.length ? applications : [{}] };
    }
    const refs = result.references || [];
    const entries = new Map(refs.map(ref => [ref.sha256, { ...ref, saves: [] }]));
    const nested = new Set();
    for (const pkg of refs) {
      for (const child of pkg.children || []) {
        nested.add(child.sha256);
        if (!entries.has(child.sha256)) {
          entries.set(child.sha256, { name: child.calibration, format: 'BIN', sha256: child.sha256, saves: [] });
        }
        if (pkg.localFiles?.length) entries.get(child.sha256).inCUW = true;
      }
    }
    for (const bin of result.saved || []) {
      if (!entries.has(bin.sha256)) {
        entries.set(bin.sha256, { name: bin.name, format: 'BIN', sha256: bin.sha256, saves: [] });
      }
      entries.get(bin.sha256).saves.push(bin);
    }
    const roots = [];
    for (const entry of entries.values()) {
      if (nested.has(entry.sha256)) continue;
      const parts = (entry.children || []).map(child => {
        const bin = entries.get(child.sha256);
        const ids = child.calibration ? [child.calibration] : bin.calibrations || [];
        return { ...describe(bin, ids), module: child.module, calibration: child.calibration };
      });
      const ids = [...(entry.calibrations || []), ...entry.saves.map(s => s.calibration)].filter(Boolean);
      const own = describe(entry, ids);
      if (parts.length) own.applications = (ids.length ? own.applications : []).concat(parts.flatMap(p => p.applications));
      const latest = [entry, ...parts.map(part => part.entry)]
        .map(file => file.saves[0]?.savedAt || '').sort().pop();
      roots.push({ ...own, parts, latest });
    }
    return roots.sort((a, b) => b.latest.localeCompare(a.latest) || Number(!!b.entry.localFiles?.length) - Number(!!a.entry.localFiles?.length));
  }

  function fileType(entry, module) {
    if (module === 'engine') return 'Engine BIN';
    if (module === 'transmission') return 'Transmission BIN';
    if (entry.label === 'Known calibration') return 'Calibration BIN';
    if (entry.label === 'Stock package') return 'Stock CUW';
    return entry.label || sourceLabels[entry.saves[0]?.source] || entry.format;
  }

  function matches(entry, query, module = '', calibration = '') {
    const terms = [entry.name, entry.sha256, entry.label, entry.format, calibration, fileType(entry, module),
      localStatus(entry), ...(entry.localFiles || [])];
    for (const bin of entry.saves) {
      terms.push(bin.name, sourceLabels[bin.source], bin.module, fmtBytes(bin.size), new Date(bin.savedAt).toLocaleString());
    }
    return terms.join(' ').toLowerCase().includes(query);
  }

  function localStatus(entry) {
    if (entry.localFiles?.length || entry.saves.length) return 'Present';
    if (entry.inCUW) return 'In CUW';
    return scanIncomplete ? 'Unknown' : 'Missing';
  }

  function actionButton(action, entry) {
    const button = node('button', 'btn btn-ghost btn-xs', action);
    button.type = 'button';
    button.title = action === 'tune' ? 'Open this BIN in Tune' : 'Load this file in Read & Write ECU';
    button.addEventListener('click', async () => {
      if (opening) return;
      opening = button.disabled = true;
      try {
        const save = entry.saves[0];
        const params = new URLSearchParams({ sha256: entry.sha256, token: TOKEN });
        if (save) params.set('source', save.source);
        const response = await api('/api/registry/' + (save ? 'download?' : 'file?') + params);
        if (!response.ok) throw new Error((await response.json()).error || response.statusText);
        const bytes = await response.arrayBuffer();
        const ext = '.' + entry.format.toLowerCase();
        let name = save?.name || entry.name;
        if (!name.toLowerCase().endsWith(ext)) name = name.replace(/-$/, '') + ext;
        if (action === 'tune') {
          await openInTune(name, bytes);
        } else {
          if ($('wfile').disabled) throw new Error('Wait for the current ECU operation to finish.');
          await setWriteImage(name, bytes);
          location.hash = '#/rw';
        }
      } catch (error) { toast(error.message, 'error'); }
      finally { opening = button.disabled = false; }
    });
    return button;
  }

  function hashCell(sha) {
    const cell = document.createElement('td');
    const full = node('code', 'registry-full-sha', sha.slice(0, 32));
    full.append(document.createElement('wbr'), sha.slice(32));
    cell.append(full);
    const details = node('details', 'registry-short-sha');
    const summary = node('summary', '', sha.slice(0, 8) + '…' + sha.slice(-4));
    summary.setAttribute('aria-label', 'Full SHA-256 for ' + sha.slice(0, 8));
    details.append(summary, node('code', '', sha));
    cell.append(details);
    return cell;
  }

  function fileRow({ entry, module, calibration, applications }, { pkg, open, filtered, count } = {}) {
    const tr = node('tr', pkg ? 'registry-child' : '');
    tr.dataset.sha256 = entry.sha256;
    if (pkg) tr.dataset.parent = pkg.sha256;
    const name = document.createElement('th');
    name.scope = 'row';
    const title = calibration || entry.name;
    if (count) {
      const button = node('button', 'registry-toggle', title);
      button.type = 'button';
      button.id = 'registry-package-' + entry.sha256;
      button.setAttribute('aria-expanded', String(open));
      button.addEventListener('click', () => {
        if (!filtered) expanded.set(entry.sha256, !open);
        else if (open) collapsedMatches.add(entry.sha256);
        else collapsedMatches.delete(entry.sha256);
        render();
        $(button.id).focus({ preventScroll: true });
      });
      const n = entry.children.length;
      const amount = count === n ? String(n) : count + ' of ' + n;
      name.append(button, node('span', 'registry-count', amount + (n === 1 ? ' BIN' : ' BINs')));
    } else {
      name.append(document.createTextNode(title));
    }
    const type = fileType(entry, module);
    name.append(node('div', 'registry-mobile-type registry-meta', type));
    const models = distinct(applications.map(a => [a.make, a.model].filter(Boolean).join(' ')));
    const families = distinct(applications.map(a => a.family));
    name.append(node('div', 'registry-meta', [...models, ...families].join(' · ') || unclassified));
    const aliases = [...new Set((entry.localFiles || []).map(path => path.split(/[\\/]/).pop()))].filter(file => file !== title);
    if (aliases.length) name.append(node('div', 'registry-meta', 'On disk as ' + aliases.join(', ')));
    for (const bin of entry.saves) {
      const info = [bin.name !== title ? bin.name : '', sourceLabels[bin.source], bin.module,
        fmtBytes(bin.size), new Date(bin.savedAt).toLocaleString()].filter(Boolean);
      const line = node('div', 'registry-export');
      line.dataset.source = bin.source;
      const link = node('a', 'link text-xs', 'Export BIN');
      link.download = bin.name;
      if (entry.saves.length > 1) link.setAttribute('aria-label', 'Export ' + bin.name + ' (' + sourceLabels[bin.source] + ')');
      link.title = 'Download ' + bin.name;
      link.href = '/api/registry/download?' + new URLSearchParams({ sha256: bin.sha256, source: bin.source, token: TOKEN });
      line.append(node('span', 'registry-meta', info.join(' · ')), link);
      name.append(line);
    }
    const state = localStatus(entry);
    const available = state === 'Present' || state === 'In CUW';
    const status = node('td', 'registry-availability');
    if (entry.localFiles?.length) status.title = entry.localFiles.join('\n');
    status.append(node('span', 'registry-state' + (available ? ' available' : ''), state));
    if (available) {
      const actions = node('div', 'registry-row-actions');
      actions.append(actionButton('write', entry));
      if (entry.format === 'BIN') actions.append(actionButton('tune', entry));
      name.append(actions);
    }
    tr.append(name, node('td', 'registry-type', type), status, hashCell(entry.sha256));
    return tr;
  }

  function distinct(values) {
    return [...new Set(values.filter(Boolean))].sort(collator.compare);
  }

  function setOptions(id, values, hasUnknown) {
    const select = $('registry-' + id);
    const selected = select.value;
    const options = distinct(values);
    if (hasUnknown) options.push(unclassified);
    select.replaceChildren(select.options[0], ...options.map(value => new Option(value, value)));
    select.value = options.includes(selected) ? selected : '';
  }

  function updateModels() {
    const make = $('registry-make').value;
    const models = vehicles.filter(v => !make || v.make === make).map(v => v.model);
    const unknown = fileApplications.some(a => !a.model && (!make || (a.make || unclassified) === make));
    setOptions('model', models, unknown);
  }

  function sortRows(items, field, descending) {
    if (!field) return items;
    const name = item => item.calibration || item.entry.name;
    const key = item => field === 'name' ? name(item) : distinct(item.applications.map(a => a[field])).join(', ');
    return items.sort((a, b) => {
      const left = key(a), right = key(b);
      return Number(!left) - Number(!right) || (descending ? -1 : 1) * collator.compare(left, right)
        || collator.compare(name(a), name(b)) || a.entry.sha256.localeCompare(b.entry.sha256);
    });
  }

  function render() {
    const query = $('registry-search').value.trim().toLowerCase();
    const filters = ['make', 'model', 'family'].map(field => [field, $('registry-' + field).value])
      .filter(([, value]) => value);
    const filtered = Boolean(query || filters.length);
    const field = $('registry-sort').value;
    const descending = $('registry-desc').getAttribute('aria-pressed') === 'true';
    $('registry-desc').hidden = !field;
    function matching(item, parentTextMatch = false) {
      const textMatch = !query || parentTextMatch || matches(item.entry, query, item.module, item.calibration);
      const applications = item.applications.filter(a =>
        filters.every(([key, value]) => (a[key] || unclassified) === value)
        && (textMatch || [a.id, a.make, a.model, a.family].join(' ').toLowerCase().includes(query)));
      return applications.length ? { ...item, applications } : null;
    }
    const groups = [];
    for (const root of files) {
      const parentTextMatch = Boolean(query && matches(root.entry, query));
      const parts = root.parts.map(part => matching(part, parentTextMatch)).filter(Boolean);
      const parent = matching(root, parentTextMatch);
      if (parent) groups.push({ ...parent, parts });
      else if (parts.length) groups.push({ ...root, parts, applications: parts.flatMap(p => p.applications) });
    }
    const rows = [];
    for (const group of sortRows(groups, field, descending)) {
      const { entry, parts, latest } = group;
      const open = filtered ? !collapsedMatches.has(entry.sha256) : (expanded.get(entry.sha256) ?? Boolean(latest));
      rows.push(fileRow(group, { open, filtered, count: parts.length }));
      if (open) {
        for (const part of sortRows(parts, field, descending)) rows.push(fileRow(part, { pkg: entry }));
      }
    }
    $('registry-rows').replaceChildren(...rows);
    const empty = $('registry-empty');
    empty.hidden = rows.length !== 0;
    let message = filtered ? 'No registry files match this selection.' : 'No files in the registry yet.';
    if (!query && !$('registry-family').value) {
      const vehicle = [$('registry-make').value, $('registry-model').value].filter(Boolean).join(' ');
      if (vehicle) message = 'No registry files are linked to ' + vehicle + '.';
    }
    $('registry-empty-message').textContent = message;
    $('registry-clear').hidden = !filtered;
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
      scanIncomplete = !!result.scanIncomplete;
      vehicles = result.vehicles || [];
      files = catalog(result);
      fileApplications = files.flatMap(file => file.applications);
      setOptions('make', vehicles.map(v => v.make), fileApplications.some(a => !a.make));
      updateModels();
      setOptions('family', fileApplications.map(a => a.family), fileApplications.some(a => !a.family));
      $('registry-cuw-directory').textContent = result.cuwDirectory;
      $('registry-cuw-note').hidden = result.temporary;
      $('registry-directory').textContent = result.temporary ? '~/git/yotaflash/registry' : result.directory;
      $('registry-demo-note').hidden = !result.temporary;
      status.textContent = result.warning || '';
      status.hidden = !result.warning;
      render();
    } catch (error) {
      if (request !== generation) return;
      status.textContent = 'Could not load the registry. ' + error.message;
      status.hidden = false;
    }
  }
  $('registry-import').addEventListener('click', () => $('registry-file').click());
  $('registry-file').addEventListener('change', async event => {
    const selected = Array.from(event.target.files);
    event.target.value = '';
    if (!selected.length) return;
    const status = $('registry-import-status');
    status.hidden = false;
    $('registry-import').disabled = true;
    const messages = [];
    try {
      for (const file of selected) {
        status.textContent = 'Importing ' + file.name + '…';
        try {
          if (file.size > 8 * 1024 * 1024) throw new Error('CUWs up to 8 MiB are supported.');
          const response = await api('/api/registry/import?' + new URLSearchParams({ name: file.name }), {
            method: 'POST', body: file, headers: { 'Content-Type': 'application/octet-stream' },
          });
          const result = await response.json();
          if (!response.ok) throw new Error(result.error || response.statusText);
          messages.push((result.alreadyPresent ? 'Already present: ' : 'Imported: ') + result.name);
        } catch (error) { messages.push(file.name + ' — ' + error.message); }
      }
      await refresh();
    } finally {
      $('registry-import').disabled = false;
      status.textContent = messages.join(' · ');
    }
  });
  function refilter() {
    collapsedMatches.clear();
    render();
  }
  $('registry-search').addEventListener('input', refilter);
  $('registry-make').addEventListener('change', () => {
    updateModels();
    refilter();
  });
  for (const field of ['model', 'family']) $('registry-' + field).addEventListener('change', refilter);
  $('registry-sort').addEventListener('change', render);
  $('registry-desc').addEventListener('click', event => {
    const button = event.currentTarget;
    const descending = button.getAttribute('aria-pressed') !== 'true';
    button.setAttribute('aria-pressed', String(descending));
    button.textContent = descending ? 'Z–A' : 'A–Z';
    render();
  });
  $('registry-clear').addEventListener('click', () => {
    for (const field of ['search', 'make', 'model', 'family']) $('registry-' + field).value = '';
    updateModels();
    refilter();
    $('registry-search').focus();
  });
  $('registry-refresh').addEventListener('click', refresh);
  document.addEventListener('pagechange', refresh);
  document.addEventListener('registrychange', refresh);
  refresh();
})();
