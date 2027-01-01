// Exercise the actual inline settings normalization functions without requiring
// Chromium or a model service. The full browser regression also tests reloads.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict'),path=require('node:path');
const html=fs.readFileSync(path.resolve(__dirname,'../app/web/index.html'),'utf8');
const names=['selectedModel','supportedLimit','defaultModelBudget','useModelCaps','normalizeNumber','normalizeParameters'];
const script=[html.match(/^const localModelLimits=.*$/m)?.[0],...names.map(n=>html.match(new RegExp('^function '+n+'\\([^\\n]+$','m'))?.[0])];
assert(script.every(Boolean),'inline settings functions missing');
function field(v){return {max:'',_value:String(v),get value(){return this._value},set value(x){this._value=String(x)}}}
const fields={provider:field('fixture'),model:field('large'),context:field(8192),output:field(1024),steps:field(8),toolChars:field(5000),timeout:field(120)};
const models=[{id:'large',context_length:1048576,max_output_tokens:393216},{id:'small',context_length:16384,max_output_tokens:4096},{id:'manual'}];
let currentProfile={};const env=vm.createContext({$:id=>fields[id],availableModels:()=>models,profile:()=>currentProfile,state:{config:{profileID:'fixture',model:'large',context:8192,output:1024}}});
vm.runInContext(script.join('\n'),env);
const call=name=>vm.runInContext(name+'()',env);
call('normalizeParameters');assert.equal(fields.context.value,'8192');assert.equal(fields.output.value,'1024');
call('useModelCaps');assert.equal(fields.context.value,'8192');assert.equal(fields.output.value,'1024'); // existing saved settings are unchanged
env.state.config={};call('useModelCaps');assert.equal(fields.context.value,'1048576');assert.equal(fields.output.value,'131072');
fields.output.value=131072;call('normalizeParameters');assert.equal(fields.output.value,'131072');
fields.context.value=524288;call('normalizeParameters');assert.equal(fields.context.value,'524288');assert.equal(fields.output.value,'131072');
fields.model.value='small';call('useModelCaps');assert.equal(fields.context.value,'16384');assert.equal(fields.output.value,'4096');
fields.context.value=4096;call('normalizeParameters');assert.equal(fields.output.value,'2048');
fields.model.value='manual';fields.context.value=2e6;fields.output.value=1e6;call('normalizeParameters');assert.equal(fields.context.value,'1048576');assert.equal(fields.output.value,'131072');
currentProfile={modelBudgets:{large:{context:524288,output:8192},small:{context:8192,output:512},manual:{context:1048576,output:131072}}};fields.model.value='large';call('useModelCaps');assert.equal(fields.context.value,'524288');assert.equal(fields.output.value,'8192');fields.model.value='small';call('useModelCaps');assert.equal(fields.context.value,'8192');assert.equal(fields.output.value,'512');fields.model.value='manual';call('useModelCaps');assert.equal(fields.context.value,'1048576');assert.equal(fields.output.value,'131072');
console.log('Inline settings normalization PASS: default, advertised aliases, explicit lower and 1M/128K, smaller-model caps, output reservation, independent model budget restoration and preservation of saved legacy budgets.');
