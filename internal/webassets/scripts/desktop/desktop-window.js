// 桌面端无框窗体自定义标题栏控制按钮、原生全屏切换与明暗主题背景同步。
// 仅在服务端注入 html[data-desktop="1"] 时激活，不影响纯网页端运行。
(() => {
  const root = document.documentElement;
  if (root.dataset.desktop !== "1") return;

  const NS = "http://www.w3.org/2000/svg";
  const state = {
    frameless: root.dataset.desktopFrameless === "1",
    fullscreen: false,
    maximised: false,
  };
  let maxButton = null;
  let lastThemeKey = "";
  let resizeTimer = 0;

  function svgIcon(paths) {
    const svg = document.createElementNS(NS, "svg");
    svg.setAttribute("width", "10");
    svg.setAttribute("height", "10");
    svg.setAttribute("viewBox", "0 0 10 10");
    svg.setAttribute("fill", "none");
    svg.setAttribute("stroke", "currentColor");
    svg.setAttribute("stroke-width", "1");
    svg.setAttribute("aria-hidden", "true");
    paths.forEach(d => {
      const p = document.createElementNS(NS, "path");
      p.setAttribute("d", d);
      svg.appendChild(p);
    });
    return svg;
  }

  function renderMaxIcon() {
    if (!maxButton) return;
    const label = state.maximised ? "向下还原" : "最大化";
    maxButton.title = label;
    maxButton.setAttribute("aria-label", label);
    maxButton.replaceChildren(state.maximised
      ? svgIcon(["M3 1.5h5.5V7", "M1.5 3H7v5.5H1.5z"])
      : svgIcon(["M1.5 1.5h7v7h-7z"]));
  }

  function applyState(next) {
    if (!next) return state;
    if (typeof next.frameless === "boolean") state.frameless = next.frameless;
    if (typeof next.fullscreen === "boolean") state.fullscreen = next.fullscreen;
    if (typeof next.maximised === "boolean") state.maximised = next.maximised;
    root.dataset.windowFullscreen = state.fullscreen ? "1" : "0";
    root.dataset.windowMaximised = state.maximised ? "1" : "0";
    if (state.frameless && window.wails && window.wails.flags) {
      window.wails.flags.enableResize = !state.fullscreen;
    }
    renderMaxIcon();
    window.dispatchEvent(new CustomEvent("fq-desktop-fullscreen", {
      detail: { fullscreen: state.fullscreen, maximised: state.maximised },
    }));
    return state;
  }

  async function requestWindow(method, payload) {
    const opts = { method, cache: "no-store" };
    if (payload) {
      opts.headers = { "Content-Type": "application/json" };
      opts.body = JSON.stringify(payload);
    }
    const resp = await fetch("/api/app/window", opts);
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(data.error || ("HTTP " + resp.status));
    return applyState(data.state || data);
  }

  const sendAction = (action, extra) => requestWindow("POST", Object.assign({ action }, extra));

  function makeWinBtn(cls, label, iconPaths, onClick) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = ("desktop-win-btn " + cls).trim();
    btn.title = label;
    btn.setAttribute("aria-label", label);
    btn.appendChild(svgIcon(iconPaths));
    btn.addEventListener("click", ev => {
      ev.stopPropagation();
      onClick();
    });
    return btn;
  }

  function isInteractiveTarget(target) {
    return Boolean(target && target.closest && target.closest(
      "a,button,input,select,textarea,label,[role='button'],.wps-menubar,.wps-ribbon,.vsc-tabbar,.desktop-win-controls"
    ));
  }

  function mountTitlebarControls() {
    let header = document.querySelector("header");
    if (state.frameless && !header) {
      header = document.createElement("header");
      header.className = "desktop-frameless-bar";
      header.setAttribute("aria-label", "窗口标题栏");
      document.body.prepend(header);
      root.classList.add("has-desktop-frameless-bar");
    }
    if (!header) return;

    header.addEventListener("dblclick", ev => {
      if (isInteractiveTarget(ev.target)) return;
      sendAction("toggle-maximize").catch(() => {});
    });

    if (!state.frameless || header.querySelector(".desktop-win-controls")) return;

    const group = document.createElement("div");
    group.className = "desktop-win-controls";
    group.setAttribute("role", "group");
    group.setAttribute("aria-label", "窗口控制");

    const minBtn = makeWinBtn("is-min", "最小化", ["M1.5 5h7"], () => {
      sendAction("minimize").catch(() => {});
    });
    maxButton = makeWinBtn("is-max", "最大化", ["M1.5 1.5h7v7h-7z"], () => {
      sendAction("toggle-maximize").catch(() => {});
    });
    const closeBtn = makeWinBtn("is-close", "关闭", ["M1.5 1.5l7 7", "M8.5 1.5l-7 7"], () => {
      sendAction("close").catch(() => {});
    });

    group.append(minBtn, maxButton, closeBtn);
    header.appendChild(group);
    renderMaxIcon();
  }

  function rgbToHex(raw) {
    const m = String(raw || "").match(/rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/i);
    if (!m) return "";
    const hex = n => Math.max(0, Math.min(255, Number(n) || 0)).toString(16).padStart(2, "0");
    return "#" + hex(m[1]) + hex(m[2]) + hex(m[3]);
  }

  function syncNativeTheme() {
    if (!document.body) return;
    const isDark = root.dataset.theme === "dark" || root.classList.contains("editor-layout");
    const bg = rgbToHex(getComputedStyle(document.body).backgroundColor) || (isDark ? "#16181c" : "#ffffff");
    const key = (isDark ? "1:" : "0:") + bg;
    if (key === lastThemeKey) return;
    lastThemeKey = key;
    sendAction("sync-theme", { dark: isDark, bg }).catch(() => {});
  }

  mountTitlebarControls();
  requestWindow("GET").catch(() => {});
  requestAnimationFrame(syncNativeTheme);

  const observer = new MutationObserver(() => requestAnimationFrame(syncNativeTheme));
  observer.observe(root, { attributes: true, attributeFilter: ["data-theme", "class"] });

  window.addEventListener("resize", () => {
    clearTimeout(resizeTimer);
    resizeTimer = setTimeout(() => { requestWindow("GET").catch(() => {}); }, 160);
  }, { passive: true });

  document.addEventListener("keydown", ev => {
    if (ev.key === "F11" && !ev.defaultPrevented) {
      ev.preventDefault();
      sendAction("toggle-fullscreen").catch(() => {});
    }
  });

  window.FQDesktopWindow = {
    isDesktop: true,
    isFullscreen: () => state.fullscreen,
    isMaximised: () => state.maximised,
    setFullscreen: on => sendAction(on ? "fullscreen" : "unfullscreen"),
    toggleFullscreen: () => sendAction("toggle-fullscreen"),
    toggleMaximise: () => sendAction("toggle-maximize"),
    minimise: () => sendAction("minimize"),
    close: () => sendAction("close"),
  };
})();
