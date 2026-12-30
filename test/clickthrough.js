const {chromium}=require('playwright');const http=require('http'),fs=require('fs');
const html=fs.readFileSync(require('path').join(__dirname,'../dist/index.html'));
(async()=>{const srv=http.createServer((q,r)=>{r.setHeader('content-type','text/html');r.end(q.url==='/'?html:'')}).listen(0,'127.0.0.1');await new Promise(r=>srv.on('listening',r));
const url=`http://127.0.0.1:${srv.address().port}/`;
const b=await chromium.launch();const ctx=await b.newContext({viewport:{width:1366,height:728}});const p=await ctx.newPage();
const errs=[],ext=[];p.on('pageerror',e=>errs.push(e.message));p.on('console',m=>m.type()==='error'&&errs.push(m.text()));p.on('request',r=>{if(!r.url().startsWith(url)&&!r.url().startsWith('data:'))ext.push(r.url())});
const ok=(n,c,x='')=>console.log(c?'ok  ':'FAIL',n,x);const h1=()=>p.textContent('h1');
await p.goto(url);ok('opens on the morning',/48 trips came in/.test(await h1()));
ok('fonts load offline',await p.evaluate(async()=>{await document.fonts.ready;return ['16px "Atkinson Hyperlegible Next"','16px "Atkinson Hyperlegible Mono"'].every(f=>document.fonts.check(f))&&[...document.fonts].filter(f=>f.status==='loaded').length>=2}));
await p.click('#run');await p.waitForFunction(()=>S.ran,null,{timeout:45000});ok('batch runs animated',true,await h1());await p.screenshot({path:__dirname+'/shots/today.png'});
for(const v of ['needs-you','trips','clearinghouse','denials','payments','patients','agencies','limits']){await p.evaluate(v=>{location.hash=v},v);await p.waitForTimeout(150);const t=await p.textContent('main');ok('screen '+v,t.length>200&&!/undefined|NaN|\[object/.test(t),(await h1()).slice(0,70))}
await p.evaluate(()=>{location.hash='needs-you'});await p.waitForTimeout(150);await p.screenshot({path:__dirname+'/shots/needs.png'});
const n0=await p.evaluate(()=>todo().length);await p.keyboard.press('Enter');await p.waitForTimeout(100);const s1=await p.evaluate(()=>S.log.at(-1).text+'|'+S.log.length);await p.keyboard.press('u');ok('answer then undo',(await p.evaluate(()=>todo().length))===n0,s1.slice(0,80));
let g=0;while(g++<60){const more=await p.evaluate(()=>{const x=todo().filter(y=>!(y.t.wait));if(!x.length)return false;const i=x[0].answers.findIndex(a=>a.act!=='wait'&&a.act!=='still');act(x[0].answers[i].says,s=>answer(s,x[0].key,i));return true});if(!more)break}
ok('every item can be answered',await p.evaluate(()=>todo().length)===0,`${g-1} answers`);
const len=await p.evaluate(()=>S.log.length);await p.reload();ok('progress kept after reopening',await p.evaluate(()=>S.log.length)===len);
await p.click('[data-do=reset]');await p.click('[data-do=resetNow]');ok('start over',/48 trips came in/.test(await h1()));
ok('all trips open',await p.evaluate(()=>S.trips.every(t=>{const h=VIEWS.trip(t.id);return !/undefined|NaN/.test(h)})),await p.evaluate(()=>S.trips.length)+' trips');
ok('no outside requests',!ext.length,ext.join());ok('no script errors',!errs.length,errs.join());await b.close();srv.close()})().catch(e=>{console.log('FAIL',e.message);process.exit(1)})
