const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const source=fs.readFileSync(path.join(__dirname,'../static/diagnostics.js'),'utf8');
class Element {
  constructor(){this.children=[];this.dataset={};this.value='';this.textContent='';this.events={};}
  append(...items){this.children.push(...items);}
  replaceChildren(...items){this.children=items;}
  addEventListener(name,fn){this.events[name]=fn;}
  click(){this.clicked=true;}
}
test('transmission live view sends the selected module and clears rows when switching',async()=>{
  const nodes={};const $=id=>nodes[id]||(nodes[id]=new Element());
  const requests=[];let context;
  const p={id:'1627',signal_key:180,name:'A/T Oil Temperature No.1',unit:'°C'};
  const events=[{type:'started',job:'test',module:'transmission'},
    {type:'parameter',parameter:p,state:'supported'},
    {type:'sample',parameter:p,state:'live',value:'80.0',unit:'°C',at:'2026-12-25T03:00:00Z'},
    {type:'availability',parameter:p,state:'unsupported',at:'2026-12-25T03:00:01Z'},
    {type:'sample',parameter:p,state:'live',value:'80.1',unit:'°C',at:'2026-12-25T03:00:02Z'},
    {type:'finished',state:'stopped',detail:'Stopped; default session restored.'}];
  let wire=Buffer.from(events.map(e=>JSON.stringify(e)).join('\n')+'\n');
  context=vm.createContext({TextDecoder,document:{createElement:()=>new Element(),addEventListener:()=>{}},$,busy:false,transportValue:()=> 'sim://',
    setBusy:value=>{context.busy=value;context.updateDiagnosticButtons();},
    api:async(url,options)=>{requests.push([url,JSON.parse(options.body)]);return {ok:true,body:{getReader:()=>({
      read:async()=>{if(wire){const value=wire;wire=null;return {done:false,value};}return {done:true};},cancel:async()=>{},
    })}};}});
  vm.runInContext(source,context);
  $('diaglivetarget').value='transmission';
  await context.startDiagnosticLive();
  assert.deepEqual(requests,[['/api/diagnostics/live',{transport:'sim://',target:'transmission'}]]);
  assert.equal($('diaglivebody').children[0].children[1].textContent,'80.1');
  assert.equal($('diaglivebody').children[0].children[3].textContent,'Last sample');
  assert.equal($('diaglivetarget').disabled,false);
  const recording=JSON.parse(vm.runInContext('JSON.stringify(liveRecording)',context));
  const history=$('diagseriesbody').children;
  assert.equal(history.length,3);
  assert.equal(history[1].children[1].textContent,'—');
  assert.equal(history[2].children[0].textContent,'2.000');
  assert.equal(recording.module,'transmission');
  assert.equal(recording.state,'stopped');
  assert.deepEqual(recording.events.map(e=>e.value),['80.0',null,'80.1']);
  assert.equal(recording.events[1].unit,null);
  assert.equal($('diagliveexport').disabled,false);
  $('diaglivetarget').value='engine';$('diaglivetarget').events.change();
  assert.equal($('diaglivebody').children.length,0);
  assert.equal($('diagliveexport').disabled,true);
  assert.match($('diaglivestatus').textContent,/ECU changed/);
});

test('live recording remains marked incomplete when the stream ends without cleanup',async()=>{
  const nodes={};const $=id=>nodes[id]||(nodes[id]=new Element());
  const p={id:'1627',signal_key:180,name:'A/T Oil Temperature No.1',unit:'°C'};
  const events=[{type:'started',job:'test',module:'transmission'},
    {type:'parameter',parameter:p,state:'supported'},
    {type:'sample',parameter:p,state:'live',value:'80.0',unit:'°C',at:'2026-12-25T03:00:00Z'}];
  let wire=Buffer.from(events.map(e=>JSON.stringify(e)).join('\n')+'\n');
  const context=vm.createContext({TextDecoder,document:{createElement:()=>new Element(),addEventListener:()=>{}},$,busy:false,
    transportValue:()=> 'sim://',setBusy:value=>{context.busy=value;context.updateDiagnosticButtons();},
    api:async()=>({ok:true,body:{getReader:()=>({read:async()=>{if(wire){const value=wire;wire=null;return {done:false,value};}return {done:true};},cancel:async()=>{}})}})});
  vm.runInContext(source,context);
  $('diaglivetarget').value='transmission';
  await context.startDiagnosticLive();
  const recording=JSON.parse(vm.runInContext('JSON.stringify(liveRecording)',context));
  assert.equal(recording.state,'incomplete');
  assert.equal(recording.events.length,1);
  assert.match($('diaglivestatus').textContent,/Stream ended before session cleanup/);
});

test('live recording export creates a JSON download',async()=>{
  const nodes={};const $=id=>nodes[id]||(nodes[id]=new Element());
  const p={id:'1627',signal_key:180,name:'A/T Oil Temperature No.1',unit:'°C'};
  const events=[{type:'started',job:'test',module:'transmission',source_sha256:'abc'},
    {type:'parameter',parameter:p,state:'supported'},
    {type:'sample',parameter:p,state:'live',value:'80.0',unit:'°C',at:'2026-12-25T03:00:00Z'},
    {type:'finished',state:'complete',detail:'Complete'}];
  let wire=Buffer.from(events.map(e=>JSON.stringify(e)).join('\n')+'\n');
  const blobs=[];const urls=[];const context=vm.createContext({TextDecoder,document:{createElement:()=>new Element(),addEventListener:()=>{}},$,busy:false,
    Blob:class {constructor(parts,options){this.parts=parts;this.type=options.type;blobs.push(this);}},
    URL:{createObjectURL:blob=>{urls.push(blob);return 'blob:test';},revokeObjectURL:()=>{}},
    setTimeout,transportValue:()=> 'sim://',setBusy:value=>{context.busy=value;context.updateDiagnosticButtons();},
    api:async()=>({ok:true,body:{getReader:()=>({read:async()=>{if(wire){const value=wire;wire=null;return {done:false,value};}return {done:true};},cancel:async()=>{}})}})});
  vm.runInContext(source,context);
  $('diaglivetarget').value='transmission';
  await context.startDiagnosticLive();
  $('diagliveexport').events.click();
  assert.equal(urls.length,1);
  const exported=JSON.parse(urls[0].parts[0]);
  assert.equal(exported.source_sha256,'abc');
  assert.equal(exported.events[0].value,'80.0');
  assert.equal(exported.module,'transmission');
});
