// Virtual ECU page: vehicle profiles (what sim:// and the listener present)
// and the listener for other tools, with its live capture. Uses app.js's
// TOKEN, $, api, toast, log, fmtBytes and transportValue.
(function () {
  let profiles = []; // {profile, builtin, identity, error}
  let stored = [];   // the image store: {sha256, calibration, module, size, source}
  let active = '';
  let selected = '';
  let dirty = false;
  let logSeq = 0;
  let polling = false;
  let running = false;
  const LOG_LINES = 4000;
  // Class strings are written out in full so the Tailwind build can find them.
  const KIND = {
    note: 'text-base-content/50', event: 'text-warning', tx: 'vlframe text-info/60', rx: 'vlframe text-success/60',
    req: 'text-info', ok: 'text-success', neg: 'text-error',
  };
  const onPage = () => !document.querySelector('[data-page=vecu]').hidden;
  const entryOf = (name) => profiles.find((e) => e.profile.name.toLowerCase() === (name || '').toLowerCase());

  async function getJSON(path) {
    const r = await fetch(path + (path.includes('?') ? '&' : '?') + 'token=' + TOKEN);
    return r.json();
  }

  async function post(path, body) {
    const r = await api(path, { method: 'POST', body: JSON.stringify(body || {}) });
    return r.json();
  }

  // ---- profiles --------------------------------------------------------------
  async function loadProfiles(pick) {
    let r;
    try {
      r = await getJSON('/api/vecu/profiles');
    } catch (e) {
      $('viderror').textContent = 'Could not list profiles: ' + e;
      $('viderror').hidden = false;
      return;
    }
    profiles = r.profiles || [];
    stored = r.stored || [];
    active = r.active;
    const sel = $('vprofile');
    const groups = [['Built in', profiles.filter((e) => e.builtin)], ['Saved', profiles.filter((e) => !e.builtin)]];
    sel.replaceChildren(...groups.filter(([, list]) => list.length).map(([label, list]) => {
      const g = document.createElement('optgroup');
      g.label = label;
      for (const e of list) {
        const o = document.createElement('option');
        o.value = e.profile.name;
        o.textContent = e.profile.name + (e.profile.name === active ? ' · in use' : '') + (e.error ? ' · unavailable' : '');
        g.appendChild(o);
      }
      return g;
    }));
    $('vcuws').replaceChildren(...(r.cuws || []).map((name) => Object.assign(document.createElement('option'), { value: name })));
    $('vpathhint').textContent = `CUW package folder: ${r.cuwDir}. Saved profiles: ${r.store}.`;
    $('vactive').textContent = 'sim:// · ' + active;
    $('simprofile').textContent = active;
    const note = [r.note, r.storeError ? 'Saved profiles are unreadable: ' + r.storeError : ''].filter(Boolean).join(' ');
    $('vnote').textContent = note;
    $('vnote').hidden = !note;
    select(entryOf(pick) ? pick : entryOf(selected) ? selected : active);
  }

  function select(name) {
    const e = entryOf(name) || profiles[0];
    if (!e) return;
    selected = e.profile.name;
    $('vprofile').value = selected;
    fillForm(e.profile);
    renderIdentity(e);
    updateButtons();
  }

  // style: 'mono' for IDs (wrapping at spaces), 'path' for file paths (wrapping anywhere), else text.
  const ROW = {
    mono: 'min-w-0 wrap-break-word font-mono text-xs leading-5',
    path: 'min-w-0 wrap-anywhere font-mono text-xs leading-5',
  };
  function row(list, label, value, style) {
    const dt = document.createElement('dt');
    dt.className = 'text-base-content/50';
    dt.textContent = label;
    const dd = document.createElement('dd');
    dd.className = ROW[style] || 'min-w-0 wrap-break-word';
    dd.textContent = value;
    list.append(dt, dd);
  }

  function moduleText(m) {
    const parts = [m.calibration || '(no calibration ID)'];
    if (m.cid) parts.push('CID ' + m.cid);
    if (m.cvn) parts.push('Simulated CVN ' + m.cvn);
    if (m.bytes) parts.push(fmtBytes(m.bytes));
    if (m.checksums) parts.push('checksums ' + m.checksums);
    return parts.join(' · ');
  }

  function renderIdentity(e) {
    const list = $('vidlist');
    list.replaceChildren();
    const p = e.profile;
    $('viderror').hidden = !e.error;
    $('viderror').textContent = e.error ? 'Not usable: ' + e.error : '';
    if (e.identity) {
      row(list, 'Engine', moduleText(e.identity.engine), 'mono');
      row(list, 'Source', e.identity.engine.source, 'path');
      if (e.identity.transmission) {
        row(list, 'Transmission', moduleText(e.identity.transmission), 'mono');
        row(list, 'Source', e.identity.transmission.source, 'path');
      }
    }
    row(list, 'VIN', p.vin || 'Not programmed', p.vin ? 'mono' : '');
    row(list, 'Hardware', p.hardware || '(empty)', 'mono');
    const modules = ['engine 0x700'];
    if (p.modules.tcm) modules.push('transmission 0x701');
    if (p.modules.gateway) modules.push('gateway 0x750 (AE 5F)');
    row(list, 'Modules', modules.join(', '));
    const codes = p.codes.bench ? 'the bench 04B82 capture'
      : [...(p.codes.engine || []), ...(p.codes.transmission || [])].join(' ') || 'none';
    row(list, 'Codes', codes);
    row(list, 'Writes', p.write ? 'play along, in memory' : 'refused at the arm');
    if (p.notes) row(list, 'Notes', p.notes);
  }

  function fillForm(p) {
    $('vpname').value = p.name;
    $('vpvin').value = p.vin || '';
    $('vphw').value = p.hardware || '';
    $('vpnotes').value = p.notes || '';
    $('vptcm').checked = !!p.modules.tcm;
    $('vpgw').checked = !!p.modules.gateway;
    $('vpwrite').checked = !!p.write;
    $('vpekind').value = p.engine.kind;
    $('vpepath').value = p.engine.path || '';
    $('vpeatt').value = p.engine.attachment || 'engine';
    fillImages('vpeimg', p.engine);
    $('vptkind').value = (p.tcm && p.tcm.kind) || 'synthetic';
    $('vptpath').value = (p.tcm && p.tcm.path) || '';
    $('vptatt').value = (p.tcm && p.tcm.attachment) || 'transmission';
    fillImages('vptimg', p.tcm || {});
    $('vpcodes').value = p.codes.bench ? 'bench' : (p.codes.engine || []).length + (p.codes.transmission || []).length ? 'list' : 'none';
    $('vpcodese').value = (p.codes.engine || []).join(' ');
    $('vpcodest').value = (p.codes.transmission || []).join(' ');
    $('vperror').hidden = true;
    dirty = false;
    updateForm();
  }

  const codeList = (s) => s.split(/[\s,;]+/).map((c) => c.trim().toUpperCase()).filter(Boolean);

  function formProfile() {
    const source = (kind, path, attachment, img) => {
      if (kind === 'synthetic') return { kind };
      if (kind === 'image') {
        const v = $(img).value;
        return v.startsWith('sha:') ? { kind, sha256: v.slice(4) } : { kind, calibration: v.slice(4) };
      }
      return kind === 'bin' ? { kind, path: path.trim() } : { kind, path: path.trim(), attachment };
    };
    const codes = $('vpcodes').value;
    return {
      name: $('vpname').value.trim(),
      vin: $('vpvin').value.trim().toUpperCase(),
      hardware: $('vphw').value.trim(),
      notes: $('vpnotes').value.trim(),
      modules: { tcm: $('vptcm').checked, gateway: $('vpgw').checked },
      engine: source($('vpekind').value, $('vpepath').value, $('vpeatt').value, 'vpeimg'),
      tcm: source($('vptkind').value, $('vptpath').value, $('vptatt').value, 'vptimg'),
      codes: codes === 'bench' ? { bench: true } : codes === 'list' ? { engine: codeList($('vpcodese').value), transmission: codeList($('vpcodest').value) } : {},
      write: $('vpwrite').checked,
    };
  }

  // fillImages lists the store for one module's select, plus the profile's
  // own calibration-based choice ("any stored <calibration>").
  function fillImages(id, src) {
    const sel = $(id);
    sel.replaceChildren();
    if (src && src.calibration) {
      const o = document.createElement('option');
      o.value = 'cal:' + src.calibration;
      o.textContent = 'any stored ' + src.calibration;
      sel.append(o);
    }
    for (const im of stored) {
      const o = document.createElement('option');
      o.value = 'sha:' + im.sha256;
      o.textContent = `${im.calibration || '?'} · ${im.module} · ${im.sha256.slice(0, 12)}…` + (im.source ? ` (${im.source})` : '');
      sel.append(o);
    }
    if (src && src.sha256) sel.value = 'sha:' + src.sha256;
    else if (src && src.calibration) sel.value = 'cal:' + src.calibration;
  }

  // An upload stores a CUW's attachments or a BIN and picks the stored image
  // for this module in the select.
  function wireUpload(button, file, sel, module) {
    $(button).addEventListener('click', () => $(file).click());
    $(file).addEventListener('change', async () => {
      const f = $(file).files[0];
      $(file).value = '';
      if (!f) return;
      $(button).disabled = true;
      try {
        const resp = await api('/api/vecu/image?name=' + encodeURIComponent(f.name), {
          method: 'POST', body: f, headers: { 'Content-Type': 'application/octet-stream' },
        });
        const r = await resp.json();
        if (!resp.ok) throw new Error(r.error || resp.status);
        stored = stored.concat((r.images || []).filter((im) => !stored.some((x) => x.sha256 === im.sha256)));
        fillImages(sel, {});
        const mine = (r.images || []).find((im) => im.module === module) || (r.images || [])[0];
        if (mine) $(sel).value = 'sha:' + mine.sha256;
      } catch (e) {
        $('vperror').textContent = 'Upload failed: ' + e;
        $('vperror').hidden = false;
      }
      $(button).disabled = false;
      updateForm();
    });
  }
  wireUpload('vpeupload', 'vpefile', 'vpeimg', 'engine');
  wireUpload('vptupload', 'vptfile', 'vptimg', 'transmission');

  // updateForm shows only the inputs the chosen sources and codes use.
  function updateForm() {
    for (const [kind, path, att, imgbox] of [['vpekind', 'vpepath', 'vpeatt', 'vpeimgbox'], ['vptkind', 'vptpath', 'vptatt', 'vptimgbox']]) {
      $(path).hidden = $(kind).value !== 'bin' && $(kind).value !== 'cuw';
      $(att).hidden = $(kind).value !== 'cuw';
      $(imgbox).hidden = $(kind).value !== 'image';
      $(path).placeholder = $(kind).value === 'cuw' ? 'T-0012-21 - 04B82.cuw or /path/to/update.cuw' : '/path/to/image.bin';
    }
    $('vptcmbox').disabled = !$('vptcm').checked;
    $('vptcmbox').classList.toggle('opacity-50', !$('vptcm').checked);
    $('vpcodelists').hidden = $('vpcodes').value !== 'list';
    updateButtons();
  }

  function updateButtons() {
    const e = entryOf(selected);
    const builtin = !e || e.builtin;
    const renamed = e && $('vpname').value.trim().toLowerCase() !== e.profile.name.toLowerCase();
    $('vpsave').textContent = builtin || renamed ? 'Save as new profile' : 'Save';
    $('vpsave').title = builtin && !renamed ? 'Built-in profiles stay as shipped: give the copy a new name first' : '';
    $('vpdelete').hidden = builtin;
    $('vuse').disabled = !e || !!e.error || running;
    $('vuse').title = running ? 'Stop the listener first: it presents the active profile' : e && e.error ? e.error : '';
    $('vuse').textContent = e && e.profile.name === active ? 'Reload for sim://' : 'Use for sim://';
  }

  async function save(ev) {
    ev.preventDefault();
    const e = entryOf(selected);
    const p = formProfile();
    const replace = e && !e.builtin && p.name.toLowerCase() !== e.profile.name.toLowerCase() ? e.profile.name : '';
    $('vpsave').disabled = true;
    try {
      const r = await post('/api/vecu/profile/save', { profile: p, replace });
      if (r.error) {
        $('vperror').textContent = r.error;
        $('vperror').hidden = false;
        return;
      }
      dirty = false;
      toast(`Saved ${p.name}`, 'success');
      if (r.note) log(r.note);
      await loadProfiles(p.name);
    } catch (err) {
      toast('Save failed: ' + err, 'error');
    } finally {
      $('vpsave').disabled = false;
    }
  }

  let deleteArmed = null;
  async function remove() {
    const e = entryOf(selected);
    if (!e || e.builtin) return;
    if (!deleteArmed) {
      $('vpdelete').textContent = 'Click again to delete';
      deleteArmed = setTimeout(() => { deleteArmed = null; $('vpdelete').textContent = 'Delete'; }, 3000);
      return;
    }
    clearTimeout(deleteArmed);
    deleteArmed = null;
    $('vpdelete').textContent = 'Delete';
    const r = await post('/api/vecu/profile/delete', { name: e.profile.name });
    if (r.error) { toast(r.error, 'error'); return; }
    toast(`Deleted ${e.profile.name}`);
    if (r.note) log(r.note);
    await loadProfiles(active);
  }

  async function use() {
    if (dirty) {
      toast('Save or revert the profile edits first; sim:// uses the saved profile', 'error');
      return;
    }
    $('vuse').disabled = true;
    try {
      const r = await post('/api/vecu/profile/activate', { name: selected });
      if (r.error) { toast(r.error, 'error'); return; }
      log(`sim:// now presents ${r.active} (${r.identity.engine.calibration})`);
      toast(`sim:// presents ${r.active}`, 'success');
      if (transportValue() === 'sim://') { // the identity card showed the previous vehicle
        clearIdentity();
      }
      await loadProfiles(r.active);
    } catch (err) {
      toast('Could not switch profiles: ' + err, 'error');
    } finally {
      updateButtons();
    }
  }

  // ---- listener --------------------------------------------------------------
  function badge(text, tone) {
    const b = document.createElement('span');
    b.className = { ok: 'badge badge-soft badge-success text-xs', warn: 'badge badge-soft badge-warning text-xs', off: 'badge badge-soft text-xs' }[tone];
    b.textContent = text;
    return b;
  }

  function showCarrierFields() {
    const adapter = $('vlmode').value === 'adapter';
    for (const id of ['vlbind', 'vlport']) $(id).closest('fieldset').hidden = adapter;
    for (const id of ['vltransport', 'vlmirror']) $(id).closest('fieldset').hidden = !adapter;
    $('vlbenchhint').hidden = !adapter;
    $('vlnethint').hidden = adapter;
  }

  function renderStatus(s) {
    running = !!s.running;
    if (running) {
      $('vlmode').value = s.mode;
      if (s.mode === 'adapter') {
        $('vltransport').value = s.addr;
        $('vlmirror').value = s.mirror || '';
      } else {
        $('vlbind').value = s.bind;
        $('vlport').value = s.port;
      }
      showCarrierFields();
    }
    $('vlstatus').textContent = running ? `listening · ${{adapter: 'bench adapter', slcan: 'SLCAN', j2534: 'J2534'}[s.mode]}` : 'stopped';
    $('vlstatus').className = running ? 'badge badge-soft badge-success text-xs' : 'badge badge-soft text-xs';
    $('vlstart').disabled = running || virtualOnly;
    $('vlstop').disabled = !running;
    $('vlcycle').disabled = !running;
    for (const id of ['vlmode', 'vlbind', 'vlport', 'vltransport', 'vlmirror']) $(id).disabled = running;
    $('vlerror').textContent = s.error || '';
    $('vlerror').hidden = !s.error;
    const targets = $('vltargets');
    targets.hidden = !running;
    if (running && s.mode === 'adapter') {
      targets.textContent = `Presenting ${s.profile} on ${s.addr}${s.mirror ? ' (receive mirror ' + s.mirror + ')' : ''}.`;
    } else if (running) {
      const head = document.createElement('div');
      head.className = 'text-base-content/60';
      head.textContent = `Listening on ${s.addr}, presenting ${s.profile}. Point the tool at ${s.mode === 'slcan' ? 'this SLCAN TCP address' : "this WiCAN J2534 host (the PassThru DLL's device address)"}:`;
      const list = document.createElement('div');
      list.className = 'mt-1 flex flex-wrap gap-x-4 gap-y-1 font-mono';
      list.append(...(s.targets || []).map((t) => Object.assign(document.createElement('span'), { textContent: t })));
      const self = document.createElement('div');
      self.className = 'mt-2 text-xs text-base-content/50';
      self.textContent = `From this computer, YotaFlash itself can connect as ${s.mode === 'slcan' ? 'tcp' : 'j2534'}://127.0.0.1:${s.port} (Network address in the device menu).`;
      targets.replaceChildren(head, list, self);
    }
    const state = $('vlstate');
    state.hidden = !s.bench;
    if (s.bench) {
      const b = s.bench;
      const items = s.mode === 'adapter' ? [] : [badge(`${b.connections} tool${b.connections === 1 ? '' : 's'} connected`, b.connections ? 'ok' : 'off')];
      if (b.gateway) items.push(badge(b.gatewayOpen ? 'gateway unlocked' : 'gateway locked', b.gatewayOpen ? 'ok' : 'off'));
      items.push(badge(`${b.handshakes} handshake${b.handshakes === 1 ? '' : 's'}`, b.handshakes >= 3 ? 'ok' : 'off'));
      if (b.latch) items.push(badge('abort latch set: power cycle', 'warn'));
      for (const c of b.cores || []) {
        let text = `${c.name}: ${c.session}`;
        if (c.unlocked) text += ', unlocked';
        if (c.loader) text += ` (${c.loader})`;
        if (c.blank) text += ', blank';
        items.push(badge(text, c.loader === 'written' ? 'ok' : c.loader || c.blank ? 'warn' : 'off'));
      }
      state.replaceChildren(...items);
    }
    updateButtons();
  }

  function lineText(l) {
    const prefix = l.kind === 'note' || l.kind === 'event' ? '# ' : '';
    return `(${l.t.toFixed(3)}) ${prefix}${l.text}`;
  }

  function appendLines(lines, skipped) {
    if (!lines.length && !skipped) return;
    const box = $('vllog');
    box.querySelector('[data-vlempty]')?.remove();
    const follow = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
    const frames = $('vlframes').checked;
    if (skipped) {
      const d = document.createElement('div');
      d.className = 'text-base-content/40';
      d.textContent = `… ${skipped} lines not shown (they are in the capture file)`;
      box.appendChild(d);
    }
    for (const l of lines) {
      const d = document.createElement('div');
      d.className = KIND[l.kind] || '';
      d.textContent = lineText(l);
      if (!frames && (l.kind === 'tx' || l.kind === 'rx')) d.hidden = true;
      box.appendChild(d);
    }
    while (box.childElementCount > LOG_LINES) box.firstElementChild.remove();
    if (follow) box.scrollTop = box.scrollHeight;
  }

  async function poll() {
    if (polling || document.hidden || !onPage()) return;
    polling = true;
    try {
      const [s, l] = await Promise.all([getJSON('/api/vecu/listener/status'), getJSON(`/api/vecu/listener/log?since=${logSeq}`)]);
      renderStatus(s);
      if (l.seq < logSeq) { // a new session restarted the numbering
        $('vllog').replaceChildren();
        logSeq = 0;
      } else {
        appendLines(l.lines || [], l.skipped || 0);
        logSeq = l.seq;
      }
    } catch { /* the activity log reports an unreachable server */ }
    polling = false;
  }

  async function start() {
    const mode = $('vlmode').value;
    const cfg = mode === 'adapter'
      ? { mode, transport: $('vltransport').value.trim(), mirror: $('vlmirror').value.trim() }
      : { mode, bind: $('vlbind').value.trim(), port: Number($('vlport').value) };
    $('vlstart').disabled = true;
    try {
      const r = await post('/api/vecu/listener/start', cfg);
      if (r.error) {
        toast('Listener not started: ' + r.error, 'error');
        $('vlstart').disabled = false;
        return;
      }
      $('vllog').replaceChildren();
      logSeq = 0;
      log(`Virtual ECU listener on ${r.addr} (${r.mode}), presenting ${r.profile}`);
      renderStatus(r);
      poll();
    } catch (err) {
      toast('Listener not started: ' + err, 'error');
      $('vlstart').disabled = false;
    }
  }

  async function stop() {
    const r = await post('/api/vecu/listener/stop');
    renderStatus(r);
    log('Virtual ECU listener stopped');
    poll();
  }

  async function powerCycle() {
    const r = await post('/api/vecu/listener/powercycle');
    if (r.error) { toast(r.error, 'error'); return; }
    renderStatus(r);
    toast('Virtual ECM power-cycled');
  }

  // ---- wiring ----------------------------------------------------------------
  $('vprofile').addEventListener('change', () => {
    if (dirty) toast('Unsaved edits to the previous profile were dropped');
    select($('vprofile').value);
  });
  $('vform').addEventListener('input', () => { dirty = true; updateForm(); });
  $('vform').addEventListener('change', () => { dirty = true; updateForm(); });
  $('vform').addEventListener('submit', save);
  $('vprevert').addEventListener('click', () => select(selected));
  $('vpdelete').addEventListener('click', remove);
  $('vuse').addEventListener('click', use);
  $('vlstart').addEventListener('click', start);
  $('vlstop').addEventListener('click', stop);
  $('vlcycle').addEventListener('click', powerCycle);
  $('vlmode').addEventListener('change', () => {
    showCarrierFields();
    if ($('vlmode').value === 'adapter') return;
    const defaults = { j2534: '6809', slcan: '3333' };
    if (Object.values(defaults).includes($('vlport').value)) $('vlport').value = defaults[$('vlmode').value];
  });
  $('vlframes').addEventListener('change', () => {
    for (const d of $('vllog').querySelectorAll('.vlframe')) d.hidden = !$('vlframes').checked;
  });
  $('vlclear').addEventListener('click', () => $('vllog').replaceChildren());
  $('vldownload').href = `/api/vecu/listener/download?token=${TOKEN}`;
  $('vldownload').setAttribute('download', '');
  document.addEventListener('pagechange', (e) => { if (e.detail === 'vecu') { loadProfiles(); poll(); } });
  setInterval(poll, 700);
  updateForm();
  loadProfiles();
  if (onPage()) poll();
})();
