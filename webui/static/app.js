const TOKEN = document.querySelector('meta[name=yf-token]').content;
const $ = (id) => document.getElementById(id);
const api = (path, opts = {}) =>
  fetch(path, { ...opts, headers: { 'X-YF-Token': TOKEN, 'Content-Type': 'application/json', ...(opts.headers || {}) } });

const vinEditButton = $('vinedit-template').content.firstElementChild.cloneNode(true);

let currentJob = null;
let es = null;
let busy = false;
let defaultTransport = '';

const spaceHex = (h) => (h.match(/../g) || []).join(' ').toUpperCase();
const fmtBytes = (n) => (n >= 1048576 ? (n / 1048576).toFixed(2) + ' MiB' : n >= 1024 ? Math.round(n / 1024) + ' KiB' : n + ' B');
// short name for a transport: the port of a USB adapter, the driver of a J2534 DLL
const adapterLabel = (t) => {
  if (t === 'sim://') return 'Virtual ECU';
  if (t.startsWith('serial://')) return t.slice(9).replace(/^\/dev\//, '');
  if (t.startsWith('j2534dll://')) {
    try { return 'J2534 · ' + decodeURIComponent(t.slice(11)); } catch { return t; }
  }
  return t;
};
const fmtRate = (kib) => (kib >= 1024 ? `${(kib / 1024).toFixed(1)} MiB/s` : `${kib.toFixed(1)} KiB/s`);
const fmtTime = (s) => {
  const t = Math.max(0, Math.round(s));
  return t >= 60 ? `${Math.floor(t / 60)}m ${String(t % 60).padStart(2, '0')}s` : `${t}s`;
};

// Class strings are written out in full so the Tailwind build can find them.
const DOT = {
  idle: 'status bg-base-content/50',
  busy: 'status status-warning animate-pulse',
  ok: 'status status-success',
  err: 'status status-error',
};
// The progress bar is two divs rather than <progress>, with no transition:
// Safari animates a native bar's fill (daisyUI adds a transition) and falls far
// behind the value, and any transition stalls whenever the page is not painting.
// Updates arrive about five times a second, which already looks smooth.
const BAR = { run: 'primary', done: 'success', fail: 'error' };
const WBAR = { run: 'error', done: 'success', stop: 'warning' };
const BAR_TRACK = { primary: 'bg-primary/20', success: 'bg-success/20', error: 'bg-error/20', warning: 'bg-warning/20' };
const BAR_FILL = { primary: 'bg-primary', success: 'bg-success', error: 'bg-error', warning: 'bg-warning' };

// setBar moves the bar to pct (when given) and recolors it to tone (when given).
function setBar(pct, tone) {
  if (tone) {
    $('bar').className = `h-2.5 w-full overflow-hidden rounded-full ${BAR_TRACK[tone]}`;
    $('barfill').className = `h-full rounded-full ${BAR_FILL[tone]}`;
  }
  if (pct !== undefined) {
    $('barfill').style.width = `${pct}%`;
    $('bar').setAttribute('aria-valuenow', Math.round(pct));
  }
}
const LINE = { req: 'text-info', ok: 'text-success', neg: 'text-warning', err: 'text-error', meta: 'text-base-content/50' };
const TOAST = {
  info: 'alert alert-info alert-soft text-sm shadow-lg',
  success: 'alert alert-success alert-soft text-sm shadow-lg',
  error: 'alert alert-error alert-soft text-sm shadow-lg',
};

function log(msg) {
  const el = $('log');
  const time = new Date().toLocaleTimeString([], { hour12: false });
  el.textContent += `${time}  ${msg}\n`;
  el.scrollTop = el.scrollHeight;
}

const CONSOLE_LINES = 1000;

// clog adds a line to every CAN log view: the Read & Write page's logger and the console.
function clog(text, kind) {
  for (const box of document.querySelectorAll('.canlog')) {
    box.querySelector('[data-logempty]')?.remove();
    const follow = box.scrollHeight - box.scrollTop - box.clientHeight < 40; // keep a scrolled-back view still
    const line = document.createElement('div');
    line.className = LINE[kind] || '';
    line.textContent = text;
    box.appendChild(line);
    while (box.childElementCount > CONSOLE_LINES) box.firstElementChild.remove();
    if (follow) box.scrollTop = box.scrollHeight;
  }
}

// ---- pages -------------------------------------------------------------------
const PAGES = { rw: 'Read & Write ECU', dtc: 'Trouble codes', console: 'CAN Console', tune: 'Tune', vecu: 'Virtual ECU' };

function route() {
  const page = location.hash.replace(/^#\/?/, '') in PAGES ? location.hash.replace(/^#\/?/, '') : 'rw';
  document.querySelectorAll('[data-page]').forEach((el) => { el.hidden = el.dataset.page !== page; });
  document.querySelectorAll('[data-nav]').forEach((a) => {
    a.classList.toggle('menu-active', a.dataset.nav === page);
    if (a.dataset.nav === page) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  });
  // The tune page fills the space beside the menu: no footer, no gutter above it.
  $('footer').hidden = page === 'tune';
  $('recoverywrap').classList.toggle('pt-6', page !== 'tune');
  $('navtoggle').checked = false; // close the phone menu
  document.title = `${PAGES[page]} · YotaFlash`;
  for (const box of document.querySelectorAll(`[data-page="${page}"] .canlog`)) box.scrollTop = box.scrollHeight;
  document.dispatchEvent(new CustomEvent('pagechange', { detail: page }));
}

// The server records every message on whichever link it has open (identify,
// read, write, recovery, console requests); the console shows them as they happen.
let trafficSeq = 0;
let trafficBusy = false;
let serverOp = '';

function trafficText(l) {
  if (l.kind === 'meta') return '— ' + l.text;
  const more = l.size > l.hex.length / 2 ? ` … ${l.size} B` : '';
  return `${l.kind === 'tx' ? '»' : '‹'} ${l.id}  ${spaceHex(l.hex)}${more}`;
}

async function pollTraffic() {
  if (trafficBusy || document.hidden) return;
  trafficBusy = true;
  try {
    const r = await (await fetch(`/api/traffic?since=${trafficSeq}&token=${TOKEN}`)).json();
    if (r.skipped) clog(`… ${r.skipped} messages not shown`, 'meta');
    for (const l of r.lines) {
      clog(trafficText(l), l.kind === 'meta' ? 'meta' : l.kind === 'tx' ? 'req' : l.hex.startsWith('7f') ? 'neg' : 'ok');
    }
    trafficSeq = r.seq;
    if (serverOp !== (r.operation || '')) {
      serverOp = r.operation || '';
      updateConsoleLock();
    }
  } catch { /* the activity log reports an unreachable server */ }
  trafficBusy = false;
}

// The console is read-only while a read, write, recovery or bus monitor runs, here or in another tab.
function updateConsoleLock() {
  const locked = busy || serverOp !== '';
  $('cmd').disabled = locked;
  $('send').disabled = locked;
  $('cmd').placeholder = serverOp ? `Read-only while the ${serverOp} runs` : typeof targetPlaceholder === 'function' ? targetPlaceholder() : '22 F1 90';
}

function toast(msg, kind = 'info') {
  const el = document.createElement('div');
  el.className = TOAST[kind];
  el.setAttribute('role', 'status');
  el.textContent = msg;
  $('toasts').appendChild(el);
  setTimeout(() => el.remove(), 4500);
}

// which transport the device menu has selected
function transportValue() {
  const picked = document.querySelector('input[name=device]:checked');
  if (!picked || picked.id === 'devnet') return $('transport').value.trim() || $('transport').placeholder;
  return picked.value;
}

const deviceRadios = () => [...document.querySelectorAll('input[name=device]')];

// d.locked greys a row out: a USB port that has not answered a Scan yet.
function deviceRow(d) {
  const label = document.createElement('label');
  label.className = `flex items-start gap-3 rounded-box border border-base-content/10 bg-base-200 p-3 transition-colors has-checked:border-primary/60 ${d.locked ? 'cursor-not-allowed opacity-50' : 'cursor-pointer'}`;
  const radio = document.createElement('input');
  Object.assign(radio, { type: 'radio', name: 'device', value: d.transport, disabled: busy || !!d.locked, className: 'radio radio-sm radio-primary mt-0.5' });
  if (d.locked) radio.dataset.locked = '1';
  const text = document.createElement('span');
  text.className = 'min-w-0';
  const name = document.createElement('span');
  name.className = 'block truncate font-mono text-sm';
  name.textContent = d.name;
  text.append(name);
  if (d.detail) {
    const detail = document.createElement('span');
    detail.className = 'mt-0.5 block truncate text-xs text-base-content/55';
    detail.textContent = d.detail;
    text.append(detail);
  }
  label.append(radio, text);
  return label;
}

// The last Scan's result per USB port. Listing on menu open never opens a port,
// so a port can be picked only after it answered a Scan; ports that did not
// answer stay hidden until the next Scan.
let probed = new Map();

function renderDevices(list, j2534) {
  const picked = document.querySelector('input[name=device]:checked');
  const keep = picked && picked.id !== 'sim' && picked.id !== 'devnet' ? picked.value : null;
  // A selected adapter this scan missed stays listed, so the choice never changes on its own.
  if (keep && !list.some((d) => d.transport === keep)) {
    const kind = keep.startsWith('j2534dll://') ? 'j2534' : 'usb';
    list.push({ transport: keep, kind, name: adapterLabel(keep).replace(/^J2534 · /, ''), detail: 'Not detected in the last scan' });
  }
  const usb = list.filter((d) => d.kind === 'usb').map((d) => {
    const p = probed.get(d.transport) || d;
    const detail = p.probe === 'busy' ? ['In use, not checked', p.detail] : [p.detail];
    // The selected port stays usable even if it was never scanned (-transport preselects one).
    return { ...p, locked: p.probe !== 'slcan' && d.transport !== keep, detail: detail.filter(Boolean).join(' · ') };
  });
  const shown = usb.filter((d) => d.probe !== 'none' || d.transport === keep);
  const hidden = usb.length - shown.length;
  const unscanned = shown.some((d) => d.locked && !d.probe);
  $('usblist').replaceChildren(...shown.map(deviceRow));
  const notes = !usb.length ? ['No USB serial ports found. Plug in the adapter, then scan.'] : [
    unscanned ? 'Scan to check these ports for an SLCAN adapter before selecting one.' : '',
    hidden ? `${hidden} port${hidden === 1 ? '' : 's'} showed no SLCAN reply or CAN traffic and ${hidden === 1 ? 'is' : 'are'} hidden.` : '',
  ];
  $('usbnone').textContent = notes.filter(Boolean).join(' ');
  $('usbnone').hidden = !$('usbnone').textContent;
  const drivers = list.filter((d) => d.kind === 'j2534');
  $('j2534list').replaceChildren(...drivers.map(deviceRow));
  $('j2534none').hidden = drivers.length > 0;
  $('j2534none').textContent = j2534
    ? 'No J2534 04.04 drivers registered. The driver and YotaFlash must both be 32-bit or both 64-bit.'
    : 'Installed J2534 drivers are Windows only.';
  if (keep) deviceRadios().find((r) => r.value === keep).checked = true;
}

let scanning = false;
// probe: ask each USB serial port for an SLCAN version (the Scan button). It
// opens the ports, which can reset boards such as Arduinos, so it never runs on its own.
async function scanDevices(probe = false) {
  if (busy || scanning) return;
  scanning = true;
  $('devrefresh').disabled = true;
  if (probe) $('devscanlabel').textContent = 'Scanning…';
  try {
    const r = probe
      ? await (await api('/api/devices/probe', { method: 'POST' })).json()
      : await (await fetch(`/api/devices?token=${TOKEN}`)).json();
    if (r.error) {
      toast('Scan failed: ' + r.error, 'error');
    } else {
      if (probe) {
        probed = new Map(r.devices.filter((d) => d.kind === 'usb').map((d) => [d.transport, d]));
        const can = r.devices.filter((d) => d.probe === 'slcan').length;
        log(`scan: ${can} SLCAN adapter${can === 1 ? '' : 's'} found among ${probed.size} USB serial port${probed.size === 1 ? '' : 's'}`);
      }
      renderDevices(r.devices || [], r.j2534);
    }
  } catch (e) {
    log('device scan failed: the local server is not responding. Restart yotaflash -web and reload this page.');
    toast('Local server unreachable', 'error');
  }
  scanning = false;
  $('devrefresh').disabled = busy;
  $('devscanlabel').textContent = 'Scan';
}

// select a transport given on the command line: a detected device, else the network field
function selectTransport(t) {
  const radio = deviceRadios().find((r) => r.value === t);
  if (radio) {
    radio.checked = true;
  } else {
    $('transport').value = t;
    $('devnet').checked = true;
  }
}

// label overrides the shown adapter: a recovery runs on the adapter recorded in its journal
function setLink(state, label) {
  $('linktext').textContent = label || adapterLabel(transportValue());
  $('linkdot').className = DOT[state];
}

// disable the controls that talk to the ECU while an operation runs (cancel stays live)
function setBusy(on) {
  busy = on;
  vinEditButton.disabled = on;
  ['read', 'rmodule', 'identify', 'probe', 'transport', 'devrefresh', 'wfile', 'wpart', 'recover', 'dtcread', 'monstart'].forEach((id) => { $(id).disabled = on; });
  updateConsoleLock();
  if (typeof updateDtcButtons === 'function') updateDtcButtons();
  deviceRadios().forEach((r) => { r.disabled = on || !!r.dataset.locked; });
  updateWriteButton();
}

function setPhase(text, spinning) {
  $('phase').textContent = text;
  $('spin').hidden = !spinning;
}

// reads and writes share the Flash card's progress panel
function setProgress(ev) {
  setBar(ev.pct);
  $('pct').textContent = `${ev.pct.toFixed(1)}%`;
  $('statdone').textContent = `${fmtBytes(ev.done)} / ${fmtBytes(ev.total)}`;
  $('statrate').textContent = fmtRate(ev.rate);
  $('stateta').textContent = ev.rate > 0 ? fmtTime((ev.total - ev.done) / (ev.rate * 1024)) : '—';
}

let elapsedTimer = null;

function startElapsed() {
  const started = Date.now();
  clearInterval(elapsedTimer);
  $('elapsed').textContent = '0s';
  $('elapsed').hidden = false;
  elapsedTimer = setInterval(() => { $('elapsed').textContent = fmtTime((Date.now() - started) / 1000); }, 1000);
}

// resetProgress clears the panel for a read (write = false) or a write.
function resetProgress(write) {
  $('result').hidden = true;
  $('wresult').hidden = true;
  $('wdanger').hidden = true;
  $('wsteps').hidden = !write;
  $('statlabel').textContent = write ? 'Written' : 'Read';
  $('spin').className = `inline-block size-3.5 shrink-0 animate-spin rounded-full border-2 ${write ? 'border-error' : 'border-primary'} border-t-transparent`;
  setBar(0, write ? WBAR.run : BAR.run);
  $('pct').textContent = '0%';
  ['statdone', 'statrate', 'stateta'].forEach((id) => { $(id).textContent = '—'; });
  startElapsed();
}

async function init() {
  try {
    const info = await (await api('/api/info')).json();
    defaultTransport = info.default_transport || '';
  } catch (e) {
    log('could not reach the local server: ' + e);
    toast('Local server unreachable', 'error');
  }
  await scanDevices();
  if (defaultTransport) selectTransport(defaultTransport); // else the virtual ECU stays selected
  setLink('idle');
  updateWifiWarning();
  refreshWriteStatus();
  pollTraffic();
  setInterval(pollTraffic, 250);
}

document.querySelectorAll('[data-logdownload]').forEach((a) => {
  a.href = `/api/traffic/log?token=${TOKEN}`;
  a.setAttribute('download', '');
});
document.querySelectorAll('[data-logclear]').forEach((b) => b.addEventListener('click', () => {
  document.querySelectorAll('.canlog').forEach((box) => box.replaceChildren());
}));
window.addEventListener('hashchange', route);
route();

function finishUI() {
  clearInterval(elapsedTimer);
  setBusy(false);
  $('cancel').hidden = true;
  if (es) { es.close(); es = null; }
}

function failRead(msg) {
  setBar(undefined, BAR.fail);
  setPhase('Failed', false);
  setLink('err');
  log(msg);
  toast(msg, 'error');
  finishUI();
}

function showDownload(ev) {
  // The server names the dump the way PCMflash does; the browser's save dialog starts from it.
  const a = $('download');
  a.href = `/api/read/download?job=${currentJob}&token=${TOKEN}`;
  a.setAttribute('download', ev.name);
  $('resultbytes').textContent = fmtBytes(ev.bytes);
  $('sha').textContent = 'SHA-256  ' + ev.sha256;
  $('result').hidden = false;
}

async function startRead() {
  resetProgress(false);
  const transport = transportValue();
  setBusy(true);
  setPhase('Reading ECU identity…', true);
  setLink('busy');
  const err = await readIdentity(transport); // the dump is named and shown alongside what the ECU reports
  if (err) {
    failRead('read not started: the ECU did not identify: ' + err);
    return;
  }
  $('cancel').hidden = false;
  setPhase('Connecting…', true);
  log(`read started on ${transport} (${MODULE_LABEL[$('rmodule').value]})`);
  let r;
  try {
    // The flash size is always detected from the ECU's mirrored ROM metadata.
    r = await (await api('/api/read', { method: 'POST', body: JSON.stringify({ transport, size: 'Auto', module: $('rmodule').value }) })).json();
  } catch (e) {
    failRead('read failed: ' + e);
    return;
  }
  if (r.error) { failRead('read failed: ' + r.error); return; }
  currentJob = r.job;
  es = new EventSource(`/api/read/stream?job=${r.job}&token=${TOKEN}`);
  es.onmessage = (m) => {
    const ev = JSON.parse(m.data);
    if (ev.type === 'progress') {
      setPhase('Reading flash…', true);
      setProgress(ev);
    } else if (ev.type === 'log') {
      log(ev.msg);
    } else if (ev.type === 'done') {
      setBar(100, BAR.done);
      $('pct').textContent = '100%';
      $('statdone').textContent = fmtBytes(ev.bytes);
      $('stateta').textContent = '0s';
      setPhase('Complete', false);
      setLink('ok');
      showDownload(ev);
      log(`read complete: ${ev.bytes} bytes, sha256 ${ev.sha256}`);
      toast(`Read complete · ${fmtBytes(ev.bytes)}`, 'success');
      finishUI();
    } else if (ev.type === 'error') {
      failRead('read failed: ' + ev.msg);
    } else if (ev.type === 'cancelled') {
      setPhase('Cancelled', false);
      setLink('idle');
      log('read cancelled');
      toast('Read cancelled');
      finishUI();
    }
  };
  es.onerror = () => { /* server closed the stream */ };
}

async function cancel() {
  if (currentJob) await api(`/api/read/cancel?job=${currentJob}`, { method: 'POST' });
}

// fields arrive in display order: VIN, Software, Hardware, CVN, Flash, then other DIDs
function renderIds(fields) {
  const t = $('idtable');
  t.replaceChildren();
  if (!fields || !fields.length) {
    t.hidden = true;
    $('idempty').hidden = false;
    log('the ECU answered no identification requests');
    return;
  }
  const tbody = document.createElement('tbody');
  for (const f of fields) {
    const tr = document.createElement('tr');
    const field = document.createElement('td');
    field.className = 'pl-0 text-base-content/70';
    field.textContent = f.name;
    const source = document.createElement('div');
    source.className = 'font-mono text-[0.65rem] text-base-content/40';
    source.textContent = f.source;
    field.appendChild(source);
    const value = document.createElement('td');
    const unset = f.value.startsWith('Not ');
    value.className = unset ? 'pr-0 text-right text-sm text-base-content/50' : 'pr-0 text-right font-mono text-sm break-all';
    if (f.name === 'VIN' && f.value !== 'Not reported') {
      const group = document.createElement('span');
      group.className = 'inline-flex max-w-full items-center gap-1';
      const vin = document.createElement('span');
      vin.textContent = f.value;
      group.append(vin, vinEditButton);
      value.appendChild(group);
    } else {
      value.textContent = f.value;
    }
    tr.append(field, value);
    tbody.appendChild(tr);
  }
  t.appendChild(tbody);
  t.hidden = false;
  $('idempty').hidden = true;
}

// renderVehicle shows what the VIN and calibration say about the vehicle, decoded offline.
function renderVehicle(v) {
  $('vehicle').hidden = !v;
  if (!v) return;
  const name = [v.year, v.make, v.model].filter(Boolean).join(' ');
  $('vehicletitle').textContent = name || 'Unknown vehicle';
  const notes = [];
  if (v.generation) notes.push(v.generation[0].toUpperCase() + v.generation.slice(1));
  if (v.country) notes.push(`built in ${v.country}`);
  if (!v.vin) notes.push('no VIN programmed, model from the calibration');
  else if (v.checkDigit && !v.valid) notes.push('the VIN check digit does not match');
  $('vehiclesub').textContent = notes.join(' · ');
  $('vehiclesub').classList.toggle('text-warning', !!v.vin && v.checkDigit && !v.valid);
  $('vehicleimg').hidden = !v.image;
  if (v.image) {
    $('vehicleimg').src = v.image;
    $('vehicleimg').alt = name;
  } else {
    $('vehicleimg').removeAttribute('src');
  }
}

function clearIdentity() {
  $('idtable').replaceChildren();
  $('idtable').hidden = true;
  $('idempty').hidden = false;
  renderVehicle(null);
}

// readIdentity fills the ECU identity card; it returns '' or why the ECU did not identify.
async function readIdentity(transport) {
  log('identify on ' + transport);
  try {
    const r = await (await api('/api/identify', { method: 'POST', body: JSON.stringify({ transport }) })).json();
    if (r.error) {
      clearIdentity();
      log('identify failed: ' + r.error);
      return r.error;
    }
    renderIds(r.fields);
    renderVehicle(r.vehicle);
    log(`identification read (${(r.fields || []).length} fields)`);
    return '';
  } catch (e) {
    clearIdentity();
    log('identify error: ' + e);
    return String(e);
  }
}

async function identify() {
  setBusy(true);
  setLink('busy');
  const err = await readIdentity(transportValue());
  setLink(err ? 'err' : 'ok');
  if (err) toast('Identify failed: ' + err, 'error');
  setBusy(false);
}

// Take a fresh VIN from the selected ECM before asking for a replacement.
async function editVIN() {
  const transport = transportValue();
  setBusy(true);
  setLink('busy');
  try {
    const result = await (await api('/api/vin/read', { method: 'POST', body: JSON.stringify({ transport }) })).json();
    if (result.error) throw new Error(result.error);
    const form = $('vinform');
    form.dataset.transport = transport;
    form.dataset.current = result.vin;
    $('vinbefore').textContent = result.vin || 'Not programmed';
    $('vinadapter').textContent = adapterLabel(transport);
    $('vinnew').value = '';
    $('vindialog').showModal();
    $('vinnew').focus();
    setLink('ok');
  } catch (e) {
    setLink('err');
    toast('VIN read failed: ' + e.message, 'error');
  } finally {
    setBusy(false);
  }
}

async function submitVIN(e) {
  e.preventDefault();
  const { transport, current } = e.currentTarget.dataset;
  const vin = $('vinnew').value;
  $('vindialog').close();
  setBusy(true);
  setLink('busy');
  try {
    const body = { transport, expectedVIN: current, vin, clearEmissions: true };
    const result = await (await api('/api/vin/write', { method: 'POST', body: JSON.stringify(body) })).json();
    if (result.error) throw new Error(result.error);
    log('Verified VIN readback: ' + result.vin);
    toast('VIN written and verified: ' + result.vin, 'success');
    await readIdentity(transport);
    setLink('ok');
  } catch (e) {
    const message = 'VIN write: ' + e.message;
    log(message);
    toast(message, 'error');
    setLink('err');
  } finally {
    setBusy(false);
  }
}

// ---- write & recovery ------------------------------------------------------
// The server runs the same writer as the CLI, checks the confirmation phrase,
// and journals the run. The page relays the user's choices and shows progress.
let wimage = null;
let wready = false;
let wjob = null;
let wes = null;
let wpending = false;
let wpendingAdapter;
let wconfirmEv = null;
let wrecover = false;
let wadapter;
// Press-and-hold confirmation: 5 continuous seconds; letting go resets it.
const HOLD_MS = 5000;
let holdStart = 0;
let holdFrame = 0;
let holdDone = false;

const STEP_OF = {
  connect: 0, preflight: 0, boot: 0, confirm: 1, arming: 2,
  header_started: 3, header_committed: 3, flash_started: 4, flash_committed: 4, finalizing: 5,
};
// A CUW update writes no header record; the loader verifies the flash (17) instead.
const CUW_STEP_OF = { ...STEP_OF, flash_started: 3, flash_committed: 3, verifying: 4, finalizing: 5 };
const STEPS = ['Preflight', 'Confirm', 'Loader', 'Header', 'Flash', 'Finalize'];
const CUW_STEPS = ['Preflight', 'Confirm', 'Loader', 'Flash', 'Verify', 'Finish'];
let wcuw = false;       // the picked file is a CUW update
const MODULE_LABEL = { engine: 'Engine', transmission: 'TCM' };
let wstepOf = STEP_OF;  // the running job's step map
const PROGRAMMING = new Set(['arming', 'header_started', 'header_committed', 'flash_started', 'flash_committed', 'finalizing']);
const RESULT = { ok: 'alert alert-soft alert-success text-sm', err: 'alert alert-soft alert-error text-sm' };

function checklist() {
  return [...document.querySelectorAll('[data-wcheck]')];
}

function updateWriteButton() {
  $('wstart').disabled = busy || wpending || !wready;
}

function updateWifiWarning() {
  $('wwifi').hidden = !/^(tcp|slcan|j2534):\/\//.test(transportValue());
}

async function onImagePicked() {
  const file = $('wfile').files[0];
  await setWriteImage(file ? file.name : '', file ? await file.arrayBuffer() : null);
}

// setWriteImage loads a BIN or CUW as the write image and runs the writer's
// offline checks on it. The file picker and the tune page both use it.
async function setWriteImage(name, data) {
  $('wfilename').textContent = data ? name : 'No file selected';
  $('wfilename').classList.toggle('text-base-content/50', !data);
  wimage = null;
  wready = false;
  $('wreport').hidden = true;
  updateWriteButton();
  if (!data) return;
  try {
    const r = await (await api('/api/write/check', { method: 'POST', body: data, headers: { 'Content-Type': 'application/octet-stream' } })).json();
    wimage = data;
    wready = !!r.ok;
    wcuw = r.kind === 'cuw';
    const parts = r.parts || [];
    $('wstatus').textContent = r.ok ? (wcuw ? '✓ Ready to update' : '✓ Ready to write') : '✗ Not writable';
    $('wstatus').className = r.ok ? 'font-medium text-success' : 'font-medium text-error';
    $('wcal').textContent = wcuw
      ? ['CUW', fmtBytes(r.bytes || data.byteLength)].join(' · ')
      : [MODULE_LABEL[r.module], r.calibration, fmtBytes(r.bytes || data.byteLength), r.ok && !r.verified && 'self-checked'].filter(Boolean).join(' · ');
    // A CUW lists each module it updates, in Toyota's order; a two-part one can be applied in part.
    $('wparts').replaceChildren(...parts.map((p) => {
      const li = document.createElement('li');
      li.textContent = `${MODULE_LABEL[p.module] || p.module}: ${(p.sources || []).join(' or ')} → ${p.calibration}${p.verified ? '' : ' (self-checked)'}`;
      return li;
    }));
    $('wparts').hidden = !parts.length;
    $('wpart').value = '';
    $('wpartpick').hidden = parts.length < 2;
    $('wsha').textContent = r.sha256 ? 'SHA-256  ' + r.sha256 : '';
    $('wproblem').textContent = r.error || '';
    $('wproblem').hidden = !r.error;
    $('wreport').hidden = false;
    log(`write target ${name}: ${r.ok ? 'ready' : r.error}`);
  } catch (e) {
    toast('Could not check the image: ' + e, 'error');
  }
  updateWriteButton();
}

function setStep(index) {
  document.querySelectorAll('#wsteps .step').forEach((li, i) => { li.className = i <= index ? 'step step-primary' : 'step'; });
}

function attachWrite(id, recover, adapter, cuw = false) {
  wjob = id;
  wrecover = recover;
  wstepOf = cuw ? CUW_STEP_OF : STEP_OF;
  document.querySelectorAll('#wsteps .step').forEach((li, i) => { li.textContent = (cuw ? CUW_STEPS : STEPS)[i]; });
  wadapter = adapter ? adapterLabel(adapter) : undefined;
  setBusy(true);
  setLink('busy', wadapter);
  resetProgress(true);
  setPhase(recover ? 'Starting recovery…' : 'Starting write…', true);
  setStep(0);
  if (wes) wes.close();
  wes = new EventSource(`/api/write/stream?job=${id}&token=${TOKEN}`);
  wes.onmessage = (m) => onWriteEvent(JSON.parse(m.data), recover);
  wes.onerror = () => { /* server closed the stream */ };
}

function onWriteEvent(ev, recover) {
  if (ev.type !== 'confirm') closeConfirm(); // anything after a confirm event supersedes it
  if (ev.type === 'phase') {
    if (ev.phase in wstepOf) setStep(wstepOf[ev.phase]);
    if (ev.phase === 'verifying') { // the loader re-reads the whole stream; progress starts over
      $('statlabel').textContent = 'Verified';
      setBar(0);
      $('pct').textContent = '0%';
      ['statdone', 'statrate', 'stateta'].forEach((id) => { $(id).textContent = '—'; });
    }
    $('phase').textContent = ev.msg || ev.phase;
    $('wdanger').hidden = !PROGRAMMING.has(ev.phase);
    log(ev.msg || ev.phase);
  } else if (ev.type === 'confirm') {
    setStep(wstepOf.confirm);
    $('phase').textContent = 'Waiting for your confirmation';
    wconfirmEv = ev;
    // On a reattach the stream replays history; open only if nothing superseded it.
    setTimeout(() => { if (wconfirmEv === ev) openConfirm(ev, recover); }, 60);
  } else if (ev.type === 'progress') {
    setProgress(ev);
  } else if (ev.type === 'done' || ev.type === 'error') {
    finishWrite(ev);
  }
}

function openConfirm(ev, recover) {
  // A CUW update lists one change per module, the TCM first; a BIN write has one.
  const changes = ev.changes || [ev];
  const several = changes.length > 1;
  const tcm = changes.every((c) => c.module === 'transmission');
  const core = several ? 'TCM and ECM' : tcm ? 'TCM' : 'ECM';
  const change = several || (ev.from && ev.from !== ev.calibration);
  $('wctitle').textContent = recover ? `Recover the ${core}?` : ev.cuw ? `Update the ${core}?` : `Erase and program the ${core}?`;
  $('wcbody').textContent = recover
    ? `This restarts the journaled write from erase on the same ${core}. Keep power and the adapter connected until it finishes.`
    : `The running ${tcm ? 'TCM' : 'ECU'}'s loader layout matches the ${ev.cuw ? 'CUW destination' : 'target'}. ${ev.cuw ? 'Updating' : 'Programming'} erases flash; if it is interrupted, the ${core} must be recovered.`;
  $('wcmodulelabel').hidden = $('wcmodule').hidden = !ev.module;
  $('wcmodule').textContent = changes.map((c) => MODULE_LABEL[c.module] || c.module).join(', then ');
  // A calibration change shows installed → target in place of the single calibration row.
  $('wcfromlabel').hidden = $('wcfrom').hidden = !change;
  $('wccallabel').hidden = $('wccal').hidden = !!change;
  $('wcfrom').textContent = !change ? ''
    : several ? changes.map((c) => `${MODULE_LABEL[c.module] || c.module}: ${c.from} → ${c.calibration}`).join('\n')
      : `${ev.from} → ${ev.calibration}`;
  // A recovery on a blank loader has no running ECU to compare; the original write did.
  $('wclayout').hidden = $('wclayout').previousElementSibling.hidden = !!recover;
  const downgrades = changes.filter((c) => c.downgrade);
  $('wcdowngrade').hidden = !downgrades.length;
  $('wcdowngrade').textContent = downgrades.map((c) => `Downgrade: ${c.from} → ${c.calibration} is an older revision in the same calibration series.`).join(' ');
  $('wcadapter').textContent = ev.adapter || '';
  $('wccal').textContent = ev.calibration;
  $('wcsha').textContent = several ? changes.map((c) => `${MODULE_LABEL[c.module] || c.module}  ${c.sha256}`).join('\n') : ev.sha256;
  $('wcsha').style.whiteSpace = several ? 'pre-line' : '';
  resetHold();
  $('wconfirm').showModal();
  $('wchold').focus();
}

function closeConfirm() {
  wconfirmEv = null;
  cancelAnimationFrame(holdFrame);
  holdStart = 0;
  if ($('wconfirm').open) $('wconfirm').close();
}

function resetHold() {
  cancelAnimationFrame(holdFrame);
  holdStart = 0;
  holdDone = false;
  $('wcfill').style.width = '0%';
  $('wchold').disabled = false;
  $('wclabel').textContent = wrecover ? 'Hold to recover' : wstepOf === CUW_STEP_OF ? 'Hold to erase and update' : 'Hold to erase and program';
}

function holdTick(now) {
  const elapsed = Math.max(0, now - holdStart);
  $('wcfill').style.width = `${Math.min(100, (elapsed / HOLD_MS) * 100)}%`;
  if (elapsed >= HOLD_MS) {
    holdDone = true;
    $('wchold').disabled = true;
    $('wclabel').textContent = 'Confirmed';
    answerConfirm(true);
    return;
  }
  $('wclabel').textContent = `Keep holding… ${Math.ceil((HOLD_MS - elapsed) / 1000)}`;
  holdFrame = requestAnimationFrame(holdTick);
}

function startHold(e) {
  if (e.type === 'keydown' && (e.repeat || (e.key !== ' ' && e.key !== 'Enter'))) return;
  if (e.type === 'pointerdown' && e.button !== 0) return;
  e.preventDefault();
  if (holdStart || holdDone || !wconfirmEv) return;
  holdStart = performance.now();
  holdFrame = requestAnimationFrame(holdTick);
}

function endHold() {
  if (holdStart && !holdDone) resetHold();
}

// The phrase goes to the server only after a completed hold; the server checks
// it and also refuses an answer that arrives before a 5 s hold could finish.
async function answerConfirm(confirm) {
  const job = wjob;
  const phrase = wconfirmEv ? wconfirmEv.phrase : '';
  if (!confirm) closeConfirm();
  if (!job) return;
  const path = confirm ? `/api/write/confirm?job=${job}` : `/api/write/abort?job=${job}`;
  try {
    const r = await (await api(path, { method: 'POST', body: confirm ? JSON.stringify({ phrase }) : undefined })).json();
    if (r.error) {
      toast(r.error, 'error');
      if (confirm) resetHold(); // keep the dialog so the user can hold again
      return;
    }
    log(confirm ? 'confirmed with a 5 s hold' : 'abort sent');
    if (confirm) closeConfirm();
  } catch (e) {
    toast('Could not reach the server: ' + e, 'error');
    if (confirm) resetHold();
  }
}

function finishWrite(ev) {
  clearInterval(elapsedTimer);
  if (wes) { wes.close(); wes = null; }
  $('spin').hidden = true;
  $('wdanger').hidden = true;
  const res = $('wresult');
  if (ev.type === 'done') {
    setStep(wstepOf.finalizing + 1);
    $('phase').textContent = 'Complete';
    setBar(100, WBAR.done);
    $('stateta').textContent = '0s';
    res.className = RESULT.ok;
    res.textContent = ev.msg;
    setLink('ok', wadapter);
    toast(wrecover ? 'Recovery complete' : 'Write complete', 'success');
  } else {
    $('phase').textContent = ev.recoverable ? 'Interrupted' : 'Stopped';
    setBar(undefined, WBAR.stop);
    $('stateta').textContent = '—';
    res.className = RESULT.err;
    res.textContent = ev.recoverable
      ? `Interrupted after erase may have begun: ${ev.msg}. The ECM needs recovery. Keep it and the adapter connected, then use Recover.`
      : `Stopped before erase: ${ev.msg}. The ECM was not erased. Power-cycle it before trying again.`;
    setLink('err', wadapter);
    if (wrecover) toast(ev.recoverable ? 'Recovery did not finish: still pending' : 'Recovery stopped', 'error');
    else toast(ev.recoverable ? 'Write interrupted: recovery required' : 'Write stopped before erase', 'error');
  }
  res.hidden = false;
  log(`${wrecover ? 'recovery' : 'write'} ${ev.type === 'done' ? 'done' : 'failed'}: ${ev.msg || ''}`);
  wjob = null;
  setBusy(false);
  refreshWriteStatus();
}

async function refreshWriteStatus() {
  try {
    const s = await (await fetch(`/api/write/status?token=${TOKEN}`)).json();
    wpending = !!s.pending;
    wpendingAdapter = s.pending ? s.pending.transport : undefined;
    $('recoverybar').hidden = !s.pending;
    if (s.pending) {
      const p = s.pending;
      $('recoveryinfo').textContent = `${p.calibration} · SHA-256 ${p.sha256.slice(0, 16)}… · ${p.transport} · stopped at ${p.phase || 'unknown phase'} · ${new Date(p.started).toLocaleString()}`;
    }
    if (s.active && !wjob) { // reattach after a page reload
      attachWrite(s.active.job, s.active.recover, s.active.transport, s.active.cuw);
    }
  } catch (e) {
    log('could not read write status: ' + e);
  }
  updateWriteButton();
}

async function startWrite() {
  if (!wimage) return;
  const transport = transportValue();
  log('write requested on ' + transport);
  try {
    // A two-part CUW may be applied in part: ?module= names the one part.
    const part = wcuw ? $('wpart').value : '';
    const query = `transport=${encodeURIComponent(transport)}${part ? `&module=${part}` : ''}`;
    const r = await (await api(`/api/write?${query}`,
      { method: 'POST', body: wimage, headers: { 'Content-Type': 'application/octet-stream' } })).json();
    if (r.error) {
      log('write refused: ' + r.error);
      toast('Write refused: ' + r.error, 'error');
      refreshWriteStatus();
      return;
    }
    attachWrite(r.job, false, transport, wcuw);
  } catch (e) {
    toast('Write failed to start: ' + e, 'error');
  }
}

// Every write starts with the setup checklist and a guided power cycle: the
// loader must be armed as the first programming action on a freshly cold-booted ECM.
let wpowerStage = 0;
let wpowerTimer = null;
const POWER_WAIT = 10;

function powerStage(stage) {
  wpowerStage = stage;
  ['wps0', 'wps1', 'wps2', 'wps3'].forEach((id, i) => { $(id).className = i <= stage ? 'step step-primary' : 'step'; });
  $('wpchecks').hidden = stage !== 0;
  $('wpcount').hidden = stage !== 2;
  $('wpnext').hidden = stage === 2;
  $('wpnext').disabled = stage === 0 && !checklist().every((c) => c.checked);
  $('wpeyebrow').textContent = stage === 0 ? (powerAction === 'probe' ? 'Before probing the loaders' : 'Before writing') : 'Power-cycle the ECM';
  if (stage === 0) {
    $('wptitle').textContent = 'Check the setup';
    $('wpbody').textContent = 'Confirm each item before the power cycle.';
    $('wpnext').textContent = 'Continue';
  } else if (stage === 1) {
    $('wptitle').textContent = 'Turn the key off';
    $('wpbody').textContent = 'Switch the ignition off (on the bench, cut ignition power) so the ECM fully powers down.';
    $('wpnext').textContent = 'Key is off';
  } else if (stage === 2) {
    $('wptitle').textContent = 'Keep the key off';
    $('wpbody').textContent = 'Waiting for the ECM to power down completely.';
    let left = POWER_WAIT;
    const tick = () => {
      $('wpcount').textContent = left;
      $('wpcount').style.setProperty('--value', (left / POWER_WAIT) * 100);
      if (left === 0) {
        clearInterval(wpowerTimer);
        powerStage(3);
        return;
      }
      left -= 1;
    };
    tick();
    wpowerTimer = setInterval(tick, 1000);
  } else {
    $('wptitle').textContent = 'Turn the key on';
    $('wpbody').textContent = 'Switch the ignition back on (engine off), then start the write.';
    $('wpnext').textContent = powerAction === 'probe' ? 'Key is on — probe loaders' : 'Key is on — start write';
  }
}

// Start write reads the identity first. That happens before the power cycle,
// so arming stays the first programming action on the freshly cold-booted ECM.
async function prepareWrite() {
  setBusy(true);
  setLink('busy');
  const err = await readIdentity(transportValue());
  setBusy(false);
  setLink(err ? 'err' : 'ok');
  if (err) {
    log('write not started: the ECU did not identify');
    toast('Write not started: the ECU did not identify: ' + err, 'error');
    return;
  }
  openPowerCycle();
}

// powerAction is what the power cycle leads to: a write or a loader probe.
let powerAction = 'write';

function openPowerCycle(action = 'write') {
  powerAction = action;
  clearInterval(wpowerTimer);
  checklist().forEach((c) => { c.checked = false; }); // confirmed fresh for every attempt
  powerStage(0);
  $('wpower').showModal();
}

function cancelPowerCycle() {
  clearInterval(wpowerTimer);
  if ($('wpower').open) $('wpower').close();
  log(`${powerAction === 'probe' ? 'probe' : 'write'} cancelled during the power cycle`);
}

function powerNext() {
  if (wpowerStage === 0 || wpowerStage === 1) {
    powerStage(wpowerStage + 1);
  } else if (wpowerStage === 3) {
    $('wpower').close();
    if (powerAction === 'probe') probeLoaders();
    else startWrite();
  }
}

// probeLoaders arms the ECM and reads each native loader's memory map,
// erasing nothing (POST /api/probe). Like a write, it needs a fresh cold boot.
async function probeLoaders() {
  const transport = transportValue();
  setBusy(true);
  setLink('busy');
  log('loader probe on ' + transport);
  try {
    const r = await (await api('/api/probe', { method: 'POST', body: JSON.stringify({ transport }) })).json();
    if (r.error) throw new Error(r.error);
    (r.notes || []).forEach((n) => log(n));
    const list = $('probelist');
    list.replaceChildren();
    for (const l of r.loaders) {
      const dt = document.createElement('dt');
      dt.className = 'text-base-content/60';
      dt.textContent = MODULE_LABEL[l.module] || l.module;
      const dd = document.createElement('dd');
      dd.className = 'font-mono break-words';
      const range = `0x${l.start.toString(16).padStart(6, '0').toUpperCase()}–0x${l.end.toString(16).padStart(6, '0').toUpperCase()}`;
      dd.textContent = l.error ? `${l.installed}: ${l.error}` : `${l.loader} · ${range} · ${l.memoryInfo}${l.transformed ? ' · transformed' : ''}`;
      list.append(dt, dd);
      log(`${l.module} loader: ${dd.textContent}`);
    }
    $('probeout').hidden = false;
    setLink('ok');
    toast('Loaders probed. Power-cycle the ECM before anything else.', 'success');
  } catch (e) {
    setLink('err');
    log('probe failed: ' + e.message);
    toast('Probe failed: ' + e.message, 'error');
  } finally {
    setBusy(false);
  }
}

async function startRecovery() {
  log('recovery requested');
  try {
    const r = await (await api('/api/recover', { method: 'POST' })).json();
    if (r.error) {
      log('recovery refused: ' + r.error);
      toast('Recovery refused: ' + r.error, 'error');
      return;
    }
    attachWrite(r.job, true, wpendingAdapter);
  } catch (e) {
    toast('Recovery failed to start: ' + e, 'error');
  }
}

$('read').addEventListener('click', startRead);
$('cancel').addEventListener('click', cancel);
$('identify').addEventListener('click', identify);
vinEditButton.addEventListener('click', editVIN);
$('vinnew').addEventListener('input', (e) => { e.target.value = e.target.value.toUpperCase(); });
$('vincancel').addEventListener('click', () => $('vindialog').close());
$('vinform').addEventListener('submit', submitVIN);
function onDeviceChange() {
  clearIdentity();
  setLink('idle');
  updateWifiWarning();
  if (!$('devnet').checked) $('device').open = false; // a network address still needs typing
}
$('device').addEventListener('change', (e) => { if (e.target.name === 'device') onDeviceChange(); });
// Opening the menu rescans, so a freshly plugged-in adapter shows up.
$('device').addEventListener('toggle', () => { if ($('device').open) scanDevices(); });
$('devrefresh').addEventListener('click', () => scanDevices(true));
// Typing an address means using the network.
$('transport').addEventListener('focus', () => {
  if (!$('devnet').checked) {
    $('devnet').checked = true;
    onDeviceChange();
  }
});
$('transport').addEventListener('input', onDeviceChange);
// Close the device menu on an outside click or Escape.
document.addEventListener('click', (e) => {
  if ($('device').open && !$('device').contains(e.target)) $('device').open = false;
});
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') $('device').open = false; });
$('wfile').addEventListener('change', onImagePicked);
checklist().forEach((c) => c.addEventListener('change', () => { if (wpowerStage === 0) powerStage(0); }));
$('wstart').addEventListener('click', prepareWrite);
$('probe').addEventListener('click', () => openPowerCycle('probe'));
$('wpnext').addEventListener('click', powerNext);
$('wpcancel').addEventListener('click', cancelPowerCycle);
$('wpower').addEventListener('cancel', (e) => { e.preventDefault(); cancelPowerCycle(); });
$('recover').addEventListener('click', startRecovery);
$('wchold').addEventListener('pointerdown', startHold);
['pointerup', 'pointerleave', 'pointercancel', 'blur'].forEach((t) => $('wchold').addEventListener(t, endHold));
$('wchold').addEventListener('keydown', startHold);
$('wchold').addEventListener('keyup', endHold);
$('wchold').addEventListener('contextmenu', (e) => e.preventDefault()); // no long-press menu on phones
document.addEventListener('visibilitychange', endHold);
$('wcabort').addEventListener('click', () => answerConfirm(false));
$('wconfirm').addEventListener('cancel', (e) => { e.preventDefault(); answerConfirm(false); });
init();
