// Diagnostic inventory and read-only catalog reference. Raw database settings
// are display data; no setting row offers a send/execute action.
let diagnosticLiveJob = null;
let diagnosticLiveTransport = null;
let diagnosticCatalog = null;
let diagnosticTransport = null;
let diagnosticScanController = null;
let configurationScanTransport = null;

function updateDiagnosticButtons() {
  $('diagscan').disabled = busy;
  $('diaglivestart').disabled = busy;
  $('diaglivetarget').disabled = busy;
  $('diaglivestop').hidden = !diagnosticLiveJob;
  $('diagconfigscan').disabled = busy || !$('diagconfiguration').value || !diagnosticCatalog;
  $('diagconfiguration').disabled = busy;
  $('diagconfigcancel').hidden = !diagnosticScanController;
}

function diagnosticState(state) {
  return {
    responding: 'Responding', rejected: 'Request rejected', no_response: 'No response',
    unexpected: 'Unexpected reply', error: 'Communication error', pending: 'Reply pending',
  }[state] || 'Not checked';
}

async function readDiagnosticEvents(reader, onEvent) {
  const decoder = new TextDecoder();
  let buffer = '';
  for (;;) {
    const {value, done} = await reader.read();
    buffer += decoder.decode(value, {stream: !done});
    let newline;
    while ((newline = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, newline);
      buffer = buffer.slice(newline + 1);
      if (line.length > 262144) throw new Error('Diagnostic response exceeded the event size limit');
      if (line.trim()) onEvent(JSON.parse(line));
    }
    if (buffer.length > 262144) throw new Error('Diagnostic response exceeded the event size limit');
    if (done) {
      if (buffer.trim()) onEvent(JSON.parse(buffer));
      return;
    }
  }
}

async function scanDiagnosticConfiguration() {
  const key = Number($('diagconfiguration').value);
  if (!key || busy) return;
  const transport = transportValue();
  const controller = new AbortController();
  diagnosticScanController = controller;
  configurationScanTransport = transport;
  setBusy(true);
  $('diagscanrows').replaceChildren();
  $('diagscanprogress').hidden = false;
  $('diagscanprogress').value = 0;
  const start = Date.now();
  let completed = 0, total = 0, responding = 0, finished = null, reader;
  const update = () => {
    const seconds = Math.floor((Date.now() - start) / 1000);
    $('diagscansummary').textContent = `${completed}/${total || '—'} routes checked · ${responding} responding · ${seconds}s elapsed · ${transport}`;
  };
  update();
  const clock = setInterval(update, 1000);
  try {
    const response = await api('/api/diagnostics/configuration-scan', {
      method:'POST', body:JSON.stringify({transport, configuration_key:key}), signal:controller.signal,
    });
    if (!response.ok) {
      const error = await response.json();
      throw new Error(error.error || 'Configuration check failed');
    }
    reader = response.body.getReader();
    await readDiagnosticEvents(reader, event => {
      if (event.type === 'started') {
        total = event.total;
        $('diagscanprogress').max = Math.max(1, total);
        for (const skipped of event.skipped) {
          const row = document.createElement('tr');
          row.append(diagnosticCell(skipped.candidate.name), diagnosticCell('Legacy / unresolved'),
            diagnosticCell('Not probed'), diagnosticCell('—'), diagnosticCell(skipped.reason));
          $('diagscanrows').append(row);
        }
      } else if (event.type === 'observation') {
        const o = event.observation;
        const p = o.probe;
        const route = diagnosticRouteReference({probes:[p]}, p.candidates[0].ecu_number, p.route.bus_id);
        const row = document.createElement('tr');
        row.title = o.reply ? `Reply: ${o.reply}` : '';
        row.append(diagnosticCell(p.candidates.map(c => c.name).join(' / ')), diagnosticCell(route.label, true),
          diagnosticCell(diagnosticState(o.state)), diagnosticCell(`${o.duration_ms} ms`), diagnosticCell(o.detail));
        $('diagscanrows').append(row);
        completed = event.completed;
        if (o.state === 'responding') responding++;
        $('diagscanprogress').value = completed;
      } else if (event.type === 'finished') {
        finished = event;
      }
      update();
    });
    if (!finished) throw new Error('Connection ended before the scan reported completion');
    if (finished.state !== 'complete') throw new Error(finished.detail);
    clearInterval(clock);
    $('diagscansummary').textContent = `${completed}/${total} routes checked · ${responding} responding · ${Math.floor((Date.now()-start)/1000)}s elapsed · ${transport}. ${finished.detail}`;
    log(`Configuration ${key}: ${responding} responding routes from ${completed} checks on ${transport}`);
  } catch (error) {
    clearInterval(clock);
    const status = controller.signal.aborted ? 'Cancelled; remaining routes were not checked.' : `Check stopped: ${error.message}`;
    $('diagscansummary').textContent = `${completed}/${total || '—'} routes checked · ${status}`;
    log(`Configuration ${key}: ${status}`);
  } finally {
    clearInterval(clock);
    if (reader) { try { await reader.cancel(); } catch (_) {} }
    diagnosticScanController = null;
    setBusy(false);
  }
}

function diagnosticCell(text, mono = false) {
  const cell = document.createElement('td');
  cell.textContent = String(text);
  if (mono) cell.className = 'font-mono';
  return cell;
}

async function scanDiagnosticCores() {
  const transport = transportValue();
  setBusy(true);
  $('diagsummary').textContent = 'Checking engine and transmission…';
  $('diagrows').replaceChildren();
  try {
    const response = await api('/api/diagnostics/scan', {
      method: 'POST', body: JSON.stringify({ transport }),
    });
    const result = await response.json();
    if (!response.ok || result.error) throw new Error(result.error || 'Scan failed');
    diagnosticTransport = transport;
    for (const observation of result.observations) {
      const row = document.createElement('tr');
      const module = observation.module;
      row.append(diagnosticCell(module.name),
        diagnosticCell(`${module.request_id} → ${module.response_id}`, true),
        diagnosticCell(diagnosticState(observation.state)),
        diagnosticCell(`${observation.duration_ms} ms`), diagnosticCell(observation.detail));
      row.title = [module.evidence, observation.reply ? `Reply: ${observation.reply}` : ''].filter(Boolean).join('\n');
      $('diagrows').append(row);
    }
    const count = result.observations.filter(o => o.state === 'responding').length;
    $('diagsummary').textContent = `${count} of ${result.observations.length} probes accepted · ${transport} · ${new Date(result.finished).toLocaleTimeString()}`;
    log(`Diagnostic core scan: ${count} probes accepted on ${transport}`);
  } catch (error) {
    diagnosticTransport = null;
    $('diagsummary').textContent = `Scan failed: ${error.message}`;
    log(`Diagnostic core scan failed: ${error.message}`);
  } finally {
    setBusy(false);
  }
}

function filterDiagnosticSettings(settings, ecu, search) {
  const needle = search.trim().toLowerCase();
  return settings.filter(row => (!ecu || String(row.ECUNo) === ecu)
    && (!needle || [row.VIN, row.SettingNo, row.ECUNo, row.ConnectionType, row.SettingValue]
      .join(' ').toLowerCase().includes(needle)));
}

function renderDiagnosticSettings() {
  if (!diagnosticCatalog) return;
  const reference = diagnosticCatalog.reference;
  const rows = filterDiagnosticSettings(reference.settings, $('diagecu').value, $('diagsearch').value);
  $('diagsettings').replaceChildren(...rows.map(setting => {
    const ecu = reference.ecu_settings.find(e => e.ECUNo === setting.ECUNo);
    const row = document.createElement('tr');
    row.append(diagnosticCell(`${ecu.Name} (${setting.ECUNo})`), diagnosticCell(ecu.Address, true),
      diagnosticCell(setting.SettingNo), diagnosticCell(setting.VIN, true),
      diagnosticCell(setting.ConnectionType), diagnosticCell(setting.SettingValue, true));
    return row;
  }));
  $('diagcount').textContent = `${rows.length} of ${reference.settings.length} settings · ${reference.ecu_settings.length} ECU records`;
}

function renderDiagnosticOperations() {
  const operations = diagnosticCatalog?.operations?.operations || [];
  $('diagoperations').replaceChildren(...operations.map(operation => {
    const row = document.createElement('tr');
    row.title = [operation.source, ...(operation.evidence || [])].join(' · ');
    row.append(diagnosticCell(operation.name), diagnosticCell(operation.module),
      diagnosticCell(operation.kind), diagnosticCell(operation.status),
      diagnosticCell(operation.executable ? 'Yes' : 'No'), diagnosticCell(operation.source),
      diagnosticCell((operation.evidence || []).join(' · ')),
      diagnosticCell((operation.missing || []).join(' · ') || 'None'));
    return row;
  }));
  const refs = diagnosticCatalog?.active_references?.references || {};
  const counts = Object.entries(refs).map(([module, ref]) => `${module}: ${(ref.tables || []).map(table => `${table.table} ${table.records?.length || 0}`).join(', ')}`);
  if ($('diagactivecount')) $('diagactivecount').textContent = `${counts.join(' · ')} · raw reference only · no request is executable`;
}

function activeReferenceTable() {
  const ref = diagnosticCatalog?.active_references?.references?.[$('diagactivecore').value];
  return (ref?.tables || []).find(table => table.table === $('diagactivetable').value) || ref?.tables?.[0];
}

function renderDiagnosticActiveRecords() {
  const ref = diagnosticCatalog?.active_references?.references?.[$('diagactivecore').value];
  if (!ref) return;
  const selected = $('diagactivetable').value;
  if (!selected || !(ref.tables || []).some(table => table.table === selected)) {
    $('diagactivetable').replaceChildren(...ref.tables.map(table => {
      const option = document.createElement('option'); option.value = table.table;
      option.textContent = `${table.table} · ${table.records.length} records`; return option;
    }));
  }
  const table = activeReferenceTable();
  const needle = $('diagactivesearch').value.trim().toUpperCase();
  const rows = (table?.records || []).filter(record => !needle || String(record.source_row).includes(needle) || record.raw_record.includes(needle));
  $('diagactiverows').replaceChildren(...rows.map(record => {
    const row = document.createElement('tr');
    row.append(diagnosticCell(record.source_row), diagnosticCell(table.record_width),
      diagnosticCell((record.u16_le || []).join(' '), true), diagnosticCell(record.raw_record, true));
    return row;
  }));
  $('diagactiverowscount').textContent = `${rows.length} of ${table?.records?.length || 0} rows · reference only`;
}

function renderDiagnosticNativeLabels() {
  const labels = diagnosticCatalog?.active_references?.native_label_inventory || [];
  const needle = ($('diagactivelabelsearch')?.value || '').trim().toLowerCase();
  const matches = labels.filter(label => !needle || String(label.text || '').toLowerCase().includes(needle));
  $('diagactivelabels')?.replaceChildren(...matches.slice(0, 200).map(label => {
    const item = document.createElement('span');
    item.className = 'font-mono';
    item.textContent = `${label.id} · ${label.text}`;
    return item;
  }));
}

function renderDiagnosticActiveSignalReferences() {
  const sources = diagnosticCatalog?.active_signal_references?.sources || [];
  $('diagactivesignalrefs')?.replaceChildren(...sources.map(source => {
    const item = document.createElement('div');
    item.className = 'rounded-box border border-base-content/10 p-3';
    const title = document.createElement('div');
    title.className = 'font-semibold';
    title.textContent = `${source.module} · ${source.dll}`;
    const accessors = document.createElement('div');
    accessors.className = 'mt-1 text-sm font-mono';
    accessors.textContent = (source.accessors || []).join(' · ');
    const limits = document.createElement('div');
    limits.className = 'mt-1 text-sm text-base-content/60';
    limits.textContent = `Reference only · ${(source.limitations || []).join(' ')}`;
    item.append(title, accessors, limits);
    return item;
  }));
}

function renderDiagnosticManagementReferences() {
  const categories = diagnosticCatalog?.management_references?.categories || [];
  const needle = ($('diagmanagementsearch')?.value || '').trim().toLowerCase();
  const matches = filterDiagnosticManagementReferences(categories, needle);
  $('diagmanagementrows')?.replaceChildren(...matches.map(category => {
    const row = document.createElement('tr');
    row.append(diagnosticCell(category.ecu_number), diagnosticCell(category.name),
      diagnosticCell(category.database_file || '—', true), diagnosticCell(category.protocol_code));
    return row;
  }));
  if ($('diagmanagementcount')) $('diagmanagementcount').textContent = `${matches.length} of ${categories.length} reference records`;
}

function filterDiagnosticManagementReferences(categories, needle) {
  const query = String(needle || '').trim().toLowerCase();
  return (categories || []).filter(category => !query || `${category.ecu_number} ${category.name || ''} ${category.database_file || ''}`.toLowerCase().includes(query));
}

function renderDiagnosticDDBManifest() {
  const files = diagnosticCatalog?.techstream_ddb_manifest?.files || [];
  const needle = ($('diagddbsearch')?.value || '').trim().toLowerCase();
  const matches = files.filter(file => !needle || file.file.toLowerCase().includes(needle));
  $('diagddBrows')?.replaceChildren(...matches.map(file => {
    const row = document.createElement('tr');
    row.append(diagnosticCell(file.file, true), diagnosticCell(`${Number(file.size).toLocaleString()} bytes`), diagnosticCell(file.sha256 || 'unhashed', true));
    return row;
  }));
  if ($('diagddbcount')) $('diagddbcount').textContent = `${matches.length} of ${files.length} reference files`;
}

function renderDiagnosticDTCReferences() {
  const refs = diagnosticCatalog?.dtc_references || [];
  const rows = refs.map(ref => {
    const row = document.createElement('tr');
    row.title = `Source SHA-256: ${ref.source_sha256}\nString table SHA-256: ${ref.expanded_strings_sha256}`;
    row.append(diagnosticCell(ref.module), diagnosticCell(Number(ref.records).toLocaleString()),
      diagnosticCell(Number(ref.distinct_codes).toLocaleString()),
      diagnosticCell(ref.executable ? 'Executable (unexpected)' : 'Reference only'),
      diagnosticCell(ref.source_sha256, true));
    return row;
  });
  $('diagtcreferencerows')?.replaceChildren(...rows);
  if ($('diagtcreferencecount')) $('diagtcreferencecount').textContent = `${refs.length} reviewed P5 reference catalogs`;
}

function renderDiagnosticCapabilities() {
  const rows = diagnosticCatalog?.capabilities || [];
  $('diagcapabilityrows')?.replaceChildren(...rows.map(capability => {
    const row = document.createElement('tr');
    row.append(diagnosticCell(capability.label), diagnosticCell(capability.scope),
      diagnosticCell(capability.status), diagnosticCell(capability.executable ? 'Yes' : 'No'),
      diagnosticCell(capability.evidence));
    return row;
  }));
}

async function lookupDiagnosticDTCReference() {
  const module = $('diagdtcrefmodule').value;
  const id = $('diagdtcrefid').value.trim().toUpperCase();
  const status = $('diagdtcrefresult');
  if (!id) {
    status.textContent = 'Enter the complete DTC identifier, including the failure type.';
    return;
  }
  status.textContent = 'Looking up exact reference…';
  try {
    const response = await api(`/api/diagnostics/dtc-reference?token=${encodeURIComponent(TOKEN)}&module=${encodeURIComponent(module)}&id=${encodeURIComponent(id)}`);
    const result = await response.json();
    if (!response.ok) throw new Error(result.error || 'Reference not found');
    const description = result.description || {};
    status.textContent = `${description.module}: ${description.name}${description.failure_type ? ` · ${description.failure_type}` : ''} · row ${description.source_row} · reference only`;
  } catch (error) {
    status.textContent = error.message;
  }
}

function renderDiagnosticMonitorReference() {
  const refs = diagnosticCatalog?.monitor_references || {};
  const core = $('diagmonitorcore').value;
  const ref = refs[core];
  const needle = $('diagmonitorsearch').value.trim().toLowerCase();
  const signals = (ref?.signals || []).filter(signal => !needle || `${signal.name} ${signal.data_id} ${signal.signal_key}`.toLowerCase().includes(needle));
  $('diagmonitorrows').replaceChildren(...signals.map(signal => {
    const row = document.createElement('tr');
    const physical = signal.physical_variants?.[0];
    const scale = physical ? `${physical.multiplier}/${physical.divisor} · ${physical.offset >= 0 ? '+' : ''}${physical.offset}` : 'unresolved';
    row.append(diagnosticCell(signal.signal_key), diagnosticCell(signal.name), diagnosticCell(`0x${Number(signal.data_id).toString(16).toUpperCase()}`),
      diagnosticCell(`${signal.first_bit}–${signal.last_bit}`), diagnosticCell(scale), diagnosticCell('Reference only'));
    return row;
  }));
  $('diagmonitorcount').textContent = `${signals.length} shown · ${ref?.signals?.length || 0} reference rows · non-executable`;
}

function diagnosticMonitorModuleLabel(module) {
  const labels = {
    engine: 'Engine',
    transmission: 'Transmission',
    abs: 'ABS',
    a_b_can: 'A/B CAN',
    a_c: 'A/C',
    brk_bst: 'Brake booster',
    centralgw: 'Central gateway',
    epb: 'Electronic parking brake',
    jbunity: 'J/B unity',
    meter: 'Meter',
    psc: 'Power source control',
  };
  return labels[module] || module.replaceAll('_', ' ');
}

function populateDiagnosticMonitorReferenceModules() {
  const select = $('diagmonitorcore');
  if (!select || !diagnosticCatalog?.monitor_references) return;
  const current = select.value || 'engine';
  const modules = Object.keys(diagnosticCatalog.monitor_references).sort((a, b) => {
    if (a === 'engine') return -1;
    if (b === 'engine') return 1;
    if (a === 'transmission') return -1;
    if (b === 'transmission') return 1;
    return a.localeCompare(b);
  });
  select.replaceChildren(...modules.map(module => {
    const option = document.createElement('option');
    option.value = module;
    option.textContent = ['engine', 'transmission'].includes(module)
      ? diagnosticMonitorModuleLabel(module)
      : `${diagnosticMonitorModuleLabel(module)} · reference only`;
    return option;
  }));
  select.value = modules.includes(current) ? current : 'engine';
}

async function reviewDiagnosticTrace() {
  const file = $('diagtracefile').files?.[0];
  if (!file) return;
  const status = $('diagtracestatus');
  const button = $('diagtracereview');
  button.disabled = true;
  status.textContent = 'Validating trace lifecycle and operation binding…';
  try {
    const body = await file.text();
    const response = await api(`/api/diagnostics/trace-review?token=${encodeURIComponent(TOKEN)}`, {
      method: 'POST', body
    });
    const result = await response.json();
    if (!response.ok || result.error) throw new Error(result.error || 'Trace review failed');
    status.textContent = `Validated ${result.operation_key} · ${result.events} lifecycle events · reference only, executable: ${result.executable ? 'yes' : 'no'}`;
  } catch (error) {
    status.textContent = `Trace rejected: ${error.message}`;
  } finally {
    button.disabled = false;
  }
}

function filterDiagnosticPackages(packages, calibration) {
  const cid = calibration.trim().toUpperCase();
  return packages.flatMap(pkg => pkg.controllers
    .filter(controller => !cid || controller.destination === cid || controller.sources.includes(cid))
    .map(controller => ({ pkg, controller })));
}

function renderDiagnosticPackages() {
  if (!diagnosticCatalog?.cuw_reference) return;
  const key = $('diagconfiguration').value;
  const packages = diagnosticCatalog.cuw_reference.packages.filter(pkg => !key
    || diagnosticCatalog.package_overlaps[key]?.includes(pkg.sha256));
  const rows = filterDiagnosticPackages(packages, $('diagcuwcid').value);
  $('diagcuwrows').replaceChildren(...rows.map(({ pkg, controller }) => {
    const row = document.createElement('tr');
    row.title = `CUW SHA-256: ${pkg.sha256}\nAttachment: ${controller.attachment}`;
    row.append(diagnosticCell(pkg.file), diagnosticCell(`${pkg.model} · ${pkg.model_years}`),
      diagnosticCell(`${pkg.engine} · ${pkg.vehicle_type}`),
      diagnosticCell(controller.sources.join(', '), true), diagnosticCell(controller.destination, true));
    return row;
  }));
  const matches = new Set(rows.map(row => row.pkg.sha256)).size;
  $('diagcuwcount').textContent = `${rows.length} controller link${rows.length === 1 ? '' : 's'} in ${matches} matching package${matches === 1 ? '' : 's'} · ${packages.length} ${key ? 'packages with model/year/engine overlap' : 'registered packages'}`;
}

function diagnosticConfigurationLabel(config) {
  return `${config.year} ${config.model} · ${config.engine}${config.options.length ? ' · ' + config.options.map(o => o.name).join(' · ') : ''} (${config.vehicle_key})`;
}

function diagnosticConnectionLabel(connection) {
  if (!connection) return 'Not resolved';
  if (connection.mode === 'protocol_default') return 'Protocol-specific check';
  if (connection.mode !== 'explicit_frame') return 'Not resolved';
  const spaced = value => String(value || '').match(/.{1,2}/g)?.join(' ') || '—';
  return `${spaced(connection.frame.request)} → ${spaced(connection.frame.receive_check)} (mask ${spaced(connection.frame.receive_mask)})`;
}

function diagnosticRouteReference(plan, number, bus) {
  if (!plan) return { label: 'Not resolved', initialization: '', shared: '' };
  const probe = plan.probes.find(p => p.route.bus_id === bus && p.candidates.some(c => c.ecu_number === number));
  if (!probe) return { label: 'Legacy / unresolved', initialization: '', shared: '' };
  const route = probe.route;
  const hex = (n, width) => '0x' + n.toString(16).toUpperCase().padStart(width, '0');
  const extension = route.address_extension == null ? '' : ` · extension ${hex(route.address_extension, 2)}`;
  return {
    label: `${hex(route.ecu_address, 3)} → ${hex(route.response_id, 3)}${extension}`,
    initialization: `Initialize: ${route.initialization.frame.request.match(/.{1,2}/g).join(' ')} → positive service 7E`,
    shared: probe.candidates.length > 1 ? `Shared route: ${probe.candidates.map(c => c.name).join(', ')}` : '',
  };
}

function renderDiagnosticConfiguration() {
  $('diagscanrows').replaceChildren();
  $('diagscanprogress').hidden = true;
  $('diagscansummary').textContent = 'Configuration routes not checked.';
  configurationScanTransport = null;
  const config = diagnosticCatalog?.configurations.configurations.find(c => String(c.vehicle_key) === $('diagconfiguration').value);
  $('diagconfigrows').replaceChildren();
  if (!config) {
    $('diagconfigsummary').textContent = 'Select a database configuration to view its candidate modules. This does not change the connected vehicle or run a scan.';
  } else {
    const plan = diagnosticCatalog.route_plans?.[config.vehicle_key];
    let count = 0;
    for (const group of config.groups) {
      for (const ecu of group.candidates) {
        const row = document.createElement('tr');
        const route = diagnosticRouteReference(plan, ecu.ecu_number, ecu.connection_check.bus_id);
        row.title = [route.initialization, route.shared].filter(Boolean).join('\n');
        row.append(diagnosticCell(group.name || `Group ${group.group_key}`), diagnosticCell(ecu.name),
          diagnosticCell(ecu.ecu_number), diagnosticCell(ecu.database_file, true),
          diagnosticCell(route.label, true),
          diagnosticCell(ecu.connection_check.mode === 'protocol_default' && route.initialization
            ? route.initialization : diagnosticConnectionLabel(ecu.connection_check)));
        $('diagconfigrows').append(row);
        count++;
      }
    }
    const totals = plan ? ` · ${plan.probes.length} distinct CAN routes · ${plan.skipped.length} unresolved legacy ${plan.skipped.length === 1 ? 'entry' : 'entries'}` : '';
    $('diagconfigsummary').textContent = `${count} database candidates${totals}. Shared routes do not establish support for every listed function. These are references, not detected modules; selecting a configuration sends no commands.`;
  }
  renderDiagnosticPackages();
  updateDiagnosticButtons();
}

async function loadDiagnosticCatalog() {
  try {
    const response = await api(`/api/diagnostics/catalog?token=${encodeURIComponent(TOKEN)}`);
    const result = await response.json();
    if (!response.ok || result.error) throw new Error(result.error || 'Catalog unavailable');
    diagnosticCatalog = result;
    populateDiagnosticMonitorReferenceModules();
    $('diagsource').textContent = `${result.reference.source}. ${result.reference.scope}.`;
    renderDiagnosticOperations();
    renderDiagnosticActiveRecords();
    renderDiagnosticNativeLabels();
    renderDiagnosticActiveSignalReferences();
    renderDiagnosticManagementReferences();
    renderDiagnosticDDBManifest();
    renderDiagnosticDTCReferences();
    renderDiagnosticCapabilities();
    renderDiagnosticMonitorReference();
    for (const ecu of result.reference.ecu_settings) {
      const option = document.createElement('option');
      option.value = String(ecu.ECUNo);
      option.textContent = `${ecu.Name} (${ecu.ECUNo}) · ${ecu.Address}`;
      $('diagecu').append(option);
    }
    for (const config of [...result.configurations.configurations].sort((a, b) => a.year - b.year || a.vehicle_key - b.vehicle_key)) {
      const option = document.createElement('option');
      option.value = String(config.vehicle_key);
      option.textContent = diagnosticConfigurationLabel(config);
      $('diagconfiguration').append(option);
    }
    renderDiagnosticSettings();
    renderDiagnosticPackages();
    updateDiagnosticButtons();
  } catch (error) {
    $('diagcount').textContent = `Catalog unavailable: ${error.message}`;
    $('diagcuwcount').textContent = `Package reference unavailable: ${error.message}`;
  }
}

$('diagscan').addEventListener('click', scanDiagnosticCores);
$('diagconfigscan').addEventListener('click', scanDiagnosticConfiguration);
$('diagconfigcancel').addEventListener('click', () => diagnosticScanController?.abort());
$('diagecu').addEventListener('change', renderDiagnosticSettings);
$('diagsearch').addEventListener('input', renderDiagnosticSettings);
$('diagcuwcid').addEventListener('input', renderDiagnosticPackages);
$('diagconfiguration').addEventListener('change', renderDiagnosticConfiguration);
$('diagmonitorcore').addEventListener('change', renderDiagnosticMonitorReference);
$('diagmonitorsearch').addEventListener('input', renderDiagnosticMonitorReference);
$('diagactivecore').addEventListener('change', renderDiagnosticActiveRecords);
$('diagactivetable').addEventListener('change', renderDiagnosticActiveRecords);
$('diagactivesearch').addEventListener('input', renderDiagnosticActiveRecords);
$('diagmanagementsearch').addEventListener('input', renderDiagnosticManagementReferences);
$('diagddbsearch').addEventListener('input', renderDiagnosticDDBManifest);
$('diagactivelabelsearch')?.addEventListener('input', renderDiagnosticNativeLabels);
$('diagtracefile').addEventListener('change', () => {
  const file = $('diagtracefile').files?.[0];
  $('diagtracereview').disabled = !file;
  $('diagtracestatus').textContent = file ? `${file.name} selected.` : 'No trace selected.';
});
$('diagtracereview').addEventListener('click', reviewDiagnosticTrace);
document.addEventListener('change', () => {
  if (diagnosticLiveTransport && diagnosticLiveTransport !== transportValue()) {
    diagnosticLiveTransport = null;
    resetRecording();
    $('diaglivebody').replaceChildren();
    filterDiagnosticLiveRows();
    $('diaglivestatus').textContent = 'Adapter changed. Read live data again.';
  }
  if (configurationScanTransport && configurationScanTransport !== transportValue()) {
    configurationScanTransport = null;
    $('diagscanrows').replaceChildren();
    $('diagscanprogress').hidden = true;
    $('diagscansummary').textContent = 'Adapter changed. Run a new check.';
  }
  if (diagnosticTransport && diagnosticTransport !== transportValue()) {
    diagnosticTransport = null;
    $('diagrows').replaceChildren();
    $('diagsummary').textContent = 'Adapter changed. Run a new scan.';
  }
});
updateDiagnosticButtons();
loadDiagnosticCatalog();

function diagnosticParameterKey(parameter) {
  return `${parameter.id}:${parameter.signal_key}`;
}

function filterDiagnosticLiveRows() {
  const query = $('diaglivefilter').value.trim().toLowerCase();
  const availableOnly = $('diagliveavailable').checked;
  let visible = 0;
  const rows = $('diaglivebody').children;
  for (const row of rows) {
    row.hidden = !row.dataset.search.includes(query) || (availableOnly && row.dataset.available !== 'true');
    if (!row.hidden) visible++;
  }
  $('diaglivecount').textContent = `${visible} of ${rows.length} measurements`;
}

let liveRecording = null;

function reviewMeasurement() {
  const body = $('diagseriesbody');
  body.replaceChildren();
  if (!liveRecording) return;
  const origin = Date.parse(liveRecording.events[0].at);
  for (const event of liveRecording.events) {
    if (diagnosticParameterKey(event) !== $('diagseries').value) continue;
    const row = document.createElement('tr');
    row.append(diagnosticCell(((Date.parse(event.at) - origin) / 1000).toFixed(3)),
      diagnosticCell(event.value ?? '—'), diagnosticCell(event.unit || '—'),
      diagnosticCell(event.state === 'live' ? 'Recorded' : event.state));
    body.append(row);
  }
}
$('diagseries').addEventListener('change', reviewMeasurement);

function resetRecording() {
  $('diagreview').hidden = true;
  $('diagseries').replaceChildren();
  $('diagseriesbody').replaceChildren();
  liveRecording = null;
  $('diagliveexport').disabled = true;
  $('diagrecording').textContent = 'No recording saved in memory.';
}

$('diagliveexport').addEventListener('click', () => {
  if (!liveRecording) return;
  const url = URL.createObjectURL(new Blob([JSON.stringify(liveRecording,null,2)], {type:'application/json'}));
  const link = document.createElement('a');
  link.href = url;
  link.download = 'yotaflash-' + liveRecording.module + '-' + liveRecording.started.replace(/[:.]/g,'-') + '.json';
  link.click();
  setTimeout(() => URL.revokeObjectURL(url),1000);
});

async function startDiagnosticLive() {
  if (busy) return;
  const transport = transportValue();
  resetRecording();
  diagnosticLiveTransport = transport;
  const target = $('diaglivetarget').value;
  const recording = {schema_version:1,module:target,started:new Date().toISOString(),
    state:'incomplete',parameters:[],events:[]};
  let samples = 0;
  setBusy(true);
  $('diaglivebody').replaceChildren();
  filterDiagnosticLiveRows();
  $('diaglivestatus').textContent = `Checking ${target} data-list support…`;
  const rows = new Map();
  let reader, finished = false;
  try {
    const response = await api('/api/diagnostics/live', {method:'POST', body:JSON.stringify({transport,target})});
    if (!response.ok) { const e = await response.json(); throw new Error(e.error || 'Live data failed'); }
    reader = response.body.getReader();
    await readDiagnosticEvents(reader, e => {
      if (e.type === 'started') {
        diagnosticLiveJob = e.job;
        recording.source_sha256 = e.source_sha256;
        $('diaglivestop').disabled = false;
        updateDiagnosticButtons();
      } else if (e.type === 'parameter') {
        const p = e.parameter;
        recording.parameters.push({parameter:p,state:e.state,at:e.at});
        const row = document.createElement('tr');
        row.title = `DID ${p.id}`;
        row.dataset.search = `${p.name} ${p.unit} ${p.id}`.toLowerCase();
        row.dataset.available = String(e.state === 'supported');
        const state = {supported:'Waiting for first sample', unsupported:'Not supported by this response', not_advertised:'Not advertised', unknown:'Support unknown'}[e.state] || 'Unknown';
        row.append(diagnosticCell(p.name), diagnosticCell('—',true), diagnosticCell(p.unit), diagnosticCell(state), diagnosticCell('—'));
        rows.set(diagnosticParameterKey(p), row); $('diaglivebody').append(row);
        filterDiagnosticLiveRows();
      } else if (e.type === 'sample') {
        const row = rows.get(diagnosticParameterKey(e.parameter));
        if (!row) throw new Error('Sample has no declared parameter');
        row.children[1].textContent = e.value;
        row.children[2].textContent = e.unit || e.parameter.unit;
        row.children[3].textContent = 'Live';
        row.children[4].textContent = new Date(e.at).toLocaleTimeString();
        row.dataset.available = 'true';
        filterDiagnosticLiveRows();
        $('diaglivestatus').textContent = `Sampling ${target} data on ${transport}. Automatically stops after 30 seconds.`;
      } else if (e.type === 'availability') {
        const row = rows.get(diagnosticParameterKey(e.parameter));
        if (!row) throw new Error('Availability has no declared parameter');
        row.children[1].textContent = '—';
        row.children[3].textContent = e.state === 'unsupported' ? 'Not supported by this response' : 'Support unknown';
        row.children[4].textContent = new Date(e.at).toLocaleTimeString();
        row.dataset.available = 'false';
        filterDiagnosticLiveRows();
      } else if (e.type === 'finished') {
        recording.state = e.state;
        recording.detail = e.detail;
        finished = true;
        $('diaglivestatus').textContent = e.detail;
        if (e.state === 'error') throw new Error(e.detail);
      }
      if (e.type === 'sample' || e.type === 'availability') {
        recording.events.push({at:e.at,id:e.parameter.id,signal_key:e.parameter.signal_key,
          state:e.state,value:e.value ?? null,unit:e.type === 'sample' ? e.unit || e.parameter.unit : null});
        if (e.type === 'sample') samples++;
        $('diagrecording').textContent = 'Recording · ' + samples + ' samples';
      }
    });
    if (!finished) throw new Error('Stream ended before session cleanup was confirmed');
  } catch (error) {
    $('diaglivestatus').textContent = `Live data stopped: ${error.message}`;
  } finally {
    recording.finished = new Date().toISOString();
    if (recording.events.length) {
      liveRecording = recording;
      const keys = new Set(recording.events.map(diagnosticParameterKey));
      for (const {parameter} of recording.parameters) {
        const key = diagnosticParameterKey(parameter);
        if (!keys.has(key)) continue;
        const option = document.createElement('option');
        option.value = key;
        option.textContent = parameter.name + ' · ' + parameter.id;
        $('diagseries').append(option);
      }
      $('diagseries').value = diagnosticParameterKey(recording.events[0]);
      $('diagreview').hidden = false;
      reviewMeasurement();
      $('diagliveexport').disabled = false;
      $('diagrecording').textContent = target + ' · ' + samples + ' samples · ' + recording.state + ' · Save before starting another read or changing ECU.';
    }
    if (reader) { try { await reader.cancel(); } catch (_) {} }
    for (const row of rows.values()) if (row.children[3].textContent === 'Live') row.children[3].textContent = 'Last sample';
    diagnosticLiveJob = null;
    setBusy(false);
  }
}

async function stopDiagnosticLive() {
  if (!diagnosticLiveJob) return;
  $('diaglivestop').disabled = true;
  $('diaglivestatus').textContent = 'Stopping polling and restoring the default session…';
  try {
    const response = await api(`/api/diagnostics/live-stop?job=${encodeURIComponent(diagnosticLiveJob)}`, {method:'POST'});
    if (!response.ok) { const e = await response.json(); throw new Error(e.error || 'Stop failed'); }
  } catch (error) {
    $('diaglivestatus').textContent = error.message;
    $('diaglivestop').disabled = false;
  }
}
$('diaglivestart').addEventListener('click', startDiagnosticLive);
$('diaglivestop').addEventListener('click', stopDiagnosticLive);
$('diaglivefilter').addEventListener('input', filterDiagnosticLiveRows);
$('diagliveavailable').addEventListener('change', filterDiagnosticLiveRows);
$('diagdtcreflookup').addEventListener('click', lookupDiagnosticDTCReference);
$('diaglivetarget').addEventListener('change', () => {
  resetRecording();
  $('diaglivebody').replaceChildren();
  filterDiagnosticLiveRows();
  $('diaglivestatus').textContent = 'ECU changed. Read live data again.';
});
