const TOKEN = document.querySelector('meta[name=yf-token]').content;
const $ = (id) => document.getElementById(id);
const api = (path, opts = {}) =>
  fetch(path, { ...opts, headers: { 'X-YF-Token': TOKEN, 'Content-Type': 'application/json', ...(opts.headers || {}) } });

const vinEditButton = $('vinedit-template').content.firstElementChild.cloneNode(true);
let showVIN = false; // privacy-first default for screen sharing and recordings
let lastIdentityFields = null;
const vinRevealButton = document.createElement('button');
vinRevealButton.type = 'button';
vinRevealButton.className = 'btn btn-ghost btn-xs btn-square shrink-0';
vinRevealButton.addEventListener('click', () => {
  showVIN = !showVIN;
  if (lastIdentityFields) renderIds(lastIdentityFields);
});

function updateVINRevealButton() {
  vinRevealButton.setAttribute('aria-label', showVIN ? 'Hide VIN' : 'Show VIN');
  vinRevealButton.title = showVIN ? 'Hide VIN' : 'Show VIN';
  vinRevealButton.innerHTML = showVIN
    ? '<svg class="size-4" fill="none" viewBox="0 0 24 24" stroke-width="1.75" stroke="currentColor" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" d="M3.98 8.72a10.94 10.94 0 0 0 0 6.56M7.5 5.5a10.94 10.94 0 0 1 9 0M7.5 18.5a10.94 10.94 0 0 0 9 0M12 9.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0 5 2.5 2.5 0 0 0 0-5Z"/></svg>'
    : '<svg class="size-4" fill="none" viewBox="0 0 24 24" stroke-width="1.75" stroke="currentColor" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" d="m3 3 18 18M10.58 10.58a2 2 0 0 0 2.83 2.83M9.88 5.09A10.94 10.94 0 0 1 12 4.88c5 0 8.27 4.22 9.5 7.12a10.94 10.94 0 0 1-3.1 4.34M6.1 6.1C3.96 7.5 2.72 9.35 2.5 12c.5 1.1 1.58 2.96 3.6 4.5"/></svg>';
}
updateVINRevealButton();

let currentJob = null;
// read and write jobs this page has shown: a status that still lists one (its
// end not yet marked seen) is not reattached twice
const attached = new Set();
let es = null;
let busy = false;
let defaultTransport = '';
let virtualOnly = false;

const spaceHex = (h) => (h.match(/../g) || []).join(' ').toUpperCase();
const fmtBytes = (n) => (n >= 1048576 ? (n / 1048576).toFixed(2) + ' MiB' : n >= 1024 ? Math.round(n / 1024) + ' KiB' : n + ' B');
// short name for a transport: the port of a USB adapter, the driver of a J2534 DLL
const adapterLabel = (t) => {
  if (t === 'sim://') return 'Virtual ECU';
  if (t === 'virtual') return 'WiCAN Pro · virtual';
  if (t.startsWith('http://') || (t && !t.includes('://'))) return 'WiCAN Pro · ' + hostLabel(t); // a WiCAN's address, with or without http://
  if (t.startsWith('serial://')) return t.slice(9).replace(/^\/dev\//, '');
  if (t.startsWith('j2534dll://')) {
    try { return 'J2534 · ' + decodeURIComponent(t.slice(11)); } catch { return t; }
  }
  return t;
};
// a WiCAN's address for a label: its host
const hostLabel = (a) => a.trim().replace(/^https?:\/\//, '').replace(/\/$/, '') || 'no address';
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
const BAR_TRACK = { info: 'bg-info/20', primary: 'bg-primary/20', success: 'bg-success/20', error: 'bg-error/20', warning: 'bg-warning/20' };
const BAR_FILL = { info: 'bg-info', primary: 'bg-primary', success: 'bg-success', error: 'bg-error', warning: 'bg-warning' };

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
const PAGES = { rw: 'Read & Write ECU', dtc: 'Diagnostics', console: 'CAN Console', tune: 'Tune', vecu: 'Virtual ECU', registry: 'Registry' };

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
  if (picked && picked.id === 'devwican') return readsTransport(); // the WiCAN flashes; reads go through its own SLCAN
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
  const keep = picked && picked.id !== 'sim' && picked.id !== 'devnet' && picked.id !== 'devwican' ? picked.value : null;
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
  $('linktext').textContent = label || deviceLabel();
  $('linkdot').className = DOT[state];
}

// disable the controls that talk to the ECU while an operation runs (cancel stays live)
function setBusy(on) {
  busy = on;
  vinEditButton.disabled = on;
  ['read', 'rmodule', 'identify', 'learnengine', 'learntcm', 'transport', 'devrefresh', 'wfile', 'wpart', 'recover', 'dtcread', 'freezeread', 'healthread', 'readyread', 'monstart',
    'wdevice', 'wcheckdev', 'wicanfollow', 'wicanrecover', 'wicanrelease', 'wicanforget'].forEach((id) => { $(id).disabled = on; });
  if (typeof updateReadLockButton === 'function') updateReadLockButton();
  if (typeof updateReadLockHoldState === 'function') updateReadLockHoldState();
  updateConsoleLock();
  if (typeof updateDtcButtons === 'function') updateDtcButtons();
  if (typeof updateDiagnosticButtons === 'function') updateDiagnosticButtons();
  deviceRadios().forEach((r) => { r.disabled = on || !!r.dataset.locked; });
  updateWriteButton();
}

function setPhase(text, spinning) {
  $('phase').textContent = text;
  $('spin').hidden = !spinning;
}

// reads and writes share the Flash card's progress panel
function setProgress(ev) {
  // Detailed dry runs also send discrete native-record progress. Keep the
  // counter and bar on completed 4 KiB records instead of replacing them with
  // byte-level progress from the record currently being streamed.
  if (wcomparing && wblockProgress) {
    $('statrate').textContent = fmtRate(ev.rate);
    $('stateta').textContent = ev.rate > 0 ? fmtTime((ev.total - ev.done) / (ev.rate * 1024)) : '—';
    return;
  }
  setBar(ev.pct);
  $('pct').textContent = `${ev.pct.toFixed(1)}%`;
  $('statdone').textContent = `${fmtBytes(ev.done)} / ${fmtBytes(ev.total)}`;
  $('statrate').textContent = fmtRate(ev.rate);
  $('stateta').textContent = ev.rate > 0 ? fmtTime((ev.total - ev.done) / (ev.rate * 1024)) : '—';
}

function setBlockProgress(ev) {
  if (!wcomparing || !ev || ev.total <= 0) return;
  wblockProgress = { done: ev.done, total: ev.total };
  setBar(ev.pct);
  $('pct').textContent = `${ev.pct.toFixed(1)}%`;
  $('statdone').textContent = `${ev.done} / ${ev.total}`;
}

function blockPurpose(page, records) {
  if (page === 3) return 'checksum / metadata';
  if (page === 0x52) return 'read-lock / control';
  if (page === 0 || page === records - 1) return 'identity / trailer';
  return 'calibration data';
}

// A detailed host dry run supplies one native 4 KiB result per block. Missing
// entries are deliberately rendered as pending: a transport failure must not
// look like a matching block.
function renderBlockDiffs(reports) {
  const panel = $('wdiff');
  if (!panel) return;
  const detailed = (reports || []).filter((r) => Array.isArray(r.blocks));
  if (!detailed.length) {
    panel.hidden = true;
    $('wdiffgroups')?.replaceChildren();
    return;
  }
  const groups = $('wdiffgroups');
  const totals = { match: 0, different: 0, error: 0, pending: 0 };
  groups.replaceChildren();
  for (const report of detailed) {
    const records = Number(report.records) || 0;
    const byPage = new Map((report.blocks || []).map((block) => [Number(block.page), block]));
    const row = document.createElement('div');
    row.className = 'rounded-box border border-base-content/10 bg-base-200 p-2';
    const header = document.createElement('div');
    header.className = 'flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1 text-xs';
    const title = document.createElement('span');
    title.className = 'font-medium';
    title.textContent = MODULE_LABEL[report.module] || report.module || 'ECU';
    const summary = document.createElement('span');
    summary.className = 'text-base-content/55';
    const counts = { match: 0, different: 0, error: 0, pending: 0 };
    const cells = document.createElement('div');
    cells.className = 'mt-2 flex flex-wrap gap-1';
    for (let page = 0; page < records; page++) {
      const block = byPage.get(page);
      const status = block?.status === 'match' || block?.status === 'different' || block?.status === 'error' ? block.status : 'pending';
      counts[status]++;
      totals[status]++;
      const square = document.createElement('span');
      square.className = `inline-block size-4 rounded-sm ${status === 'match' ? 'bg-success' : status === 'different' ? 'bg-warning' : status === 'error' ? 'bg-error' : 'bg-base-content/15'}`;
      const offset = block?.offset ?? page * 4096;
      const detail = block?.error ? ` · ${block.error}` : '';
      square.title = `Block 0x${page.toString(16).toUpperCase().padStart(3, '0')} · 0x${offset.toString(16).toUpperCase().padStart(6, '0')} · ${status}${detail} · ${blockPurpose(page, records)}`;
      square.setAttribute('aria-label', square.title);
      cells.append(square);
    }
    summary.textContent = `${counts.match} match · ${counts.different} different · ${counts.error} error${counts.pending ? ` · ${counts.pending} not checked` : ''}`;
    header.append(title, summary);
    row.append(header, cells);
    groups.append(row);
  }
  const pending = totals.pending ? ` · ${totals.pending} not checked` : '';
  $('wdiffsummary').textContent = `${totals.match} match · ${totals.different} different · ${totals.error} error${pending}`;
  panel.hidden = false;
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
  wblockProgress = null;
  wlastPhase = '';
  $('result').hidden = true;
  $('wresult').hidden = true;
  $('wdanger').hidden = true;
  $('wdiff').hidden = true;
  $('wdiffsummary').textContent = '';
  $('wdiffgroups').replaceChildren();
  $('wsteps').hidden = !write;
  $('wmode').hidden = !write;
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
    virtualOnly = !!info.virtual_only;
    if (virtualOnly) {
      $('runtime-note').textContent = 'Browser demo · The virtual ECU and session files live in this tab. Reload to start fresh.';
      $('physical-devices').disabled = true;
      $('physical-devices').title = 'Available in the desktop app';
      $('vlstart').title = 'Available in the desktop app';
    }
  } catch (e) {
    log('could not reach the local server: ' + e);
    toast('Local server unreachable', 'error');
  }
  setDeviceFields(storedDevice());
  if (virtualOnly) {
    $('usbnone').textContent = 'Use the desktop app to connect a physical adapter.';
  } else {
    await scanDevices();
  }
  // the device picked before the reload, else -transport, else the virtual ECU
  const pick = storedPick();
  if (!virtualOnly && pick && pick.under === defaultTransport && pickDevice(pick)) {
    if (pick.id === 'adapter') await scanDevices(); // a picked port stays usable
  } else if (defaultTransport) {
    selectTransport(defaultTransport);
  }
  setLink('idle');
  updateRoute();
  updateWifiWarning();
  // a read or write that runs (on the server, or on the WiCAN) shows again
  const reading = await refreshReadStatus();
  await refreshWriteStatus();
  await refreshReadLockStatus();
  if (!reading && !wjob && wicanSelected() && deviceValue()) {
    const c = wicanCheck || await checkWiCAN();
    if (c && c.reading) followWiCANRead();
  }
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
  $('read-registry').hidden = !ev.saved;
  $('read-registry-error').hidden = !ev.saveError;
  if (ev.saveError) $('read-registry-error').textContent = 'Registry save failed. Download this BIN to keep it. ' + ev.saveError;
  document.dispatchEvent(new Event('registrychange'));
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
  // with the WiCAN Pro picked, the WiCAN reads into its SD card on its own
  const device = wicanSelected() ? deviceValue() : '';
  log(`read started on ${device ? 'the WiCAN Pro at ' + hostLabel(device) : transport} (${MODULE_LABEL[$('rmodule').value]})`);
  let r;
  try {
    // The flash size is always detected from the ECU's mirrored ROM metadata.
    r = await (await api('/api/read', { method: 'POST', body: JSON.stringify({ transport, size: 'Auto', module: $('rmodule').value, device }) })).json();
  } catch (e) {
    failRead('read failed: ' + e);
    return;
  }
  if (r.error) { failRead('read failed: ' + r.error); return; }
  attachRead(r.job);
}

// attachRead follows a read job's events; the stream replays them from the
// start, so a reloaded page shows the whole read (and its result, once done).
function attachRead(job) {
  attached.add(job);
  currentJob = job;
  if (es) es.close();
  es = new EventSource(`/api/read/stream?job=${job}&token=${TOKEN}`);
  es.onmessage = (m) => {
    if (!m.data) return;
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

// reattachRead shows a read the server runs (or ended unseen) on a reloaded
// page: its device, module, progress and log.
function reattachRead(a) {
  resetProgress(false);
  setBusy(true);
  showConnector(a);
  if (a.module in MODULE_LABEL) $('rmodule').value = a.module;
  setLink('busy');
  setPhase('Reading flash…', true);
  $('cancel').hidden = !!a.done;
  attachRead(a.job);
}

// refreshReadStatus reattaches to the server's read after a page reload.
async function refreshReadStatus() {
  try {
    const s = await (await fetch(`/api/read/status?token=${TOKEN}`)).json();
    if (s.active && !es && !busy && !attached.has(s.active.job)) reattachRead(s.active);
    return !!s.active;
  } catch {
    return false;
  }
}

// followWiCANRead takes over a read the WiCAN runs that this server does not
// follow (it restarted meanwhile, or the CLI started the read).
async function followWiCANRead() {
  if (busy || es || wjob) return;
  try {
    const r = await (await api(`/api/read/follow?device=${encodeURIComponent(deviceValue())}`, { method: 'POST' })).json();
    if (r.job) reattachRead({ job: r.job, device: r.device, module: r.module });
  } catch { /* the check line still says what runs */ }
}

async function cancel() {
  if (currentJob) await api(`/api/read/cancel?job=${currentJob}`, { method: 'POST' });
}

let lastReadLock = null;
let pendingReadLockProposal = null;
let readLockSearchES = null;
let readLockSearchJob = '';
let readLockHoldTimer = null;
let readLockHoldInterval = null;
let readLockHoldActive = false;
let readLockHoldPointerId = null;
let readLockProposalLoading = false;
let readLockSearchStartedAt = 0;
const READ_LOCK_HOLD_MS = 5000;

function updateReadLockButton() {
  const button = $('readlockunlock');
  if (!button) return;
  const detected = lastReadLock?.status === 'detected';
  const selectedFileInvalid = !!wimage && !wready;
  button.disabled = busy || !detected || selectedFileInvalid;
  button.title = selectedFileInvalid
    ? 'The selected CUW or BIN is not ready'
    : detected ? 'Review read-lock unlock; a matching stock CUW may be selected from the registry automatically' : 'Unlock unavailable';
  button.setAttribute('aria-label', button.title);
}

function renderReadLock(lock) {
  lastReadLock = lock || null;
  if (typeof updateReadLockButton === 'function') updateReadLockButton();
  if (typeof updateReadLockHoldState === 'function') updateReadLockHoldState();
}

// fields arrive in display order: VIN, Software, Hardware, CVN, Flash, Gateway, Read lock
function renderIds(fields) {
  lastIdentityFields = fields || null;
  updateVINRevealButton();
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
    field.textContent = f.name === 'CVN' ? 'OBD CVN' : f.name;
    if (f.name === 'CVN') tr.title = 'Reported by the ECU on the last identity read (Mode 09 PID 06).';
    else if (f.detail) tr.title = f.detail;
    const value = document.createElement('td');
    const unset = f.value.startsWith('Not ');
    value.className = unset ? 'pr-0 text-right text-sm text-base-content/50' : 'pr-0 text-right font-mono text-sm break-all';
    if (f.name === 'Gateway') {
      value.className = 'pr-0 text-right text-sm';
      if (f.value === 'Unknown' || f.value === 'Detected (unsupported)') value.classList.add('text-warning');
    }
    if (f.name === 'Read lock') {
      value.className = 'pr-0 text-right text-sm';
      if (f.value === 'Locked' || f.value === 'Unknown') value.classList.add('text-warning');
      if (f.value === 'Unlocked') value.classList.add('text-success');
    }
    if (f.name === 'VIN' && f.value !== 'Not reported') {
      const group = document.createElement('span');
      group.className = 'inline-flex max-w-full items-center gap-1';
      const vin = document.createElement('span');
      vin.textContent = showVIN ? f.value : 'Hidden';
      if (!showVIN) vin.className = 'text-base-content/60';
      group.append(vin, vinRevealButton, vinEditButton);
      value.appendChild(group);
    } else if (f.name === 'Read lock') {
      const group = document.createElement('span');
      group.className = 'inline-flex max-w-full items-center gap-1';
      const status = document.createElement('span');
      status.textContent = f.value;
      const unlock = document.createElement('button');
      unlock.id = 'readlockunlock';
      unlock.type = 'button';
      unlock.className = 'btn btn-ghost btn-xs btn-square shrink-0';
      unlock.setAttribute('aria-label', 'Unlock unavailable');
      unlock.title = 'Unlock unavailable';
      unlock.setAttribute('aria-haspopup', 'dialog');
      unlock.setAttribute('aria-controls', 'readlockdialog');
      unlock.innerHTML = `<svg class="size-4" fill="none" viewBox="0 0 24 24" stroke-width="1.75" stroke="currentColor" aria-hidden="true"><rect x="5" y="10" width="14" height="10" rx="2"/><path stroke-linecap="round" stroke-linejoin="round" d="M8 10V7.5a4 4 0 0 1 7.5-1.9"/></svg>`;
      unlock.addEventListener('click', reviewReadLock);
      group.append(status, unlock);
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
  showVIN = false;
  lastIdentityFields = null;
  $('idtable').replaceChildren();
  $('idtable').hidden = true;
  $('idempty').hidden = false;
  renderVehicle(null);
  renderReadLock(null);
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
    renderReadLock(r.readLock);
    const gateway = (r.fields || []).find(f => f.name === 'Gateway');
    if (gateway) log(`gateway: ${gateway.value}${gateway.detail ? ' — ' + gateway.detail : ''}`);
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
let wdiffReports = null;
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
 login: 2, dry_complete: 1, power_cycle: 2,
  connect: 0, preflight: 0, boot: 0, confirm: 1, arming: 2, preverifying: 2, preverify_match: 2, preverify_mismatch: 2,
  header_started: 3, header_committed: 3, flash_started: 4, flash_committed: 4, finalizing: 5,
};
// A CUW update writes no header record; the loader verifies the flash (17) instead.
const CUW_STEP_OF = { ...STEP_OF, flash_started: 3, flash_committed: 3, verifying: 4, finalizing: 5 };
const STEPS = ['Preflight', 'Confirm', 'Loader', 'Header', 'Flash', 'Finalize'];
const CUW_STEPS = ['Preflight', 'Confirm', 'Loader', 'Flash', 'Verify', 'Finish'];
// On the WiCAN: stage 1 (this computer) checks, confirms and stages; stage 2
// (the WiCAN, on its own) arms, flashes and verifies.
const WICAN_STEP_OF = {
  connect: 0, preflight: 0, confirm: 1, confirmed: 1, staging: 2,
  onwican: 3, arming: 3, login: 3, preverifying: 3, flash_started: 4, waiting: 4, verifying: 5, finalizing: 5,
};
const WICAN_STEPS = ['Check', 'Confirm', 'Stage', 'Arm', 'Flash', 'Verify'];
const WICAN_BIN_STEPS = ['Check', 'Confirm', 'Stage', 'Arm', 'Flash', 'Finalize']; // a BIN ends with its 55, no 17
// A dry run has no hold and flashes nothing: the loaders only compare (17).
const WICAN_DRY_STEP_OF = { ...WICAN_STEP_OF, preflight: 1, login: 4, waiting: 4, preverifying: 5, verifying: 5 };
const WICAN_DRY_STEPS = ['Check', 'Identify', 'Stage', 'Arm', 'Log in', 'Compare'];
const HOST_DRY_STEP_OF = { connect: 0, preflight: 1, arming: 2, login: 3, preverifying: 4, verifying: 4, finalizing: 5 };
const HOST_DRY_STEPS = ['Connect', 'Identify', 'Arm', 'Log in', 'Compare', 'Done'];
let wcuw = false;       // the picked file is a CUW update
const MODULE_LABEL = { engine: 'Engine', transmission: 'TCM' };
let wcomparing = false;
let wblockProgress = null;
// Detailed dry runs publish one "verifying" phase per native block. Keep the
// last phase so those progress messages do not reset the same transfer.
let wlastPhase = '';
let wflashStarted = false;
let wflow = { cuw: false, bin: false };
let wstepOf = STEP_OF;  // the running job's step map
const PROGRAMMING = new Set(['arming', 'header_started', 'header_committed', 'flash_started', 'flash_committed', 'finalizing']);
const RESULT = { ok: 'alert alert-soft alert-success text-sm', err: 'alert alert-soft alert-error text-sm' };

// the setup checks of the chosen route: this computer's adapter or the WiCAN
function checklist() {
  return [...document.querySelectorAll('[data-wcheck]')].filter((c) => !c.closest('[data-route]')?.hidden);
}

function updateWriteButton() {
  const wican = wicanOn();
  $('woperationhint').hidden = !wimage || !wready;
  $('wstart').disabled = busy || wpending || !!wicanRec || !wready || (wican && !wicanReady());
  $('wdry').disabled = busy || wpending || !!wicanRec || !wready || (wican && !wicanReady(true));
  $('wstartlabel').textContent = 'Write ECU';
  if (typeof updateDifferentialButton === 'function') updateDifferentialButton();
  if (typeof updateReadLockButton === 'function') updateReadLockButton();
}

function updateDifferentialButton() {
  const option = $('wdiffoption');
  const button = $('wdiffwrite');
  if (!option || !button) return;
  const blocks = (wdiffReports || []).flatMap((r) => (r.blocks || []).filter((b) => b.status === 'different'));
  const eligible = !!wimage && wready && !wcuw && !wicanOn() && !busy && !wpending && !wicanRec && blocks.length > 0;
  option.hidden = !eligible;
  button.disabled = !eligible;
  if (eligible) $('wdiffhint').textContent = `${blocks.length} changed native block${blocks.length === 1 ? '' : 's'} saved for this exact BIN. YotaFlash will recheck them before any erase.`;
}

function updateWifiWarning() {
  $('wwifi').hidden = wicanSelected() || !/^(tcp|slcan|j2534):\/\//.test(transportValue());
}

// ---- the WiCAN route ----------------------------------------------------------
// A CUW update can run on the WiCAN Pro's own script engine: the server checks
// the WiCAN, identifies the cores there, asks for the hold, stages the records
// on its SD card and follows the run.
let wicanCheck = null; // the last /api/wican/status answer for the address in the field
let wicanRec = null;   // a WiCAN write that needs attention (pending/wican.json)
let wwican = false;    // the attached job runs on the WiCAN
let wdryrun = false;   // and is a dry run
const DEVICE_KEY = 'yotaflash.wican';

const wicanSelected = () => $('devwican').checked;
let wpartCount = 0; // the parts of the checked CUW
// any checked image goes to the WiCAN once it is picked: a CUW update or a BIN
const wicanOn = () => !!wimage && wicanSelected();

// deviceValue is what the server takes: the WiCAN's network address, or "virtual".
function deviceValue() { return $('wdevice').value.trim(); }

// setDeviceFields puts a stored or suggested address into the field, as a bare
// host: the server adds http://. An address list stored by an earlier version
// keeps its first address.
function setDeviceFields(list) { $('wdevice').value = (list || '').split(',')[0].trim().replace(/^http:\/\//, '').replace(/\/$/, ''); }

// the WiCAN's host, for its own SLCAN
function wicanHost() {
  const m = /^(?:https?:\/\/)?([^/:?#\s]+)(?::\d+)?\/?$/.exec(deviceValue());
  return m && m[1] !== 'virtual' ? m[1] : '';
}

// the header's name for the picked device
function deviceLabel() {
  if (!wicanSelected()) return adapterLabel(transportValue());
  const d = deviceValue();
  return `WiCAN Pro · ${d === 'virtual' ? 'virtual' : d ? hostLabel(d) : 'no address'}`;
}

// The WiCAN entry flashes on the device; reads, IDs and diagnostics go through
// the WiCAN's own SLCAN at its address (the Virtual ECU for the virtual WiCAN).
function readsTransport() {
  if (deviceValue() === 'virtual') return 'sim://';
  const host = wicanHost();
  return host ? `tcp://${host}:3333` : '';
}
const wicanReady = (dry = false) => !!wicanCheck && wicanCheck.reachable && wicanCheck.flash && !wicanCheck[dry ? 'dry_problem' : 'problem'];

// The picked device is kept across reloads, unless the server was started
// with another -transport since.
const PICK_KEY = 'yotaflash.device';

function storePick() {
  const picked = document.querySelector('input[name=device]:checked');
  if (!picked) return;
  const pick = { id: picked.id || 'adapter', value: picked.value, net: $('transport').value.trim(), under: defaultTransport };
  try { localStorage.setItem(PICK_KEY, JSON.stringify(pick)); } catch { /* private window */ }
}

function storedPick() {
  try { return JSON.parse(localStorage.getItem(PICK_KEY) || 'null'); } catch { return null; }
}

// pickDevice selects a stored pick again; false when its adapter is not listed.
function pickDevice(p) {
  if (p.id === 'devwican' || p.id === 'sim') {
    $(p.id).checked = true;
  } else if (p.id === 'devnet') {
    $('transport').value = p.net || '';
    $('devnet').checked = true;
  } else {
    const radio = deviceRadios().find((r) => r.value === p.value);
    if (!radio) return false;
    radio.checked = true;
  }
  return true;
}

// showConnector picks the device a running job uses: a WiCAN's address, or a
// transport (sim://, a USB port, a network address).
function showConnector(a) {
  if (a.device) {
    $('devwican').checked = true;
    setDeviceFields(a.device);
  } else if (a.transport) {
    selectTransport(a.transport);
  }
  storePick();
  wicanCheck = null;
  updateRoute();
}

function storedDevice() {
  try { return localStorage.getItem(DEVICE_KEY) || ''; } catch { return ''; }
}

function storeDevice(d) {
  try { localStorage.setItem(DEVICE_KEY, d); } catch { /* private window: the field keeps it for this visit */ }
}

// a network transport names the WiCAN's host: tcp://host:3333 or j2534://host:6809
// (the picked device's, or the network address field's, which -transport fills)
function deviceFromTransport() {
  for (const t of [wicanSelected() ? '' : transportValue(), $('transport').value.trim()]) {
    const m = /^(?:tcp|slcan|j2534):\/\/([^/:?]+)/.exec(t);
    if (m) return m[1];
  }
  return '';
}

function updateRoute() {
  // The selected WiCAN is already identified by the route controls and
  // status line; keep the large explanatory banner out of the flash card.
  $('wroute').hidden = true;
  $('wroutedev').textContent = wicanSelected() ? deviceLabel() : '';
  document.querySelectorAll('[data-route]').forEach((el) => { el.hidden = el.dataset.route !== (wicanOn() ? 'wican' : 'local'); });
  if (wicanSelected() && !wicanCheck && deviceValue()) checkWiCAN();
  showWiCANCheck();
  updateWifiWarning();
  updateWriteButton();
}

function showWiCANCheck() {
  const c = wicanCheck;
  let cls = 'text-base-content/60';
  let text = deviceValue() ? 'Checking…' : 'Enter the WiCAN\'s address and check it.';
  if (c && c.reachable && c.flash && c.running) {
    // a read or write running there is this page's, or one it can follow
    text = c.reading
      ? `Reading the ${c.reading === 'transmission' ? 'TCM' : 'engine'} on the WiCAN (run ${c.run})`
      : `Run ${c.run} is running on the WiCAN${c.phase ? ` (${c.phase})` : ''}`;
  } else if (c) {
    const problem = c.problem;
    cls = problem ? 'text-error' : 'text-success';
    text = problem
      ? '✗ ' + problem
      : `✓ Ready: script engine on, Allow reflash on, max runtime ${Math.round(c.max_runtime_ms / 1000)} s, flash lock ${c.lock}`;
  }
  $('wdevstatus').className = `mt-1.5 whitespace-pre-line text-xs leading-relaxed ${cls}`;
  $('wdevstatus').textContent = text;
  $('wroutestatus').className = `mt-2 whitespace-pre-line text-xs leading-relaxed ${cls}`;
  $('wroutestatus').textContent = text;
}

async function checkWiCAN() {
  const device = deviceValue();
  if (!device) { wicanCheck = null; showWiCANCheck(); updateWriteButton(); return null; }
  wicanCheck = null;
  showWiCANCheck();
  try {
    const r = await (await fetch(`/api/wican/status?device=${encodeURIComponent(device)}&token=${TOKEN}`)).json();
    if (deviceValue() !== device) return null; // the fields changed meanwhile
    wicanCheck = r.error ? { reachable: false, problem: r.error } : r;
    if (r.device) storeDevice(device);
  } catch (e) {
    wicanCheck = { reachable: false, problem: 'the local server is not responding' };
  }
  showWiCANCheck();
  updateWriteButton();
  return wicanCheck;
}

// askDialog opens a question with one button per choice and resolves to the
// chosen value, or null when dismissed. A newer question replaces an open one,
// which resolves to null.
let askResolve = null;

function askDialog(title, body, choices) {
  const dlg = $('wask');
  if (askResolve) { const r = askResolve; askResolve = null; r(null); }
  $('wasktitle').textContent = title;
  $('waskbody').textContent = body;
  return new Promise((resolve) => {
    askResolve = resolve;
    $('waskactions').replaceChildren(...choices.map((c) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = `btn btn-sm ${c.cls || 'btn-soft'}`;
      b.textContent = c.label;
      b.addEventListener('click', () => {
        if (askResolve !== resolve) return;
        askResolve = null;
        dlg.close();
        resolve(c.value);
      });
      return b;
    }));
    if (!dlg.open) dlg.showModal();
  });
}

$('wask').addEventListener('close', () => {
  if ($('wask').open) return;
  const r = askResolve;
  askResolve = null;
  if (r) r(null); // dismissed (Escape)
});

async function stopOnWiCAN() {
  const job = wjob;
  const v = await askDialog('Stop the run on the WiCAN?',
    'Before the erase, the run ends with nothing erased.\nAfter it, the part being written still finishes; a part that has not started does not start.',
    [{ label: 'Keep running', value: false }, { label: 'Stop', value: true, cls: 'btn-error' }]);
  if (!v || job !== wjob) {
    if (job === wjob && wpromptEv) answerPrompt(wpromptEv); // the question this dialog covered
    return;
  }
  try {
    const r = await (await api(`/api/write/stop?job=${job}`, { method: 'POST' })).json();
    if (r.error) toast('Stop: ' + r.error, 'error');
  } catch (e) {
    toast('Could not reach the server: ' + e, 'error');
  }
}

async function answerPrompt(ev) {
  const job = wjob;
  $('wask').dataset.prompt = '1';
  const choice = await askDialog(wwican ? 'The WiCAN asks' : 'Power-cycle the ECM', ev.text, ev.choices.map((c) => ({ label: c, value: c, cls: 'btn-primary' })));
  delete $('wask').dataset.prompt;
  if (choice === null || job !== wjob) return;
  try {
    const r = await (await api(`/api/write/answer?job=${job}`, { method: 'POST', body: JSON.stringify({ value: choice }) })).json();
    if (r.error) toast(r.error, 'error');
  } catch (e) {
    toast('Could not reach the server: ' + e, 'error');
  }
}

const OUTCOME_TITLE = {
  running: 'A WiCAN run is going on',
  lost: 'YotaFlash lost track of a WiCAN run',
  recover: 'A WiCAN write was interrupted',
  'check-tcm': 'The TCM\'s end of programming went unanswered',
  'check-bin': 'The BIN\'s finalizer went unanswered',
  'power-cycle': 'The WiCAN still holds its flash lock',
  'late-stop': 'The WiCAN still holds its flash lock',
  inspect: 'A WiCAN write needs a look',
};

const OUTCOME_ADVICE = {
  running: 'The run goes on on the WiCAN. Follow it here; do not power-cycle the ECM.',
  lost: 'The run may still be going on. Do not power-cycle the ECM: follow it, or recover once it has stopped with a part half-written.',
  recover: 'Keep the ECM powered and recover the part. The WiCAN reuses the files it staged.',
  'check-tcm': 'Do not recover. Power-cycle the ECM and check that the TCM answers (Read IDs), then release the lock.',
  'check-bin': 'Every record was written. Do not recover now: power-cycle the ECM and read IDs. If it runs, release the lock; if it does not boot, recover it with the CLI (yotaflash wican recover -force -password target).',
  'power-cycle': 'Nothing on the ECM is half-written. Power-cycle it, then release the lock.',
  'late-stop': 'Every part was written and verified. Power-cycle the ECM, then release the lock.',
  inspect: 'Keep the ECM powered and read the activity log before doing anything else.',
};

async function renderWiCANBanner() {
  const rec = wicanRec;
  $('wicanbar').hidden = !rec;
  if (!rec) return;
  const parts = (rec.changes || []).map((c) => `${MODULE_LABEL[c.module] || c.module} ${c.installed} → ${c.target}`).join(', ');
  const part = rec.part ? ` the ${MODULE_LABEL[rec.part] || rec.part}` : '';
  $('wicantitle').textContent = (OUTCOME_TITLE[rec.outcome] || 'A WiCAN write needs attention') + (rec.outcome === 'recover' && part ? `:${part} is half-written` : '');
  $('wicaninfo').textContent = [parts, adapterLabel(rec.device), rec.run ? `run ${rec.run}` : '', rec.started ? new Date(rec.started).toLocaleString() : ''].filter(Boolean).join(' · ');
  const advice = [OUTCOME_ADVICE[rec.outcome] || '', rec.error ? `Last error: ${rec.error}` : ''].filter(Boolean).join(' ');
  $('wicanadvice').textContent = advice + ' Checking the WiCAN…';
  ['wicanfollow', 'wicanrecover', 'wicanrelease', 'wicanforget'].forEach((id) => { $(id).hidden = true; });
  let live = null;
  try {
    live = await (await fetch(`/api/wican/status?device=${encodeURIComponent(rec.device)}&token=${TOKEN}`)).json();
  } catch { /* shown below */ }
  if (wicanRec !== rec) return;
  if (!live || !live.reachable || !live.flash) {
    $('wicanadvice').textContent = `${advice} The WiCAN at ${rec.device} does not answer${live && live.problem ? ': ' + live.problem : ''}.`;
    return;
  }
  const mine = rec.run && live.run === rec.run;
  if (['lost', 'running'].includes(rec.outcome) && mine && !live.running && live.result && live.result.run === rec.run && !reconciling) {
    // the run ended while nobody followed it: read how, then show what it left
    reconciling = true;
    await wicanAction('/api/wican/follow', (r) => log(`WiCAN run ${rec.run} ended while YotaFlash was not following it: ${r.outcome}`));
    reconciling = false;
    return;
  }
  if (live.running && mine && !busy && !wjob && !reconciling) {
    // the run goes on without this server (it restarted): follow it again
    reconciling = true;
    showConnector({ device: rec.device });
    await wicanAction('/api/wican/follow', (r) => attachWrite(r.job, false, rec.device, true, { wican: true }));
    reconciling = false;
    return;
  }
  $('wicanadvice').textContent = `${advice} Now: flash lock ${live.lock}, ECU ${live.ecu_state || '—'}${live.running ? `, run ${live.run} running (${live.phase || '…'})` : ''}.`;
  const held = live.lock === 'failed' || live.lock === 'recovery';
  const halfWritten = ['recover', 'lost', 'running'].includes(rec.outcome);
  const jobParts = rec.params && rec.params.parts ? String(rec.params.parts).split(',') : [];
  const named = rec.part || (jobParts.length === 1 ? jobParts[0] : '');
  $('wicanfollow').hidden = !live.running || !mine;
  $('wicanrecover').hidden = live.running || !held || !halfWritten || !named;
  $('wicanrelease').hidden = live.running || !held || halfWritten || live.ecu_state === 'loader' || live.lock === 'recovery';
  $('wicanforget').hidden = live.running || live.lock !== 'idle';
  if (halfWritten && held && !live.running && !named) {
    $('wicanadvice').textContent += ' The record does not say which part is half-written: recover it with yotaflash wican recover -part.';
  }
  if (live.running && !mine) {
    $('wicanadvice').textContent += ` The WiCAN runs run ${live.run}, not this record's: follow it with yotaflash wican follow.`;
  }
}

let reconciling = false;

async function wicanAction(path, done) {
  try {
    const r = await (await api(path, { method: 'POST' })).json();
    if (r.error) {
      toast(r.error, 'error');
      return;
    }
    done(r);
  } catch (e) {
    toast('Could not reach the server: ' + e, 'error');
  }
  refreshWriteStatus();
  if (wicanOn()) checkWiCAN();
}

function openWiCANRecover() {
  const rec = wicanRec;
  if (!rec) return;
  const parts = rec.params && rec.params.parts ? String(rec.params.parts).split(',') : [];
  const part = rec.part || (parts.length === 1 ? parts[0] : '');
  if (!part) return;
  // a BIN's header record holds the destination's password: once it was
  // written, a blank loader takes that one (ProgramBIN tries it first)
  const afterHeader = !!(rec.bin && rec.header_written);
  $('wrecbody').textContent = `The WiCAN rewrites the ${MODULE_LABEL[part] || part} from its erase, with the files it staged on its SD card. Keep the same ECM connected.` +
    (afterHeader ? ' The BIN\'s header record was written, so after a power cycle its loader likely takes the destination\'s password.' : '');
  document.querySelectorAll('input[name=wrecpow]').forEach((r) => { r.checked = false; });
  document.querySelector(`input[name=wrecpw][value=${afterHeader ? 'target' : 'installed'}]`).checked = true;
  $('wrecpass').hidden = true;
  $('wrecgo').disabled = true;
  $('wrecdlg').showModal();
}

async function startWiCANRecover() {
  const powered = document.querySelector('input[name=wrecpow]:checked')?.value;
  if (!powered || !wicanRec) return;
  const password = powered === 'power-cycled' ? document.querySelector('input[name=wrecpw]:checked').value : 'installed';
  const q = new URLSearchParams({ route: 'wican', powered, password });
  $('wrecdlg').close();
  const device = wicanRec.device;
  log(`WiCAN recovery requested (${powered}, ${password} password)`);
  try {
    const r = await (await api(`/api/recover?${q}`, { method: 'POST' })).json();
    if (r.error) {
      toast('Recovery refused: ' + r.error, 'error');
      return;
    }
    attachWrite(r.job, true, device, true, { wican: true });
  } catch (e) {
    toast('Recovery failed to start: ' + e, 'error');
  }
}

async function onImagePicked() {
  const file = $('wfile').files[0];
  await setWriteImage(file ? file.name : '', file);
}

let writeImageRequest = 0;
// setWriteImage loads a BIN or CUW as the write image and runs the writer's
// offline checks on it. The file picker and the tune page both use it.
async function setWriteImage(name, data) {
  const request = ++writeImageRequest;
  $('wfilename').textContent = data ? name : 'No file selected';
  $('wfilename').classList.toggle('text-base-content/50', !data);
  wimage = null;
  wready = false;
  wcuw = false;
  wdiffReports = null;
  $('wdiffoption')?.setAttribute('hidden', '');
  $('wreport').hidden = true;
  updateRoute();
  if (!data) return;
  try {
    if (data instanceof Blob) data = await data.arrayBuffer();
    if (request !== writeImageRequest) return false;
    const r = await (await api('/api/write/check', { method: 'POST', body: data, headers: { 'Content-Type': 'application/octet-stream' } })).json();
    if (request !== writeImageRequest) return false;
    wimage = data;
    wready = !!r.ok;
    wcuw = r.kind === 'cuw';
    wdiffReports = r.dry_run ? [r.dry_run] : null;
    const parts = r.parts || [];
    $('wstatus').textContent = r.ok ? (wcuw ? '✓ Ready to update' : '✓ Ready to write') : '✗ Not writable';
    $('wstatus').className = r.ok ? 'font-medium text-success' : 'font-medium text-error';
    $('wcal').textContent = wcuw
      ? ['CUW', fmtBytes(r.bytes || data.byteLength)].join(' · ')
      : [MODULE_LABEL[r.module], r.calibration, r.stored_adler32 && `ROM Adler-32 ${r.stored_adler32}`, fmtBytes(r.bytes || data.byteLength), r.ok && !r.verified && 'self-checked'].filter(Boolean).join(' · ');
    // A CUW lists each module it updates, in Toyota's order; a two-part one can be applied in part.
    $('wparts').replaceChildren(...parts.map((p) => {
      const li = document.createElement('li');
      li.textContent = `${MODULE_LABEL[p.module] || p.module}: ${(p.sources || []).join(' or ')} → ${p.calibration}${p.stored_adler32 ? ` · ROM Adler-32 ${p.stored_adler32}` : ''}${p.verified ? '' : ' (self-checked)'}`;
      return li;
    }));
    $('wparts').hidden = !parts.length;
    $('wpart').value = '';
    wpartCount = parts.length;
    $('wpartpick').hidden = parts.length < 2;
    $('wcvnrow').hidden = r.kind !== 'bin';
    $('wcvn').textContent = r.obd_cvn?.value || 'Unknown';
    $('wcvnnote').textContent = r.obd_cvn?.note || r.cvn_reference_error || 'No recorded CVN for this SHA-256.';
    $('wsha').textContent = r.sha256 ? 'SHA-256  ' + r.sha256 : '';
    $('wproblem').textContent = r.error || '';
    $('wproblem').hidden = !r.error;
    $('wreport').hidden = false;
    updateRoute();
    log(`write target ${name}: ${r.ok ? 'ready' : r.error}`);
  } catch (e) {
    if (request !== writeImageRequest) return false;
    toast('Could not check the image: ' + e, 'error');
  }
  updateWriteButton();
  return wready;
}

function renderReadLockProposal(p) {
  const searching = !!p.brute_force;
  const writeProposed = !searching && Array.isArray(p.patches) && p.patches.length > 0;
  $('readlocksummary').textContent = searching
    ? `The installed ECU refused the checksum memory read. YotaFlash can search the 16-bit balancing word with complete-record 0x17 comparisons. Power-cycle the ECM before starting. This is read-only: no erase or write occurs during the search. ${p.estimated || ''}`
    : p.template
    ? `The installed ECU is refusing memory reads. The selected factory ${p.calibration} image supplies the unchanged record bytes; the ECU supplied its live checksum fields. Only the two native records listed below will be compared, erased and rewritten.`
    : `The installed ECU is refusing memory reads. The selected ${p.calibration} image is the baseline (${fmtBytes(p.size)}); only the two native records listed below will be compared, erased and rewritten.`;
  const table = document.createElement('table');
  table.className = 'table table-xs font-mono text-xs';
  table.innerHTML = '<thead><tr><th>Offset</th><th>Before</th><th>After</th><th>Purpose</th></tr></thead>';
  const tbody = document.createElement('tbody');
  const patches = p.patches || (searching ? [{ offset: '0x3080', old: 'unknown', new: '0000–FFFF', purpose: 'read-only balancing-word search' }] : []);
  for (const d of patches) {
    const tr = document.createElement('tr');
    for (const value of [d.offset, d.old, d.new, d.purpose]) {
      const td = document.createElement('td');
      td.textContent = value;
      tr.appendChild(td);
    }
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  $('readlockdiffs').replaceChildren(table);
  $('readlockalgorithm').textContent = p.algorithm || '';
  $('readlockrisks').replaceChildren(...(p.risks || []).map((risk) => {
    const li = document.createElement('li');
    li.textContent = risk;
    return li;
  }));
  $('readlockrisksbox').hidden = !writeProposed;
  $('readlockhold').hidden = false;
  $('readlockholdhint').hidden = false;
  $('readlockcancel').textContent = 'Cancel';
  $('readlockcancel').disabled = false;
  const progress = $('readlockprogress');
  progress.hidden = !searching;
  if (searching) {
    const total = Number(p.search_total || 65536);
    $('readlockprogressbar').max = total;
    $('readlockprogressbar').value = 0;
    $('readlockprogresslabel').textContent = `0 / ${total.toLocaleString()}`;
    readLockSearchStartedAt = 0;
    $('readlockprogressruntime').textContent = '—';
    $('readlockprogresseta').textContent = '—';
    $('readlockprogressdetail').textContent = `${p.estimated || 'No erase or write occurs during this search.'} Keep the ECM and adapter powered.`;
  }
  updateReadLockHoldState();
}

async function reviewReadLock() {
  if (!lastReadLock || lastReadLock.status !== 'detected' || (wimage && !wready)) {
    toast('The ECU is not ready for a read-lock review', 'error');
    return;
  }
  readLockProposalLoading = true;
  setBusy(true);
  setLink('busy');
  try {
    const q = new URLSearchParams({ transport: transportValue() });
    const options = { method: 'POST' };
    if (wimage) {
      options.body = wimage;
      options.headers = { 'Content-Type': 'application/octet-stream' };
    }
    const r = await (await api(`/api/readlock/proposal?${q}`, options)).json();
    if (r.error) throw new Error(r.error);
    pendingReadLockProposal = r;
    renderReadLockProposal(r);
    $('readlockdialog').showModal();
    setLink('ok');
  } catch (e) {
    setLink('err');
    toast('Read-lock proposal refused: ' + e.message, 'error');
  } finally {
    readLockProposalLoading = false;
    setBusy(false);
  }
}

function updateReadLockHoldState() {
  const button = $('readlockhold');
  if (!button) return;
  const searching = !!pendingReadLockProposal?.brute_force;
  // Do not disable the button while it is held. Chrome can cancel the active
  // pointer sequence when a button becomes disabled during pointerdown.
  button.disabled = busy || !pendingReadLockProposal;
  if (!readLockHoldActive) {
    $('readlockholdtext').textContent = searching ? 'Brute Force Checksum' : 'Unlock ECU Read';
    if (!busy) {
      $('readlockholdhint').textContent = 'Hold the button for 5 seconds to confirm.';
    } else if (readLockProposalLoading) {
      $('readlockholdhint').textContent = 'Preparing the unlock proposal…';
    } else if (!readLockSearchES) {
      $('readlockholdhint').textContent = searching ? 'Starting the read-only search…' : 'Applying the selective unlock…';
    }
  }
}

function cancelReadLockHold() {
  if (!readLockHoldActive) return;
  const button = $('readlockhold');
  if (readLockHoldPointerId !== null && button?.releasePointerCapture) {
    try { button.releasePointerCapture(readLockHoldPointerId); } catch { /* already released */ }
  }
  readLockHoldActive = false;
  readLockHoldPointerId = null;
  clearTimeout(readLockHoldTimer);
  clearInterval(readLockHoldInterval);
  readLockHoldTimer = null;
  readLockHoldInterval = null;
  $('readlockholdfill').style.width = '0%';
  updateReadLockHoldState();
}

function startReadLockHold(event) {
  const button = $('readlockhold');
  if (!button || button.disabled || readLockHoldActive) return;
  readLockHoldActive = true;
  if (event?.pointerId !== undefined) {
    readLockHoldPointerId = event.pointerId;
    if (button.setPointerCapture) {
      try { button.setPointerCapture(event.pointerId); } catch { /* unsupported or already released */ }
    }
  }
  const started = performance.now();
  const searching = !!pendingReadLockProposal?.brute_force;
  const fill = $('readlockholdfill');
  fill.style.width = '0%';
  button.setAttribute('aria-busy', 'true');
  $('readlockholdhint').textContent = 'Keep holding… 5.0s';
  $('readlockholdtext').textContent = searching ? 'Brute Force Checksum' : 'Unlock ECU Read';
  readLockHoldInterval = setInterval(() => {
    const elapsed = Math.min(READ_LOCK_HOLD_MS, performance.now() - started);
    fill.style.width = `${(elapsed / READ_LOCK_HOLD_MS) * 100}%`;
    $('readlockholdhint').textContent = `Keep holding… ${Math.max(0, (READ_LOCK_HOLD_MS - elapsed) / 1000).toFixed(1)}s`;
  }, 50);
  readLockHoldTimer = setTimeout(() => {
    readLockHoldActive = false;
    readLockHoldPointerId = null;
    clearInterval(readLockHoldInterval);
    readLockHoldInterval = null;
    button.removeAttribute('aria-busy');
    fill.style.width = '100%';
    $('readlockholdhint').textContent = 'Confirmed. Starting…';
    beginReadLockAction();
  }, READ_LOCK_HOLD_MS);
}

function endReadLockHold(event) {
  if (event?.pointerId !== undefined && readLockHoldPointerId !== null && event.pointerId !== readLockHoldPointerId) return;
  cancelReadLockHold();
}

async function beginReadLockAction() {
  if (!pendingReadLockProposal) return;
  setBusy(true);
  setLink('busy');
  if (pendingReadLockProposal.brute_force) {
    $('readlockdialog').close();
    openReadLockPowerCycle();
    return;
  }
  $('readlockdialog').close();
  log('read-lock unlock: comparing records 0x003 and 0x052 before erase');
  try {
    const r = await (await api('/api/readlock/unlock', {
      method: 'POST', body: JSON.stringify({ proposal: pendingReadLockProposal.proposal, confirm: 'UNLOCK READ ACCESS' })
    })).json();
    if (r.error) throw new Error(r.error);
    log(r.message || 'read-lock records patched and verified');
    toast(r.message || 'Read access restored; power-cycle the ECM', 'success');
    lastReadLock = { status: 'unknown', label: 'Power-cycle required', detail: 'The selected records were patched. Switch ECM power off and back on, then read IDs again.' };
    renderReadLock(lastReadLock);
    pendingReadLockProposal = null;
    setLink('ok');
  } catch (e) {
    log('read-lock unlock failed: ' + e.message);
    toast('Read-lock unlock failed: ' + e.message, 'error');
    setLink('err');
  } finally {
    setBusy(false);
  }
}

function openReadLockPowerCycle() {
  wpowerReadLock = true;
  openPowerCycle();
}

async function startReadLockSearchRequest() {
  if (!pendingReadLockProposal?.brute_force) return;
  setBusy(true);
  setLink('busy');
  readLockSearchStartedAt = performance.now();
  $('readlockholdfill').style.width = '0%';
  $('readlocksummary').textContent = 'Read-only checksum search is running. No erase or write will occur. Keep the ECM and adapter powered.';
  $('readlockprogress').hidden = false;
  try {
    const r = await (await api('/api/readlock/unlock', {
      method: 'POST', body: JSON.stringify({ proposal: pendingReadLockProposal.proposal, confirm: 'UNLOCK READ ACCESS' })
    })).json();
    if (r.error) throw new Error(r.error);
    if (!r.job) throw new Error('checksum search did not return a job');
    attachReadLockSearch(r.job);
    if (!$('readlockdialog').open) $('readlockdialog').showModal();
  } catch (e) {
    setBusy(false);
    setLink('err');
    showReadLockProgressStatus('Could not confirm that the search started.', e.message);
    if (!$('readlockdialog').open) $('readlockdialog').showModal();
    toast('Read-only checksum search failed to start: ' + e.message, 'error');
    updateReadLockHoldState();
  }
}

function showReadLockProgressStatus(summary, detail) {
  $('readlocksummary').textContent = summary;
  $('readlockprogressdetail').textContent = detail;
  $('readlockprogresseta').textContent = '—';
}

function attachReadLockSearch(id) {
  if (readLockSearchES) readLockSearchES.close();
  readLockSearchJob = id;
  readLockSearchES = new EventSource(`/api/readlock/stream?job=${id}&token=${TOKEN}`);
  const stream = readLockSearchES;
  let progressTimer;
  function watchForProgress() {
    clearTimeout(progressTimer);
    progressTimer = setTimeout(() => {
      if (stream !== readLockSearchES) return;
      showReadLockProgressStatus('No progress update for 30 seconds.', 'Current job status is unknown. The counter shows the last update received.');
    }, 30000);
  }
  watchForProgress();
  stream.onmessage = (m) => {
    if (stream !== readLockSearchES || !m.data) return;
    const ev = JSON.parse(m.data);
    if (ev.type === 'progress') {
      watchForProgress();
      const done = Number(ev.done || 0);
      const total = Number(ev.total || 65536);
      if (!readLockSearchStartedAt) readLockSearchStartedAt = performance.now();
      const elapsed = Math.max(0, (performance.now() - readLockSearchStartedAt) / 1000);
      const rate = done > 0 && elapsed > 0 ? done / elapsed : 0;
      const eta = rate > 0 ? Math.max(0, (total - done) / rate) : 0;
      const pct = (done * 100 / total).toFixed(1);
      $('readlocksummary').textContent = `Read-only checksum search: ${done.toLocaleString()} / ${total.toLocaleString()} candidates (${pct}%). No erase or write is occurring. Keep the ECM and adapter powered.`;
      $('readlockprogress').hidden = false;
      $('readlockprogressbar').max = total;
      $('readlockprogressbar').value = done;
      $('readlockprogresslabel').textContent = `${done.toLocaleString()} / ${total.toLocaleString()} (${pct}%)`;
      $('readlockprogressruntime').textContent = fmtTime(elapsed);
      $('readlockprogresseta').textContent = eta > 0 ? fmtTime(eta) : 'calculating…';
      $('readlockprogressdetail').textContent = rate > 0
        ? `${rate.toFixed(1)} candidates/s · read-only 0x17 comparisons; no erase or write is occurring. Keep the ECM and adapter powered.`
        : 'Read-only 0x17 comparisons; no erase or write is occurring. Keep the ECM and adapter powered.';
      return;
    }
    if (ev.type === 'log') {
      log(ev.msg || 'read-only checksum search');
      return;
    }
    if (ev.type === 'error' || ev.type === 'cancelled') {
      clearTimeout(progressTimer);
      stream.close();
      readLockSearchES = null;
      readLockSearchJob = '';
      readLockSearchStartedAt = 0;
      pendingReadLockProposal = null;
      setBusy(false);
      setLink('err');
      if (ev.type === 'cancelled') {
        if ($('readlockdialog').open) $('readlockdialog').close();
        toast('Read-only checksum search cancelled. Nothing was erased or written.', 'info');
      } else {
        const reason = ev.msg || 'No error details were reported.';
        showReadLockProgressStatus('Read-only checksum search stopped.', reason);
        $('readlockhold').hidden = true;
        $('readlockholdhint').hidden = true;
        $('readlockcancel').textContent = 'Close';
        $('readlockcancel').disabled = false;
        log('Read-only checksum search stopped: ' + reason);
        if (!$('readlockdialog').open) toast(reason, 'error');
      }
      updateReadLockHoldState();
      return;
    }
    if (ev.type === 'done') {
      clearTimeout(progressTimer);
      stream.close();
      readLockSearchES = null;
      readLockSearchJob = '';
      pendingReadLockProposal = { ...(pendingReadLockProposal || {}), ...ev };
      renderReadLockProposal(pendingReadLockProposal);
      if (!$('readlockdialog').open) $('readlockdialog').showModal();
      setBusy(false);
      setLink('ok');
      readLockSearchStartedAt = 0;
      log(ev.message || 'Read-only checksum search complete; review required before writing');
    }
  };
  stream.onerror = () => {
    if (stream !== readLockSearchES) return;
    clearTimeout(progressTimer);
    showReadLockProgressStatus('Lost connection to progress updates.', 'Current job status is unknown. The counter shows the last update received.');
  };
}

async function cancelReadLockSearch() {
  if (!readLockSearchJob) {
    pendingReadLockProposal = null;
    $('readlockdialog').close();
    return;
  }
  $('readlockcancel').disabled = true;
  $('readlocksummary').textContent = 'Stopping the read-only checksum search… no erase or write will occur.';
  try {
    const response = await api(`/api/readlock/cancel?job=${encodeURIComponent(readLockSearchJob)}`, { method: 'POST' });
    const r = await response.json();
    if (!response.ok || r.error) throw new Error(r.error || r.message || `HTTP ${response.status}`);
    log('read-lock checksum search cancellation requested');
  } catch (e) {
    $('readlockcancel').disabled = false;
    toast('Could not cancel the checksum search: ' + e.message, 'error');
  }
}

async function refreshReadLockStatus() {
  try {
    const r = await (await fetch(`/api/readlock/status?token=${TOKEN}`)).json();
    if (r.active && !readLockSearchES) {
      setBusy(true);
      setLink('busy');
      attachReadLockSearch(r.active.job);
    }
  } catch (e) {
    log('could not read read-lock search status: ' + e);
  }
}

function setStep(index) {
  document.querySelectorAll('#wsteps .step').forEach((li, i) => {
    li.className = i < index ? 'step step-success' : i === index ? (wcomparing ? 'step step-info' : 'step step-primary') : 'step';
    if (i === index) li.setAttribute('aria-current', 'step');
    else li.removeAttribute('aria-current');
  });
}

// Each job is either a standalone comparison or programming.
function setWriteFlow(comparing) {
  wcomparing = comparing;
  wblockProgress = null;
  wstepOf = comparing ? (wwican ? WICAN_DRY_STEP_OF : HOST_DRY_STEP_OF) : wwican ? WICAN_STEP_OF : wflow.cuw ? CUW_STEP_OF : STEP_OF;
  const names = comparing ? (wwican ? WICAN_DRY_STEPS : HOST_DRY_STEPS) : wwican ? (wflow.bin ? WICAN_BIN_STEPS : WICAN_STEPS) : wflow.cuw ? CUW_STEPS : STEPS;
  document.querySelectorAll('#wsteps .step').forEach((li, i) => { li.textContent = names[i]; });
  $('wmode').hidden = false;
  $('wmode').textContent = comparing ? 'Dry run — nothing is being erased or written' : 'Write workflow';
  $('wstage2').textContent = comparing ? '2 · Compare · the WiCAN, on its own' : '2 · Flash · the WiCAN, on its own';
  $('statlabel').textContent = comparing ? 'Compared' : 'Written';
  $('spin').className = `inline-block size-3.5 shrink-0 animate-spin rounded-full border-2 ${comparing ? 'border-info' : 'border-error'} border-t-transparent`;
  setBar(undefined, comparing ? 'info' : WBAR.run);
  $('wdanger').textContent = comparing
    ? 'Dry run only: nothing is erased or written. Keep the ECM and adapter powered until comparison finishes.'
    : wwican
      ? 'The WiCAN is programming the ECM. Keep the ECM and WiCAN powered until it finishes.'
      : 'Programming in progress. Do not disconnect power or the adapter, and keep this computer awake.';
}

function attachWrite(id, recover, adapter, cuw = false, opts = {}) {
  attached.add(id);
  wjob = id;
  wrecover = recover;
  wwican = !!opts.wican;
  wdryrun = !!opts.dry;
  wdangerOn = false;
  $('wstop').hidden = !wwican;
  wflow = { cuw, bin: !!opts.bin };
  wflashStarted = false;
  $('wstages').hidden = !opts.wican;
  wadapter = adapter ? adapterLabel(adapter) : undefined;
  setBusy(true);
  setLink('busy', wadapter);
  resetProgress(true);
  setWriteFlow(wdryrun);
  setPhase(recover ? 'Starting recovery…' : wcomparing ? 'Starting the dry run…' : 'Starting write…', true);
  setStep(0);
  if (wes) wes.close();
  wes = new EventSource(`/api/write/stream?job=${id}&token=${TOKEN}`);
  wes.onmessage = (m) => {
    if (m.data) onWriteEvent(JSON.parse(m.data), recover);
  };
  wes.onerror = () => { /* server closed the stream */ };
}

let wpromptEv = null; // the run's open question
let wdangerOn = false; // a WiCAN run reached programming
// After the arm, the WiCAN programs, verifies or waits for its loader to retry.
const WICAN_PROGRAMMING = new Set(['arming', 'login', 'flash_started', 'verifying', 'waiting', 'finalizing']);

function onWriteEvent(ev, recover) {
  if (ev.type !== 'confirm') closeConfirm(); // anything after a confirm event supersedes it
  if (ev.type !== 'prompt' && ev.type !== 'log' && wpromptEv) {
    // the run went on: its question was answered (or timed out)
    wpromptEv = null;
    if ($('wask').open && $('wask').dataset.prompt) $('wask').close();
  }
  if (ev.type === 'phase') {
    const phaseChanged = ev.phase !== wlastPhase;
    wlastPhase = ev.phase;
    if (['header_started', 'flash_started'].includes(ev.phase)) {
      wflashStarted = true;
      setWriteFlow(false);
    } else if (ev.phase === 'preverifying' || (!wflashStarted && ev.phase === 'verifying')) {
      // A detailed dry run reports the same phase for every 4 KiB block. Only
      // enter dry-run mode once; setWriteFlow clears the block counter.
      if (!wcomparing) setWriteFlow(true);
    }
    if (ev.phase in wstepOf) setStep(wstepOf[ev.phase]);
    if (phaseChanged && ['verifying', 'preverifying', 'header_started', 'flash_started'].includes(ev.phase)) { // a new transfer starts; repeated block events do not
      $('statlabel').textContent = ['verifying', 'preverifying'].includes(ev.phase) ? (wcomparing ? 'Compared' : 'Verified') : 'Written';
      setBar(0);
      $('pct').textContent = '0%';
      ['statdone', 'statrate', 'stateta'].forEach((id) => { $(id).textContent = '—'; });
    }
    $('phase').textContent = ev.msg || ev.phase;
    if (wwican && WICAN_PROGRAMMING.has(ev.phase)) wdangerOn = true; // until the run ends, between parts too
    $('wdanger').hidden = ev.phase === 'power_cycle' || (wwican ? !wdangerOn : !(PROGRAMMING.has(ev.phase) || (wcomparing && ['login', 'verifying'].includes(ev.phase))));
    log(ev.msg || ev.phase);
  } else if (ev.type === 'log') {
    log(ev.msg);
  } else if (ev.type === 'prompt') {
    // On a reattach the stream replays history; ask only if nothing superseded it.
    wpromptEv = ev;
    setTimeout(() => { if (wpromptEv === ev) answerPrompt(ev); }, 60);
  } else if (ev.type === 'confirm') {
    setWriteFlow(false);
    $('wdanger').hidden = true;
    $('wmode').textContent = 'Awaiting write approval — nothing erased';
    setStep(wstepOf.confirm);
    $('phase').textContent = 'Waiting for your confirmation';
    wconfirmEv = ev;
    // On a reattach the stream replays history; open only if nothing superseded it.
    setTimeout(() => { if (wconfirmEv === ev) openConfirm(ev, recover); }, 60);
  } else if (ev.type === 'block_progress') {
    setBlockProgress(ev);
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
  $('wctitle').textContent = recover ? `Recover the ${core}?` : ev.differential ? `Patch ${core}'s changed blocks?` : ev.cuw ? `Update the ${core}?` : `Erase and program the ${core}?`;
  $('wcbody').textContent = recover
    ? `This restarts the journaled write from erase on the same ${core}. Keep power and the adapter connected until it finishes.`
    : ev.wican
      ? `The WiCAN read the ${core}'s identity and its loader layout matches the ${ev.bin ? 'BIN' : 'CUW destination'}. ${ev.bin ? 'Writing' : 'Updating'} erases flash; if it fails, the WiCAN tries again without a power cycle, and an interrupted part is recovered from the banner.`
      : ev.differential
        ? `The saved dry run found changed native blocks in the ${core}. YotaFlash will recheck only those blocks, then erase and rewrite only blocks that still differ. This is experimental; keep power and the adapter connected.`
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
  $('wcadapter').textContent = ev.wican ? `${adapterLabel(ev.adapter || '')} (runs the write itself)` : ev.adapter || '';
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
  $('wclabel').textContent = wrecover ? 'Hold to recover' : wconfirmEv?.differential ? 'Hold to patch changed blocks' : wstepOf !== STEP_OF ? 'Hold to erase and update' : 'Hold to erase and program';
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
  if (ev.dry) { wdryrun = true; setWriteFlow(true); }
  if (!wdryrun && !ev.cancelled && (ev.type === 'done' || ev.recoverable || ev.outcome === 'lost')) {
    clearIdentity();
  }
  if (!ev.dry) wdiffReports = null; // a write attempt invalidates the old block proof
  renderBlockDiffs(ev.reports || []);
  if (ev.dry && ev.type === 'done' && ev.reports) wdiffReports = ev.reports;
  clearInterval(elapsedTimer);
  if (wes) { wes.close(); wes = null; }
  $('spin').hidden = true;
  $('wdanger').hidden = true;
  const res = $('wresult');
  if (ev.type === 'done') {
    setStep(6);
    $('wmode').textContent = ev.cancelled ? 'Write cancelled — power-cycle the ECM' : wdryrun ? 'Dry run complete — nothing erased or written' : 'Write complete';
    $('phase').textContent = (ev.cancelled || wdryrun) ? 'Power-cycle the ECM before Read IDs or another operation' : 'Complete';
    setBar(100, WBAR.done);
    $('stateta').textContent = '0s';
    res.className = ev.cancelled ? 'alert alert-soft alert-warning text-sm' : RESULT.ok;
    res.textContent = ev.msg;
    setLink('ok', wadapter);
    toast(ev.cancelled ? 'Write cancelled — power-cycle the ECM before Read IDs' : wrecover ? 'Recovery complete' : wdryrun ? 'Dry run complete — power-cycle the ECM' : 'Write complete', ev.cancelled ? 'info' : 'success');
  } else {
    $('phase').textContent = ev.recoverable ? 'Interrupted' : 'Stopped';
    setBar(undefined, WBAR.stop);
    $('stateta').textContent = '—';
    res.className = RESULT.err;
    if (ev.wican || wdryrun) {
      // the server says what the run left the operator to do
      res.textContent = ev.msg;
      $('phase').textContent = ev.outcome === 'nothing' ? 'Stopped' : ev.outcome === 'lost' ? 'Lost track' : 'Needs attention';
    } else {
      res.textContent = ev.recoverable
        ? `Interrupted after erase may have begun: ${ev.msg}. The ECM needs recovery. Keep it and the adapter connected, then use Recover.`
        : `Stopped before erase: ${ev.msg}. The ECM was not erased. Power-cycle it before trying again.`;
    }
    setLink('err', wadapter);
    if (wdryrun) toast('Dry run stopped; no flash changes', 'error');
    else if (ev.wican) toast(ev.outcome === 'nothing' ? 'Stopped: nothing was erased' : ev.outcome === 'recover' ? 'Interrupted: recover from the banner' : 'The WiCAN run needs attention', 'error');
    else if (wrecover) toast(ev.recoverable ? 'Recovery did not finish: still pending' : 'Recovery stopped', 'error');
    else toast(ev.recoverable ? 'Write interrupted: recovery required' : 'Write stopped before erase', 'error');
  }
  res.hidden = false;
  log(`${wrecover ? 'recovery' : wdryrun ? 'dry run' : 'write'} ${ev.type === 'done' ? 'done' : 'failed'}: ${ev.msg || ''}`);
  wjob = null;
  wwican = false;
  $('wstop').hidden = true;
  if (wicanOn()) checkWiCAN(); // the run changed the WiCAN's lock
  setBusy(false);
  if (typeof updateDifferentialButton === 'function') updateDifferentialButton();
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
    wicanRec = s.wican || null;
    renderWiCANBanner();
    if (s.active && !wjob && !attached.has(s.active.job)) { // reattach after a page reload
      showConnector(s.active.wican ? { device: s.active.transport } : { transport: s.active.transport });
      attachWrite(s.active.job, s.active.recover, s.active.transport, s.active.cuw, { wican: s.active.wican, dry: s.active.dry, bin: s.active.bin });
    }
  } catch (e) {
    log('could not read write status: ' + e);
  }
  updateWriteButton();
}

async function startWrite() {
  if (!wimage) return;
  if (wicanOn()) return startWiCANWrite();
  const transport = transportValue();
  const dry = wpowerDry;
  const differential = wpowerDifferential;
  const action = dry ? 'Dry run' : differential ? 'Differential write' : 'Write';
  log(`${action} requested on ${transport}`);
  try {
    const part = wcuw ? $('wpart').value : '';
    const query = new URLSearchParams({ transport, dry: dry ? '1' : '0', diff: differential ? '1' : '0' });
    if (part) query.set('module', part);
    const r = await (await api(`/api/write?${query}`,
      { method: 'POST', body: wimage, headers: { 'Content-Type': 'application/octet-stream' } })).json();
    if (r.error) {
      log(`${action} refused: ` + r.error);
      toast(`${action} refused: ` + r.error, 'error');
      refreshWriteStatus();
      return;
    }
    attachWrite(r.job, false, transport, wcuw, { dry: !!r.dry, differential: !!r.differential });
  } catch (e) {
    toast(`${action} failed to start: ` + e, 'error');
  }
}

async function startWiCANWrite() {
  const device = deviceValue();
  const dry = wpowerDry;
  const action = dry ? 'Dry run' : 'Write';
  const part = wcuw ? $('wpart').value : '';
  const q = new URLSearchParams({ route: 'wican', device, dry: dry ? '1' : '0' });
  if (part) q.set('module', part);
  log(`${action} requested on the WiCAN at ${device}`);
  try {
    const r = await (await api(`/api/write?${q}`, { method: 'POST', body: wimage, headers: { 'Content-Type': 'application/octet-stream' } })).json();
    if (r.error) {
      log('refused: ' + r.error);
      toast('Refused: ' + r.error, 'error');
      refreshWriteStatus();
      return;
    }
    attachWrite(r.job, false, wicanCheck && wicanCheck.device ? wicanCheck.device : device, wcuw, { wican: true, dry: !!r.dry, bin: !wcuw });
  } catch (e) {
    toast(`${action} failed to start: ` + e, 'error');
  }
}

// Each operation starts with the setup checklist and a guided power cycle: the
// loader must be armed as the first programming action on a freshly cold-booted ECM.
let wpowerDry = false; // selected action; it never transitions from compare to write
let wpowerDifferential = false;
let wpowerReadLock = false;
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
  $('wpeyebrow').textContent = stage === 0
    ? (wpowerReadLock ? 'Before checksum search' : wpowerDry ? 'Before the dry run' : wpowerDifferential ? 'Before differential writing' : 'Before writing')
    : 'Power-cycle the ECM';
  if (stage === 0) {
    $('wptitle').textContent = 'Check the setup';
    $('wpbody').textContent = wpowerReadLock
      ? 'The read-only proposal is ready. Power-cycle the ECM before searching so the normal application is no longer broadcasting.'
      : 'Confirm each item before the power cycle.';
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
    $('wpbody').textContent = wpowerReadLock
      ? 'Switch the ignition back on (engine off), then start the read-only checksum search. No erase or write will occur.'
      : wpowerDry
      ? 'Switch the ignition back on (engine off), then start the dry run. It will compare the transfer and finish without writing.'
      : wpowerDifferential
        ? 'Switch the ignition back on (engine off), then continue. The saved changed blocks will be rechecked before the five-second write confirmation.'
        : 'Switch the ignition back on (engine off), then continue. Writing requires a separate five-second hold after the identity checks.';
    $('wpnext').textContent = wpowerReadLock
      ? 'Key is on — start checksum search'
      : wpowerDry ? 'Key is on — start dry run' : wpowerDifferential ? 'Key is on — recheck blocks' : 'Key is on — continue to write';
  }
}

// Power-cycle before identification: a previous dry run may leave the cores
// in their loaders. Each backend performs its identity checks after this guide.
async function prepareWrite(dry = false, differential = false) {
  if (busy || !wimage || !wready || wpending || wicanRec) return;
  wpowerDry = dry;
  wpowerDifferential = differential;
  if (wicanOn()) {
    const c = await checkWiCAN();
    if (!wicanReady(dry)) {
      toast('The WiCAN is not ready: ' + ((c && c[dry ? 'dry_problem' : 'problem']) || 'check its address'), 'error');
      return;
    }
  }
  openPowerCycle();
}

function openPowerCycle() {
  clearInterval(wpowerTimer);
  document.querySelectorAll('[data-wcheck]').forEach((c) => { c.checked = false; }); // confirmed fresh for every attempt
  powerStage(0);
  $('wpower').showModal();
}

function cancelPowerCycle() {
  const readLock = wpowerReadLock;
  clearInterval(wpowerTimer);
  if ($('wpower').open) $('wpower').close();
  wpowerReadLock = false;
  if (readLock) {
    setBusy(false);
    setLink('ok');
    $('readlockholdfill').style.width = '0%';
    if (pendingReadLockProposal && !readLockSearchES) $('readlockdialog').showModal();
    log('read-only checksum search cancelled during the power cycle');
  } else {
    log(`${wpowerDry ? 'dry run' : wpowerDifferential ? 'differential write' : 'write'} cancelled during the power cycle`);
  }
}

function powerNext() {
  if (wpowerStage === 0 || wpowerStage === 1) {
    powerStage(wpowerStage + 1);
  } else if (wpowerStage === 3) {
    if (wpowerReadLock) {
      $('wpower').close();
      wpowerReadLock = false;
      startReadLockSearchRequest();
      return;
    }
    $('wpower').close();
    startWrite();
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
$('readlockhold').addEventListener('pointerdown', (e) => { e.preventDefault(); startReadLockHold(e); });
['pointerup', 'pointercancel', 'lostpointercapture'].forEach((type) => $('readlockhold').addEventListener(type, endReadLockHold));
// Pointer capture keeps Chrome's mouse or touch sequence attached to the
// button even if the pointer drifts outside it. Keep the fallback for older
// browsers that do not implement setPointerCapture.
$('readlockhold').addEventListener('pointerleave', (e) => {
  if (!$('readlockhold').hasPointerCapture?.(e.pointerId)) endReadLockHold(e);
});
$('readlockhold').addEventListener('keydown', (e) => {
  if ((e.key === ' ' || e.key === 'Enter') && !e.repeat) { e.preventDefault(); startReadLockHold(); }
});
$('readlockhold').addEventListener('keyup', (e) => {
  if (e.key === ' ' || e.key === 'Enter') { e.preventDefault(); cancelReadLockHold(); }
});
$('readlockhold').addEventListener('contextmenu', (e) => e.preventDefault());
$('readlockcancel').addEventListener('click', () => { cancelReadLockHold(); cancelReadLockSearch(); });
$('readlockform').addEventListener('submit', (e) => e.preventDefault());
vinEditButton.addEventListener('click', editVIN);
$('vinnew').addEventListener('input', (e) => { e.target.value = e.target.value.toUpperCase(); });
$('vincancel').addEventListener('click', () => $('vindialog').close());
$('vinform').addEventListener('submit', submitVIN);
function onDeviceChange() {
  if (wicanSelected() && !deviceValue()) {
    setDeviceFields(storedDevice() || deviceFromTransport());
  }
  storePick();
  clearIdentity();
  setLink('idle');
  updateRoute();
  // a network address, or the WiCAN's, may still need typing
  if (!$('devnet').checked && !(wicanSelected() && !wicanReady())) $('device').open = false;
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
// every item, the route's hidden ones too: the route can change before the dialog opens
document.querySelectorAll('[data-wcheck]').forEach((c) => c.addEventListener('change', () => { if (wpowerStage === 0) powerStage(0); }));
$('wstart').addEventListener('click', () => prepareWrite(false));
$('wdry').addEventListener('click', () => prepareWrite(true));
$('wdiffwrite').addEventListener('click', () => prepareWrite(false, true));
$('wpnext').addEventListener('click', powerNext);
$('wpcancel').addEventListener('click', cancelPowerCycle);
$('wpower').addEventListener('cancel', (e) => { e.preventDefault(); cancelPowerCycle(); });
$('recover').addEventListener('click', startRecovery);
$('wdevice').addEventListener('focus', () => {
  if (!wicanSelected()) {
    $('devwican').checked = true;
    onDeviceChange();
  }
});
$('wpart').addEventListener('change', () => { showWiCANCheck(); updateWriteButton(); });
$('wcheckdev').addEventListener('click', checkWiCAN);
$('wdevice').addEventListener('input', () => { wicanCheck = null; clearIdentity(); showWiCANCheck(); setLink('idle'); updateRoute(); });
$('wdevice').addEventListener('keydown', (e) => { if (e.key === 'Enter') checkWiCAN(); });
$('wstop').addEventListener('click', stopOnWiCAN);
$('wicanfollow').addEventListener('click', () => wicanAction('/api/wican/follow', (r) => attachWrite(r.job, false, wicanRec ? wicanRec.device : '', true, { wican: true })));
$('wicanrecover').addEventListener('click', openWiCANRecover);
$('wicanrelease').addEventListener('click', async () => {
  const ok = await askDialog('Release the WiCAN\'s flash lock?',
    'Release only once the ECM holds a complete image, or when you are done with it: the lock is what keeps the WiCAN from other writes while a part is half-written.',
    [{ label: 'Cancel', value: false }, { label: 'Release', value: true, cls: 'btn-warning' }]);
  if (ok) wicanAction('/api/wican/release', () => toast('The WiCAN\'s lock is released', 'success'));
});
$('wicanforget').addEventListener('click', async () => {
  let path = '/api/wican/forget';
  if (wicanRec && ['recover', 'lost', 'running'].includes(wicanRec.outcome)) {
    const ok = await askDialog('Forget a write that may be half-written?',
      'The WiCAN\'s lock is idle, but this record says a part may be half-written. Forget it only once the ECM holds a complete image (for example, after a recovery with the CLI).',
      [{ label: 'Keep it', value: false }, { label: 'Forget', value: true, cls: 'btn-warning' }]);
    if (!ok) return;
    path += '?force=1';
  }
  wicanAction(path, () => log('WiCAN record forgotten: its lock is idle'));
});
document.querySelectorAll('input[name=wrecpow]').forEach((r) => r.addEventListener('change', () => {
  $('wrecpass').hidden = r.value !== 'power-cycled' || !r.checked;
  $('wrecgo').disabled = false;
}));
$('wreccancel').addEventListener('click', () => $('wrecdlg').close());
$('wrecgo').addEventListener('click', startWiCANRecover);
$('wchold').addEventListener('pointerdown', startHold);
['pointerup', 'pointerleave', 'pointercancel', 'blur'].forEach((t) => $('wchold').addEventListener(t, endHold));
$('wchold').addEventListener('keydown', startHold);
$('wchold').addEventListener('keyup', endHold);
$('wchold').addEventListener('contextmenu', (e) => e.preventDefault()); // no long-press menu on phones
document.addEventListener('visibilitychange', endHold);
$('wcabort').addEventListener('click', () => answerConfirm(false));
$('wconfirm').addEventListener('cancel', (e) => { e.preventDefault(); answerConfirm(false); });
init();
