// The work queues, checked closely. In a browser: node test/queues.js. In the real app: APP="Loaded Mile Test.exe" node test/queues.js
const { openApp, openPage, closeApp, ok, finish } = require('./open');
const SHOTS = require('path').join(__dirname, 'shots');
(async () => {
const real = process.env.APP, o = real ? await openApp(real) : await openPage(), p = o.page, errs = [];
p.setDefaultTimeout(8000); p.on('pageerror', e => errs.push(e.message)); if (!real) await p.goto(o.url);
// Work queues. Each check starts from a finished batch.
const fresh=async()=>{await p.evaluate(()=>{location.hash='today'});await p.click('[data-do=reset]');await p.click('[data-do=resetNow]');await p.click('#run');await p.waitForFunction(()=>S.ran,null,{timeout:45000});await p.evaluate(()=>{location.hash='queues'});await p.waitForTimeout(200)};
await fresh();await p.screenshot({path:SHOTS+'/queues.png',fullPage:true});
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
if (!real) {
await p.setViewportSize({width:390,height:844});await p.evaluate(()=>{location.hash='queues'});await p.waitForTimeout(200);await p.screenshot({path:SHOTS+'/queues-phone.png'});
ok('queues fit a narrow window',await pick(()=>document.documentElement.scrollWidth<=innerWidth+1));
}
ok('no script errors', !errs.length, errs.join());
if (real) { await o.browser.close(); closeApp(real); } else await o.close();
finish();
})().catch(e => { console.log('FAIL', e.message); if (process.env.APP) closeApp(process.env.APP); process.exit(1); });
