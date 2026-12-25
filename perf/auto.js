// Test only: added to fast.js in the simulator run.
const tell = (o) => new Promise((r) => { const x = new XMLHttpRequest(); x.open("POST", "http://LOGHOST:8300/"); x.onloadend = () => r(x.responseText); x.send(JSON.stringify(o)); });
addEventListener("error", (e) => tell({ error: e.message }));
addEventListener("unhandledrejection", (e) => tell({ rejection: String(e.reason) }));
{ const plain = plainDownload; plainDownload = (job) => { tell({ fallback: job.f.name }); plain(job); }; }
{ const c = commit; commit = (...a) => c(...a).catch((e) => { tell({ commit: String(e) }); throw e; }); }
addEventListener("load", async () => {
  while (!share) await wait(200);
  location.hash = "#/computer";
  while (!document.querySelector('[aria-label="Download big.bin"]')) await wait(300);
  await tell({ start: navigator.userAgent, secure: isSecureContext });
  const names = ["no limit", "60 Mbit, no loss", "60 Mbit, 6 ms, 1% loss", "60 Mbit, 30 ms, 1% loss", "no limit, 2.56 GB"];
  for (let i = 0; i < names.length; i++) {
    await tell({ shape: i % 4 });
    if (i === 4) { await tell({ grow: 1 }); await wait(6000); }
    const one = await new Promise((done) => {
      const x = new XMLHttpRequest(); let n = 0; const t = performance.now();
      x.open("GET", "/api/file?device=computer&path=big.bin&piece=1"); x.responseType = "blob";
      x.onprogress = (e) => (n = e.loaded); x.onloadend = () => done(n * 8 / 1e3 / (performance.now() - t));
      setTimeout(() => x.abort(), 12000); x.send();
    });
    const t = performance.now();
    document.querySelector('[aria-label="Download big.bin"]').click();
    if (i === 3) setTimeout(() => tell({ shot: "going", text: $("getting").innerText, video: awake && [awake.paused, awake.currentTime] }), 5000);
    let save = null;
    while (!(save = document.querySelector('[aria-label="Save big.bin"]')) && performance.now() - t < 240000) await wait(100);
    const took = (performance.now() - t) / 1000;
    if (!save) { await tell({ failed: names[i], text: $("getting").innerText }); return; }
    const db = await openPieces();
    const parts = await finished(db.transaction("pieces").objectStore("pieces").getAll());
    let at = 0, wrong = 0;
    for (const p of parts) { const u = new Uint32Array(await new Response(p).arrayBuffer()); for (const v of u) if (v !== at++) wrong++; }
    await tell({ case: names[i], one: one.toFixed(1), fast: (at * 4 * 8 / 1e6 / took).toFixed(1), seconds: took.toFixed(0), bytes: at * 4, wrong });
    if (i < 4) { document.querySelector('[aria-label="Discard big.bin"]').click(); await wait(1000); }
  }
  await tell({ shape: 0, shot: "ready" });
  await tell({ finish: 1 });
});
