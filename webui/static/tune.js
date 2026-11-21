// Tune page: edit a BIN's calibration maps in the browser. The Go backend
// lists the maps (/api/tune/open) and corrects the ROM checksums of the edited
// image (/api/tune/finalize); everything between happens here, on a copy of
// the file. Shares app.js's globals ($, api, toast, log, fmtBytes,
// setWriteImage) and tuneplot.js's tunePlot.

const tune = {
  name: '',
  buf: null,  // the image being edited
  dv: null,   // DataView of buf
  odv: null,  // DataView of the image as opened
  info: null, // the server's summary
  map: null,
  plane: 0,
  sel: null,  // selected rectangle {r0, c0, r1, c1}, anchor first
  cells: [],  // the table's <td> elements, [row][col]
  undo: [],
  redo: [],
  changed: new Map(), // map id -> edited cell count
  dirty: false,       // edited since the last save, send or open
  plotMode: '3d',
};

const tuneCell = (m, plane, r, c) => m.data.offset + plane * m.data.planeStride + r * m.data.rowStride + 2 * c;
const tuneRaw = (dv, off) => dv.getInt16(off, true);
const tuneAxis = (a, i) => tuneRaw(tune.dv, a.offset + i * a.stride) * a.scale;
// Scaled values show one decimal at most; raw ones are whole numbers.
const tuneFmt = (v, scale) => (scale === 1 ? String(Math.round(v)) : String(Math.round(v * 10) / 10));
const tuneUnit = (part) => (part.unit ? ` ${part.unit}` : '');
const tuneLabel = (part, fallback) => (part.name || fallback) + (part.unit ? ` (${part.unit})` : '');
const tuneHex = (n) => '0x' + n.toString(16).toUpperCase().padStart(6, '0');
const tuneDims = (m) => [m.x.count, m.y.count, m.z ? m.z.count : null].filter(Boolean).join(' × ');

// ---- opening an image ----------------------------------------------------------

async function tuneOpen(name, data) {
  let info;
  try {
    info = await (await api('/api/tune/open', { method: 'POST', body: data, headers: { 'Content-Type': 'application/octet-stream' } })).json();
  } catch (e) {
    toast('Could not open the image: ' + e, 'error');
    return false;
  }
  if (info.error) {
    toast('Could not open the image: ' + info.error, 'error');
    return false;
  }
  tune.name = name;
  tune.buf = new Uint8Array(data.slice(0));
  tune.dv = new DataView(tune.buf.buffer);
  tune.odv = new DataView(data.slice(0));
  tune.info = info;
  tune.undo = [];
  tune.redo = [];
  tune.changed = new Map();
  tune.dirty = false;
  tune.map = null;
  $('tuneempty').hidden = true;
  $('tunework').hidden = false;
  $('tunename').textContent = name;
  const checks = { ok: 'checksums valid', stale: 'checksums need correcting (Save does it)', unknown: 'no checksum profile: cannot be saved for writing' }[info.checksums];
  $('tuneinfo').textContent = [info.calibration, fmtBytes(info.bytes), `${info.maps.length} maps`, checks].filter(Boolean).join(' · ');
  $('tunesearch').value = '';
  $('tunepick').replaceChildren(...info.maps.map((m) => new Option(m.name, m.id)));
  log(`tune: opened ${name}, ${info.maps.length} maps`);
  const first = info.maps.find((m) => m.confidence) || info.maps[0];
  if (first) {
    tuneSelect(first.id);
  } else {
    $('tunetitle').textContent = 'No maps found';
    $('tunebadge').hidden = true;
    $('tunemeta').textContent = '';
    $('tunenote').textContent = 'This image has none of the self-describing map headers YotaFlash looks for (2 MiB Tacoma engine calibrations have about 300).';
    $('tunetable').replaceChildren();
  }
  tuneRenderList();
  tuneUpdateBar();
  return true;
}

// ---- the map list ----------------------------------------------------------------

function tuneRenderList() {
  const q = $('tunesearch').value.trim().toLowerCase();
  const show = (m) => !q || m.name.toLowerCase().includes(q) || tuneHex(m.address).toLowerCase().includes(q);
  const group = (title, maps) => {
    const out = [];
    if (!maps.length) return out;
    const head = document.createElement('div');
    head.className = 'px-2 pb-1 pt-3 text-[0.7rem] font-semibold uppercase tracking-wider text-base-content/45';
    head.textContent = `${title} · ${maps.length}`;
    out.push(head);
    for (const m of maps) {
      const b = document.createElement('button');
      b.type = 'button';
      const active = tune.map && tune.map.id === m.id;
      b.className = `flex w-full items-center gap-2 rounded-field px-2 py-1.5 text-left text-sm hover:bg-base-content/10 ${active ? 'bg-primary/20 text-base-content' : 'text-base-content/75'}`;
      const label = document.createElement('span');
      label.className = 'min-w-0 flex-1';
      const title2 = document.createElement('span');
      title2.className = m.confidence ? 'block truncate font-medium' : 'block truncate font-mono text-xs';
      title2.textContent = m.name;
      label.append(title2);
      if (m.confidence) {
        const sub = document.createElement('span');
        sub.className = 'block truncate font-mono text-[0.7rem] text-base-content/45';
        sub.textContent = `${tuneHex(m.address)} · ${tuneDims(m)}`;
        label.append(sub);
      }
      b.append(label);
      const n = tune.changed.get(m.id);
      if (n) {
        const dot = document.createElement('span');
        dot.className = 'badge badge-warning badge-xs shrink-0 font-mono';
        dot.textContent = n;
        dot.title = `${n} cell${n === 1 ? '' : 's'} changed`;
        b.append(dot);
      }
      b.addEventListener('click', () => tuneSelect(m.id));
      if (active) b.setAttribute('aria-current', 'true');
      out.push(b);
    }
    return out;
  };
  const maps = tune.info ? tune.info.maps.filter(show) : [];
  const nodes = [...group('Named', maps.filter((m) => m.confidence)), ...group('Found in the image', maps.filter((m) => !m.confidence))];
  if (!nodes.length) {
    const none = document.createElement('p');
    none.className = 'px-2 py-3 text-xs text-base-content/50';
    none.textContent = 'No map matches.';
    nodes.push(none);
  }
  $('tunelist').replaceChildren(...nodes);
  if (tune.map) $('tunepick').value = tune.map.id;
}

// ---- one map ------------------------------------------------------------------------

function tuneSelect(id, plane = 0) {
  const m = tune.info.maps.find((x) => x.id === id);
  if (!m) return;
  tune.map = m;
  tune.plane = plane;
  tune.sel = null;
  $('tunetitle').textContent = m.name;
  $('tunebadge').hidden = false;
  $('tunebadge').textContent = m.confidence ? 'Candidate' : 'Found by structure';
  $('tunebadge').className = m.confidence ? 'badge badge-soft badge-warning text-xs' : 'badge badge-soft text-xs';
  $('tunemeta').textContent = `${tuneHex(m.address)} · ${tuneDims(m)}`;
  $('tunenote').textContent = m.note
    || 'Found from its header in the image. What it controls and its units are not known yet, so the axes and values are the raw 16-bit numbers.';

  // Planes of a 3D map.
  $('tuneplanes').hidden = !m.z;
  if (m.z) {
    $('tuneplanes').replaceChildren(...Array.from({ length: m.z.count }, (_, k) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = `btn btn-xs join-item ${k === plane ? 'btn-primary' : 'btn-soft'}`;
      b.textContent = `Plane ${tuneFmt(tuneAxis(m.z, k), m.z.scale)}${tuneUnit(m.z)}`;
      b.addEventListener('click', () => tuneSelect(m.id, k));
      return b;
    }));
  }

  // A step that suits the values: 25 rpm, or about 1% of a raw map's range.
  const [lo, hi] = tuneRange();
  const span = (hi - lo) / 100 || 1;
  const mag = 10 ** Math.floor(Math.log10(span));
  $('tunestep').value = m.data.unit === 'rpm' ? 25 : Math.max(m.data.scale === 1 ? 1 : 0.1, (span / mag >= 5 ? 5 : span / mag >= 2 ? 2 : 1) * mag);

  // Curves suit a map of a few rows; a surface suits the rest.
  tune.plotMode = m.y.count <= 4 ? 'curves' : '3d';
  document.querySelector(`input[name=tuneplotmode][value="${tune.plotMode}"]`).checked = true;
  $('tuneview').hidden = tune.plotMode !== '3d';
  tunePlot.setHover(null);
  $('tunehover').textContent = '';

  tuneRenderTable();
  tuneRenderList();
  tuneUpdateBar();
}

function tuneRange() {
  const m = tune.map;
  let lo = Infinity;
  let hi = -Infinity;
  for (let r = 0; r < m.y.count; r++) {
    for (let c = 0; c < m.x.count; c++) {
      const v = tuneRaw(tune.dv, tuneCell(m, tune.plane, r, c));
      if (v < lo) lo = v;
      if (v > hi) hi = v;
    }
  }
  return [lo * m.data.scale, hi * m.data.scale];
}

const TUNE_TH = 'sticky bg-base-100 px-2 py-1 text-right font-mono text-xs font-normal tabular-nums text-base-content/60 whitespace-nowrap';

function tuneRenderTable() {
  const m = tune.map;
  const head = document.createElement('tr');
  const corner = document.createElement('th');
  corner.className = `${TUNE_TH} left-0 top-0 z-20`;
  head.append(corner);
  $('tuneaxes').textContent = `Columns → ${tuneLabel(m.x, 'X')} · Rows ↓ ${tuneLabel(m.y, 'Y')} · Cells: ${tuneLabel(m.data, 'raw value')}`;
  for (let c = 0; c < m.x.count; c++) {
    const th = document.createElement('th');
    th.className = `${TUNE_TH} top-0 z-10`;
    th.textContent = tuneFmt(tuneAxis(m.x, c), m.x.scale);
    head.append(th);
  }
  const thead = document.createElement('thead');
  thead.append(head);
  const tbody = document.createElement('tbody');
  tune.cells = [];
  for (let r = 0; r < m.y.count; r++) {
    const tr = document.createElement('tr');
    const th = document.createElement('th');
    th.className = `${TUNE_TH} left-0 z-10`;
    th.textContent = tuneFmt(tuneAxis(m.y, r), m.y.scale);
    tr.append(th);
    tune.cells.push([]);
    for (let c = 0; c < m.x.count; c++) {
      const td = document.createElement('td');
      td.dataset.r = r;
      td.dataset.c = c;
      tr.append(td);
      tune.cells[r].push(td);
    }
    tbody.append(tr);
  }
  $('tunetable').replaceChildren(thead, tbody);
  tunePaint();
}

const TUNE_TD = 'cursor-cell select-none border border-base-300 px-2 py-1 text-right font-mono text-xs tabular-nums whitespace-nowrap';

// tunePaint refreshes every cell's text, heat colour, edit mark and selection,
// then the selection readout and the plot.
function tunePaint() {
  const m = tune.map;
  if (!m) return;
  const [lo, hi] = tuneRange();
  for (let r = 0; r < m.y.count; r++) {
    for (let c = 0; c < m.x.count; c++) {
      const off = tuneCell(m, tune.plane, r, c);
      const raw = tuneRaw(tune.dv, off);
      const was = tuneRaw(tune.odv, off);
      const td = tune.cells[r][c];
      td.textContent = tuneFmt(raw * m.data.scale, m.data.scale);
      const t = hi === lo ? 0.5 : (raw * m.data.scale - lo) / (hi - lo);
      td.style.backgroundColor = `hsl(${220 - 220 * t} 70% 40% / 0.55)`;
      const edited = raw !== was;
      td.className = `${TUNE_TD}${edited ? ' font-bold underline decoration-warning decoration-2 underline-offset-2' : ''}${tuneSelected(r, c) ? ' ring-2 ring-inset ring-white' : ''}`;
      td.title = edited ? `was ${tuneFmt(was * m.data.scale, m.data.scale)}${tuneUnit(m.data)}` : '';
    }
  }
  const s = tuneRect();
  if (!s) {
    $('tunesel').textContent = 'No cells selected';
  } else {
    const n = (s.r1 - s.r0 + 1) * (s.c1 - s.c0 + 1);
    const one = n === 1 ? ` = ${tune.cells[s.r0][s.c0].textContent}${tuneUnit(m.data)}` : '';
    $('tunesel').textContent = `${n} cell${n === 1 ? '' : 's'} selected${one}`;
  }
  tuneDraw();
}

// tuneRect is the selection as ordered bounds.
function tuneRect() {
  const s = tune.sel;
  return s && { r0: Math.min(s.r0, s.r1), r1: Math.max(s.r0, s.r1), c0: Math.min(s.c0, s.c1), c1: Math.max(s.c0, s.c1) };
}

function tuneSelected(r, c) {
  const s = tuneRect();
  return !!s && r >= s.r0 && r <= s.r1 && c >= s.c0 && c <= s.c1;
}

let tuneFrame = 0;
function tuneDraw() {
  cancelAnimationFrame(tuneFrame);
  tuneFrame = requestAnimationFrame(() => {
    const m = tune.map;
    if (!m || $('tunework').hidden) return;
    const value = (r, c) => tuneRaw(tune.dv, tuneCell(m, tune.plane, r, c)) * m.data.scale;
    tunePlot.draw($('tuneplot'), {
      mode: tune.plotMode,
      nx: m.x.count,
      ny: m.y.count,
      value,
      xValue: (c) => tuneAxis(m.x, c),
      yValue: (r) => tuneAxis(m.y, r),
      xLabel: (c) => tuneFmt(tuneAxis(m.x, c), m.x.scale),
      yLabel: (r) => tuneFmt(tuneAxis(m.y, r), m.y.scale),
      zLabel: (v) => tuneFmt(v, m.data.scale),
      xName: tuneLabel(m.x, 'X'),
      yName: tuneLabel(m.y, 'Y'),
      zName: tuneLabel(m.data, 'Value'),
      selected: tuneSelected,
      changed: (r, c) => {
        const off = tuneCell(m, tune.plane, r, c);
        return tuneRaw(tune.dv, off) !== tuneRaw(tune.odv, off);
      },
    });
    $('tuneplothint').textContent = tune.plotMode === '3d'
      ? 'Drag to rotate · scroll to zoom · click a point to select its cell'
      : 'One line per row · click a point to select its cell';
  });
}

// ---- editing ------------------------------------------------------------------------

// tuneEdit sets each selected cell to next(value, original), both in display
// units, and records the change for undo.
function tuneEdit(next) {
  const m = tune.map;
  const s = tuneRect();
  if (!m || !s) {
    toast('Select cells first');
    return;
  }
  const changes = [];
  for (let r = s.r0; r <= s.r1; r++) {
    for (let c = s.c0; c <= s.c1; c++) {
      const off = tuneCell(m, tune.plane, r, c);
      const old = tuneRaw(tune.dv, off);
      const want = next(old * m.data.scale, tuneRaw(tune.odv, off) * m.data.scale);
      if (!Number.isFinite(want)) continue;
      const raw = Math.max(-32768, Math.min(32767, Math.round(want / m.data.scale)));
      if (raw !== old) changes.push([off, old, raw]);
    }
  }
  if (!changes.length) return;
  for (const [off, , raw] of changes) tune.dv.setInt16(off, raw, true);
  tune.undo.push({ map: m.id, plane: tune.plane, sel: tune.sel, changes });
  tune.redo = [];
  tuneAfterEdit(m);
}

function tuneCount(m) {
  let n = 0;
  for (let k = 0; k < (m.z ? m.z.count : 1); k++) {
    for (let r = 0; r < m.y.count; r++) {
      for (let c = 0; c < m.x.count; c++) {
        const off = tuneCell(m, k, r, c);
        if (tuneRaw(tune.dv, off) !== tuneRaw(tune.odv, off)) n++;
      }
    }
  }
  if (n) tune.changed.set(m.id, n); else tune.changed.delete(m.id);
}

function tuneAfterEdit(m) {
  tune.dirty = true;
  tuneCount(m);
  tunePaint();
  tuneRenderList();
  tuneUpdateBar();
}

// tuneStep replays the newest undo (dir -1) or redo (dir +1) entry, showing
// the map it belongs to.
function tuneStep(dir) {
  const entry = (dir < 0 ? tune.undo : tune.redo).pop();
  if (!entry) return;
  (dir < 0 ? tune.redo : tune.undo).push(entry);
  for (const [off, old, raw] of entry.changes) tune.dv.setInt16(off, dir < 0 ? old : raw, true);
  const m = tune.info.maps.find((x) => x.id === entry.map);
  if (tune.map.id !== entry.map || tune.plane !== entry.plane) tuneSelect(entry.map, entry.plane);
  tune.sel = entry.sel;
  tuneAfterEdit(m);
}

function tuneUpdateBar() {
  let cells = 0;
  for (const n of tune.changed.values()) cells += n;
  $('tunechanged').hidden = cells === 0;
  $('tunechanged').textContent = `${cells} cell${cells === 1 ? '' : 's'} changed in ${tune.changed.size} map${tune.changed.size === 1 ? '' : 's'}`;
  $('tuneundo').disabled = tune.undo.length === 0;
  $('tuneredo').disabled = tune.redo.length === 0;
  const savable = !!tune.info && tune.info.checksums !== 'unknown';
  $('tunesave').disabled = !savable;
  $('tunesend').disabled = !savable;
}

const tuneNumber = (id) => {
  const v = parseFloat($(id).value);
  return Number.isFinite(v) ? v : NaN;
};

function tuneSetValue() {
  const v = tuneNumber('tunevalue');
  if (Number.isNaN(v)) return;
  tuneEdit(() => v);
  $('tunevalue').value = '';
  $('tunegrid').focus();
}

// ---- selection ----------------------------------------------------------------------

function tunePick(r, c, extend) {
  const m = tune.map;
  r = Math.max(0, Math.min(m.y.count - 1, r));
  c = Math.max(0, Math.min(m.x.count - 1, c));
  tune.sel = extend && tune.sel ? { ...tune.sel, r1: r, c1: c } : { r0: r, c0: c, r1: r, c1: c };
  tunePaint();
  tune.cells[r][c].scrollIntoView({ block: 'nearest', inline: 'nearest' });
}

let tuneDragging = false;
$('tunetable').addEventListener('pointerdown', (e) => {
  const td = e.target.closest('td');
  if (!td || e.button !== 0) return;
  tuneDragging = true;
  tunePick(+td.dataset.r, +td.dataset.c, e.shiftKey);
  $('tunegrid').focus({ preventScroll: true });
  e.preventDefault();
});
$('tunetable').addEventListener('pointerover', (e) => {
  const td = e.target.closest('td');
  if (tuneDragging && td) tunePick(+td.dataset.r, +td.dataset.c, true);
});
window.addEventListener('pointerup', () => { tuneDragging = false; });

$('tunegrid').addEventListener('keydown', (e) => {
  const m = tune.map;
  if (!m) return;
  const mod = e.metaKey || e.ctrlKey;
  const move = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] }[e.key];
  if (move) {
    const s = tune.sel || { r1: 0, c1: 0 };
    tunePick(s.r1 + move[0], s.c1 + move[1], e.shiftKey && !!tune.sel);
  } else if (mod && e.key.toLowerCase() === 'a') {
    tuneSelectAll();
  } else if (mod && e.key.toLowerCase() === 'z') {
    tuneStep(e.shiftKey ? 1 : -1);
  } else if (mod && e.key.toLowerCase() === 'y') {
    tuneStep(1);
  } else if (e.key === 'Escape') {
    tune.sel = null;
    tunePaint();
  } else if (e.key === '+' || e.key === '=') {
    tuneEdit((v) => v + tuneNumber('tunestep'));
  } else if (e.key === '-') {
    tuneEdit((v) => v - tuneNumber('tunestep'));
  } else if (/^[0-9.]$/.test(e.key) && !mod) {
    $('tunevalue').value = '';
    $('tunevalue').focus(); // the key lands in the value field; Enter sets the selection
    return;
  } else {
    return;
  }
  e.preventDefault();
});

function tuneSelectAll() {
  const m = tune.map;
  if (!m) return;
  tune.sel = { r0: 0, c0: 0, r1: m.y.count - 1, c1: m.x.count - 1 };
  tunePaint();
}

// ---- the plot --------------------------------------------------------------------------

(() => {
  const canvas = $('tuneplot');
  let down = null;
  const at = (e) => {
    const box = canvas.getBoundingClientRect();
    return [e.clientX - box.left, e.clientY - box.top];
  };
  canvas.addEventListener('pointerdown', (e) => {
    down = { x: e.clientX, y: e.clientY, moved: false };
    canvas.setPointerCapture(e.pointerId);
  });
  canvas.addEventListener('pointermove', (e) => {
    const m = tune.map;
    if (!m) return;
    if (down) {
      const dx = e.clientX - down.x;
      const dy = e.clientY - down.y;
      if (Math.abs(dx) + Math.abs(dy) > 3) down.moved = true;
      if (down.moved && tune.plotMode === '3d') {
        tunePlot.view.yaw += dx * 0.008;
        tunePlot.view.pitch = Math.max(0.05, Math.min(1.5, tunePlot.view.pitch + dy * 0.008));
        down.x = e.clientX;
        down.y = e.clientY;
        tuneDraw();
      }
      return;
    }
    const hit = tunePlot.pick(...at(e));
    tunePlot.setHover(hit);
    $('tunehover').textContent = hit
      ? `${tuneLabel(m.x, 'X')} ${tuneFmt(tuneAxis(m.x, hit.c), m.x.scale)} · ${tuneLabel(m.y, 'Y')} ${tuneFmt(tuneAxis(m.y, hit.r), m.y.scale)} · ${tune.cells[hit.r][hit.c].textContent}${tuneUnit(m.data)}`
      : '';
    tuneDraw();
  });
  canvas.addEventListener('pointerup', (e) => {
    const moved = down && down.moved;
    down = null;
    if (moved || !tune.map) return;
    const hit = tunePlot.pick(...at(e));
    if (hit) tunePick(hit.r, hit.c, e.shiftKey);
  });
  canvas.addEventListener('pointerleave', () => {
    tunePlot.setHover(null);
    $('tunehover').textContent = '';
    tuneDraw();
  });
  canvas.addEventListener('wheel', (e) => {
    if (tune.plotMode !== '3d') return;
    e.preventDefault();
    tunePlot.view.zoom = Math.max(0.4, Math.min(4, tunePlot.view.zoom * Math.exp(-e.deltaY * 0.0015)));
    tuneDraw();
  }, { passive: false });
  new ResizeObserver(tuneDraw).observe(canvas.parentElement);
})();

document.querySelectorAll('input[name=tuneplotmode]').forEach((radio) => radio.addEventListener('change', () => {
  tune.plotMode = radio.value;
  $('tuneview').hidden = tune.plotMode !== '3d';
  tunePlot.setHover(null);
  tuneDraw();
}));

// ---- saving ----------------------------------------------------------------------------

// tuneFinalize asks the backend for the edited image with correct ROM checksums.
async function tuneFinalize() {
  const res = await api('/api/tune/finalize', { method: 'POST', body: tune.buf, headers: { 'Content-Type': 'application/octet-stream' } });
  if (!res.ok) {
    const problem = await res.json().catch(() => ({}));
    throw new Error(problem.error || `the server answered ${res.status}`);
  }
  const name = /filename="?([^";]+)"?/.exec(res.headers.get('Content-Disposition') || '');
  return { name: name ? name[1] : 'tune.bin', data: await res.arrayBuffer() };
}

async function tuneSave() {
  try {
    const { name, data } = await tuneFinalize();
    const a = document.createElement('a');
    a.href = URL.createObjectURL(new Blob([data], { type: 'application/octet-stream' }));
    a.download = name;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 10000);
    tune.dirty = false;
    log(`tune: saved ${name} with corrected checksums`);
    toast(`Saved ${name} · checksums corrected`, 'success');
  } catch (e) {
    log('tune: save failed: ' + e.message);
    toast('Could not save: ' + e.message, 'error');
  }
}

async function tuneSend() {
  try {
    const { name, data } = await tuneFinalize();
    await setWriteImage(name, data);
    tune.dirty = false;
    log(`tune: sent ${name} to Read & Write`);
    location.hash = '#/rw';
    toast(`${name} is loaded as the write image`, 'success');
  } catch (e) {
    log('tune: could not prepare the image: ' + e.message);
    toast('Could not prepare the image: ' + e.message, 'error');
  }
}

// ---- wiring -----------------------------------------------------------------------------

$('tunefile').addEventListener('change', async () => {
  const file = $('tunefile').files[0];
  if (file) await tuneOpen(file.name, await file.arrayBuffer());
  $('tunefile').value = ''; // choosing the same file again reopens it
});
const tunePage = document.querySelector('[data-page="tune"]');
tunePage.addEventListener('dragover', (e) => e.preventDefault());
tunePage.addEventListener('drop', async (e) => {
  e.preventDefault();
  const file = e.dataTransfer.files[0];
  if (file) await tuneOpen(file.name, await file.arrayBuffer());
});
// The dump of a finished read opens straight in the editor.
$('totune').addEventListener('click', async () => {
  const a = $('download');
  try {
    const data = await (await fetch(a.href)).arrayBuffer();
    if (await tuneOpen(a.getAttribute('download') || 'dump.bin', data)) location.hash = '#/tune';
  } catch (e) {
    toast('Could not open the dump: ' + e, 'error');
  }
});
$('tuneview').addEventListener('click', () => {
  tunePlot.reset();
  tuneDraw();
});
$('tunesearch').addEventListener('input', tuneRenderList);
$('tunepick').addEventListener('change', () => tuneSelect($('tunepick').value));
$('tuneinc').addEventListener('click', () => tuneEdit((v) => v + tuneNumber('tunestep')));
$('tunedec').addEventListener('click', () => tuneEdit((v) => v - tuneNumber('tunestep')));
$('tunepctup').addEventListener('click', () => tuneEdit((v) => v * (1 + tuneNumber('tunepct') / 100)));
$('tunepctdown').addEventListener('click', () => tuneEdit((v) => v * (1 - tuneNumber('tunepct') / 100)));
$('tuneset').addEventListener('click', tuneSetValue);
$('tunevalue').addEventListener('keydown', (e) => {
  if (e.key === 'Enter') tuneSetValue();
  if (e.key === 'Escape') $('tunegrid').focus();
});
$('tunerevert').addEventListener('click', () => tuneEdit((v, original) => original));
$('tuneall').addEventListener('click', tuneSelectAll);
$('tuneundo').addEventListener('click', () => tuneStep(-1));
$('tuneredo').addEventListener('click', () => tuneStep(1));
$('tunesave').addEventListener('click', tuneSave);
$('tunesend').addEventListener('click', tuneSend);
document.addEventListener('pagechange', (e) => { if (e.detail === 'tune') tuneDraw(); });
// Leaving with edits that were never saved or sent asks first.
window.addEventListener('beforeunload', (e) => { if (tune.dirty) e.preventDefault(); });
