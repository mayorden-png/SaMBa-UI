// SPDX-License-Identifier: AGPL-3.0-or-later
import fs from 'node:fs'; import path from 'node:path'; import {execFileSync as run} from 'node:child_process';
const base=process.cwd(), tag=fs.readFileSync("internal/homeserver/VERSION","utf8").trim()
if(process.env.GITHUB_REF_TYPE==="tag" && process.env.GITHUB_REF_NAME!=="v"+tag)throw Error('version mismatch')
const out=path.resolve(process.argv[2]||"dist")
const tree=path.relative(base,out)
if(tree===""||!tree.startsWith("..")&& !tree.startsWith("dist")) throw Error("choose separate build directory")
if(fs.existsSync(out)&&fs.readdirSync(out).length>0)throw Error("use empty output directory")
fs.mkdirSync(out,{recursive:true})
const go=process.env.GO_BINARY||"go", lab=process.argv.includes("--lab");
const matrix=["amd64","arm64","arm","mipsle","mips"];
run(process.execPath,["scripts/version.mjs"])
run(process.execPath,["scripts/audit.mjs"])
const gitOpts={encoding:'utf8',env:{...process.env,GIT_CONFIG_GLOBAL:process.platform==="win32"?'NUL':'/dev/null',GIT_CONFIG_NOSYSTEM:"1"}}
if(run("git",["status","--porcelain","--untracked-files=normal"],gitOpts).trim())throw Error("commit before build")
run("git",["archive","--format=zip","--output="+path.join(out,"source.zip"),"HEAD"],gitOpts)
for(const name of ["LICENSE","NOTICE","install.sh","INSTALL.md","CHANGELOG.md","README.md","RECOVERY.md","COMPATIBILITY.md","MIGRATION.md","DEVELOPMENT.md"])fs.copyFileSync(name,path.join(out,name))
for(const arch of matrix){
 if(process.env.QUICK==="1" && lab && arch!=="amd64")continue
 const env={...process.env,GOTOOLCHAIN:"local",GOOS:"linux",GOARCH:arch,CGO_ENABLED:"0",GOARM:"7,softfloat",GOMIPS:"softfloat",GOARM64:"v8.0",GOPROXY:"off"}
 run(go,["build","-mod=vendor","-buildvcs=false","-trimpath","-ldflags","-s -w -buildid=","-o",path.join(out,"panel-linux-"+arch),"./cmd/homeserver-smb-ui"],{env,stdio:["ignore","inherit","inherit"]})
 console.log("Linux",arch,"OK")
}
run(go,["run","-mod=vendor","./cmd/release","-dir",out,...(lab?["-lab"]:[])],{stdio:['inherit','inherit','inherit']})
run(process.execPath,["scripts/audit.mjs",out])
if(lab)run(process.execPath,["scripts/verify.mjs",out,"--lab"],{stdio:"inherit"})
