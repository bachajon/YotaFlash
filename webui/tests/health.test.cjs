const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname,'../static/health.js'),'utf8');
class Element {
  constructor(tag) { this.tag=tag;this.children=[];this.textContent=''; }
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children=items; }
  addEventListener() {}
  click() { this.clicked=true; }
}
function fixture(api) {
  const nodes=Object.fromEntries(['healthread','healthexport','healthsummary','healthmodules'].map(id=>[id,new Element(id)]));
  const links=[],busyStates=[],downloads=[],blobs=[];
  const context=vm.createContext({document:{createElement:tag=>{const n=new Element(tag);if(tag==='a')downloads.push(n);return n;}},$:id=>nodes[id],
    api,busy:false,setLink:s=>links.push(s),setBusy:s=>busyStates.push(s),log:()=>{},transportValue:()=> 'sim://',
    Blob,URL:{createObjectURL:b=>{blobs.push(b);return 'blob:fixture';},revokeObjectURL:()=>{}},setTimeout:()=>{}});
  vm.runInContext(source,context);
  return {context,nodes,links,busyStates,downloads,blobs};
}
function report() { return {schema_version:1,started:'2026-12-24T00:00:00Z',state:'partial',detail:'Transmission refused; engine read completed.',modules:[
  {module:{name:'Engine'},state:'complete',detail:'1 matching DTC',availability:8,profile:{request_mask:13},faults:[
    {id:'P0171-00',raw_status:8,status:[{name:'confirmed',state:'set'},{name:'pending',state:'unavailable'},{name:'test_failed',state:'unavailable'}]},
  ]},
  {module:{name:'Transmission'},state:'refused',detail:'DTC read refused',faults:[]},
]}; }
test('partial report preserves per-module states and unavailable status bits',async()=>{
  const r=report();const {context,nodes,links}=fixture(async()=>({ok:false,json:async()=>r}));
  await context.readPowertrainReport();
  assert.equal(nodes.healthmodules.children.length,2);
  const rows=nodes.healthmodules.children[0].children[3].children[1].children;
  assert.equal(rows[0].children[1].textContent,'Description not resolved');
  assert.deepEqual(rows[0].children.slice(2).map(n=>n.textContent),['Not available','Not available','Yes','0x08']);
  assert.match(nodes.healthmodules.children[1].children[0].textContent,/Request refused/);
  assert.equal(nodes.healthexport.disabled,false);
  assert.deepEqual(links,['busy','err']);
});
test('new read removes old results and failed connection disables export',async()=>{
  const {context,nodes,busyStates}=fixture(async()=>{throw Error('Disconnected');});
  context.renderPowertrainReport(report());
  await context.readPowertrainReport();
  assert.equal(nodes.healthmodules.children.length,0);
  assert.equal(nodes.healthexport.disabled,true);
  assert.match(nodes.healthsummary.textContent,/Disconnected/);
  assert.deepEqual(busyStates,[true,false]);
});
test('export retains complete structured evidence including partial failures',async()=>{
  const {context,downloads,blobs}=fixture();const r=report();
  context.renderPowertrainReport(r);context.savePowertrainReport();
  assert.equal(downloads.length,1);assert.equal(downloads[0].clicked,true);
  assert.equal(downloads[0].download,'yotaflash-powertrain-faults-2026-12-24T00-00-00Z.json');
  assert.deepEqual(JSON.parse(await blobs[0].text()),r);
  context.renderPowertrainReport({modules:[]});context.savePowertrainReport();
  assert.equal(downloads.length,1);
});
