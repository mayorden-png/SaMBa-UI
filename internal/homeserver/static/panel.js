"use strict";
const byId = id => document.getElementById(id);
let state;
let editing;
let mediaPath = ".";
let mediaAbsolute;
const message = text => {
    byId("message").textContent = text;
    byId("message").hidden = false;
};
async function request(path, data) {
    const options = data === undefined ? {} : {
        method: "POST",
        headers: {"Content-Type": "application/json", "X-HomeServer-Action": "1"},
        body: JSON.stringify(data)
    };
    const response = await fetch(path, options);
    if (!response.ok) {
        const type = response.headers.get("Content-Type") || "";
        const error = new Error(type.includes("json") ? (await response.json()).error : await response.text());
        error.status = response.status;
        throw error;
    }
    return response.json();
}
function configureForm(share) {
    editing = share;
    const form = byId("share");
    form.elements.name.value = share?.name || "";
    form.elements.name.readOnly = Boolean(share);
    form.elements.path.required = !share;
    form.elements.path.value = share ? "" : state.media + "/";
    byId("path-field").hidden = Boolean(share);
    byId("share-title").textContent = share ? "Права · " + share.name : "Новый ресурс";
    const fields = byId("permissions");
    fields.replaceChildren();
    for (const user of state.users) {
        const label = document.createElement("label");
        label.textContent = user;
        const select = document.createElement("select");
        select.dataset.user = user;
        for (const [value, text] of [["none","Нет доступа"],["read","Чтение"],["write","Чтение и запись"]]) {
            const option = document.createElement("option");
            option.value = value;
            option.textContent = text;
            select.append(option);
        }
        select.value = share?.writers?.includes(user) ? "write" : share?.readers?.includes(user) ? "read" : "none";
        label.append(select);
        fields.append(label);
    }
}
function render() {
    const rows = byId("shares");
    rows.replaceChildren();
    for (const share of state.shares || []) {
        const tr = document.createElement("tr");
        const path = share.path.startsWith(state.media + "/") ? "Том:" + share.path.slice(state.media.length) : share.path;
        for (const text of [share.name, path, share.disabled ? "Отключён" : (share.readers || []).join(", ") || "—"]) {
            const td = document.createElement("td");
            td.textContent = text;
            tr.append(td);
        }
        const td = document.createElement("td");
        if (share.name !== "SambaTest") {
            const button = document.createElement("button");
            button.type = "button";
            button.textContent = "Права";
            button.addEventListener("click", () => { configureForm(share); byId("share").scrollIntoView(); });
            td.append(button);
            if (state.portable_backup) {
                for (const [title, action] of [["Переименовать", "rename"], [share.disabled ? "Включить" : "Отключить", share.disabled ? "enable" : "disable"]]) {
                    const control = document.createElement("button");
                    control.type = "button";
                    control.textContent = title;
                    control.addEventListener("click", () => {
                        const value = action === "rename" ? prompt("Новое имя ресурса", share.name) : "";
                        if (value === null || (action === "rename" && value === share.name)) return;
                        run(async () => {
                            await request("/api/share/publication", {name: share.name, action, value});
                            await refresh();
                        });
                    });
                    td.append(control);
                }
                const unpublish = document.createElement("button");
                unpublish.type = "button";
                unpublish.textContent = "Снять публикацию";
                unpublish.addEventListener("click", () => {
                    if (!confirm("Снять публикацию ресурса " + share.name + "? Файлы останутся на диске.")) return;
                    run(async () => {
                        await request("/api/share/unpublish", {name: share.name});
                        message("Публикация снята.");
                        await refresh();
                    });
                });
                td.append(unpublish);
            }
        }
        tr.append(td);
        rows.append(tr);
    }
    byId("accounts").textContent = state.users.join(", ") || "Учётных записей нет";
    byId("account").querySelector("button").disabled = state.preview || state.read_only;
    byId("share").querySelector('button[type="submit"]').disabled = state.read_only;
    byId("backup").disabled = state.read_only;
    byId("backup").hidden = state.portable_backup;
    byId("portable").hidden = !state.portable_backup;
    byId("media-browser").hidden = !state.portable_backup;
    byId("security").hidden = location.protocol !== "https:" || state.certificate_viewer;
    byId("security-link").hidden = byId("security").hidden;
    byId("mode").textContent = state.preview ? "Лабораторный режим. Изменения применяются к копии." :
        state.read_only ? "Панель запущена для просмотра." : "";
    byId("mode").hidden = !state.preview && !state.read_only;
    const m = state.monitor;
    facts("summary", [["Ресурсы", state.shares.length], ["Пользователи SMB", state.users.length], ["PID файлового сервера", m.pid], ["Состояние опроса", m.note]]);
    facts("monitor", [
        ["Общесистемный Load Average, 1 / 5 / 15 мин.", m.load_1_5_15],
        ["Общесистемная RAM", volume(m.ram_total_kib, 1024)],
        ["Доступная RAM", volume(m.ram_available_kib, 1024)],
        ["Чтение процессов SMB, накопительно", volume(m.storage_read_bytes)],
        ["Запись процессов SMB, накопительно", volume(m.storage_write_bytes)]
    ]);
    facts("storage", [
        ["Том данных — всего", volume(m.media_total_bytes)],
        ["Том данных — свободно", volume(m.media_available_bytes)],
        ["Том данных — занято", m.media_total_bytes >= m.media_available_bytes ? volume(m.media_total_bytes - m.media_available_bytes) : undefined],
        ["ENTWARE", undefined]
    ]);
    renderAccess();
    byId("clients").textContent = m.clients || "Нет данных";
}
function volume(value, multiplier = 1) {
    if (!Number.isFinite(value)) return undefined;
const byteUnits = ["Б", "КБ", "МБ", "ГБ", "ТБ"];
    const bytes = value * multiplier;
    let i = 0;
    while (i < byteUnits.length - 1 && bytes >= 1024 ** (i+1)) i++;
    return (bytes / (1024 ** i)).toLocaleString("ru-RU", {maximumFractionDigits:2,minimumFractionDigits:i===4?2:0})+" "+byteUnits[i];
}
function facts(id, entries) {
    const list = byId(id);
    list.replaceChildren();
    for (const [label, value] of entries) {
        const item = document.createElement("div");
        const dt = document.createElement("dt");
        const dd = document.createElement("dd");
        dt.textContent = label;
        dd.textContent = value ?? "Нет данных";
        item.append(dt,dd);
        list.append(item);
    }
}
function renderAccess() {
    const table = byId("access");
    table.replaceChildren();
    const head = table.createTHead().insertRow();
    for (const label of ["Ресурс", ...state.users]) {
        const cell = document.createElement("th");
        cell.scope = "col";
        cell.textContent = label;
        head.append(cell);
    }
    const body = table.createTBody();
    for (const share of state.shares) {
        const row = body.insertRow();
        const name = document.createElement("th");
        name.scope = "row";
        name.textContent = share.name;
        row.append(name);
        for (const user of state.users) {
            row.insertCell().textContent = share.writers?.includes(user) ? "Запись" :
                share.readers?.includes(user) ? "Чтение" : "Нет в списках";
        }
    }
}
async function refresh() {
    try {
        state = await request("/api/state");
    } catch (error) {
        if (error.status !== 401 || location.protocol !== "https:") throw error;
        showLogin();
        return;
    }
    byId("login").hidden = true;
    byId("dashboard").hidden = false;
    byId("logout").hidden = location.protocol !== "https:" || state.certificate_viewer;
    state.shares ??= [];
    state.users ??= [];
    state.monitor ??= {};
    render();
    configureForm(editing ? state.shares.find(share => share.name === editing.name) : undefined);
}
function showLogin() {
    state = undefined;
    editing = undefined;
    byId("dashboard").hidden = true;
    byId("logout").hidden = true;
    byId("login").hidden = false;
}
byId("login").addEventListener("submit", event => {
    event.preventDefault();
    const form = event.currentTarget;
    const payload = {user: form.elements.user.value, password: form.elements.password.value};
    form.elements.password.value = "";
    run(async () => {
        await request("/api/login", payload);
        byId("message").hidden = true;
        await refresh();
    });
});
byId("logout").addEventListener("click", () => run(async () => {
    await request("/api/logout", {});
    location.reload();
}));
byId("change-password").addEventListener("submit", event => {
    event.preventDefault();
    const form = event.currentTarget;
    const payload = {current: form.elements.current.value, password: form.elements.password.value};
    form.reset();
    run(async () => {
        await request("/api/password", payload);
        showLogin();
        message("Пароль изменён. Войдите снова.");
    });
});
const mediaURL = () => "/api/media?path=" + encodeURIComponent(mediaPath);
async function openMedia(path) {
    const result = await request("/api/media?path=" + encodeURIComponent(path));
    mediaPath = path;
    mediaAbsolute = result.path;
    byId("media-path").textContent = path === "." ? "Том:/" : "Том:/" + path;
    byId("media-up").disabled = path === ".";
    byId("media-select").disabled = path === ".";
    byId("media-select").textContent = editing ? "Изменить путь ресурса" : "Выбрать каталог";
    const items = byId("media-list");
    items.replaceChildren();
    for (const name of result.names) {
        const item = document.createElement("li");
        const button = document.createElement("button");
        button.type = "button";
        button.textContent = name;
        button.addEventListener("click", () => run(() => openMedia(path === "." ? name : path + "/" + name)));
        item.append(button);
        items.append(item);
    }
}
byId("media-browser").addEventListener("toggle", () => {
    if (byId("media-browser").open) run(() => openMedia(mediaPath));
});
byId("media-up").addEventListener("click", () => run(() => openMedia(mediaPath.split("/").slice(0, -1).join("/") || ".")));
byId("media-select").addEventListener("click", () => run(async () => {
    if (mediaPath === "." || !mediaAbsolute) return;
    if (editing) {
        if (!confirm("Изменить путь ресурса " + editing.name + " на Том:/" + mediaPath + "?")) return;
        await request("/api/share/publication", {name: editing.name, action: "relocate", value: mediaAbsolute});
        await refresh();
    } else {
        byId("share").elements.path.value = mediaAbsolute;
    }
}));
byId("media-mkdir").addEventListener("submit", event => {
    event.preventDefault();
    const form = event.currentTarget;
    const name = form.elements.name.value;
    run(async () => {
        await request(mediaURL(), {name});
        form.reset();
        await openMedia(mediaPath);
    });
});
async function run(action) {
    try { await action(); } catch (error) { message(error.message); }
}
byId("refresh").addEventListener("click", () => run(refresh));
byId("new-share").addEventListener("click", () => configureForm());
byId("share").addEventListener("submit", event => {
    event.preventDefault();
    run(async () => {
        const form=event.currentTarget || byId("share");
        const selected=[...byId("permissions").querySelectorAll("select")];
        await request("/api/share", {
            create: !editing, name: form.elements.name.value, path: form.elements.path.value,
            readers: selected.filter(item => item.value !== "none").map(item => item.dataset.user),
            writers: selected.filter(item => item.value === "write").map(item => item.dataset.user)
        });
        message("Настройки ресурса сохранены.");
        await refresh();
    });
});
const account=byId("account");
account.elements.action.addEventListener("change", () => {
    const needsPassword=["enroll","password"].includes(account.elements.action.value);
    byId("password-field").hidden=!needsPassword;
    account.elements.password.required=needsPassword;
    account.elements.password.value="";
});
account.elements.password.required=true;
account.addEventListener("submit", event => {
    event.preventDefault();
    run(async () => {
        const payload={action:account.elements.action.value,user:account.elements.user.value,password:account.elements.password.value};
        account.elements.password.value="";
        await request("/api/account",payload);
        message("Изменения учётной записи применены.");
        await refresh();
    });
});
byId("show-log").addEventListener("click", () => run(async () => {
    const result=await request("/api/log");
    byId("logs").textContent=result.log || "Нет записей";
    byId("logs").hidden=false;
}));
byId("backup").addEventListener("click", () => run(async () => {
    const result=await request("/api/backup",{});
    message("Копия сохранена: "+result.file);
}));
byId("portable").addEventListener("submit", event => {
    event.preventDefault();
    const form = event.currentTarget;
    const full = form.elements.full.checked;
    const body = JSON.stringify({password: form.elements.password.value, full});
    form.elements.password.value = "";
    run(async () => {
        const response = await fetch("/api/backup/download", {
            method: "POST", headers: {"Content-Type": "application/json", "X-HomeServer-Action": "1"}, body
        });
        if (!response.ok) throw new Error(await response.text());
        const url = URL.createObjectURL(await response.blob());
        const link = document.createElement("a");
        link.href = url;
        link.download = full ? "homeserver-smb-full.hsbackup" : "homeserver-smb.conf.hsbackup";
        link.click();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
        message("SHA-256 копии: " + response.headers.get("X-Backup-SHA256"));
    });
});
function theme(light) {
    document.documentElement.dataset.theme = light ? "light" : "dark";
    byId("theme").textContent = light ? "Тёмная тема" : "Светлая тема";
}
theme(localStorage.getItem("homeserver-theme") === "light");
byId("theme").addEventListener("click", () => {
    const light = document.documentElement.dataset.theme !== "light";
    localStorage.setItem("homeserver-theme", light ? "light" : "dark");
    theme(light);
});
run(refresh);
