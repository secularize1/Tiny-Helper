const {chromium}=require('playwright');
const fs=require('fs'),path=require('path'),assert=require('assert');
const file=path.resolve(process.argv[2]);
const prefix=process.argv[3] || path.join(require('os').tmpdir(),'tiny-attention-verification');
const q=[[1,0],[0,1],[1,1],[-1,1]],k=[[1,0],[0,1],[1,1],[-1,0]],v=[[1,2],[2,0],[0,3],[3,1]];
function exp(i,t,causal){const a=k.map((x,j)=>causal&&j>i?-Infinity:(q[i][0]*x[0]+q[i][1]*x[1])/Math.sqrt(2)/t);const mx=Math.max(...a);const e=a.map(x=>Math.exp(x-mx));const sum=e.reduce((a,b)=>a+b,0);const weights=e.map(x=>x/sum);return {weights,out:[0,1].map(z=>weights.reduce((a,b,j)=>a+b*v[j][z],0))}}
function approx(a,b,tol=1e-5){assert(Number.isFinite(a)&&Math.abs(a-b)<tol,JSON.stringify({actual:a,expected:b}))}
(async()=>{
 const source=fs.readFileSync(file,'utf8');
 assert(!/<script\b[^>]*\bsrc\s*=|<iframe\b|<link\b[^>]*href\s*=\s*["']https?:|<img\b[^>]*src\s*=\s*["']https?:/i.test(source),'external dependency or iframe');
 const browser=await chromium.launch({...(process.env.CHROME_PATH?{executablePath:process.env.CHROME_PATH}:{}),headless:true,args:['--no-sandbox','--disable-background-networking','--host-resolver-rules=MAP * ~NOTFOUND']});
 try{
  const ctx=await browser.newContext({viewport:{width:1440,height:1000}});let errors=[],network=[];
  await ctx.route('**/*',r=>{const url=r.request().url();if(url.startsWith('file:')||url.startsWith('data:'))return r.continue();network.push(url);return r.abort()});
  const page=await ctx.newPage();page.on('pageerror',e=>errors.push(e.message));await page.goto('file://'+file);
  async function metrics(){return await page.evaluate(()=>({weights:[...document.querySelectorAll('#weights [data-weight]')].map(e=>+e.dataset.weight),out:[...document.querySelectorAll('#attention-output [data-component]')].map(e=>+e.dataset.component),sum:+document.querySelector('#weight-sum').dataset.sum,bytes:+document.querySelector('#kv-memory').dataset.bytes,visibleWeights:[...document.querySelectorAll('#weights [data-weight]')].every(e=>!!e.innerText.trim()&&e.getBoundingClientRect().width>0),title:document.title}))}
  const d=await metrics();assert.equal(d.weights.length,4);assert.equal(d.out.length,2);assert(d.visibleWeights);const e=exp(2,1,false);d.weights.forEach((x,i)=>approx(x,e.weights[i]));d.out.forEach((x,i)=>approx(x,e.out[i]));approx(d.sum,1);assert.equal(d.bytes,402653184);
  await page.screenshot({path:prefix+'-desktop.png',fullPage:true});
  await page.selectOption('#query','1');await page.check('#causal');await page.locator('#temperature').fill('0.5');await page.locator('#temperature').dispatchEvent('input');const a=await metrics(),b=exp(1,.5,true);a.weights.forEach((x,i)=>approx(x,b.weights[i]));a.out.forEach((x,i)=>approx(x,b.out[i]));assert.equal(a.weights[2],0);assert.equal(a.weights[3],0);
  await page.locator('#sequence').fill('16384');await page.locator('#sequence').dispatchEvent('input');const doubled=await metrics();assert.equal(doubled.bytes,805306368);
  await page.selectOption('#dtype','1');const changed=await metrics();assert.equal(changed.bytes,402653184);
  await page.setViewportSize({width:390,height:844});await page.screenshot({path:prefix+'-mobile.png',fullPage:true});const mobile=await page.evaluate(()=>({width:innerWidth,scroll:document.documentElement.scrollWidth}));assert(mobile.scroll<=mobile.width+2,JSON.stringify(mobile));
  assert.equal(errors.length,0,errors.join(';'));assert.equal(network.length,0,network.join(';'));
  console.log(JSON.stringify({passed:true,defaultWeights:d.weights,defaultOutput:d.out,defaultKVBytes:d.bytes,causalWeights:a.weights,causalOutput:a.out,doubledKVBytes:doubled.bytes,dtypeChangedBytes:changed.bytes,mobile,consoleErrors:errors.length,externalRequests:network.length},null,2));
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exit(1)});
