// TunerBro owns the edit session. YotaFlash owns its definitions, CUW
// packages, checksum finalization and the checked Read & Write handoff.
(() => {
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
  async function finalize({ original, bytes }) {
    const body = new Uint8Array(bytes.length + original.length);
    body.set(bytes);
    body.set(original, bytes.length);
    const response = await post('finalize?reference=opened', body);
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
          actions: [
            { id: 'corrected-download', label: 'Download with YotaFlash checksums', available,
              confirmLabel: 'Download checksum-corrected BIN', marksSaved: true, async run(image) {
                const { name, data } = await finalize(image);
                const link = document.createElement('a');
                link.href = URL.createObjectURL(new Blob([data], { type: 'application/octet-stream' }));
                link.download = name;
                link.click();
                setTimeout(() => URL.revokeObjectURL(link.href), 10000);
              } },
            { id: 'read-write', label: 'Send to Read & Write', available, async run(image) {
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
  $('totune').addEventListener('click', async () => {
    const link = $('download');
    try {
      const response = await fetch(link.href);
      if (!response.ok) throw new Error('Could not open the completed read');
      const bytes = await response.arrayBuffer();
      const handle = await editor();
      if (dirty && !confirm('Discard unsaved changes in Tune?')) return;
      await handle.open(link.download || 'dump.bin', bytes);
      location.hash = '#/tune';
    } catch (error) { toast(error.message, 'error'); }
  });
  document.addEventListener('pagechange', openPage);
  openPage();
})();
