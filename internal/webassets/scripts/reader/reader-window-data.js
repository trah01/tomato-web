const WIN_PREF_KEY = "fq-window-theme-v2";
const WIN_MEMO_KEY = "fq-window-memo-v1";

const winPrefs = {
  zoom: 100,
  wpsRibbonTab: "home",
  wpsDocTab: "reader",
  wpsExtraTabs: [],
  wpsNavOpen: false,
  wpsRuler: false,
  wpsAlign: "justify",
  wpsMargin: "normal",
  wpsPaper: "white",
  wpsPreset: "body",
  wpsBold: false,
  wpsItalic: false,
  wpsUnderline: false,
  vscSidebar: "",
  vscPanelOpen: false,
  vscMinimap: true,
  vscActiveTab: "reader",
  vscExtraTabs: [],
};

const winRuntime = {
  activeLine: 14,
  activeCol: 10,
  searchQuery: "",
  searchHits: [],
  searchIndex: -1,
  listeners: [],
};

function loadWinPrefs() {
  try {
    const saved = JSON.parse(localStorage.getItem(WIN_PREF_KEY) || "null");
    if (saved && typeof saved === "object") {
      Object.assign(winPrefs, saved);
      if (!Array.isArray(winPrefs.wpsExtraTabs)) winPrefs.wpsExtraTabs = [];
      if (!Array.isArray(winPrefs.vscExtraTabs)) winPrefs.vscExtraTabs = [];
    }
  } catch (e) {}
  winPrefs.zoom = Math.min(200, Math.max(70, Number(winPrefs.zoom) || 100));
}

function saveWinPrefs() {
  try {
    localStorage.setItem(WIN_PREF_KEY, JSON.stringify(winPrefs));
  } catch (e) {}
}

function loadWinMemos() {
  try {
    return JSON.parse(localStorage.getItem(WIN_MEMO_KEY) || "{}") || {};
  } catch (e) {
    return {};
  }
}

function saveWinMemo(key, text) {
  const all = loadWinMemos();
  all[key] = String(text || "");
  try {
    localStorage.setItem(WIN_MEMO_KEY, JSON.stringify(all));
  } catch (e) {}
}

/**
 * 计算窗口主题自适应缩放倍率：常规 MacBook/1080p 保持 1:1，2K/4K 大屏自动等比放大。
 */
function computeAutoWindowScale() {
  const vw = window.innerWidth || 1440;
  const sw = window.screen ? window.screen.width : vw;
  const dpr = window.devicePixelRatio || 1;
  let auto = 1;
  if (vw >= 2050) {
    auto = Math.min(1.9, 1 + (vw - 1920) / 2150);
  }
  if (sw >= 3200 && dpr < 1.6) {
    auto = Math.max(auto, 1.45);
  }
  return Math.round(auto * 1000) / 1000;
}

function applyWindowScale() {
  const auto = computeAutoWindowScale();
  const zoomRatio = winPrefs.zoom / 100;
  const scale = Math.round(auto * zoomRatio * 1000) / 1000;
  const root = document.documentElement.style;
  root.setProperty("--win-auto-scale", String(auto));
  root.setProperty("--win-zoom-ratio", String(zoomRatio));
  root.setProperty("--win-scale", String(scale));
}

function stepWindowZoom(delta, exact) {
  const next = exact != null ? exact : winPrefs.zoom + delta;
  winPrefs.zoom = Math.min(200, Math.max(70, Math.round(next / 5) * 5));
  saveWinPrefs();
  applyWindowScale();
  notifyWindowThemeUpdate();
}

function toggleReaderSettings(ev) {
  ev?.stopPropagation?.();
  document.querySelector("#settings")?.classList.toggle("show");
}

function usesWindowTheme() {
  return prefs.theme === "document" || prefs.theme === "editor";
}

function exitWindowTheme() {
  prefs.theme = prefs.previousReadingTheme || "light";
  document.querySelector("#settings")?.classList.remove("show");
  savePrefs();
  applyPrefs();
}

function ensureDecoyStage() {
  let stage = document.querySelector("#win-decoy-stage");
  if (!stage) {
    stage = winEl("div", { id: "win-decoy-stage", class: "win-decoy-stage" });
    document.querySelector("#scroll-area")?.appendChild(stage);
  }
  return stage;
}

function buildGoCodeView() {
  const wrap = winEl("div", { class: "vsc-code-view", "aria-label": "Go 源码预览" });
  DECOY_GO_LINES.forEach(tokens => {
    const line = winEl("div", { class: "vsc-code-line" });
    for (let i = 0; i < tokens.length; i += 2) {
      const [cls, txt = ""] = [tokens[i], tokens[i + 1]];
      if (cls) line.appendChild(winEl("span", { class: "vsc-" + cls, text: txt }));
      else if (txt) line.appendChild(document.createTextNode(txt));
    }
    wrap.appendChild(line);
  });
  return wrap;
}

function winEl(tag, attrs, children) {
  const node = document.createElement(tag);
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === "class") node.className = v;
      else if (k === "text") node.textContent = v;
      else if (k === "hidden") node.hidden = Boolean(v);
      else if (k.startsWith("on") && typeof v === "function") {
        node.addEventListener(k.slice(2), v);
      } else {
        node.setAttribute(k, v === true ? "" : String(v));
      }
    }
  }
  if (children != null) {
    const list = Array.isArray(children) ? children : [children];
    for (const child of list) {
      if (child == null || child === false) continue;
      node.appendChild(typeof child === "string" ? document.createTextNode(child) : child);
    }
  }
  return node;
}

function collectReaderStats() {
  const nodes = document.querySelectorAll("#reader .chapter-block h2, #reader .chapter-block p");
  let chars = 0;
  let paras = 0;
  nodes.forEach(n => {
    const t = (n.textContent || "").replace(/\s+/g, "");
    chars += t.length;
    if (n.tagName === "P") paras += 1;
  });
  const totalChapters = Array.isArray(state.chapters) ? state.chapters.length : 0;
  const chapterIndex = state.idx >= 0 ? state.idx + 1 : (totalChapters ? 1 : 0);
  const lineBase = 2261 + Math.max(0, chapterIndex - 1) * 42;
  return {
    chars,
    paras,
    lines: nodes.length || 1,
    lineBase,
    activeLine: winRuntime.activeLine,
    activeCol: Math.max(1, winRuntime.activeCol),
    chapterIndex,
    totalChapters,
  };
}

function clearReaderSearch() {
  document.querySelectorAll("#reader .win-search-hit, #reader .win-search-current").forEach(n => {
    n.classList.remove("win-search-hit", "win-search-current");
  });
  winRuntime.searchQuery = "";
  winRuntime.searchHits = [];
  winRuntime.searchIndex = -1;
}

function findInReader(query, step = 1) {
  const q = String(query || "").trim();
  if (!q) {
    clearReaderSearch();
    return { total: 0, current: 0 };
  }
  const lowered = q.toLowerCase();
  if (q !== winRuntime.searchQuery || !winRuntime.searchHits.length) {
    clearReaderSearch();
    winRuntime.searchQuery = q;
    const nodes = [...document.querySelectorAll("#reader .chapter-block h2, #reader .chapter-block p")];
    winRuntime.searchHits = nodes.filter(n => (n.textContent || "").toLowerCase().includes(lowered));
    winRuntime.searchHits.forEach(n => n.classList.add("win-search-hit"));
    winRuntime.searchIndex = winRuntime.searchHits.length ? 0 : -1;
  } else if (winRuntime.searchHits.length) {
    winRuntime.searchHits[winRuntime.searchIndex]?.classList.remove("win-search-current");
    const len = winRuntime.searchHits.length;
    winRuntime.searchIndex = (winRuntime.searchIndex + step + len) % len;
  }
  const target = winRuntime.searchHits[winRuntime.searchIndex];
  if (target) {
    target.classList.add("win-search-current");
    target.scrollIntoView({ behavior: "smooth", block: "center" });
  }
  return {
    total: winRuntime.searchHits.length,
    current: winRuntime.searchHits.length ? winRuntime.searchIndex + 1 : 0,
  };
}

function onWindowThemeUpdate(fn) {
  winRuntime.listeners.push(fn);
}

function notifyWindowThemeUpdate() {
  for (const fn of winRuntime.listeners) fn();
}

const DECOY_GO_LINES = [
  ["kw", "package", "", " main"],
  ["", ""],
  ["kw", "import", "", " ("],
  ["str", '  "context"'],
  ["str", '  "log"'],
  ["str", '  "net/http"'],
  ["str", '  "time"'],
  ["", ")"],
  ["", ""],
  ["cmt", "// ServerConfig 定义阅读缓存网关的传输层超时与连接池配置"],
  ["kw", "type", "", " ServerConfig ", "kw", "struct", "", " {"],
  ["", "  ListenAddr   string"],
  ["", "  ReadTimeout  time.Duration"],
  ["", "  WriteTimeout time.Duration"],
  ["", "  MaxBatchSize int"],
  ["", "}"],
  ["", ""],
  ["kw", "func", "", " newHTTPServer(cfg ServerConfig, h http.Handler) *http.Server {"],
  ["", "  ", "kw", "return", "", " &http.Server{"],
  ["", "    Addr:              cfg.ListenAddr,"],
  ["", "    Handler:           withRecovery(h),"],
  ["", "    ReadHeaderTimeout: 5 * time.Second,"],
  ["", "    ReadTimeout:       cfg.ReadTimeout,"],
  ["", "    WriteTimeout:      cfg.WriteTimeout,"],
  ["", "    IdleTimeout:       90 * time.Second,"],
  ["", "  }"],
  ["", "}"],
  ["", ""],
  ["kw", "func", "", " withRecovery(next http.Handler) http.Handler {"],
  ["", "  ", "kw", "return", "", " http.HandlerFunc(", "kw", "func", "", "(w http.ResponseWriter, r *http.Request) {"],
  ["", "    ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)"],
  ["", "    ", "kw", "defer", "", " cancel()"],
  ["", "    next.ServeHTTP(w, r.WithContext(ctx))"],
  ["", "  })"],
  ["", "}"],
  ["", ""],
  ["kw", "func", "", " healthHandler(w http.ResponseWriter, _ *http.Request) {"],
  ["", '  w.Header().Set("Content-Type", "application/json; charset=utf-8")'],
  ["", "  w.WriteHeader(http.StatusOK)"],
  ["", '  _, _ = w.Write([]byte(`{"ok":true,"service":"cache-gateway"}`))'],
  ["", "}"],
];

const DEFAULT_WPS_REPORT = `季度模块稳定性与接口梳理记录

一、本周推进事项
1. 完成核心数据通道的超时收敛与错误码归并，统一前端异常提示格式。
2. 梳理静态资源按需加载策略，移除固定分辨率位图依赖，改善高分屏显示一致性。
3. 补充接口边界条件回归用例，核对缓存队列在高并发请求下的去重表现。

二、待跟进问题
1. 持续观察长连接空闲回收在弱网环境下的重连耗时。
2. 整理各模块配置项说明文档，统一默认值与环境变量命名约定。`;

const DEFAULT_VSC_NOTES = `# 本地调试备忘

- 接口健康检查路径：GET /api/health
- 预取队列窗口参数：默认前 1 章、后 5 章合并批处理
- 静态资源嵌入目录：internal/webassets/{pages,styles,scripts}

待办记录：
1. 检查高分辨率屏幕下布局容器与字号缩放比例
2. 验证章节切换后滚动位置与本地缓存同步状态`;
