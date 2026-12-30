"use strict";

let transferOverride, fileClipboard, dragged22;
let split22, treeSplit22;
const paneScroll22 = new Map();
const fileSymbols22 = {
    more:'<path d="M5 12h.2M12 12h.2M19 12h.2" stroke-width="4"/>',
    edit:'<path d="m4 16 13-13 4 4L8 20l-5 1zM14 6l4 4"/>',
    single:'<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16"/>',
    dual:'<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M12 4v16M3 9h18"/>',
    search:'<circle cx="10" cy="10" r="6"/><path d="m15 15 6 6"/>',
    mkdir:'<path d="M3 8V5h7l2 3h9v12H3zM12 11v6m-3-3h6"/>',
    upload:'<path d="M4 16v4h16v-4M12 16V3m-5 5 5-5 5 5"/>',
    up:'<path d="M12 21V4m-7 7 7-7 7 7"/>',
    refresh:'<path d="M20 6v6h-6M4 18v-6h6M20 12a8 8 0 0 0-15-4m-1 4a8 8 0 0 0 15 4"/>',
    copy:'<rect x="9" y="9" width="12" height="12" rx="2"/><path d="M15 5V3H3v12h2"/>',
    move:'<path d="M3 12h18m-6-6 6 6-6 6"/>',
    paste:'<rect x="8" y="3" width="8" height="5" rx="1"/><path d="M7 5H4v16h16V5h-3M8 13h8m-8 4h6"/>',
    delete:'<path d="M3 6h18M6 6l1 15h10l1-15M9 6V3h6v3m-5 4v7m4-7v7"/>',
    file:'<path d="M5 3h9l5 5v13H5zM14 3v6h5"/>',
    video:'<rect x="2" y="5" width="20" height="14" rx="2"/><path d="m10 9 5 3-5 3z"/>',
    music:'<path d="M9 17V6l11-3v11"/><ellipse cx="6" cy="17" rx="3" ry="2"/><ellipse cx="17" cy="14" rx="3" ry="2"/>',
    photo:'<rect x="3" y="4" width="18" height="16" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m4 18 5-4 3 2 4-5 5 6"/>'
};
function tool22(symbol,title,kind,name="",disabled=false) {
    return '<button type="button" class="tool22" data-action="'+kind+'" data-name="'+safe(name)+'" title="'+safe(title)+'" aria-label="'+safe(title)+'"'+(disabled?' disabled':'')+'>'+icon(symbol)+'</button>';
}
function shareWorkspace(){
    const tabs=tabs22("share-tab",[["files","Файловый менеджер"],["resources","SMB-ресурсы"]],sharePage);
    const layout=admin() && sharePage==="files"?'<div class="layout22">'+tool22("single","Одна панель","file-layout","classic")+tool22("dual","Две панели","file-layout","dual")+'</div>':"";
    const header='<div class="strip22">'+tabs+layout+'</div>';
    if(sharePage==="files") return header+(admin()?fileView():card("Файловый менеджер",'<p class="empty">Войдите как администратор для доступа к файлам.</p>'));
    const descriptions=state.shares.some(s=>s.description?.trim());
    const rows=state.shares.map(s=>{
        const canEdit=admin() && s.name!=="SambaTest";
        const relative=s.path?.replaceAll("\\","/");
        const root=state.media?.replaceAll("\\","/");
        const path=root && relative?.startsWith(root+"/") ? "Том:"+relative.slice(root.length) : s.path;
        const label=canEdit&&!s.disabled?'<button class="file-link" data-action="open-share" data-name="'+safe(s.name)+'">'+folderName(s.name)+'</button>':folderName(s.name);
        const row=[label,safe(path),...(descriptions?[safe(s.description||"—")]:[]),badge(s.disabled?"Отключён":"Активен",s.disabled?"muted":"good")];
        if(admin()) row.push(canEdit?'<div class="row22">'+tool22("edit","Изменить ресурс","edit-share",s.name)+tool22("more","Действия с ресурсом","share-more",s.name)+'</div>':badge("Защищён"));
        return row;
    });
    return header+card("Ресурсы SMB · "+rows.length,table(["Ресурс","Каталог",...(descriptions?["Описание"]:[]),"Состояние",...(admin()?["Действия"]:[])],rows,"Нет ресурсов"),
        admin()?'<div class="tool-group">'+action("Каталоги тома","media-folders")+action("Создать публикацию","new-share")+'</div>':state.media_trial?action("Тестовая папка тома","media-trial"):"");
}
function rememberFolder22(index,pane){
    try {sessionStorage.setItem("hs.folder."+index,JSON.stringify([pane.share,pane.path]));} catch {}
}
function startExplorer22(){
    if(!admin() || sharePage!=="files") return;
    const shares=availableShares();
    if(!shares.length) return;
    for(let i=0;i<(dualFiles()?2:1);i++){
        if(filePanes[i]) continue;
        let [share,path]=[shares[i%shares.length].name,""];
        try{
            const last=JSON.parse(sessionStorage.getItem("hs.folder."+i));
            if(last && shares.some(s=>s.name===last[0]) && typeof last[1]==="string") [share,path]=last;
        }catch{}
        void openFiles(share,path,0,i,i===0);
    }
}
const extension22=f=>f.dir?"Папка":f.name.includes(".")?f.name.split(".").pop().toUpperCase():"Файл";
function listedFiles(p){
    return p.files || [];
}
function item22(f,p){
    const type=extension22(f), symbol=f.dir?"folder":/^(MOV|MP4|MKV|AVI)$/.test(type)?"video":/^(FLAC|MP3|WAV)$/.test(type)?"music":/^(JPG|PNG|HEIC|JPEG)$/.test(type)?"photo":"file";
    const name=safe(f.name), selected=p.selected.has(f.name), time=deviceDate(f.modified,{dateStyle:"short",timeStyle:"short"});
    const size=f.dir?"—":volume(f.size);
    return '<div class="item22 cols22 '+symbol+'" draggable="true" data-file-row="'+name+'" aria-selected="'+selected+'"><input aria-label="Выбрать '+name+'" type="checkbox" data-file-select="'+name+'"'+(selected?" checked":"")+'>'+
        '<button class="fname22" data-action="'+(p.selecting?"mark22":f.dir?"file-enter":"file-menu")+'" data-name="'+name+'" title="'+name+'">'+icon(symbol)+'<span>'+name+'<small>'+safe((f.dir?"":size+" · ")+time)+'</small></span></button>'+
        '<span>'+safe(size)+'</span><span>'+safe(type)+'</span><span>'+safe(time)+'</span>'+tool22("more","Меню "+f.name,"file-menu",f.name)+'</div>';
}
function batchTools22(p) {
    return [["copy","Копировать"],["move","Переместить"],["backup","Скачать ZIP"],["delete","Удалить"]].map(([key,title])=>
        tool22(key,title,"file-batch",key==="backup"?"archive":key,!p?.selected.size)).join("");
}
function pane22(p,i){
    if(!p) return '<div class="card empty">Загрузка…</div>';
    const list=listedFiles(p), count=p.selected.size;
    const mobileSort=narrowFiles.matches?'<select data-sort-mobile aria-label="Сортировка">'+[["name","Имя"],["size","Размер"],["type","Тип"],["modified","Изменён"]].flatMap(([k,t])=>[false,true].map(desc=>'<option value="'+k+(desc?"-":"+")+'"'+(k===p.sort&&desc===p.reverse?" selected":"")+'>'+t+(desc?" ↓":" ↑")+'</option>')).join("")+'</select>':"";
    const selector='<select data-file-resource aria-label="Сетевой ресурс">'+availableShares().map(s=>'<option'+(s.name===p.share?" selected":"")+'>'+safe(s.name)+'</option>').join("")+'</select>';
    const top='<div class="tools22">'+tool22("up","На уровень выше","file-up","",!p.path)+selector+
        '<label>'+icon("search")+'<input type="search" data-search22 aria-label="Поиск по папке" placeholder="Поиск" value="'+safe(p.filter)+'"></label>'+
        tool22("mkdir","Новая папка","file-mkdir")+tool22("upload","Загрузить","file-upload")+
        '<div class="wide22">'+tool22("refresh","Обновить","file-refresh")+(dualFiles()?"":batchTools22(p))+'</div>'+
        '<button class="mobile22" data-action="select22">'+(p.selecting?"Готово":"Выбрать")+'</button></div>';
    const columns='<div class="cols22 head22"><input type="checkbox" data-file-all aria-label="Все на странице"'+(list.length&&list.every(f=>p.selected.has(f.name))?" checked":"")+'>'+
        [["name","Имя"],["size","Размер"],["type","Тип"],["modified","Изменён"]].map(([key,text])=>'<button data-action="sort22" data-name="'+key+'">'+text+(p.sort===key?(p.reverse?" ↓":" ↑"):"")+'</button>').join("")+'</div>';
    const body=p.error?'<p class="notice">'+safe(p.error)+'</p>':p.files?list.map(f=>item22(f,p)).join("")||'<p class="empty">Нет объектов</p>':'<p class="empty">Загрузка…</p>';
    return '<section class="card pane22'+(p.selecting?" selecting":"")+'" data-file-pane="'+i+'" data-active="'+(i===activeFilePane)+'">'+top+explorerCrumbs(p)+mobileSort+columns+
        '<div class="scroll22" data-scroll22="'+i+'">'+body+'</div><div class="foot22"><span>'+list.length+' из '+(p.total||0)+(count?" · Выбрано: "+count:"")+'</span>'+
        (p.total>200?explorerButton("Назад","file-prev","",!p.offset)+explorerButton("Далее","file-next","",p.offset+200>=p.total):"")+
        (fileClipboard?tool22("paste","Вставить","paste22"):"")+'</div>'+(count?'<div class="bulk22"><strong>Выбрано: '+count+'</strong>'+batchTools22(p)+'</div>':"")+'</section>';
}
function fileView(){
    const pane=filePanes[0];
    if(!dualFiles() && pane && activeFilePane!==0) chooseFilePane(0);
    if(!pane) return '<p class="empty">'+(availableShares().length?"Загрузка…":"Нет доступных ресурсов.")+'</p>';
    const middle='<div class="divider22" role="separator" aria-label="Ширина панелей" aria-orientation="vertical">'+(dualFiles()?batchTools22(fileBrowser):"")+'</div>';
    return '<div class="fm22 '+(dualFiles()?"dual":"classic")+'">'+(dualFiles()?pane22(pane,0):explorerTree(pane))+middle+pane22(dualFiles()?filePanes[1]:pane,dualFiles()?1:0)+'</div>';
}
function rememberPaneScroll(){
    document.querySelectorAll("[data-scroll22]").forEach(node=>{
        paneScroll22.set(node.dataset.scroll22,[node.dataset.folder,node.scrollTop]);
    });
}
function restoreFiles22(){
    const fm=document.querySelector(".fm22");
    if(!fm) return;
    fm.style.setProperty("--split",fm.classList.contains("dual")?(split22||"50%"):(treeSplit22||"22%"));
    fm.querySelectorAll("[data-scroll22]").forEach(node=>{
        const p=filePanes[node.dataset.scroll22], old=paneScroll22.get(node.dataset.scroll22);
        node.dataset.folder=filePathLabel(p);
        if(old?.[0]===node.dataset.folder) node.scrollTop=old[1];
    });
    document.querySelectorAll("[data-action=file-layout]").forEach(b=>b.setAttribute("aria-pressed",String(b.dataset.name===fileLayout)));
}
function fileAction22(button,event){
    const {action:kind,name}=button.dataset;
    if(kind==="share-more"){
        const share=state.shares.find(s=>s.name===name);
        const popup=document.createElement("div");
        popup.className="explorer-context";
        popup.innerHTML=action(share.disabled?"Включить":"Отключить","toggle-share",name)+action("Снять публикацию","unpublish",name);
        $("view").append(popup);
        const r=button.getBoundingClientRect();
        popup.style.left=Math.max(4,r.right-popup.offsetWidth)+"px";
        popup.style.top=Math.min(innerHeight-popup.offsetHeight-8,r.bottom)+"px";
        return true;
    }
    const host=button.closest("[data-file-pane]");
    if(host) chooseFilePane(Number(host.dataset.filePane));
    const pane=fileBrowser;
    if(!pane) return false;
    switch(kind){
    case "sort22":
        pane.reverse=pane.sort===name?!pane.reverse:false;
        pane.sort=name;
        pane.selected.clear();
        void openFiles(pane.share,pane.path,0);
        return true;
    case "select22": pane.selecting=!pane.selecting;pane.selected.clear();break;
    case "mark22": if(!pane.selected.delete(name)) pane.selected.add(name);break;
    case "paste22":
        if(fileClipboard){
            const {operation,source,names}=fileClipboard;
            transferOverride=pane;
            explorerPicker(source,names,operation);
        }
        return true;
    default: return false;
    }
    render();
    return true;
}
async function progressBatch22(operation,pane,names,target,confirmation=""){
    const area=document.createElement("div");
    area.className="batch22";
    area.innerHTML='<progress value="0" max="'+names.length+'"></progress><p role="status"></p><button class="button" type="button">Остановить после текущего объекта</button>';
    $("admin-body").append(area);
    let cancel = false;
     area.querySelector("progress").setAttribute("aria-label","Обработано объектов");
    area.querySelector("button").onclick=event=>{ cancel=true;event.currentTarget.disabled=true; };
    if (!names.length || names.length>40) {area.remove();throw Error("Можно выбрать до 40 объектов.");}
    const failures=[];
    try {
        for(const [index,name] of names.entries()){
            area.querySelector("p").textContent=(index+1)+" / "+names.length+" · "+name;
            if(cancel) {failures.push(...names.slice(index).map(name=>({name,error:"Отменено"})));break;}
            const errors=await runFileBatch(operation,pane,[name],target,confirmation,true);
            failures.push(...errors);
            area.querySelector("progress").value=index+1;
        }
    } finally {
        area.remove();
        await refreshFileBatch(pane,target,new Set(failures.map(item=>item.name)));
    }
    if (operation==="move" && fileClipboard?.source===pane) fileClipboard=null;
    return failures;
}
function initializeFiles22(){
    Object.assign(icons,fileSymbols22);
    const view=$("view");
    const timers = new Map();
    view.addEventListener("change",e=>{
        if(!admin()||!e.target.matches("[data-sort-mobile]"))return;
        const p=filePanes[0];
        p.sort=e.target.value.slice(0,-1); p.reverse=e.target.value.endsWith("-"); p.selected.clear();
        void openFiles(p.share,p.path,0,0);
    });
    view.addEventListener("input",e=>{
        if(!e.target.matches("[data-search22]")) return;
        const index=Number(e.target.closest("[data-file-pane]").dataset.filePane);
        const pane=filePanes[index], query=e.target.value;
        if(!pane || !admin())return;
        clearTimeout(timers.get(index));
        timers.set(index,setTimeout(async ()=>{
            if(filePanes[index]!==pane || !admin() || route!=="shares" || sharePage!=="files") return;
            pane.filter=query;
            pane.selected.clear();
            const focused=document.activeElement===e.target;
            const pos=e.target.selectionStart;
            await openFiles(pane.share,pane.path,0,index,false);
            const field=view.querySelectorAll("[data-search22]")[index];
            if(focused && field && document.activeElement===document.body){
                field.focus({preventScroll:true});field.setSelectionRange(pos,pos);
            }
        },250));
    });
    view.addEventListener("pointerdown",e=>{
        const node=e.target.closest(".divider22");
        if(!node || e.target.closest("button"))return;
        const fm=node.parentElement, rect=fm.getBoundingClientRect();
        node.setPointerCapture(e.pointerId);
        node.onpointermove=event=>{
            const minimum=fm.classList.contains("dual")?30:17;
            const x=Math.min(fm.classList.contains("dual")?70:40,Math.max(minimum,100*(event.clientX-rect.x)/rect.width));
            if(fm.classList.contains("dual")) split22=x+"%";
            else treeSplit22=x+"%";
            fm.style.setProperty("--split",x+"%");
        };
        node.onlostpointercapture=()=>{node.onpointermove=null;};
    });
    view.addEventListener("dragstart",e=>{
        const row=e.target.closest("[data-file-row]");
        if(!row||!dualFiles())return;
        const index=Number(row.closest("[data-file-pane]").dataset.filePane);
        chooseFilePane(index);
        dragged22={index,pane:fileBrowser,names:fileBrowser.selected.has(row.dataset.fileRow)?[...fileBrowser.selected]:[row.dataset.fileRow]};
        e.dataTransfer.effectAllowed="copyMove";
        e.dataTransfer.setData("text/plain",row.dataset.fileRow);
    });
    const clearDrop=()=>view.querySelectorAll(".drop22").forEach(el=>el.classList.remove("drop22"));
    view.addEventListener("dragend",()=>{dragged22=null;clearDrop();});
    view.addEventListener("dragover",e=>{
        const target=e.target.closest("[data-file-pane]");
        if(!dragged22||!target||Number(target.dataset.filePane)===dragged22.index)return;
        e.preventDefault();clearDrop();
        (e.target.closest(".item22.folder")||target).classList.add("drop22");
    });
    view.addEventListener("drop",e=>{
        clearDrop();
        const dest=e.target.closest("[data-file-pane]");
        if(!admin()||!dragged22||!dest||Number(dest.dataset.filePane)===dragged22.index) return;
        e.preventDefault();
        const {pane,names}=dragged22, other=filePanes[dest.dataset.filePane];
        const folder=e.target.closest(".item22.folder");
        if(!other?.files || other.error) return;
        const target={share:other.share,path:folder?childPath(other.path,folder.dataset.fileRow):other.path};
        dragged22=null;
        if(!names.length||names.length>40){ $("load-status").textContent="Выберите от 1 до 40 объектов.";$("load-status").hidden=false;return; }
        dialog("Передача между папками",'<p>'+safe(filePathLabel(pane))+' → '+safe(filePathLabel(target))+'</p><label>Операция<select name="mode"><option value="copy">Копировать</option><option value="move">Переместить</option></select></label>',async data=>{
            if(!["copy","move"].includes(data.mode))throw Error("Выберите операцию.");
            const failures=await progressBatch22(data.mode,pane,names,target);
            if(failures.length)throw Error(failures.map(item=>item.error).join("\n"));
        },"Подтвердить");
    });
    document.addEventListener("keydown",event=>{
        if(route!=="shares"||sharePage!=="files"||!admin()||!fileBrowser||document.querySelector("dialog[open]")||event.target.closest("input,textarea,select,[contenteditable]"))return;
        const key=event.key.toLowerCase(), names=[...fileBrowser.selected];
        if(event.repeat && ["v","delete","f2"].includes(key)){event.preventDefault();return;}
        if(event.ctrlKey||event.metaKey){
            if(!["a","c","x","v"].includes(key))return;
            event.preventDefault();
            if(key==="a") fileBrowser.selected=new Set(listedFiles(fileBrowser).map(f=>f.name));
            else if(key==="v") {fileAction22({dataset:{action:"paste22"},closest:()=>null},event);return;}
            else if(names.length && names.length<=40) fileClipboard={source:fileBrowser,names,operation:key==="x"?"move":"copy"};
            render();
        }else if(key==="f2"&&names.length===1){ event.preventDefault();fileDialog("file-rename",names[0]); }
        else if(key==="delete"&&names.length){event.preventDefault();if(names.length<=40)explorerBatch("delete");}
    });
}
