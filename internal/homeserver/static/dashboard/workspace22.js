"use strict";

let statsPage = "system";
let sharePage = "files";
function workspaceRoute(key) {
    if (key === "connections" || key === "disks") {
        statsPage = key === "connections" ? key : "storage";
        return "stats";
    }
    return key === "backups" ? "settings" : key;
}
function tabs22(kind, entries, current) {
    return '<nav class="tabs22">' + entries.map(([id,text]) => '<button data-action="'+kind+'" data-name="'+id+'" aria-pressed="'+(current===id)+'">'+safe(text)+'</button>').join("")+'</nav>';
}
function statistics22() {
    const selector = '<select id="history-period" aria-label="Период">'+historyPeriods.map(([label,ms]) =>
        '<option value="'+ms+'"'+(ms===statisticsPeriod?" selected":"")+'>'+safe(label)+'</option>').join("")+'</select>';
    return '<div class="strip22">'+tabs22("stats-tab",[["system","Система"],["storage","Накопители"],["connections","Подключения"]],statsPage)+selector+
        '</div><div id="statistics-charts" class="stack22">'+statsContent22()+'</div>';
}
function statsContent22() {
    if(statsPage==="connections") return connections();
    const pair = (a,b) => '<div class="grid stats-pair">'+statisticsMetric(...a)+statisticsMetric(...b)+'</div>';
    if(statsPage==="system") return pair(["cpu","Процессор"],["ram","Оперативная память"])+statisticsDetails();
    return storage22()+pair(["read","Чтение с диска"],["write","Запись на диск"])+'<p class="stats-note">Источник Том данных — счётчики раздела в /proc/diskstats. Кэш файлов и сетевой трафик SMB здесь не учитываются.</p>';
}
// The manufacturer rating is a label only. Partition sizes come from
// sectors, while filesystem utilisation comes from statfs.
function nominalSSD(bytes) {
    if (!Number.isSafeInteger(bytes) || bytes<=0) return "";
    const scale=bytes>=1e12 ? 1e12 : bytes>=1e9 ? 1e9 : bytes>=1e6 ? 1e6 : bytes>=1e3 ? 1e3 : 1;
    const label=scale===1e12?"ТБ":scale===1e9?"ГБ":scale===1e6?"МБ":scale===1e3?"КБ":"Б";
    const raw=bytes/scale, whole=Math.floor(raw);
    const nominal=raw<=whole*1.03 ? whole : raw;
    return byteFormat.format(nominal)+" "+label;
}
function partition223(p) {
    const used=p.Total>0 && Number.isFinite(p.Used) ? 100*p.Used/p.Total : null;
    const line=(name,value)=>'<div><dt>'+name+'</dt><dd>'+safe(value)+'</dd></div>';
    return '<article><div class="part-head"><h3>'+safe(p.Name)+'</h3><span class="part-status">'+
        (p.Connected?'<span class="part-online">Подключён</span>':'Отключён')+'</span></div>'+
        '<div class="part-capacity"><strong>'+safe(p.PartitionBytes?volume(p.PartitionBytes):"—")+'</strong><span>'+safe(p.Filesystem)+'</span></div>'+
        '<div class="part-fill"><span>Заполнено</span><b>'+safe(percent(used))+'</b></div>'+bar(used)+
        '<dl class="space22">'+line("Занято",volume(p.Used))+line("Доступно",volume(p.Available))+'</dl></article>';
}
function storage22() {
    const groups=new Map();
    for(const disk of state.status.disks || []) {
        const key=disk.Connected===false ? "missing:"+disk.Name : disk.Physical || disk.Device || disk.Name;
        if(!groups.has(key)) groups.set(key,[]);
        groups.get(key).push(disk);
    }
    if(!groups.size) return card("Накопители",'<p class="empty">Нет сведений о разделах.</p>');
    return Array.from(groups.values(), parts=>{
        const first=parts[0], capacity=first.DiskBytes;
        if(first.Connected===false) return card(first.Name,'<p class="empty">Раздел не подключён.</p>');
        const nominal=nominalSSD(capacity);
        const title="Накопитель SSD"+(nominal?" — "+nominal:"");
        const count=parts.length, tail=count%100;
        const noun=tail>=11 && tail<=14?"разделов":count%10===1?"раздел":count%10>=2 && count%10<=4?"раздела":"разделов";
        const summary='<p class="drive-summary">1 физический накопитель · '+count+" "+noun+'</p>';
        const shown=parts.reduce((sum,p)=>sum+p.PartitionBytes,0);
        const diagram=capacity && parts.every(p=>p.PartitionBytes>0) && shown<=capacity
            ? '<div class="map22" role="img" aria-label="'+safe(parts.map(p=>p.Name+" · "+volume(p.PartitionBytes)).join(", "))+'">'+parts.map(p=>
                '<i title="'+safe(p.Name)+' · '+safe(volume(p.PartitionBytes))+'" data-width="'+100*p.PartitionBytes/capacity+'"></i>').join("")+'</div>' : "";
        return '<section class="card card-body drive223"><h2>'+safe(title)+'</h2>'+summary+diagram+
            '<div class="vol22">'+parts.map(partition223).join("")+'</div></section>';
    }).join("");
}
function preferences22() {
    const tls=state.certificate||{};
    const valid=tls.expires && Date.parse(tls.expires)>Date.now();

    const general=card("Общие настройки",'<div class="card-body">'+setting("Тема оформления",'<button type="button" class="button" data-theme-button>'+icon(theme==="dark"?"moon":"sun")+(theme==="dark"?"Тёмная":"Светлая")+'</button>')+
        setting('Автообновление данных<small>Раз в 5 секунд</small>','<input type="checkbox" aria-label="Автообновление" role="switch" id="auto-refresh"'+(autoRefresh?' checked':'')+'>')+'</div>');
    const security=card("Авторизация и безопасность",'<div class="card-body">'+
        (admin()?setting("Администратор",action("Изменить логин и пароль","admin-settings")):"")+
        setting("Соединение",location.protocol==="https:"?badge("HTTPS","good"):badge("SSH · локальный доступ"))+
        setting("Сертификат действует до",safe(tls.expires?deviceDate(tls.expires,{dateStyle:"short"})+(valid?"":" · истёк"):"Нет данных"))+setting("Автопродление",safe(tls.renewal || "Статус не подтверждён"))+'</div>');
    return '<div class="grid settings22">'+general+security+'</div>'+views.backups()+ (admin()?updates230():"")+
        card("О программе",'<div class="card-body">'+setting("SaMBa UI · "+safe(panelBuild),'<a href="/source.zip">Исходники этой сборки · AGPL-3.0</a>')+
        '<div class="origin231"><a href="https://github.com/tommilevs/keenetic-smb-ui" target="_blank" rel="noopener noreferrer">На основе keenetic-smb-ui — tommilevs</a></div>'+
        $("release-notes-235").innerHTML+'<details class="release-notes"><summary>История предыдущих версий</summary>'+["234","233","232","231","230","223","222","221","220","210","200"].map(v=>$("release-notes-"+v).innerHTML).join("")+'</details>'+'</div>');
}
function showLogin22() {
    $("login-error").hidden=true;
    $("login-dialog").showModal();
}
function initializeWorkspace22() {
    const form=$("login-form"), key=$("login-key"), toggle=$("reveal-key");
    $("login-cancel").onclick=()=>$("login-dialog").close();
    $("login-dialog").onclose=()=>{
        form.reset();
        key.type="password";
        toggle.setAttribute("aria-pressed","false");
        toggle.setAttribute("aria-label","Показать пароль");
    };
    toggle.onclick=()=>{
        key.type=key.type==="password"?"text":"password";
        toggle.setAttribute("aria-label",key.type==="text"?"Скрыть пароль":"Показать пароль");
        toggle.setAttribute("aria-pressed",String(key.type==="text"));
    };
    form.onsubmit=async event=>{
        event.preventDefault();
        const submit=form.querySelector("[type=submit]");
        if(submit.disabled) return;
        submit.disabled=true;
        try {
            await api("/api/login",{user:form.elements.user.value,password:key.value,remember:form.elements.remember.checked});
            $("login-dialog").close();
            await refresh(true);
        } catch(error) {
            $("login-error").textContent=error.message;
            $("login-error").hidden=false;
        } finally {submit.disabled=false;}
    };
    initializeFiles22();
}
function sizeBars22(root) {
    root.querySelectorAll("[data-width]").forEach(node=>node.style.width=node.dataset.width+"%");
}
function enhanceWorkspace22() {
    $("view").dataset.page=route;
    $("view").querySelectorAll("tbody tr").forEach(row=>Array.from(row.cells).forEach((cell,i)=>{
        cell.dataset.label=row.closest("table").tHead?.rows[0]?.cells[i]?.textContent||"";
    }));
    restoreFiles22();
    sizeBars22($("view"));
}
function handleWorkspace22(control,event) {
    const {action:kind,name}=control.dataset;
    if(kind==="stats-tab"){
        statsPage=name;
        render();
        if(statsPage==="connections") refreshLive(true);
        return true;
    }
    if(kind==="show-resources"){sharePage="resources";if(route==="shares")render();return true;}
    if(kind==="share-tab"){
        sharePage=name;
        render();
        startExplorer22();
        return true;
    }
    return admin() && route==="shares" && fileAction22(control,event);
}
