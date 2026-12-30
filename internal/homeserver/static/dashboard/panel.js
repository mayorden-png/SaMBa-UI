"use strict";

const icons = {
  server: '<rect x="4" y="4" width="16" height="7" rx="2"/><rect x="4" y="13" width="16" height="7" rx="2"/><path d="M8 7.5h.1M8 16.5h.1M12 7.5h4M12 16.5h4"/>',
  grid: '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>',
  folder: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>',
  user: '<circle cx="12" cy="8" r="3.3"/><path d="M5 20v-1a7 7 0 0 1 14 0v1"/>',
  shield: '<path d="M12 22s7-3 7-10V5l-7-3-7 3v7c0 7 7 10 7 10Z"/><path d="m9 12 2 2 4-4"/>',
  link: '<path d="M8 15 6 17a3.5 3.5 0 0 1-5-5l4-4a3.5 3.5 0 0 1 5 0M16 9l2-2a3.5 3.5 0 0 1 5 5l-4 4a3.5 3.5 0 0 1-5 0M8 16l8-8"/>',
  disk: '<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M3 13h18M7 16h.1M11 16h.1"/>',
  chart: '<path d="M4 3v17h17M8 14l4-5 4 3 4-7"/>',
  log: '<path d="M7 3h7l4 4v14H7zM14 3v5h5M10 12h5m-5 4h5"/>',
  backup: '<path d="M4 14v6h16v-6M12 4v12m-5-5 5 5 5-5"/>',
  settings: '<path d="M4 6h16M4 12h16M4 18h16M9 4v4m6 2v4m-5 2v4"/>',
  cpu: '<rect x="6" y="6" width="12" height="12" rx="2"/><rect x="9" y="9" width="6" height="6" rx="1"/><path d="M9 3v3m6-3v3M9 18v3m6-3v3M3 9h3m-3 6h3m12-6h3m-3 6h3"/>',
  memory: '<rect x="3" y="7" width="18" height="10" rx="2"/><path d="M7 10v4m5-4v4m5-4v4M7 17v2m5-2v2m5-2v2"/>',
  sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v3m0 14v3M2 12h3m14 0h3M5 5l2 2m10 10 2 2M19 5l-2 2M7 17l-2 2"/>',
  moon: '<path d="M20 15A8 8 0 0 1 9 4a8 8 0 1 0 11 11Z"/>',
  menu: '<path d="M4 6h16M4 12h16M4 18h16"/>',
  close: '<path d="m6 6 12 12M18 6 6 18"/>',
  eye: '<path d="M2 12s4-6 10-6 10 6 10 6-4 6-10 6-10-6-10-6Z"/><circle cx="12" cy="12" r="2.5"/>'
};
const routes = {
  overview: ["Обзор", "Состояние файлового сервера", "grid"],
  users: ["Пользователи", "Доступ к файловому серверу", "user"],
  shares: ["Сетевые папки", "Файловый менеджер и ресурсы SMB", "folder"],
  access: ["Права доступа", "Доступ пользователей к сетевым папкам", "shield"],
  stats: ["Статистика", "Система, накопители и подключения", "chart"],
  journal: ["Журнал", "События файлового сервера и панели", "log"],
  settings: ["Настройки", "Параметры панели и резервные копии", "settings"]
};

const $ = id => document.getElementById(id);
const panelBuild = $("panel-build").textContent;
$("mobile-panel-build").textContent = panelBuild;
let route = "overview";
let state;
let theme = "dark";
let pending = false;
let sessionAction;
let knownAccounts = [];
let mediaRelative = "";
let submitBusy = false;
let autoRefresh = true;
const setting=(name,value)=>'<div class="setting"><strong>'+name+'</strong>'+value+'</div>';
let livePending = false;
let fileBrowser;
let journal;
let backupHash = "";
const liveRoutes = new Set(["overview", "stats"]);
const overviewPeriod = 5 * 60 * 1000;
const historyPeriods = [["Последние 5 минут", overviewPeriod], ["Последний час", 3600000], ["Последние 24 часа", 86400000]];
let statisticsPeriod = overviewPeriod;
const units = new Intl.NumberFormat("ru-RU", {maximumFractionDigits: 1});
const safe = value => String(value ?? "—").replace(/[&<>"']/g, char =>
    ({"&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;"}[char]));
const icon = name => '<svg viewBox="0 0 24 24" aria-hidden="true">' + icons[name] + '</svg>';
const badge = (text, tone = "") => '<span class="badge ' + tone + '">' + safe(text) + '</span>';
// Keep raw bytes for calculations and pick the scale before formatting.
const byteUnits = ["Б", "КБ", "МБ", "ГБ", "ТБ"];
const byteFormat = new Intl.NumberFormat("ru-RU", {maximumFractionDigits:2});
const tbFormat = new Intl.NumberFormat("ru-RU", {minimumFractionDigits:2,maximumFractionDigits:2});
function byteScale(bytes) {
    let index=0, divisor=1;
    while (index<byteUnits.length-1 && bytes>=divisor*1024) {
        divisor*=1024;
        index++;
    }
    return {divisor,unit:byteUnits[index]};
}
function volume(bytes) {
    if (!Number.isFinite(bytes) || bytes<0) return "—";
    const {divisor,unit}=byteScale(bytes);
    const value=bytes/divisor;
    const label=value>0 && value<0.01 ? "менее 0,01" : (unit==="ТБ"?tbFormat:byteFormat).format(value);
    return label+" "+unit;
}
const percent = value => Number.isFinite(value) ? units.format(value) + "%" : "—";
const rate = value => Number.isFinite(value)&&value>=0 ? volume(value)+"/с" : "—";
const bar = width => Number.isFinite(width)
    ? '<div class="bar" aria-hidden="true"><i data-width="' + Math.max(0, Math.min(100, width)) + '"></i></div>'
    : "";
const folderName = name => '<span class="name">' + icon("folder") + safe(name) + '</span>';
const admin = () => Boolean(state?.administrator && !state.read_only);
const action = (label, kind, name = "") => '<button class="button" type="button" data-action="' + kind +
    '" data-name="' + safe(name) + '">' + safe(label) + '</button>';

function table(headers, rows, empty) {
    if (!rows.length) return '<p class="empty">' + safe(empty) + '</p>';
    return '<div class="table-wrap"><table><thead><tr>' + headers.map(h => '<th scope="col">' + safe(h) + '</th>').join("") +
        '</tr></thead><tbody>' + rows.map(row => '<tr>' + row.map((value,i) => '<td data-label="' + safe(headers[i]) + '">' + value + '</td>').join("") + '</tr>').join("") + '</tbody></table></div>';
}
function card(title, body, action = "") {
    return '<section class="card"><div class="card-header tight"><h2>' + safe(title) + '</h2>' + action + '</div>' + body + '</section>';
}
function metric(label, symbol, value, note, usage) {
    return '<section class="card metric"><div class="metric-label">' + safe(label) + icon(symbol) +
        '</div><div class="metric-value">' + safe(value) + '</div><small>' + safe(note) + '</small>' + bar(usage) + '</section>';
}
function diskCard(disk, name) {
    const title = "Раздел " + name;
    if (disk?.Connected===false) return card(title,'<p class="empty">Раздел не подключён.</p>');
    if (!disk) return card(title, '<p class="empty">Сведения о разделе недоступны.</p>');
    const percentUsed = disk.Total ? 100 * disk.Used / disk.Total : null;
    return '<section class="card card-body"><div class="card-header"><h2>' + title + '</h2>' + badge("Подключён", "good") +
        '</div><div class="disk"><div class="ring" data-used="' + Math.max(0, Math.min(100, percentUsed)) + '"><div class="ring-center"><b>' +
        safe(percent(percentUsed)) + '</b><small>занято</small></div></div><div class="disk-details"><strong>' + safe(volume(disk.Available)) +
        '</strong><span>доступно · ФС ' + safe(volume(disk.Total)) + '</span><span>Занято ' + safe(volume(disk.Used)) +
        '</span></div></div><div class="disk-foot"><span class="muted">' + safe(disk.Filesystem) + '</span><span class="muted">' +
        safe(disk.PartitionBytes?volume(disk.PartitionBytes):"") + '</span></div></section>';
}
const chartFields = {
    io: ["read", "write"],
    cpu: ["cpu"], ram: ["ram"], read: ["read"], write: ["write"]
};
const historyEnd = () => state.status.sample.at || Date.now();
function chartHistory(period, end = historyEnd()) {
    return (state.history ?? []).filter(point => point.at >= end - period && point.at <= end);
}
function chartCard(title, kind, period) {
    const hasData = chartHistory(period).some(point => chartFields[kind].some(field => Number.isFinite(point[field])));
    const sample = state.status.sample;
    const legends = kind === "io" ? [["Чтение с диска", rate(sample.read)], ["Запись на диск", rate(sample.write)]]
        : [["CPU", percent(sample.cpu)], ["RAM", percent(sample.ram)]];
    const periodLabel = route === "overview" && hasData ? '<small class="muted">Последние 5 минут</small>' : "";
    const empty = state.preview ? "На лабораторной копии показатели роутера не опрашиваются." :
        route === "overview" ? "За последние 5 минут нет замеров." : "За выбранный период нет замеров.";
    return '<section class="card card-body"><div class="card-header"><h2>' + safe(title) + '</h2>' + periodLabel +
        '</div><div class="legend">' + legends.map(([label, value]) => '<span><i></i>' + safe(label) + ' <strong>' + safe(value) + '</strong></span>').join("") +
        '</div>' + (hasData ? '<canvas class="chart" data-chart="' + kind + '" data-period="' + period + '" aria-label="' + safe(title) + '" role="img"></canvas>' :
            '<p class="empty">' + empty + '</p>') + '</section>';
}

function statisticsMetric(field, title) {
    const disk = field === "read" || field === "write";
    const value = state.status.sample[field];
    const formatter = disk ? rate : percent;
    const summary = state.status.periods?.[statisticsPeriod]?.[field];
    const measured = summary?.seconds > 0;
    const foot = disk ? '<dl class="stats-summary">' + [
        ["Средняя", measured ? rate(summary.bytes / summary.seconds) : "—"],
        ["Пик", measured ? rate(summary.peak) : "—"],
        ["Объём", measured ? volume(summary.bytes) : "—"]
    ].map(([label, amount]) => '<div><dt>' + safe(label) + '</dt><dd>' + safe(amount) + '</dd></div>').join("") + '</dl>' +
        (measured && summary.seconds * 1000 < statisticsPeriod - 5000 ? '<small class="muted">Замеров за ' + safe(Math.round(summary.seconds/60*10)/10) + ' мин выбранного периода.</small>' : "") : "";
    const chart = chartHistory(statisticsPeriod).some(point => Number.isFinite(point[field]))
        ? '<canvas class="chart" data-chart="' + field + '" data-period="' + statisticsPeriod + '" role="img" aria-label="' + safe(title) + '"></canvas>'
        : '<p class="empty">За выбранный период нет замеров.</p>';
    return '<section class="card card-body stats-metric"><h2>' + safe(title) + '</h2><div class="metric-value">' + safe(formatter(value)) + '</div>' + (disk?'<small class="chart-unit">Шкала · '+chartScale22(field,statisticsPeriod).unit+'</small>':'') + chart + foot + '</section>';
}
// A missing counter is different from a measured zero. An SMB session
// confirms a connection, but cannot prove that a transfer is in progress.
function applicationState(app, sessions) {
    const {down, up, reason} = app.network || {};
    const valid = n => Number.isFinite(n) && n >= 0;
    if (down > 0 && up > 0) return ["Активная передача","both"];
    if (down > 0) return [app.peer || app.name==="Samba4" ? "Приём" : "Загрузка","in"];
    if (up > 0) return [app.peer || app.name==="Samba4" ? "Отдача" : app.name === "qBittorrent" ? "Раздача" : "Активная передача","out"];
    if (app.name === "TorrServer" && app.network?.torrents > 0) return ["В работе","online"];
    if (valid(down) || valid(up)) return ["Ожидание","idle"];
    if(app.peer && app.peer.online) return ["Подключено","online"];
    if (app.name === "Samba4" && valid(sessions)) return sessions > 0 ? ["Есть подключения","online"] : ["Ожидание","idle"];
    if (app.name === "TorrServer" && reason === "В API нет активных торрентов") return ["Ожидание","idle"];
    if (app.name === "TorrServer" && reason) return ["Ошибка API","unknown"];
    if (app.read > 0 || app.write > 0) return ["Активная передача","online"];
    if (valid(app.read) && valid(app.write) && !app.network?.reason) return ["Ожидание","idle"];
    return ["Недоступно","unknown"];
}

function statisticsDetails(onlySMB = false) {
    if (!admin()) return '<p class="muted">Подробности SMB и процессов доступны администратору.</p>';
    const apps=(state.status.processes || []).filter(app=>!onlySMB || app.name==="Samba4");
    const disk=!onlySMB && apps.some(app=>Number.isFinite(app.read)||Number.isFinite(app.write));
    const headers=[onlySMB?"IP клиента":"Приложение","Состояние","Приём","Отдача","Объём за период"];
    if (disk) headers.push("Диск · чтение / запись");
    const rows=[];
    for(const app of apps){
        rows.push(app);
        if(onlySMB && app.name==="Samba4"){
            for(const peer of app.network?.peers||[]){
                if(peer.online || peer.network.periods?.[statisticsPeriod]) rows.push({name:peer.ip,peer,network:peer.network});
            }
        }
    }
    const values=rows.map(app=> {
        const net=app.network||{}, total=net.periods?.[statisticsPeriod];
        const [label,tone]=app.peer && !app.peer.online ? ["Завершено","idle"] : applicationState(app,smbCount());
        const name=app.peer ? safe(app.name) : onlySMB ? "Всего" : app.name==="Samba4"
            ? '<button class="smb-jump" data-action="stats-tab" data-name="connections" aria-label="Samba4 · открыть список SMB-сеансов">Samba4 <span aria-hidden="true">→</span></button>'
            : safe(app.name);
        const speed=(key,title)=>'<td class="flow-'+key+'"><small>'+title+'</small>'+safe(rate(net[key]))+'</td>';
        const amount=(key,title)=>'<span aria-label="'+title+'"><i aria-hidden="true">'+(key==="received"?"↓":"↑")+'</i>'+safe(volume(total?.[key]))+'</span>';
        const totals=total?amount("received","Принято")+amount("sent","Отправлено"):"—";
        return '<tr class="meter-'+tone+(app.peer?" smb-peer":app.name==="Samba4"?" smb-total":"")+'"><th scope="row">'+name+'</th><td><span class="meter-state">'+label+'</span></td>'+
            (app.name==="Samba4" && !total && !Number.isFinite(net.down) && !Number.isFinite(net.up)
                ? '<td class="flow-sum" colspan="3"><span class="muted">Нет замеров за период</span></td>'
                : speed("down","Приём")+speed("up","Отдача")+'<td class="flow-sum"><small>За период</small>'+totals+'</td>')+
            (disk && app.peer ? '<td class="smb-no-disk">—</td>' : disk?'<td class="flow-disk"><small>Диск · чтение / запись</small>'+safe(rate(app.read))+' / '+safe(rate(app.write))+'</td>':'')+'</tr>';
    });
    const body=apps.length?'<div class="app-meter"><table><thead><tr>'+headers.map(title=>'<th scope="col">'+title+'</th>').join("")+'</tr></thead><tbody>'+values.join("")+'</tbody></table></div>'
        : '<p class="empty">Нет данных о запущенных приложениях.</p>';
    const notes=new Set(["↓ Принято, ↑ отправлено. Объём за выбранный период учитывает измеренные интервалы по 30 с. Приём и отдача учитываются независимо, по доступным данным. Прочерк означает отсутствие данных."]);
    for (const app of apps) {
        const net=app.network||{};
        if(app.name==="TorrServer") notes.add("TorrServer · показан обмен с пирами. При пропуске скорости берётся разница счётчиков за интервал. Воспроизведение из буфера возможно при нулевом приёме.");
        if (net.reason) notes.add(app.name+" · "+net.reason);
        if (net.volume_reason && net.volume_reason!==net.reason) notes.add(app.name+" · "+net.volume_reason);
    }
    const reasons=new Set(apps.map(app=>app.disk_reason).filter(Boolean));
    for (const reason of reasons) notes.add(reason);
    if (disk) notes.add("Дисковые операции учитываются по всем томам процесса. Открытый файл не позволяет выделить операции тома.");
    const help='<details class="meter-help"><summary aria-label="Как рассчитана активность приложений">i</summary><div>'+
        [...notes].map(line=>'<p>'+safe(line)+'</p>').join("")+'</div></details>';
    return card(onlySMB?"Трафик Samba4 по IP":"Активность приложений",body+'<p class="stats-note">Samba4 · TCP 445 с учётом служебного трафика. Приём — запись на сервер, отдача — чтение с сервера. Подключения одного IP суммируются. История с запуска панели.</p>',help);
}
const smbCount = () => state.status.sample.connections;
function smbTable() {
    const {clients, source} = state.status;
    if (!admin()) return '<p class="empty">Войдите как администратор, чтобы посмотреть сведения о сеансах SMB.</p>';
    const rows = clients ?? [];
    const since = value => {
        const time = Date.parse(String(value).replace(/([+-]\d\d)(\d\d)$/, "$1:$2"));
        return Number.isFinite(time) ? units.format(Math.max(0, Math.floor((Date.now() - time) / 60000))) + " мин" : "—";
    };
    const body = table(["Устройство", "IP", "Порт клиента", "Сеть", "Пользователь", "Ресурс", "Протокол", "Длительность"], rows.map(client =>
        [client.Name, client.IP, client.Port, client.Access, client.User, client.Share, client.Dialect, since(client.Since)].map(value => safe(value || "—"))),
        source ? "Нет активных SMB-сеансов." : "Сведения о сеансах SMB недоступны.");
    return source === "tcp" && rows.length ? '<p class="notice">Пользователь и ресурс отображаются, когда файловый сервер сообщает сведения о сеансе.</p>' + body : body;
}
function panelClients() {
    if (!admin()) return '<p class="empty">Войдите как администратор, чтобы посмотреть сведения о посетителях.</p>';
    const when = value => deviceDate(value,{hour:"2-digit",minute:"2-digit",second:"2-digit"});
    const rows = (state.presence?.clients || []).map(client => [
        safe(client.IP), safe(client.Access), safe(client.Device + " · " + client.Browser), safe(client.Role),
        safe(when(client.FirstSeen)), safe(when(client.LastSeen)),
        badge(client.Active ? "Активно" : "Недавно", client.Active ? "good" : "muted")
    ]);
    return table(["IP", "Доступ", "Устройство и браузер", "Режим", "Первый запрос", "Последняя активность", "Состояние"], rows,
        "За последние 30 минут посещений не зарегистрировано.");
}
function connections() {
    return (admin()?statisticsDetails(true):"") + card("Панель · активно " + (state.presence?.active ?? "—"), panelClients(), action("Обновить", "refresh-connections")) +
        card("SMB-сеансы · " + (smbCount() ?? "—"), smbTable());
}
function overview() {
    const status = state.status;
    const sample = status.sample;
    const metrics = [
        metric("Файловый сервер", "server", state.preview ? "Копия" : !sample.at ? "—" : status.running ? "Работает" : "Недоступен", "Версия программы " + panelBuild),
        metric("Подключения", "link", state.presence?.active ?? "—", "В панели · SMB-сеансов: " + (smbCount() ?? "—")),
        metric("Процессор", "cpu", percent(sample.cpu), "Загрузка роутер", sample.cpu),
        metric("Оперативная память", "memory", volume(status.ram_used), status.ram_total ? "из " + volume(status.ram_total) : "Недоступно", sample.ram)
    ].join("");
    return '<div class="grid metrics">' + metrics + '</div><div class="grid accent">' + chartCard("Активность диска данных", "io", overviewPeriod) +
        diskCard(status.disks?.[0], status.disks?.[0]?.Name || "Данные") + '</div><div class="grid lists">' +
        card("Сетевые папки", table(["Ресурс", "Состояние"], state.shares.slice(0, 3).map(share =>
            [folderName(share.name), badge(share.disabled ? "Отключена" : "Опубликована", share.disabled ? "muted" : "good")]), "Ресурсов нет."),
            '<a href="#shares" data-action="show-resources">Все ' + safe(state.shares.length) + ' →</a>') +
        card("Подключения", table(["Служба", "Активно"], [["Веб-панель", safe(state.presence?.active)], ["SMB", safe(smbCount())]], "Данные недоступны."), '<a href="#connections">Все подключения →</a>') +
        '</div><p class="overview-counts"><a href="#shares" data-action="show-resources">Ресурсы · ' + safe(state.shares.length) +
        '</a><a href="#users">Пользователи SMB · ' + safe(state.users_available ? state.users.length : "—") + '</a></p>';
}
let updateView230=null, eventView230={items:[]}, eventFilter230={key:"",category:"",level:""};
const labels230={smb:"SMB",users:"Пользователи",shares:"Сетевые папки",files:"Файловые операции",access:"Права доступа",security:"Безопасность",system:"Система",backup:"Резервное копирование",restore:"Восстановление",check:"Проверка",update:"Обновления",download:"Загрузка",integrity:"Целостность",signature:"Подпись",compatibility:"Совместимость",install:"Установка",rollback:"Откат",management:"Управление",auth:"Авторизация",error:"Ошибка",success:"Успешно",warning:"Предупреждение",info:"Информация"};
function updates230(){
    const u=updateView230||{}, opts=u.Flags||{}, available=u.Available&&u.Status==="available",enabled=!!u.Link;
    const toggle=(id,title,checked,disabled)=>setting('<label for="'+id+'">'+title+'</label>', '<span class="auto-refresh"><input type="checkbox" role="switch" aria-label="'+title.split("<")[0]+'" id="'+id+'" '+(checked?'checked ':'')+(disabled?'disabled':'')+'></span>');
    const info=!enabled&&updateView230?'Источник обновлений не настроен':u.State||"Получение сведений…";
    const date=enabled && u.Last && Date.parse(u.Last)>0 ? " · "+deviceDate(u.Last) : "";
    const release=u.Link?'<a target="_blank" rel="noopener noreferrer" href="'+safe(u.Link+'/releases')+'">GitHub ↗</a>':'';
    return card("Обновления",'<div class="card-body updates230"><div class="setting"><div><strong>Установлена '+safe(panelBuild)+'</strong><small role="status">'+safe(info+date)+'</small></div>'+release+'</div>'+
    (available?'<details class="release-notes"><summary>Что нового в '+safe(u.Available)+'</summary><p class="changes230">'+safe(u.Notes||"Описание на GitHub")+'</p></details>':'')+
    toggle("watch230","Автоматически проверять обновления<small>Каждые 24 часа</small>",opts.Check??true,!enabled)+toggle("apply230","Автоматически устанавливать обновления",opts.Install??false,!enabled||opts.Check===false)+
    '<div class="tools230">'+(enabled?action("Проверить обновления","release-check"):"")+(available?action("Установить "+safe(u.Available),"release-apply"):"")+'</div></div>');
}
async function productStatus230(body){
    if(!admin()){updateView230=null;return}
    const view=await api("/api/updates",body);
    if(!admin())return;
    updateView230=view;
    let spot=$("release-alert");
    if(!spot){spot=document.createElement("aside");spot.id="release-alert";spot.className="notice";$("view").before(spot)}
    spot.hidden=!(view.Status==="available"||view.Status==="pending");
    spot.textContent=spot.hidden?"":view.State+" · Настройки → Обновления"
    if(state && route==="settings"&&!$("admin-dialog").open)render()
}
async function versionCommand230(install){
    const rel=updateView230?.Available;
    if(install&&!confirm("Установить "+rel+"? После проверок и резервного копирования перезапустится только панель."))return;
    document.querySelectorAll(".updates230 button,.updates230 input").forEach(el=>el.disabled=true)
    const msg=document.querySelector(".updates230 [role=status]");
    if(msg)msg.textContent=install?"Загрузка и проверка. В случае ошибки будет выполнен откат.":"Проверяем стабильные версии…";
    try{
       await productStatus230({action:install?"install":"check",version:install?rel:""});
    }catch(error){
       if(!install){setError(error);await productStatus230().catch(()=>{});return}
       if(msg)msg.textContent="Ожидаем подтверждения запуска…";
    }
    if(!install)return;
    for(let i=0;i<32;i++){
       await new Promise(resolve=>setTimeout(resolve,2000));
       try{
         const r=await api("/api/dashboard")
         if(r.status && !r.administrator){location.reload();return}
         if(r.administrator){const u=await api("/api/updates");if(u.Status!=="pending"){await productStatus230();return}}
       }catch{}
    }
    setError(Error("Запуск не подтверждён. Проверьте раздел «Журнал» или состояние через SSH."));
}
function deviceDate(value,opts={year:"numeric",month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",second:"2-digit"}){
    if(!value||String(value).startsWith("0001-"))return "Время неизвестно";
    const d=new Date(value);
    if(!Number.isFinite(d.getTime()))return "Время неизвестно";
    const ref=state?.status?.DeviceNow||String(value);
    const z=ref.slice(-6);
    let minutes=0;
    if(/^[+-]\d\d:\d\d$/.test(z))minutes=(z[0]==="-"?-1:1)*(Number(z.slice(1,3))*60+Number(z.slice(4)));
    return new Date(d.getTime()+minutes*60000).toLocaleString("ru-RU",{...opts,timeZone:"UTC"})
}
function events230(){
    // Filters are applied to the original rows, before grouping.
    // One feed for all sources; export retains individual timestamps.
    if(!admin())return "";
    const filter=(axis,title,items)=>'<select aria-label="'+title+'" data-filter230="'+axis+'"><option value="">'+title+'</option>'+
      items.map(item=>'<option value="'+safe(item)+'" '+(eventFilter230[axis]===item?'selected':'')+'>'+safe(labels230[item]||item)+'</option>').join("")+'</select>';
    const category=["system","smb","auth","users","shares","access","files","backup","restore","update","security"];
    for(const entry of eventView230.items||[]) if(!category.includes(entry.Category))category.push(entry.Category);
    const tools=filter("category","Все категории",category)+filter("level","Все уровни",["success","info","warning","error"])+
       '<input id="find231" type="search" placeholder="Поиск по журналу" value="'+safe(eventFilter230.key)+'" aria-label="Поиск по журналу">'+
       '<div>'+action("Обновить","refresh-journal")+action("Копировать","events-copy")+action("Скачать","events-save")+'</div>';
    return card("Журнал событий",'<div class="card-body"><div class="journal231">'+tools+'</div><div id="rows230">'+renderEvents230()+'</div></div>')
}
function chosenEvents230(){
    const f=eventFilter230, q=f.key.trim().toLowerCase();
    return (eventView230.items||[]).filter(row=>(!f.category||f.category===row.Category)&&(!f.level||f.level===row.Level)&&
      (!q||[row.Message,row.Details,labels230[row.Category],labels230[row.Level],time230(row)].join(" ").toLowerCase().includes(q)))
}
function time230(row){return deviceDate(row.At)}
function renderEvents230(){
    const groups=new Map(),list=[];
    for(const row of chosenEvents230()){
        const key=row.Level==="warning"?JSON.stringify([row.Category,row.Message,row.Details?.replace(/^\[[\d /:.,-]+\]/,"")]):null;
        if(key&&groups.has(key)){groups.get(key).push(row);continue}
        const batch=[row];list.push(batch);if(key)groups.set(key,batch)
    }
    const note=journal?.status||eventView230.notice||"";
    const errors=(note?'<p class="notice">'+safe(note)+'</p>':'')+(eventView230.storageError?'<p class="notice">Не удалось сохранить историю журнала.</p>':'');
    return errors+(list.map(batch=>{
      const row=batch[0], multi=batch.length>1;
      const span=multi?'<small>Повторений: '+batch.length+' · впервые '+safe(time230(batch.at(-1)))+' · последнее '+safe(time230(row))+'</small>':'';
      const detail=multi?batch.map(r=>time230(r)+" · "+(r.Details||r.Message)).join("\n"):row.Details;
      return '<article class="event230 level-'+safe(row.Level)+'"><header><time>'+safe(time230(row))+'</time><span>'+safe(labels230[row.Category]||row.Category)+'</span>'+badge(labels230[row.Level]||row.Level,({error:"bad",success:"good",warning:"warn",info:"blue"})[row.Level]||"")+'</header><b>'+safe(row.Message)+'</b>'+span+
        (detail?'<details><summary>Подробности</summary><pre>'+safe(detail)+'</pre></details>':'')+'</article>'
    }).join("")||'<p class="empty">Событий по этому фильтру нет.</p>')
}
document.addEventListener("input",e=>{
    if(e.target.id!=="find231"||!admin())return;
    eventFilter230.key=e.target.value;
    $("rows230").innerHTML=renderEvents230()
});
async function exportEvents230(save){
    const text=chosenEvents230().map(row=>[time230(row),labels230[row.Category]||row.Category,labels230[row.Level],row.Message,row.Details].filter(Boolean).join(" · ")).join("\n")
    if(!save){await navigator.clipboard.writeText(text);return}
    const link=document.createElement("a");
    link.href=URL.createObjectURL(new Blob(["\uFEFF",text],{type:"text/plain;charset=utf-8"}));
    link.download="SaMBa-UI-events.txt";link.click();setTimeout(()=>URL.revokeObjectURL(link.href),4000)
}
document.addEventListener("change",async e=>{
    const f=e.target.dataset.filter230
    if(f){eventFilter230[f]=e.target.value;$("rows230").innerHTML=renderEvents230();return}
    if(!["watch230","apply230"].includes(e.target.id)||!admin())return;
    if(e.target.id==="apply230"&&e.target.checked&&!confirm("Автоматически ставить только проверенные стабильные версии с резервным копированием и откатом?")){e.target.checked=false;return}
    const check=$("watch230").checked
    try{await productStatus230({action:"preferences",check,install:check&&$("apply230").checked})}catch(err){setError(err);render()}
})

const views = {
    overview,
    shares: shareWorkspace,
    users: () => admin() ? card("Учётные записи SMB", table(["Пользователь", "Состояние", "Действия"],
        knownAccounts.map(user => [safe(user.name), badge(user.disabled ? "Отключён" : "Активен", user.disabled ? "muted" : "good"),
            user.protected ? badge("Исходная запись", "muted") : '<div class="table-actions">' +
                (state.preview ? action("Переименовать", "rename-user", user.name) : "") + action("Пароль", "password-user", user.name) +
                action(user.disabled ? "Включить" : "Отключить", "toggle-user", user.name) +
                (user.disabled ? action("Удалить", "delete-user", user.name) : "") + '</div>']),
        "Учётных записей нет."), action("Добавить пользователя", "new-user")) :
        card("Учётные записи SMB", table(["Пользователь"], state.users.map(user => [safe(user)]), state.users_available ? "Учётных записей нет." : "Список пользователей недоступен.")),
    access: () => '<p class="notice">В таблице показаны настройки SMB. Кнопка «Проверить» отдельно оценивает чтение по правам файловой системы.</p>' +
        card("Матрица доступа", table(["Ресурс", ...state.users], state.shares.map(share =>
            [folderName(share.name), ...state.users.map(user => accessCell(share, user))]), "Ресурсов нет."),
        admin() ? action("Сохранить права", "save-rights") : ""),
    stats: statistics22,
    journal: () => !admin() ? card("Журнал", '<p class="empty">Войдите как администратор, чтобы открыть журнал.</p>') :
        events230(),
    backups: () => !admin() ? card("Резервные копии", '<p class="empty">Войдите как администратор, чтобы скачать резервную копию.</p>') :
        card("Резервное копирование и восстановление", '<div class="card-body"><div class="setting"><strong>Конфигурация SMB</strong>' + action("Скачать smb.conf", "config-backup") + '</div>' +
            '<div class="setting"><strong>Конфигурация, базы учётных записей и снимок прав SMB</strong>' + (state.backup_full ? action("Создать полный архив", "full-backup") : '<span class="muted">Недоступен снимок базы пользователей SMB</span>') + '</div>' +
            backupControls230() + (backupHash ? '<p class="backup-hash">SHA-256 скачанного архива <code>' + safe(backupHash) + '</code></p>' : '') + '</div>'),
    settings: preferences22
};

const logBlock = (value, empty) => value ? '<pre class="journal-content">' + safe(value) + '</pre>' : '<p class="empty">' + safe(empty) + '</p>';
const childPath = (base, name) => base ? base + "/" + name : name;
const parentPath = value => value.split("/").slice(0, -1).join("/");
const fileURL = (path, fields = {}) => path + "?" + new URLSearchParams(fields);

async function openJournal() {
    if (!admin()) return;
    try { journal = {}; if(admin())eventView230=await api("/api/events");else eventView230={items:[]}; }
    catch (error) { eventView230={items:[]}; journal = {status:error.message}; }
    if (route === "journal" && !$("find231")?.matches(":focus")) render();
}

function accessCell(share, user) {
    const level = share.writers?.includes(user) ? "write" : share.readers?.includes(user) ? "read" : "none";
    if (!admin() || share.name === "SambaTest") {
        return level === "write" ? badge("В списке записи", "good") : level === "read" ? badge("В списке доступа") : badge("Нет в списках", "muted");
    }
    return '<select class="compact access-' + level + '" data-share="' + safe(share.name) + '" data-user="' + safe(user) +
        '" data-initial="' + level + '" aria-label="' + safe(share.name + " · " + user) + '">' +
        [["none","Нет доступа"],["read","Чтение"],["write","Чтение и запись"]].map(([value,label]) =>
            '<option value="' + value + '"' + (value === level ? " selected" : "") + '>' + label + '</option>').join("") + '</select>' +
        (knownAccounts.find(account => account.name === user)?.disabled ? badge("Учётка отключена", "muted") : "") +
        action("Проверить", "check-read", JSON.stringify([share.name, user]));
}

async function api(path, body) {
    const options = body === undefined ? {} : {method:"POST",
        headers:{"Content-Type":"application/json","X-HomeServer-Action":"1"}, body:JSON.stringify(body)};
    const response = await fetch(path, {cache:"no-store", ...options});
    const json = (response.headers.get("Content-Type") || "").includes("application/json");
    const data = json ? await response.json() : await response.text();
    if (!response.ok) throw new Error(json ? data.error : data.trim());
    return data;
}

async function downloadBackup(full, data) {
    if (!data.plain && data.password !== data.confirm) throw new Error("Пароли архива не совпадают.");
    const response = await fetch("/api/backup/download", {method:"POST", cache:"no-store",
        headers:{"Content-Type":"application/json", "X-HomeServer-Action":"1"}, body:JSON.stringify({password:data.password||"",plain:!!data.plain,full})});
    if (!response.ok) {
        const message = (response.headers.get("Content-Type") || "").includes("application/json") ?
            (await response.json()).error : (await response.text()).trim();
        throw new Error(message);
    }
    const url = URL.createObjectURL(await response.blob());
    try {
        const link = document.createElement("a");
        link.href = url;
        link.download = response.headers.get("Content-Disposition")?.split('"')[1] || ("SaMBa-UI_"+panelBuild+(data.plain?".tar.gz":".hsbackup"));
        document.body.append(link);
        link.click();
        link.remove();
        backupHash = response.headers.get("X-Backup-SHA256") || "";
    } finally { setTimeout(() => URL.revokeObjectURL(url), 30000); }
}

async function uploadShareFile(share, path, body, replace, version = "") {
    const url = fileURL("/api/files/upload", {share, path, replace:replace ? "1" : "0"});
    const headers = {"Content-Type":"application/octet-stream", "X-HomeServer-Action":"1"};
    if (version) headers["If-Match"] = version;
    const response = await fetch(url, {method:"POST", headers, body});
    if (response.ok) return;
    const json = (response.headers.get("Content-Type") || "").includes("application/json");
    throw new Error(json ? (await response.json()).error : (await response.text()).trim());
}

async function editTextFile(name) {
    const browser = fileBrowser;
    const {share, path} = browser;
    const source = childPath(path, name);
    try {
        const response = await fetch(fileURL("/api/files/download", {share, path:source}), {cache:"no-store"});
        const version = response.headers.get("ETag");
        const size = Number(response.headers.get("Content-Length"));
        if (!response.ok || !version || !response.headers.has("Content-Length") || size > 262144) throw new Error("Файл недоступен для текстового редактирования.");
        const text = new TextDecoder("utf-8", {fatal:true, ignoreBOM:true}).decode(await response.arrayBuffer());
        if (route !== "shares" || fileBrowser !== browser || $("admin-dialog").open) return;
        dialog("Изменить «" + name + "»", '<label>Текст UTF‑8<textarea class="file-text-editor" name="text"></textarea></label>',
            async data => {
                const bytes = new TextEncoder().encode(text.includes("\r\n") ? data.text.replace(/\r?\n/g, "\r\n") : data.text);
                if (bytes.length > 262144) throw new Error("Размер текста превышает 256 КБ.");
                await uploadShareFile(share, source, bytes, true, version);
                await openFiles(share, path);
            });
        $("admin-body").querySelector("textarea").value = text;
    } catch (error) {
        if (route === "shares" && fileBrowser === browser) {
            $("load-status").textContent = error.message;
            $("load-status").hidden = false;
        }
    }
}

function fileDialog(kind, name) {
    const {share, path} = fileBrowser;
    const pane = activeFilePane;
    const source = name ? childPath(path, name) : "";
    const refreshFiles = () => openFiles(share, path, 0, pane);
    if (kind === "file-upload" || kind === "file-replace") {
        const replace = kind === "file-replace";
        dialog(replace ? "Заменить файл «" + name + "»" : "Загрузить файл",
            '<div class="fields"><label>Файлы<input required type="file" name="file"' + (replace ? "" : " multiple") +
            '></label><p class="muted">До 1 ГБ на файл.</p></div>',
            async ({file}) => {
                const files = replace ? [file] : [...$("admin-body").querySelector("input[type=file]").files];
                if (!files.length || files.length > 40 || files.some(value => !value?.name || value.size > 1073741824)) {
                    throw new Error("Выберите до 40 файлов размером до 1 ГБ каждый.");
                }
                const errors = [];
                for (const value of files) {
                    try { await uploadShareFile(share, replace ? source : childPath(path, value.name), value, replace); }
                    catch (error) { errors.push(value.name + " — " + error.message); }
                }
                await refreshFiles();
                if (errors.length) throw new Error(errors.join("\n"));
            }, replace ? "Заменить" : "Загрузить");
        return;
    }
    if (kind === "file-delete") {
        dialog("Удалить «" + name + "»?",
            '<div class="fields"><p>Папка удаляется вместе с содержимым. Для подтверждения введите точное имя.</p>' + field("Имя", "confirm") + '</div>',
            async data => { await api("/api/files", {share, action:"delete", path:source, confirm:data.confirm}); await refreshFiles(); }, "Удалить");
        return;
    }
    const rename = kind === "file-rename";
    const mkdir = kind === "file-mkdir";
    const copying = kind === "file-copy";
    const title = mkdir ? "Новая папка" : rename ? "Переименовать" : copying ? "Копировать" : "Переместить";
    const content = mkdir || rename ? field("Имя", "target", rename ? name : "") :
        field("Путь назначения в этом ресурсе", "target", copying ? "" : source) +
        '<p class="muted">Введите путь от корня ресурса, включая имя файла или папки.</p>';
    dialog(title, '<div class="fields">' + content + '</div>', async data => {
        const target = mkdir || rename ? childPath(path, data.target) : data.target;
        if ((mkdir || rename) && data.target.includes("/")) throw new Error("Введите имя без косой черты.");
        await api("/api/files", {share, action:mkdir ? "mkdir" : copying ? "copy" : "move", path:source, target});
        await refreshFiles();
    }, mkdir ? "Создать" : title);
}

const field = (label, name, value = "", type = "text") =>
    '<label>' + label + '<input required name="' + name + '" type="' + type +
    '" value="' + safe(value) + '" autocomplete="' + (type === "password" ? "new-password" : "off") + '"></label>';
function dialog(title, body, submit, label = "Сохранить") {
    $("admin-title").textContent = title;
    $("admin-body").innerHTML = body;
    $("admin-error").hidden = true;
    $("admin-submit").textContent = label;
    sessionAction = submit;
    $("admin-dialog").showModal();
}
function setError(error) {
    $("admin-error").textContent = error.message || "Операция не выполнена";
    $("admin-error").hidden = false;
}
async function browseMedia(relative) {
    const dir = await api("/api/media?path=" + encodeURIComponent(relative));
    mediaRelative = relative;
    const entries = $("media-entries");
    if (!entries) return;
    $("media-location").textContent = "Том:/" + relative;
    entries.replaceChildren();
    const open = (label, path) => {
        const b = document.createElement("button");
        b.className = "button";
        b.type = "button";
        b.textContent = label;
        b.addEventListener("click", () => browseMedia(path).catch(setError));
        entries.append(b);
    };
    if (relative) open("Вверх", relative.split("/").slice(0, -1).join("/"));
    for (const name of dir.names) open(name, relative ? relative + "/" + name : name);
    const choose = $("choose-folder");
    if (choose) {
        choose.disabled = !relative;
        choose.onclick = () => {
            $("selected-path").value = dir.path;
            $("chosen-folder").textContent = "Том:/" + relative;
        };
        return;
    }
    const editable = Boolean(relative) && relative.split("/")[0].toLowerCase() !== "sambatest";
    $("media-edit").hidden = !editable;
    $("media-confirm").hidden = true;
    $("media-rename").onclick = () => confirmMediaChange("rename", relative, dir.not_empty);
    $("media-remove").onclick = () => confirmMediaChange("remove", relative, dir.not_empty);
}
function mediaBrowser(choose) {
    return '<div class="notice"><strong id="media-location"></strong>' +
        '<div class="tool-group" id="media-entries"></div>' +
        (choose ? '<button class="button" id="choose-folder" type="button">Выбрать текущую папку</button>' :
            '<div id="media-edit" hidden><div class="tool-group">' +
            '<button class="button" id="media-rename" type="button">Переименовать текущую папку</button>' +
            '<button class="button" id="media-remove" type="button">Удалить текущую папку</button></div></div>' +
            '<div id="media-confirm" hidden><p id="media-instructions"></p>' +
            '<label id="media-input-label"><span id="media-field-label"></span><input id="media-input" autocomplete="off"></label>' +
            '<div class="tool-group"><button class="button" id="media-apply" type="button"></button>' +
            '<button class="button" id="media-cancel" type="button">Отмена</button></div></div>') +
        '<div class="tool-group"><input class="compact" id="create-folder-name" aria-label="Имя новой папки" placeholder="Новая папка">' +
        '<button class="button" id="create-folder" type="button">Создать</button></div></div>';
}
function wireMediaBrowser() {
    $("create-folder").onclick = async () => {
        try {
            await api("/api/media?path=" + encodeURIComponent(mediaRelative), {name:$("create-folder-name").value});
            $("create-folder-name").value = "";
            await browseMedia(mediaRelative);
        } catch (error) { setError(error); }
    };
    browseMedia("").catch(setError);
}
function confirmMediaChange(action, relative, nonempty) {
    const rename = action === "rename";
    const folder = relative.split("/").at(-1);
    const input = $("media-input");
    const apply = $("media-apply");
    $("admin-error").hidden = true;
    $("media-confirm").hidden = false;
    $("media-input-label").hidden = !rename && !nonempty;
    $("media-field-label").textContent = rename ? "Новое имя" : "Точное имя папки";
    $("media-instructions").textContent = rename ? "Пути связанных сетевых ресурсов обновятся." :
        nonempty ? "Папка и всё её содержимое будут удалены. Введите точное имя «" + folder + "»." :
        "Удалить пустую папку «" + folder + "»?";
    input.value = rename ? folder : "";
    apply.textContent = rename ? "Переименовать" : "Удалить";
    input.oninput = () => { apply.disabled = rename ? !input.value || input.value === folder : nonempty && input.value !== folder; };
    input.oninput();
    $("media-cancel").onclick = () => { $("media-confirm").hidden = true; };
    apply.onclick = async () => {
        apply.disabled = true;
        try {
            const result = await api("/api/media/folder", {action, path:relative,
                name:rename ? input.value : "", confirm:rename ? "" : input.value});
            $("admin-error").hidden = true;
            await browseMedia(result.path === "." ? "" : result.path);
        } catch (error) { setError(error); input.oninput(); }
    };
    if (rename || nonempty) input.focus();
}
function mediaFolders() {
    dialog("Каталоги тома", mediaBrowser(false), async () => {}, "Готово");
    wireMediaBrowser();
}
function mediaTrial() {
    dialog("Тестовая папка тома",
        '<p id="trial-state"></p><div class="tool-group" id="trial-actions"></div>', async () => {}, "Готово");
    const renderTrial = async () => {
        const test = await api("/api/media/test");
        const actions = $("trial-actions");
        $("trial-state").textContent = test.folder ? "Том:/" + test.folder : "Тестовая папка отсутствует.";
        actions.replaceChildren();
        const button = (label, run) => {
            const control = document.createElement("button");
            control.className = "button";
            control.type = "button";
            control.textContent = label;
            control.onclick = async () => {
                control.disabled = true;
                $("admin-error").hidden = true;
                try { await run(); await renderTrial(); }
                catch (error) { setError(error); control.disabled = false; }
            };
            actions.append(control);
            return control;
        };
        if (!test.folder) {
            button("Создать тестовую папку и публикацию", () => api("/api/media/test", {action:"start"}));
        } else if (test.published) {
            if (test.folder === "PanelMediaTest") {
                button("Переименовать в PanelMediaTestRenamed", () =>
                    api("/api/media/folder", {action:"rename", path:test.folder, name:"PanelMediaTestRenamed"}));
            }
            button("Снять тестовую публикацию", () => api("/api/media/test", {action:"unpublish"}));
        } else {
            const input = document.createElement("input");
            input.placeholder = test.folder;
            input.setAttribute("aria-label", "Точное имя папки для удаления");
            actions.append(input);
            const remove = button("Удалить тестовую папку", () =>
                api("/api/media/folder", {action:"remove", path:test.folder, confirm:input.value}));
            remove.disabled = true;
            input.oninput = () => { remove.disabled = input.value !== test.folder; };
        }
    };
    renderTrial().catch(setError);
}
function shareEditor(share) {
    const name = share?.name || "";
    dialog(name ? "Редактировать " + name : "Новая публикация",
        '<div class="fields">' + field("Название", "name", name) +
        '<label>Описание<input name="description" maxlength="160" value="' + safe(share?.description || "") + '"></label>' +
        '<input type="hidden" name="path" id="selected-path" value="' + safe(share?.path || "") + '">' +
        '<p id="chosen-folder" class="muted">' + (share ? "Текущий каталог выбран" : "Выберите папку") + '</p>' +
        (share ? "" : '<label>Первый пользователь с доступом<select name="reader">' + state.users.map(user =>
            '<option>' + safe(user) + '</option>').join("") + '</select></label>') + '</div>' + mediaBrowser(true),
        data => {
            if (!data.path) throw new Error("Выберите папку на томе данных.");
            return share ? api("/api/share/details", {name, newName:data.name, description:data.description, path:data.path}) :
                api("/api/share", {create:true, name:data.name, description:data.description, path:data.path, readers:[data.reader], writers:[]});
        });
    wireMediaBrowser();
}
function userEditor(kind, name) {
    const rename = kind === "rename-user";
    const create = kind === "new-user";
    const title = create ? "Добавить пользователя SMB" : rename ? "Переименовать " + name : "Новый пароль для " + name;
    dialog(title, '<div class="fields">' + (create || rename ? field("Имя", "name", name) : "") +
        (!rename ? field("Новый пароль", "password", "", "password") + field("Повтор пароля", "confirm", "", "password") : "") +
        (create ? '<p class="muted">Доступ к папкам назначается отдельно в разделе «Права доступа».</p>' : '') +
        '</div>', data => api("/api/account", {action:create ? "enroll" : rename ? "rename" : "password",
            user:create ? data.name : name, target:rename ? data.name : "", password:data.password || "", confirm:data.confirm || ""}));
}
async function saveRights() {
    const entries = [...$("view").querySelectorAll("[data-share][data-user]")];
    const changed = new Set(entries.filter(node => node.value !== node.dataset.initial).map(node => node.dataset.share));
    if (!changed.size) return;
    const shares = [...changed].map(name => {
        const cells = entries.filter(node => node.dataset.share === name);
        return {name, readers:cells.filter(node => node.value !== "none").map(node => node.dataset.user),
            writers:cells.filter(node => node.value === "write").map(node => node.dataset.user)};
    });
    await api("/api/rights", {shares});
}

function chartScale22(kind,span,history=chartHistory(span)) {
    if (!["io","read","write"].includes(kind)) return {limit:100,divisor:1,unit:"%"};
    const peak=state.status.periods?.[span]?.[kind]?.peak || 0;
    const max=history.reduce((n,point)=>Math.max(n,...chartFields[kind].map(field=>point[field]||0)),peak);
    const {divisor,unit}=byteScale(max);
    const value=max/divisor;
    const limit=Math.max(3,value<=10 ? Math.ceil(value*10)/10 : Math.ceil(value));
    return {limit,divisor,unit:unit+"/с"};
}
function draw(canvas) {
    const width = canvas.clientWidth, height = canvas.clientHeight;
    if (!width || !height) return;
    const kind = canvas.dataset.chart;
    const ratio = Math.min(3,window.devicePixelRatio || 1);
    canvas.width = width * ratio;
    canvas.height = height * ratio;
    const ctx = canvas.getContext("2d");
    ctx.scale(ratio, ratio);
    const css = getComputedStyle(document.documentElement);
    const colors = [css.getPropertyValue("--blue").trim(), css.getPropertyValue("--green").trim()];
    const left = 39, right = width - 8, top = 9, bottom = height - 23;
    const end = historyEnd();
    const span = Number(canvas.dataset.period);
    const start = end - span;
    const history = chartHistory(span,end);
    const fields = chartFields[kind];
    const {divisor,limit}=chartScale22(kind,span,history);
    ctx.font = "11px system-ui";
    ctx.fillStyle = css.getPropertyValue("--muted").trim();
    ctx.strokeStyle = css.getPropertyValue("--line").trim();
    for (let i = 0; i <= 3; i++) {
        const y = top + (bottom - top) * i / 3;
        ctx.beginPath(); ctx.moveTo(left, y); ctx.lineTo(right, y); ctx.stroke();
        ctx.textAlign = "right";
        ctx.fillText(units.format(limit * (3 - i) / 3), left - 5, y + 3);
    }
    const timeLabel = {format:v=>deviceDate(v,{hour:"2-digit",minute:"2-digit"})};
    [0, 1, 2, 3].forEach(i => {
        const x = left + (right-left)*i/3;
        ctx.textAlign = i === 0 ? "left" : i === 3 ? "right" : "center";
        ctx.fillText(timeLabel.format(start + span*i/3), x, height - 4);
    });
    fields.forEach((field, index) => {
        let last = null;
        ctx.strokeStyle = colors[kind === "ram" || kind === "write" ? 1 : index];
        ctx.fillStyle = ctx.strokeStyle;
        ctx.lineWidth = 2;
        ctx.beginPath();
        for (const point of history) {
            if (!Number.isFinite(point[field])) { last = null; continue; }
            const x = left + (right-left)*(point.at-start)/span;
            const y = bottom - (bottom-top)*(point[field]/divisor)/limit;
            if (last !== null && point.at-last <= 65000) ctx.lineTo(x,y);
            else {
                ctx.moveTo(x,y);
                ctx.lineTo(x+0.01,y);
            }
            last = point.at;
        }
        ctx.lineCap = "round";
        ctx.stroke();
    });
}

const observer = new ResizeObserver(entries => entries.forEach(({target}) => draw(target)));
function annotate() {
    document.querySelectorAll("[data-icon]").forEach(node => { node.innerHTML = icon(node.dataset.icon); });
}
function showMenu(open) {
    $("sidebar").classList.toggle("open", open);
    $("menu").setAttribute("aria-expanded", String(open));
}
function setTheme() {
    document.documentElement.dataset.theme = theme;
    $("theme").dataset.icon = theme === "dark" ? "sun" : "moon";
    $("theme").setAttribute("aria-label", theme === "dark" ? "Светлая тема" : "Тёмная тема");
    annotate();
    document.querySelectorAll("[data-chart]").forEach(draw);
    try { localStorage.setItem("homeserver-preview-theme", theme); } catch {}
}
function render() {
    if($("hardware-model")) $("hardware-model").textContent=state?.status?.DeviceModel||"";
    if($("server-ip")) $("server-ip").textContent=state?.status?.ServerIP||"";
    const owner=document.querySelector(".sidebar-foot strong");if(owner)owner.textContent=state?.status?.DeviceName||"HomeServer";
    $("page-title").textContent = routes[route][0];
    $("page-summary").textContent = routes[route][1];
    $("navigation").querySelectorAll("a").forEach(a => {
        if (a.hash === "#" + route) a.setAttribute("aria-current", "page");
        else a.removeAttribute("aria-current");
    });
    if (!state) return;
    $("environment").hidden = !state.preview;
    $("sign-in").hidden = !state.admin_login;
    $("legacy-link").hidden = Boolean(state.admin_login || state.http_viewer);
    $("sign-in").textContent = state.administrator ? "Выйти" : "Войти";
    $("mode").innerHTML = icon(admin() ? "shield" : "eye") + (admin() ? "Администратор" : "Просмотр");
    observer.disconnect();
    rememberPaneScroll();
    $("view").innerHTML = views[route]();
    enhanceWorkspace22();
    $("view").querySelectorAll("[data-width]").forEach(node => { node.style.width = node.dataset.width + "%"; });
    $("view").querySelectorAll("[data-used]").forEach(node => { node.style.setProperty("--used", node.dataset.used + "%"); });
    $("view").querySelectorAll("canvas").forEach(chart => observer.observe(chart));
}
function renderStatisticsCharts() {
    const charts = $("statistics-charts");
    if (statsPage !== "system" && statsPage !== "storage") { render(); return; }
    if (!charts) {
        render();
        return;
    }
    observer.disconnect();
    const opened=charts.querySelector(".meter-help[open]");
    const focused=charts.contains(document.activeElement) && document.activeElement.matches(".meter-help summary,.smb-jump") ? document.activeElement.className : null;
    charts.innerHTML = statsContent22();
    if (opened && charts.querySelector(".meter-help")) charts.querySelector(".meter-help").open=true;
    if (focused!==null) charts.querySelector(focused?".smb-jump":".meter-help summary")?.focus({preventScroll:true});
    sizeBars22(charts);
    charts.querySelectorAll("canvas").forEach(chart => observer.observe(chart));
}
function navigate() {
    const id = workspaceRoute(location.hash.slice(1));
    route = Object.hasOwn(routes, id) ? id : "overview";
    showMenu(false);
    render();
    if (route === "journal") openJournal();
    if (route === "shares") startExplorer22();
    if (liveRoutes.has(route)) refreshLive(statsPage === "connections");
    window.scrollTo(0, 0);
}
async function refresh(force = false) {
    if (pending || (!force && ($("admin-dialog").open ||
        [...$("view").querySelectorAll("[data-initial]")].some(node => node.value !== node.dataset.initial)))) return;
    pending = true;
    const indicator = $("load-status");
    try {
        state = await api("/api/dashboard");
        if(admin()){if(!updateView230||route==="settings")void productStatus230().catch(()=>{});}else{updateView230=null;eventView230={items:[]};$("release-alert")?.remove()}
        state.shares ??= [];
        state.users ??= [];
        knownAccounts = admin() ? await api("/api/lab/users") : [];
        if (!admin()) { dragged22=null; transferOverride = null; fileClipboard = undefined; clearFilePanes(); journal = undefined; backupHash = ""; }
        indicator.hidden = true;
        render();
        if (route === "journal" && !document.querySelector('.journal231 :focus,#rows230 details[open]')) openJournal();
        if (route === "shares") startExplorer22();
    } catch (error) {
        indicator.textContent = error.message || "Не удалось обновить данные.";
        indicator.hidden = false;
    } finally {
        pending = false;
    }
}

async function refreshLive(force = false) {
    if (!state || (!autoRefresh && !force) || pending || livePending || document.hidden || !liveRoutes.has(route) || $("login-dialog").open || $("admin-dialog").open) return;
    livePending = true;
    try {
        const previous = state.status.sample.at || 0;
        const update = await api("/api/dashboard/live?since=" + previous);
        if (!state || (state.status.sample.at || 0) > previous || (update.status.sample.at || 0) < previous) return;
        const cutoff = (update.status.sample.at || Date.now()) - 86400000;
        state.status = update.status;
        state.presence = update.presence;
        state.history = [...(state.history || []), ...(update.history || []).filter(point => point.at > previous)].filter(point => point.at >= cutoff);
        $("load-status").hidden = true;
        if (liveRoutes.has(route) && !$("admin-dialog").open && !$("login-dialog").open) {
            if (route === "stats") renderStatisticsCharts();
            else render();
        }
    } catch (error) {
        if (liveRoutes.has(route)) {
            $("load-status").textContent = error.message || "Обновление данных временно недоступно.";
            $("load-status").hidden = false;
        }
    } finally { livePending = false; }
}

async function heartbeat() {
    if (!state || document.hidden || pending || (autoRefresh && liveRoutes.has(route))) return;
    try { await api("/api/presence"); } catch { /* The full refresh handles connection errors. */ }
}

initializeWorkspace22();
$("navigation").innerHTML = Object.entries(routes).map(([key, [title, , symbol]]) => '<a href="#' + key + '">' + icon(symbol) + title + '</a>').join("");
try { theme = localStorage.getItem("homeserver-preview-theme") === "light" ? "light" : "dark"; } catch {}
try { autoRefresh = localStorage.getItem("homeserver-auto-refresh") !== "off"; } catch {}
setTheme();
navigate();
refresh();
setInterval(() => refreshLive(), 5000);
setInterval(heartbeat, 15000);
document.addEventListener("visibilitychange", () => { refreshLive(); heartbeat(); });
window.addEventListener("hashchange", navigate);
$("menu").addEventListener("click", () => showMenu(!$("sidebar").classList.contains("open")));
document.addEventListener("keydown", event => { if (event.key === "Escape") showMenu(false); });
document.addEventListener("click", event => {
    if (!$("sidebar").contains(event.target) && !$("menu").contains(event.target)) showMenu(false);
    if (event.target.closest("#theme, [data-theme-button]")) {
        theme = theme === "dark" ? "light" : "dark";
        setTheme();
        if(route==="settings") render();
    }
});
$("view").addEventListener("change", event => {
    if (explorerSelection(event)) return;
    if (event.target.id === "auto-refresh") {
        autoRefresh = event.target.checked;
        try { localStorage.setItem("homeserver-auto-refresh", autoRefresh ? "on" : "off"); } catch {}
        return;
    }
    if (event.target.matches("[data-initial]")) {
        event.target.className = "compact access-" + event.target.value;
        return;
    }
    if (event.target.id === "history-period") {
        statisticsPeriod = Number(event.target.value);
        renderStatisticsCharts();
    }
});
$("sign-in").addEventListener("click", async () => {
    if (state?.administrator) {
        try { await api("/api/logout", {}); await refresh(true); }
        catch (error) { $("load-status").textContent = error.message; $("load-status").hidden = false; }
        return;
    }
    showLogin22();
});
$("admin-close").addEventListener("click", () => { if (!submitBusy) $("admin-dialog").close(); });
$("admin-dialog").addEventListener("cancel", event => { if (submitBusy) event.preventDefault(); });
$("admin-form").addEventListener("submit", async event => {
    event.preventDefault();
    if (submitBusy || !sessionAction) return;
    submitBusy = true;
    $("admin-submit").disabled = true;
    $("admin-error").hidden = true;
    try {
        await sessionAction(Object.fromEntries(new FormData(event.currentTarget)));
        $("admin-dialog").close();
        await refresh(true);
    } catch (error) {
        setError(error);
    } finally {
        submitBusy = false;
        $("admin-submit").disabled = false;
    }
});
$("admin-dialog").addEventListener("close", () => {
    if ($("admin-dialog").open) return;
    $("admin-body").replaceChildren();
    sessionAction = undefined;
});
$("view").addEventListener("click", async event => {
    const control = event.target.closest("[data-action]");
    const context = event.target.closest(".explorer-context");
    const block = event.target.closest("[data-file-pane]");
    if (context && !control) {
        context.remove();
        return;
    }
    if (!control || control.dataset.action !== "file-menu") document.querySelector(".explorer-context")?.remove();
    if (control && handleWorkspace22(control,event)) return;
    if (control?.dataset.action === "refresh-connections") { refreshLive(true); return; }
    if (!control || !admin()) return;
    const {action: kind, name} = control.dataset;
    if (block) chooseFilePane(Number(block.dataset.filePane));
    switch(kind){
    case "release-check": await versionCommand230(false);break;
    case "release-apply": await versionCommand230(true);break;
    case "events-save": case "events-copy":await exportEvents230(kind==="events-save");break;
    case "open-share": sharePage = "files"; openExplorer(name); break;
    case "file-close": sharePage="resources"; clearFilePanes(); render(); break;
    case "file-layout": explorerLayout(name); break;
    case "file-focus": render(); break;
    case "file-resource": openFiles(name); break;
    case "file-crumb": openFiles(fileBrowser.share, name); break;
    case "folder-size": void measureFolder223(filePanes[activeFilePane],name); break;
    case "file-menu": explorerMenu(event, activeFilePane, name); break;
    case "file-destination": explorerPicker(fileBrowser, [], ""); break;
    case "file-context-copy": case "file-context-move": case "file-batch":
        try { explorerBatch(kind === "file-batch" ? name : kind === "file-context-copy" ? "copy" : "move", kind === "file-batch" ? undefined : name); }
        catch (error) { $("load-status").textContent = error.message; $("load-status").hidden = false; }
        break;
    case "file-enter": openFiles(fileBrowser.share, childPath(fileBrowser.path, name)); break;
    case "file-up": openFiles(fileBrowser.share, parentPath(fileBrowser.path)); break;
    case "file-refresh": case "file-prev": case "file-next": {
        const {share, path, offset} = fileBrowser;
        openFiles(share, path, offset + (kind === "file-prev" ? -200 : kind === "file-next" ? 200 : 0));
        break;
    }
    case "file-upload": case "file-replace": case "file-delete": case "file-mkdir": case "file-rename": case "file-copy": case "file-move":
        fileDialog(kind, name); break;
    case "file-edit-text": editTextFile(name); break;
    case "refresh-journal": openJournal(); break;
    case "config-backup": case "full-backup": export230(kind==="full-backup"); break;
    case "restore-archive": restore230();break;
    case "new-share": shareEditor(); break;
    case "media-folders": mediaFolders(); break;
    case "media-trial": mediaTrial(); break;
    case "edit-share": shareEditor(state.shares.find(share => share.name === name)); break;
    case "new-user": case "rename-user": case "password-user": userEditor(kind, name); break;
    case "toggle-share": {
        const verb = state.shares.find(share => share.name === name)?.disabled ? "enable" : "disable";
        dialog(verb === "enable" ? "Включить ресурс?" : "Отключить ресурс?", '<p>' + safe(name) + '</p>',
            () => api("/api/share/publication", {name, action:verb}), "Подтвердить");
        break;
    }
    case "unpublish":
        dialog("Снять публикацию?", '<p>Файлы в папке ' + safe(name) + ' сохранятся.</p>',
            () => api("/api/share/unpublish", {name}), "Снять публикацию");
        break;
    case "toggle-user": case "delete-user": {
        const account = knownAccounts.find(user => user.name === name);
        const verb = kind === "delete-user" ? "delete" : account?.disabled ? "enable" : "disable";
        const title = {delete:"Удалить пользователя?", enable:"Включить пользователя?", disable:"Отключить пользователя?"}[verb];
        const confirm = verb === "delete" ? field("Введите точное имя пользователя", "confirm") : "";
        dialog(title, '<p>' + safe(name) + '. Файлы пользователя сохранятся.</p>' + confirm,
            data => api("/api/account", {user:name, action:verb, confirm:data.confirm || ""}), "Подтвердить");
        break;
    }
    case "check-read": {
        const [share, user] = JSON.parse(name);
        const query = new URLSearchParams({share, user});
        let body;
        try {
            const result = await api("/api/rights/check?" + query);
            body = '<p>Настройка SMB · ' + safe(result.configured) + '</p><p>' + safe(result.filesystem) +
                '</p><p>Проверено объектов · ' + safe(result.checked) + '</p>';
        } catch (error) {
            body = '<p>' + safe(error.message) + '</p>';
        }
        if (route === "access" && admin() && !$("admin-dialog").open) {
            dialog("Чтение · " + share + " · " + user, body, () => {}, "Закрыть");
        }
        break;
    }
    case "save-rights":
        dialog("Сохранить права?", '<p>Изменения применятся к выбранным сетевым папкам.</p>', saveRights);
        break;
    case "admin-settings":
        dialog("Администратор панели", '<div class="fields">' + field("Логин", "user", state.administrator) +
            field("Текущий пароль", "current", "", "password") + field("Новый пароль", "password", "", "password") +
            field("Повтор нового пароля", "confirm", "", "password") + '</div>',
            data => api("/api/password", data));
    }
});

// SPDX-License-Identifier: AGPL-3.0-or-later
function backupControls230(){
    return '<div class="setting"><strong>Восстановить из архива</strong>'+action("Выбрать архив","restore-archive")+'</div>'+
     '<small class="muted">Два режима для того же набора папок. Полная копия включает базу Samba4 и права корневых каталогов. Файлы, системные учётные записи, доступ администратора, SSH и сертификаты сохраняются.</small>';
}
function export230(full){
    dialog("Резервная копия",'<div class="fields"><label class="protect231"><input id="protect230" type="checkbox" checked> Защитить паролем</label>'+
        '<div id="secret230">'+field("Пароль архива","password","","password")+field("Повтор пароля","confirm","","password")+
        '<small class="muted">От 14 до 256 байт. Для открытия нужен этот же пароль.</small></div>'+
        '<p class="notice" hidden id="risk230">Любой, у кого есть файл, сможет прочитать конфигурацию'+(full?' и базу учётных записей':'')+'. Храните архив в защищённом месте.</p></div>',
        data=>downloadBackup(full,{...data,plain:!$("protect230").checked}),"Скачать");
    $("protect230").onchange=event=>{
        const lock=event.target.checked;
        $("risk230").hidden=lock;$("secret230").hidden=!lock;
        $("secret230").querySelectorAll('input').forEach(el=>{el.disabled=!lock;el.value=""});
    };
}
function restore230(){
    dialog("Проверить копию",'<div class="fields"><label>Режим восстановления<select name="mode" id="mode231"><option value="access">Восстановление прав доступа</option><option value="full">Полное восстановление конфигурации Samba4</option></select></label><small id="scope231">Правила чтения и записи на тех же путях. Данные и учётные записи сохраняются.</small><label>Архив SaMBa UI<input required type="file" id="archive230" accept=".hsbackup,.tar.gz,.gz"></label>'+
        '<div hidden id="unlock230">'+field("Пароль зашифрованного архива","password","","password")+'</div></div>',async data=>{
        const file=$("archive230").files[0];
        if(!file || file.size>16*1024*1024)throw Error("Нужен архив до 16 МБ");
        const raw=new Uint8Array(await file.arrayBuffer());let binary="";
        for(let i=0;i<raw.length;i+=16384)binary+=String.fromCharCode(...raw.subarray(i,i+16384));
        const body={blob:btoa(binary),password:data.password||"",mode:$("mode231").value};
        const plan=await api("/api/backup/restore",body);
        if(plan.encrypted){$("unlock230").hidden=false;throw Error("Введите пароль архива")}
        const names=(label,list)=>list?.length?'<p><b>'+label+'</b><br>'+list.map(safe).join("<br>")+'</p>':"";
        const full=body.mode==="full";
        const preview='<div class="fields plan231"><p>'+safe(plan.Version)+' · '+safe(plan.Created)+'</p>'+
          names("Проверено в архиве",plan.Entries)+names("Публикации",plan.Resources)+names("Действия",plan.Changes)+names("Останутся за пределами восстановления",plan.Excluded)+names("Конфликты",plan.Conflicts);
        if(!plan.ID||plan.Conflicts?.length){
          body.password=body.blob="";
          setTimeout(()=>dialog("Восстановление заблокировано",preview+'</div>',()=>{},"Закрыть"),0);return;
        }
        setTimeout(()=>dialog("Подтверждение восстановления",preview+'<p>Панель создаст и проверит зашифрованную страховочную копию. При ошибке изменения будут отменены.</p><label class="confirm231"><input type="checkbox" required> '+(full?"Подтверждаю замену базы SMB и краткую остановку только Samba4. Клиенты должны отключиться.":"Подтверждаю замену правил доступа")+'</label></div>',
          async()=>{try{await api("/api/backup/restore",{...body,confirm:plan.ID}); alert(full?"Конфигурация Samba4 восстановлена и проверена.":"Права SMB восстановлены и проверены.")}finally{body.password="";body.blob=""}},"Восстановить"),0)
    },"Проверить");
    $("mode231").onchange=()=>$("scope231").textContent=$("mode231").value==="full"?"Нужна полная копия с теми же путями, SID и локальными UID/GID. Режим включает восстановление базы Samba4 и прав корневых папок. Сначала отключите SMB-клиентов.":"Правила чтения и записи на прежних путях.";
    $("archive230").onchange=async e=>{
        const file=e.target.files[0];$("unlock230").querySelector("input").value="";
        if(file)$("unlock230").hidden=!(await file.slice(0,40).text()).startsWith("HomeServer-Samba4");
    }
}
