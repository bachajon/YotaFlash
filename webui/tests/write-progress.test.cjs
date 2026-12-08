const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');

// Run the shipped event handlers against a minimal DOM. No ECU or adapter needed.
function page(wican = false) {
  const elements = new Map();
  const element = () => ({ textContent: '', hidden: false, style: {}, dataset: {}, children: [],
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren(...nodes) { this.children = nodes; },
    setAttribute(k, v) { this[k] = v; }, removeAttribute(k) { delete this[k]; } });
  const $ = id => { if (!elements.has(id)) elements.set(id, element()); return elements.get(id); };
  const steps = Array.from({ length: 6 }, element);
  const context = vm.createContext({ $, document: { querySelectorAll: () => steps, createElement: element },
    setTimeout() {}, clearInterval() {}, log() {}, toast() {}, setBusy() {}, setLink() {},
    clearIdentity() { $('idtable').hidden = true; },
    refreshWriteStatus() {}, wicanOn: () => false, closeConfirm() {}, setProgress() {},
    wwican: wican, wdryrun: false, wrecover: false, wadapter: '', wes: null,
    wjob: 'job', elapsedTimer: 0, wpromptEv: null, wdangerOn: false, wconfirmEv: null,
    WICAN_PROGRAMMING: new Set(['arming', 'login', 'verifying', 'flash_started']),
    WBAR: { run: 'error', done: 'success', stop: 'warning' },
    BAR_TRACK: { info: 'bg-info/20', error: 'bg-error/20', success: 'bg-success/20' },
    BAR_FILL: { info: 'bg-info', error: 'bg-error', success: 'bg-success' },
  });
  vm.runInContext(source.slice(source.indexOf('const STEP_OF ='), source.indexOf('// the setup checks')), context);
  for (const name of ['setBar', 'setStep', 'setWriteFlow', 'blockPurpose', 'renderBlockDiffs', 'onWriteEvent', 'finishWrite']) {
    const fn = source.match(new RegExp('^function ' + name + '\\([^]*?^}', 'm'));
    assert.ok(fn, name);
    vm.runInContext(fn[0], context);
  }
  vm.runInContext('wflow = { cuw: true, bin: false }; setWriteFlow(true); setStep(0);', context);
  return { $, steps, context, event: event => context.onWriteEvent(event, false) };
}

for (const wican of [false, true]) {
  test(`${wican ? 'WiCAN' : 'host'} standalone dry run finishes without Flash or confirmation`, () => {
    const p = page(wican);
    p.context.wdryrun = true;
    for (const phase of ['arming', 'login', 'verifying', 'login', 'verifying']) {
      p.event({ type: 'phase', phase });
      assert.ok(p.steps.every(s => !/Flash|Header|Confirm/.test(s.textContent)));
      assert.equal(p.steps.find(s => s['aria-current'])?.textContent, phase === 'verifying' ? 'Compare' : phase === 'login' ? 'Log in' : 'Arm');
    }
    assert.match(p.$('barfill').className, /bg-info/);
    p.event({ type: 'done', dry: true, msg: 'Nothing erased. Power-cycle the ECM before another operation.' });
    assert.match(p.$('wmode').textContent, /Dry run complete/);
    assert.match(p.$('phase').textContent, /Power-cycle.*Read IDs/);
    assert.ok(p.steps.every(s => !/Flash|Header|Confirm/.test(s.textContent)));
    assert.equal(p.$('wresult').hidden, false);
  });
}

test('independent write keeps Flash pending until programming starts', () => {
  const p = page();
  vm.runInContext('setWriteFlow(false); setStep(0);', p.context);
  p.event({ type: 'confirm', dry_checked: false });
  assert.match(p.$('wmode').textContent, /nothing erased/);
  assert.equal(p.steps.find(s => s.textContent === 'Flash').className, 'step');
  p.event({ type: 'phase', phase: 'flash_started' });
  assert.equal(p.steps.find(s => s['aria-current']).textContent, 'Flash');
});

test('a completed write clears the previous identity reading', () => {
  const p = page();
  p.event({ type: 'done' });
  assert.equal(p.$('idtable').hidden, true);
  const dry = page();
  dry.event({ type: 'done', dry: true });
  assert.equal(dry.$('idtable').hidden, false);
});

test('detailed dry run renders matching, different, and unchecked blocks', () => {
  const p = page();
  p.context.renderBlockDiffs([{ module: 'engine', records: 4, blocks: [
    { page: 0, offset: 0, status: 'match' },
    { page: 1, offset: 4096, status: 'different' },
    { page: 2, offset: 8192, status: 'error', error: 'timeout' },
  ] }]);
  assert.equal(p.$('wdiff').hidden, false);
  assert.match(p.$('wdiffsummary').textContent, /1 match · 1 different · 1 error · 1 not checked/);
  assert.equal(p.$('wdiffgroups').children.length, 1);
  assert.equal(p.$('wdiffgroups').children[0].children[1].children.length, 4);
  assert.match(p.$('wdiffgroups').children[0].children[1].children[1].className, /bg-warning/);
  assert.match(p.$('wdiffgroups').children[0].children[1].children[3].className, /bg-base-content\/15/);
});
