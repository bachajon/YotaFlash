const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');
const statusHandlers = source.slice(source.indexOf('function showReadLockProgressStatus('),
  source.indexOf('async function cancelReadLockSearch('));

// Feed the UI recorded events. No backend job or adapter is involved.
function progressDialog() {
  const elements = new Map();
  const $ = id => {
    if (!elements.has(id)) elements.set(id, { hidden: false, disabled: false, textContent: '' });
    return elements.get(id);
  };
  let stream;
  let timer;
  const context = vm.createContext({
    $, TOKEN: '', performance: { now: () => 2000 }, fmtTime: s => String(s),
    EventSource: class { constructor() { stream = this; } close() { this.closed = true; } },
    setTimeout: fn => { timer = fn; return 1; }, clearTimeout: () => { timer = null; },
    readLockSearchES: null, readLockSearchStartedAt: 1000, readLockSearchJob: '', pendingReadLockProposal: {},
    log() {}, setBusy() {}, setLink() {}, updateReadLockHoldState() {},
  });
  vm.runInContext(statusHandlers, context);
  $('readlockdialog').open = true;
  context.attachReadLockSearch('fixture');
  const send = ev => stream.onmessage({ data: JSON.stringify(ev) });
  send({ type: 'progress', done: 16243, total: 65536 });
  return { $, stream, send, context, onSilence: () => timer() };
}

test('a terminal error replaces running status and ETA while retaining the last counter', () => {
  const { $, stream, send, context } = progressDialog();
  const counter = $('readlockprogresslabel').textContent;
  send({ type: 'error', msg: 'Fixture error' });
  assert.match($('readlocksummary').textContent, /stopped/);
  assert.equal($('readlockprogressdetail').textContent, 'Fixture error');
  assert.equal($('readlockprogresslabel').textContent, counter);
  assert.equal($('readlockprogresseta').textContent, '—');
  assert.equal($('readlockhold').hidden, true);
  assert.equal($('readlockcancel').textContent, 'Close');
  assert.equal(context.pendingReadLockProposal, null);
  assert.equal(stream.closed, true);
  stream.onerror();
  assert.match($('readlocksummary').textContent, /stopped/);
});

test('silence and disconnect show unknown status without declaring the job stopped', () => {
  const { $, stream, send, onSilence } = progressDialog();
  onSilence();
  assert.match($('readlocksummary').textContent, /No progress update/);
  assert.equal($('readlockprogresseta').textContent, '—');
  stream.onerror();
  assert.match($('readlocksummary').textContent, /Lost connection/);
  assert.match($('readlockprogressdetail').textContent, /unknown/);
  assert.equal(stream.closed, undefined);
  send({ type: 'progress', done: 25, total: 100 });
  assert.equal($('readlockprogresslabel').textContent, '25 / 100 (25.0%)');
  assert.doesNotMatch($('readlocksummary').textContent, /Lost connection/);
});
