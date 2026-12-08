// 阅读器侧滑账号面板、书架加入按钮与云端进度同步（复用 window.FQAccountCore）。
const accountCore = window.FQAccountCore;
const accountState = accountCore ? accountCore.state : { loggedIn: false, user: null, mode: "browser" };
let shelfRequest;
let lastSynced = "";
let pendingProgress = null;
let syncingProgress = false;
const shelfButton = $("#reader-shelf");

function openAccountPanel() {
  $("#acct-panel").classList.add("show");
  $("#acct-mask").classList.add("show");
  renderAccountPanel();
}

function closeAccountPanel() {
  $("#acct-panel").classList.remove("show");
  $("#acct-mask").classList.remove("show");
  accountCore?.cancelPolling();
}

$("#acct-close").onclick = closeAccountPanel;
$("#acct-mask").onclick = closeAccountPanel;
$("#nav-account").onclick = openAccountPanel;

function renderAccountPanel() {
  const body = $("#acct-body");
  body.textContent = "";

  if (accountState.loggedIn && accountState.user) {
    const u = accountState.user;
    const head = el("div", { class: "acct-user" });
    if (u.avatar) head.appendChild(el("img", { src: u.avatar, alt: "" }));
    const nm = el("div", { class: "nm", text: u.name || "番茄用户" });
    if (u.isVip) nm.appendChild(el("span", { class: "vip", text: "VIP" }));
    head.appendChild(el("div", {}, [
      nm,
      el("div", { class: "acct-tip", text: "阅读进度会自动同步到手机 App" }),
    ]));
    body.appendChild(head);

    const out = el("button", { text: "退出登录" });
    out.onclick = async () => {
      out.disabled = true;
      try {
        await accountCore.logout();
        lastSynced = "";
        pendingProgress = null;
        renderAccountPanel();
      } catch (e) {
        out.disabled = false;
        toast("退出失败：" + e.message);
      }
    };
    body.appendChild(out);

    body.appendChild(el("div", { class: "acct-sec", text: "我的书架" }));
    const shelf = el("ul", { class: "acct-shelf" }, [el("li", { class: "loading", text: "加载书架…" })]);
    body.appendChild(shelf);
    loadShelfInto(shelf);
    return;
  }

  body.appendChild(el("p", {
    class: "acct-tip",
    text: "用抖音或番茄小说 App 扫码，在手机上确认即可。登录后书架和阅读进度会与手机同步。",
  }));

  const start = el("button", { class: "primary", text: "开始扫码登录" });
  const qrWrap = el("div", { class: "acct-qr", hidden: true });
  const qrState = el("div", { class: "st" });
  qrWrap.appendChild(qrState);

  const failQR = (msg) => {
    start.hidden = false;
    start.disabled = false;
    start.textContent = "重新获取二维码";
    qrState.textContent = msg;
    qrState.classList.add("err");
  };

  start.onclick = async () => {
    start.disabled = true;
    start.textContent = "正在获取二维码…";
    qrState.classList.remove("err");
    try {
      await accountCore.startQRFlow({
        onCode: (qr) => {
          start.hidden = true;
          qrWrap.hidden = false;
          qrWrap.querySelector("img")?.remove();
          qrWrap.prepend(el("img", { src: qr.image, alt: "登录二维码" }));
          qrState.textContent = "请用抖音 / 番茄小说 App 扫码";
        },
        onScanned: (msg) => { qrState.textContent = msg; },
        onRetry: (msg) => { qrState.textContent = msg; },
        onExpired: failQR,
        onError: failQR,
        onSuccess: () => renderAccountPanel(),
      });
    } catch (e) {
      qrWrap.hidden = false;
      failQR("获取二维码失败：" + e.message);
    }
  };
  body.append(start, qrWrap);

  body.appendChild(el("div", { class: "acct-sec", text: "或者直接粘贴 Cookie" }));
  body.appendChild(el("p", {
    class: "acct-tip",
    text: "在 fanqienovel.com 登录后，按 F12 打开网络面板，任意请求的请求头里复制 Cookie 整行。",
  }));
  const tape = el("textarea", { class: "acct-tape", placeholder: "sessionid=...; passport_csrf_token=..." });
  const useCookie = el("button", { text: "用 Cookie 登录" });
  useCookie.onclick = async () => {
    if (!tape.value.trim()) { toast("请先粘贴 Cookie"); return; }
    useCookie.disabled = true;
    useCookie.textContent = "登录中…";
    try {
      await accountCore.loginWithCookie(tape.value);
      renderAccountPanel();
    } catch (e) {
      useCookie.disabled = false;
      useCookie.textContent = "用 Cookie 登录";
      toast("登录失败：" + e.message);
    }
  };
  body.append(tape, useCookie);
}

async function loadShelfInto(host) {
  try {
    const j = window.FQHistorySync
      ? await window.FQHistorySync.fetchSyncedCollection(api, "shelf")
      : await api("/api/account/shelf", { cache: "no-store" });
    host.textContent = "";
    if (!j.books || !j.books.length) {
      host.appendChild(el("li", { class: "loading", text: "书架还是空的" }));
      return;
    }
    j.books.forEach((b) => {
      const li = el("li", {
        onclick: () => { closeAccountPanel(); loadBook(b.bookId); },
      }, [
        b.cover && el("img", { src: b.cover, alt: "" }),
        el("div", { class: "bi" }, [
          el("div", { class: "bk-name", text: b.title || b.bookId }),
          el("div", { class: "bk-ch", text: b.chapterTitle ? "读到 " + b.chapterTitle : (b.author || "") }),
        ]),
      ]);
      host.appendChild(li);
    });
  } catch (e) {
    host.replaceChildren(el("li", { class: "loading err", text: "书架加载失败：" + e.message }));
  }
}

async function resolveLatestBookResume(bookId, chapterId = "", forceJump = false) {
  if (window.FQHistorySync) {
    return window.FQHistorySync.resolveReaderResume({
      bookId,
      chapters: state.chapters,
      urlChapterId: chapterId,
      forceJump,
      loggedIn: accountState.loggedIn,
      api,
    });
  }
  const idx = state.chapters.findIndex((c) => String(c.itemId) === String(chapterId));
  return { winner: idx >= 0 ? "explicit" : "none", index: idx >= 0 ? idx : 0, itemId: state.chapters[idx >= 0 ? idx : 0]?.itemId || "" };
}

function applyResolvedResume(bookId, res, { notifyOnSync = true } = {}) {
  const idx = res && res.index >= 0 ? res.index : 0;
  const ch = state.chapters[idx];
  if (!ch) return;
  if (res.winner === "cloud" || res.winner === "same") {
    const tsMs = res.timestampMs || Date.now();
    lastSynced = bookId + "|" + ch.itemId;
    gotoChapter(idx, { preserveTimestampMs: tsMs, syncedItemId: String(ch.itemId) });
    if (notifyOnSync && res.switchedFromLocal) {
      toast("已同步最新阅读进度：" + (ch.title || `第 ${idx + 1} 章`), 2800);
    }
    return;
  }
  if (res.winner === "local") {
    gotoChapter(idx, { preserveTimestampMs: res.timestampMs || Date.now() });
    return;
  }
  gotoChapter(idx);
}

function showShelfState(added = false, loading = false) {
  shelfButton.textContent = added ? "已加入" : loading ? "请稍候" : "加入书架";
  shelfButton.disabled = added || loading;
  shelfButton.setAttribute("aria-label", added ? "已加入书架" : shelfButton.textContent);
}

async function refreshShelfButton() {
  shelfRequest?.abort();
  shelfButton.hidden = !state.bookId;
  showShelfState();
  if (!state.bookId || !accountState.loggedIn) return;

  const req = new AbortController();
  shelfRequest = req;
  showShelfState(false, true);
  try {
    const result = await api("/api/account/shelf/book?bookId=" + encodeURIComponent(state.bookId), { signal: req.signal });
    if (!req.signal.aborted) showShelfState(result.added === true);
  } catch {
    if (!req.signal.aborted) showShelfState();
  }
}

shelfButton.onclick = async () => {
  if (!state.bookId) return;
  if (!accountState.loggedIn) { openAccountPanel(); return; }
  const req = new AbortController();
  shelfRequest = req;
  showShelfState(false, true);
  try {
    const result = await api("/api/account/shelf/book", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ bookId: state.bookId }),
      signal: req.signal,
    });
    if (req.signal.aborted) return;
    if (result.added !== true) throw new Error("加入书架失败，请重试");
    showShelfState(true);
  } catch (e) {
    if (req.signal.aborted) return;
    showShelfState();
    toast(e.message);
  }
};

function renderAccountBadge() {
  const btn = $("#nav-account");
  if (!btn) return;
  if (accountState.loggedIn && accountState.user) {
    btn.textContent = accountState.user.name || "我的账号";
    btn.classList.add("on");
    btn.title = "已登录，阅读进度会同步到手机 App";
  } else {
    btn.textContent = "登录";
    btn.classList.remove("on");
    btn.title = "登录番茄账号，同步书架与阅读进度";
  }
  if (typeof syncDocumentTheme === "function") syncDocumentTheme();
}

async function refreshAccount() {
  const wasLoggedIn = accountState.loggedIn;
  if (accountCore) await accountCore.refresh();
  renderAccountBadge();
  refreshShelfButton();
  if (!wasLoggedIn && accountState.loggedIn && state.bookId && state.chapters.length) {
    checkRemoteProgressUpdate(true);
  }
  return accountState;
}

accountCore?.onChange(() => {
  renderAccountBadge();
  refreshShelfButton();
});

function syncProgress(i, atMs = Date.now()) {
  if (!accountState.loggedIn) return;
  const bookId = state.bookId, ch = state.chapters[i];
  if (!bookId || !ch || !ch.itemId) return;
  const readTimestamp = window.FQHistorySync ? window.FQHistorySync.toSec(atMs) : Math.floor(atMs / 1000);
  pendingProgress = { bookId, itemId: ch.itemId, order: i, readTimestamp, atMs };
  flushProgress();
}

async function flushProgress() {
  if (syncingProgress) return;
  syncingProgress = true;
  try {
    while (pendingProgress && accountState.loggedIn) {
      const progress = pendingProgress;
      pendingProgress = null;
      const key = progress.bookId + "|" + progress.itemId;
      if (key === lastSynced) continue;
      try {
        await api("/api/account/progress", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            bookId: progress.bookId,
            itemId: progress.itemId,
            order: progress.order,
            readTimestamp: progress.readTimestamp,
          }),
        });
        lastSynced = key;
        window.FQHistorySync?.markSynced(progress.bookId, progress.itemId, progress.atMs);
      } catch {}
    }
  } finally {
    syncingProgress = false;
  }
}

let lastRemoteCheckAt = 0;
let checkingRemoteProgress = false;
async function checkRemoteProgressUpdate(force = false) {
  if (checkingRemoteProgress || !window.FQHistorySync) return;
  if (!accountState.loggedIn || !state.bookId || !state.chapters.length) return;
  if (syncingProgress || pendingProgress) return;
  const now = Date.now();
  if (!force && now - lastRemoteCheckAt < 10000) return;
  lastRemoteCheckAt = now;
  checkingRemoteProgress = true;
  const targetBook = state.bookId;
  const targetVersion = state.renderVersion;
  try {
    const res = await window.FQHistorySync.resolveReaderResume({
      bookId: targetBook,
      chapters: state.chapters,
      loggedIn: true,
      api,
    });
    if (targetBook !== state.bookId || targetVersion !== state.renderVersion) return;
    if (res.winner === "cloud" && res.index >= 0 && res.index !== state.idx) {
      applyResolvedResume(targetBook, { ...res, switchedFromLocal: true });
    } else if (res.winner === "local" && res.needUpload && res.index >= 0) {
      syncProgress(res.index, res.timestampMs || Date.now());
    }
  } catch {} finally {
    checkingRemoteProgress = false;
  }
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") checkRemoteProgressUpdate(false);
});
window.addEventListener("focus", () => checkRemoteProgressUpdate(false));
window.addEventListener("pageshow", (ev) => {
  if (ev.persisted) checkRemoteProgressUpdate(true);
});

async function boot() {
  loadPrefs();
  initDocumentTheme();
  applyPrefs();
  initReaderFont();
  await refreshAccount();

  const params = new URLSearchParams(location.search);
  const book = params.get("book");
  if (book) loadBook(book, params.get("chapter") || "", params.get("jump") === "1");

  $("#pf-badge").classList.add("hide");
}

boot();
