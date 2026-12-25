const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../static/freeze.js'), 'utf8');

class Element {
  constructor(tag) { this.tag = tag; this.children = []; this.textContent = ''; }
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children = items; }
  addEventListener() {}
}
function fixture(api) {
  const nodes = Object.fromEntries(['freezeread','freezesummary','freezerecords'].map(id => [id,new Element(id)]));
  const links = [], busyStates = [];
  const context = vm.createContext({document:{createElement:tag=>new Element(tag)}, $:id=>nodes[id],
    api, busy:false, setLink:s=>links.push(s), setBusy:s=>busyStates.push(s), log:()=>{}, transportValue:()=> 'sim://'});
  vm.runInContext(source, context);
  return {context,nodes,links,busyStates};
}
test('snapshot view keeps unknown bytes and clears previous results', () => {
  const {context,nodes} = fixture();
  context.renderFreezeFrames({detail:'Read', records:[{dtc:'P0171-00',number:1,values:[
    {id:'3F05',raw:'7d',name:'Coolant',value:'85',unit:'°C',state:'decoded'},
    {id:'ABCD',raw:'aabb',state:'raw',detail:'Unreviewed'},
  ]}]});
  const section = nodes.freezerecords.children[0];
  const rows = section.children[1].children[1].children;
  assert.equal(rows[0].children[1].textContent,'85');
  assert.equal(rows[1].children[1].textContent,'Raw data only');
  assert.equal(rows[1].children[3].textContent,'ABCD: AABB');
  context.renderFreezeFrames({detail:'No advertised snapshots',records:[]});
  assert.equal(nodes.freezerecords.children.length,0);
});
test('failed read removes stale values, reports error and releases controls', async () => {
  const {context,nodes,links,busyStates} = fixture(async()=>{throw new Error('Disconnected');});
  nodes.freezerecords.children.push(new Element('stale'));
  await context.readFreezeFrames();
  assert.equal(nodes.freezerecords.children.length,0);
  assert.match(nodes.freezesummary.textContent,/Disconnected/);
  assert.deepEqual(links,['busy','err']);
  assert.deepEqual(busyStates,[true,false]);
});
test('HTTP failure report is shown without claiming a completed read', async () => {
  const {context,nodes,links} = fixture(async()=>({ok:false,json:async()=>({state:'error',detail:'Truncated snapshot',records:[]})}));
  await context.readFreezeFrames();
  assert.equal(nodes.freezesummary.textContent,'Truncated snapshot');
  assert.deepEqual(links,['busy','err']);
});
test('distinct snapshot paths remain visibly separate and failures remain explicit', () => {
  const {context,nodes} = fixture();
  context.renderFreezeFrames({detail:'Read incomplete.', paths:[
    {name:'dtc-linked',state:'complete',detail:'Read successfully.'},
    {name:'record-number',state:'error',detail:'Request refused.'},
  ],records:[{dtc:'P0171-00',number:1,source:'dtc-linked',values:[]},
             {dtc:'P0171-00',number:1,source:'record-number',values:[]}]});
  assert.equal(nodes.freezerecords.children.length,2);
  assert.match(nodes.freezerecords.children[0].children[0].textContent,/DTC-linked/);
  assert.match(nodes.freezerecords.children[1].children[0].textContent,/Record-number lookup/);
  assert.match(nodes.freezesummary.textContent,/Record-number lookup: Request refused/);
});
test('unsupported and missing prerequisites never appear as numeric snapshot values', () => {
  const {context,nodes} = fixture();
  context.renderFreezeFrames({records:[{dtc:'P0171-00',number:1,values:[
    {id:'3F6D',raw:'00',name:'Pressure',state:'unsupported',detail:'Flag clear'},
    {id:'1234',raw:'2b',name:'Missing prerequisite',state:'unknown',detail:'Missing from this event'},
    {id:'ABCD',raw:'01',state:'raw'},
  ]}]});
  const rows = nodes.freezerecords.children[0].children[1].children[1].children;
  assert.equal(rows[0].children[1].textContent,'Not supported in this snapshot');
  assert.equal(rows[1].children[1].textContent,'Availability unknown');
  assert.equal(rows[1].title,'Missing from this event');
  assert.equal(rows[2].children[1].textContent,'Raw data only');
});
