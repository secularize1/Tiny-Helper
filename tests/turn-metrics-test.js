// Actual local provider + Chromium. Counts are user submissions/model tool
// attempts and cumulative provider-reported token usage for the selected chat.
const assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path'),http=require('node:http'),{spawn}=require('node:child_process'),{chromium}=require('playwright');
(async()=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'tiny-turn-metrics-')),work=path.join(dir,'workspace');fs.mkdirSync(work);
 let app,browser,calls=0,releaseFinal,heldFinal;const finalHeld=new Promise(resolve=>heldFinal=resolve);
 const usage=(i,o,c,creation)=>({prompt_tokens:i,completion_tokens:o,total_tokens:i+o,...(c===undefined?{}:{prompt_tokens_details:{cached_tokens:c}}),...(creation===undefined?{}:{cache_creation_input_tokens:creation})});
 const provider=http.createServer((req,res)=>{res.setHeader('Content-Type','application/json');if(req.url==='/v1/models')return res.end(JSON.stringify({data:[{id:'fixture',context_length:131072,max_output_tokens:8192}]}));if(req.url!=='/v1/chat/completions'){res.statusCode=404;return res.end('{}')}let chunks=[];req.on('data',d=>chunks.push(d));req.on('end',()=>{const body=JSON.parse(Buffer.concat(chunks));calls++;const n=calls;
  const reply=(message,finish,usage)=>res.end(JSON.stringify({choices:[{message:{role:'assistant',...message},finish_reason:finish}],...(usage?{usage}:{})}));
  const write=(file,text,usage)=>reply({content:'',tool_calls:[{id:'tool-'+n,type:'function',function:{name:'write_file',arguments:JSON.stringify({path:file,text})}}]},'tool_calls',usage);
  if(n<=12)return write('fixture-'+n+'.txt','verified-'+n,n===1?usage(100,10,50):n===2?usage(300,20,0):undefined);
  if(n===13)return reply({content:'Twelve files complete.'},'stop',usage(1000,30));
  if(n===14)return write('verify.txt','actual runtime read',usage(200,40,100,50));
  if(n===15)return reply({content:'文件已写入。'},'stop',usage(100,5));
  if(n===16){assert.match(JSON.stringify(body.messages),/TINY HELPER RUNTIME VERIFICATION/);releaseFinal=()=>reply({content:'Readback complete.'},'stop',usage(600,10,300));heldFinal();return}
  res.statusCode=500;res.end('{}')
 })});
 await new Promise(r=>provider.listen(0,'127.0.0.1',r));
 try{
  const url=await new Promise((resolve,reject)=>{app=spawn(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser','--data-dir',path.join(dir,'data')],{stdio:['ignore','pipe','pipe']});let out='';app.stdout.on('data',b=>{out+=b;const m=out.match(/http:\/\/127\.0\.0\.1:\d+\/#\w+/);if(m)resolve(m[0])});app.on('error',reject);app.on('exit',reject);setTimeout(()=>reject(Error('app startup timeout')),10000).unref()});
  const [base,token]=url.split('#'),api=async()=>{const r=await fetch(base+'api/state',{headers:{'X-Tiny-Token':token}});assert.equal(r.status,200);return r.json()};
  browser=await chromium.launch({executablePath:process.env.CHROME_PATH||undefined,headless:true,args:['--no-sandbox']});const page=await browser.newPage({viewport:{width:1200,height:800},locale:'en-US'}),errors=[];page.on('pageerror',e=>errors.push(e.message));await page.emulateMedia({reducedMotion:'reduce'});await page.goto(url);await page.locator('#onboardDiscover').waitFor();
  const initial=await api();console.log('Fresh tool budget:',initial.config.steps);
  if(!process.env.TINY_BEFORE)assert.equal(initial.config.steps,128);
  await page.locator('#onboardURL').fill('http://127.0.0.1:'+provider.address().port+'/v1');await page.locator('#onboardDiscover').click();await page.locator('#onboardModels').waitFor();await page.locator('#onboardFinish').click();await page.locator('#onboarding').waitFor({state:'hidden'});
  await page.locator('#workspaceButton').click();await page.locator('#workspaceDraft').fill(work);await page.locator('#applyWorkspace').click();await page.locator('#workspaceDialog').waitFor({state:'hidden'});
  await page.locator('#settingsButton').click();await page.locator('#tabAgent').click();await page.locator('#steps').fill('12');await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});assert.equal((await api()).config.steps,12);
  const owner=(await api()).active;await page.locator('#prompt').fill('Create twelve fixture files in workspace');await page.locator('#send').click();await page.waitForFunction(()=>!running&&!state?.busy);
  console.log('First turn requests / footer:',calls,await page.locator('#metricSteps').textContent());
  if(process.env.TINY_BEFORE){assert.equal(calls,12);assert.equal(await page.locator('#metricSteps').textContent(),'12 轮 12 步');return}
  await page.getByText('Twelve files complete.',{exact:true}).waitFor();assert.equal(calls,13);for(let i=1;i<=12;i++)assert.equal(fs.readFileSync(path.join(work,'fixture-'+i+'.txt'),'utf8'),'verified-'+i);
  const metrics=async (rounds,steps,n,input,output,total,cache,reported)=>{
   await page.waitForFunction(({rounds,steps})=>document.querySelector('#metricSteps').textContent===rounds+' 轮 '+steps+' 步',{rounds,steps});
   await page.locator('#metricsToggle').click();assert.deepEqual(await page.locator('#detailSteps').textContent(),n+' / '+steps);
   assert.equal(await page.locator('#detailInput').textContent(),input);assert.equal(await page.locator('#detailOutput').textContent(),output);assert.equal(await page.locator('#detailTotal').textContent(),total);
   assert.equal(await page.locator('#metricCache').textContent(),cache);if(reported)assert.match(await page.locator('#detailCacheCoverage').textContent(),reported);
   await page.locator('#metricsClose').click();
  };
  await metrics(1,12,13,'1,400','60','1,460','缓存 13%*',/400 输入 tok.*2\/13/);
  // Second turn deliberately needs one framework-only readback. Leave its
  // final request pending while switching chats; the other chat must stay 0.
  await page.locator('#prompt').fill('创建 verify.txt，写完重新读取确认');await page.locator('#send').click();await Promise.race([finalHeld,new Promise((_,reject)=>setTimeout(()=>reject(Error('readback not performed')),10000))]);
  await page.locator('#newChat').click();await page.waitForFunction(id=>state.active!==id,owner);const other=(await api()).active;
  await metrics(0,0,0,'—','—','—','缓存 —');
  await page.locator('.chat-row .select-chat').filter({hasText:'Create twelve fixture files'}).click();await page.waitForFunction(id=>state.active===id,owner);
  await page.waitForFunction(()=>document.querySelector('#metricSteps').textContent==='2 轮 13 步');releaseFinal();await page.getByText('Readback complete.',{exact:true}).waitFor();await page.waitForFunction(()=>!running&&!state?.busy);
  assert.equal(fs.readFileSync(path.join(work,'verify.txt'),'utf8'),'actual runtime read');assert.equal(calls,16);
  await metrics(2,13,16,'2,300','115','2,415','缓存 38%*',/1,200 输入 tok.*4\/16/);
  await page.locator('#metricsToggle').click();assert.match(await page.locator('#detailCacheCreation').textContent(),/50 tok.*1\/16/);assert.match(await page.locator('#detailStepExcluded').textContent(),/框架自动 1 次/);await page.locator('#metricsClose').click();
  await page.locator('.chat-row .select-chat').filter({hasText:'新对话'}).click();await page.waitForFunction(id=>state.active===id,other);await metrics(0,0,0,'—','—','—','缓存 —');
  await page.reload();await page.waitForFunction(id=>state?.active===id,other);await metrics(0,0,0,'—','—','—','缓存 —');
  await page.locator('.chat-row .select-chat').filter({hasText:'Create twelve fixture files'}).click();await page.waitForFunction(id=>state.active===id,owner);
  await metrics(2,13,16,'2,300','115','2,415','缓存 38%*',/1,200 输入 tok.*4\/16/);
  await page.reload();await page.waitForFunction(id=>state?.active===id,owner);await metrics(2,13,16,'2,300','115','2,415','缓存 38%*',/1,200 输入 tok.*4\/16/);
  // Explicit old-style limits stay editable, including values above the old
  // 100 cap; a deliberate click restores the new default.
  await page.locator('#settingsButton').click();await page.locator('#tabAgent').click();await page.locator('#steps').fill('512');await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});assert.equal((await api()).config.steps,512);
  await page.locator('#settingsButton').click();await page.locator('#tabAgent').click();await page.locator('#defaultToolSteps').click();await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});assert.equal((await api()).config.steps,128);assert.deepEqual(errors,[]);
  console.log('Turn metrics PASS: 12 actual sequential tools + final at exact budget, 2 user turns / 13 tool steps / 16 API requests, 2,300 input + 115 output = 2,415 total, weighted 450/1,200 cache hit (38%, partial), cache creation 50, framework read separate, new/reload/switch/background isolated, max512/reset128.');
 }finally{releaseFinal?.();await browser?.close();if(app)await new Promise(resolve=>{if(app.exitCode!==null)return resolve();app.once('exit',resolve);app.kill()});await new Promise(r=>provider.close(r));fs.rmSync(dir,{recursive:true,force:true})}
})().catch(e=>{console.error(e);process.exitCode=1});
