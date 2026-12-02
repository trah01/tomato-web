// 全站「关于与检查更新」模块，并处理桌面模式下的外部链接打开与 macOS 应用内更新。
(() => {
  let cachedInfo = null;
  let infoPromise = null;
  let checkResult = null;
  let checkError = "";
  let checking = false;
  let installStatus = null;
  let pollTimer = null;

  async function requestJSON(url, opts) {
    const resp = await fetch(url, opts);
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(data.error || data.detail || ("请求失败（" + resp.status + "）"));
    return data;
  }

  function fetchAppInfo() {
    if (cachedInfo) return Promise.resolve(cachedInfo);
    if (!infoPromise) {
      infoPromise = requestJSON("/api/app/info", {cache: "no-store"})
        .then(info => { cachedInfo = info; return info; })
        .catch(() => ({
          name: "番茄阅读器",
          version: "dev",
          repoUrl: "https://github.com/trah01/tomato-web",
          releasesUrl: "https://github.com/trah01/tomato-web/releases",
          desktop: false,
          canInAppUpdate: false
        }));
    }
    return infoPromise;
  }

  function openExternal(url) {
    if (!url) return;
    if (cachedInfo && cachedInfo.desktop) {
      requestJSON("/api/app/open-url", {
        method: "POST",
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify({url})
      }).catch(() => window.open(url, "_blank", "noopener"));
      return;
    }
    window.open(url, "_blank", "noopener");
  }

  // 桌面端接管外部链接与同源 _blank 链接，避免 WebView 弹出异常空白窗口。
  fetchAppInfo().then(info => {
    if (!info || !info.desktop) return;
    document.addEventListener("click", ev => {
      const a = ev.target && ev.target.closest ? ev.target.closest("a[href]") : null;
      if (!a) return;
      let targetURL;
      try { targetURL = new URL(a.getAttribute("href"), location.href); } catch { return; }
      const isHTTP = targetURL.protocol === "http:" || targetURL.protocol === "https:";
      if (!isHTTP) return;
      if (targetURL.origin !== location.origin) {
        ev.preventDefault();
        openExternal(targetURL.href);
        return;
      }
      if (a.getAttribute("target") === "_blank") {
        ev.preventDefault();
        location.assign(targetURL.pathname + targetURL.search + targetURL.hash);
      }
    });
  });

  function formatBytes(n) {
    if (!n || n <= 0) return "";
    if (n < 1024 * 1024) return Math.round(n / 1024) + " KB";
    return (n / (1024 * 1024)).toFixed(1) + " MB";
  }

  function stopPolling() {
    if (pollTimer) {
      clearInterval(pollTimer);
      pollTimer = null;
    }
  }

  function buildSection(info, rerender) {
    cachedInfo = info || cachedInfo;
    const sec = el("section", {class: "set-sec"});
    const modeText = info && info.desktop ? "桌面版" : "网页版";
    const archText = info && info.os && info.arch ? `${info.os}/${info.arch}` : "";
    const versionBadge = [info && info.version ? info.version : "dev", modeText, archText].filter(Boolean).join(" · ");

    sec.append(el("h3", {}, [
      document.createTextNode("关于与更新"),
      el("span", {class: "set-state", text: versionBadge})
    ]));

    const repoURL = (info && info.repoUrl) || "https://github.com/trah01/tomato-web";
    const releasesURL = (info && info.releasesUrl) || (repoURL + "/releases");

    const repoLink = el("a", {class: "set-link", href: repoURL, target: "_blank", rel: "noopener", text: repoURL.replace(/^https?:\/\//, "")});
    repoLink.onclick = e => { e.preventDefault(); openExternal(repoURL); };
    const relLink = el("a", {class: "set-link", href: releasesURL, target: "_blank", rel: "noopener", text: "GitHub Releases"});
    relLink.onclick = e => { e.preventDefault(); openExternal(releasesURL); };

    sec.append(el("p", {class: "set-desc"}, [
      document.createTextNode("项目地址："), repoLink,
      document.createTextNode(" · 发布页面："), relLink
    ]));

    const row = el("div", {class: "set-row"});
    const checkBtn = el("button", {type: "button", text: checking ? "检查中…" : "检查更新"});
    const busyInstalling = installStatus && ["checking", "downloading", "verifying", "extracting", "installing", "restarting"].includes(installStatus.state);
    checkBtn.disabled = checking || busyInstalling;
    checkBtn.onclick = async () => {
      checking = true;
      checkError = "";
      rerender();
      try {
        checkResult = await requestJSON("/api/app/update/check", {cache: "no-store"});
      } catch (err) {
        checkError = err.message || "检查更新失败";
      } finally {
        checking = false;
        rerender();
      }
    };
    row.append(checkBtn);

    if (checkResult && (checkResult.hasUpdate || (checkResult.isDev && checkResult.latestVersion))) {
      if (checkResult.canInAppUpdate) {
        const updateBtn = el("button", {
          type: "button",
          class: "set-btn-primary",
          text: busyInstalling ? "更新中…" : ("下载并重启更新 " + checkResult.latestVersion)
        });
        updateBtn.disabled = busyInstalling;
        updateBtn.onclick = async () => {
          try {
            const res = await requestJSON("/api/app/update/install", {method: "POST"});
            installStatus = res.status || {state: "checking", message: "正在准备更新…"};
            rerender();
            stopPolling();
            pollTimer = setInterval(async () => {
              try {
                installStatus = await requestJSON("/api/app/update/status", {cache: "no-store"});
                if (installStatus.state === "error" || installStatus.state === "idle") stopPolling();
                rerender();
              } catch {
                stopPolling();
              }
            }, 400);
          } catch (err) {
            installStatus = {state: "error", error: err.message || "启动更新失败"};
            rerender();
          }
        };
        row.append(updateBtn);
      } else {
        const dlURL = checkResult.assetUrl || checkResult.releaseUrl || releasesURL;
        const dlBtn = el("button", {
          type: "button",
          class: "set-btn-primary",
          text: checkResult.assetUrl ? ("下载 " + checkResult.latestVersion) : "前往 Release 页面"
        });
        dlBtn.onclick = () => openExternal(dlURL);
        row.append(dlBtn);
      }

      if (checkResult.releaseUrl) {
        const pageBtn = el("button", {type: "button", text: "查看发布说明"});
        pageBtn.onclick = () => openExternal(checkResult.releaseUrl);
        row.append(pageBtn);
      }
    }

    sec.append(row);

    if (checkError) {
      sec.append(el("p", {class: "set-msg err", text: checkError}));
    } else if (checkResult) {
      if (checkResult.noRelease) {
        sec.append(el("p", {class: "set-msg", text: checkResult.message || "当前仓库尚未发布正式版本"}));
      } else if (checkResult.hasUpdate) {
        const sizeLabel = checkResult.assetSize ? `（${formatBytes(checkResult.assetSize)}）` : "";
        sec.append(el("p", {class: "set-msg", text: `发现新版本 ${checkResult.latestVersion}${sizeLabel}`}));
      } else if (checkResult.isDev && checkResult.latestVersion) {
        sec.append(el("p", {class: "set-msg", text: `当前为开发构建，最新正式版本为 ${checkResult.latestVersion}`}));
      } else {
        sec.append(el("p", {class: "set-msg", text: `当前已是最新版本（${checkResult.currentVersion}）`}));
      }

      if (info && info.desktop && info.os === "darwin" && info.bundleReason && !checkResult.canInAppUpdate && checkResult.hasUpdate) {
        sec.append(el("p", {class: "set-desc", text: info.bundleReason}));
      }

      if (checkResult.releaseNotes && (checkResult.hasUpdate || checkResult.isDev)) {
        sec.append(el("pre", {class: "set-notes", text: checkResult.releaseNotes}));
      }
    }

    if (installStatus && installStatus.state && installStatus.state !== "idle") {
      if (installStatus.state === "error") {
        sec.append(el("p", {class: "set-msg err", text: installStatus.error || installStatus.message || "更新失败"}));
      } else {
        const pct = typeof installStatus.percent === "number" ? installStatus.percent : 0;
        const bar = el("div", {class: "set-progress", role: "progressbar", "aria-valuemin": "0", "aria-valuemax": "100", "aria-valuenow": String(pct)}, [
          el("div", {class: "set-progress-bar", style: `width:${Math.max(4, Math.min(100, pct))}%`})
        ]);
        const detail = installStatus.state === "downloading" && installStatus.total > 0
          ? `${installStatus.message} ${pct}%（${formatBytes(installStatus.downloaded)} / ${formatBytes(installStatus.total)}）`
          : (installStatus.message || "正在更新…");
        sec.append(bar, el("p", {class: "set-msg", text: detail}));
      }
    }

    return sec;
  }

  window.FQSettingsAbout = {
    fetchAppInfo,
    buildSection,
    stopPolling
  };
})();
