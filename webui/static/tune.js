// Tune page: edit a BIN's calibration in the browser. The Go backend lists the
// maps (/api/tune/open) and corrects the ROM checksums of the edited image
// (/api/tune/finalize); everything between happens here, on a copy of the
// file. The built-in definition's families fold related items into one list
// entry with dropdowns (tuneSetFamilies). tunehex.js adds the hex view and
// tunedefs.js the definitions (mapping new areas and XDF files) and the
// calibration toggles. Shares app.js's globals ($, api, toast, log, fmtBytes,
// setWriteImage) and tuneplot.js's tunePlot.

const tune = {
  name: '',
  buf: null,  // the image being edited
  dv: null,   // DataView of buf
  orig: null, // the image as opened
  odv: null,  // DataView of orig
  info: null, // the server's summary; info.maps is the working definition
  base: [],   // the maps as the server found them: the model base
  // The definition file in use, a loaded XDF or the built-in one; edited since the last XDF download.
  defs: { file: '', builtin: false, edited: false },
  map: null,
  plane: 0,
  sel: null,  // selected rectangle {r0, c0, r1, c1}, anchor first
  cells: [],  // the table's <td> elements, [row][col]
  undo: [],
  redo: [],
  changed: new Map(), // map id -> edited cell count
  dirty: false,       // edited since the last save, send or open
  plotMode: '3d',
  view: 'maps',       // or 'hex'
  owner: null,        // per byte: 1 + the index in info.maps of the item it belongs to
  role: null,         // per byte: TUNE_HEAD, TUNE_AXIS or TUNE_DATA
  nextId: 1,          // for the ids of mapped items and loaded files
  removed: new Set(), // ids of base items the user took out of the definition
  families: [],       // the built-in definition's families, by the ids in info.maps
  familyOf: new Map(),  // item id -> its family
  familyPick: new Map(), // family id -> the member last shown
  flat: false,        // list every member of a family as its own entry
};

const TUNE_HEAD = 1;
const TUNE_AXIS = 2;
const TUNE_DATA = 3;

// A format (an axis or a map's data) says how a stored number reads:
// bits, signed, big-endian, then raw * scale + add.
function tuneRead(dv, f, off) {
  if (off < 0 || off + f.bits / 8 > dv.byteLength) return 0;
  if (f.float) return dv.getFloat32(off, !f.big);
  if (f.bits === 8) return f.signed ? dv.getInt8(off) : dv.getUint8(off);
  if (f.bits === 32) return f.signed ? dv.getInt32(off, !f.big) : dv.getUint32(off, !f.big);
  return f.signed ? dv.getInt16(off, !f.big) : dv.getUint16(off, !f.big);
}

function tuneWrite(dv, f, off, raw) {
  if (f.float) dv.setFloat32(off, raw, !f.big);
  else if (f.bits === 8) dv.setUint8(off, raw);
  else if (f.bits === 32) dv.setUint32(off, raw, !f.big);
  else dv.setUint16(off, raw, !f.big);
}

const tuneLimits = (f) => (f.signed ? [-(2 ** (f.bits - 1)), 2 ** (f.bits - 1) - 1] : [0, 2 ** f.bits - 1]);
const tuneCell = (m, plane, r, c) => m.data.offset + plane * m.data.planeStride + r * m.data.rowStride + c * m.data.colStride;
const tunePlanes = (m) => (m.z ? m.z.count : 1);

// tuneScale is what one raw count of a cell shows as. A table whose lookup
// shifts its result right (m.shift) shows that output, cell / 2^shift, as its
// XDF equation (X/2^shift) does in TunerPro.
const tuneScale = (m) => m.data.scale / 2 ** (m.shift || 0);

// tuneShown is a cell in display units; a flag reads 1 (on) or 0.
function tuneShown(m, dv, off) {
  const raw = tuneRead(dv, m.data, off);
  return m.kind === 'flag' ? +((raw & m.mask) !== 0) : raw * tuneScale(m) + (m.data.add || 0);
}

// tuneStored is the raw number that shows as v in a cell now holding old.
function tuneStored(m, v, old) {
  if (m.kind === 'flag') return (v ? old | m.mask : old & ~m.mask) >>> 0;
  if (m.data.float) {
    const raw = Math.fround((v - (m.data.add || 0)) / tuneScale(m));
    return Number.isFinite(raw) ? raw : old;
  }
  const [lo, hi] = tuneLimits(m.data);
  return Math.max(lo, Math.min(hi, Math.round((v - (m.data.add || 0)) / tuneScale(m))));
}

// tuneDiffers reports a cell that no longer holds what the opened file did.
function tuneDiffers(m, off) {
  const now = tuneRead(tune.dv, m.data, off);
  const was = tuneRead(tune.odv, m.data, off);
  return m.kind === 'flag' ? ((now ^ was) & m.mask) !== 0 : !(now === was || (Number.isNaN(now) && Number.isNaN(was)));
}

const tuneAxis = (a, i) => (a.labels ? a.labels[i] : tuneRead(tune.dv, a, a.offset + i * a.stride) * a.scale + (a.add || 0));
const tuneFmt = (v, part) => String(Number(v.toFixed(part.digits || 0)));
const tuneText = (m, v) => (m.kind === 'flag' ? (v ? 'On' : 'Off') : tuneFmt(v, m.data));
const tuneUnit = (part) => (part.unit ? ` ${part.unit}` : '');
const tuneLabel = (part, fallback) => (part.name || fallback) + (part.unit ? ` (${part.unit})` : '');
const tuneHex = (n) => '0x' + n.toString(16).toUpperCase().padStart(6, '0');
const tuneType = (f) => `${f.float ? 'f' : f.signed ? 'i' : 'u'}${f.bits}${f.big && f.bits > 8 ? ' BE' : ''}`;
function tuneDims(m) {
  if (m.kind === 'value') return 'single value';
  if (m.kind === 'flag') return `bits 0x${m.mask.toString(16).toUpperCase()}`;
  return [m.x.count, m.y.count, m.z ? m.z.count : null].filter(Boolean).join(' × ');
}

// tuneRegions lists the byte runs an item occupies, as [start, length, role].
function tuneRegions(m) {
  const out = [];
  if (m.end && m.x.offset > m.address) out.push([m.address, m.x.offset - m.address, TUNE_HEAD]);
  const run = (offset, stride, count, size, role) => {
    if (stride === size) out.push([offset, count * size, role]);
    else for (let i = 0; i < count; i++) out.push([offset + i * stride, size, role]);
  };
  for (const a of [m.x, m.y, m.z]) {
    if (a && !a.labels) run(a.offset, a.stride, a.count, a.bits / 8, TUNE_AXIS);
  }
  for (let k = 0; k < tunePlanes(m); k++) {
    for (let r = 0; r < m.y.count; r++) run(tuneCell(m, k, r, 0), m.data.colStride, m.x.count, m.data.bits / 8, TUNE_DATA);
  }
  return out;
}

// tuneFits reports whether every byte of an item lies inside the image.
const tuneFits = (m) => tuneRegions(m).every(([start, length]) => start >= 0 && start + length <= tune.buf.length);

// tuneIndex records which item each byte belongs to, for the hex view. Items
// found by structure go first, so one the user mapped over them wins.
function tuneIndex() {
  const maps = tune.info.maps;
  tune.owner = maps.length < 0xffff ? new Uint16Array(tune.buf.length) : new Uint32Array(tune.buf.length);
  tune.role = new Uint8Array(tune.buf.length);
  for (const pass of [true, false]) {
    maps.forEach((m, i) => {
      if ((m.origin === 'scan') !== pass) return;
      for (const [start, length, role] of tuneRegions(m)) {
        tune.owner.fill(i + 1, start, start + length);
        tune.role.fill(role, start, start + length);
      }
    });
  }
}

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
  tune.orig = new Uint8Array(data.slice(0));
  tune.odv = new DataView(tune.orig.buffer);
  tune.info = info;
  tune.base = structuredClone(info.maps);
  tune.defs = { file: '', builtin: false, edited: false };
  tune.removed = new Set();
  tuneSetFamilies([], new Map());
  tune.undo = [];
  tune.redo = [];
  tune.dirty = false;
  tune.map = null;
  $('tuneempty').hidden = true;
  $('tunework').hidden = false;
  $('tunename').textContent = name;
  $('tunesearch').value = '';
  for (const el of document.querySelectorAll('input[name=tuneviewmode], #tunexdfsave, #tunexdffile, #tunedefsnew, #tunedefsreset')) el.disabled = false;
  $('tunexdfpick').classList.remove('btn-disabled');
  tuneDefine.close();
  tuneHexView.reset();
  log(`tune: opened ${name}, ${info.maps.length} maps`);
  tuneSetMaps(info.maps);
  // The server sends the built-in definition only for an image with its layout.
  const builtin = info.builtin;
  if (builtin && builtin.applies) tuneDefine.applyBuiltin();
  else if (builtin) log(`tune: built-in definition not applied: ${builtin.reason}`);
  if (!info.savable) log(`tune: Save BIN and Send to Read & Write are off for this image: ${info.saveError}`);
  else if (!info.writable) log(`tune: Send to Read & Write is off for this image: ${info.writeError}`);
  tuneToggles.opened();
  return true;
}

// tuneSetMaps installs a definition: the list, the picker, the per-byte index
// and the edit counts all follow from it. It shows the item `select` names,
// else the one already open, else the first named one.
function tuneSetMaps(maps, select) {
  tune.info.maps = maps;
  tuneIndex();
  tuneRecount();
  tunePickerOptions();
  const open = tune.map && tune.map.id;
  const m = maps.find((x) => x.id === select) || maps.find((x) => x.id === open) || maps.find((x) => x.origin !== 'scan') || maps[0];
  if (m) {
    tuneSelect(m.id, m.id === open ? tune.plane : 0);
  } else {
    tune.map = null;
    $('tunetitle').textContent = 'No maps found';
    $('tunebadge').hidden = true;
    $('tunemeta').textContent = '';
    const builtin = tune.info.builtin;
    $('tunenote').textContent = [
      'This image has none of the self-describing map headers YotaFlash looks for.',
      builtin && !builtin.applies ? `Its built-in definition is not applied: ${builtin.reason}.` : '',
      builtin && builtin.applies ? 'Its built-in definition is not in use: Definitions › Apply the built-in definition puts it back.' : '',
      builtin ? '' : 'Maps are found in 2 MiB and 1.5 MiB engine BINs, and a calibration with a built-in XDF gets it on open.',
      'Open the hex view to map an area yourself, or load an XDF.',
    ].filter(Boolean).join(' ');
    tuneFoldNote(true);
    $('tunetable').replaceChildren();
    $('tuneaxes').textContent = '';
    $('tunepanes').hidden = true;
    tuneRenderList();
    tuneUpdateBar();
    tuneHexView.paint();
  }
}

// ---- families -------------------------------------------------------------------

// tuneSetFamilies installs the built-in definition's families. ids maps the
// definition's item ids to the ones its items got when it was applied; an
// item that did not fit the image has none and leaves its family.
function tuneSetFamilies(families, ids) {
  tune.families = [];
  tune.familyOf = new Map();
  tune.familyPick = new Map();
  for (const f of families || []) {
    const members = f.members.filter((x) => ids.has(x.id)).map((x) => ({ ...x, id: ids.get(x.id) }));
    if (members.length < 2) continue;
    const family = { ...f, members };
    tune.families.push(family);
    for (const x of members) tune.familyOf.set(x.id, family);
  }
  for (const box of document.querySelectorAll('[data-tuneflat]')) box.closest('label').hidden = !tune.families.length;
}

const tuneById = (id) => tune.info.maps.find((x) => x.id === id);
const tuneMember = (m) => m && tune.familyOf.get(m.id)?.members.find((x) => x.id === m.id);
// tuneFolded reports an item the list shows as part of its family entry.
const tuneFolded = (m) => !tune.flat && m.origin === 'xdf' && tune.familyOf.has(m.id);

// tuneFamilyTarget is the member a dropdown change lands on: the one with
// option o on dimension d that keeps most of the other values, earlier
// dimensions first.
function tuneFamilyTarget(members, values, d, o) {
  let best = null;
  let score = -1;
  for (const x of members) {
    if (x.values[d] !== o) continue;
    let s = 0;
    x.values.forEach((v, e) => { if (e !== d && v === values[e]) s += 2 ** (values.length - e); });
    if (s > score) [best, score] = [x, s];
  }
  return best;
}

// tuneRenderFamily shows a dropdown per dimension of the open item's family.
function tuneRenderFamily(m) {
  const box = $('tunefamily');
  const f = tune.familyOf.get(m.id);
  box.hidden = !f;
  if (!f) {
    box.replaceChildren();
    return;
  }
  tune.familyPick.set(f.id, m.id);
  const me = tuneMember(m);
  const present = new Set(tune.info.maps.map((x) => x.id));
  const members = f.members.filter((x) => present.has(x.id));
  const focused = [...box.querySelectorAll('select')].indexOf(document.activeElement);
  const name = document.createElement('span');
  // The family's name is in the list entry; a narrow header leaves it out to keep the dropdowns on one line.
  name.className = 'hidden text-xs font-semibold uppercase tracking-wider text-base-content/45 xl:inline';
  name.textContent = f.name;
  name.title = f.note;
  box.replaceChildren(name, ...f.dims.map((dim, d) => {
    const wrap = document.createElement('label');
    wrap.className = 'flex items-center gap-1.5 text-sm';
    const label = document.createElement('span');
    label.className = 'text-base-content/60';
    label.textContent = dim.name;
    const pick = document.createElement('select');
    pick.className = 'select select-xs w-auto';
    pick.setAttribute('aria-label', dim.name);
    dim.options.forEach((option, o) => {
      const target = tuneFamilyTarget(members, me.values, d, o);
      // An option that does not go with the other values shows which of them it changes.
      const conflicts = target ? f.dims.map((_, e) => (e !== d && target.values[e] !== me.values[e] ? f.dims[e].options[me.values[e]] : '')).filter(Boolean) : [];
      const opt = new Option(conflicts.length ? `${option} (not in ${conflicts.join(' · ')})` : option, String(o));
      opt.disabled = !target;
      pick.append(opt);
    });
    pick.value = String(me.values[d]);
    pick.addEventListener('change', () => {
      const target = tuneFamilyTarget(members, me.values, d, +pick.value);
      if (target) tuneSelect(target.id);
    });
    wrap.append(label, pick);
    return wrap;
  }));
  if (focused >= 0) box.querySelectorAll('select')[focused]?.focus();
}

// tuneOverlay lists the curves an overlay plot of m draws: the members of its
// family that share m's values on the dimensions the overlay does not vary.
function tuneOverlay(m) {
  const f = m && tune.familyOf.get(m.id);
  if (!f || !f.overlay || !f.overlay.length) return null;
  const me = tuneMember(m);
  const series = [];
  for (const x of f.members) {
    if (!f.dims.every((_, d) => f.overlay.includes(d) || x.values[d] === me.values[d])) continue;
    const item = tuneById(x.id);
    if (item && item.kind === 'table' && item.y.count === 1 && !item.z) series.push({ member: x, map: item });
  }
  return series.length > 1 && series.some((s) => s.map === m) ? { family: f, series } : null;
}

// tuneOverlayData is the overlay plot of m's family lines.
function tuneOverlayData(m, o) {
  return {
    mode: 'overlay',
    groups: Math.max(...o.series.map((s) => s.member.group || 0)) + 1,
    series: o.series.map(({ member, map }) => ({
      id: map.id,
      name: o.family.overlay.map((d) => o.family.dims[d].options[member.values[d]]).join(' '),
      group: member.group || 0,
      dashed: !!member.dashed,
      active: map.id === m.id,
      n: map.x.count,
      x: (c) => tuneAxis(map.x, c),
      y: (c) => tuneShown(map, tune.dv, tuneCell(map, 0, 0, c)),
      changed: (c) => tuneDiffers(map, tuneCell(map, 0, 0, c)),
    })),
    xName: tuneLabel(m.x, 'X'),
    zName: tuneLabel(m.data, 'Value'),
    xLabel: (v) => tuneFmt(v, m.x),
    zLabel: (v) => tuneFmt(v, m.data),
    selected: (c) => tuneSelected(0, c),
  };
}

// tuneSetFlat lists every family member as its own entry, or folds them again.
function tuneSetFlat(flat) {
  tune.flat = flat;
  try { localStorage.setItem('yotaflash.tune.flat', flat ? '1' : ''); } catch { /* a convenience only */ }
  for (const box of document.querySelectorAll('[data-tuneflat]')) box.checked = flat;
  if (!tune.info) return;
  tunePickerOptions();
  tuneRenderList();
}

// tunePickerOptions fills the narrow-screen map picker: a family is one option.
function tunePickerOptions() {
  const options = [];
  const done = new Set();
  for (const m of tune.info.maps) {
    const f = tuneFolded(m) && tune.familyOf.get(m.id);
    if (!f) options.push(new Option(m.name, m.id));
    else if (!done.has(f)) {
      done.add(f);
      options.push(new Option(`${f.name} (${tune.info.maps.filter((x) => tuneFolded(x) && tune.familyOf.get(x.id) === f).length})`, `f:${f.id}`));
    }
  }
  $('tunepick').replaceChildren(...options);
  if (tune.map) $('tunepick').value = tuneFolded(tune.map) ? `f:${tune.familyOf.get(tune.map.id).id}` : tune.map.id;
}

// tuneShowFamily opens the member of a family shown last, or its first.
function tuneShowFamily(f, among) {
  const pick = tune.familyPick.get(f.id);
  const target = among.find((x) => x.id === pick) || among[0];
  if (target) tuneSelect(target.id);
}

// ---- the map list ----------------------------------------------------------------

function tuneRenderList() {
  const q = $('tunesearch').value.trim().toLowerCase();
  const show = (m) => !q || m.name.toLowerCase().includes(q) || tuneHex(m.address).toLowerCase().includes(q);
  const entry = (title, sub, active, changed, onClick, plain) => {
    const b = document.createElement('button');
    b.type = 'button';
    b.className = `flex w-full items-center gap-2 rounded-field px-2 py-1.5 text-left text-sm hover:bg-base-content/10 ${active ? 'bg-primary/20 text-base-content' : 'text-base-content/75'}`;
    const label = document.createElement('span');
    label.className = 'min-w-0 flex-1';
    const title2 = document.createElement('span');
    // A built-in item's name runs to about 60 characters: two lines keep its gear or [tag] in view.
    title2.className = plain ? 'block truncate font-mono text-xs' : 'block line-clamp-2 font-medium wrap-break-word';
    title2.textContent = title;
    label.append(title2);
    if (sub) {
      const line = document.createElement('span');
      line.className = 'block truncate font-mono text-[0.7rem] text-base-content/45';
      line.textContent = sub;
      label.append(line);
    }
    b.append(label);
    if (changed) {
      const dot = document.createElement('span');
      dot.className = 'badge badge-warning badge-xs shrink-0 font-mono';
      dot.textContent = changed;
      dot.title = `${changed} cell${changed === 1 ? '' : 's'} changed`;
      b.append(dot);
    }
    b.addEventListener('click', onClick);
    if (active) b.setAttribute('aria-current', 'true');
    return b;
  };
  const item = (m) => {
    const b = entry(m.name, m.origin !== 'scan' ? `${tuneHex(m.address)} · ${tuneDims(m)}` : '', tune.map && tune.map.id === m.id,
      tune.changed.get(m.id), () => tuneSelect(m.id), m.origin === 'scan');
    b.title = m.category ? `${m.name} · ${m.category}` : m.name;
    return b;
  };
  // A family entry stands where its first member would, and lists the members
  // that match the search; clicking it opens the one shown last.
  const family = (f, members) => {
    const hits = q && !f.name.toLowerCase().includes(q) ? members.filter(show) : members;
    if (!hits.length) return null;
    const me = tuneMember(tune.map);
    const active = !!me && tune.familyOf.get(tune.map.id) === f;
    const sub = active ? f.dims.map((dim, d) => dim.options[me.values[d]]).join(' · ')
      : hits.length < members.length ? `${hits.length} of ${members.length} match` : `${members.length} items · ${f.dims.map((dim) => dim.name).join(' × ')}`;
    const changed = members.reduce((n, x) => n + (tune.changed.get(x.id) || 0), 0);
    const b = entry(f.name, sub, active, changed, () => tuneShowFamily(f, hits));
    b.title = f.note;
    b.dataset.family = f.id;
    return { node: b, count: hits.length };
  };
  const group = (title, maps) => {
    const nodes = [];
    let count = 0;
    const done = new Set();
    for (const m of maps) {
      const f = tuneFolded(m) && tune.familyOf.get(m.id);
      if (!f) {
        if (show(m)) {
          nodes.push(item(m));
          count++;
        }
      } else if (!done.has(f)) {
        done.add(f);
        const shown = family(f, maps.filter((x) => tuneFolded(x) && tune.familyOf.get(x.id) === f));
        if (shown) {
          nodes.push(shown.node);
          count += shown.count;
        }
      }
    }
    if (!nodes.length) return [];
    const head = document.createElement('div');
    head.className = 'px-2 pb-1 pt-3 text-[0.7rem] font-semibold uppercase tracking-wider text-base-content/45';
    head.textContent = `${title} · ${count}`;
    return [head, ...nodes];
  };
  const maps = tune.info ? tune.info.maps : [];
  const nodes = [
    ...group(tune.defs.builtin ? 'Built-in definition' : 'Loaded XDF', maps.filter((m) => m.origin === 'xdf')),
    ...group('Custom', maps.filter((m) => m.origin === 'user')),
    ...group('Model base', maps.filter((m) => m.origin === 'profile')),
    ...group('Found in the image', maps.filter((m) => m.origin === 'scan')),
  ];
  if (!nodes.length) {
    const none = document.createElement('p');
    none.className = 'px-2 py-3 text-xs text-base-content/50';
    none.textContent = 'No map matches.';
    nodes.push(none);
  }
  $('tunelist').replaceChildren(...nodes);
  if (tune.map) $('tunepick').value = tuneFolded(tune.map) ? `f:${tune.familyOf.get(tune.map.id).id}` : tune.map.id;
}

// ---- one map ------------------------------------------------------------------------

function tuneSelect(id, plane = 0) {
  const m = tune.info.maps.find((x) => x.id === id);
  if (!m) return;
  tune.map = m;
  tune.plane = plane;
  tune.sel = null;
  $('tunetitle').textContent = m.name;
  $('tunepanes').hidden = false;
  $('tunebadge').hidden = false;
  $('tunebadge').textContent = m.confidence ? 'Candidate' : { scan: 'Found by structure', profile: 'Model base', xdf: tune.defs.builtin ? 'Built-in definition' : 'From the XDF', user: 'Custom' }[m.origin];
  $('tunebadge').className = m.confidence ? 'badge badge-soft badge-warning text-xs' : 'badge badge-soft text-xs';
  $('tunemeta').textContent = [tuneHex(m.address), tuneDims(m), tuneType(m.data), m.category].filter(Boolean).join(' · ');
  const raw = m.shift
    ? `the axes are the raw 16-bit numbers and the values the cells divided by ${2 ** m.shift}: the lookup shifts its result right by ${m.shift}`
    : 'the axes and values are the raw 16-bit numbers';
  $('tunenote').textContent = m.note || (m.origin === 'scan'
    ? `Found from its header in the image. What it controls and its units are not known yet, so ${raw}. Edit definition names it.`
    : '');
  if (m.data.math) $('tunenote').textContent += ` Its XDF equation (${m.data.math}) is not a plain scale and offset, so the values show raw.`;
  tuneFoldNote(true);

  // Planes of a 3D map: a button each, or a list for more than 8 (a map has up to 25).
  $('tuneplanes').hidden = !m.z;
  if (m.z) {
    const label = (k) => `Plane ${tuneFmt(tuneAxis(m.z, k), m.z)}${tuneUnit(m.z)}`;
    const focused = $('tuneplanes').contains(document.activeElement);
    if (m.z.count <= 8) {
      $('tuneplanes').replaceChildren(...Array.from({ length: m.z.count }, (_, k) => {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = `btn btn-xs ${k === plane ? 'btn-primary' : 'btn-soft'}`;
        b.textContent = label(k);
        b.addEventListener('click', () => tuneSelect(m.id, k));
        return b;
      }));
    } else {
      const pick = document.createElement('select');
      pick.className = 'select select-xs w-auto';
      pick.setAttribute('aria-label', 'Plane');
      pick.append(...Array.from({ length: m.z.count }, (_, k) => new Option(`${label(k)} · ${k + 1} of ${m.z.count}`, k)));
      pick.value = String(plane);
      pick.addEventListener('change', () => tuneSelect(m.id, +pick.value));
      $('tuneplanes').replaceChildren(pick);
      if (focused) pick.focus();
    }
  }
  tuneRenderFamily(m);

  // A step that suits the values: 25 rpm, or about 1% of a raw map's range.
  const [lo, hi] = tuneRange();
  const span = (hi - lo) / 100 || 1;
  const mag = 10 ** Math.floor(Math.log10(span));
  $('tunestep').value = m.data.unit === 'rpm' ? 25 : Math.max(10 ** -(m.data.digits || 0), (span / mag >= 5 ? 5 : span / mag >= 2 ? 2 : 1) * mag);

  // A single value or a flag has nothing to plot and is always selected.
  const single = m.x.count * m.y.count === 1;
  if (single) tune.sel = { r0: 0, c0: 0, r1: 0, c1: 0 };
  $('tuneplotpane').hidden = single;
  $('tunenumeric').hidden = m.kind === 'flag';
  $('tuneflagwrap').hidden = m.kind !== 'flag';
  $('tuneall').hidden = single;
  $('tunesmooth').hidden = single;

  // Curves suit a map of a few rows; a surface suits the rest. A family's
  // overlay stays on while it moves from one of the family's curves to another.
  const flat = m.y.count < 2 || m.x.count < 2;
  const overlay = !!tuneOverlay(m);
  tune.plotMode = tune.plotMode === 'overlay' && overlay ? 'overlay' : m.y.count <= 4 ? 'curves' : '3d';
  document.querySelector('input[name=tuneplotmode][value="3d"]').disabled = flat;
  document.querySelector('input[name=tuneplotmode][value="overlay"]').hidden = !overlay;
  document.querySelector(`input[name=tuneplotmode][value="${tune.plotMode}"]`).checked = true;
  $('tuneview').hidden = tune.plotMode !== '3d';
  tunePlot.setHover(null);
  $('tunehover').textContent = '';

  tuneRenderTable();
  tuneRenderList();
  tuneUpdateBar();
  tuneHexView.paint();
}

// tuneFoldNote shows the note in three lines with More, or in full. An XDF
// item's description runs to about 900 characters, so the full note scrolls
// past 10rem and leaves the table and plot their room.
function tuneFoldNote(folded) {
  const note = $('tunenote');
  note.classList.toggle('line-clamp-3', folded);
  note.classList.toggle('max-h-40', !folded);
  note.classList.toggle('overflow-y-auto', !folded);
  $('tunenotemore').textContent = folded ? 'More' : 'Less';
  $('tunenotemore').setAttribute('aria-expanded', String(!folded));
  $('tunenotemore').hidden = folded && note.scrollHeight <= note.clientHeight;
}

function tuneRange() {
  const m = tune.map;
  let lo = Infinity;
  let hi = -Infinity;
  for (let r = 0; r < m.y.count; r++) {
    for (let c = 0; c < m.x.count; c++) {
      const v = tuneShown(m, tune.dv, tuneCell(m, tune.plane, r, c));
      if (v < lo) lo = v;
      if (v > hi) hi = v;
    }
  }
  return [lo, hi];
}

const TUNE_TH = 'sticky bg-base-100 px-2 py-1 text-right font-mono text-xs font-normal tabular-nums text-base-content/60 whitespace-nowrap';

function tuneHeaderButton(header, label, text, select) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'block w-full cursor-pointer text-right';
  button.style.minHeight = '1em';
  button.textContent = text;
  button.setAttribute('aria-label', label);
  button.title = label;
  header.addEventListener('click', (e) => {
    select(e.metaKey || e.ctrlKey);
    $('tunegrid').focus({ preventScroll: true });
  });
  return button;
}

function tuneRenderTable() {
  const m = tune.map;
  const table = m.kind === 'table'; // a value or a flag is one cell with no axes
  const head = document.createElement('tr');
  const corner = document.createElement('th');
  corner.className = `${TUNE_TH} left-0 top-0 z-20`;
  corner.append(tuneHeaderButton(corner, 'Select all cells', '', tuneSelectAll));
  head.append(corner);
  $('tuneaxes').textContent = table
    ? `Columns → ${tuneLabel(m.x, 'X')} · Rows ↓ ${tuneLabel(m.y, 'Y')} · Cells: ${tuneLabel(m.data, m.shift ? `raw value / ${2 ** m.shift}` : 'raw value')}`
    : m.kind === 'flag' ? 'On when the masked bits are set' : tuneLabel(m.data, 'Raw value');
  for (let c = 0; c < m.x.count; c++) {
    const th = document.createElement('th');
    th.className = `${TUNE_TH} top-0 z-10`;
    th.scope = 'col';
    th.append(tuneHeaderButton(th, `Select column ${c + 1}`, tuneFmt(tuneAxis(m.x, c), m.x), (add) => {
      tuneSetSelection({ r0: 0, c0: c, r1: m.y.count - 1, c1: c }, add);
      tunePaint();
    }));
    head.append(th);
  }
  const thead = document.createElement('thead');
  if (table) thead.append(head);
  const tbody = document.createElement('tbody');
  tune.cells = [];
  for (let r = 0; r < m.y.count; r++) {
    const tr = document.createElement('tr');
    const th = document.createElement('th');
    th.className = `${TUNE_TH} left-0 z-10`;
    th.scope = 'row';
    th.append(tuneHeaderButton(th, `Select row ${r + 1}`, tuneFmt(tuneAxis(m.y, r), m.y), (add) => {
      tuneSetSelection({ r0: r, c0: 0, r1: r, c1: m.x.count - 1 }, add);
      tunePaint();
    }));
    if (table) tr.append(th);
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
  let count = 0, singleCell;
  for (let r = 0; r < m.y.count; r++) {
    for (let c = 0; c < m.x.count; c++) {
      const off = tuneCell(m, tune.plane, r, c);
      const v = tuneShown(m, tune.dv, off);
      const td = tune.cells[r][c];
      td.textContent = tuneText(m, v);
      const t = m.kind === 'flag' ? 0.2 + 0.4 * v : hi === lo ? 0.5 : (v - lo) / (hi - lo);
      td.style.backgroundColor = `hsl(${220 - 220 * t} 70% 40% / 0.55)`;
      const edited = tuneDiffers(m, off);
      const selected = tuneSelected(r, c);
      if (selected) { count++; singleCell = td; }
      td.className = `${TUNE_TD}${edited ? ' font-bold underline decoration-warning decoration-2 underline-offset-2' : ''}${selected ? ' ring-2 ring-inset ring-white' : ''}`;
      td.title = edited ? `was ${tuneText(m, tuneShown(m, tune.odv, off))}${tuneUnit(m.data)}` : '';
    }
  }
  if (m.kind === 'flag') {
    const on = tuneShown(m, tune.dv, tuneCell(m, 0, 0, 0)) === 1;
    $('tuneflag').checked = on;
    $('tuneflagtext').textContent = on ? 'On' : 'Off';
  }
  $('tunesmooth').disabled = count < 2;
  const one = count === 1 ? ` = ${singleCell.textContent}${tuneUnit(m.data)}` : '';
  $('tunesel').textContent = count ? `${count} cell${count === 1 ? '' : 's'} selected${one}` : 'No cells selected';
  tuneDraw();
}

// tuneRect is the selection as ordered bounds.
function tuneRect() {
  const s = tune.sel;
  return s && { r0: Math.min(s.r0, s.r1), r1: Math.max(s.r0, s.r1), c0: Math.min(s.c0, s.c1), c1: Math.max(s.c0, s.c1) };
}

function tuneSelected(r, c) {
  const s = tune.sel;
  if (!s) return false;
  return (r >= Math.min(s.r0, s.r1) && r <= Math.max(s.r0, s.r1) &&
    c >= Math.min(s.c0, s.c1) && c <= Math.max(s.c0, s.c1)) ||
    !!s.extra?.has(r * tune.map.x.count + c);
}

function tuneSetSelection(range, add) {
  const previous = tuneRect();
  if (add && previous) {
    // Keep prior selections separate from the active Shift/drag range.
    // Copy the set because undo entries retain the previous selection.
    const extra = new Set(tune.sel.extra);
    for (let r = previous.r0; r <= previous.r1; r++) {
      for (let c = previous.c0; c <= previous.c1; c++) extra.add(r * tune.map.x.count + c);
    }
    tune.sel = { ...range, extra };
  } else {
    tune.sel = range;
  }
}

let tuneFrame = 0;
function tuneDraw() {
  cancelAnimationFrame(tuneFrame);
  tuneFrame = requestAnimationFrame(() => {
    const m = tune.map;
    if (!m || $('tunework').hidden || $('tunemapview').hidden || $('tuneplotpane').hidden) return;
    const overlay = tune.plotMode === 'overlay' && tuneOverlay(m);
    if (overlay) {
      tunePlot.draw($('tuneplot'), tuneOverlayData(m, overlay));
      const dashed = overlay.series.some((x) => x.member.dashed);
      $('tuneplothint').textContent = `${dashed ? 'Dashed: a downshift or OFF line · ' : ''}click a point to open its line and cell`;
      return;
    }
    const value = (r, c) => tuneShown(m, tune.dv, tuneCell(m, tune.plane, r, c));
    tunePlot.draw($('tuneplot'), {
      mode: tune.plotMode,
      nx: m.x.count,
      ny: m.y.count,
      value,
      xValue: (c) => tuneAxis(m.x, c),
      yValue: (r) => tuneAxis(m.y, r),
      xLabel: (c) => tuneFmt(tuneAxis(m.x, c), m.x),
      yLabel: (r) => tuneFmt(tuneAxis(m.y, r), m.y),
      zLabel: (v) => tuneFmt(v, m.data),
      xName: tuneLabel(m.x, 'X'),
      yName: tuneLabel(m.y, 'Y'),
      zName: tuneLabel(m.data, 'Value'),
      selected: tuneSelected,
      changed: (r, c) => tuneDiffers(m, tuneCell(m, tune.plane, r, c)),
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
  const bounds = tune.sel.extra ? { r0: 0, r1: m.y.count - 1, c0: 0, c1: m.x.count - 1 } : s;
  for (let r = bounds.r0; r <= bounds.r1; r++) {
    for (let c = bounds.c0; c <= bounds.c1; c++) {
      if (!tuneSelected(r, c)) continue;
      const off = tuneCell(m, tune.plane, r, c);
      const old = tuneRead(tune.dv, m.data, off);
      const want = next(tuneShown(m, tune.dv, off), tuneShown(m, tune.odv, off), r, c);
      if (!Number.isFinite(want)) continue;
      const raw = tuneStored(m, want, old);
      if (raw !== old) changes.push([off, old, raw]);
    }
  }
  if (!changes.length) return;
  // The entry keeps the number format, so it replays after the item is redefined.
  const f = { bits: m.data.bits, signed: m.data.signed, float: m.data.float, big: m.data.big };
  for (const [off, , raw] of changes) tuneWrite(tune.dv, f, off, raw);
  tune.undo.push({ map: m.id, plane: tune.plane, sel: tune.sel, f, changes });
  tune.redo = [];
  tuneAfterEdit();
}

// One pass over the selected area. tuneEdit stages writes until all averages
// have been calculated, so each neighborhood uses the original values.
function tuneSmooth() {
  const m = tune.map;
  if (m?.kind !== 'table' || !tune.sel) return;
  tuneEdit((_value, _original, row, col) => {
    let sum = 0;
    let count = 0;
    for (let r = Math.max(0, row - 1); r <= Math.min(m.y.count - 1, row + 1); r++) {
      for (let c = Math.max(0, col - 1); c <= Math.min(m.x.count - 1, col + 1); c++) {
        if (!tuneSelected(r, c)) continue;
        sum += tuneShown(m, tune.dv, tuneCell(m, tune.plane, r, c));
        count++;
      }
    }
    return sum / count;
  });
}

// tuneRecount counts the edited cells of every item. An edit can land in
// more than one where the user mapped an area that overlaps another.
function tuneRecount() {
  tune.changed = new Map();
  for (const m of tune.info.maps) {
    let n = 0;
    for (let k = 0; k < tunePlanes(m); k++) {
      for (let r = 0; r < m.y.count; r++) {
        for (let c = 0; c < m.x.count; c++) {
          if (tuneDiffers(m, tuneCell(m, k, r, c))) n++;
        }
      }
    }
    if (n) tune.changed.set(m.id, n);
  }
}

function tuneAfterEdit() {
  tune.dirty = true;
  tuneRecount();
  tunePaint();
  tuneRenderList();
  tuneUpdateBar();
  tuneHexView.paint();
  tuneToggles.edited();
}

// tuneStep replays the newest undo (dir -1) or redo (dir +1) entry, showing
// the map it belongs to.
function tuneStep(dir) {
  const entry = (dir < 0 ? tune.undo : tune.redo).pop();
  if (!entry) return;
  (dir < 0 ? tune.redo : tune.undo).push(entry);
  for (const [off, old, raw] of entry.changes) tuneWrite(tune.dv, entry.f, off, dir < 0 ? old : raw);
  if (tune.info.maps.some((x) => x.id === entry.map)) {
    if (!tune.map || tune.map.id !== entry.map || tune.plane !== entry.plane) tuneSelect(entry.map, entry.plane);
    tune.sel = entry.sel;
  }
  tuneAfterEdit();
}

function tuneUpdateBar() {
  let cells = 0;
  for (const n of tune.changed.values()) cells += n;
  $('tunechanged').hidden = cells === 0;
  $('tunechanged').textContent = `${cells} cell${cells === 1 ? '' : 's'} changed in ${tune.changed.size} map${tune.changed.size === 1 ? '' : 's'}`;
  $('tuneundo').disabled = tune.undo.length === 0;
  $('tuneredo').disabled = tune.redo.length === 0;
  const info = tune.info;
  // Save BIN applies the writer's offline checks to the image; an engine or TCM
  // image that passes them can be sent to the writer.
  const savable = !!info && info.savable;
  const sendable = savable && info.writable;
  $('tunesave').disabled = !savable;
  $('tunesave').title = info && !savable ? `Not for this image: ${info.saveError}` : 'Correct the ROM checksums and download the BIN';
  $('tunesend').disabled = !sendable;
  $('tunesend').title = info && !sendable ? `Not for this image: ${info.writeError}` : 'Correct the ROM checksums and load the BIN as the write image';
  if (!info) return;

  const maps = info.maps;
  const found = maps.filter((m) => m.origin === 'scan').length;
  const fromFile = maps.filter((m) => m.origin === 'xdf').length;
  const custom = maps.filter((m) => m.origin === 'user').length;
  const named = maps.filter((m) => m.origin === 'profile').length;
  const builtin = info.builtin;
  const inUse = tune.defs.builtin ? `built-in ${tune.defs.file}` : tune.defs.file ? `loaded ${tune.defs.file}` : '';
  const checks = { ok: info.verified ? 'checksums valid' : 'checksums valid (self-checked, unverified calibration)',
    stale: 'checksums need correcting (Save does it)', unknown: 'no checksum rule for this part number and size' }[info.checksums];
  // The checksum state comes before the file name, which the Definitions menu also gives.
  const line = [info.calibration, fmtBytes(info.bytes), `${maps.length} item${maps.length === 1 ? '' : 's'}`, checks, inUse].filter(Boolean).join(' · ');
  $('tuneinfo').textContent = line;
  $('tuneinfo').title = line;
  const profile = info.profile;
  const parts = [];
  if (!profile) parts.push(`No model base for this calibration${tune.defs.file || builtin?.applies ? '.' : ': its maps are found by structure only.'}`);
  else if (tune.base.some((m) => m.origin === 'profile')) parts.push(`Model base: ${profile.name}, ${named} named.`);
  else parts.push(`Model base: ${profile.name}; it names no map in this image.`);
  if (tune.defs.file) parts.push(`${tune.defs.builtin ? 'Built-in definition' : 'Loaded'} ${tune.defs.file}: ${fromFile} items.`);
  const none = `No built-in definition for ${info.calibration || 'this image'}`;
  if (!builtin) parts.push(`${none}.`);
  else if (!builtin.applies) parts.push(`Built-in definition not applied: ${builtin.reason}.`);
  else if (!tune.defs.builtin) parts.push(`Built-in definition ${builtin.file} not in use.`);
  if (tune.families.length) {
    const folded = tune.families.reduce((n, f) => n + f.members.length, 0);
    parts.push(`${tune.families.length} families fold ${folded} of its items into one entry each, with dropdowns; List every item shows them one by one.`);
  }
  if (custom) parts.push(`${custom} custom.`);
  parts.push(`${found} found by structure.`);
  if (tune.defs.edited) parts.push('Edited: download the XDF to keep the changes.');
  $('tunedefsinfo').textContent = parts.join(' ');
  $('tunedefsreset').disabled = !tune.defs.file && !tune.defs.edited;
  const usable = !!builtin?.applies;
  // Applying it again changes nothing while no item is custom and none of its items (ids x…) is removed.
  const unchanged = usable && tune.defs.builtin && !custom && ![...tune.removed].some((id) => id.startsWith('x'));
  $('tunedefsbuiltin').disabled = !usable || unchanged;
  $('tunexdfbuiltin').disabled = !usable;
  $('tunedefsbuiltin').title = !usable ? builtin?.reason || none
    : unchanged ? `${builtin.file} is in use, unchanged` : `${builtin.title} (${builtin.file})`;
  $('tunexdfbuiltin').title = usable ? `${builtin.file} as shipped, for TunerPro` : builtin?.reason || none;
}

// tuneSetView shows the map editor or the hex view.
function tuneSetView(view) {
  tune.view = view;
  document.querySelector(`input[name=tuneviewmode][value="${view}"]`).checked = true;
  $('tunemapview').hidden = view !== 'maps';
  $('tunehexview').hidden = view !== 'hex';
  if (view === 'hex') tuneHexView.paint(); else tuneDraw();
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

function tunePick(r, c, extend, add = false) {
  const m = tune.map;
  r = Math.max(0, Math.min(m.y.count - 1, r));
  c = Math.max(0, Math.min(m.x.count - 1, c));
  if (extend && tune.sel && !add) tune.sel = { ...tune.sel, r1: r, c1: c };
  else tuneSetSelection({ r0: r, c0: c, r1: r, c1: c }, add);
  tunePaint();
  tune.cells[r][c].scrollIntoView({ block: 'nearest', inline: 'nearest' });
}

let tuneDragging = false;
$('tunetable').addEventListener('pointerdown', (e) => {
  const td = e.target.closest('td');
  if (!td || e.button !== 0) return;
  tuneDragging = true;
  tunePick(+td.dataset.r, +td.dataset.c, e.shiftKey, e.metaKey || e.ctrlKey);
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
    const line = hit && hit.id && tuneById(hit.id);
    $('tunehover').textContent = !hit ? ''
      : line ? `${line.name} · ${tuneFmt(tuneAxis(line.x, hit.c), line.x)}${tuneUnit(line.x)} · ${tuneText(line, tuneShown(line, tune.dv, tuneCell(line, 0, 0, hit.c)))}${tuneUnit(line.data)}`
        : `${tuneLabel(m.x, 'X')} ${tuneFmt(tuneAxis(m.x, hit.c), m.x)} · ${tuneLabel(m.y, 'Y')} ${tuneFmt(tuneAxis(m.y, hit.r), m.y)} · ${tune.cells[hit.r][hit.c].textContent}${tuneUnit(m.data)}`;
    tuneDraw();
  });
  canvas.addEventListener('pointerup', (e) => {
    const moved = down && down.moved;
    down = null;
    if (moved || !tune.map) return;
    const hit = tunePlot.pick(...at(e));
    if (!hit) return;
    // A point on another line of an overlay opens that line.
    const other = hit.id && hit.id !== tune.map.id;
    if (other) tuneSelect(hit.id);
    tunePick(hit.r, hit.c, e.shiftKey && !other, (e.metaKey || e.ctrlKey) && !other);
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
// The image as opened goes along: for a calibration outside the verified list,
// its own checksums confirm the rule.
async function tuneFinalize() {
  const body = new Uint8Array(tune.buf.length * 2);
  body.set(tune.buf);
  body.set(tune.orig, tune.buf.length);
  const res = await api('/api/tune/finalize?reference=opened', { method: 'POST', body, headers: { 'Content-Type': 'application/octet-stream' } });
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
  if (!file) return;
  if (/\.xdf$/i.test(file.name)) await tuneDefine.load(file);
  else await tuneOpen(file.name, await file.arrayBuffer());
});
document.querySelectorAll('input[name=tuneviewmode]').forEach((radio) => radio.addEventListener('change', () => tuneSetView(radio.value)));
$('tunetohex').addEventListener('click', () => {
  if (!tune.map) return;
  tuneSetView('hex');
  tuneHexView.show(tune.map.address);
});
$('tuneedit').addEventListener('click', () => { if (tune.map) tuneDefine.edit(tune.map); });
$('tunenotemore').addEventListener('click', () => tuneFoldNote(!$('tunenote').classList.contains('line-clamp-3')));
// A folded note that now fits, or no longer fits, its three lines.
new ResizeObserver(() => { if ($('tunenote').classList.contains('line-clamp-3')) tuneFoldNote(true); }).observe($('tunenote'));
$('tuneflag').addEventListener('change', () => tuneEdit(() => +$('tuneflag').checked));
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
$('tunepick').addEventListener('change', () => {
  const value = $('tunepick').value;
  const f = value.startsWith('f:') && tune.families.find((x) => x.id === value.slice(2));
  if (f) tuneShowFamily(f, tune.info.maps.filter((m) => tuneFolded(m) && tune.familyOf.get(m.id) === f));
  else tuneSelect(value);
});
for (const box of document.querySelectorAll('[data-tuneflat]')) box.addEventListener('change', () => tuneSetFlat(box.checked));
try { tuneSetFlat(localStorage.getItem('yotaflash.tune.flat') === '1'); } catch { /* a convenience only */ }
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
$('tunesmooth').addEventListener('click', tuneSmooth);
$('tuneundo').addEventListener('click', () => tuneStep(-1));
$('tuneredo').addEventListener('click', () => tuneStep(1));
$('tunesave').addEventListener('click', tuneSave);
$('tunesend').addEventListener('click', tuneSend);
document.addEventListener('pagechange', (e) => {
  if (e.detail !== 'tune') return;
  tuneDraw();
  tuneHexView.paint();
});
// Leaving with edits that were never saved or sent asks first.
window.addEventListener('beforeunload', (e) => { if (tune.dirty || tune.defs.edited) e.preventDefault(); });
