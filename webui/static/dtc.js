// Diagnostics page: read the engine ECM's trouble codes, list and clear them,
// read its readiness monitors, and reset learned values.
// Shares app.js's globals ($, api, transportValue, log, toast, setBusy, busy).

// Short meanings of common generic SAE J2012 codes (the ECM's own numbering
// for UDS codes uses the same base codes plus a failure type).
const DTC_TEXT = {
  P0010: 'Intake camshaft actuator circuit, bank 1', P0013: 'Exhaust camshaft actuator circuit, bank 1',
  P0020: 'Intake camshaft actuator circuit, bank 2', P0023: 'Exhaust camshaft actuator circuit, bank 2',
  P0087: 'Fuel rail pressure too low', P0100: 'Mass air flow sensor circuit', P0102: 'Mass air flow sensor circuit low',
  P0110: 'Intake air temperature sensor circuit', P0113: 'Intake air temperature sensor circuit high',
  P0115: 'Engine coolant temperature sensor circuit', P0118: 'Engine coolant temperature sensor circuit high',
  P0120: 'Throttle/pedal position sensor A circuit', P0123: 'Throttle/pedal position sensor A circuit high',
  P0171: 'System too lean, bank 1', P0174: 'System too lean, bank 2',
  P0190: 'Fuel rail pressure sensor circuit', P0193: 'Fuel rail pressure sensor circuit high',
  P0300: 'Random or multiple cylinder misfire', P0335: 'Crankshaft position sensor A circuit',
  P0338: 'Crankshaft position sensor A circuit high', P0340: 'Camshaft position sensor A circuit, bank 1',
  P0343: 'Camshaft position sensor A circuit high, bank 1', P0345: 'Camshaft position sensor A circuit, bank 2',
  P0348: 'Camshaft position sensor A circuit high, bank 2', P0365: 'Camshaft position sensor B circuit, bank 1',
  P0368: 'Camshaft position sensor B circuit high, bank 1', P0390: 'Camshaft position sensor B circuit, bank 2',
  P0393: 'Camshaft position sensor B circuit high, bank 2', P0420: 'Catalyst efficiency below threshold, bank 1',
  P0430: 'Catalyst efficiency below threshold, bank 2', P0442: 'EVAP system small leak',
  P0450: 'EVAP pressure sensor circuit', P0453: 'EVAP pressure sensor circuit high', P0455: 'EVAP system large leak',
  P0504: 'Brake switch A/B correlation', P0560: 'System voltage', P0562: 'System voltage low',
  P0597: 'Thermostat heater control circuit open', P0598: 'Thermostat heater control circuit low',
  P0657: 'Actuator supply voltage A circuit', P0658: 'Actuator supply voltage A circuit low',
  P0705: 'Transmission range sensor circuit', P2120: 'Throttle/pedal position sensor D circuit',
  P2122: 'Throttle/pedal position sensor D circuit low', P2125: 'Throttle/pedal position sensor E circuit',
  P2127: 'Throttle/pedal position sensor E circuit low', P2135: 'Throttle position sensors A/B voltage correlation',
  P2138: 'Pedal position sensors D/E voltage correlation', U0100: 'Lost communication with ECM/PCM',
  U0101: 'Lost communication with TCM', U0155: 'Lost communication with instrument cluster',
};
// Failure type bytes (the part after the dash) the bench ECM reports.
const FTB_TEXT = {
  0x04: 'internal failure', 0x07: 'mechanical failure', 0x11: 'short to ground', 0x12: 'short to battery',
  0x13: 'open circuit', 0x14: 'short to ground or open', 0x15: 'short to battery or open', 0x18: 'current low',
  0x19: 'current high', 0x1b: 'resistance high', 0x1c: 'voltage out of range', 0x1f: 'intermittent',
  0x23: 'stuck low', 0x24: 'stuck high', 0x2a: 'stuck in range', 0x2b: 'signals cross-coupled', 0x31: 'no signal',
  0x47: 'watchdog failure', 0x62: 'signal compare failure', 0x72: 'stuck open', 0x73: 'stuck closed',
  0x77: 'position not reached', 0x81: 'invalid data received', 0x87: 'missing message',
};

let dtcs = [];
let dtcRead = false;
const dtcSelected = new Set();

function describe(d) {
  const text = DTC_TEXT[d.code] || '—';
  return d.uds && FTB_TEXT[d.ftb] ? `${text} · ${FTB_TEXT[d.ftb]}` : text;
}

function badge(text, kind) {
  const b = document.createElement('span');
  b.className = `badge badge-soft badge-sm whitespace-nowrap ${kind}`;
  b.textContent = text;
  return b;
}

function renderDtcs() {
  const rows = dtcs.map((d) => {
    const tr = document.createElement('tr');
    const pick = document.createElement('input');
    Object.assign(pick, { type: 'checkbox', className: 'checkbox checkbox-sm', checked: dtcSelected.has(d.id) });
    // Only UDS codes have the three bytes UDS 14 needs; OBD codes clear with Clear all.
    pick.disabled = !d.uds;
    pick.title = d.uds ? `Select ${d.id}` : 'OBD codes clear only with Clear all';
    pick.addEventListener('change', () => {
      if (pick.checked) dtcSelected.add(d.id); else dtcSelected.delete(d.id);
      updateDtcButtons();
    });
    const status = document.createElement('div');
    status.className = 'flex min-w-56 flex-wrap gap-1';
    if (d.status & 0x80) status.append(badge('MIL', 'badge-error'));
    if (d.status & 0x08) status.append(badge('Confirmed', 'badge-warning'));
    if (d.status & 0x04) status.append(badge('Pending', 'badge-info'));
    if (d.status & 0x01) status.append(badge('Failing now', 'badge-error'));
    if (!(d.status & 0x0d) && d.status & 0x20) status.append(badge('History', ''));
    if (d.obd.includes('permanent')) status.append(badge('Permanent', 'badge-error'));
    const cells = [pick, d.uds ? d.id : d.code, describe(d), status,
      [d.uds ? 'UDS' : '', ...d.obd.map((m) => `OBD ${m}`)].filter(Boolean).join(' · ')];
    for (const content of cells) {
      const td = document.createElement('td');
      if (typeof content === 'string') td.textContent = content; else td.append(content);
      tr.append(td);
    }
    tr.cells[1].className = 'font-mono whitespace-nowrap';
    tr.cells[2].className = 'min-w-56';
    tr.cells[4].className = 'min-w-32 text-xs text-base-content/60';
    return tr;
  });
  $('dtcrows').replaceChildren(...rows);
  updateDtcButtons();
}

function updateDtcButtons() {
  for (const id of [...dtcSelected]) if (!dtcs.some((d) => d.id === id)) dtcSelected.delete(id);
  const selectable = dtcs.filter((d) => d.uds);
  $('dtcclear').disabled = busy || dtcSelected.size === 0;
  $('dtcclear').textContent = dtcSelected.size ? `Clear selected (${dtcSelected.size})` : 'Clear selected';
  $('dtcclearall').disabled = busy || !dtcRead;
  $('dtcall').disabled = busy || selectable.length === 0;
  $('dtcall').checked = selectable.length > 0 && dtcSelected.size === selectable.length;
  $('dtcall').indeterminate = dtcSelected.size > 0 && dtcSelected.size < selectable.length;
}

async function readCodes() {
  setBusy(true);
  setLink('busy');
  log('reading trouble codes on ' + transportValue());
  try {
    const r = await (await api('/api/dtc/read', { method: 'POST', body: JSON.stringify({ transport: transportValue() }) })).json();
    if (r.error) throw new Error(r.error);
    dtcs = r.dtcs;
    dtcRead = true;
    const uds = dtcs.filter((d) => d.uds).length;
    const obd = dtcs.filter((d) => d.obd.length).length;
    $('dtcsummary').textContent = dtcs.length
      ? `${uds} UDS code${uds === 1 ? '' : 's'} · ${obd} reported by OBD · read ${new Date().toLocaleTimeString([], { hour12: false })}`
      : `No codes · read ${new Date().toLocaleTimeString([], { hour12: false })}`;
    log(`trouble codes: ${uds} UDS, ${obd} OBD`);
    setLink('ok');
    renderDtcs();
  } catch (e) {
    setLink('err');
    log('trouble code read failed: ' + e.message);
    toast('Read failed: ' + e.message, 'error');
  }
  setBusy(false);
}

let dtcPending = null; // what the confirmation dialog will clear

function askClear(all) {
  dtcPending = all ? { all: true } : { codes: [...dtcSelected] };
  $('dtcctitle').textContent = all ? 'Clear every trouble code?' : `Clear ${dtcSelected.size} selected code${dtcSelected.size === 1 ? '' : 's'}?`;
  $('dtccbody').textContent = all
    ? 'As Techstream does, YotaFlash puts the engine and then the transmission in the default session and sends OBD mode 04 to each, clearing their codes, freeze frames and readiness monitors. Permanent codes stay.'
    : `${dtcPending.codes.join(', ')}. The bench 04B82 ECM refuses individual clears; if it does, use Clear all.`;
  $('dtcconfirm').showModal();
}

async function clearCodes() {
  $('dtcconfirm').close();
  const request = dtcPending;
  setBusy(true);
  log(request.all ? 'clearing all trouble codes' : `clearing ${request.codes.join(', ')}`);
  try {
    const r = await (await api('/api/dtc/clear', { method: 'POST', body: JSON.stringify({ transport: transportValue(), ...request }) })).json();
    if (r.error) throw new Error(r.error);
    log(`trouble codes cleared (${r.method})`);
    toast(`Codes cleared · ${r.method}`, 'success');
    dtcSelected.clear();
  } catch (e) {
    log('clear failed: ' + e.message);
    toast(e.message, 'error');
  }
  setBusy(false);
  await readCodes(); // show what the ECM reports now
  if (readinessRead) await readReadiness();
}

$('dtcread').addEventListener('click', readCodes);
$('dtcclear').addEventListener('click', () => askClear(false));
$('dtcclearall').addEventListener('click', () => askClear(true));
$('dtcgo').addEventListener('click', clearCodes);
$('dtccancel').addEventListener('click', () => $('dtcconfirm').close());
$('dtcall').addEventListener('change', () => {
  dtcSelected.clear();
  if ($('dtcall').checked) dtcs.filter((d) => d.uds).forEach((d) => dtcSelected.add(d.id));
  renderDtcs();
});
updateDtcButtons();

// ---- readiness ---------------------------------------------------------------
// OBD mode 01 PIDs 01 (since the codes were cleared) and 41 (this drive cycle),
// from POST /api/readiness.
let readinessRead = false;

function readinessRow(m, thisCycle) {
  const tr = document.createElement('tr');
  const name = document.createElement('td');
  name.textContent = m.name;
  if (m.continuous) {
    const note = document.createElement('span');
    note.className = 'ml-2 text-xs text-base-content/50';
    note.textContent = 'continuous';
    name.append(note);
  }
  const since = document.createElement('td');
  since.append(m.complete ? badge('Complete', 'badge-success') : badge('Incomplete', 'badge-warning'));
  const cycle = document.createElement('td');
  if (!thisCycle) cycle.textContent = '—';
  else if (m.cycleComplete) cycle.append(badge('Complete', 'badge-success'));
  else if (m.enabled) cycle.append(badge('Incomplete', 'badge-info'));
  else cycle.append(badge('Disabled', ''));
  cycle.title = thisCycle ? '' : 'The ECM did not answer PID 41';
  tr.append(name, since, cycle);
  return tr;
}

async function readReadiness() {
  setBusy(true);
  setLink('busy');
  log('reading readiness monitors on ' + transportValue());
  try {
    const r = await (await api('/api/readiness', { method: 'POST', body: JSON.stringify({ transport: transportValue() }) })).json();
    if (r.error) throw new Error(r.error);
    readinessRead = true;
    const done = r.monitors.filter((m) => m.complete).length;
    const time = new Date().toLocaleTimeString([], { hour12: false });
    $('readysummary').textContent = `MIL ${r.mil ? 'on' : 'off'} · ${r.codes} emission code${r.codes === 1 ? '' : 's'} · `
      + `${done} of ${r.monitors.length} monitors complete since the last clear · read ${time}`;
    $('readyrows').replaceChildren(...r.monitors.map((m) => readinessRow(m, r.thisCycle)));
    log(`readiness: ${done} of ${r.monitors.length} complete, MIL ${r.mil ? 'on' : 'off'}`);
    setLink('ok');
  } catch (e) {
    setLink('err');
    log('readiness read failed: ' + e.message);
    toast('Read failed: ' + e.message, 'error');
  }
  setBusy(false);
}

$('readyread').addEventListener('click', readReadiness);

// ---- learned values --------------------------------------------------------
// Techstream's learned-value resets (POST /api/learning/reset): the engine's
// routine 0x1183 with an OBD clear, and the TCM's Reset Memory, 0x1187.
let learnModule = '';

function askLearningReset(module) {
  learnModule = module;
  const engine = module === 'engine';
  $('learnctitle').textContent = engine ? 'Reset the engine\'s learned values?' : 'Reset the TCM\'s learned values?';
  $('learncbody').textContent = engine
    ? 'The engine ECM forgets its learned values (routine 0x1183), and its trouble codes, freeze frames and readiness monitors are cleared, as Techstream does.'
    : 'The transmission forgets its learned shift and lock-up values (Reset Memory, routine 0x1187). Shifts can feel firm until it relearns.';
  $('learngo').textContent = engine ? 'Reset engine' : 'Reset TCM';
  $('learnconfirm').showModal();
}

async function runLearningReset() {
  $('learnconfirm').close();
  const module = learnModule;
  const label = module === 'engine' ? 'engine' : 'TCM';
  setBusy(true);
  log(`resetting the ${label}'s learned values on ${transportValue()}`);
  try {
    const r = await (await api('/api/learning/reset', { method: 'POST', body: JSON.stringify({ transport: transportValue(), module }) })).json();
    if (r.error) throw new Error(r.error);
    (r.notes || []).forEach((n) => log(n));
    log(`${label} learned values reset`);
    toast(`${label === 'engine' ? 'Engine' : 'TCM'} learned values reset`, 'success');
  } catch (e) {
    log(`${label} reset failed: ${e.message}`);
    toast(`Reset failed: ${e.message}`, 'error');
  } finally {
    setBusy(false);
  }
}

$('learnengine').addEventListener('click', () => askLearningReset('engine'));
$('learntcm').addEventListener('click', () => askLearningReset('transmission'));
$('learncancel').addEventListener('click', () => $('learnconfirm').close());
$('learngo').addEventListener('click', runLearningReset);
