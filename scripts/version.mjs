// SPDX-License-Identifier: AGPL-3.0-or-later
import fs from 'node:fs';
const base='internal/homeserver/',v=fs.readFileSync(base+'VERSION','utf8').trim();
if(!/^\d+\.\d+\.\d+$/.test(v))throw Error('version');
for(const f of ['static/dashboard/index.html','static/index.html']){
 const name=base+f, original=fs.readFileSync(name,'utf8');
 const next=original.replace(/((?:id="[^"]*build[^"]*">|<small>))\d+\.\d+\.\d+(?=<\/)/g,(_,p)=>p+v);
 if(!next.includes('>'+v+'<'))throw Error(f)
 if(next!==original)fs.writeFileSync(name,next);
}
