"use strict";
const $ = (id) => document.getElementById(id);
const el = (tag, props = {}, ...kids) => {
  const n = Object.assign(document.createElement(tag), props);
  n.append(...kids);
  return n;
};
const wait = (ms) => new Promise((r) => setTimeout(r, ms));

let share = null;
let folder = decodeURIComponent(location.hash.startsWith("#/") ? location.hash.slice(2) : "");
let lastList = "";
let chosenLink = "";
let polling = 0;
let canAdd = false;
let shown = []; // the files on screen, for stepping through in the viewer

class ApiError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

async function api(method, url, body) {
  let res;
  try {
    res = await fetch(url, {
      method,
      headers: body ? { "Content-Type": "application/json" } : {},
      body: body && JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, "Can't reach the sharing computer.");
  }
  const data = res.status === 204 ? null : await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error || "Something went wrong on the sharing computer.");
  return data;
}

const fileURL = (kind, path, extra = "") => `/api/${kind}?path=${encodeURIComponent(path)}${extra}`;
const join = (dir, name) => (dir ? `${dir}/${name}` : name);

function size(n) {
  if (n < 1000) return `${n} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let i = -1;
  do { n /= 1000; i++; } while (n >= 999.5 && i < units.length - 1);
  return `${n < 10 ? n.toFixed(1) : Math.round(n)} ${units[i]}`;
}

function when(iso) {
  const d = new Date(iso);
  return d.toDateString() === new Date().toDateString()
    ? d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })
    : d.toLocaleDateString([], { day: "numeric", month: "short", year: "numeric" });
}

function notice(text) {
  if ($("notice").textContent !== text) $("notice").textContent = text;
  $("notice").hidden = !text;
}

// Signing in

function showLogin(message = "") {
  polling++;
  $("app").hidden = $("leave").hidden = true;
  $("login").hidden = false;
  $("login-error").textContent = message;
  $("password").focus();
}

async function open() {
  try {
    share = await api("GET", "/api/share");
  } catch (e) {
    if (e.status === 401) return showLogin();
    return showLogin(e.message);
  }
  $("login").hidden = true;
  $("app").hidden = false;
  lastList = "";
  showShare();
  poll(++polling);
}

async function poll(turn) {
  for (let i = 0; turn === polling; i++) {
    if (!document.hidden) {
      try {
        await refresh();
        if (i % 3 === 2 || share.internet.state === "starting") {
          share = await api("GET", "/api/share");
          showShare();
        }
        if (turn === polling) notice("");
      } catch (e) {
        if (turn !== polling) return;
        if (e.status === 401) return showLogin("Sharing was restarted. Enter the new password.");
        notice(e.status ? e.message : "Can't reach the sharing computer. Check that this device is on the same network. Trying again.");
      }
    }
    await wait(2500);
  }
}

$("login-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await api("POST", "/api/login", { password: $("password").value.trim() });
    $("password").value = "";
    await open();
  } catch (e) {
    $("login-error").textContent = e.message;
  }
});

$("leave").addEventListener("click", async () => {
  try {
    await api("POST", "/api/logout");
    showLogin();
  } catch (e) {
    notice(e.message);
  }
});

// Files

async function refresh() {
  const at = folder;
  let data;
  try {
    data = await api("GET", fileURL("files", at));
  } catch (e) {
    if ((e.status === 404 || e.status === 400) && at && at === folder) return go("");
    throw e;
  }
  const text = JSON.stringify([at, data, share.allowDelete, share.host]);
  if (at !== folder || text === lastList) return;
  lastList = text;
  canAdd = data.canAdd;
  showFiles(data.files);
}

function go(path) {
  folder = path;
  history.pushState(null, "", path ? `#/${encodeURIComponent(path)}` : location.pathname);
  return refresh().catch((e) => notice(e.message));
}

addEventListener("popstate", () => {
  if ($("viewer").open) $("viewer").close();
  folder = decodeURIComponent(location.hash.startsWith("#/") ? location.hash.slice(2) : "");
  if (share) refresh().catch((e) => notice(e.message));
});

function showFiles(files) {
  const parts = folder ? folder.split("/") : [];
  const crumbs = [];
  ["All files", ...parts].forEach((name, i, all) => {
    if (i) crumbs.push(" / ");
    if (i === all.length - 1) crumbs.push(el("span", { textContent: name }));
    else crumbs.push(el("button", { textContent: name, onclick: () => go(parts.slice(0, i).join("/")) }));
  });
  $("crumbs").replaceChildren(...crumbs);

  $("zip").href = fileURL("zip", folder);
  $("zip").hidden = files.length < 2;
  $("empty").hidden = files.length > 0;
  $("empty").textContent = share.readOnly
    ? "Nothing here yet. Files appear as soon as the sharing computer adds them."
    : !canAdd ? "This folder is empty."
    : share.host ? "Nothing here yet. Share a folder from this computer, and connected devices can open its files right away."
    : "Nothing here yet. Add a file and it appears on every connected device.";
  $("share-here").hidden = !share.host || folder !== "";
  $("pick").classList.toggle("main", !share.host);
  $("pick").hidden = !canAdd;
  $("add").hidden = !canAdd && $("share-here").hidden;
  shown = files;

  $("list").replaceChildren(...files.map(fileRow));
}

function fileRow(f) {
  const path = join(folder, f.name);
  const actions = el("div", { className: "actions" });
  let name;
  if (f.missing) name = el("span", { className: "name", textContent: f.name });
  else if (f.dir) name = el("button", { className: "name", textContent: f.name, onclick: () => go(path) });
  else if (f.view === "page") name = el("a", { className: "name", textContent: f.name, href: fileURL("file", path, "&view=1"), target: "_blank" });
  else if (f.view) name = el("button", { className: "name", textContent: f.name, onclick: () => openViewer(f) });
  else name = el("span", { className: "name", textContent: f.name });

  if (!f.dir && !f.missing) {
    actions.append(el("a", { className: "button quiet get", textContent: "Download", href: fileURL("file", path), ariaLabel: `Download ${f.name}` }));
  }
  if (f.shared && share.host) actions.append(stopButton(f.name));
  if (!f.shared && !f.dir && share.allowDelete && canAdd) actions.append(deleteButton(path, f.name));

  const meta = f.missing ? "Not found on this computer"
    : f.dir ? (f.shared && share.host ? "Shared from this computer" : "Folder")
    : `${size(f.size)}, ${when(f.modified)}`;
  return el("li", {}, tile(f, path), name, el("span", { className: "meta", textContent: meta }), actions);
}

// A small picture of the file, or its type when there is none.
function tile(f, path) {
  const ext = f.name.includes(".") ? f.name.split(".").pop().slice(0, 4) : "file";
  const box = el("span", { className: f.dir ? "tile folder" : "tile", textContent: f.dir ? "" : ext, ariaHidden: "true" });
  if (f.thumb) {
    const img = el("img", { alt: "", loading: "lazy", src: fileURL("thumb", path, `&v=${encodeURIComponent(f.modified)}`) });
    img.onerror = () => img.remove();
    box.append(img);
  }
  return box;
}

function stopButton(name) {
  return el("button", {
    className: "quiet", textContent: "Stop sharing", ariaLabel: `Stop sharing ${name}`,
    onclick: async () => {
      try {
        await api("DELETE", `/api/shares?name=${encodeURIComponent(name)}`);
        await refresh();
      } catch (e) {
        notice(e.message);
      }
    },
  });
}

function deleteButton(path, name) {
  const b = el("button", { className: "quiet", textContent: "Delete", ariaLabel: `Delete ${name}` });
  let armed = false;
  b.onclick = async () => {
    if (!armed) {
      armed = true;
      b.textContent = "Really delete?";
      b.ariaLabel = `Really delete ${name}?`;
      setTimeout(() => { armed = false; b.textContent = "Delete"; b.ariaLabel = `Delete ${name}`; }, 4000);
      return;
    }
    try {
      await api("DELETE", fileURL("file", path));
      await refresh();
    } catch (e) {
      notice(e.message);
    }
  };
  return b;
}

// Sending files. Each goes up in pieces, so a dropped connection only costs the
// piece in flight.

const queue = [];
let active = 0;

function send(files) {
  if (!share || !canAdd) return;
  for (const file of files) {
    const meta = el("span", { className: "meta", textContent: "Waiting" });
    const bar = el("progress", { max: 1, value: 0, ariaLabel: `Sending ${file.name}` });
    const stop = el("button", { className: "quiet", textContent: "Cancel", ariaLabel: `Cancel ${file.name}` });
    const row = el("li", {}, el("span", { className: "name", textContent: file.name }), meta,
      el("div", { className: "actions" }, stop), bar);
    const job = { file, meta, bar, stop, row, dir: folder, cancelled: false, xhr: null, id: null };
    stop.onclick = () => {
      job.cancelled = true;
      job.xhr?.abort();
      row.remove();
    };
    $("sending").append(row);
    queue.push(job);
  }
  pump();
}

function pump() {
  while (active < 2 && queue.length) {
    const job = queue.shift();
    if (job.cancelled) continue;
    active++;
    upload(job)
      .then(() => job.row.remove())
      .catch(async (e) => {
        if (job.cancelled) return discard(job);
        job.meta.textContent = `Not sent. ${e.message}`;
        job.bar.remove();
        job.stop.textContent = "Dismiss";
        discard(job);
      })
      .finally(() => { active--; pump(); refresh().catch(() => {}); });
  }
}

async function discard(job) {
  if (!job.id) return;
  for (let i = 0; i < 5; i++) {
    try { return await api("DELETE", `/api/uploads/${job.id}`); } catch (e) {
      if (e.status !== 423) return;
      await wait(1000);
    }
  }
}

function putPiece(job, offset, piece) {
  return new Promise((resolve, reject) => {
    const x = (job.xhr = new XMLHttpRequest());
    x.open("PUT", `/api/uploads/${job.id}?offset=${offset}`);
    x.responseType = "json";
    x.upload.onprogress = (e) => progress(job, offset + e.loaded);
    x.onload = () => {
      if (x.status === 200 || x.status === 409) resolve(x.response);
      else reject(new ApiError(x.status, x.response?.error || "The sharing computer refused the file."));
    };
    x.onerror = x.onabort = () => reject(new ApiError(0, "The connection dropped."));
    x.send(piece);
  });
}

function progress(job, sent) {
  job.bar.value = job.file.size ? sent / job.file.size : 1;
  job.meta.textContent = `${size(sent)} of ${size(job.file.size)}`;
}

async function upload(job) {
  const { file } = job;
  let state = null;
  let tries = 0;
  let restarted = false;
  for (;;) {
    if (job.cancelled) throw new Error("Cancelled.");
    try {
      if (!job.id) {
        state = await api("POST", "/api/uploads", { path: job.dir, name: file.name, size: file.size });
        job.id = state.id;
        job.chunk = state.chunk;
      } else if (!state) {
        state = await api("GET", `/api/uploads/${job.id}`);
      }
      if (state.done) return;
      const piece = file.slice(state.offset, state.offset + job.chunk);
      if (!piece.size) throw new Error("The file changed while it was being sent.");
      state = await putPiece(job, state.offset, piece);
      tries = 0;
    } catch (e) {
      if (job.cancelled) throw e;
      if (e.status === 404 && job.id && !restarted) {
        restarted = true; // sharing was restarted, so start this file again
        job.id = state = null;
        continue;
      }
      const temporary = [0, 400, 423, 429, 502, 503, 504, 520, 522, 524, 530].includes(e.status);
      if (!temporary || (e.status === 400 && tries > 5)) throw e;
      state = null;
      job.meta.textContent = "Connection lost. Trying again.";
      await wait(Math.min(1000 * 2 ** tries++, 15000));
    }
  }
}

$("pick").addEventListener("click", () => $("picker").click());
$("picker").addEventListener("change", (e) => {
  send([...e.target.files]);
  e.target.value = "";
});

let drags = 0;
const hasFiles = (e) => e.dataTransfer?.types.includes("Files");
addEventListener("dragenter", (e) => { if (hasFiles(e)) { drags++; document.body.classList.toggle("dropping", !!share && canAdd); } });
addEventListener("dragleave", (e) => { if (hasFiles(e) && --drags <= 0) { drags = 0; document.body.classList.remove("dropping"); } });
addEventListener("dragover", (e) => { if (hasFiles(e)) e.preventDefault(); });
addEventListener("drop", (e) => {
  if (!hasFiles(e)) return;
  e.preventDefault();
  drags = 0;
  document.body.classList.remove("dropping");
  // Dropped folders have no contents to read here, so leave them out.
  const items = [...e.dataTransfer.items].filter((i) => i.kind === "file");
  const files = items.filter((i) => !i.webkitGetAsEntry?.()?.isDirectory).map((i) => i.getAsFile()).filter(Boolean);
  send(files);
});
addEventListener("beforeunload", (e) => { if (active) e.preventDefault(); });

// Viewing photos, videos and sound without leaving the page

let viewing = null;

function openViewer(file) {
  viewing = file;
  showViewing();
  $("viewer").showModal();
  history.pushState({ viewer: true }, ""); // so that Back closes the viewer
}

const viewables = () => shown.filter((f) => f.view && f.view !== "page" && !f.missing);

function showViewing() {
  const url = fileURL("file", join(folder, viewing.name));
  const src = `${url}&view=1`;
  const media = viewing.view === "image"
    ? el("img", { src, alt: viewing.name })
    : el(viewing.view, { src, controls: true, autoplay: true, playsInline: true });
  media.onerror = () => $("viewer-stage").replaceChildren(el("p", { textContent: "This device can't show this file. Download it to open it in another app." }));
  $("viewer-stage").replaceChildren(media);
  $("viewer-name").textContent = viewing.name;
  $("viewer-get").href = url;
  const all = viewables();
  const at = all.findIndex((f) => f.name === viewing.name);
  $("viewer-count").textContent = at < 0 ? "" : `${at + 1} of ${all.length}`;
  $("viewer-prev").disabled = at <= 0;
  $("viewer-next").disabled = at < 0 || at === all.length - 1;
}

function step(by) {
  const all = viewables();
  const next = all[all.findIndex((f) => f.name === viewing.name) + by];
  if (!next) return;
  viewing = next;
  showViewing();
}

$("viewer-prev").addEventListener("click", () => step(-1));
$("viewer-next").addEventListener("click", () => step(1));
$("viewer-close").addEventListener("click", () => $("viewer").close());
$("viewer").addEventListener("keydown", (e) => {
  if (e.target.matches("video, audio")) return; // arrows seek there
  if (e.key === "ArrowLeft") step(-1);
  if (e.key === "ArrowRight") step(1);
});
$("viewer").addEventListener("close", () => {
  $("viewer-stage").replaceChildren(); // stops playback
  if (history.state?.viewer) history.back();
});

// Choosing what to share from this computer

let looking = null;

async function look(path) {
  try {
    looking = await api("GET", `/api/computer?path=${encodeURIComponent(path)}`);
  } catch (e) {
    $("chooser-error").textContent = e.message;
    return;
  }
  $("chooser-error").textContent = "";
  $("chooser-path").textContent = looking.path || "Choose a place to start";
  $("chooser-up").hidden = !looking.path;
  $("chooser-folder").hidden = !looking.canShare;
  $("chooser-list").replaceChildren(...looking.items.map((it) => el("li", {},
    it.dir ? el("button", { className: "name", textContent: it.name, onclick: () => look(it.path) })
      : el("span", { className: "name", textContent: it.name }),
    el("div", { className: "actions" }, ...(it.dir ? [] : [el("button", {
      className: "quiet get", textContent: "Share", ariaLabel: `Share ${it.name}`, onclick: () => shareHere(it.path),
    })])))));
  $("chooser-list").scrollTop = 0;
}

async function shareHere(path) {
  try {
    await api("POST", "/api/shares", { path });
    $("chooser").close();
    await refresh();
  } catch (e) {
    $("chooser-error").textContent = e.message;
  }
}

$("share-here").addEventListener("click", () => { look(""); $("chooser").showModal(); });
$("chooser-up").addEventListener("click", () => look(looking.parent));
$("chooser-folder").addEventListener("click", () => shareHere(looking.path));
$("chooser-close").addEventListener("click", () => $("chooser").close());

// Connecting other devices

function showShare() {
  document.body.classList.toggle("host", share.host);
  $("where").textContent = share.host ? `sharing ${share.folder}` : `on ${share.name}`;
  $("leave").hidden = share.host;
  $("shown-password").textContent = share.password;

  const links = share.links;
  const link = links.find((l) => l.url === chosenLink) || links[0];
  let nearby = 0;
  const several = links.filter((l) => l.kind === "nearby").length > 1;
  const labels = links.map((l) => (l.kind === "internet" ? "Internet" : several ? `Nearby ${++nearby}` : "Nearby"));
  const key = JSON.stringify([links.map((l) => l.url), link?.url]);
  if ($("tabs").dataset.key !== key) {
    $("tabs").dataset.key = key;
    $("tabs").replaceChildren(...(links.length < 2 ? [] : links.map((l, i) => el("button", {
      textContent: labels[i], ariaPressed: String(l === link),
      onclick: () => { chosenLink = l.url; showShare(); },
    }))));
    $("link").replaceChildren(...(link ? [el("img", {
      src: `data:image/svg+xml,${encodeURIComponent(link.qr)}`, alt: "QR code that opens this share and signs in",
    })] : []));
  }
  $("connect").querySelector("dl").hidden = !link;
  $("address").textContent = link?.url || "";
  $("link-help").textContent = !link
    ? "This computer is not on a network. Join a Wi-Fi network or turn on a hotspot, and a code appears here."
    : link.kind === "internet"
      ? "Works from anywhere. Anyone with this address and password can open these files."
      : "Scan with the camera of a device on the same Wi-Fi. No Wi-Fi? Turn on a hotspot on one device and join it from the others.";

  $("internet").hidden = !share.host;
  const { state, error } = share.internet;
  $("internet-text").textContent = {
    off: "Off. Only devices on this network can connect.",
    starting: "Getting an address.",
    on: "On. Choose Internet above for the address.",
    error: error || "",
  }[state];
  $("internet-switch").textContent = state === "on" ? "Turn off" : state === "starting" ? "Cancel" : state === "error" ? "Try again" : "Turn on internet link";
}

$("internet-switch").addEventListener("click", async () => {
  const on = !["on", "starting"].includes(share.internet.state);
  try {
    share.internet = await api("POST", "/api/internet", { on });
    showShare();
  } catch (e) {
    notice(e.message);
  }
});

$("copy").addEventListener("click", async () => {
  const text = $("address").textContent;
  let ok = false;
  try {
    await navigator.clipboard.writeText(text);
    ok = true;
  } catch { // browsers block the clipboard on plain http, so select it instead
    getSelection().selectAllChildren($("address"));
    ok = document.execCommand("copy");
  }
  $("copy").textContent = ok ? "Copied" : "Selected";
  setTimeout(() => ($("copy").textContent = "Copy"), 1500);
});

// Links and QR codes carry the secret after the #, which browsers never send.
async function start() {
  const secret = location.hash.match(/^#(p|h)=(.+)$/);
  if (secret) {
    history.replaceState(null, "", location.pathname);
    folder = "";
    const value = decodeURIComponent(secret[2]);
    try {
      await api("POST", "/api/login", secret[1] === "h" ? { hostKey: value } : { password: value });
    } catch (e) {
      return showLogin(e.status === 401 ? "That link is from an earlier session. Enter the current password." : e.message);
    }
  }
  open();
}
start();
