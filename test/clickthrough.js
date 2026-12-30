const {chromium}=require('playwright');const http=require('http'),fs=require('fs');
const html=fs.readFileSync(require('path').join(__dirname,'../dist/index.html'));
new Function(String(html).match(/<script>([\s\S]*)<\/script>/)[1]); // stops here on a syntax error
(async()=>{const srv=http.createServer((q,r)=>{r.setHeader('content-type','text/html');r.end(q.url==='/'?html:'')}).listen(0,'127.0.0.1');await new Promise(r=>srv.on('listening',r));
const url=`http://127.0.0.1:${srv.address().port}/`;
const b=await chromium.launch();const ctx=await b.newContext({viewport:{width:1366,height:728}});const p=await ctx.newPage();p.setDefaultTimeout(8000);
const errs=[],ext=[];p.on('pageerror',e=>errs.push(e.message));p.on('console',m=>m.type()==='error'&&errs.push(m.text()));p.on('request',r=>{if(!r.url().startsWith(url)&&!r.url().startsWith('data:'))ext.push(r.url())});
const ok=(n,c,x='')=>console.log(c?'ok  ':'FAIL',n,x);const h1=()=>p.textContent('h1');
const part=process.argv[2]||'all';await p.goto(url);if(part!=='queues'){ok('opens on the morning',/48 trips came in/.test(await h1()));
ok('fonts load offline',await p.evaluate(async()=>{await document.fonts.ready;return ['16px "Atkinson Hyperlegible Next"','16px "Atkinson Hyperlegible Mono"'].every(f=>document.fonts.check(f))&&[...document.fonts].filter(f=>f.status==='loaded').length>=2}));
await p.click('#run');await p.waitForFunction(()=>S.ran,null,{timeout:45000});ok('batch runs animated',true,await h1());await p.screenshot({path:__dirname+'/shots/today.png'});
for(const v of ['needs-you','queues','trips','clearinghouse','denials','payments','patients','agencies','limits']){await p.evaluate(v=>{location.hash=v},v);await p.waitForTimeout(150);const t=await p.textContent('main');ok('screen '+v,t.length>200&&!/undefined|NaN|\[object/.test(t),(await h1()).slice(0,70))}
await p.evaluate(()=>{location.hash='needs-you'});await p.waitForTimeout(150);await p.screenshot({path:__dirname+'/shots/needs.png'});
const n0=await p.evaluate(()=>todo().length);await p.keyboard.press('Enter');await p.waitForTimeout(100);const s1=await p.evaluate(()=>S.log.at(-1).text+'|'+S.log.length);await p.keyboard.press('u');ok('answer then undo',(await p.evaluate(()=>todo().length))===n0,s1.slice(0,80));
let g=0;while(g++<60){const more=await p.evaluate(()=>{const x=todo().filter(y=>!(y.t.wait));if(!x.length)return false;const i=x[0].answers.findIndex(a=>a.act!=='wait'&&a.act!=='still');act(x[0].answers[i].says,s=>answer(s,x[0].key,i));return true});if(!more)break}
ok('every item can be answered',await p.evaluate(()=>todo().length)===0,`${g-1} answers`);
const len=await p.evaluate(()=>S.log.length);await p.reload();ok('progress kept after reopening',await p.evaluate(()=>S.log.length)===len);
await p.click('[data-do=reset]');await p.click('[data-do=resetNow]');ok('start over',/48 trips came in/.test(await h1()));
ok('all trips open',await p.evaluate(()=>S.trips.every(t=>{const h=VIEWS.trip(t.id);return !/undefined|NaN/.test(h)})),await p.evaluate(()=>S.trips.length)+' trips');
}
if(part!=='core'){// Work queues. Each check starts from a finished batch.
const fresh=async()=>{await p.evaluate(()=>{location.hash='today'});await p.click('[data-do=reset]');await p.click('[data-do=resetNow]');await p.click('#run');await p.waitForFunction(()=>S.ran,null,{timeout:45000});await p.evaluate(()=>{location.hash='queues'});await p.waitForTimeout(200)};
await fresh();await p.screenshot({path:__dirname+'/shots/queues.png',fullPage:true});
ok('every open item is in one queue',await p.evaluate(()=>{const {items,rest}=queues(),ids=items.filter(x=>x.kind!=='paper').map(x=>x.t.id),all=[...ids,...rest.pay.map(t=>t.id),...rest.post.map(t=>t.id)];const open=S.trips.filter(t=>!t.closed&&balance(t)>0).map(t=>t.id);return new Set(ids).size===ids.length&&open.every(i=>all.includes(i))&&items.every(x=>QUEUES.some(q=>q[0]===x.q))}));
ok('batch trips all accounted for',await p.evaluate(()=>{const b=batch(),h=b.filter(t=>t.held&&!t.wait).length,w=b.filter(t=>t.wait).length,c=b.filter(t=>t.closed).length,d=b.filter(t=>t.stage>=5).length;return b.length===48&&h+w+c+d===48}),await p.evaluate(()=>{const b=batch();return `${b.filter(t=>t.stage>=5).length} billed, ${b.filter(t=>t.held&&!t.wait).length} person, ${b.filter(t=>t.wait).length} waiting, ${b.filter(t=>t.closed).length} closed`}));
ok('every queue opens clean',await p.evaluate(()=>QUEUES.every(([k])=>{qn=k;qkey='';return queues().items.filter(x=>x.q===k).every(x=>{qkey=x.key;return !/undefined|NaN|\[object/.test(VIEWS.queues())})})));
const pick=f=>p.evaluate(f);
const key=await pick(()=>work().find(x=>x.st==='h'&&(!x.due||x.due>addDays(TODAY,7))).key);
await p.evaluate(k=>DO.park({key:k}),key);await p.fill('#parkday','2026-12-24');await p.click('[data-do=parkNow]');
ok('park hides it from Needs you',await p.evaluate(k=>!todo().some(x=>x.key===k)&&work().find(x=>x.key===k).st==='p',key));
await p.evaluate(k=>DO.unpark({key:k}),key);ok('unpark brings it back',await p.evaluate(k=>todo().some(x=>x.key===k),key));
ok('due today cannot be parked',await pick(()=>{const x=work().find(x=>x.st==='h'&&x.due===TODAY);if(!x)return false;DO.park({key:x.key});return !S.park[x.key]&&!document.querySelector('dialog[open]')}));
ok('cannot park past the deadline',await pick(()=>{const x=work().find(x=>x.st==='h'&&x.due>TODAY);DO.park({key:x.key});document.querySelector('#parkday').value=addDays(x.due,1);DO.parkNow({key:x.key,top:x.due});const r=!S.park[x.key];closeDialog();return r}));
ok('assign moves it off my list',await p.evaluate(k=>{DO.own({key:k},{value:'kp'});const r=!todo().some(x=>x.key===k)&&ownerOf(work().find(x=>x.key===k))==='kp';undo();return r&&todo().some(x=>x.key===k)},key));
ok('papers warn before they run out',await pick(()=>S.docs.every(d=>{const n=daysBetween(TODAY,d.exp);return n>14?docState(d)==='a':n<=5&&d.asked&&d.again.length?docState(d)==='h':docState(d)!=='a'})));
ok('autopilot never signs or judges need',await pick(()=>!S.log.some(l=>l.who==='a'&&/^(signed|vouched|confirmed)|is medically necessary/i.test(l.text))&&['level','need'].every(h=>batch().filter(t=>t.held===h).every(t=>!t.wait))));
ok('late coverage bills the payer, not the patient',await pick(()=>{const t=byId(S.retro);return t.payer==='medicaid'&&patientOwes(t)===0&&daysBetween(t.dos,TODAY)<=95}));
ok('closed copy can be reopened',await pick(()=>{const t=batch().find(t=>t.closedBy==='a');DO.reopen({id:t.id});return byId(t.id).held==='dup'&&todo().some(x=>x.t.id===t.id)}));
// Same batch with the new permissions switched to ask: nothing goes out alone.
await p.evaluate(()=>{location.hash='today'});await p.click('[data-do=reset]');await p.click('[data-do=resetNow]');
await p.evaluate(()=>{for(const k of ['chase','recheck','dup'])S.limits[k]='ask'});await p.click('#run');await p.waitForFunction(()=>S.ran,null,{timeout:45000});
ok('ask mode leaves the choice to a person',await pick(()=>!batch().some(t=>t.wait||t.closed)&&!byId(S.retro).retro&&work().some(x=>x.key.startsWith('retro-')&&x.st==='h')));
await pick(()=>{let g=0;while(g++<80){const x=work().find(x=>x.st==='h');if(!x)break;const i=Math.max(0,x.answers.findIndex(a=>!['wait','still','docwait'].includes(a.act)));act('t',s=>answer(s,x.key,i))}});ok('ask mode can be worked to empty',await pick(()=>work().filter(x=>x.st==='h').length)===0);
await p.setViewportSize({width:390,height:844});await p.evaluate(()=>{location.hash='queues'});await p.waitForTimeout(200);await p.screenshot({path:__dirname+'/shots/queues-phone.png'});
ok('queues fit a narrow window',await pick(()=>document.documentElement.scrollWidth<=innerWidth+1));
}
ok('no outside requests',!ext.length,ext.join());ok('no script errors',!errs.length,errs.join());await b.close();srv.close()})().catch(e=>{console.log('FAIL',e.message);process.exit(1)})
