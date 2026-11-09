const TOKEN = document.querySelector('meta[name=yf-token]').content;
const $ = (id) => document.getElementById(id);
const api = (path, opts = {}) =>
  fetch(path, { ...opts, headers: { 'X-YF-Token': TOKEN, 'Content-Type': 'application/json', ...(opts.headers || {}) } });

let currentJob = null;
let es = null;

const escapeHtml = (s) => s.replace(/[&<>]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' }[c]));
const spaceHex = (h) => (h.match(/../g) || []).join(' ').toUpperCase();

function log(msg) {
  const el = $('log');
  el.hidden = false;
  el.textContent += msg + '\n';
  el.scrollTop = el.scrollHeight;
}

function clog(line) {
  const el = $('console');
  el.hidden = false;
  el.textContent += line + '\n';
  el.scrollTop = el.scrollHeight;
}

function setProgress(pct, text) {
  $('progwrap').hidden = false;
  $('bar').style.width = pct + '%';
  $('stat').textContent = text;
}

// which transport to use: the virtual ECU when the box is ticked, else the typed interface
function transportValue() {
  if ($('sim').checked) return 'sim://';
  return $('transport').value.trim() || $('transport').placeholder;
}

// disable the controls that talk to the ECU while a read is running (cancel stays live)
function setBusy(on) {
  ['read', 'identify', 'selftest', 'send', 'cmd', 'sim', 'size', 'outname'].forEach((id) => { $(id).disabled = on; });
  $('transport').disabled = on || $('sim').checked;
}

function reset() {
  $('download').hidden = true;
  $('sha').hidden = true;
  $('log').hidden = true;
  $('log').textContent = '';
  $('progwrap').hidden = true;
  $('bar').style.width = '0%';
  $('stat').textContent = '';
}

async function init() {
  try {
    const info = await (await api('/api/info')).json();
    const sel = $('size');
    info.sizes.forEach((s) => {
      const o = document.createElement('option');
      o.value = s;
      o.textContent = s;
      if (s === info.default_size) o.selected = true;
      sel.appendChild(o);
    });
    $('transport').placeholder = info.default_transport;
  } catch (e) {
    log('could not reach the local server: ' + e);
  }
}

function onSimToggle() {
  $('transport').disabled = $('sim').checked;
}

function finishUI() {
  setBusy(false);
  $('cancel').hidden = true;
  if (es) { es.close(); es = null; }
}

function showDownload(ev) {
  const name = $('outname').value.trim() || 'ecu_dump.bin';
  const a = $('download');
  a.href = `/api/read/download?job=${currentJob}&token=${TOKEN}&name=${encodeURIComponent(name)}`;
  a.setAttribute('download', name);
  a.hidden = false;
  $('sha').hidden = false;
  $('sha').textContent = 'sha256  ' + ev.sha256;
}

async function startRead() {
  reset();
  const transport = transportValue();
  const size = $('size').value;
  setBusy(true);
  $('cancel').hidden = false;
  log('starting read on ' + transport);
  let r;
  try {
    r = await (await api('/api/read', { method: 'POST', body: JSON.stringify({ transport, size }) })).json();
  } catch (e) {
    log('error: ' + e);
    finishUI();
    return;
  }
  if (r.error) { log('error: ' + r.error); finishUI(); return; }
  currentJob = r.job;
  es = new EventSource(`/api/read/stream?job=${r.job}&token=${TOKEN}`);
  es.onmessage = (m) => {
    const ev = JSON.parse(m.data);
    if (ev.type === 'progress') {
      setProgress(ev.pct, `${ev.done.toLocaleString()} / ${ev.total.toLocaleString()} B · ${ev.pct}% · ${ev.rate} KiB/s`);
    } else if (ev.type === 'log') {
      log(ev.msg);
    } else if (ev.type === 'done') {
      setProgress(100, `done · ${ev.bytes.toLocaleString()} B`);
      showDownload(ev);
      finishUI();
    } else if (ev.type === 'error') {
      log('FAILED: ' + ev.msg);
      finishUI();
    } else if (ev.type === 'cancelled') {
      log('cancelled');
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
  const rows = Object.entries(dids || {});
  if (!rows.length) { t.hidden = true; log('no identification DIDs answered'); return; }
  t.innerHTML =
    '<thead><tr><th>DID</th><th>Field</th><th>Value</th></tr></thead><tbody>' +
    rows.map(([did, v]) =>
      `<tr><td>${did}</td><td>${escapeHtml(v.name)}</td><td>${v.ascii ? escapeHtml(v.ascii) : '<span class="mono">' + v.hex + '</span>'}</td></tr>`
    ).join('') +
    '</tbody>';
  t.hidden = false;
}

async function identify() {
  $('idtable').hidden = true;
  const transport = transportValue();
  setBusy(true);
  log('reading identification on ' + transport + ' …');
  try {
    const r = await (await api('/api/identify', { method: 'POST', body: JSON.stringify({ transport }) })).json();
    if (r.error) log('identify failed: ' + r.error);
    else { renderIds(r.dids); log('identification read'); }
  } catch (e) {
    log('identify error: ' + e);
  }
  setBusy(false);
}

async function sendCmd() {
  const hex = $('cmd').value.trim();
  if (!hex) return;
  const transport = transportValue();
  $('send').disabled = true;
  $('cmd').disabled = true;
  clog('» ' + spaceHex(hex.replace(/\s+/g, '')));
  $('cmd').value = '';
  try {
    const r = await (await api('/api/send', { method: 'POST', body: JSON.stringify({ transport, hex }) })).json();
    if (r.error) clog('  ✗ ' + r.error);
    else if (!r.frames.length) clog('  (no reply)');
    else r.frames.forEach((f) => clog('  ‹ ' + (f.negative ? 'NEG ' : '') + spaceHex(f.hex)));
  } catch (e) {
    clog('  ✗ ' + e);
  }
  $('send').disabled = false;
  $('cmd').disabled = false;
  $('cmd').focus();
}

async function selftest() {
  reset();
  setBusy(true);
  log('running offline self-test (simulated ECU, no hardware) …');
  try {
    const r = await (await api('/api/selftest', { method: 'POST' })).json();
    log(r.ok ? `self-test PASS — dumped ${r.bytes} bytes, byte-exact` : `self-test FAIL ${r.error || ''}`);
  } catch (e) {
    log('self-test error: ' + e);
  }
  setBusy(false);
}

$('read').addEventListener('click', startRead);
$('cancel').addEventListener('click', cancel);
$('identify').addEventListener('click', identify);
$('selftest').addEventListener('click', selftest);
$('send').addEventListener('click', sendCmd);
$('cmd').addEventListener('keydown', (e) => { if (e.key === 'Enter') sendCmd(); });
$('sim').addEventListener('change', onSimToggle);
init();
