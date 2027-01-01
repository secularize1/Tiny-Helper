// Real standalone app; deterministic local provider, no external calls.
// Inspect usable desktop surfaces at typical window widths, including compact
// windows, while checking real controls rather than a static mockup.
const assert=require('node:assert/strict'), fs=require('node:fs'), os=require('node:os'), path=require('node:path'), http=require('node:http'), {spawn}=require('node:child_process'), {chromium}=require('playwright');
(async()=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'tiny-visual-')),work=path.join(dir,'workspace'), data=path.join(dir,'data');fs.mkdirSync(work);
 let app,browser,calls=0;
 const model='fixture/long-model-name-with-several-variants';
 const provider=http.createServer((req,res)=>{
  if(req.url==='/v1/models'){res.setHeader('Content-Type','application/json');return res.end(JSON.stringify({data:[{id:model,context_length:1048576,max_output_tokens:131072}]}))}
  if(req.url!=='/v1/chat/completions'){res.statusCode=404;return res.end()}
  req.resume();req.on('end',()=>{
   calls++;
   const delta= calls===1 ? {content:'先检查工作区，再整理数据。\n\n',tool_calls:[{index:0,id:'write-fixture',type:'function',function:{name:'write_file',arguments:JSON.stringify({path:'summary.md',text:'# 数据摘要\n完成检查。\n'})}}]} : {content:'已完成数据整理，并将结果保存到 `summary.md`。\n\n### 检查结果\n\n- 文件已创建，内容符合预期。\n- 未修改其他文件。\n\n| 文件 | 状态 |\n| --- | --- |\n| summary.md | 已创建 |\n\n可以在下方查看文件变更。'};
   res.setHeader('Content-Type','text/event-stream');res.end('data: '+JSON.stringify({choices:[{index:0,delta,finish_reason:calls===1?'tool_calls':'stop'}],usage:{prompt_tokens:350,completion_tokens:60,total_tokens:410}})+'\n\ndata: [DONE]\n\n')
  })
 });
 await new Promise(r=>provider.listen(0,'127.0.0.1',r));
 try{
  app=spawn(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser','--data-dir',data],{stdio:['ignore','pipe','pipe']});
  const url=await new Promise((resolve,reject)=>{let out='';app.stdout.on('data',b=>{out+=b;const m=out.match(/http:\/\/127\.0\.0\.1:\d+\/#\w+/);if(m)resolve(m[0])});app.on('exit',c=>reject(Error('app exited '+c)));setTimeout(()=>reject(Error('start timeout')),10000).unref()});
  const [base,token]=url.split('#');const api=async(ep,payload)=>{const r=await fetch(base+'api/'+ep,{method:payload===undefined?'GET':'POST',headers:{'X-Tiny-Token':token,'Content-Type':'application/json'},body:payload===undefined?undefined:JSON.stringify(payload)});assert.equal(r.status,200);return r.json()};
  let state=await api('profile/save',{name:'Local fixture',baseURL:'http://127.0.0.1:'+provider.address().port+'/v1'});const cfg={chatID:state.active,profileID:state.config.profileID,model,workspace:work,mode:'native',context:1048576,output:131072,steps:128,timeout:10,toolChars:3000,allowEdits:true};await api('models',cfg);await api('chat/settings',cfg);
  browser=await chromium.launch({executablePath:process.env.CHROME_PATH||undefined,headless:true,args:['--no-sandbox']});
  const page=await browser.newPage({viewport:{width:1320,height:860},deviceScaleFactor:1});const errors=[];page.on('pageerror',e=>errors.push(e.message));await page.goto(url);await page.locator('#modelButton').waitFor();await page.locator('#themeChoice').selectOption('light');
  const shot=async name=>{if(process.env.VISUAL_SCREEN_DIR){await page.screenshot({path:path.join(process.env.VISUAL_SCREEN_DIR,name+'.png'),animations:'disabled'})}};
  await shot('welcome-light');
  const fit=async(w,h)=>{
   await page.setViewportSize({width:w,height:h});
   const result=await page.evaluate(()=>{
    const ids=['modelButton','effortButton','mode','provider','workspaceButton','referenceButton','send','metricsToggle'];
    const boxes=ids.map(id=>[id,document.getElementById(id).getBoundingClientRect()]);
    const overflow=boxes.filter(([id,b])=>b.width<1||b.left<-1||b.top<-1||b.right>innerWidth+1||b.bottom>innerHeight+1).map(([id])=>id);
    const overlap=[];for(let i=0;i<boxes.length;i++)for(let j=i+1;j<boxes.length;j++){let [a,x]=boxes[i],[b,y]=boxes[j];if(Math.min(x.right,y.right)-Math.max(x.left,y.left)>1&&Math.min(x.bottom,y.bottom)-Math.max(x.top,y.top)>1)overlap.push(a+'/'+b)}
    return {overflow,overlap,body:document.documentElement.scrollWidth,viewport:innerWidth}
   });
   assert.deepEqual(result.overflow,[],w+' overflowing controls');assert.deepEqual(result.overlap,[],w+' overlapping controls');assert.ok(result.body<=w+1,w+' page width');
  };
  for(const w of [1320,1100,960,850,620,470,390,320])await fit(w,w<500?680:760);
  await shot('welcome-narrow');
  await page.setViewportSize({width:1320,height:860});
  await page.locator('#prompt').fill('检查工作区，生成一份简短的数据摘要。');await page.locator('#send').click();await page.waitForFunction(()=>!running&&document.querySelector('#thread').textContent.includes('可以在下方查看文件变更。'));
  assert.equal(fs.readFileSync(path.join(work,'summary.md'),'utf8'),'# 数据摘要\n完成检查。\n');assert.equal(calls,2);assert.equal(await page.locator('.activity-group[open]').count(),0);assert.equal(await page.locator('#thread .change-summary').isVisible(),true);
  await shot('conversation-light');await page.locator('#metricsToggle').click();await page.locator('#metricsPanel').waitFor();await shot('metrics-light');await page.keyboard.press('Escape');
  await page.locator('#themeChoice').selectOption('dark');await page.waitForFunction(()=>document.documentElement.dataset.theme==='dark');await shot('conversation-dark');
  for(const w of [1320,960,620,390,320])await fit(w,w<500?680:760);
  await shot('conversation-narrow');
  assert.deepEqual(errors,[]);
  console.log('Visual layout PASS: real app screenshots; light/dark, 320–1320px, no primary-control overlap or viewport overflow, real file action and collapsed activity, metrics.');
 }finally{await browser?.close();app?.kill();await new Promise(r=>provider.close(r));fs.rmSync(dir,{recursive:true,force:true})}
})().catch(e=>{console.error(e);process.exitCode=1})
