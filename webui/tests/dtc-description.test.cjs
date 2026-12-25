const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../static/dtc.js'), 'utf8');
const context = vm.createContext({});
vm.runInContext(source.match(/^const DTC_TEXT = \{[^]*?^};/m)[0], context);
vm.runInContext(source.match(/^function describe\([^]*?^}/m)[0], context);

test('UDS descriptions use exact full-code metadata, OBD retains generic base labels', () => {
  assert.equal(context.describe({uds:true, code:'P2120', ftb:0x14,
    description:{name:'Pedal circuit', failure_type:'Circuit open'}}), 'Pedal circuit Circuit open');
  assert.equal(context.describe({uds:true, code:'P0171', description:{name:'Lean bank 1'}}), 'Lean bank 1');
  assert.equal(context.describe({uds:true, code:'P2120', ftb:255}), 'No exact P5 description available');
  assert.equal(context.describe({uds:false, code:'P0171'}), 'System too lean, bank 1');
  assert.equal(context.describe({uds:false, code:'P3FFF'}), '—');
});
