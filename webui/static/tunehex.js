// Hex view for the tune page: every byte of the image, 16 to a row. Bytes
// that belong to a known item are tinted by their role, edited bytes are
// marked, and a selection can be mapped as a new item (tunedefs.js). Only the
// rows in view exist in the page, so a 2 MiB image scrolls like a short one.
// Shares tune.js's state and helpers.

const tuneHexView = (() => {
  const ROW = 20; // px: the height of .hx-row
  const COLS = 16;
  const HEX = Array.from({ length: 256 }, (_, i) => i.toString(16).toUpperCase().padStart(2, '0'));
  const TEXT = Array.from({ length: 256 }, (_, i) => {
    if (i < 0x20 || i > 0x7e) return '.';
    return { '<': '&lt;', '>': '&gt;', '&': '&amp;' }[String.fromCharCode(i)] || String.fromCharCode(i);
  });
  const ROLE = ['', ' hx-head', ' hx-axis', ' hx-data'];
  const ROLE_NAME = ['', 'header', 'axis', 'values'];
  const box = $('tunehex');
  let sel = null;   // { a, b }: the anchor and the end of the selected bytes
  let draft = null; // the bytes of the area being mapped: Map of offset -> role
  let frame = 0;

  function render() {
    if (!tune.buf || $('tunehexview').hidden) return;
    const n = tune.buf.length;
    const total = Math.ceil(n / COLS);
    $('tunehexsize').style.height = `${total * ROW}px`;
    const first = Math.max(0, Math.floor(box.scrollTop / ROW) - 4);
    const last = Math.min(total, first + Math.ceil(box.clientHeight / ROW) + 8);
    const lo = sel ? Math.min(sel.a, sel.b) : -1;
    const hi = sel ? Math.max(sel.a, sel.b) : -1;
    const current = tune.map ? tune.info.maps.indexOf(tune.map) + 1 : 0;
    let html = '';
    for (let r = first; r < last; r++) {
      let bytes = '';
      let text = '';
      for (let i = 0; i < COLS; i++) {
        const o = r * COLS + i;
        if (o >= n) break;
        const v = tune.buf[o];
        let cls = i === 8 ? 'hx hx-gap' : 'hx';
        const own = tune.owner[o];
        if (own) cls += ROLE[tune.role[o]] + (own === current ? ' hx-cur' : '');
        if (draft && draft.has(o)) cls += ' hx-draft';
        if (v !== tune.orig[o]) cls += ' hx-chg';
        if (o >= lo && o <= hi) cls += ' hx-sel';
        bytes += `<span class="${cls}" data-o="${o}">${HEX[v]}</span>`;
        text += TEXT[v];
      }
      html += `<div class="hx-row"><span class="hx-off">${(r * COLS).toString(16).toUpperCase().padStart(6, '0')}</span>${bytes}<span class="hx-txt">${text}</span></div>`;
    }
    const rows = $('tunehexrows');
    rows.style.transform = `translateY(${first * ROW}px)`;
    rows.innerHTML = html; // only hex digits and escaped ASCII
  }

  function paint() {
    cancelAnimationFrame(frame);
    frame = requestAnimationFrame(render);
  }

  // selection is the selected bytes as { start, length }, or null.
  function selection() {
    return sel && { start: Math.min(sel.a, sel.b), length: Math.abs(sel.a - sel.b) + 1 };
  }

  function status() {
    const s = selection();
    const open = $('tunehexopen');
    $('tunehexmap').disabled = !s;
    open.hidden = true;
    if (!s) {
      $('tunehexsel').textContent = tune.buf ? 'Nothing selected' : '';
      return;
    }
    const n = tune.buf.length;
    const o = s.start;
    const parts = [s.length > 1 ? `${tuneHex(o)}–${tuneHex(o + s.length - 1)} · ${s.length} bytes` : tuneHex(o)];
    parts.push(`u8 ${tune.dv.getUint8(o)}`);
    if (o + 2 <= n) parts.push(`i16 ${tune.dv.getInt16(o, true)}`, `u16 ${tune.dv.getUint16(o, true)}`);
    if (o + 4 <= n) parts.push(`i32 ${tune.dv.getInt32(o, true)}`);
    const m = tune.owner[o] ? tune.info.maps[tune.owner[o] - 1] : null;
    if (m) {
      parts.push(`${ROLE_NAME[tune.role[o]]} of ${m.name}`);
      open.hidden = false;
      open.textContent = `Open ${m.name}`;
      open.dataset.id = m.id;
    }
    $('tunehexsel').textContent = parts.join(' · ');
  }

  function select(a, b) {
    const clamp = (o) => Math.max(0, Math.min(tune.buf.length - 1, o));
    sel = { a: clamp(a), b: clamp(b) };
    status();
    paint();
  }

  // reveal scrolls a byte into view, a third of the way down when it was out of sight.
  function reveal(o) {
    const y = Math.floor(o / COLS) * ROW;
    if (y < box.scrollTop || y + ROW > box.scrollTop + box.clientHeight) box.scrollTop = Math.max(0, y - box.clientHeight / 3);
  }

  // show selects `length` bytes at an address and scrolls to them.
  function show(o, length = 1) {
    if (!tune.buf) return;
    select(o, o + length - 1);
    reveal(sel.a);
  }

  // setDraft outlines the byte runs ([start, length, role]) of an area being mapped.
  function setDraft(regions) {
    draft = null;
    if (regions) {
      draft = new Map();
      for (const [start, length, role] of regions) {
        for (let o = Math.max(0, start); o < start + length && draft.size < 65536; o++) draft.set(o, role);
      }
    }
    paint();
  }

  function reset() {
    sel = null;
    draft = null;
    box.scrollTop = 0;
    status();
    paint();
  }

  let dragging = false;
  box.addEventListener('pointerdown', (e) => {
    const cell = e.target.closest('[data-o]');
    if (!cell || e.button !== 0) return;
    dragging = true;
    const o = +cell.dataset.o;
    select(e.shiftKey && sel ? sel.a : o, o);
    box.focus({ preventScroll: true });
    e.preventDefault();
  });
  box.addEventListener('pointerover', (e) => {
    const cell = e.target.closest('[data-o]');
    if (dragging && cell && sel) select(sel.a, +cell.dataset.o);
  });
  window.addEventListener('pointerup', () => { dragging = false; });
  box.addEventListener('scroll', paint, { passive: true });
  new ResizeObserver(paint).observe(box);

  box.addEventListener('keydown', (e) => {
    if (!tune.buf) return;
    const page = Math.max(1, Math.floor(box.clientHeight / ROW) - 1) * COLS;
    const move = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -COLS, ArrowDown: COLS, PageUp: -page, PageDown: page }[e.key];
    if (move) {
      const at = sel ? sel.b : Math.floor(box.scrollTop / ROW) * COLS;
      const to = sel ? at + move : at;
      select(e.shiftKey && sel ? sel.a : to, to);
      reveal(sel.b);
    } else if (e.key === 'Escape') {
      sel = null;
      status();
      paint();
    } else {
      return;
    }
    e.preventDefault();
  });

  $('tunehexgoto').addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || !tune.buf) return;
    const text = $('tunehexgoto').value.trim().replace(/^0x/i, '');
    const o = /^[0-9a-f]+$/i.test(text) ? parseInt(text, 16) : NaN;
    if (Number.isNaN(o) || o >= tune.buf.length) {
      toast(`Enter a hex address below ${tuneHex(tune.buf.length)}`);
      return;
    }
    show(o);
    box.focus({ preventScroll: true });
  });
  $('tunehexopen').addEventListener('click', () => {
    tuneSelect($('tunehexopen').dataset.id);
    tuneSetView('maps');
  });
  $('tunehexmap').addEventListener('click', () => {
    const s = selection();
    if (s) tuneDefine.create(s);
  });

  return { paint, show, selection, setDraft, reset };
})();
