const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');

// Run the shipped event handlers against a minimal DOM. No ECU or adapter needed.
function page(wican = false) {
  const elements = new Map();
  const element = () => ({ textContent: '', hidden: false, style: {}, dataset: {},
    setAttribute(k, v) { this[k] = v; }, removeAttribute(k) { delete this[k]; } });
  const $ = id => { if (!elements.has(id)) elements.set(id, element()); return elements.get(id); };
  const steps = Array.from({ length: 6 }, element);
  const context = vm.createContext({ $, document: { querySelectorAll: () => steps },
    setTimeout() {}, clearInterval() {}, log() {}, toast() {}, setBusy() {}, setLink() {},
    refreshWriteStatus() {}, wicanOn: () => false, closeConfirm() {}, setProgress() {},
    wwican: wican, wdryrun: false, wrecover: false, wadapter: '', wes: null,
    wjob: 'job', elapsedTimer: 0, wpromptEv: null, wdangerOn: false, wconfirmEv: null,
    WICAN_PROGRAMMING: new Set(['arming', 'login', 'verifying', 'flash_started']),
    WBAR: { run: 'error', done: 'success', stop: 'warning' },
    BAR_TRACK: { info: 'bg-info/20', error: 'bg-error/20', success: 'bg-success/20' },
    BAR_FILL: { info: 'bg-info', error: 'bg-error', success: 'bg-success' },
  });
  vm.runInContext(source.slice(source.indexOf('const STEP_OF ='), source.indexOf('// the setup checks')), context);
  for (const name of ['setBar', 'setStep', 'setWriteFlow', 'onWriteEvent', 'finishWrite']) {
    const fn = source.match(new RegExp('^function ' + name + '\\([^]*?^}', 'm'));
    assert.ok(fn, name);
    vm.runInContext(fn[0], context);
  }
  vm.runInContext('wflow = { cuw: true, bin: false }; setWriteFlow(true); setStep(0);', context);
  return { $, steps, context, event: event => context.onWriteEvent(event, false) };
}

for (const wican of [false, true]) {
  test(`${wican ? 'WiCAN' : 'host'} comparison never completes a Flash stage`, () => {
    const p = page(wican);
    for (const phase of ['arming', 'login', 'verifying', 'login', 'verifying']) {
      p.event({ type: 'phase', phase });
      assert.ok(p.steps.every(s => !/Flash|Header/.test(s.textContent)));
      assert.equal(p.steps.find(s => s['aria-current'])?.textContent, phase === 'verifying' ? 'Compare' : phase === 'login' ? 'Log in' : 'Arm');
      assert.ok(p.steps.every(s => !/step-primary/.test(s.className)));
    }
    assert.match(p.$('barfill').className, /bg-info/);
    p.event({ type: 'confirm', dry_checked: true });
    assert.equal(p.$('wdanger').hidden, true);
    const flash = p.steps.find(s => s.textContent === 'Flash');
    assert.equal(flash.className, 'step');
    p.event({ type: 'phase', phase: 'flash_started' });
    assert.equal(flash['aria-current'], 'step');
    p.event({ type: 'phase', phase: 'verifying' });
    assert.equal(p.$('statlabel').textContent, 'Verified');
    assert.match(p.$('barfill').className, /bg-error/);
  });
  test(`${wican ? 'WiCAN' : 'host'} declining after comparison shows restart instructions, including replay`, () => {
    const p = page(wican);
    p.event({ type: 'phase', phase: 'verifying' });
    p.event({ type: 'confirm', dry_checked: true });
    p.event({ type: 'done', dry: true, cancelled: true,
      msg: 'Nothing erased. Power-cycle the ECM before Read IDs.' });
    assert.match(p.$('wmode').textContent, /Write cancelled/);
    assert.match(p.$('phase').textContent, /Power-cycle.*Read IDs/);
    assert.match(p.$('wresult').className, /alert-warning/);
    assert.equal(p.$('wresult').hidden, false);
    assert.ok(p.steps.every(s => !/Flash|Header/.test(s.textContent)));
  });
}

test('skipping the dry run keeps Flash pending until programming starts', () => {
  const p = page();
  vm.runInContext('setWriteFlow(false); setStep(0);', p.context);
  p.event({ type: 'confirm', dry_checked: false });
  assert.match(p.$('wmode').textContent, /nothing erased/);
  assert.equal(p.steps.find(s => s.textContent === 'Flash').className, 'step');
  p.event({ type: 'phase', phase: 'flash_started' });
  assert.equal(p.steps.find(s => s['aria-current']).textContent, 'Flash');
});
