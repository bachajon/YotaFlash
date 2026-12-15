const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');

// Exercise the shipped handlers and HTTP requests without an ECU connection.
function actions(wican) {
  const elements = new Map();
  const $ = id => {
    if (!elements.has(id)) elements.set(id, { value: id === 'wpart' ? 'transmission' : '', hidden: false, disabled: false });
    return elements.get(id);
  };
  const requests = [], attached = [];
  let guides = 0;
  const context = vm.createContext({ $, URLSearchParams,
    wimage: Buffer.from('fixture'), wready: true, busy: false, wpending: false, wicanRec: null,
    wcuw: true, wpowerDry: false, wicanCheck: { device: 'virtual' },
    wicanOn: () => wican, wicanReady: () => true,
    checkWiCAN: async () => ({}), openPowerCycle: () => { guides++; },
    transportValue: () => 'sim://', deviceValue: () => 'virtual',
    readIdentity: () => { throw new Error('Identification must wait until after the power-cycle guide'); },
    log() {}, toast() {}, refreshWriteStatus() {},
    api: async (url, options) => {
      requests.push({ url, options });
      return { json: async () => ({ job: 'job', dry: new URLSearchParams(url.split('?')[1]).get('dry') === '1' }) };
    },
    attachWrite: (...args) => attached.push(args),
  });
  for (const name of ['prepareWrite', 'startWrite', 'startWiCANWrite', 'updateWriteButton']) {
    const fn = source.match(new RegExp('^(?:async )?function ' + name + '\\([^]*?^}', 'm'));
    assert.ok(fn, name);
    vm.runInContext(fn[0], context);
  }
  return { $, context, requests, attached, guides: () => guides };
}

for (const wican of [false, true]) {
  for (const dry of [true, false]) {
    test(`${wican ? 'WiCAN' : 'host'} ${dry ? 'Dry run' : 'Write ECU'} selects one independent action`, async () => {
      const p = actions(wican);
      await p.context.prepareWrite(dry);
      assert.equal(p.guides(), 1);
      assert.equal(p.requests.length, 0, 'no operation before power-cycle guide completes');
      await p.context.startWrite();
      assert.equal(p.requests.length, 1);
      const q = new URLSearchParams(p.requests[0].url.split('?')[1]);
      assert.equal(q.get('dry'), dry ? '1' : '0');
      assert.equal(q.get('module'), 'transmission');
      assert.equal(q.has('verify'), false);
      assert.equal(q.get('route'), wican ? 'wican' : null);
      assert.equal(p.attached[0][4].dry, dry);
    });
  }
  test(`${wican ? 'WiCAN' : 'host'} both actions require a valid file and idle adapter`, () => {
    const p = actions(wican);
    for (const state of [{ wready: false }, { busy: true }, { wpending: true }, { wicanRec: {} }]) {
      Object.assign(p.context, { wready: true, busy: false, wpending: false, wicanRec: null }, state);
      p.context.updateWriteButton();
      assert.equal(p.$('wdry').disabled, true);
      assert.equal(p.$('wstart').disabled, true);
    }
    Object.assign(p.context, { wready: true, busy: false, wpending: false, wicanRec: null });
    p.context.updateWriteButton();
    assert.equal(p.$('wdry').disabled, false);
    assert.equal(p.$('wstart').disabled, false);
  });
}
