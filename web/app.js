"use strict";
const $ = (id) => document.getElementById(id);
const el = (tag, props = {}, ...kids) => {
  const n = Object.assign(document.createElement(tag), props);
  n.append(...kids);
  return n;
};
const wait = (ms) => new Promise((r) => setTimeout(r, ms));

let share = null;
// Where we are: "" is the list of devices, otherwise a device and a folder on it.
let device = "";
let folder = "";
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
    throw new ApiError(0, "Can't reach Driftdrop on the other device.");
  }
  const data = res.status === 204 ? null : await res.json().catch(() => null);
  if (!res.ok) throw new ApiError(res.status, data?.error || "Something went wrong on the other device.");
  return data;
}

const fileURL = (kind, path, extra = "") => `/api/${kind}?device=${encodeURIComponent(device)}&path=${encodeURIComponent(path)}${extra}`;
const isMine = () => device === share.me.id;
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

function readPlace() {
  const parts = location.hash.startsWith("#/") ? location.hash.slice(2).split("/").map(decodeURIComponent) : [];
  device = parts.shift() || "";
  folder = parts.join("/");
}

// What to call this device in the owner's prompt.
function guessName() {
  const ua = navigator.userAgent;
  if (/iPhone/.test(ua)) return "iPhone";
  if (/iPad/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)) return "iPad";
  if (/Android/.test(ua)) return /Mobile/.test(ua) ? "Android phone" : "Android tablet";
  if (/Windows/.test(ua)) return "Windows computer";
  if (/Macintosh/.test(ua)) return "Mac";
  if (/CrOS/.test(ua)) return "Chromebook";
  return "Computer";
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
  $("asks").replaceChildren();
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
  if (mine.size) sendCatalogue(); // the sharing computer may have restarted
  poll(++polling);
}

async function poll(turn) {
  while (turn === polling) {
    if (!document.hidden) {
      try {
        share = await api("GET", "/api/share");
        showShare();
        await refresh();
        if (turn === polling) notice("");
      } catch (e) {
        if (turn !== polling) return;
        if (e.status === 401) return showLogin("You were signed out. Enter the password.");
        notice(e.status ? e.message : "Can't reach the Driftdrop app. Check that this device is on the same network. Trying again.");
      }
    }
    await wait(2500);
  }
}

$("login-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  try {
    await api("POST", "/api/login", { password: $("password").value.trim(), name: guessName() });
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
  if (!device) return showDevices();
  const at = device + "/" + folder;
  const here = () => at === device + "/" + folder;
  let data;
  try {
    data = await api("GET", fileURL("files", folder));
  } catch (e) {
    if (!here()) return;
    if ((e.status === 404 || e.status === 400) && folder) return go(device, "");
    if ([400, 403, 404].includes(e.status)) return go("", "");
    throw e;
  }
  const text = JSON.stringify([at, data, share.allowDelete, share.host, names()]);
  if (!here() || text === lastList) return;
  lastList = text;
  canAdd = data.canAdd;
  showFiles(data.files);
}

const names = () => share.devices.map((d) => d.name);

function go(to, path) {
  device = to;
  folder = path;
  const hash = [to, ...(path ? path.split("/") : [])].map(encodeURIComponent).join("/");
  history.pushState(null, "", to ? `#/${hash}` : location.pathname);
  return refresh().catch((e) => notice(e.message));
}

addEventListener("popstate", () => {
  if ($("viewer").open) $("viewer").close();
  readPlace();
  if (share) refresh().catch((e) => notice(e.message));
});

// The first screen: every device, and what it lets us open

let waitingFor = ""; // opens by itself once the owner allows it

function showDevices() {
  const sharing = share.devices.filter((d) => d.online);
  const got = sharing.find((d) => d.id === waitingFor && d.access === "allowed");
  if (got) {
    waitingFor = "";
    return go(got.id, "");
  }
  const text = JSON.stringify([share.me, sharing, mine.size]);
  if (text === lastList) return;
  lastList = text;
  canAdd = false;
  shown = [];
  $("crumbs").replaceChildren(el("span", { textContent: "Devices" }));
  $("zip").hidden = $("empty").hidden = true;
  showAdd();
  const row = (name, note, onclick, ...actions) => el("li", {},
    el("span", { className: "tile device", textContent: [...name][0].toUpperCase(), ariaHidden: "true" }),
    onclick ? el("button", { className: "name", textContent: name, onclick }) : el("span", { className: "name", textContent: name }),
    el("span", { className: "meta", textContent: note }),
    el("div", { className: "actions" }, ...actions));
  const self = share.host ? "This device. Tap to see what it shares"
    : mine.size ? `This device, sharing ${mine.size === 1 ? "1 file" : `${mine.size} files`}` : "This device, not sharing anything yet";
  $("list").replaceChildren(row(share.me.name, self, share.host || mine.size ? () => go(share.me.id, "") : null),
    ...sharing.map((d) => {
      const where = d.via ? `Through ${d.via}` : d.internet ? "Over the internet" : "Nearby";
      if (!d.sharing) return row(d.name, `${where}, not sharing anything`, null);
      if (d.access === "allowed") return row(d.name, where, () => go(d.id, ""));
      if (d.access === "asked") return row(d.name, `Waiting for its owner to allow you${d.code ? `. Code ${d.code}` : ""}`, null);
      if (d.access === "blocked") return row(d.name, "Its owner has not allowed you", null);
      return row(d.name, where, null, el("button", { className: "quiet get", textContent: "Ask to open", ariaLabel: `Ask to open ${d.name}`, onclick: () => ask(d) }));
    }));
}

async function ask(d) {
  try {
    await api("POST", `/api/access/${encodeURIComponent(d.id)}`);
    waitingFor = d.id;
    d.access = "asked";
    showDevices();
  } catch (e) {
    notice(e.message);
  }
}

function showAdd() {
  const own = !device || isMine();
  const top = own && !folder;
  $("share-here").hidden = !(share.host && top);
  $("mine-pick").hidden = !(!share.host && top);
  $("mine-folder").hidden = $("mine-pick").hidden || !("webkitdirectory" in $("mine-folder-picker"));
  $("pick").hidden = !canAdd;
  $("pick").textContent = share.host ? "Copy files here" : "Send files here";
  $("pick").classList.toggle("main", !share.host);
  $("add-note").textContent = !share.host && top
    ? "Files stay on this device. Others can open them while this page is open."
    : canAdd && !share.host ? "A copy stays on that computer." : "";
  $("add").hidden = [...$("add").querySelectorAll("button")].every((b) => b.hidden);
}

function showFiles(files) {
  const parts = folder ? folder.split("/") : [];
  const owner = isMine() ? share.me : share.devices.find((d) => d.id === device);
  const steps = [["Devices", () => go("", "")], [owner?.name || "Device", () => go(device, "")],
    ...parts.map((name, i) => [name, () => go(device, parts.slice(0, i + 1).join("/"))])];
  $("crumbs").replaceChildren(...steps.flatMap(([name, onclick], i) => [
    ...(i ? [" / "] : []),
    i === steps.length - 1 ? el("span", { textContent: name }) : el("button", { textContent: name, onclick }),
  ]));

  $("zip").href = fileURL("zip", folder);
  $("zip").hidden = files.length < 2 || !(device === "computer" || owner?.app);
  $("empty").hidden = files.length > 0;
  $("empty").textContent = folder ? "This folder is empty." : isMine() ? "You are not sharing anything yet." : "Nothing is shared here yet.";
  showAdd();
  shown = files;
  $("list").replaceChildren(...files.map(fileRow));
}

function fileRow(f) {
  const path = join(folder, f.name);
  const actions = el("div", { className: "actions" });
  let name;
  if (f.missing) name = el("span", { className: "name", textContent: f.name });
  else if (f.dir) name = el("button", { className: "name", textContent: f.name, onclick: () => go(device, path) });
  else if (f.view === "page") name = el("a", { className: "name", textContent: f.name, href: fileURL("file", path, "&view=1"), target: "_blank" });
  else if (f.view) name = el("button", { className: "name", textContent: f.name, onclick: () => openViewer(f) });
  else name = el("span", { className: "name", textContent: f.name });

  if (!f.dir && !f.missing) {
    const url = fileURL("file", path);
    actions.append(el("a", {
      className: "button quiet get", textContent: "Download", href: url, ariaLabel: `Download ${f.name}`,
      onclick: (e) => { if (isFast(f)) { e.preventDefault(); fastDownload(f, url); } },
    }));
  }
  if (f.shared && share.host) actions.append(stopButton(f.name));
  if (isMine() && !share.host && !folder) actions.append(removeButton(f));
  if (!f.shared && !f.dir && share.allowDelete && canAdd) actions.append(deleteButton(path, f.name));

  const meta = f.missing ? "Not found on this device"
    : f.dir ? (f.shared && share.host ? "Shared from this device" : "Folder")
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

function removeButton(f) {
  return el("button", {
    className: "quiet", textContent: "Stop sharing", ariaLabel: `Stop sharing ${f.name}`,
    onclick: async () => {
      for (const [key, m] of mine) if (f.dir ? m.path.startsWith(`${f.name}/`) : key === f.key) mine.delete(key);
      await sendCatalogue();
      if (mine.size) refresh().catch((e) => notice(e.message));
      else go("", "");
    },
  });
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

// Sharing this device's own files. The page keeps hold of the chosen files and
// hands over the parts that others ask for, so nothing is uploaded beforehand.

const mine = new Map(); // key to { file, path }
const page = [...crypto.getRandomValues(new Uint8Array(12))].map((b) => b.toString(16).padStart(2, "0")).join("");
let serving = false;
let nextKey = 0;

async function shareMine(files) {
  for (const file of files) {
    if (file.name.startsWith(".")) continue;
    mine.set(String(nextKey++), { file, path: file.webkitRelativePath || file.name });
  }
  if (await sendCatalogue()) go(share.me.id, "");
}

async function sendCatalogue() {
  try {
    await api("PUT", "/api/device/files", {
      page,
      files: [...mine].map(([key, m]) => ({ key, path: m.path, size: m.file.size, modified: new Date(m.file.lastModified) })),
    });
    if (mine.size && !serving) serve();
    return true;
  } catch (e) {
    notice(e.message);
    return false;
  }
}

async function serve() {
  serving = true;
  while (mine.size) {
    try {
      const { jobs } = await api("GET", `/api/device/jobs?page=${page}`);
      jobs.forEach(answer);
    } catch (e) {
      if (e.status === 409) { // shared from another tab since
        mine.clear();
        notice("Another Driftdrop page on this device is sharing now, so this one stopped.");
        break;
      }
      if (e.status === 404) await sendCatalogue();
      await wait(1500);
    }
  }
  serving = false;
}

async function answer(job) {
  const url = `/api/device/jobs/${job.id}`;
  try {
    const { file } = mine.get(job.key);
    const body = job.kind === "thumb" ? await preview(file) : file.slice(job.offset, job.offset + job.length);
    await fetch(url, { method: "POST", body });
  } catch {
    fetch(url, { method: "DELETE" }).catch(() => {});
  }
}

async function preview(file) {
  const img = await createImageBitmap(file);
  const side = Math.min(img.width, img.height);
  const canvas = el("canvas", { width: 192, height: 192 });
  const c = canvas.getContext("2d");
  c.fillStyle = "#fff";
  c.fillRect(0, 0, 192, 192);
  c.drawImage(img, (img.width - side) / 2, (img.height - side) / 2, side, side, 0, 0, 192, 192);
  img.close();
  return new Promise((done, failed) => canvas.toBlob((b) => (b ? done(b) : failed()), "image/jpeg", 0.8));
}

for (const [button, input] of [["mine-pick", "mine-picker"], ["mine-folder", "mine-folder-picker"]]) {
  $(button).addEventListener("click", () => $(input).click());
  $(input).addEventListener("change", (e) => {
    shareMine([...e.target.files]);
    e.target.value = "";
  });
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
      else reject(new ApiError(x.status, x.response?.error || "The other device refused the file."));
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
const canShareMine = () => !!share && !share.host && (!device || isMine());
const hasFiles = (e) => e.dataTransfer?.types.includes("Files");
addEventListener("dragenter", (e) => { if (hasFiles(e)) { drags++; document.body.classList.toggle("dropping", canAdd || canShareMine()); } });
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
  if (canAdd) send(files);
  else if (canShareMine()) shareMine(files);
});
addEventListener("beforeunload", (e) => { if (active || mine.size) e.preventDefault(); });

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
  const f = viewing;
  $("viewer-get").onclick = (e) => {
    if (!isFast(f)) return;
    e.preventDefault();
    fastDownload(f, url);
    $("viewer").close();
  };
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

$("share-here").addEventListener("click", () => {
  if (share.platform === "ios") { // only the system's own picker can open folders there
    location.href = "driftdrop:pick";
    return;
  }
  look("");
  $("chooser").showModal();
});
$("chooser-up").addEventListener("click", () => look(looking.parent));
$("chooser-folder").addEventListener("click", () => shareHere(looking.path));
$("chooser-close").addEventListener("click", () => $("chooser").close());

// Connecting other devices

function showShare() {
  showAsks();
  showPeople();
  showActivity();
  document.body.classList.toggle("host", share.host);
  $("where").textContent = share.me.name;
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
    ? "This device is not on a network. Join a Wi-Fi network or turn on a hotspot, and a code appears here."
    : link.kind === "internet"
      ? "Works from anywhere. Anyone with this address and password can ask to open your files."
      : "Scan with the camera of a device on the same Wi-Fi. No Wi-Fi? Turn on a hotspot on one device and join it from the others.";

  $("add-device").hidden = !share.host;
  $("internet").hidden = !share.host || share.platform === "ios"; // no helper program can run there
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

$("add-device").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  $("add-result").textContent = "Looking for it.";
  try {
    await api("POST", "/api/peers", { address: $("add-address").value });
    $("add-address").value = "";
    $("add-result").textContent = "Found. It is in the list of devices.";
  } catch (e) {
    $("add-result").textContent = e.message;
  }
});

// Permissions: one question per device, and the answer can be changed later

const origin = (d) => (d.via ? `It comes through ${d.via}.` : d.internet ? "It is connecting over the internet." : "");

async function answerAsk(d, state) {
  try {
    await api("PUT", `/api/access/${encodeURIComponent(d.id)}`, { state });
    d.theirs = state;
    showShare();
  } catch (e) {
    notice(e.message);
  }
}

function showAsks() {
  const asking = share.devices.filter((d) => d.theirs === "asked");
  document.title = asking.length ? `(${asking.length}) Driftdrop` : "Driftdrop";
  const key = JSON.stringify(asking);
  if ($("asks").dataset.key === key && $("asks").children.length === asking.length) return;
  $("asks").dataset.key = key;
  $("asks").replaceChildren(...asking.map((d) => el("div", { className: "ask" },
    el("h2", { textContent: `${d.name} wants to see your files` }),
    el("p", { textContent: [origin(d), "If you allow it, it can open and download everything you share, until you change this.",
      d.code ? `Check that it shows the code ${d.code}.` : ""].filter(Boolean).join(" ") }),
    el("div", { className: "inline" },
      el("button", { className: "main", textContent: "Allow", ariaLabel: `Allow ${d.name}`, onclick: () => answerAsk(d, "allowed") }),
      el("button", { textContent: "Don't allow", ariaLabel: `Don't allow ${d.name}`, onclick: () => answerAsk(d, "blocked") })))));
}

function showPeople() {
  const known = share.devices.filter((d) => d.theirs === "allowed" || d.theirs === "blocked");
  const key = JSON.stringify([known.map((d) => [d.id, d.name, d.theirs, d.online]), share.me]);
  if ($("people").dataset.key === key) return;
  $("people").dataset.key = key;
  $("people-none").hidden = known.length > 0;
  $("people-list").replaceChildren(...known.map((d) => {
    const pick = el("select", { ariaLabel: `What ${d.name} may do`, onchange: () => answerAsk(d, pick.value) },
      ...[["allowed", "Allowed"], ["blocked", "Not allowed"], ["", "Ask me again"]].map(([value, textContent]) => el("option", { value, textContent })));
    pick.value = d.theirs;
    return el("li", {}, el("span", { className: "name", textContent: d.name }),
      el("span", { className: "meta", textContent: d.online ? "Connected" : "Not connected" }), el("div", { className: "actions" }, pick));
  }));
  $("anyone").checked = !!share.me.anyone;
  if (document.activeElement !== $("my-name")) $("my-name").value = share.me.name;
}

async function updateMe(change) {
  try {
    await api("PUT", "/api/device", change);
    share = await api("GET", "/api/share");
    showShare();
    await refresh();
  } catch (e) {
    notice(e.message);
  }
}
$("anyone").addEventListener("change", (e) => updateMe({ anyone: e.target.checked }));
$("my-name").addEventListener("change", (e) => updateMe({ name: e.target.value }));

const did = (e) => {
  const what = e.path ? e.path.split("/").pop() : "your files";
  return { browse: "opened your files", view: `opened ${what}`, download: `downloaded ${what}`, zip: `downloaded ${e.path ? `the folder ${what}` : "everything"}` }[e.kind];
};

let newest = null;
let toastTimer = 0;

function showActivity() {
  const all = share.activity;
  const top = all[0]?.time || "";
  if (top === newest) return;
  if (newest !== null && all.length) {
    $("toast").textContent = `${all[0].name} ${did(all[0])}`;
    $("toast").hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => ($("toast").hidden = true), 5000);
  }
  newest = top;
  $("activity").hidden = !all.length;
  $("activity-list").replaceChildren(...all.slice(0, 12).map((e) => el("li", {},
    el("span", { className: "name", textContent: `${e.name} ${did(e)}` }), el("span", { className: "meta", textContent: when(e.time) }))));
}

// Links and QR codes carry the secret after the #, which browsers never send.
async function start() {
  readPlace();
  const secret = location.hash.match(/^#(p|h)=(.+)$/);
  if (secret) {
    history.replaceState(null, "", location.pathname);
    const value = decodeURIComponent(secret[2]);
    try {
      await api("POST", "/api/login", secret[1] === "h" ? { hostKey: value } : { password: value, name: guessName() });
    } catch (e) {
      return showLogin(e.status === 401 ? "That link is from an earlier session. Enter the current password." : e.message);
    }
  }
  open();
}
start();
