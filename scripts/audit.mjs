// SPDX-License-Identifier: AGPL-3.0-or-later
import {execFileSync as run} from "node:child_process"
import fs from "node:fs"
import path from "node:path"
const git=(...args)=>run("git",args,{maxBuffer:48<<20})
const forbidden=/(?:^|\/)(?:\.env[^/]*|id_(?:rsa|ed25519)|secrets?|\.ssh|private\.pem|profile\.json|admin\.json|events\.json|accounts\.json)$|[.](?:hsbackup|dpapi|pem|pfx|crt|key|password|log|tdb|sqlite|exe|7z)$/i
const patterns=[
 /(?:^|[^.\d])(?:10|192|172)\.\d{1,3}\.\d{1,3}\.\d{1,3}\b/g,
 /\b[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}\b/ig,
 /(?:[a-z]:[\\/]users[\\/]|\/Users\/|\/home\/[a-z][\w-]*\/|\/tmp\/mnt\/[a-z\d-]{18})/ig,
 /(?:^|[^a-z0-9])[\w-]+\.(?:duckdns\.org|keenetic\.link|netcraze\.club|keenetic\.pro|crazedns\.ru)\b/ig,
 /-----BEGIN [^-]{0,20}(?:PRIVATE KEY|CERTIFICATE)-----\s+[A-Za-z0-9+/]{8,}/g,
 /\b(?:gh[pousr]_[a-z0-9]{30,}|github_pat_[a-z0-9_]{25,}|AKIA[A-Z0-9]{16}|eyJ[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{12,}\.)/ig,
 /https?:\/\/[^/\s:]+:[^/\s@]+@/g,
 /(?:secret|password|passphrase|api_key|token)\s*[:=]\s*["'][A-Za-z0-9_.=/-]{12,}["']/gi,
 /(?:^|\s)[0-9a-f]{2}(?::[0-9a-f]{2}){5}(?:\s|$)/ig,
]
let bad=0
function check(n,body){
 if(forbidden.test(n)){console.error(n,": file block");bad++}
 for(const [i,re] of patterns.entries()){
 re.lastIndex=0;if(re.test(body)){console.error(n,": indicator",i);bad++}
 }
}
const entries=git("rev-list","--objects","--all").toString().trim().split('\n')

let count=0
function batch(mode,items) {
 return run("git",["cat-file",mode],{maxBuffer:68<<20,input:items.map(x=>x.split(' ')[0]).join('\n')+'\n'})
}
const kinds=batch("--batch-check",entries).toString().split('\n')
const raw=batch("--batch",entries);let pos=0
entries.forEach((file,k)=>{
 const end=raw.indexOf(10,pos);const size=+kinds[k].split(' ')[2]
 if(!Number.isSafeInteger(size))throw Error("invalid object")
 const data=raw.subarray(end+1,end+1+size)
 if(!kinds[k].includes(" tree "))check(file.slice(0,89),data.toString('latin1'))
 pos=end+2+size;count++
})
const paths=git("ls-files","-z").toString().split('\0').filter(Boolean)
for(const file of paths){if(forbidden.test(file)||fs.lstatSync(file).isSymbolicLink())throw Error("Проверьте "+file);check(file,fs.readFileSync(file,'latin1'))}
if(process.argv[2]){
 for(const f of fs.readdirSync(process.argv[2])){
 const name=path.join(process.argv[2],f)
 if(!fs.lstatSync(name).isFile())throw Error("unexpected entry")
 if(f.endsWith('.zip'))continue
 const data=fs.readFileSync(name)
 check(f,data.toString("latin1"))
 }
}
if(bad)throw Error("inspect "+bad+" findings")
console.log("Reviewed",count,"git objects and",paths.length,"paths")
