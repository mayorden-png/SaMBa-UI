"use strict";

const filePanes = [null, null];
let activeFilePane = 0;
let destinationFilePane;
let fileLayout = "classic";
try { fileLayout = localStorage.getItem("homeserver-file-layout") === "dual" ? "dual" : "classic"; } catch {}
const narrowFiles = matchMedia("(max-width: 760px)");
const dualFiles = () => fileLayout === "dual" && !narrowFiles.matches;
const availableShares = () => state.shares.filter(share => !share.disabled && !share.hidden && share.name !== "SambaTest");
const explorerButton = (text, kind, name = "", disabled = false) => '<button class="button" type="button" data-action="' +
    kind + '" data-name="' + safe(name) + '"' + (disabled ? " disabled" : "") + ">" + safe(text) + "</button>";

function chooseFilePane(index) {
    activeFilePane = index;
    fileBrowser = filePanes[index];
}
function clearFilePanes() {
    filePanes.fill(null);
    activeFilePane = 0;
    fileBrowser = undefined;
    destinationFilePane = undefined;
}
function filePathLabel(pane) {
    return pane ? pane.share + ":/" + pane.path : "Выберите папку";
}
async function openFiles(share, path = "", offset = 0, index = activeFilePane, focus = true) {
    const previous = filePanes[index];
    const same = previous?.share === share && previous.path === path && previous.offset === offset;
    const current = {share, path, offset, sort:previous?.sort || "name", reverse:previous?.reverse || false, filter:previous?.share===share && previous.path===path ? previous.filter : "", selecting:same && previous.selecting, selected: same ? new Set(previous.selected) : new Set()};
    filePanes[index] = current;
    if (focus || index === activeFilePane) chooseFilePane(index);
    if (route === "shares") render();
    try {
        const result = await api(fileURL("/api/files", {share,path,offset,filter:current.filter,sort:current.sort,reverse:current.reverse?"1":"0"}));
        if (filePanes[index]!==current) return;
        if(result.total && result.offset>=result.total) return openFiles(share,path,Math.floor((result.total-1)/200)*200,index,false);
        current.files = result.files || [];
        current.total = result.total;
        current.offset = result.offset;
        rememberFolder22(index,current);
        const names = new Set(current.files.map(file => file.name));
        current.selected = new Set([...current.selected].filter(name => names.has(name)));
    } catch (error) {
        current.error = error.message;
    }
    if (route === "shares" && filePanes[index] === current) render();
}
async function openExplorer(share) {
    openFiles(share);
    ensureSecondPane();
}
function ensureSecondPane() {
    if (!dualFiles() || filePanes[1] || !filePanes[0]) return;
    const current = filePanes[0];
    const target = destinationFilePane || {share: availableShares().find(share => share.name !== current.share)?.name || current.share, path:""};
    void openFiles(target.share, target.path, 0, 1, false);
}
function explorerLayout(mode) {
    if(!["classic","dual"].includes(mode))return;
    fileLayout = mode;
    if (!dualFiles()) chooseFilePane(0);
    try { localStorage.setItem("homeserver-file-layout",mode); } catch {}
    ensureSecondPane();
    render();
    $("view").querySelector('[data-action="file-layout"][data-name="' + mode + '"]')?.focus({preventScroll:true});
}
function explorerCrumbs(pane) {
    const parts = pane.path.split("/").filter(Boolean);
    return '<div class="explorer-path">' + action(pane.share, "file-crumb") +
        parts.map((part,index) => ' / ' + (index === parts.length - 1 ? '<b>' + safe(part) + '</b>' :
            action(part, "file-crumb", parts.slice(0,index+1).join("/")))).join("") + '</div>';
}
function explorerTree(pane) {
    const branches = availableShares().map(share => {
        const active = share.name === pane.share;
        return '<button class="explorer-branch" data-action="file-resource" data-name="' + safe(share.name) +
            '" aria-current="' + active + '">' + folderName(share.name) + '</button>' +
            (active ? (pane.files || []).filter(file => file.dir).map(file =>
                '<button class="explorer-branch child" data-action="file-enter" data-name="' + safe(file.name) + '">' + folderName(file.name) + '</button>').join("") : "");
    }).join("");
    return '<section class="card explorer-tree"><div class="card-header tight"><h2>Дерево папок</h2></div><div class="explorer-branches">' + branches + '</div></section>';
}
function explorerSelection(event) {
    const match = event.target.closest("[data-file-select],[data-file-all],[data-file-resource]");
    if (!match) return false;
    const index = Number(match.closest("[data-file-pane]").dataset.filePane);
    chooseFilePane(index);
    const pane = fileBrowser;
    if (match.matches("[data-file-resource]")) {
        void openFiles(match.value, "", 0, index);
        return true;
    }
    if (match.matches("[data-file-all]")) pane.selected = new Set(match.checked ? listedFiles(pane).map(file => file.name) : []);
    else if (match.checked) pane.selected.add(match.dataset.fileSelect);
    else pane.selected.delete(match.dataset.fileSelect);
    render();
    return true;
}
// Ask for the size only on explicit request. Directory stat.size is the
// directory entry size, not the sum of SMB-visible files below it.
async function measureFolder223(pane,name) {
    const share=pane.share, queue=[childPath(pane.path,name)];
    const popup=document.createElement("dialog");
    popup.className="measure223";
    const title=document.createElement("h2"), progress=document.createElement("p"), close=document.createElement("button");
    title.textContent=name;
    progress.setAttribute("role","status");
    progress.textContent="Подсчёт размера…";
    close.className="button";
    close.textContent="Отменить";
    close.type="button";
    close.onclick=()=>popup.close();
    popup.addEventListener("close",()=>popup.remove(),{once:true});
    popup.append(title,progress,close);
    document.body.append(popup);
    popup.showModal();
    let files=0, bytes=0;
    try {
        while(queue.length && popup.open) {
            const path=queue.pop();
            let offset=0, total;
            do {
                const page=await api(fileURL("/api/files",{share,path,offset,sort:"name"}));
                if (!popup.open) return;
                if (page.offset!==offset || !Number.isSafeInteger(page.total) ||
                    total!==undefined && page.total!==total || !page.files?.length && offset<page.total)
                    throw Error("Содержимое папки изменилось. Повторите подсчёт.");
                total=page.total;
                for (const entry of page.files||[]) {
                    if (entry.dir) queue.push(childPath(path,entry.name));
                    else {
                        if (!Number.isSafeInteger(entry.size) || entry.size<0 || !Number.isSafeInteger(bytes+entry.size))
                            throw Error("Не удалось определить точный размер.");
                        files++;
                        bytes+=entry.size;
                    }
                    offset++;
                }
                progress.textContent="Подсчёт… "+volume(bytes)+" · файлов: "+files;
                if (queue.length || offset<total) await new Promise(resolve=>setTimeout(resolve,100));
            } while(popup.open && offset<total);
        }
        progress.textContent="Размер содержимого: "+volume(bytes)+" · файлов: "+files;
    } catch (error) {
        progress.textContent="Подсчёт прерван. "+error.message;
    } finally { close.textContent="Закрыть"; }
}

function explorerMenu(event,index,name) {
    document.querySelector(".explorer-context")?.remove();
    const file = filePanes[index]?.files?.find(entry => entry.name === name);
    if (!file) return;
    const menu = document.createElement("div");
    menu.className = "explorer-context";
    menu.dataset.filePane = index;
    const location = {share:filePanes[index].share, path:childPath(filePanes[index].path,name)};
    menu.innerHTML = (!file.dir ? '<a class="button" href="' + safe(fileURL("/api/files/download",location)) + '">Скачать</a>' +
        (!file.dir && file.size <= 262144 && /\.(txt|md|csv|json|ya?ml|ini|log|xml)$/i.test(file.name) ? action("Изменить текст","file-edit-text",name) : "") +
        action("Заменить файл","file-replace",name) : action("Размер папки","folder-size",name)) + action("Переименовать","file-rename",name) +
        action("Копировать","file-context-copy",name) + action("Переместить","file-context-move",name) + action("Удалить","file-delete",name);
    $("view").append(menu);
    const rect = event.target.getBoundingClientRect();
    menu.style.left = Math.max(0, Math.min(event.clientX || rect.left, innerWidth-menu.offsetWidth-8)) + "px";
    menu.style.top = Math.max(0, Math.min(event.clientY || rect.bottom, innerHeight-menu.offsetHeight-8)) + "px";
    menu.querySelector("button,a")?.focus({preventScroll:true});
}
function explorerDownload(pane,names) {
    const location = new URLSearchParams({share:pane.share, path:pane.path});
    names.forEach(name => location.append("name",name));
    const link = document.createElement("a");
    link.href = "/api/files/archive?" + location;
    if (link.href.length > 7700) throw new Error("Слишком длинный список для архива. Разделите выделение.");
    link.download = "samba-files.zip";
    document.body.append(link);
    link.click();
    link.remove();
}
async function runFileBatch(operation, pane, names, target, confirm = "", deferRefresh = false) {
    const result = await api("/api/files/batch", {action:operation, share:pane.share, path:pane.path, names,
        targetShare:target?.share, targetPath:target?.path, confirm});
    const failures = result.results.filter(item => item.error);
    const remaining = new Set(failures.map(item => item.name));
    pane.selected = remaining;
    if (!deferRefresh) await refreshFileBatch(pane,target,remaining);
    return failures;
}
async function refreshFileBatch(pane,target,remaining) {
    const refresh = filePanes.map((item,index) => ({item,index})).filter(({item}) => item &&
        (item.share === pane.share && item.path === pane.path || target && item.share === target.share && item.path === target.path));
    for (const {item} of refresh) {
        if (item.share === pane.share && item.path === pane.path) item.selected = new Set(remaining);
    }
    await Promise.all(refresh.map(({item,index}) => openFiles(item.share,item.path,item.offset,index,false)));
}
function explorerPicker(pane,names,operation) {
    const other = dualFiles() ? filePanes[1-activeFilePane] : destinationFilePane;
    const targetPane = transferOverride || (other?.error ? null : other);
    transferOverride = null;
    let target = {share:targetPane?.share || pane.share, path:targetPane?.path || ""};
    let pendingNames = [...names];
    let request = 0;
    let page = 0;
    const title = operation === "copy" ? "Копировать выбранное" : operation === "move" ? "Переместить выбранное" : "Папка назначения";
    const selection = '<p>Выбрано: '+ names.length + ' · Из: '+safe(filePathLabel(pane))+'</p><label>Сетевой ресурс<select id="explorer-target-share">' + availableShares().map(share =>
        '<option value="' + safe(share.name) + '"' + (share.name === target.share ? " selected" : "") + '>' + safe(share.name) + '</option>').join("") +
        '</select></label><div id="explorer-target-folders"></div>';
    dialog(title, '<div class="fields">' + selection + '<p class="muted">Существующие файлы сохраняются при совпадении имён.</p></div>', async () => {
        if (!operation) {
            destinationFilePane = {...target};
            render();
            return;
        }
        destinationFilePane = {...target};
        const failures = await progressBatch22(operation,pane,pendingNames,{...target});
        pendingNames = failures.map(item => item.name);
        if (failures.length) throw new Error(failures.map(item => item.name + " — " + item.error).join("\n"));
    }, operation ? title : "Выбрать папку");
    const mount = $("explorer-target-folders");
    const confirmButton=$("admin-submit");
    if (operation) $("admin-submit").textContent = operation === "copy" ? "Копировать" : "Переместить";
    async function list(offset = 0) {
        page = offset;
        const stamp = ++request;
        confirmButton.disabled=true;
        mount.textContent = filePathLabel(target) + " · загрузка…";
        try {
            const result = await api(fileURL("/api/files",{share:target.share,path:target.path,offset}));
            if (stamp !== request || !mount.isConnected) return;
            confirmButton.disabled=false;
            mount.innerHTML = '<div class="explorer-tools"><b>' + safe(filePathLabel(target)) + '</b>' +
                explorerButton("Выше","target-up","",!target.path) + '</div><div class="explorer-target-list">' +
                (result.files || []).filter(file => file.dir).map(file => explorerButton(file.name,"target-enter",file.name)).join("") +
                '</div>' + (result.total > 200 ? '<div class="explorer-tools">' + explorerButton("Назад","target-prev","",offset === 0) +
                explorerButton("Далее","target-next","",offset + 200 >= result.total) + '</div>' : "");
        } catch (error) {
            if (stamp === request) mount.textContent = error.message;
        }
    }
    $("explorer-target-share").onchange = event => {
        target = {share:event.target.value,path:""};
        void list();
    };
    mount.onclick = event => {
        const control = event.target.closest("[data-action]");
        if (!control || submitBusy) return;
        if (control.dataset.action === "target-next") { void list(page+200); return; }
        if (control.dataset.action === "target-prev") { void list(page-200); return; }
        target.path = control.dataset.action === "target-up" ? parentPath(target.path) : childPath(target.path,control.dataset.name);
        void list();
    };
    void list();
}
function explorerBatch(operation, name) {
    const pane = fileBrowser;
    let names = name ? [name] : [...pane.selected];
    if (!names.length) return;
    if (names.length > 40) throw new Error("Выберите до 40 объектов за одну операцию.");
    if (operation === "archive") { explorerDownload(pane,names); return; }
    if (operation !== "delete") { explorerPicker(pane,names,operation); return; }
    dialog("Удалить выбранное?", '<div class="fields"><p>Будет удалено объектов: ' + names.length +
        '. Папки удаляются вместе с содержимым.</p>' + field("Введите УДАЛИТЬ","confirm") + '</div>',async data => {
        const failures = await progressBatch22("delete",pane,names,null,data.confirm);
        names = failures.map(item => item.name);
        if (failures.length) throw new Error(failures.map(item => item.name + " — " + item.error).join("\n"));
    },"Удалить");
}
narrowFiles.addEventListener("change", () => {
    if (route === "shares" && admin() && fileBrowser) {
        if (!dualFiles()) chooseFilePane(0);
        ensureSecondPane();
        render();
    }
});
document.getElementById("view").addEventListener("contextmenu", event => {
    const row = event.target.closest("[data-file-row]");
    if (!row || !admin()) return;
    event.preventDefault();
    explorerMenu(event, Number(row.closest("[data-file-pane]").dataset.filePane), row.dataset.fileRow);
});
document.addEventListener("keydown", event => {
    if (event.key === "Escape") document.querySelector(".explorer-context")?.remove();
});
