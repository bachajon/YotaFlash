// A saved report is a timestamped observation, never a persistent vehicle state.
let powertrainReport = null;
function renderPowertrainReport(report) {
  powertrainReport = report.schema_version === 1 ? report : null;
  $('healthexport').disabled = !powertrainReport;
  const sections = [];
  const states = {complete:'Read completed',not_checked:'Not checked',no_response:'No response',refused:'Request refused',unsupported:'Not supported',error:'Read failed'};
  for (const module of report.modules || []) {
    const section = document.createElement('section');
    section.className = 'overflow-x-auto';
    const heading = document.createElement('h3');
    heading.className = 'font-semibold';
    heading.textContent = `${module.module.name} · ${states[module.state] || module.state}`;
    const detail = document.createElement('p');
    detail.className = 'text-sm text-base-content/60 mb-2';
    detail.textContent = module.detail;
    section.append(heading,detail);
    if (module.availability != null) {
      const availability = document.createElement('p');
      availability.className = 'text-sm text-base-content/60 mb-2';
      availability.textContent = `Status availability: 0x${module.availability.toString(16).toUpperCase().padStart(2,'0')} · requested: 0x${module.profile.request_mask.toString(16).toUpperCase().padStart(2,'0')}`;
      section.append(availability);
    }
    if (module.faults.length) {
      const table = document.createElement('table'); table.className = 'table table-sm';
      const head = document.createElement('thead'), header = document.createElement('tr');
      for (const text of ['Code','Description','Test failed','Pending','Confirmed','Raw status']) {
        const th = document.createElement('th');th.textContent=text;header.append(th);
      }
      head.append(header);table.append(head);
      const body = document.createElement('tbody');
      for (const fault of module.faults) {
        const row = document.createElement('tr');
        const status = Object.fromEntries(fault.status.map(s=>[s.name,s.state]));
        const labels = {set:'Yes',clear:'No',unavailable:'Not available'};
        const description = fault.description ? [fault.description.name,fault.description.failure_type].filter(Boolean).join(' ') : 'Description not resolved';
        for (const text of [fault.id,description,...['test_failed','pending','confirmed'].map(k=>labels[status[k]] || 'Unknown'),`0x${fault.raw_status.toString(16).toUpperCase().padStart(2,'0')}`]) {
          const td = document.createElement('td');td.textContent=text;row.append(td);
        }
        body.append(row);
      }
      table.append(body);section.append(table);
    }
    sections.push(section);
  }
  $('healthmodules').replaceChildren(...sections);
  const time = report.finished ? ` · read ${new Date(report.finished).toLocaleTimeString([], {hour12:false})}` : '';
  $('healthsummary').textContent = (report.detail || 'Fault read did not complete.') + time;
}
async function readPowertrainReport() {
  if (busy) return;
  setBusy(true);setLink('busy');
  renderPowertrainReport({detail:'Reading engine and transmission faults…',modules:[]});
  try {
    const response = await api('/api/diagnostics/health',{method:'POST',body:JSON.stringify({transport:transportValue()})});
    const report = await response.json();
    if (report.error) throw new Error(report.error);
    renderPowertrainReport(report);
    setLink(response.ok ? 'ok' : 'err');log(report.detail);
  } catch (error) {
    renderPowertrainReport({detail:`Could not read powertrain faults: ${error.message}`,modules:[]});
    setLink('err');log(`powertrain fault read failed: ${error.message}`);
  } finally { setBusy(false); }
}
function savePowertrainReport() {
  if (!powertrainReport) return;
  const url = URL.createObjectURL(new Blob([JSON.stringify(powertrainReport,null,2)+'\n'],{type:'application/json'}));
  const link = document.createElement('a');
  link.href = url;link.download = 'yotaflash-powertrain-faults-'+powertrainReport.started.replace(/[:.]/g,'-')+'.json';
  link.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
}
$('healthread').addEventListener('click',readPowertrainReport);
$('healthexport').addEventListener('click',savePowertrainReport);
let diagnosticSnapshot = null;
async function captureDiagnosticSnapshot() {
  const button = $('diagsnapshot'), summary = $('diagsnapshotsummary');
  button.disabled = true;
  summary.textContent = 'Capturing reviewed discovery and health paths…';
  try {
    const response = await api('/api/diagnostics/snapshot',{method:'POST',body:JSON.stringify({transport:transportValue()})});
    const result = await response.json();
    if (!response.ok && result.state !== 'partial') throw new Error(result.error || result.detail || 'Snapshot failed');
    diagnosticSnapshot = result;
    $('diagsnapshotdownload').disabled = false;
    const monitors = result.readiness?.monitors?.length || 0;
    summary.textContent = `${result.state}: discovery ${(result.discovery.observations || []).length} route(s), powertrain ${(result.powertrain.modules || []).length} module(s), readiness ${monitors} monitor(s). ${result.detail}`;
  } catch (error) { summary.textContent = `Snapshot failed: ${error.message}`; }
  finally { button.disabled = false; }
}
if ($('diagsnapshot') && $('diagsnapshotdownload')) {
  $('diagsnapshot').addEventListener('click',captureDiagnosticSnapshot);
  $('diagsnapshotdownload').addEventListener('click',()=>{
    if (!diagnosticSnapshot) return;
    const url = URL.createObjectURL(new Blob([JSON.stringify(diagnosticSnapshot,null,2)+'\n'],{type:'application/json'}));
    const link = document.createElement('a'); link.href=url; link.download='yotaflash-diagnostic-snapshot.json'; link.click();
    setTimeout(()=>URL.revokeObjectURL(url),1000);
  });
}

async function compareDiagnosticSnapshots() {
  const beforeFile = $('diagsnapshotbefore')?.files?.[0];
  const afterFile = $('diagsnapshotafter')?.files?.[0];
  if (!beforeFile || !afterFile) return;
  const output = $('diagsnapshotcomparison');
  try {
    const [before, after] = await Promise.all([beforeFile.text(), afterFile.text()].map(text => JSON.parse(text)));
    const beforeObs = Object.fromEntries((before.discovery?.observations || []).map(o => [o.module?.id || o.module?.name, o.state]));
    const afterObs = Object.fromEntries((after.discovery?.observations || []).map(o => [o.module?.id || o.module?.name, o.state]));
    const routeChanges = Object.keys({...beforeObs,...afterObs}).filter(key => beforeObs[key] !== afterObs[key]);
    const codes = report => new Set((report.powertrain?.modules || []).flatMap(m => (m.faults || []).map(f => f.id)));
    const beforeCodes = codes(before), afterCodes = codes(after);
    const added = [...afterCodes].filter(code => !beforeCodes.has(code));
    const cleared = [...beforeCodes].filter(code => !afterCodes.has(code));
    output.textContent = `Compared snapshots · ${routeChanges.length} observed route state change(s) · added DTCs: ${added.length ? added.join(', ') : 'none'} · absent from after report: ${cleared.length ? cleared.join(', ') : 'none'}. Missing observations are not interpreted as absence.`;
  } catch (error) { output.textContent = `Comparison failed: ${error.message}`; }
}
if ($('diagsnapshotbefore') && $('diagsnapshotafter') && $('diagsnapshotcompare')) {
  const updateCompare = () => {
    $('diagsnapshotcompare').disabled = !($('diagsnapshotbefore').files?.[0] && $('diagsnapshotafter').files?.[0]);
    $('diagsnapshotcomparison').textContent = $('diagsnapshotcompare').disabled ? 'Select before and after snapshots.' : 'Ready to compare.';
  };
  $('diagsnapshotbefore').addEventListener('change', updateCompare);
  $('diagsnapshotafter').addEventListener('change', updateCompare);
  $('diagsnapshotcompare').addEventListener('click', compareDiagnosticSnapshots);
}
