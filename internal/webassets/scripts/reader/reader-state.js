// 阅读器运行态、阅读偏好持久化、风控提示、全屏切换与抽屉顶栏控制。
const state = {
  bookId: "",
  bookName: "",
  chapters: [],
  idx: -1,
  mode: "scroll",
  autoNext: true,
  showPf: true,
  renderedTo: -1,
  blocks: [],
  renderVersion: 0,
  loadingNext: false,
  nextFailed: false,
  atEnd: false,
};

const PREF = "fq-prefs-v2";
const prefs = {
  theme: "light", darkMode: false, font: "sans", fs: 18, width: "auto",
  mode: "scroll", lh: "1.85", autoNext: true, showPf: true, showProgress: true,
  railCollapsed: false,
};

function loadPrefs() {
  try {
    const raw = localStorage.getItem(PREF);
    if (raw) Object.assign(prefs, JSON.parse(raw));
    if (prefs.theme === "dark") {
      prefs.theme = prefs.dayTheme || "light";
      prefs.darkMode = true;
    }
    delete prefs.dayTheme;
  } catch {}
}

function savePrefs() {
  try { localStorage.setItem(PREF, JSON.stringify(prefs)); } catch {}
}

function markSel(sel, val) {
  $$(sel).forEach((b) => b.classList.toggle("sel", b.dataset.v === String(val)));
}

function applyPrefs() {
  const night = prefs.darkMode;
  const documentLayout = prefs.theme === "document";
  document.documentElement.classList.toggle("document-layout", documentLayout);
  document.documentElement.classList.toggle("editor-layout", prefs.theme === "editor");
  document.documentElement.dataset.theme = night ? "dark" : prefs.theme;
  $("#rail-theme-label").textContent = night ? "日间" : "夜间";
  $("#rail-theme").setAttribute("aria-label", night ? "退出夜间模式" : "进入夜间模式");
  const fontMap = {
    sans: '"PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,sans-serif',
    serif: '"Songti SC","SimSun",Georgia,serif',
    kai: '"Kaiti SC","KaiTi",STKaiti,serif',
  };
  const root = document.documentElement.style;
  const font = fontMap[prefs.font] || fontMap.sans;
  root.setProperty("--font", font);
  root.setProperty("--reader-font", prefs.font === "custom" ? '"Reader Custom", ' + font : font);
  root.setProperty("--fs", prefs.fs + "px");
  root.setProperty("--lh", prefs.lh);
  root.setProperty("--content-max", prefs.width === "auto" ? "min(92vw, 1100px)" : prefs.width + "px");
  state.mode = prefs.mode;
  state.autoNext = prefs.mode === "scroll" && prefs.autoNext;
  state.showPf = prefs.showPf;

  markSel("#set-theme button", prefs.theme);
  markSel("#set-font button", prefs.font);
  markSel("#set-width button", prefs.width);
  markSel("#set-mode button", prefs.mode);
  markSel("#set-lh button", prefs.lh);
  $("#fs-val").textContent = prefs.fs;
  $("#auto-next-setting").hidden = prefs.mode !== "scroll";
  $("#set-autonext").setAttribute("aria-checked", prefs.autoNext);
  $("#set-show-progress").setAttribute("aria-checked", prefs.showProgress);
  $("#set-showpf").setAttribute("aria-checked", prefs.showPf);
  const progress = $("#chapter-progress");
  progress.hidden = !prefs.showProgress || !progress.textContent;
  if (!prefs.showPf) $("#pf-badge").classList.add("hide");
  updateRail();
  syncDocumentTheme();
  if (usesWindowTheme()) setBar(false);
}

/* ---------- 本地阅读记录（与云端进度双向 Diff） ---------- */
const LAST_READ = "fq-last-read-v1";

function readLastMap() {
  if (window.FQHistorySync) return window.FQHistorySync.readMap();
  try { return JSON.parse(localStorage.getItem(LAST_READ) || "{}") || {}; }
  catch { return {}; }
}

function saveLastChapter(syncMeta = null) {
  const ch = state.chapters[state.idx];
  if (!state.bookId || !ch) return;
  const atMs = syncMeta?.preserveTimestampMs || Date.now();
  if (window.FQHistorySync) {
    const patch = {
      itemId: ch.itemId,
      index: state.idx,
      at: atMs,
      title: state.bookName || "",
      chapterTitle: ch.title || "",
    };
    if (syncMeta?.syncedItemId) {
      patch.syncedItemId = syncMeta.syncedItemId;
      patch.syncedAt = atMs;
    }
    window.FQHistorySync.saveLocalProgress(state.bookId, patch);
    return;
  }
  const all = readLastMap();
  all[String(state.bookId)] = { itemId: ch.itemId, index: state.idx, at: atMs };
  try { localStorage.setItem(LAST_READ, JSON.stringify(all)); } catch {}
}

/* ---------- 提示与错误视图 ---------- */
function toast(msg, ms = 2000) {
  const node = $("#status");
  node.textContent = msg;
  node.classList.add("show");
  clearTimeout(node._t);
  node._t = setTimeout(() => node.classList.remove("show"), ms);
}

function setPlaceholder(host, text, cls) {
  host.textContent = "";
  host.appendChild(el("div", { class: cls || "placeholder", text }));
}

function showLoading(host, text) {
  host.textContent = "";
  host.appendChild(el("div", { class: "loading", text }));
}

function cooldownSeconds(e) {
  const n = e && e.data && e.data.status && e.data.status.cooldownSeconds;
  return typeof n === "number" && n > 0 ? n : 0;
}

function formatCooldown(sec) {
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return m > 0 ? `${m} 分 ${s} 秒` : `${s} 秒`;
}

function isRateLimited(e) {
  return Boolean(e && e.data && e.data.rateLimited) || /限流|风控/.test((e && e.message) || "");
}

function showError(host, text, retry, rateLimited, err) {
  host.textContent = "";
  const box = el("div", { class: "placeholder err" }, [el("div", { text })]);
  if (retry) {
    box.appendChild(el("div", { class: "acts" }, [el("button", { text: "重试", onclick: () => retry() })]));
    if (rateLimited) {
      let left = cooldownSeconds(err);
      if (left > 0) {
        const tip = el("div", { class: "hint", text: `风控暂停中，还需 ${formatCooldown(left)}，到时会自动重试` });
        box.appendChild(tip);
        const timer = setInterval(() => {
          left -= 1;
          if (!tip.isConnected) { clearInterval(timer); return; }
          if (left <= 0) { clearInterval(timer); tip.remove(); retry(); return; }
          tip.textContent = `风控暂停中，还需 ${formatCooldown(left)}，到时会自动重试`;
        }, 1000);
      }
    }
  }
  host.appendChild(box);
}

/* ---------- 阅读设置与右侧栏 ---------- */
$("#rail-settings").onclick = () => $("#settings").classList.toggle("show");
$("#settings-close").onclick = () => $("#settings").classList.remove("show");
document.addEventListener("click", (e) => {
  const s = $("#settings");
  if (s.classList.contains("show") && !e.target.closest("#settings") && !e.target.closest("#rail-settings, #doc-settings")) {
    s.classList.remove("show");
  }
});

$$("#set-theme button").forEach((b) => { b.onclick = () => { prefs.theme = b.dataset.v; savePrefs(); applyPrefs(); }; });
$$("#set-font button").forEach((b) => { b.onclick = () => { prefs.font = b.dataset.v; savePrefs(); applyPrefs(); }; });
$$("#set-width button").forEach((b) => { b.onclick = () => { prefs.width = b.dataset.v; savePrefs(); applyPrefs(); }; });
$$("#set-lh button").forEach((b) => { b.onclick = () => { prefs.lh = b.dataset.v; savePrefs(); applyPrefs(); }; });
$$("#set-mode button").forEach((b) => {
  b.onclick = () => {
    if (prefs.mode === b.dataset.v) return;
    prefs.mode = b.dataset.v; savePrefs(); applyPrefs();
    renderCurrentChapter();
  };
});
$("#fs-plus").onclick = () => { prefs.fs = Math.min(30, prefs.fs + 1); savePrefs(); applyPrefs(); };
$("#fs-minus").onclick = () => { prefs.fs = Math.max(12, prefs.fs - 1); savePrefs(); applyPrefs(); };
$("#set-autonext").onclick = () => { prefs.autoNext = !prefs.autoNext; savePrefs(); applyPrefs(); };
$("#set-show-progress").onclick = () => { prefs.showProgress = !prefs.showProgress; savePrefs(); applyPrefs(); };
$("#set-showpf").onclick = () => { prefs.showPf = !prefs.showPf; savePrefs(); applyPrefs(); };
$("#rail-theme").onclick = () => { prefs.darkMode = !prefs.darkMode; savePrefs(); applyPrefs(); };

const railToggle = $("#rail-toggle");
railToggle.onclick = () => { prefs.railCollapsed = !prefs.railCollapsed; savePrefs(); updateRail(); };

function updateRail() {
  const collapsed = prefs.railCollapsed;
  $("#reader-rail").classList.toggle("collapsed", collapsed);
  $("#rail-tools").hidden = collapsed;
  $("#rail-toggle-label").hidden = collapsed;
  const label = collapsed ? "展开侧边栏" : "收起侧边栏";
  railToggle.setAttribute("aria-expanded", !collapsed);
  railToggle.setAttribute("aria-label", label);
  railToggle.title = label;
}

/* ---------- 全屏控制（兼容桌面端原生全屏与网页端 Fullscreen API） ---------- */
const fullscreenButton = $("#rail-fullscreen");
const isDesktopApp = document.documentElement.dataset.desktop === "1";
fullscreenButton.hidden = !isDesktopApp && !document.fullscreenEnabled;

function isReaderFullscreen() {
  if (isDesktopApp) {
    return window.FQDesktopWindow
      ? window.FQDesktopWindow.isFullscreen()
      : document.documentElement.dataset.windowFullscreen === "1";
  }
  return Boolean(document.fullscreenElement);
}

function syncFullscreenUI(active) {
  fullscreenButton.classList.toggle("active", active);
  $("#rail-fullscreen-label").textContent = active ? "退出" : "全屏";
  const label = active ? "退出全屏（Esc）" : "进入全屏阅读";
  fullscreenButton.setAttribute("aria-label", label);
  fullscreenButton.title = label;
  const docFs = $("#doc-fullscreen");
  if (docFs) docFs.textContent = active ? "退出全屏" : "全屏";
}

fullscreenButton.onclick = async () => {
  try {
    if (isDesktopApp) {
      if (window.FQDesktopWindow) {
        const st = await window.FQDesktopWindow.toggleFullscreen();
        syncFullscreenUI(Boolean(st && st.fullscreen));
      } else {
        const res = await api("/api/app/window", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ action: "toggle-fullscreen" }),
        });
        const active = Boolean(res && res.state && res.state.fullscreen);
        document.documentElement.dataset.windowFullscreen = active ? "1" : "0";
        syncFullscreenUI(active);
      }
      return;
    }
    if (document.fullscreenElement) await document.exitFullscreen();
    else await document.documentElement.requestFullscreen();
  } catch {
    toast("暂时无法切换全屏");
  }
};
document.addEventListener("fullscreenchange", () => {
  if (!isDesktopApp) syncFullscreenUI(Boolean(document.fullscreenElement));
});
window.addEventListener("fq-desktop-fullscreen", (ev) => {
  syncFullscreenUI(Boolean(ev.detail && ev.detail.fullscreen));
});

/* ---------- 顶部抽屉栏：下滚收起 / 上滚滑出 ---------- */
const bar = $("#topbar");
const scrollArea = $("#scroll-area");
let lastScrollY = 0;
let barHidden = false;
const HIDE_AFTER = 60;
const DELTA = 6;

function setBar(hidden) {
  if (usesWindowTheme()) hidden = false;
  if (hidden === barHidden) return;
  barHidden = hidden;
  bar.classList.toggle("hide", hidden);
  bar.inert = hidden;
  scrollArea.classList.toggle("topbar-hidden-at-start", hidden && scrollArea.scrollTop === 0);
}

scrollArea.addEventListener("scroll", () => {
  const y = scrollArea.scrollTop;
  if (y <= HIDE_AFTER) { setBar(false); lastScrollY = y; return; }
  const diff = y - lastScrollY;
  if (Math.abs(diff) < DELTA) return;
  setBar(diff > 0);
  lastScrollY = y;
}, { passive: true });

$("#top-hotzone").addEventListener("mouseenter", () => setBar(false));
$("#rail-top").onclick = () => {
  scrollArea.scrollTo({ top: 0, behavior: "smooth" });
  setBar(false);
};

/* ---------- 页内快速搜索 ---------- */
$("#btn-search").onclick = doSearch;
$("#q").addEventListener("keydown", (e) => { if (e.key === "Enter") doSearch(); });

async function doSearch() {
  const q = $("#q").value.trim();
  if (!q) return;
  const resHost = $("#search-results");
  resHost.replaceChildren(el("div", { class: "sitem" }, [el("div", { class: "a", text: "搜索中…" })]));
  $("#search-panel").classList.add("show");
  try {
    const j = await api("/api/search?q=" + encodeURIComponent(q));
    if (!j.results || !j.results.length) {
      resHost.replaceChildren(el("div", { class: "sitem" }, [el("div", { class: "a", text: "没有找到结果" })]));
      return;
    }
    resHost.replaceChildren(...j.results.map((b) => {
      const row = el("div", { class: "sitem", "data-id": b.bookId });
      if (b.thumb) {
        row.appendChild(el("img", {
          src: b.thumb, loading: "lazy",
          onerror: (ev) => { ev.target.style.visibility = "hidden"; },
        }));
      }
      row.appendChild(el("div", {}, [
        el("div", { class: "t", text: b.title || "" }),
        el("div", { class: "a", text: (b.author || "") + (b.category ? " · " + b.category : "") }),
        b.abstract && el("div", { class: "ab", text: b.abstract }),
      ]));
      row.addEventListener("click", () => {
        loadBook(b.bookId);
        $("#search-panel").classList.remove("show");
      });
      return row;
    }));
  } catch (e) {
    resHost.replaceChildren(el("div", { class: "sitem" }, [el("div", { class: "a err", text: e.message })]));
  }
}

document.addEventListener("click", (e) => {
  if (!e.target.closest("#search-panel") && !e.target.closest(".search")) {
    $("#search-panel").classList.remove("show");
  }
});
