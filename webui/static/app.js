const TOKEN = document.querySelector('meta[name=yf-token]').content;
const $ = (id) => document.getElementById(id);
const api = (path, opts = {}) =>
  fetch(path, { ...opts, headers: { 'X-YF-Token': TOKEN, 'Content-Type': 'application/json', ...(opts.headers || {}) } });

let currentJob = null;
let es = null;
let busy = false;
let defaultTransport = '';
const history = [];
let historyAt = 0;

const spaceHex = (h) => (h.match(/../g) || []).join(' ').toUpperCase();
const fmtBytes = (n) => (n >= 1048576 ? (n / 1048576).toFixed(2) + ' MiB' : n >= 1024 ? Math.round(n / 1024) + ' KiB' : n + ' B');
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
const BAR = {
  run: 'progress progress-primary h-2.5 w-full',
  done: 'progress progress-success h-2.5 w-full',
  fail: 'progress progress-error h-2.5 w-full',
};
// VIN and part number first; Go's JSON sorts the DID keys alphabetically otherwise.
const ID_ORDER = ['F190', 'F187', 'F18C', 'F191', 'F194', 'F195', 'F181'];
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

function clog(text, kind) {
  const box = $('console');
  $('consoleempty')?.remove();
  const line = document.createElement('div');
  line.className = LINE[kind] || '';
  line.textContent = text;
  box.appendChild(line);
  box.scrollTop = box.scrollHeight;
}

function toast(msg, kind = 'info') {
  const el = document.createElement('div');
  el.className = TOAST[kind];
  el.setAttribute('role', 'status');
  el.textContent = msg;
  $('toasts').appendChild(el);
  setTimeout(() => el.remove(), 4500);
}

// which transport to use: the virtual ECU when the toggle is on, else the typed interface
function transportValue() {
  if ($('sim').checked) return 'sim://';
  return $('transport').value.trim() || $('transport').placeholder;
}

function setLink(state) {
  $('linktext').textContent = $('sim').checked ? 'Virtual ECU · sim://' : transportValue();
  $('linkdot').className = DOT[state];
}

// disable the controls that talk to the ECU while an operation runs (cancel stays live)
function setBusy(on) {
  busy = on;
  ['read', 'identify', 'selftest', 'send', 'cmd', 'sim', 'size', 'outname'].forEach((id) => { $(id).disabled = on; });
  $('transport').disabled = on || $('sim').checked;
}

function setPhase(text, spinning) {
  $('phase').textContent = text;
  $('spin').hidden = !spinning;
}

function setProgress(ev) {
  $('bar').value = ev.pct;
  $('pct').textContent = `${ev.pct.toFixed(1)}%`;
  $('statdone').textContent = `${fmtBytes(ev.done)} / ${fmtBytes(ev.total)}`;
  $('statrate').textContent = fmtRate(ev.rate);
  $('stateta').textContent = ev.rate > 0 ? fmtTime((ev.total - ev.done) / (ev.rate * 1024)) : '—';
}

function resetRead() {
  $('result').hidden = true;
  $('bar').className = BAR.run;
  $('bar').value = 0;
  $('pct').textContent = '0%';
  ['statdone', 'statrate', 'stateta'].forEach((id) => { $(id).textContent = '—'; });
  setPhase('Idle', false);
}

async function init() {
  try {
    const info = await (await api('/api/info')).json();
    info.sizes.forEach((s) => {
      const o = document.createElement('option');
      o.value = s;
      o.textContent = s;
      if (s === info.default_size) o.selected = true;
      $('size').appendChild(o);
    });
    defaultTransport = info.default_transport || '';
    if (defaultTransport) $('transport').placeholder = defaultTransport;
    if (info.version) $('version').textContent = `backend · ${info.version}`;
  } catch (e) {
    log('could not reach the local server: ' + e);
    toast('Local server unreachable', 'error');
  }
  setLink('idle');
}

function finishUI() {
  setBusy(false);
  $('cancel').hidden = true;
  if (es) { es.close(); es = null; }
}

function failRead(msg) {
  $('bar').className = BAR.fail;
  setPhase('Failed', false);
  setLink('err');
  log(msg);
  toast(msg, 'error');
  finishUI();
}

function showDownload(ev) {
  const name = $('outname').value.trim() || 'ecu_dump.bin';
  const a = $('download');
  a.href = `/api/read/download?job=${currentJob}&token=${TOKEN}&name=${encodeURIComponent(name)}`;
  a.setAttribute('download', name);
  $('resultbytes').textContent = fmtBytes(ev.bytes);
  $('sha').textContent = 'SHA-256  ' + ev.sha256;
  $('result').hidden = false;
}

async function startRead() {
  resetRead();
  const transport = transportValue();
  const size = $('size').value;
  setBusy(true);
  $('cancel').hidden = false;
  setPhase('Connecting…', true);
  setLink('busy');
  log('read started on ' + transport);
  let r;
  try {
    r = await (await api('/api/read', { method: 'POST', body: JSON.stringify({ transport, size }) })).json();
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
      $('bar').className = BAR.done;
      $('bar').value = 100;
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

function renderIds(dids) {
  const t = $('idtable');
  const rank = (did) => (ID_ORDER.includes(did) ? ID_ORDER.indexOf(did) : ID_ORDER.length);
  const rows = Object.entries(dids || {}).sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b));
  t.replaceChildren();
  if (!rows.length) {
    t.hidden = true;
    $('idempty').hidden = false;
    log('no identification DIDs answered');
    return;
  }
  const tbody = document.createElement('tbody');
  for (const [did, v] of rows) {
    const tr = document.createElement('tr');
    const field = document.createElement('td');
    field.className = 'pl-0 text-base-content/70';
    field.textContent = v.name;
    const id = document.createElement('div');
    id.className = 'font-mono text-[0.65rem] text-base-content/40';
    id.textContent = did;
    field.appendChild(id);
    const value = document.createElement('td');
    value.className = v.ascii ? 'pr-0 text-right font-medium break-all' : 'pr-0 text-right font-mono text-xs break-all';
    value.textContent = v.ascii || v.hex;
    tr.append(field, value);
    tbody.appendChild(tr);
  }
  t.appendChild(tbody);
  t.hidden = false;
  $('idempty').hidden = true;
}

async function identify() {
  const transport = transportValue();
  setBusy(true);
  setLink('busy');
  log('identify on ' + transport);
  try {
    const r = await (await api('/api/identify', { method: 'POST', body: JSON.stringify({ transport }) })).json();
    if (r.error) {
      setLink('err');
      log('identify failed: ' + r.error);
      toast('Identify failed: ' + r.error, 'error');
    } else {
      setLink('ok');
      renderIds(r.dids);
      log(`identification read (${Object.keys(r.dids || {}).length} DIDs)`);
    }
  } catch (e) {
    setLink('err');
    log('identify error: ' + e);
    toast('Identify error', 'error');
  }
  setBusy(false);
}

async function sendCmd() {
  const hex = $('cmd').value.trim();
  if (!hex) return;
  history.push(hex);
  historyAt = history.length;
  const transport = transportValue();
  $('send').disabled = true;
  $('cmd').disabled = true;
  clog('» ' + spaceHex(hex.replace(/\s+/g, '')), 'req');
  $('cmd').value = '';
  try {
    const r = await (await api('/api/send', { method: 'POST', body: JSON.stringify({ transport, hex }) })).json();
    if (r.error) clog('  ✗ ' + r.error, 'err');
    else if (!r.frames || !r.frames.length) clog('  (no reply)', 'meta');
    else r.frames.forEach((f) => clog('  ‹ ' + (f.negative ? 'NEG ' : '') + spaceHex(f.hex), f.negative ? 'neg' : 'ok'));
  } catch (e) {
    clog('  ✗ ' + e, 'err');
  }
  if (!busy) {           // a read may have started meanwhile; it owns the controls then
    $('send').disabled = false;
    $('cmd').disabled = false;
    $('cmd').focus();
  }
}

function onCmdKey(e) {
  if (e.key === 'Enter') {
    sendCmd();
  } else if (e.key === 'ArrowUp' && history.length) {
    historyAt = Math.max(0, historyAt - 1);
    $('cmd').value = history[historyAt];
    e.preventDefault();
  } else if (e.key === 'ArrowDown' && history.length) {
    historyAt = Math.min(history.length, historyAt + 1);
    $('cmd').value = history[historyAt] || '';
    e.preventDefault();
  }
}

async function selftest() {
  setBusy(true);
  log('self-test: simulated ECU, no hardware …');
  try {
    const r = await (await api('/api/selftest', { method: 'POST' })).json();
    if (r.ok) {
      log(`self-test PASS: ${r.bytes} bytes, byte-exact`);
      toast(`Self-test passed · ${r.bytes} bytes byte-exact`, 'success');
    } else {
      log('self-test FAIL ' + (r.error || ''));
      toast('Self-test failed', 'error');
    }
  } catch (e) {
    log('self-test error: ' + e);
    toast('Self-test error', 'error');
  }
  setBusy(false);
}

$('read').addEventListener('click', startRead);
$('cancel').addEventListener('click', cancel);
$('identify').addEventListener('click', identify);
$('selftest').addEventListener('click', selftest);
$('send').addEventListener('click', sendCmd);
$('cmd').addEventListener('keydown', onCmdKey);
$('sim').addEventListener('change', () => {
  $('transport').disabled = $('sim').checked;
  setLink('idle');
});
$('transport').addEventListener('input', () => setLink('idle'));
init();
