const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const source = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');

function functionSource(name) {
  const match = source.match(new RegExp(`^function ${name}\\([^]*?^}`, 'm'));
  assert.ok(match, name);
  return match[0];
}

function harness() {
  let timerCallback;
  let intervalCallback;
  const button = {
    disabled: false,
    style: {},
    attributes: {},
    setAttribute(name, value) { this.attributes[name] = value; },
    removeAttribute(name) { delete this.attributes[name]; },
    setPointerCapture(pointerId) { this.capturedPointerId = pointerId; },
    releasePointerCapture(pointerId) { this.releasedPointerId = pointerId; },
  };
  const fill = { style: {} };
  const text = { textContent: '' };
  const hint = { textContent: '' };
  const elements = new Map([
    ['readlockhold', button],
    ['readlockholdfill', fill],
    ['readlockholdtext', text],
    ['readlockholdhint', hint],
  ]);
  const context = vm.createContext({
    $: (id) => elements.get(id),
    performance: { now: () => 100 },
    setTimeout: (callback) => { timerCallback = callback; return 1; },
    clearTimeout() {},
    setInterval: (callback) => { intervalCallback = callback; return 2; },
    clearInterval() {},
  });
  vm.runInContext(`
    let readLockHoldTimer = null;
    let readLockHoldInterval = null;
    let readLockHoldActive = false;
    let readLockHoldPointerId = null;
    let pendingReadLockProposal = { brute_force: true };
    const READ_LOCK_HOLD_MS = 5000;
    function beginReadLockAction() {}
    function updateReadLockHoldState() {}
    ${functionSource('cancelReadLockHold')}
    ${functionSource('startReadLockHold')}
    ${functionSource('endReadLockHold')}
  `, context);
  return {
    button,
    fill,
    context,
    tick: () => intervalCallback(),
    finish: () => timerCallback(),
  };
}

test('read-lock hold keeps the Chrome pointer sequence alive', () => {
  const h = harness();
  vm.runInContext('startReadLockHold({ pointerId: 7 })', h.context);

  assert.equal(h.button.disabled, false);
  assert.equal(h.button.capturedPointerId, 7);
  assert.equal(h.button.attributes['aria-busy'], 'true');
  assert.equal(vm.runInContext('readLockHoldActive', h.context), true);

  vm.runInContext('endReadLockHold({ pointerId: 8 })', h.context);
  assert.equal(vm.runInContext('readLockHoldActive', h.context), true);

  vm.runInContext('endReadLockHold({ pointerId: 7 })', h.context);
  assert.equal(vm.runInContext('readLockHoldActive', h.context), false);
  assert.equal(h.fill.style.width, '0%');
  assert.equal(h.button.releasedPointerId, 7);
});

test('read-lock hold completes after five seconds without disabling the button', () => {
  const h = harness();
  vm.runInContext('startReadLockHold({ pointerId: 11 })', h.context);
  h.finish();

  assert.equal(vm.runInContext('readLockHoldActive', h.context), false);
  assert.equal(h.button.disabled, false);
  assert.equal(h.button.attributes['aria-busy'], undefined);
  assert.equal(h.fill.style.width, '100%');
});
