// SPDX-License-Identifier: AGPL-3.0-or-later
const { spawn } = require("node:child_process");
const fs = require("node:fs/promises");
const path = require("node:path");
const os = require("node:os");
const assert = require("node:assert/strict");
const pause = delay => new Promise(resolve => setTimeout(resolve,delay));

async function until(fn) {
    for (let i=0;i<60;i++) {
        try { const result=await fn(); if(result) return result; } catch {}
        await pause(150);
    }
    throw new Error("Интерфейс не достиг ожидаемого состояния");
}

async function run() {
const ui=path.resolve(__dirname,"../internal/homeserver/static/dashboard");
const out=path.resolve(__dirname,"../build/screens");

const sample={status:{DeviceNow:new Date().toISOString(),platform:{Model:"HomeServer",Architecture:"amd64",OS:"Debian (стенд)"},sample:{at:Date.now(),cpu:8,ram:31,connections:0},disks:[],processes:[]},history:[],shares:[],users:[],administrator:"operator",read_only:false,backup_full:true};
const list={items:[
{At:new Date(),Category:"backup",Level:"success",Message:"Проверена защищённая резервная копия",Details:"Стенд · контрольная сумма совпала"},
{At:new Date(Date.now()-14000),Category:"smb",Level:"warning",Message:"Отказано в доступе SMB",Details:"[2026/12/18 14:26:34, 1] NT_STATUS_ACCESS_DENIED"},
{At:new Date(Date.now()-18000),Category:"smb",Level:"warning",Message:"Отказано в доступе SMB",Details:"[2026/12/18 14:26:30, 1] NT_STATUS_ACCESS_DENIED"},
{At:new Date(),Category:"check",Level:"info",Message:"Запрошены стабильные выпуски",Details:"Канал GitHub Releases · стенд."},
{At:new Date(Date.now()-60000),Category:"integrity",Level:"success",Message:"Контрольные суммы файлов совпали",Details:"Проверены программа и source.zip"},
{At:new Date(Date.now()-120000),Category:"rollback",Level:"warning",Message:"Возвращена предыдущая версия",Details:"Стендовый сценарий"},
{At:new Date(Date.now()-180000),Category:"signature",Level:"error",Message:"Подпись отклонена",Details:"Проверка стендового пакета"}
],storageError:false};
const meta={State:"Источник выпусков не задан",Link:"",Flags:{Check:true,Install:false},Status:"current",Current:"2.3.1"}
const http=require('node:http');
const server=http.createServer(async(req,res)=>{
  const name=new URL(req.url,'http://127.0.0.1').pathname;
  if(name.startsWith('/api/')){
    res.setHeader('Content-Type','application/json');
    return res.end(JSON.stringify(name.startsWith('/api/dashboard')? sample:name==='/api/events'?list:name==='/api/updates'?meta:name==='/api/log'?{panel:'',smb:''}:[]));
  }
  const file=path.basename(name==='/dashboard/'?'index.html':name)
  if(!/^[a-zA-Z0-9_.-]+\.(js|css|html|svg|png)$/.test(file)){res.writeHead(404);res.end();return}
  try{
    const body=await fs.readFile(path.join(ui,file))
    res.setHeader('Content-Type',({'js':'text/javascript','css':'text/css','html':'text/html','svg':'image/svg+xml','png':'image/png'})[file.split('.').pop()]+';charset=utf-8');res.end(body)
  }catch{res.writeHead(404);res.end()}
})
await new Promise(r=>server.listen(0,"127.0.0.1",r))
const url="http://127.0.0.1:"+server.address().port
server.unref()
    const temp=await fs.realpath(os.tmpdir());
    const profile=await fs.mkdtemp(path.join(temp,"samba23-review-"));
    const chrome=spawn(process.env.CHROME || "C:/Program Files/Google/Chrome/Application/chrome.exe",[
        "--headless=new","--disable-gpu","--disable-background-networking","--no-first-run",
        "--user-data-dir="+profile,"--remote-debugging-port=0","about:blank"
    ],{windowsHide:true,stdio:"ignore"});
    let socket;
    try {
        const port=await until(async ()=>(await fs.readFile(path.join(profile,"DevToolsActivePort"),"utf8")).split("\n")[0]);
        const page=await until(async ()=>(await (await fetch("http://127.0.0.1:"+port+"/json/list")).json()).find(tab=>tab.type==="page"));
        socket=new WebSocket(page.webSocketDebuggerUrl);
        await new Promise((ok,fail)=>{socket.addEventListener("open",ok,{once:true});socket.addEventListener("error",fail,{once:true});});
        let sequence=0;
        const pending=new Map();
        socket.onmessage=event=>{
            const message=JSON.parse(event.data), task=pending.get(message.id);
            if(!task)return;
            pending.delete(message.id);
            if(message.error)task.fail(new Error(message.error.message)); else task.ok(message.result);
        };
        const send=(method,params={})=>new Promise((ok,fail)=>{
            const id=++sequence;
            pending.set(id,{ok,fail});
            socket.send(JSON.stringify({id,method,params}));
        });
        const js=async expression=>{
            const answer=await send("Runtime.evaluate",{expression,returnByValue:true});
            if(answer.exceptionDetails)throw new Error(answer.exceptionDetails.exception?.description || answer.exceptionDetails.text);
            return answer.result.value;
        };
        await fs.mkdir(out,{recursive:true});
        await send("Page.enable");
        await send("Page.addScriptToEvaluateOnNewDocument",{source:"window.issues=[];window.addEventListener('error',e=>issues.push(e.error?.stack?.slice(0,300)||e.message));window.addEventListener('unhandledrejection',e=>issues.push(String(e.reason)))"})
        await send('Page.navigate',{url:url+'/dashboard/#settings'})
        await pause(870)
        if(!await js('!!document.querySelector(".updates230")'))throw Error(await js('JSON.stringify([window.issues,document.body.innerText.slice(-50)])'))
        await js("autoRefresh=false")
        const labels=await js("Array.from(document.querySelectorAll('.updates230 [role=switch]')).map(v=>v.checked)")
        assert.deepEqual(labels,[true,false])
        await js("Object.assign(state.status,{DeviceName:'HomeServer · стенд',DeviceModel:'Стенд Samba4',ServerIP:''});render()")
        assert(await js("document.querySelectorAll('.updates230 [role=switch]').length===2 && !document.querySelector('.updates230 [data-action=release-check]')"))
        assert(await js("document.querySelector('.origin231 a').textContent.includes('keenetic-smb-ui')&&document.querySelector('.origin231').closest('details')===null && !document.querySelector('.origin231+details+details').open"))
        const appNotes=await js("document.querySelectorAll('.release-notes:not([open])').length")
        assert(appNotes>0)
        await js("document.querySelector('[data-action=config-backup]').click()")
        await pause(100)
        assert(await js("document.getElementById('protect230').checked && document.getElementById('risk230').hidden"))
        await js("document.getElementById('protect230').click()")
        assert(await js("!document.getElementById('risk230').hidden && document.querySelector('#secret230 input').disabled"))
        await js("document.getElementById('admin-dialog').close()")
        for(const [w,h,file,mobile] of [[1440,970,'pc',false],[390,844,'iphone',true],[320,660,'mini',true]]){
          await send('Emulation.setDeviceMetricsOverride',{width:w,height:h,mobile,deviceScaleFactor:mobile?2:1})
          for(const [pathKey,scheme] of [['settings','dark'],['journal','light']]){
            await js("location.hash='"+pathKey+"';theme='"+scheme+"';setTheme();window.scrollTo(0,0)")
            await pause(400)
            if(!await js("document.querySelector('"+(pathKey==='settings'?'.updates230':'.event230')+"')!==null"))throw Error(await js("JSON.stringify([window.issues,document.body.innerText.slice(-87)])"))
            if(pathKey==='journal'){
              await js("document.querySelector('[data-filter230=level]').value='error';document.querySelector('[data-filter230=level]').dispatchEvent(new Event('change',{bubbles:true}))")
              assert.equal(await js("document.querySelectorAll('.event230').length"),1)
              await js("document.querySelector('[data-filter230=level]').value='';document.querySelector('[data-filter230=level]').dispatchEvent(new Event('change',{bubbles:true}))")
            }
            const m=await js("JSON.stringify([document.documentElement.scrollWidth-innerWidth,window.issues,document.querySelectorAll('.event230').length,document.querySelectorAll('.updates230').length])")
            if(JSON.parse(m)[0]>0||JSON.parse(m)[1].length)throw Error(m)
            if(pathKey==='journal'){
              await js("document.querySelector('.event230 details summary').click()")
              assert(await js("!!document.querySelector('.event230 details[open]')"))
            }
            if(mobile||pathKey==='settings')await js("document.querySelector('"+(pathKey==='settings'?'.updates230':'#rows230')+"').closest('article,section,.card').scrollIntoView({block:'start'});window.scrollBy(0,-78)")
            await pause(100)
            const snap=await send('Page.captureScreenshot',{format:'png',fromSurface:true})
            await fs.writeFile(path.join(out,file+"-"+pathKey+".png"),Buffer.from(snap.data,'base64'))
            if(pathKey==='settings'){
              await js("document.querySelector('[data-action=config-backup]').click()")
              await pause(150)
              const metrics=JSON.parse(await js("JSON.stringify(['#protect230','.protect231'].map(sel=>{const b=document.querySelector(sel).getBoundingClientRect();return b.top+b.height/2}))"))
              assert(Math.abs(metrics[0]-metrics[1])<2)
              if(file!=="mini")await fs.writeFile(path.join(out,file+"-backup.png"),Buffer.from((await send('Page.captureScreenshot',{format:'png',fromSurface:true})).data,'base64'))
              await js("document.getElementById('admin-dialog').close()")
            }
          }
        }
        console.log("SETTINGS_AND_LOG_OK · controls, filter, release history · 1440 390 320")
    } finally {
        socket?.close();
        if (chrome.exitCode===null && chrome.signalCode===null) {
            const closed=new Promise(resolve=>chrome.once("exit",resolve));
            chrome.kill(); await closed;
        }
        const candidate=await fs.realpath(profile);
        if (path.dirname(candidate)===temp && path.basename(candidate).startsWith("samba23-review-")) {
            await fs.rm(candidate,{recursive:true,force:true,maxRetries:4,retryDelay:200});
        }
    }
}

run().catch(error=>{console.error(error);process.exitCode=1;});
