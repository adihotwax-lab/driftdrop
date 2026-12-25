"use strict";
// Large downloads over weak Wi-Fi. Every lost packet makes a connection slow
// down, so a browser's own download, which uses one connection, can stay far
// below what the network carries. This fetches several pieces at once, keeps
// them in the browser's storage, and hands over the whole file at the end.

const FAST = { from: 32 << 20, piece: 8 << 20, lanes: 4, stall: 20000 };
const finished = (req) => new Promise((done, failed) => {
  req.onsuccess = () => done(req.result);
  req.onerror = () => failed(req.error);
});

let pieceStore = null;
function openPieces() {
  return (pieceStore ??= (async () => {
    const req = indexedDB.open("driftdrop", 1);
    req.onupgradeneeded = () => { req.result.createObjectStore("files"); req.result.createObjectStore("pieces"); };
    const db = await finished(req);
    for (const id of await finished(db.transaction("files").objectStore("files").getAllKeys())) {
      const f = await finished(db.transaction("files").objectStore("files").get(id));
      // An unfinished file can be continued for a day.
      if (f.saved || Date.now() - f.started > 864e5) await dropPieces(db, id);
    }
    return db;
  })());
}

function commit(db, change) {
  return new Promise((done, failed) => {
    const t = db.transaction(["files", "pieces"], "readwrite");
    t.oncomplete = done;
    t.onabort = t.onerror = () => failed(t.error || new Error("The browser could not store the file."));
    change(t.objectStore("files"), t.objectStore("pieces"));
  });
}
const piecesOf = (id) => IDBKeyRange.bound([id, 0], [id, Infinity]);
const dropPieces = (db, id) => commit(db, (files, pieces) => { files.delete(id); pieces.delete(piecesOf(id)); });

// The owner's own page reaches its files without any network.
const isFast = (f) => !share.host && f.size >= FAST.from && !!window.indexedDB;

const fastQueue = [];
let fastJob = null;

function fastDownload(f, url) {
  if (fastJob?.url === url || fastQueue.some((j) => j.url === url)) return;
  const meta = el("span", { className: "meta", textContent: "Waiting" });
  const bar = el("progress", { max: 1, value: 0, ariaLabel: `Downloading ${f.name}` });
  const stop = el("button", { className: "quiet", textContent: "Cancel", ariaLabel: `Cancel ${f.name}` });
  const note = el("p", { className: "fast-note" }, "Keep this page open and the screen on. ");
  const row = el("li", {}, el("span", { className: "name", textContent: f.name }), meta, el("div", { className: "actions" }, stop), bar, note);
  const job = { f, url, id: `${url} ${f.size} ${f.modified}`, meta, bar, stop, note, row, got: 0, live: new Map(), cancelled: false };
  note.append(el("button", { textContent: "Use the browser's download instead", onclick: () => { cancelFast(job); plainDownload(job); } }),
    " It can be slower, but may carry on with the screen locked.");
  stop.onclick = () => cancelFast(job);
  $("getting").append(row);
  row.scrollIntoView({ block: "nearest" });
  fastQueue.push(job);
  stayAwake();
  nextFast();
}

function relabel(job, text) {
  job.stop.textContent = text;
  job.stop.ariaLabel = `${text} ${job.f.name}`;
}

function plainDownload(job) {
  const a = el("a", { href: job.url, download: job.f.name });
  document.body.append(a);
  a.click();
  a.remove();
}

function cancelFast(job) {
  job.cancelled = true;
  for (const x of job.live.keys()) x.abort();
  job.row.remove();
  const at = fastQueue.indexOf(job);
  if (at >= 0) fastQueue.splice(at, 1);
  // The job that is running clears up once its last piece has settled.
  if (fastJob !== job) openPieces().then((db) => dropPieces(db, job.id)).catch(() => {});
}

async function nextFast() {
  if (fastJob || !fastQueue.length) return;
  const job = (fastJob = fastQueue.shift());
  let db = null;
  try {
    db = await openPieces();
    await fetchAll(db, job);
    await offer(db, job);
  } catch (e) {
    if (db) await dropPieces(db, job.id).catch(() => {});
    if (!job.cancelled) {
      job.bar.remove();
      if (e.status) {
        job.meta.textContent = `Not downloaded. ${e.message}`;
        job.note.remove();
        relabel(job, "Dismiss");
      } else { // no room, or a private window that stores nothing
        job.row.remove();
        plainDownload(job);
      }
    }
  }
  fastJob = null;
  nextFast();
  if (!fastJob) letSleep();
}

async function fetchAll(db, job) {
  const count = Math.ceil(job.f.size / FAST.piece);
  const length = (i) => Math.min(FAST.piece, job.f.size - i * FAST.piece);
  const have = new Set((await finished(db.transaction("pieces").objectStore("pieces").getAllKeys(piecesOf(job.id)))).map((k) => k[1]));
  for (const i of have) job.got += length(i);
  await commit(db, (files) => files.put({ started: Date.now() }, job.id));
  const todo = [];
  for (let i = 0; i < count; i++) if (!have.has(i)) todo.push(i);

  const marks = [];
  const show = () => {
    const now = Date.now();
    let bytes = job.got;
    for (const n of job.live.values()) bytes += n;
    marks.push([now, bytes]);
    while (marks.length > 2 && now - marks[0][0] > 10000) marks.shift();
    const rate = Math.max(0, (bytes - marks[0][1]) / ((now - marks[0][0]) / 1000 || 1));
    job.bar.value = bytes / job.f.size;
    job.meta.textContent = job.lost && !rate ? "Connection lost. Trying again."
      : `${size(bytes)} of ${size(job.f.size)}${rate ? `, ${size(rate)}/s, ${left((job.f.size - bytes) / rate)}` : ""}`;
  };
  const timer = setInterval(show, 1000);
  show();
  let failure = null;
  const lane = async () => {
    while (todo.length && !failure && !job.cancelled) {
      const i = todo.shift();
      try {
        const blob = await fetchPiece(job, i * FAST.piece, length(i));
        await commit(db, (_, pieces) => pieces.put(blob, [job.id, i]));
        job.got += length(i);
      } catch (e) {
        failure ??= e;
        for (const x of job.live.keys()) x.abort();
      }
    }
  };
  await Promise.all(Array.from({ length: FAST.lanes }, lane));
  clearInterval(timer);
  if (failure) throw failure;
  if (job.cancelled) throw new Error("Cancelled.");
}

const left = (s) => (s < 60 ? "less than a minute left" : s < 5400 ? `about ${Math.round(s / 60)} min left` : `about ${Math.round(s / 3600)} h left`);

// fetchPiece keeps trying through lost connections, for as long as it takes.
async function fetchPiece(job, from, length) {
  for (let tries = 0; ; tries++) {
    try {
      const blob = await getRange(job, from, length);
      job.lost = false;
      return blob;
    } catch (e) {
      const temporary = [0, 429, 502, 503, 504, 520, 522, 524, 530].includes(e.status);
      if (job.cancelled || !temporary) throw e;
      job.lost = true;
      await wait(Math.min(500 * 2 ** tries, 8000));
    }
  }
}

function getRange(job, from, length) {
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest();
    let heard = Date.now();
    // Connections can die silently while a phone sleeps.
    const watch = setInterval(() => { if (Date.now() - heard > FAST.stall) x.abort(); }, 2000);
    const end = (settle, value) => { clearInterval(watch); job.live.delete(x); settle(value); };
    job.live.set(x, 0);
    x.open("GET", `${job.url}&piece=1`);
    x.responseType = "blob";
    x.setRequestHeader("Range", `bytes=${from}-${from + length - 1}`);
    x.onprogress = (e) => { heard = Date.now(); if (x.status === 206) job.live.set(x, e.loaded); };
    x.onload = () => {
      const changed = () => end(reject, new ApiError(409, "The file changed while it was being downloaded."));
      if (x.status === 206) {
        const version = x.getResponseHeader("Last-Modified");
        job.version ??= version;
        const whole = x.getResponseHeader("Content-Range") === `bytes ${from}-${from + length - 1}/${job.f.size}`;
        if (!whole || version !== job.version) return changed();
        if (x.response?.size !== length) return end(reject, new ApiError(0, "The connection dropped."));
        return end(resolve, x.response);
      }
      if (x.status === 200 || x.status === 416) return changed();
      end(reject, new ApiError(x.status, x.status === 401 ? "You were signed out." : "The other device refused the file."));
    };
    x.onerror = x.onabort = () => end(reject, new ApiError(0, "The connection dropped."));
    x.send();
  });
}

async function offer(db, job) {
  const parts = [];
  for (let i = 0; i * FAST.piece < job.f.size; i++) parts.push(await finished(db.transaction("pieces").objectStore("pieces").get([job.id, i])));
  const whole = new Blob(parts, { type: "application/octet-stream" });
  if (whole.size !== job.f.size) throw new Error("The browser lost a part of the file.");
  const url = URL.createObjectURL(whole);
  const saved = () => commit(db, (files) => files.put({ saved: true, started: Date.now() }, job.id)).catch(() => {});
  const save = el("a", { className: "button main", textContent: "Save", href: url, download: job.f.name, ariaLabel: `Save ${job.f.name}` });
  save.addEventListener("click", () => { saved(); relabel(job, "Done"); });
  job.bar.remove();
  relabel(job, "Discard");
  job.stop.before(save);
  job.stop.onclick = () => {
    job.row.remove();
    URL.revokeObjectURL(url);
    dropPieces(db, job.id).catch(() => {});
  };
  job.ready = true;
  if (/iPhone|iPad/.test(guessName())) {
    job.meta.textContent = `${size(job.f.size)}, ready`;
    job.note.textContent = "Tap Save to keep the file. Tap Done after it is saved, to free the space it takes here.";
  } else {
    job.meta.textContent = `${size(job.f.size)}, downloaded`;
    job.note.textContent = "Press Done once the file is saved, to free the space it takes here.";
    save.click();
  }
}

// Phones pause a page when the screen locks. The wake lock needs a secure
// address, which a home network doesn't have, but a playing video does the same.
let awake = null;
function stayAwake() {
  if (awake || !/iP(hone|ad)|Android/.test(guessName())) return;
  awake = el("video", { src: "/awake.mp4", loop: true, playsInline: true });
  awake.play().catch(() => {});
}
function letSleep() {
  awake?.pause();
  awake = null;
}

addEventListener("beforeunload", (e) => { if (fastJob) e.preventDefault(); });
