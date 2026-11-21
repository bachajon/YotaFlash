// CAN Console page: read-only requests to a module, and the bus monitor.
// Shares app.js's globals ($, api, TOKEN, transportValue, clog, log, toast, busy).

const TARGETS = {
  engine: { hint: 'Engine ECM · request 0x700 → reply 0x708', placeholder: '22 F1 90' },
  transmission: { hint: 'Transmission core · request 0x701 → reply 0x709', placeholder: '22 F1 81' },
  obd: { hint: 'OBD functional · request 0x7DF → engine reply 0x7E8 · read-only modes 01, 02, 03, 06, 07, 09, 0A', placeholder: '01 0C' },
};

const PRESETS = {
  engine: [
    ['22 F1 81', 'Calibration ID'], ['22 F1 90', 'VIN'], ['22 01 05', 'Hardware'],
    ['10 03', 'Extended session'], ['10 01', 'Default session'], ['3E 00', 'Tester present'],
    ['19 02 2D', 'Trouble codes'], ['23 15 01 00 00 10 00 24', 'ROM metadata at 0x1000'],
  ],
  transmission: [
    ['22 F1 81', 'Calibration ID'], ['10 03', 'Extended session'], ['10 01', 'Default session'],
    ['3E 00', 'Tester present'], ['19 02 2D', 'Trouble codes'],
  ],
  obd: [
    ['01 00', 'Supported PIDs'], ['01 01', 'MIL and code count'], ['01 05', 'Coolant temperature'],
    ['01 0C', 'Engine speed'], ['01 0D', 'Vehicle speed'], ['01 42', 'Module voltage'],
    ['03', 'Stored codes'], ['07', 'Pending codes'], ['0A', 'Permanent codes'],
    ['09 02', 'VIN'], ['09 04', 'Calibration ID'], ['09 06', 'CVN'],
  ],
};

const history = [];
let historyAt = 0;

const target = () => document.querySelector('input[name=target]:checked').value;
const targetPlaceholder = () => TARGETS[target()].placeholder;

function onTargetChange() {
  $('targethint').textContent = `${TARGETS[target()].hint} · hex bytes, spaces optional · ↑ recalls history`;
  $('preset').replaceChildren(new Option('Common requests…', ''),
    ...PRESETS[target()].map(([hex, name]) => new Option(`${name} (${hex})`, hex)));
  updateConsoleLock();
}

const bytesOf = (hex) => (hex.match(/../g) || []).map((b) => parseInt(b, 16));
const ascii = (bytes) => String.fromCharCode(...bytes.filter((b) => b >= 32 && b < 127)).trim();
const obdCodes = (bytes) => {
  const pairs = bytes.length % 2 ? bytes.slice(1) : bytes; // CAN replies lead with a count
  const codes = [];
  for (let i = 0; i + 1 < pairs.length; i += 2) {
    if (pairs[i] || pairs[i + 1]) codes.push('PCBU'[pairs[i] >> 6] + ((pairs[i] >> 4) & 3) + (((pairs[i] & 15) << 8) | pairs[i + 1]).toString(16).toUpperCase().padStart(3, '0'));
  }
  return codes.length ? codes.join(' ') : 'none';
};

const NRC = {
  0x10: 'general reject', 0x11: 'service not supported', 0x12: 'sub-function not supported',
  0x13: 'incorrect message length', 0x22: 'conditions not correct', 0x31: 'request out of range',
  0x33: 'security access denied', 0x7e: 'sub-function not supported in this session', 0x7f: 'service not supported in this session',
};

// decodeReply turns well-known replies into readable values.
function decodeReply(req, reply) {
  const r = bytesOf(reply);
  if (r[0] === 0x7f) return `negative reply: ${NRC[r[2]] || 'NRC ' + reply.slice(4, 6).toUpperCase()}`;
  switch (req) {
    case '22F190': case '22F181': return ascii(r.slice(3));
    case '0902': case '0904': return ascii(r.slice(3));
    case '0906': return reply.slice(6).toUpperCase();
    case '0105': return `${r[2] - 40} °C`;
    case '010C': return `${((r[2] << 8) | r[3]) / 4} rpm`;
    case '010D': return `${r[2]} km/h`;
    case '0142': return `${(((r[2] << 8) | r[3]) / 1000).toFixed(3)} V`;
    case '0101': return `MIL ${r[2] & 0x80 ? 'on' : 'off'} · ${r[2] & 0x7f} codes`;
    case '03': case '07': case '0A': return obdCodes(r.slice(1));
    case '19022D': return `${Math.max(0, (r.length - 3) / 4)} codes, see the Trouble codes page`;
    default: return '';
  }
}

async function sendCmd() {
  const hex = $('cmd').value.trim();
  if (!hex) return;
  history.push(hex);
  historyAt = history.length;
  const compact = hex.replace(/\s+/g, '').toUpperCase();
  $('send').disabled = true;
  $('cmd').disabled = true;
  $('cmd').value = '';
  $('cmdresult').textContent = '';
  try {
    // The request and reply appear through the traffic feed; failures and decoded values are added here.
    const r = await (await api('/api/send', { method: 'POST', body: JSON.stringify({ transport: transportValue(), hex, target: target() }) })).json();
    await pollTraffic();
    if (r.error) clog('  ✗ ' + r.error, 'err');
    else if (r.frames?.length) $('cmdresult').textContent = decodeReply(compact, r.frames[0].hex);
  } catch (e) {
    clog('  ✗ ' + e, 'err');
  }
  updateConsoleLock(); // a read or write may have started meanwhile
  if (!$('cmd').disabled) $('cmd').focus();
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

// ---- bus monitor ---------------------------------------------------------------
let monRunning = false;
let monTimer = null;
let monLast = { total: 0, at: 0 };
const monRows = new Map(); // CAN ID → table row

function renderMonitor(m) {
  monRunning = m.running;
  $('monstart').textContent = m.running ? 'Stop' : 'Start';
  $('monstart').className = m.running ? 'btn btn-error btn-sm' : 'btn btn-primary btn-sm';
  const now = performance.now();
  const rate = monLast.at && now > monLast.at ? Math.max(0, (m.total - monLast.total) / ((now - monLast.at) / 1000)) : 0;
  monLast = { total: m.total, at: now };
  const counts = `${m.total.toLocaleString()} frames · ${m.ids.length} IDs`;
  $('monstatus').textContent = m.running
    ? `Listening on ${adapterLabel(m.transport)} · ${counts} · ${Math.round(rate)} frames/s`
    : m.total ? `Stopped${m.error ? ' (' + m.error + ')' : ''} · ${counts}` : (m.error ? `Stopped (${m.error})` : 'Stopped.');
  for (const id of m.ids) {
    let row = monRows.get(id.id);
    if (!row) {
      row = document.createElement('tr');
      row.innerHTML = '<td class="text-primary"></td><td class="text-right tabular-nums"></td><td class="text-right tabular-nums text-base-content/60"></td><td class="whitespace-nowrap"></td>';
      row.cells[0].textContent = id.id;
      monRows.set(id.id, row);
      // keep rows in CAN ID order
      const after = [...monRows.keys()].sort().indexOf(id.id);
      $('monrows').insertBefore(row, $('monrows').children[after] || null);
    }
    row.cells[1].textContent = id.count.toLocaleString();
    row.cells[2].textContent = id.period ? `${id.period.toFixed(1)} ms` : '—';
    const data = spaceHex(id.data);
    if (row.cells[3].textContent !== data) {
      row.cells[3].textContent = data;
      row.cells[3].classList.add('text-accent'); // changed since the last poll
    } else {
      row.cells[3].classList.remove('text-accent');
    }
  }
}

async function pollMonitor() {
  try {
    const m = await (await fetch(`/api/monitor?since=0&token=${TOKEN}`)).json();
    renderMonitor(m);
    if (!m.running) {
      clearInterval(monTimer);
      monTimer = null;
    }
  } catch { /* the activity log reports an unreachable server */ }
}

async function toggleMonitor() {
  $('monstart').disabled = true;
  try {
    if (monRunning) {
      await api('/api/monitor/stop', { method: 'POST' });
      log('bus monitor stopped');
    } else {
      const r = await (await api('/api/monitor/start', { method: 'POST', body: JSON.stringify({ transport: transportValue() }) })).json();
      if (r.error) {
        toast('Bus monitor: ' + r.error, 'error');
        return;
      }
      monRows.clear();
      $('monrows').replaceChildren();
      monLast = { total: 0, at: 0 };
      log('bus monitor started on ' + transportValue());
      clearInterval(monTimer);
      monTimer = setInterval(pollMonitor, 400);
    }
    await pollMonitor();
  } finally {
    $('monstart').disabled = busy;
  }
}

document.querySelectorAll('input[name=target]').forEach((r) => r.addEventListener('change', onTargetChange));
$('preset').addEventListener('change', () => {
  if ($('preset').value) $('cmd').value = $('preset').value;
  $('preset').value = '';
  $('cmd').focus();
});
$('send').addEventListener('click', sendCmd);
$('cmd').addEventListener('keydown', onCmdKey);
$('monstart').addEventListener('click', toggleMonitor);
$('mondownload').href = `/api/monitor/log?token=${TOKEN}`;
$('mondownload').setAttribute('download', '');
onTargetChange();
// A monitor started in another tab or before a reload keeps running; show and keep polling it.
pollMonitor().then(() => { if (monRunning && !monTimer) monTimer = setInterval(pollMonitor, 400); });
