const assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path'),http=require('node:http');
const {spawn}=require('node:child_process'),{chromium}=require('playwright');
const gate=()=>{let release;const wait=new Promise(r=>release=r);return {wait,release}};
(async()=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'tiny-active-nav-')),work=path.join(dir,'work'),data=path.join(dir,'data');
 fs.mkdirSync(work);fs.writeFileSync(path.join(work,'sample.txt'),'old\n');
 const requests=[],first=gate(),tool=gate(),afterTool=gate(),cancel=gate();
 let app,browser;
 const provider=http.createServer((req,res)=>{
  if(req.url.endsWith('/models')){res.setHeader('Content-Type','application/json');res.end(JSON.stringify({data:[{id:'fixture',context_length:65536,max_output_tokens:8192}]}));return}
  let body='';req.on('data',b=>body+=b);req.on('end',async()=>{
   const d=JSON.parse(body);requests.push(d);const n=requests.length;
   res.writeHead(200,{'Content-Type':'text/event-stream'});
   const chunk=(delta,finish_reason=null)=>{if(!res.destroyed)res.write('data: '+JSON.stringify({choices:[{index:0,delta,finish_reason}]})+'\n\n')};
   const done=()=>{if(!res.destroyed){chunk({},'stop');res.end('data: [DONE]\n\n')}};
   if(n===1){chunk({content:'ALPHA_BEGIN'});await first.wait;chunk({content:'_ALPHA_END'});done()}
   else if(n===2){chunk({content:'BETA_ONLY'});done()}
   else if(n===3){await tool.wait;chunk({tool_calls:[{index:0,id:'edit1',type:'function',function:{name:'write_file',arguments:JSON.stringify({path:'sample.txt',text:'new\n'})}}]},'tool_calls');if(!res.destroyed)res.end('data: [DONE]\n\n')}
   else if(n===4){await afterTool.wait;chunk({content:'TOOL_COMPLETE'});done()}
   else if(n===5){chunk({content:'CANCEL_BEGIN'});await cancel.wait;done()}
   else{chunk({content:'unexpected'});done()}
  })
 });
 await new Promise(r=>provider.listen(0,'127.0.0.1',r));
 try{
  app=spawn(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser','--data-dir',data],{stdio:['ignore','pipe','pipe']});
  const url=await new Promise((resolve,reject)=>{let out='';app.stdout.on('data',b=>{out+=b;const m=out.match(/http:\/\/127\.0\.0\.1:\d+\/#\w+/);if(m)resolve(m[0])});app.on('exit',c=>reject(Error('app exited '+c)));setTimeout(()=>reject(Error('app timeout')),10000).unref()});
  const [base,token]=url.split('#');
  const apiRaw=(endpoint,payload)=>fetch(base+'api/'+endpoint,{method:payload===undefined?'GET':'POST',headers:{'X-Tiny-Token':token,'Content-Type':'application/json'},body:payload===undefined?undefined:JSON.stringify(payload)});
  const api=async(endpoint,payload)=>{const r=await apiRaw(endpoint,payload);assert.equal(r.status,200,endpoint+': '+(r.status!==200?await r.text():''));return r.json()};
  let state=await api('profile/save',{name:'Fixture',baseURL:'http://127.0.0.1:'+provider.address().port+'/v1'}),owner=state.active;
  const cfg={chatID:owner,profileID:state.config.profileID,model:'fixture',workspace:work,mode:'chat',context:8192,output:1024,steps:8,timeout:10,toolChars:3000,allowEdits:false};
  await api('models',cfg);await api('chat/settings',cfg);
  browser=await chromium.launch({executablePath:process.env.CHROME_PATH||'/tmp/chromium',headless:true,args:['--no-sandbox']});
  const page=await browser.newPage({viewport:{width:1200,height:760}}),errors=[];
  page.on('pageerror',e=>errors.push(e.message));await page.goto(url);await page.locator('#modelButton').waitFor();
  const wait=(fn,arg)=>page.waitForFunction(fn,arg,{timeout:15000});const sel=()=>api('state');const send=async t=>{await page.locator('#prompt').fill(t);await page.locator('#send').click()};const select=async id=>{await page.evaluate(id=>chatAction('select',{id}),id);await wait(id=>state.active===id,id)};
  const body=()=>page.locator('#thread').innerText();const waitText=t=>wait(t=>document.querySelector('#thread').textContent.includes(t),t);
  await send('Owner alpha');await waitText('ALPHA_BEGIN');
  if(process.env.ACTIVE_NAV_BEFORE==='1'){
   assert.equal(await page.locator('#newChat').isDisabled(),true);assert.equal(await page.locator('#settingsButton').isDisabled(),true);
   const resp=await apiRaw('chat/new',{});assert.equal(resp.status,409);
   console.log('Baseline reproduced: new chat and settings disabled; server /chat/new 409 during real streamed response.');first.release();return
  }
  assert.equal(await page.locator('#newChat').isDisabled(),false);assert.equal(await page.locator('#settingsButton').isDisabled(),false);
  // Safe settings while the active task continues; not a change to its wire snapshot.
  await page.locator('#settingsButton').click();await page.locator('#tabAgent').click();await page.locator('#steps').fill('9');
  assert.equal(await page.locator('#saveProfile').isDisabled(),true);await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});
  assert.equal((await sel()).config.steps,9);
  await page.locator('#newChat').click();await wait(id=>state.active!==id,owner);const other=(await sel()).active;
  assert.equal((await sel()).runChatID,owner);assert.equal(await page.locator('#backgroundTask').isVisible(),true);assert.equal(await page.locator('#send').isDisabled(),true);assert.equal(await page.locator('#stop').isVisible(),false);
  assert.ok(!(await body()).includes('ALPHA_BEGIN'));await page.locator('#prompt').fill('Beta unsent draft');
  await page.setViewportSize({width:390,height:700});const chip=await page.locator('#returnTask').boundingBox();assert.ok(chip&&chip.x>=0&&chip.x+chip.width<=391);await page.setViewportSize({width:1200,height:760});
  await page.locator('#returnTask').click();await wait(id=>state.active===id,owner);await waitText('ALPHA_BEGIN');assert.equal(await page.locator('.assistant-block').count(),1);
  // A new chat can be selected again before the stream ends; its draft survives.
  await select(other);assert.equal(await page.locator('#prompt').inputValue(),'Beta unsent draft');
  first.release();await wait(()=>!running&&!state.busy);assert.ok(!(await body()).includes('ALPHA_END'));assert.equal(await page.locator('#prompt').inputValue(),'Beta unsent draft');
  const bState=await sel();assert.equal(bState.events.length,0);assert.equal(bState.active,other);
  await select(owner);await waitText('ALPHA_BEGIN_ALPHA_END');assert.equal(await page.locator('.assistant-block').count(),1);
  assert.equal((await sel()).events.filter(e=>e.kind==='text').map(e=>e.text).join(''),'ALPHA_BEGIN_ALPHA_END');
  await select(other);await page.locator('#settingsButton').click();await page.locator('#tabModel').click();await page.locator('#context').fill('16384');await page.locator('#output').fill('2048');await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});
  await page.locator('#send').click();await waitText('BETA_ONLY');await wait(()=>!running&&!state.busy);
  assert.equal(requests[0].max_tokens,1024);assert.equal(requests[1].max_tokens,2048);assert.ok(JSON.stringify(requests[1].messages).includes('Beta unsent draft'));assert.ok(!JSON.stringify(requests[1].messages).includes('Owner alpha'));assert.ok(!(await body()).includes('ALPHA'));
  // The owner can background an agent task before it obtains an approval.
  await select(owner);await api('chat/settings',{...cfg,mode:'native',allowEdits:false,workspace:work});await page.reload();await wait(()=>!!state);
  await send('Replace sample file');await wait(()=>running&&!submitting);await select(other);tool.release();
  await wait(()=>document.querySelector('#backgroundTaskLabel').textContent.includes('待审批'));
  assert.equal(fs.readFileSync(path.join(work,'sample.txt'),'utf8'),'old\n');
  const pending=await page.evaluate(()=>localRun?.pending);assert.ok(pending);
  assert.equal((await apiRaw('approve',{id:pending,allow:true})).status,409);
  assert.equal((await apiRaw('approval-review',{id:pending})).status,404);
  await page.locator('#returnTask').click();await wait(id=>state.active===id,owner);await page.locator('.approval-live').waitFor();
  const review=await api('approval-review',{id:pending});assert.equal(review.before,'old\n');assert.equal(review.after,'new\n');
  await page.getByRole('button',{name:'允许这次',exact:true}).click();
  // Wait for actual tool output, confirm only original workspace changed once.
  for(let i=0;i<100&&requests.length<4;i++)await new Promise(r=>setTimeout(r,40));
  assert.equal(requests.length,4);assert.equal(fs.readFileSync(path.join(work,'sample.txt'),'utf8'),'new\n');
  await select(other);afterTool.release();await wait(()=>!running&&!state.busy);assert.ok(!(await body()).includes('TOOL_COMPLETE'));
  await select(owner);await waitText('TOOL_COMPLETE');const ownerState=await sel();assert.equal(ownerState.events.filter(e=>e.kind==='file_change').length,1);assert.equal(ownerState.undoIDs.length,1);
  // Cancel a running owner after navigating away and back, then reload durable history.
  await api('chat/settings',{...cfg,mode:'chat'});await page.reload();await wait(()=>!!state);await send('Cancel owner turn');await waitText('CANCEL_BEGIN');await select(other);await page.locator('#returnTask').click();await wait(id=>state.active===id,owner);await page.locator('#stop').click();cancel.release();await wait(()=>!running&&!state.busy);
  const cancelled=await sel();assert.equal(cancelled.events.filter(e=>e.kind==='notice'&&e.text==='已停止').length,1);
  await page.locator('#prompt').fill('Owner unsent reload draft');await page.reload();await wait(()=>!!state);await waitText('ALPHA_BEGIN_ALPHA_END');assert.equal(await page.locator('#prompt').inputValue(),'Owner unsent reload draft');assert.ok((await body()).includes('TOOL_COMPLETE'));await select(other);await waitText('BETA_ONLY');assert.ok(!(await body()).includes('CANCEL_BEGIN'));assert.deepEqual(errors,[]);
  console.log('Active navigation PASS: real delayed stream, safe settings save, isolated chat/draft, request budgets, background approval+review scoping, file undo, stop, durable history reload; one execution slot.');
 }finally{first.release();tool.release();afterTool.release();cancel.release();await browser?.close();app?.kill();await new Promise(r=>provider.close(r));fs.rmSync(dir,{recursive:true,force:true})}
})().catch(e=>{console.error(e);process.exitCode=1})
