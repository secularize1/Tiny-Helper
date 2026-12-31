// Actual desktop HTTP/UI fixture: real file tools, local mock provider only.
// No paid API, credentials, optional plugins or production workspaces.
const assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path'),http=require('node:http'),{spawn}=require('node:child_process'),{chromium}=require('playwright');
(async()=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'tiny-change-review-')),work=path.join(dir,'work'),data=path.join(dir,'data');fs.mkdirSync(work);
 const original=Array.from({length:180},(_,i)=>'old line '+i+'\n').join(''),replacement=Array.from({length:180},(_,i)=>'new line '+i+'\n').join('');fs.writeFileSync(path.join(work,'huge.txt'),original);
 let calls=0,app,browser;
 const provider=http.createServer((req,res)=>{
  if(req.url==='/v1/models'){res.setHeader('Content-Type','application/json');return res.end(JSON.stringify({data:[{id:'fixture',context_length:16384,max_output_tokens:4096}]}))}
  let all=[];req.on('data',b=>all.push(b));req.on('end',()=>{
   const body=JSON.parse(Buffer.concat(all));assert.equal(body.model,'fixture');calls++;res.setHeader('Content-Type','text/event-stream');
   const send=(delta,finish)=>res.write('data: '+JSON.stringify({choices:[{index:0,delta,...(finish?{finish_reason:finish}:{})}]})+'\n\n');
   const call=(name,args)=>{send({tool_calls:[{index:0,id:'fixture-'+calls,type:'function',function:{name,arguments:JSON.stringify(args)}}]},'tool_calls');res.end('data: [DONE]\n\n')};
   if(calls===1){send({reasoning_content:'Fixture trace, collapsed by default'});return call('write_file',{path:'a.txt',text:'one\ntwo\nthree\n'})}
   if(calls===2)return setTimeout(()=>call('edit_file',{path:'a.txt',edits:[{old:'two',new:'TWO'}]}),900);
   if(calls===3)return call('write_file',{path:'huge.txt',text:replacement});
   if(calls===4)return call('edit_file',{path:'missing.txt',edits:[{old:'not here',new:'wrong'}]});
   if(calls===5)return setTimeout(()=>{send({content:'Fixture finished.'},'stop');res.end('data: [DONE]\n\n')},250);
   throw Error('unexpected mock call '+calls);
  });
 });
 await new Promise(r=>provider.listen(0,'127.0.0.1',r));
 try{
  app=spawn(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser','--data-dir',data],{stdio:['ignore','pipe','pipe']});
  const url=await new Promise((resolve,reject)=>{let out='';app.stdout.on('data',b=>{out+=b;const m=out.match(/http:\/\/127\.0\.0\.1:\d+\/#\w+/);if(m)resolve(m[0])});app.on('error',reject);app.on('exit',c=>reject(Error('app exited '+c)));setTimeout(()=>reject(Error('start timeout')),10000).unref()});
  const [base,token]=url.split('#');const api=async(endpoint,payload)=>{const r=await fetch(base+'api/'+endpoint,{method:payload===undefined?'GET':'POST',headers:{'X-Tiny-Token':token,'Content-Type':'application/json'},body:payload===undefined?undefined:JSON.stringify(payload)});assert.equal(r.status,200,endpoint);return r.json()};
  let state=await api('profile/save',{name:'Local fixture',baseURL:'http://127.0.0.1:'+provider.address().port+'/v1'});const cfg={chatID:state.active,profileID:state.config.profileID,model:'fixture',workspace:work,mode:'native',context:16384,output:4096,steps:8,timeout:10,toolChars:3000,allowEdits:true};await api('models',cfg);await api('chat/settings',cfg);
  browser=await chromium.launch({executablePath:process.env.CHROME_PATH||undefined,headless:true,args:['--no-sandbox']});
  const page=await browser.newPage({viewport:{width:1160,height:800},deviceScaleFactor:1});const errors=[];page.on('pageerror',e=>errors.push(e.message));await page.goto(url);await page.locator('#model option[value="fixture"]').waitFor({state:'attached'});await page.locator('#themeChoice').selectOption('light');await page.locator('#prompt').fill('Create a.txt, then edit it; change huge.txt and attempt the fixture edit.');await page.locator('#send').click();
  const dock=page.locator('#changeReviewDock .change-chip');await dock.waitFor({state:'visible',timeout:10000});assert.equal(await dock.locator('.delta-add').textContent(),'+3');assert.equal(await dock.locator('.delta-remove').textContent(),'−0');assert.equal(await page.locator('.reasoning-card[open]').count(),0);assert.equal(await page.locator('#thread .diff-box').count(),0);const liveRect=await dock.boundingBox();assert(liveRect.width<260,'live pill stretched');await page.screenshot({path:path.join(os.tmpdir(),'tiny077-live-pill.png'),animations:'disabled'});
  await dock.click();await page.locator('#changesDialog').waitFor();assert.equal(await page.locator('#reviewDetail .diff-box').count(),0);await page.locator('#reviewFiles .review-file[data-review-path="a.txt"]').click();assert.equal(await page.locator('#reviewDetail .diff-line.add').count(),3);
  // Keep the modal open as more actual operations execute and the final
  // same-chat refresh rehydrates the transcript; selection should survive.
  await page.waitForFunction(()=>typeof running!=='undefined'&&!running&&document.querySelector('.change-summary'),null,{timeout:18000});
  assert.equal(await page.locator('#changesDialog').isVisible(),true);assert.equal(await page.locator('#reviewFiles .review-file').count(),2);assert.equal(await page.locator('#reviewFiles .review-file[data-review-path="a.txt"]').getAttribute('aria-pressed'),'true');assert.equal(await page.locator('#reviewDetail .review-operation[aria-pressed="true"]').textContent(),'第 1 次');assert.equal(await page.locator('#reviewDetail .diff-line.add').count(),3);assert.equal(await page.locator('#reviewOverview .delta-add').textContent(),'+4');assert.equal(await page.locator('#reviewOverview .delta-remove').textContent(),'−1');assert.match(await page.locator('#reviewOverview').textContent(),/部分未计数/);assert.equal(await page.locator('#reviewFiles .review-file[data-review-path="huge.txt"] .delta-add').count(),0);
  await page.locator('#reviewDetail .review-operation').last().click();assert.match(await page.locator('#reviewDetail .diff-line.remove').textContent(),/two/);assert.match(await page.locator('#reviewDetail .diff-line.add').textContent(),/TWO/);
  await page.screenshot({path:path.join(os.tmpdir(),'tiny077-multifile-review-light.png'),animations:'disabled'});
  await page.locator('#reviewFiles .review-file[data-review-path="huge.txt"]').click();assert.match(await page.locator('#reviewDetail .diff-meta').textContent(),/未计数/);await page.keyboard.press('Control+k');assert.equal(await page.locator('#palette').isVisible(),false);await page.keyboard.press('Escape');await page.locator('#changesDialog').waitFor({state:'hidden'});assert.equal(await page.locator('.change-summary').count(),1);assert.equal(await page.locator('#changeReviewDock').isVisible(),false);assert.equal(await page.locator('#thread .diff-box').count(),0);assert.equal(await page.locator('.change-summary').evaluate(n=>document.activeElement===n),true);
  assert.equal(fs.readFileSync(path.join(work,'a.txt'),'utf8'),'one\nTWO\nthree\n');assert.equal(fs.readFileSync(path.join(work,'huge.txt'),'utf8'),replacement);assert.equal(fs.existsSync(path.join(work,'missing.txt')),false);assert.equal(calls,5);
  await page.locator('.change-summary').scrollIntoViewIfNeeded();const pillRect=await page.locator('.change-summary').boundingBox();assert(pillRect.width<300,'completed pill stretched');console.log('Compact chip dimensions:',liveRect.width+'×'+liveRect.height,pillRect.width+'×'+pillRect.height);await page.locator('#prompt').focus();await page.screenshot({path:path.join(os.tmpdir(),'tiny077-multifile-pill-light.png'),animations:'disabled'});
  await page.locator('#themeChoice').selectOption('dark');await page.waitForFunction(()=>document.documentElement.dataset.theme==='dark');await page.screenshot({path:path.join(os.tmpdir(),'tiny077-multifile-pill-dark.png'),animations:'disabled'});
  await page.locator('.change-summary').click();await page.locator('#reviewFiles .review-file[data-review-path="a.txt"]').click();await page.screenshot({path:path.join(os.tmpdir(),'tiny077-multifile-review-dark.png'),animations:'disabled'});
  await page.setViewportSize({width:390,height:650});await page.waitForTimeout(100);const rect=await page.locator('#changesDialog').boundingBox();assert(rect.x>=0&&rect.y>=0&&rect.x+rect.width<=390&&rect.y+rect.height<=650,'review overflow narrow viewport');await page.screenshot({path:path.join(os.tmpdir(),'tiny077-multifile-review-narrow.png'),animations:'disabled'});
  await page.keyboard.press('Escape');await page.reload();await page.locator('.change-summary').waitFor();assert.equal(await page.locator('.reasoning-card[open]').count(),0);assert.equal(await page.locator('#thread .diff-box').count(),0);
  assert.deepEqual(errors,[]);
  console.log('Change review E2E PASS: real create/edit/unknown/failed tools, exact subset counts, one compact pill, lazy per-operation diffs, live review preserved on final refresh, focus/Escape, dark/narrow, history.');
 }finally{if(browser)await browser.close();if(app&&!app.killed)app.kill();await new Promise(r=>provider.close(r));fs.rmSync(dir,{recursive:true,force:true})}
})().catch(e=>{console.error(e);process.exitCode=1});
