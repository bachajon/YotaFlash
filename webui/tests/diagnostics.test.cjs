const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../static/diagnostics.js'), 'utf8');
const context = vm.createContext({TextDecoder});
for (const name of ['filterDiagnosticSettings', 'filterDiagnosticPackages', 'filterDiagnosticManagementReferences', 'diagnosticState', 'diagnosticConnectionLabel', 'diagnosticRouteReference', 'diagnosticParameterKey', 'diagnosticMonitorModuleLabel']) {
  const match = source.match(new RegExp('^function ' + name + '\\([^]*?^}', 'm'));
  assert.ok(match);
  vm.runInContext(match[0], context);
}
vm.runInContext(source.match(/^async function readDiagnosticEvents\([^]*?^}/m)[0], context);

test('measurements sharing a DID retain distinct row identities', () => {
  assert.notEqual(context.diagnosticParameterKey({id:'1F6D', signal_key:264}), context.diagnosticParameterKey({id:'1F6D', signal_key:265}));
});

test('diagnostic stream handles split UTF-8, multiple events and final lines', async () => {
  const wire = Buffer.from('{"type":"started","label":"→"}\n{"type":"finished"}');
  const chunks = [wire.subarray(0,30), wire.subarray(30,31), wire.subarray(31)];
  const reader = {async read(){return chunks.length ? {done:false,value:chunks.shift()} : {done:true};}};
  const events=[];
  await context.readDiagnosticEvents(reader,event=>events.push(event));
  assert.equal(events.length,2);
  assert.equal(events[0].label,'→');
  assert.equal(events[1].type,'finished');
});

test('diagnostic stream surfaces cancellation and malformed data', async () => {
  await assert.rejects(context.readDiagnosticEvents({async read(){throw new Error('cancelled');}},()=>{}),/cancelled/);
  await assert.rejects(context.readDiagnosticEvents({async read(){return {done:true,value:Buffer.from('not json')};}},()=>{}));
});

test('route references preserve extensions, aliases and unresolved entries', () => {
  const plan = {probes: [{route: {bus_id:34, ecu_address:0x750, response_id:0x758, address_extension:0,
    initialization:{frame:{request:'3E00'}}}, candidates:[{ecu_number:1,name:'Engine'}, {ecu_number:2,name:'Cruise'}]}]};
  const result = context.diagnosticRouteReference(plan, 2, 34);
  assert.equal(result.label, '0x750 → 0x758 · extension 0x00');
  assert.equal(result.initialization, 'Initialize: 3E 00 → positive service 7E');
  assert.equal(result.shared, 'Shared route: Engine, Cruise');
  assert.equal(context.diagnosticRouteReference(plan, 2, 18).label, 'Legacy / unresolved');
  assert.equal(context.diagnosticRouteReference(plan, 3, 34).label, 'Legacy / unresolved');
  assert.equal(context.diagnosticRouteReference(null, 2, 34).label, 'Not resolved');
});

test('diagnostic reference search combines ECU and value filters', () => {
  const rows = [
    { ECUNo:372, SettingNo:1, VIN:'3TMCZ5AN___', ConnectionType:6, SettingValue:'22,15,E4' },
    { ECUNo:454, SettingNo:31, VIN:'3TMCZ5AN___', ConnectionType:6, SettingValue:'10,01' },
  ];
  assert.equal(context.filterDiagnosticSettings(rows, '', '  e4  ').length, 1);
  assert.equal(context.filterDiagnosticSettings(rows, '454', 'e4').length, 0);
  assert.equal(context.filterDiagnosticSettings(rows, '454', '31')[0], rows[1]);
});

test('unresolved protocol defaults never display an invented request', () => {
  assert.equal(context.diagnosticConnectionLabel({mode:'protocol_default'}), 'Protocol-specific check');
  assert.equal(context.diagnosticConnectionLabel(null), 'Not resolved');
  assert.equal(context.diagnosticConnectionLabel({mode:'explicit_frame', frame:{request:'2100', receive_check:'6100', receive_mask:'FFFF'}}),
    '21 00 → 61 00 (mask FF FF)');
});

test('CUW links use exact controller CIDs without extending matches to other controllers', () => {
  const packages = [{controllers: [
    {destination:'8966304B3300', sources:['8966304B3100']},
    {destination:'896650407200', sources:['896650407000']},
  ]}];
  assert.equal(context.filterDiagnosticPackages(packages, '').length, 2);
  assert.equal(context.filterDiagnosticPackages(packages, ' 8966304b3100 ').length, 1);
  assert.equal(context.filterDiagnosticPackages(packages, '8966304B3300')[0].controller.destination, '8966304B3300');
  assert.equal(context.filterDiagnosticPackages(packages, '04B33').length, 0);
});

test('management reference search filters by ECU number, name and database', () => {
  const rows = [
    {ecu_number: 372, name: 'Engine', database_file: 'Engine_P5.ddb'},
    {ecu_number: 443, name: 'Central Gateway', database_file: 'CentralGW_P5.ddb'},
  ];
  assert.equal(context.filterDiagnosticManagementReferences(rows, 'gateway').length, 1);
  assert.equal(context.filterDiagnosticManagementReferences(rows, '372')[0], rows[0]);
  assert.equal(context.filterDiagnosticManagementReferences(rows, 'P5.ddb').length, 2);
});

test('silent ECU is not represented as absent or healthy', () => {
  assert.equal(context.diagnosticState('no_response'), 'No response');
  assert.equal(context.diagnosticState('responding'), 'Responding');
  assert.equal(context.diagnosticState('rejected'), 'Request rejected');
  assert.equal(context.diagnosticState('unknown'), 'Not checked');
});

test('monitor reference modules have readable labels without enabling them', () => {
  assert.equal(context.diagnosticMonitorModuleLabel('a_b_can'), 'A/B CAN');
  assert.equal(context.diagnosticMonitorModuleLabel('centralgw'), 'Central gateway');
  assert.equal(context.diagnosticMonitorModuleLabel('unknown_module'), 'unknown module');
});
