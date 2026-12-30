const {chromium}=require('playwright');
const http=require('http'),fs=require('fs'),path=require('path'),os=require('os'),{spawn,execFile}=require('child_process');
(async()=>{
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'tiny-desktop-test-')),project=path.join(root,'project'),data=path.join(root,'data');fs.mkdirSync(project);fs.writeFileSync(path.join(project,'note.txt'),'hello original\nsecond old');
 let calls=0,modelCalls=0;
 const provider=http.createServer((req,res)=>{
  if(req.headers.authorization!=='Bearer browser-fixture'){res.writeHead(401);return res.end('{"error":{"message":"Wrong key","code":"invalid_api_key"}}')}
  if(req.url==='/v1/models'){modelCalls++;res.setHeader('Content-Type','application/json');return res.end(JSON.stringify({data:[{id:'gemma4',context_length:16384,max_output_tokens:4096},{id:'qwen35',context_length:16384,max_output_tokens:4096}]}))}
  let chunks=[];req.on('data',d=>chunks.push(d));req.on('end',()=>{
   const body=JSON.parse(Buffer.concat(chunks));calls++;if(body.reasoning_effort!=='high')throw Error('reasoning strength not forwarded');
   res.setHeader('Content-Type','text/event-stream');
   function send(o){res.write('data: '+JSON.stringify(o)+'\n\n')}
   function tool(id,args){send({choices:[{index:0,delta:{tool_calls:[{index:0,id,type:'function',function:{name:'workspace',arguments:JSON.stringify(args)}}]},finish_reason:'tool_calls'}]})}
   if(calls===1){send({choices:[{index:0,delta:{reasoning_content:'模拟工具判断片段'}}]});tool('call_glob',{op:'glob',query:'**/*.txt'})}
   else if(calls===2){if(!body.messages.at(-1).content.includes('note.txt'))throw Error('missing glob result');if(JSON.stringify(body.messages).includes('模拟工具判断片段'))throw Error('reasoning replayed into prompt');tool('call_search',{op:'search',query:'original|old',regex:true,filter:'*.txt'})}
   else if(calls===3){if(!body.messages.at(-1).content.includes('second old'))throw Error('missing search');tool('call_read',{op:'read',path:'note.txt'})}
   else if(calls===4){if(!body.messages.at(-1).content.includes('hello original'))throw Error('missing read');tool('call_edit',{op:'edit',path:'note.txt',edits:[{old:'original',new:'verified'},{old:'second old',new:'second new'}]})}
   else if(calls===5){if(!body.messages.at(-1).content.includes('OK:'))throw Error('missing edit');tool('call_run',{op:'run',command:'printf HELPER_START; sleep 2; printf HELPER_OK'})}
   else if(calls===6){if(!body.messages.at(-1).content.includes('HELPER_OK'))throw Error('missing command output');tool('call_repeat',{op:'run',command:'printf HELPER_START; sleep 2; printf HELPER_OK'})}
   else if(calls===8){tool('call_cancel',{op:'run',command:'printf LIVE_CANCEL; (sleep 5; echo orphan > sentinel.txt) & wait'})}
   else if(calls===9){const args=[{op:'edit',path:'note.txt',old:'verified',new:'recovered'},{op:'edit',path:'note.txt',old:'second new',new:'second unknown'},{op:'read',path:'note.txt'}];send({choices:[{index:0,delta:{tool_calls:args.map((a,i)=>({index:i,id:'crash_'+i,type:'function',function:{name:'workspace',arguments:JSON.stringify(a)}}))},finish_reason:'tool_calls'}]})}
   else {if(!body.messages.at(-1).content.includes('HELPER_OK'))throw Error('missing repeated output');if(body.model!=='gemma4')throw Error('model selection not forwarded');const content='## 已完成修改并检查。\n\n**修改成功**，使用 `note.txt`。\n\n- 读取文件\n- 修改文本\n\n| 项目 | 状态 |\n| --- | --- |\n| 验证 | 通过 |\n\n```python\nprint("verified")\n```\n\n<img src=x onerror=alert(1)>\n\n![远程图片](https://example.com/x.png)\n\n[参考链接](https://example.com/)';send({choices:[{index:0,delta:{reasoning_content:'模拟模型推理片段 A'}}]});return setTimeout(()=>{send({choices:[{index:0,delta:{reasoning_content:' 与 B'}}]});send({choices:[{index:0,delta:{content:content.slice(0,30)}}]});send({choices:[{index:0,delta:{content:content.slice(30)},finish_reason:'stop'}]});send({choices:[],usage:{prompt_tokens:350,completion_tokens:8,total_tokens:358}});res.end('data: [DONE]\n\n')},180)}
   res.end('data: [DONE]\n\n')
  });
 });
 await new Promise(resolve=>provider.listen(0,'127.0.0.1',resolve));
 let proc,browser;
 async function launch(){
  proc=spawn(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser','--data-dir',data],{stdio:['ignore','pipe','pipe']});
  return new Promise((resolve,reject)=>{let s='';proc.stdout.on('data',b=>{s+=b;let m=s.match(/http:\/\/127\.0\.0\.1:\d+\/#\w+/);if(m)resolve(m[0])});proc.on('error',reject);proc.on('exit',code=>reject(Error('app exited '+code)));setTimeout(()=>reject(Error('start timeout')),10000).unref()})
 }
 async function ready(page){await page.waitForFunction(()=>document.querySelectorAll('#provider option').length>0)}
 try{
  let url=await launch();browser=await chromium.launch({executablePath:process.env.CHROME_PATH||undefined,headless:true,args:['--no-sandbox']});
  const page=await browser.newPage({viewport:{width:1160,height:800},deviceScaleFactor:1.5});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(url);await ready(page);
  const choices=await page.locator('#model option').allTextContents();
  if(!choices.includes('Gemma 4 E2B')||!choices.includes('Qwen3.5-4B')||await page.locator('#model').evaluate(n=>n.tagName)!=='SELECT')throw Error('preset model picker invalid');
  await page.locator('#model').selectOption('gemma4');
  await page.screenshot({path:path.join(os.tmpdir(),'tiny-new-welcome.png'),animations:'disabled'});
  await page.locator('#settingsButton').click();await page.locator('#addProfile').click();await page.locator('#profileName').fill('测试连接');await page.locator('#baseURL').fill('http://127.0.0.1:'+provider.address().port+'/v1');await page.locator('#apiKey').fill('browser-fixture');
  await page.evaluate(()=>{document.querySelector('#connect').click();document.querySelector('#connect').click()});await page.waitForFunction(()=>document.querySelector('#connectStatus').textContent.includes('已连接'));
  await page.locator('#model option[value="qwen35"]').waitFor({state:'attached'});
  if(await page.locator('#model').inputValue()!=='gemma4'||modelCalls!==1||await page.locator('#provider option').count()!==2)throw Error('model discovery or duplicate profile failed: '+JSON.stringify({model:await page.locator('#model').inputValue(),modelCalls,profiles:await page.locator('#provider option').allTextContents()}));
  await page.screenshot({path:path.join(os.tmpdir(),'tiny-settings.png'),animations:'disabled'});
  await page.locator('#tabAgent').click();await page.locator('#workspace').fill(project);await page.locator('#doneSettings').click();await page.locator('#settings').waitFor({state:'hidden'});
  await page.locator('#model').selectOption('qwen35');await page.locator('#model').selectOption('gemma4');await page.locator('#effortButton').click();await page.locator('[data-level="2"]').click();
  await page.route('**/api/chat/settings',async route=>{await new Promise(r=>setTimeout(r,250));await route.continue()});await page.locator('#prompt').fill('请阅读 note.txt 并修改 original 为 verified');await page.evaluate(()=>{document.querySelector('#send').click();document.querySelector('#send').click();document.querySelector('#prompt').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true}))});
  await page.getByRole('button',{name:'允许这次'}).waitFor({timeout:10000});if(fs.readFileSync(path.join(project,'note.txt'),'utf8')!=='hello original\nsecond old')throw Error('edited prematurely');
  const beforeDuplicate=fs.readFileSync(path.join(data,'state.json'));await new Promise((resolve,reject)=>execFile(process.env.TINY_BIN||path.resolve('TinyHelper-linux'),['--no-browser','--data-dir',data],{timeout:5000},(err,stdout,stderr)=>{if(!err||err.killed||stdout.includes('http://')||!stderr.includes('已在使用此数据目录'))return reject(Error('duplicate app did not fail safely: '+String(err)+' '+stdout+' '+stderr));resolve()}));if(!beforeDuplicate.equals(fs.readFileSync(path.join(data,'state.json'))))throw Error('duplicate app rewrote active state');
  await page.getByRole('button',{name:'允许这次'}).click();await page.getByRole('button',{name:'本对话允许同一命令'}).waitFor({timeout:10000});await page.getByRole('button',{name:'本对话允许同一命令'}).click();await page.locator('.terminal-output').filter({hasText:'HELPER_START'}).first().waitFor({timeout:10000});if((await page.locator('.terminal-output').filter({hasText:'HELPER_START'}).first().textContent()).includes('HELPER_OK'))throw Error('terminal output arrived only after completion');await page.getByText('模拟模型推理片段 A',{exact:false}).waitFor({timeout:10000});await page.getByText('已完成修改并检查。',{exact:true}).waitFor({timeout:10000});await page.waitForFunction(()=>!document.querySelector('#send').disabled);
  if(await page.locator('.reasoning-card').count()!==2||!await page.locator('.reasoning-card').last().locator('.reasoning-body').isVisible())throw Error('reasoning not displayed');if((await page.locator('.reasoning-card').last().locator('.reasoning-body').textContent())!=='模拟模型推理片段 A 与 B')throw Error('reasoning chunks did not merge');if((await page.locator('.assistant-content').allTextContents()).some(t=>t.includes('模拟模型推理片段')))throw Error('reasoning mixed into final answer');if(await page.locator('.assistant-content h2').count()!==1||await page.locator('.assistant-content strong').count()!==1||await page.locator('.assistant-content table td').count()!==2||await page.locator('.assistant-content ul li').count()!==2||await page.locator('.assistant-content pre code').count()!==1)throw Error('Markdown formatting failed');
  if(await page.locator('.assistant-content img,.assistant-content script,.assistant-content [onerror]').count())throw Error('unsafe model markup');
  if(!await page.locator('.assistant-content .codehead button').isVisible())throw Error('copy button missing');
  await page.screenshot({path:path.join(os.tmpdir(),'tiny03-markdown.png'),animations:'disabled'});
  if(await page.locator('.approval').count()!==2)throw Error('repeat approval did not skip');if(calls!==7)throw Error('unexpected calls '+calls);if(fs.readFileSync(path.join(project,'note.txt'),'utf8')!=='hello verified\nsecond new')throw Error('file not edited');
  await page.reload();await ready(page);await page.getByText('已完成修改并检查。',{exact:true}).waitFor();if(await page.locator('.reasoning-card').count()!==2)throw Error('reasoning history lost');
  if(await page.locator('#effortButton').textContent()!=='推理：高')throw Error('effort lost on refresh');
  await page.locator('#prompt').fill('未发送草稿');await page.evaluate(()=>{document.querySelector('#newChat').click();document.querySelector('#newChat').click()});await page.waitForFunction(()=>document.querySelectorAll('.chat-row').length===2);await page.waitForFunction(()=>!document.querySelector('#newChat').disabled);if(await page.locator('#prompt').inputValue()!=='')throw Error('draft leaked across chats');await page.locator('.select-chat').filter({hasText:'请阅读 note.txt'}).click();await page.getByText('已完成修改并检查。',{exact:true}).waitFor();if(await page.locator('#prompt').inputValue()!=='未发送草稿')throw Error('draft lost when switching back');
  await page.unroute('**/api/chat/settings');let unlockSave,enteredSave;const saveEntered=new Promise(r=>enteredSave=r),saveGate=new Promise(r=>unlockSave=r);await page.route('**/api/chat/settings',async route=>{enteredSave();await saveGate;await route.continue()});await page.locator('#prompt').fill('停止尚未提交的任务');await page.evaluate(()=>{document.querySelector('#context').value='8192';document.querySelector('#send').click()});await saveEntered;await page.locator('#stop').click();unlockSave();await page.waitForFunction(()=>!document.querySelector('#send').disabled);if(calls!==7||await page.locator('#prompt').inputValue()!=='停止尚未提交的任务')throw Error('pre-submit stop sent or lost draft');await page.unroute('**/api/chat/settings');
  await page.screenshot({path:path.join(os.tmpdir(),'tiny-new-desktop.png'),animations:'disabled'});
  await page.locator('#prompt').fill('测试停止任务');await page.locator('#send').click();await page.getByRole('button',{name:'允许这次'}).waitFor({timeout:10000});await page.getByRole('button',{name:'允许这次'}).click();await page.locator('.terminal-output').filter({hasText:'LIVE_CANCEL'}).waitFor({timeout:10000});await page.locator('#stop').click();await page.getByText('已停止',{exact:true}).last().waitFor({timeout:10000});await page.waitForFunction(()=>!document.querySelector('#send').disabled);await new Promise(resolve=>setTimeout(resolve,5500));if(fs.existsSync(path.join(project,'sentinel.txt')))throw Error('cancelled child survived');if(calls!==8)throw Error('model called again after cancellation');if(JSON.stringify(JSON.parse(fs.readFileSync(path.join(data,'state.json')))).includes('tool_progress'))throw Error('terminal snapshots persisted');
  if(JSON.stringify(JSON.parse(fs.readFileSync(path.join(data,'state.json')))).includes('browser-fixture'))throw Error('plain key on disk');
  await page.locator('#prompt').fill('测试意外退出');await page.locator('#send').click();await page.getByRole('button',{name:'允许这次'}).waitFor({timeout:10000});await page.getByRole('button',{name:'允许这次'}).click();await page.locator('.approval').filter({hasText:'second unknown'}).getByRole('button',{name:'允许这次'}).waitFor({timeout:10000});if(fs.readFileSync(path.join(project,'note.txt'),'utf8')!=='hello recovered\nsecond new')throw Error('first mutation not saved');
  proc.kill();await new Promise(resolve=>proc.once('exit',resolve));await page.close();url=await launch();
  const restored=await browser.newPage({viewport:{width:1160,height:800},deviceScaleFactor:1.5});restored.on('pageerror',e=>errors.push(e.message));
  await restored.goto(url);await ready(restored);await restored.getByText('已完成修改并检查。',{exact:true}).waitFor();
  await restored.getByText('上次任务意外中断',{exact:false}).waitFor({timeout:10000});if(!await restored.getByRole('button',{name:'继续未完成的任务'}).isVisible()||calls!==9||fs.readFileSync(path.join(project,'note.txt'),'utf8')!=='hello recovered\nsecond new')throw Error('crash recovery UI or no replay failed');
  if(await restored.locator('.chat-row').count()!==2)throw Error('chat history lost on restart');
  if(await restored.locator('#effortButton').textContent()!=='推理：高')throw Error('reasoning not restored');
  if(await restored.locator('#provider option:checked').textContent()!=='测试连接')throw Error('provider not restored');
  if(errors.length)throw Error(errors.join('\n'));
  console.log('Browser end-to-end PASS: glob, regex, atomic batch edit, repeated approved command, live terminal output, cancelled descendant, rapid submit/settings/switch, pre-submit cancellation, exclusive data directory, hard exit and recovery, streamed reasoning, reasoning history, clickable models, Markdown/GFM, hostile HTML blocked, tool approval, high reasoning, reload, chat switch and process restart. Calls='+calls);
 }finally{if(browser)await browser.close();if(proc)proc.kill();provider.close();fs.rmSync(root,{recursive:true,force:true})}
})().catch(e=>{console.error(e);process.exit(1)});
