// Run on Linux with an isolated HOME and normal data directory. This uses
// the actual desktop web UI, HTTP server, local file tools and a mock model.
const assert=require('node:assert/strict'),http=require('node:http'),fs=require('node:fs'),os=require('node:os'),path=require('node:path'),{spawn}=require('node:child_process'),{chromium}=require('playwright');
(async()=>{
 if(process.platform==='win32'){console.log('Use native installer checks for Windows; isolated preview test runs on Linux only.');return}
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'tiny-default-workspace-')),home=path.join(root,'home'),config=path.join(root,'cfg'),custom=path.join(root,'project');
 const expected=path.join(home,'Documents','Tiny Helper'),data=path.join(config,'TinyHelper');fs.mkdirSync(home);fs.mkdirSync(custom);
 let calls=0,app,browser,page;
 const provider=http.createServer((req,res)=>{
  if(req.url==='/v1/models'){res.setHeader('Content-Type','application/json');return res.end(JSON.stringify({data:[{id:'fixture',context_length:8192,max_output_tokens:2048}]}))}
  if(req.url!=='/v1/chat/completions'){res.statusCode=404;return res.end()}
  let body='';req.on('data',b=>body+=b);req.on('end',()=>{
   const parsed=JSON.parse(body);assert.equal(parsed.model,'fixture');
   calls++;const delta=calls===1?{tool_calls:[{index:0,id:'write',type:'function',function:{name:'write_file',arguments:JSON.stringify({path:'default.txt',text:'verified-default-workspace'})}}]}:{content:'Verified default workspace.'};
   res.setHeader('Content-Type','text/event-stream');res.end('data: '+JSON.stringify({choices:[{index:0,delta,finish_reason:calls===1?'tool_calls':'stop'}]})+'\n\ndata: [DONE]\n\n');
  });
 });
 await new Promise(r=>provider.listen(0,'127.0.0.1',r));
 const endpoint='http://127.0.0.1:'+provider.address().port+'/v1';
 async function start(){app=spawn(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser'],{env:{...process.env,HOME:home,XDG_CONFIG_HOME:config},stdio:['ignore','pipe','pipe']});let output='';return new Promise((resolve,reject)=>{app.stdout.on('data',b=>{output+=b;const m=output.match(/http:\/\/127\.0\.0\.1:\d+\/#\w+/);if(m)resolve(m[0])});app.on('exit',c=>reject(Error('app exited '+c)));app.on('error',reject);setTimeout(()=>reject(Error('start timeout')),10000).unref()})}
 async function stop(){if(app){const p=app;app=null;await new Promise(r=>{if(p.exitCode!==null)return r();p.once('exit',r);p.kill()})}}
 async function choose(folder){await page.locator('#workspaceButton').click();await page.locator('#workspaceDraft').fill(folder);await page.locator('#applyWorkspace').click();await page.locator('#workspaceDialog').waitFor({state:'hidden'});assert.equal(await page.locator('#workspace').inputValue(),folder)}
 async function newChat(){const old=await page.evaluate(()=>state.active);await page.locator('#newChat').click();await page.waitForFunction(old=>state.active!==old&&!document.querySelector('#newChat').disabled,old);return page.evaluate(()=>state.active)}
 async function select(id){await page.evaluate(id=>historyRows.get(id).querySelector('.select-chat').click(),id);await page.waitForFunction(id=>state.active===id&&!document.querySelector('#newChat').disabled,id)}
 try{
  let url=await start();browser=await chromium.launch({executablePath:process.env.CHROME_PATH||undefined,headless:true,args:['--no-sandbox']});page=await browser.newPage({viewport:{width:1160,height:800}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(url);await page.locator('#onboardDiscover').waitFor();await page.locator('#onboardName').fill('Workspace local test');await page.locator('#onboardURL').fill(endpoint);await page.locator('#onboardDiscover').click();await page.locator('#onboardFinish').waitFor();await page.locator('#onboardFinish').click();await page.locator('#onboarding').waitFor({state:'hidden'});
  await page.waitForFunction(()=>state&&state.config.model==='fixture'&&!document.querySelector('#send').disabled);
  const original=await page.evaluate(()=>state.active);const initial=await page.locator('#workspace').inputValue();
  function verifyDedicated(p){const rel=path.relative(expected,p).split(path.sep);assert.equal(rel.length,2,'workspace must be date/chat');assert.match(rel[0],/^\d{4}-\d{2}-\d{2}$/);assert.match(rel[1],/^chat-[a-f0-9]{20}(-[0-9]+)?$/);assert.equal(fs.statSync(p).isDirectory(),true);return p}
  verifyDedicated(initial);
  assert.equal(calls,0);
  await page.locator('#prompt').fill('Write default.txt in the default workspace');await page.locator('#send').click();await page.getByText('Verified default workspace.',{exact:true}).waitFor();await page.waitForFunction(()=>!running&&!state.busy);assert.equal(fs.readFileSync(path.join(initial,'default.txt'),'utf8'),'verified-default-workspace');assert.equal(calls,2);
  await choose(custom);const blank=await newChat();const secondPath=verifyDedicated(await page.locator('#workspace').inputValue());assert.notEqual(secondPath,initial);assert.equal(await page.locator('#workspaceLabel').innerText(),'对话工作区');assert.equal(await page.locator('#workspaceButton').getAttribute('title'),secondPath);await select(original);assert.equal(await page.locator('#workspace').inputValue(),custom,'explicit project lost');
  await select(blank);await choose('');const third=await newChat();const thirdPath=verifyDedicated(await page.locator('#workspace').inputValue());assert.notEqual(thirdPath,initial);assert.notEqual(thirdPath,secondPath);await select(blank);assert.equal(await page.locator('#workspace').inputValue(),'');
  await stop();url=await start();await page.goto(url);await page.waitForFunction(()=>state&&state.active&&!document.querySelector('#newChat').disabled);assert.equal(await page.evaluate(()=>state.active),blank);assert.equal(await page.locator('#workspace').inputValue(),'','explicitly cleared chat reselected after restart');await select(original);assert.equal(await page.locator('#workspace').inputValue(),custom);await select(third);assert.equal(await page.locator('#workspace').inputValue(),thirdPath);assert.deepEqual(errors,[]);
  const saved=JSON.parse(fs.readFileSync(path.join(data,'state.json'),'utf8'));assert.equal(saved.chats.find(c=>c.id===blank).workspaceExplicit,true);assert.equal(saved.chats.find(c=>c.id===original).config.workspace,custom);assert.equal(saved.chats.find(c=>c.id===third).config.workspace,thirdPath);
  console.log('Default workspace PASS: new app selects directory automatically and model really writes; custom workspace stays isolated; every new chat uses default; explicit empty and custom survive restart; '+calls+' local mock requests only.');
 }finally{await browser?.close();await stop();await new Promise(r=>provider.close(r));fs.rmSync(root,{recursive:true,force:true})}
})().catch(e=>{console.error(e);process.exitCode=1});
