// Stored snapshots remain separate from live measurements and fault status.
function renderFreezeFrames(report) {
  const containers = [];
  for (const record of report.records || []) {
    const section = document.createElement('section');
    section.className = 'mb-4 overflow-x-auto';
    const heading = document.createElement('h4');
    heading.className = 'mb-2 font-semibold';
    const source = record.source === 'record-number' ? 'Record-number lookup' : 'DTC-linked';
    heading.textContent = `${record.dtc} · snapshot ${record.number} · ${source}`;
    const table = document.createElement('table');
    table.className = 'table table-sm';
    const header = document.createElement('tr');
    for (const label of ['Measurement', 'Stored value', 'Unit', 'Captured bytes']) {
      const th = document.createElement('th'); th.textContent = label; header.append(th);
    }
    const head = document.createElement('thead'); head.append(header); table.append(head);
    const body = document.createElement('tbody');
    for (const value of record.values) {
      const row = document.createElement('tr');
      for (const content of [value.name || `Field ${value.id}`,
        value.state === 'decoded' ? value.value : ({error:'Cannot decode', unsupported:'Not supported in this snapshot', unknown:'Availability unknown'})[value.state] || 'Raw data only',
        value.unit || '—', `${value.id}: ${value.raw.toUpperCase()}`]) {
        const td = document.createElement('td'); td.textContent = content; row.append(td);
      }
      if (value.detail) row.title = value.detail;
      body.append(row);
    }
    table.append(body); section.append(heading, table);
    if (!record.values.length) {
      const empty = document.createElement('p'); empty.textContent = 'This snapshot contains no measurement fields.'; section.append(empty);
    }
    containers.push(section);
  }
  $('freezerecords').replaceChildren(...containers);
  const read = report.read_at ? ` · read ${new Date(report.read_at).toLocaleTimeString([], {hour12:false})}` : '';
  const paths = (report.paths || []).map(path => `${path.name === 'record-number' ? 'Record-number lookup' : 'DTC-linked'}: ${path.detail}`).join(' ');
  $('freezesummary').textContent = (report.detail || 'Snapshot read did not complete.') + (paths ? ` ${paths}` : '') + read;
}

async function readFreezeFrames() {
  if (busy) return;
  setBusy(true); setLink('busy');
  // Clear old results before a new adapter read, so failure cannot leave an
  // earlier vehicle's snapshots looking current.
  renderFreezeFrames({detail:'Reading stored engine snapshots…', records:[]});
  try {
    const response = await api('/api/diagnostics/freeze', {method:'POST', body:JSON.stringify({transport:transportValue()})});
    const report = await response.json();
    if (report.error) throw new Error(report.error);
    renderFreezeFrames(report);
    setLink(response.ok ? 'ok' : 'err');
    log(report.detail);
  } catch (error) {
    renderFreezeFrames({detail:`Could not read freeze frames: ${error.message}`, records:[]});
    setLink('err');
    log(`freeze-frame read failed: ${error.message}`);
  } finally { setBusy(false); }
}
$('freezeread').addEventListener('click', readFreezeFrames);
