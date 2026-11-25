// Definitions for the tune page: a side panel that maps a new area or edits
// an item's name, units, scaling and layout, and XDF files: download the
// working definition, load a custom one for the open image, or apply and
// download the calibration's built-in one. Shares tune.js's state and helpers
// and tunehex.js's tuneHexView.

const tuneDefine = (() => {
  const TYPES = { u8: [8, false], i8: [8, true], u16: [16, false], i16: [16, true], u32: [32, false], i32: [32, true], f32: [32, false, true] };
  const TYPE_NAMES = { u8: '8-bit', i8: '8-bit signed', u16: '16-bit', i16: '16-bit signed', u32: '32-bit', i32: '32-bit signed', f32: '32-bit float' };
  const typeOf = (f) => `${f.float ? 'f' : f.signed ? 'i' : 'u'}${f.bits}`;
  const form = $('tunedefineform');
  const inputs = {};
  let editing = null; // the item being edited, or null while mapping a new area
  let locked = false; // its layout cannot be changed here: planes, or column order

  // ---- the form ---------------------------------------------------------------------

  function group(title, key) {
    const box = document.createElement('div');
    box.className = 'grid grid-cols-2 gap-2';
    box.dataset.group = key;
    const head = document.createElement('div');
    head.className = 'col-span-2 text-xs font-semibold text-base-content/80';
    head.textContent = title;
    box.append(head);
    form.append(box);
    return box;
  }
  function field(box, key, label, el, wide) {
    const wrap = document.createElement('label');
    wrap.className = `flex flex-col gap-0.5 text-[0.7rem] text-base-content/60${wide ? ' col-span-2' : ''}`;
    el.id = `tunedef-${key}`;
    wrap.append(label, el);
    box.append(wrap);
    inputs[key] = el;
  }
  const text = (placeholder = '', mono = false) => Object.assign(document.createElement('input'),
    { type: 'text', className: `input input-xs w-full${mono ? ' font-mono' : ''}`, placeholder, spellcheck: false });
  const number = (placeholder = '') => Object.assign(document.createElement('input'),
    { type: 'number', step: 'any', className: 'input input-xs w-full font-mono', placeholder });
  const choice = (options) => {
    const el = document.createElement('select');
    el.className = 'select select-xs w-full';
    el.append(...options.map(([value, label]) => new Option(label, value)));
    return el;
  };
  const types = () => choice(Object.keys(TYPES).map((t) => [t, TYPE_NAMES[t]]));

  let box = group('Item', 'item');
  field(box, 'name', 'Name', text('Idle target'), true);
  field(box, 'kind', 'Kind', choice([['table', 'Table'], ['value', 'Single value'], ['flag', 'On/off flag']]));
  field(box, 'category', 'Category', text('Idle'));
  field(box, 'note', 'Note', Object.assign(document.createElement('textarea'), { className: 'textarea textarea-xs w-full', rows: 2 }), true);

  box = group('Values', 'data');
  field(box, 'daddr', 'Address', text('0x000000', true));
  field(box, 'dtype', 'Stored as', types());
  field(box, 'order', 'Byte order', choice([['little', 'Little-endian'], ['big', 'Big-endian']]));
  field(box, 'mask', 'Bit mask', text('0x01', true));
  field(box, 'cols', 'Columns', number());
  field(box, 'rows', 'Rows', number());
  field(box, 'rowstride', 'Bytes from one row to the next', number('packed'), true);
  field(box, 'dscale', 'Scale', number('1'));
  field(box, 'dadd', 'Offset', number('0'));
  field(box, 'dunit', 'Unit', text('rpm'));
  field(box, 'ddigits', 'Decimals', number('0'));
  field(box, 'dname', 'Measures', text('Engine speed'), true);

  for (const [p, title] of [['x', 'Columns (X axis)'], ['y', 'Rows (Y axis)']]) {
    box = group(title, p);
    field(box, `${p}src`, 'Breakpoints', choice([['index', 'Index numbers'], ['image', 'Stored in the image'], ['labels', 'Fixed labels from the XDF']]), true);
    field(box, `${p}addr`, 'Address', text('0x000000', true));
    field(box, `${p}type`, 'Stored as', types());
    field(box, `${p}stride`, 'Bytes apart', number('packed'));
    field(box, `${p}scale`, 'Scale', number('1'));
    field(box, `${p}add`, 'Offset', number('0'));
    field(box, `${p}digits`, 'Decimals', number('0'));
    field(box, `${p}unit`, 'Unit', text('°C'));
    field(box, `${p}name`, 'Measures', text('Coolant temperature'));
  }

  const show = (key, on) => { inputs[key].parentElement.hidden = !on; };

  // sync shows the fields the chosen kind and axis sources use, then previews.
  function sync() {
    const kind = inputs.kind.value;
    const table = kind === 'table';
    for (const key of ['cols', 'rows', 'rowstride']) show(key, table);
    show('mask', kind === 'flag');
    for (const key of ['dscale', 'dadd', 'dunit', 'ddigits', 'dname']) show(key, kind !== 'flag');
    for (const p of ['x', 'y']) {
      form.querySelector(`[data-group="${p}"]`).hidden = !table || (p === 'y' && !(parseFloat(inputs.rows.value) > 1));
      for (const key of ['addr', 'type', 'stride', 'scale', 'add']) show(p + key, inputs[`${p}src`].value === 'image');
    }
    for (const key of ['kind', 'daddr', 'dtype', 'order', 'cols', 'rows', 'rowstride', 'xsrc', 'xaddr', 'xtype', 'xstride', 'ysrc', 'yaddr', 'ytype', 'ystride']) {
      inputs[key].disabled = locked;
    }
    const r = read();
    $('tunedefineerror').hidden = !r.error;
    $('tunedefineerror').textContent = r.error || '';
    $('tunedefinesave').disabled = !!r.error;
    tuneHexView.setDraft(r.item && !locked ? tuneRegions(r.item) : null);
  }

  function fill(m) {
    const format = (p, f) => {
      inputs[`${p}scale`].value = f.scale === 1 ? '' : f.scale;
      inputs[`${p}add`].value = f.add || '';
      inputs[`${p}digits`].value = f.digits || '';
      inputs[`${p}unit`].value = f.unit || '';
      inputs[`${p}name`].value = f.name || '';
    };
    inputs.name.value = m.name || '';
    inputs.kind.value = m.kind;
    inputs.category.value = m.category || '';
    inputs.note.value = m.note || '';
    inputs.daddr.value = tuneHex(m.data.offset);
    inputs.dtype.value = typeOf(m.data);
    inputs.order.value = m.data.big ? 'big' : 'little';
    inputs.mask.value = `0x${(m.mask || 1).toString(16).toUpperCase()}`;
    inputs.cols.value = m.x.count;
    inputs.rows.value = m.y.count;
    inputs.rowstride.value = m.data.rowStride === m.x.count * m.data.colStride ? '' : m.data.rowStride;
    format('d', m.data);
    for (const p of ['x', 'y']) {
      const a = m[p];
      const index = !!a.labels && a.labels.every((v, i) => v === i);
      inputs[`${p}src`].options[2].hidden = !a.labels || index;
      inputs[`${p}src`].value = !a.labels ? 'image' : index ? 'index' : 'labels';
      inputs[`${p}addr`].value = a.labels ? '' : tuneHex(a.offset);
      inputs[`${p}type`].value = typeOf(a);
      inputs[`${p}stride`].value = a.labels || a.stride === a.bits / 8 ? '' : a.stride;
      format(p, a);
    }
  }

  // read builds the item the form describes. With an error the item is still
  // returned when its layout is usable, so the hex view can outline it.
  function read() {
    const num = (key, fallback) => {
      const v = parseFloat(inputs[key].value);
      return Number.isFinite(v) ? v : fallback;
    };
    const whole = (key, fallback) => Math.round(num(key, fallback));
    const address = (key) => {
      const t = inputs[key].value.trim().replace(/^0x/i, '');
      return /^[0-9a-f]+$/i.test(t) ? parseInt(t, 16) : NaN;
    };
    const format = (p) => {
      const [bits, signed, float = false] = TYPES[inputs[`${p}type`].value];
      return {
        bits, signed, float, big: bits > 8 && inputs.order.value === 'big',
        scale: num(`${p}scale`, 1), add: num(`${p}add`, 0), digits: Math.max(0, Math.min(6, whole(`${p}digits`, 0))),
        unit: inputs[`${p}unit`].value.trim(), name: inputs[`${p}name`].value.trim(),
      };
    };
    const shown = (f) => ({ scale: f.scale, add: f.add, digits: f.digits, unit: f.unit, name: f.name });

    const kind = inputs.kind.value;
    const item = {
      ...(editing ? structuredClone(editing) : { id: '', origin: 'user' }),
      kind, name: inputs.name.value.trim(), note: inputs.note.value.trim(), category: inputs.category.value.trim(),
    };
    const data = format('d');
    if (!data.scale) return { error: 'The scale cannot be zero.' };
    delete item.mask;
    if (kind === 'flag') {
      if (data.float) return { error: 'Flags require an integer data type.' };
      const mask = address('mask');
      const top = 2 ** data.bits - 1;
      if (!(mask >= 1 && mask <= top)) return { error: `The bit mask is a hex number from 1 to ${top.toString(16).toUpperCase()}.` };
      item.mask = mask;
      Object.assign(data, { signed: false, scale: 1, add: 0, digits: 0, unit: '', name: '' });
    }
    const named = (out) => (item.name ? out : { ...out, error: 'Give it a name.' });

    if (locked) {
      Object.assign(item.data, shown(data));
      for (const p of ['x', 'y']) {
        const f = shown(format(p));
        if (item[p].labels) Object.assign(f, { scale: 1, add: 0 });
        else if (!f.scale) return { error: 'The scale cannot be zero.' };
        Object.assign(item[p], f);
      }
      return named({ item });
    }

    const size = data.bits / 8;
    const cols = kind === 'table' ? whole('cols', 0) : 1;
    const rows = kind === 'table' ? whole('rows', 0) : 1;
    if (!(cols >= 1 && cols <= 512 && rows >= 1 && rows <= 512)) return { error: 'Columns and rows are each 1 to 512.' };
    const offset = address('daddr');
    if (Number.isNaN(offset)) return { error: 'The address is a hex number, like 0x022E26.' };
    const rowStride = whole('rowstride', 0) || cols * size;
    if (rowStride < cols * size) return { error: `A row of ${cols} takes ${cols * size} bytes, so rows cannot be closer than that.` };
    item.data = { offset, colStride: size, rowStride, planeStride: 0, ...data };
    delete item.z;

    for (const [p, count] of [['x', cols], ['y', rows]]) {
      const old = editing && editing[p];
      const f = format(p);
      const stored = kind === 'table' && (p === 'x' || rows > 1) && inputs[`${p}src`].value === 'image';
      if (stored) {
        const at = address(`${p}addr`);
        if (Number.isNaN(at)) return { error: 'An axis stored in the image needs a hex address.' };
        if (!f.scale) return { error: 'The scale cannot be zero.' };
        const stride = whole(`${p}stride`, 0) || f.bits / 8;
        if (stride < f.bits / 8) return { error: 'Axis values cannot be closer together than their own size.' };
        item[p] = { offset: at, stride, count, ...f };
      } else {
        const keep = inputs[`${p}src`].value === 'labels' && old && old.labels && old.labels.length === count;
        const labels = keep ? old.labels : Array.from({ length: count }, (_, i) => i);
        item[p] = { offset: 0, stride: 0, count, labels, ...f, bits: 16, signed: true, big: false, scale: 1, add: 0 };
      }
    }
    if (!tuneFits(item)) return { error: `Part of it lies outside the image, which ends at ${tuneHex(tune.buf.length)}.` };
    // A table keeps its output shift, and a found map its header, while its layout is untouched.
    const same = editing && kind === 'table' && editing.data.offset === offset && editing.data.bits === data.bits
      && editing.x.count === cols && editing.y.count === rows && editing.data.rowStride === rowStride;
    if (!same) delete item.shift;
    if (!same || !editing.end) {
      delete item.end;
      item.address = offset;
    }
    return named({ item });
  }

  // ---- opening and saving the panel ----------------------------------------------

  function open(title, hint) {
    $('tunedefine').hidden = false;
    $('tunedefinetitle').textContent = title;
    $('tunedefinehint').textContent = hint;
    sync();
  }

  function close() {
    editing = null;
    locked = false;
    $('tunedefine').hidden = true;
    tuneHexView.setDraft(null);
  }

  // create maps the selected bytes ({ start, length }) as a new item.
  function create(sel) {
    editing = null;
    locked = false;
    const words = Math.floor(sel.length / 2);
    const cols = words <= 40 ? Math.max(1, words) : 16;
    const rows = words <= 40 ? 1 : Math.min(512, Math.floor(words / 16));
    const raw = { scale: 1, add: 0, digits: 0, unit: '', name: '' };
    const index = (count) => ({ offset: 0, stride: 0, count, labels: Array.from({ length: count }, (_, i) => i), bits: 16, signed: true, ...raw });
    const byte = sel.length === 1;
    fill({
      kind: sel.length <= 2 ? 'value' : 'table', name: '', note: '', category: '',
      data: { offset: sel.start, colStride: 2, rowStride: 2 * cols, planeStride: 0, bits: byte ? 8 : 16, signed: !byte, ...raw },
      x: index(cols), y: index(rows),
    });
    $('tunedefinedelete').hidden = true;
    open('Map a new area', 'Say what these bytes hold. The hex view outlines the area as you type.');
    inputs.name.focus();
  }

  function edit(m) {
    editing = m;
    locked = !!m.z || m.data.colStride !== m.data.bits / 8;
    fill(m);
    $('tunedefinedelete').hidden = false;
    const shift = m.shift
      ? ` Its lookup shifts the result right by ${m.shift}, so the scale applies to the cells divided by ${2 ** m.shift}${locked ? '' : '; a new layout drops the shift'}.`
      : '';
    open(`Edit ${m.name}`, (locked
      ? 'This item\'s layout is fixed here (it has planes or is stored column by column). Its names, units and scaling can change.'
      : 'Changes apply when you save. Download the XDF to keep them.') + shift);
  }

  function save() {
    const { item, error } = read();
    if (error) return;
    const maps = tune.info.maps.slice();
    if (editing) {
      item.origin = 'user';
      delete item.confidence;
      maps[maps.indexOf(editing)] = item;
    } else {
      item.id = `u${tune.nextId++}`;
      maps.push(item);
    }
    tune.defs.edited = true;
    log(`tune: ${editing ? 'redefined' : 'mapped'} ${item.name} at ${tuneHex(item.data.offset)}`);
    close();
    tuneSetMaps(maps, item.id);
    tuneSetView('maps');
  }

  function remove() {
    if (!editing) return;
    const m = editing;
    tune.removed.add(m.id);
    tune.defs.edited = true;
    log(`tune: removed ${m.name} from the definition`);
    close();
    tuneSetMaps(tune.info.maps.filter((x) => x !== m));
  }

  // ---- XDF files ----------------------------------------------------------------------

  async function failure(res) {
    const problem = await res.json().catch(() => ({}));
    return new Error(problem.error || `the server answered ${res.status}`);
  }

  // download saves the working definition, every item of it, as an XDF.
  async function download() {
    $('tunedefs').open = false;
    const calibration = (tune.info.calibration || '').replace(/[^A-Za-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || 'definition';
    const profile = tune.info.profile;
    const body = {
      title: [calibration, profile && profile.name].filter(Boolean).join(' · '),
      description: `Written by YotaFlash for ${tune.name}. Addresses are for this calibration only.`,
      size: tune.buf.length,
      maps: tune.info.maps,
    };
    try {
      const res = await api('/api/tune/xdf/export', { method: 'POST', body: JSON.stringify(body) });
      if (!res.ok) throw await failure(res);
      const a = document.createElement('a');
      a.href = URL.createObjectURL(new Blob([await res.arrayBuffer()], { type: 'application/xml' }));
      a.download = `${calibration}.xdf`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 10000);
      tune.defs.edited = false;
      tuneUpdateBar();
      log(`tune: saved ${a.download} with ${body.maps.length} items`);
      toast(`Saved ${a.download} · ${body.maps.length} items`, 'success');
    } catch (e) {
      log('tune: XDF download failed: ' + e.message);
      toast('Could not write the XDF: ' + e.message, 'error');
    }
  }

  // apply replaces the definition with a definition file's items: a loaded
  // XDF, or the built-in one. Maps found in the image and items mapped here
  // stay listed where the file does not cover them. It returns the items that
  // fit and the custom items the file replaced, and changes nothing when no
  // item fits.
  function apply(def, name, builtin) {
    const fits = def.maps.filter(tuneFits);
    if (!fits.length) return { fits, replaced: [] };
    const load = tune.nextId++;
    fits.forEach((m, i) => { m.id = `x${load}-${i}`; });
    const covered = new Uint8Array(tune.buf.length);
    const values = (m) => tuneRegions(m).filter(([, , role]) => role === TUNE_DATA);
    for (const m of fits) {
      for (const [start, length] of values(m)) covered.fill(1, start, start + length);
    }
    const free = (m) => values(m).every(([start, length]) => !covered.subarray(start, start + length).includes(1));
    const listed = tune.info.maps.filter((m) => m.origin !== 'xdf');
    // Base maps an earlier file covered come back unless the user removed them.
    const back = tune.base.filter((b) => !tune.removed.has(b.id) && !tune.info.maps.some((m) => m.id === b.id));
    const rest = [...listed, ...structuredClone(back)].filter(free).sort((a, b) => a.address - b.address);
    // Items mapped or redefined here give way where the file covers their values.
    const replaced = listed.filter((m) => m.origin === 'user' && !free(m));
    // An earlier file's items are gone, and with them their removals.
    tune.removed = new Set([...tune.removed].filter((id) => tune.base.some((b) => b.id === id)));
    tune.defs.file = name;
    tune.defs.builtin = builtin;
    tune.defs.edited = tune.defs.edited && (rest.some((m) => m.origin === 'user') || tune.removed.size > 0);
    tuneSetMaps([...fits, ...rest], fits[0].id);
    for (const warning of def.warnings || []) log(`tune: ${name}: ${warning}`);
    if (replaced.length) log(`tune: ${name} replaced ${replaced.length} custom item${replaced.length === 1 ? '' : 's'}: ${replaced.map((m) => m.name).join(', ')}`);
    return { fits, replaced };
  }

  const replacedNote = (replaced) => (replaced.length ? `${replaced.length} custom item${replaced.length === 1 ? '' : 's'} replaced` : '');

  // mismatch says why the open image does not have a definition's layout, by
  // the check the server runs before it applies a built-in XDF
  // (internal/tune/builtin.go): the image is the size of the file's region, and
  // every table whose X axis is stored in 16 bits has its dims header just
  // before X. Only the items inside the image are checked; '' when they pass
  // or none has a header to check.
  function mismatch(def, name) {
    const size = (n) => (n > 0 && n % 65536 === 0 ? `${n / 1048576} MiB` : `${n} bytes`);
    if (def.size && def.size !== tune.buf.length) return `${name} is for ${size(def.size)} images; this one is ${size(tune.buf.length)}`;
    const before = (x, words) => tune.dv.getUint16(x.offset - 2 * words, !x.big);
    let headers = 0;
    let differ = 0;
    for (const m of def.maps) {
      const x = m.x;
      if (x.labels || x.bits !== 16 || !tuneFits(m)) continue;
      headers++;
      const ok = x.offset >= 8 && (m.y.labels
        ? before(x, 2) === x.count // [n][shift] X
        : [2, 3, 4].some((words) => before(x, words) === x.count && before(x, words - 1) === m.y.count)); // [nx][ny], [nx][ny][shift], [nx][ny][nz][shift] X
      if (!ok) differ++;
    }
    return differ ? `${differ} of ${headers} table headers differ from ${name}` : '';
  }

  // load replaces the definition with an XDF's items. A file for another
  // build or size still loads, and the toast and the log say so.
  async function load(file) {
    $('tunedefs').open = false;
    if (!tune.buf) {
      toast('Open the BIN first, then load its XDF');
      return;
    }
    let def;
    try {
      const res = await api('/api/tune/xdf/import', { method: 'POST', body: await file.arrayBuffer(), headers: { 'Content-Type': 'application/xml' } });
      if (!res.ok) throw await failure(res);
      def = await res.json();
    } catch (e) {
      log(`tune: could not read ${file.name}: ${e.message}`);
      toast(`Could not read ${file.name}: ${e.message}`, 'error');
      return;
    }
    const problem = mismatch(def, file.name);
    const { fits, replaced } = apply(def, file.name, false);
    if (!fits.length) {
      toast(`${file.name} has no items inside this image${problem ? ` · ${problem}` : ''}`, 'error');
      return;
    }
    const outside = def.maps.length - fits.length;
    const notes = [problem, outside ? `${outside} outside this image left out` : '', replacedNote(replaced),
      (def.warnings || []).length ? `${def.warnings.length} notes in the log` : ''].filter(Boolean);
    log(`tune: loaded ${fits.length} items from ${file.name}${problem ? `; ${problem}` : ''}`);
    toast(`Loaded ${fits.length} items from ${file.name}${notes.length ? ' · ' + notes.join(' · ') : ''}`, problem || outside || replaced.length ? 'info' : 'success');
  }

  // applyBuiltin puts the calibration's built-in definition in place, as Load
  // XDF does with a file. The server sends it only for an image that passed
  // the file's layout check.
  function applyBuiltin() {
    $('tunedefs').open = false;
    const builtin = tune.info && tune.info.builtin;
    if (!builtin || !builtin.applies) return;
    close();
    const { fits, replaced } = apply(structuredClone(builtin.definition), builtin.file, true);
    log(`tune: applied the built-in definition ${builtin.file}, ${fits.length} items`);
    toast(`Built-in definition ${builtin.file} · ${fits.length} items${replaced.length ? ' · ' + replacedNote(replaced) : ''}`, replaced.length ? 'info' : 'success');
  }

  // downloadBuiltin saves the built-in XDF as shipped, for TunerPro.
  async function downloadBuiltin() {
    $('tunedefs').open = false;
    const builtin = tune.info && tune.info.builtin;
    if (!builtin || !builtin.applies) return;
    try {
      const res = await fetch(`/api/tune/xdf/builtin?file=${encodeURIComponent(builtin.file)}&token=${TOKEN}`);
      if (!res.ok) throw await failure(res);
      const a = document.createElement('a');
      a.href = URL.createObjectURL(await res.blob());
      a.download = builtin.file;
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 10000);
      log(`tune: saved the built-in ${builtin.file}`);
      toast(`Saved ${builtin.file}`, 'success');
    } catch (e) {
      log('tune: built-in XDF download failed: ' + e.message);
      toast('Could not download the built-in XDF: ' + e.message, 'error');
    }
  }

  // reset drops the built-in or a loaded XDF and every definition edit.
  function reset() {
    $('tunedefs').open = false;
    close();
    tune.defs = { file: '', builtin: false, edited: false };
    tune.removed = new Set();
    tuneSetMaps(structuredClone(tune.base));
    toast(tune.info.profile ? 'Definitions are back to the model base' : 'Definitions are back to the maps found in the image');
  }

  // ---- wiring ---------------------------------------------------------------------------

  form.addEventListener('input', sync);
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    save();
  });
  $('tunedefinesave').addEventListener('click', save);
  $('tunedefinedelete').addEventListener('click', remove);
  $('tunedefineclose').addEventListener('click', close);
  $('tunexdfsave').addEventListener('click', download);
  $('tunexdffile').addEventListener('change', async () => {
    const file = $('tunexdffile').files[0];
    $('tunexdffile').value = ''; // choosing the same file again reloads it
    if (file) await load(file);
  });
  $('tunedefsreset').addEventListener('click', reset);
  $('tunedefsbuiltin').addEventListener('click', applyBuiltin);
  $('tunexdfbuiltin').addEventListener('click', downloadBuiltin);
  $('tunedefsnew').addEventListener('click', () => {
    $('tunedefs').open = false;
    tuneSetView('hex');
    const sel = tuneHexView.selection();
    if (sel) create(sel);
    else toast('Select the bytes in the hex view, then choose Map selection');
  });
  document.addEventListener('click', (e) => {
    if ($('tunedefs').open && !$('tunedefs').contains(e.target)) $('tunedefs').open = false;
  });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape') $('tunedefs').open = false; });

  return { create, edit, close, load, applyBuiltin };
})();
