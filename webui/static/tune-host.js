// TunerBro owns the edit session. YotaFlash owns its definitions, CUW
// packages, checksum finalization and the checked Read & Write handoff.
const openInTune = (() => {
  const page = document.querySelector('main[data-page="tune"]');
  const mount = $('tune-editor');
  let mounted, dirty = false;
  async function post(path, body, signal) {
    const response = await api('/api/tune/' + path, {
      method: 'POST', body, signal, headers: { 'Content-Type': 'application/octet-stream' },
    });
    if (!response.ok) {
      const problem = await response.json().catch(() => ({}));
      throw new Error(problem.error || 'YotaFlash returned HTTP ' + response.status);
    }
    return response;
  }
  async function resolveDefinition({ detection, bytes, signal }) {
    if (detection.platformId !== 'toyota-denso-gen2') return;
    const response = await post('definition', bytes, signal);
    if (response.status === 204) return;
    const name = /filename="?([^";]+)/.exec(response.headers.get('Content-Disposition') || '')?.[1];
    return { file: new File([await response.blob()], name || 'yotaflash.xdf') };
  }
  async function listPatches({ bytes, original }, signal) {
    const result = await (await post('toggles', bytes, signal)).json();
    return (result.toggles || []).map(toggle => {
      const items = toggle.items || [];
      const changed = items.some(item => item.runs.some(([at, length]) =>
        bytes.subarray(at, at + length).some((value, i) => value !== original[at + i])));
      async function edits(how) {
        const response = await post('toggles/' + how + '?id=' + encodeURIComponent(toggle.id),
          how === 'apply' ? bytes : original, signal);
        const { edits } = await response.json();
        return edits.map(({ offset, hex }) => {
          if (!/^(?:[a-f0-9]{2})+$/i.test(hex)) throw new Error('Invalid patch bytes');
          return { offset, bytes: Uint8Array.from(hex.match(/../g), pair => parseInt(pair, 16)) };
        });
      }
      return {
        id: toggle.id, name: toggle.name, note: toggle.note, reason: toggle.reason, state: toggle.state,
        tables: items.map(item => ({ name: item.title, state: item.state })),
        apply: ['stock', 'partial'].includes(toggle.state) ? () => edits('apply') : undefined,
        revert: changed ? () => edits('revert') : undefined,
      };
    });
  }
  async function finalize({ original, bytes }, destination = 'finalize') {
    const body = new Uint8Array(bytes.length + original.length);
    body.set(bytes);
    body.set(original, bytes.length);
    const response = await post(destination + '?reference=opened', body);
    if (destination === 'registry') return response.json();
    const name = /filename="?([^";]+)/.exec(response.headers.get('Content-Disposition') || '')?.[1] || 'tune.bin';
    return { name, data: await response.arrayBuffer() };
  }
  const available = (d, demo) => !demo && d?.platformId === 'toyota-denso-gen2';
  function editor() {
    if (!mounted) {
      mount.replaceChildren();
      mounted = import('/static/tunerbro/editor.js').then(({ mountTuneEditor }) => {
        const handle = mountTuneEditor(mount, {
          hostName: 'YotaFlash', accent: 'toyota', theme: 'dark', persistence: 'none', resolveDefinition, listPatches,
          flashShell: {
            imageHint: 'Open an engine or TCM BIN, or read the ECU and choose Open in Tune.',
            introduction: 'Open a 2 MiB or 1.5 MiB engine BIN, or a 1.25 MiB TCM BIN. YotaFlash loads its built-in Tacoma definition when the table headers match. Edit maps as tables, surfaces or curves, adjust constants, and review individual changes in Diffs. Toggles apply Toyota’s calibration updates. Save BIN reviews and saves a checksum-corrected image to Registry. Send to Read & Write stages the result for the writer.',
            dropHint: 'Or drop a BIN anywhere on this page. You can also read the virtual ECU and choose Open in Tune.',
          },
          actions: [
            { id: 'registry', toolbar: 'save', label: 'Save to Registry', available,
              confirmLabel: 'Save to Registry', marksSaved: true, async run(image) {
                const saved = await finalize(image, 'registry');
                toast('Saved to Registry · ' + saved.sha256.slice(0, 12), 'success');
              } },
            { id: 'corrected-download', label: 'Download with YotaFlash checksums', available,
              confirmLabel: 'Download checksum-corrected BIN', marksSaved: true, async run(image) {
                const { name, data } = await finalize(image);
                const link = document.createElement('a');
                link.href = URL.createObjectURL(new Blob([data], { type: 'application/octet-stream' }));
                link.download = name;
                link.click();
                setTimeout(() => URL.revokeObjectURL(link.href), 10000);
              } },
            { id: 'read-write', toolbar: 'send', label: 'Send to Read & Write', available, async run(image) {
                const { name, data } = await finalize(image);
                const ready = await setWriteImage(name, data);
                location.hash = '#/rw';
                if (!ready) throw new Error('The writer could not accept this image. See Read & Write for details.');
              } },
          ],
        });
        handle.on('dirty', value => { dirty = value; });
        return handle;
      }).catch(error => {
        mounted = undefined;
        mount.textContent = 'Could not load the calibration editor. Reopen Tune to retry.';
        throw error;
      });
    }
    return mounted;
  }
  function openPage() {
    if (!page.hidden) editor().catch(error => toast(error.message, 'error'));
  }
  $('tovecu').addEventListener('click', async () => {
    if (!currentJob) return;
    try {
      const blob = await (await fetch(`/api/read/download?job=${currentJob}&token=${TOKEN}`)).blob();
      const name = $('download').getAttribute('download') || 'read.bin';
      const resp = await api('/api/vecu/image?name=' + encodeURIComponent(name), {
        method: 'POST', body: blob, headers: { 'Content-Type': 'application/octet-stream' },
      });
      const r = await resp.json();
      if (!resp.ok) throw new Error(r.error || resp.status);
      toast('Stored for the Virtual ECU: ' + (r.images || []).map((i) => i.calibration || i.sha256.slice(0, 12)).join(', '), 'success');
      location.hash = '#/vecu';
    } catch (e) {
      toast('Virtual ECU store failed: ' + e, 'error');
    }
  });

  async function openImage(name, bytes) {
    const handle = await editor();
    if (dirty && !confirm('Discard unsaved changes in Tune?')) return;
    await handle.open(name, bytes);
    location.hash = '#/tune';
  }

  $('totune').addEventListener('click', async () => {
    const link = $('download');
    try {
      const response = await fetch(link.href);
      if (!response.ok) throw new Error('Could not open the completed read');
      await openImage(link.download || 'dump.bin', await response.arrayBuffer());
    } catch (error) { toast(error.message, 'error'); }
  });
  document.addEventListener('pagechange', openPage);
  openPage();
  return openImage;
})();
