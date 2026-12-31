// End-to-end first-use output budget negotiation, through actual local server
// and rendered UI. The fixture never contacts a real model provider.
const assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path'),http=require('node:http'),{spawn}=require('node:child_process'),{chromium}=require('playwright');
(async()=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'tiny-output-limit-')),requests=[];
 const models=[{id:'unknown-low'},{id:'known-large',context_window:1048576,max_output_tokens:393216},{id:'unknown-unreported'}];
 const provider=http.createServer((req,res)=>{
  if(req.url==='/v1/models'){res.setHeader('Content-Type','application/json');return res.end(JSON.stringify({data:models}))}
  if(req.url!=='/v1/chat/completions'){res.statusCode=404;return res.end()}
  let chunks=[];req.on('data',d=>chunks.push(d));req.on('end',()=>{
   const b=JSON.parse(Buffer.concat(chunks)),out=b.max_tokens??b.max_completion_tokens;requests.push({model:b.model,out});
   if((b.model==='unknown-low'&&out>4096)||(b.model==='unknown-unreported'&&out>2048)){
    res.statusCode=400;res.setHeader('Content-Type','application/json');return res.end(JSON.stringify({error:{code:'invalid_value',param:'max_tokens',message:b.model==='unknown-low'?'max_tokens must be less than or equal to 4096':'max_tokens exceeds the supported maximum'}}))
   }
   res.setHeader('Content-Type','text/event-stream');res.end('data: '+JSON.stringify({choices:[{index:0,delta:{content:'Fixture response for '+b.model},finish_reason:'stop'}]})+'\n\ndata: '+JSON.stringify({choices:[],usage:{prompt_tokens:10,completion_tokens:5,total_tokens:15}})+'\n\ndata: [DONE]\n\n');
  })
 });await new Promise(r=>provider.listen(0,'127.0.0.1',r));
 let app,browser;
 try{
  const url=await new Promise((resolve,reject)=>{app=spawn(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser','--data-dir',dir],{stdio:['ignore','pipe','pipe']});let out='';app.stdout.on('data',b=>{out+=b;const m=out.match(/http:\/\/127\.0\.0\.1:\d+\/#\w+/);if(m)resolve(m[0])});app.on('error',reject);app.on('exit',c=>reject(Error('app exited '+c)));setTimeout(()=>reject(Error('start timeout')),10000).unref()});
  const [base,token]=url.split('#'),local=async()=>{const r=await fetch(base+'api/state',{headers:{'X-Tiny-Token':token}});assert.equal(r.status,200);return r.json()};
  browser=await chromium.launch({executablePath:process.env.CHROME_PATH||undefined,headless:true,args:['--no-sandbox']});
  const page=await browser.newPage({viewport:{width:1160,height:800},deviceScaleFactor:1});const errors=[];page.on('pageerror',e=>errors.push(e.message));await page.emulateMedia({reducedMotion:'reduce'});
  await page.goto(url);await page.locator('#onboardDiscover').waitFor();await page.locator('#onboardName').fill('Fixture service');await page.locator('#onboardURL').fill('http://127.0.0.1:'+provider.address().port+'/v1');await page.locator('#onboardDiscover').click();await page.locator('#onboardModels').waitFor({state:'visible'});
  await page.locator('#onboardModelList').getByRole('checkbox',{name:'known-large'}).check();await page.locator('#onboardModelList').getByRole('checkbox',{name:'unknown-unreported'}).check();await page.locator('#onboardFinish').click();await page.locator('#onboarding').waitFor({state:'hidden'});assert.equal(await page.locator('#output').inputValue(),'131072');
  await page.locator('#mode').selectOption('chat');
  async function pick(id){await page.locator('#modelButton').click();await page.locator('#modelQuery').fill(id);await page.getByRole('option',{name:id,exact:true}).click();assert.equal(await page.locator('#model').inputValue(),id)}
  async function send(prompt,answer){await page.locator('#prompt').fill(prompt);await page.locator('#send').click();if(answer)await page.getByText(answer,{exact:true}).waitFor();else await page.locator('.output-settings-btn').waitFor();await page.waitForFunction(()=>!running&&!state?.busy)}
  async function metrics(){if(!await page.locator('#metricsPanel').isVisible())await page.locator('#metricsToggle').click();await page.locator('#metricsPanel').waitFor()}
  await send('Try unknown lower budget', 'Fixture response for unknown-low');
  assert.deepEqual(requests,[{model:'unknown-low',out:131072},{model:'unknown-low',out:4096}]);
  assert.equal((await local()).config.output,131072);assert.equal(await page.locator('#output').inputValue(),'131072');
  await metrics();assert.match(await page.locator('#detailOutputBudget').textContent(),/4,?096/);assert.match(await page.locator('#detailOutputBudgetNote').textContent(),/131,?072/);
  await page.screenshot({path:'/tmp/tiny0713-output-metrics.png',animations:'disabled'});await page.locator('#metricOutputSettings').click();await page.locator('#settings').waitFor();assert.equal(await page.locator('#modelSettingsName').textContent(),'unknown-low');assert.equal(await page.locator('#output').inputValue(),'131072');await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});
  await page.reload();await page.waitForFunction(()=>document.querySelector('#model').value==='unknown-low');await metrics();assert.match(await page.locator('#detailOutputBudgetNote').textContent(),/131,?072/);await page.locator('#metricsClose').click();
  await pick('known-large');await metrics();assert.equal(await page.locator('#metricOutputSettings').isVisible(),false);await page.locator('#metricsClose').click();await send('Keep advertised large budget', 'Fixture response for known-large');assert.deepEqual(requests.at(-1),{model:'known-large',out:131072});assert.equal(requests.length,3);await metrics();assert.match(await page.locator('#detailOutputBudget').textContent(),/131,?072/);assert.doesNotMatch(await page.locator('#detailOutputBudgetNote').textContent(),/设置保留/);await page.locator('#metricsClose').click();
  await pick('unknown-unreported');await send('Try unknown budget with no stated bound');assert.deepEqual(requests.at(-1),{model:'unknown-unreported',out:131072});assert.equal(requests.length,4,'unclear limit must not guess or retry');
  assert.equal((await local()).config.output,131072);const button=page.locator('.output-settings-btn');assert.equal(await button.isEnabled(),true);await page.screenshot({path:'/tmp/tiny0713-output-error.png',animations:'disabled'});
  await pick('known-large');assert.equal(await button.isVisible(),false,'stale model action must not target other model');await pick('unknown-unreported');assert.equal(await button.isVisible(),true);
  // Error action survives reload and opens exact active model budget, without changing it.
  await page.waitForFunction(()=>state.config.model==='unknown-unreported');await page.reload();await button.waitFor({state:'visible'});await button.click();await page.locator('#settings').waitFor();assert.equal(await page.locator('#tabModel').getAttribute('aria-selected'),'true');assert.equal(await page.locator('#modelSettingsName').textContent(),'unknown-unreported');assert.equal(await page.locator('#output').inputValue(),'131072');assert.equal(await page.locator('#output').evaluate(n=>document.activeElement===n),true);
  await page.locator('#output').fill('2048');await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});assert.equal((await local()).config.output,2048);
  await send('Try configured lower budget','Fixture response for unknown-unreported');assert.deepEqual(requests.at(-1),{model:'unknown-unreported',out:2048});assert.equal(requests.length,5);assert.equal((await local()).config.output,2048);assert.deepEqual(errors,[]);
  console.log('Output limit browser PASS: exact one-shot 131072→4096, real request metrics and saved target survive reload, unaffected known-large 128K, nonnumeric error no retry, exact model settings action, manual repair success.');
 }finally{await browser?.close();if(app){await new Promise(resolve=>{if(app.exitCode!==null)return resolve();app.once('exit',resolve);app.kill()})}await new Promise(r=>provider.close(r));fs.rmSync(dir,{recursive:true,force:true})}
})().catch(e=>{console.error(e);process.exitCode=1});
