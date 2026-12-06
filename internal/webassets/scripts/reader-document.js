const wpsDom = { syncers: [] };

function renderWpsDecoy() {
  const stage = ensureDecoyStage();
  if (prefs.theme !== "document") return;
  const tab = winPrefs.wpsDocTab;
  if (tab === "reader") {
    stage.classList.remove("is-active");
    $("#reader").hidden = false;
    return;
  }
  $("#reader").hidden = true;
  stage.classList.add("is-active");
  const key = tab === "report" ? "wps-report" : "wps-memo";
  const fallback = tab === "report" ? DEFAULT_WPS_REPORT : "文字文稿2\n\n在此输入临时笔记，内容会自动保存在当前浏览器…";
  const memos = loadWinMemos();
  stage.replaceChildren(winEl("article", {
    class: "win-decoy-paper", contenteditable: "true", spellcheck: "false", "aria-label": "文稿编辑区",
    text: memos[key] != null ? memos[key] : fallback,
    oninput: (e) => saveWinMemo(key, e.currentTarget.textContent),
  }));
}

function highlightReaderSelection() {
  const sel = window.getSelection();
  if (sel && !sel.isCollapsed && $("#reader").contains(sel.anchorNode)) {
    const range = sel.getRangeAt(0);
    if (range.startContainer === range.endContainer && range.startContainer.nodeType === 3) {
      range.surroundContents(winEl("mark", { class: "wps-user-mark" }));
      sel.removeAllRanges();
      toast("已添加高亮标记");
      return;
    }
  }
  const marks = document.querySelectorAll("#reader mark.wps-user-mark");
  if (marks.length) {
    marks.forEach(m => m.replaceWith(document.createTextNode(m.textContent || "")));
    toast("已清除本章高亮标记");
  } else toast("请先在正文中拖选一段文字，再点击荧光笔");
}

function renderWpsDocTabs() {
  if (!wpsDom.docTabsHost) return;
  const defs = [["reader", "文字文稿1"]];
  winPrefs.wpsExtraTabs.forEach(id => defs.push([id, id === "report" ? "项目周报_整理" : "文字文稿2"]));
  const nodes = defs.map(([id, label]) => {
    const closeEl = winEl("span", {
      class: "wps-tab-x", text: "×", title: id === "reader" ? "退出文档主题" : "关闭标签",
      onclick: (e) => {
        e.stopPropagation();
        if (id === "reader") {
          if (winPrefs.wpsExtraTabs.length) { winPrefs.wpsDocTab = winPrefs.wpsExtraTabs[0]; saveWinPrefs(); syncDocumentTheme(); }
          else exitWindowTheme();
          return;
        }
        winPrefs.wpsExtraTabs = winPrefs.wpsExtraTabs.filter(t => t !== id);
        if (winPrefs.wpsDocTab === id) winPrefs.wpsDocTab = "reader";
        saveWinPrefs(); syncDocumentTheme();
      },
    });
    return winEl("button", {
      type: "button", class: "wps-doc-tab" + (winPrefs.wpsDocTab === id ? " is-active" : ""),
      onclick: () => { winPrefs.wpsDocTab = id; saveWinPrefs(); syncDocumentTheme(); },
    }, [WPS_ICONS.docBadgeW(), winEl("span", { class: "wps-doc-tab-text", text: label }), closeEl]);
  });
  nodes.push(
    winEl("button", {
      type: "button", class: "wps-icon-plain", title: "新建文稿标签", "aria-label": "新建文稿标签", text: "+",
      onclick: () => {
        const next = !winPrefs.wpsExtraTabs.includes("memo") ? "memo" : (!winPrefs.wpsExtraTabs.includes("report") ? "report" : "memo");
        if (!winPrefs.wpsExtraTabs.includes(next)) winPrefs.wpsExtraTabs.push(next);
        winPrefs.wpsDocTab = next; saveWinPrefs(); syncDocumentTheme();
      },
    }),
    winEl("button", { type: "button", class: "wps-icon-plain", title: "切换章节目录", "aria-label": "切换章节目录", onclick: () => openDrawer(true) }, [WPS_ICONS.chevDown(10)]),
  );
  wpsDom.docTabsHost.replaceChildren(...nodes);
}

function renderWpsOutline() {
  if (!wpsDom.navList) return;
  const kw = (wpsDom.navFilter?.value || "").trim().toLowerCase();
  wpsDom.navList.textContent = "";
  const chapters = state.chapters || [];
  if (!chapters.length) { wpsDom.navList.appendChild(winEl("li", { text: "尚未加载书籍章节" })); return; }
  chapters.forEach((ch, idx) => {
    const title = ch.title || `第 ${idx + 1} 章`;
    if (kw && !title.toLowerCase().includes(kw)) return;
    wpsDom.navList.appendChild(winEl("li", {
      class: idx === state.idx ? "is-active" : "", title, text: `${idx + 1}. ${title}`,
      onclick: () => { winPrefs.wpsDocTab = "reader"; saveWinPrefs(); renderWpsDecoy(); gotoChapter(idx); },
    }));
  });
}

function mountWpsChrome() {
  const chrome = document.querySelector(".document-chrome");
  const footer = document.querySelector(".document-status-chrome");
  if (!chrome || !footer || wpsDom.mounted) return;
  wpsDom.mounted = true;

  const fileMenu = winEl("div", { class: "wps-file-menu", hidden: true }, [
    winEl("button", { type: "button", text: "打开章节目录", onclick: () => { fileMenu.hidden = true; openDrawer(true); } }),
    winEl("button", { type: "button", text: "新建工作周报掩护标签", onclick: () => {
      fileMenu.hidden = true;
      if (!winPrefs.wpsExtraTabs.includes("report")) winPrefs.wpsExtraTabs.push("report");
      winPrefs.wpsDocTab = "report"; saveWinPrefs(); syncDocumentTheme();
    } }),
    winEl("button", { type: "button", text: "阅读设置", onclick: (e) => { fileMenu.hidden = true; toggleReaderSettings(e); } }),
    winEl("div", { class: "wps-menu-sep" }),
    winEl("button", { type: "button", text: "返回书城首页", onclick: () => { location.href = "/"; } }),
    winEl("button", { type: "button", text: "退出文档主题", onclick: () => { fileMenu.hidden = true; exitWindowTheme(); } }),
  ]);
  document.addEventListener("click", (e) => {
    if (!fileMenu.hidden && !e.target.closest(".wps-file-menu, .wps-file-trigger")) fileMenu.hidden = true;
  });

  wpsDom.docTabsHost = winEl("div", { class: "wps-doc-tabs", role: "tablist" });
  const titlebar = winEl("div", { class: "wps-titlebar" }, [
    winEl("div", { class: "wps-traffic" }, [
      winEl("button", { type: "button", class: "wps-dot close", title: "退出文档主题", "aria-label": "退出文档主题", onclick: exitWindowTheme }),
      winEl("button", { type: "button", class: "wps-dot min", title: "切换掩护文稿", "aria-label": "切换掩护文稿", onclick: () => {
        if (!winPrefs.wpsExtraTabs.includes("report")) winPrefs.wpsExtraTabs.push("report");
        winPrefs.wpsDocTab = winPrefs.wpsDocTab === "reader" ? "report" : "reader"; saveWinPrefs(); syncDocumentTheme();
      } }),
      winEl("button", { type: "button", class: "wps-dot max", title: "全屏阅读", "aria-label": "全屏阅读", onclick: () => fullscreenButton.click() }),
    ]),
    winEl("button", { type: "button", class: "wps-brand wps-file-trigger", onclick: () => { fileMenu.hidden = !fileMenu.hidden; } }, [WPS_ICONS.brandW(), "WPS Office"]),
    wpsDom.docTabsHost,
    winEl("div", { class: "wps-win-right" }, [
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", title: "章节目录", onclick: () => openDrawer(true) }, [WPS_ICONS.multiWin()]),
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", title: "阅读设置", onclick: toggleReaderSettings }, [WPS_ICONS.cube()]),
      winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", title: "站点设置", onclick: () => $("#btn-settings")?.click() }, [WPS_ICONS.vipHex()]),
      winEl("button", { type: "button", class: "wps-avatar", title: "番茄账号登录", "aria-label": "番茄账号登录", onclick: () => openAccountPanel() }),
    ]),
  ]);

  const cats = [["home", "开始"], ["insert", "插入"], ["page", "页面"], ["ref", "引用"], ["review", "审阅"], ["view", "视图"], ["tools", "工具"], ["vip", "会员专享"], ["paper", "论文助手"]];
  const catNodes = cats.map(([id, label]) => {
    const b = winEl("button", {
      type: "button", class: "wps-cat-tab", text: label,
      onclick: () => {
        if (id === "home" || id === "page" || id === "view") { winPrefs.wpsRibbonTab = id; saveWinPrefs(); syncDocumentTheme(); }
        else if (id === "review") { const s = collectReaderStats(); toast(`字数统计：${s.chars.toLocaleString()} 字 · 第 ${s.chapterIndex}/${s.totalChapters} 章`); }
        else { winPrefs.wpsRibbonTab = "home"; saveWinPrefs(); syncDocumentTheme(); }
      },
    });
    wpsDom.syncers.push(() => b.classList.toggle("is-active", winPrefs.wpsRibbonTab === id));
    return b;
  });

  const runFind = (step) => {
    const r = findInReader(wpsDom.findInput.value, step);
    wpsDom.findCount.textContent = r.total ? `${r.current}/${r.total}` : (wpsDom.findInput.value.trim() ? "0/0" : "");
  };
  wpsDom.findInput = winEl("input", {
    type: "search", placeholder: "调整段落布局", "aria-label": "查找正文词句",
    onkeydown: (e) => { if (e.key === "Enter") runFind(e.shiftKey ? -1 : 1); },
    oninput: () => { if (!wpsDom.findInput.value.trim()) { clearReaderSearch(); wpsDom.findCount.textContent = ""; } },
  });
  wpsDom.findCount = winEl("span", { class: "wps-find-count" });
  wpsDom.cloudLabel = winEl("span", { text: "未上云" });

  const menubar = winEl("div", { class: "wps-menubar" }, [
    winEl("div", { class: "wps-qat" }, [
      winEl("button", { type: "button", class: "wps-icon-plain wps-file-trigger", onclick: () => { fileMenu.hidden = !fileMenu.hidden; } }, [WPS_ICONS.menuLines(), "文件"]),
      winEl("span", { class: "wps-vdiv" }),
      winEl("button", { type: "button", class: "wps-icon-plain", title: "保存阅读进度", onclick: () => { saveLastChapter(); toast("阅读进度已保存"); } }, [WPS_ICONS.save()]),
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", title: "章节目录", onclick: () => openDrawer(true) }, [WPS_ICONS.pdfLoop()]),
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", title: "打印视图", onclick: () => window.print() }, [WPS_ICONS.print()]),
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", title: "护眼纸张预览", onclick: () => {
        winPrefs.wpsPaper = winPrefs.wpsPaper === "warm" ? "white" : "warm"; saveWinPrefs(); syncDocumentTheme();
      } }, [WPS_ICONS.preview()]),
      winEl("button", { type: "button", class: "wps-icon-plain is-muted", title: "上一章", onclick: () => gotoChapter(state.idx - 1) }, [WPS_ICONS.undo()]),
      winEl("button", { type: "button", class: "wps-icon-plain is-muted", title: "下一章", onclick: () => gotoChapter(state.idx + 1) }, [WPS_ICONS.redo()]),
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", onclick: toggleReaderSettings }, [WPS_ICONS.chevDown(9)]),
      winEl("span", { class: "wps-vdiv" }),
    ]),
    winEl("div", { class: "wps-cat-center" }, [
      ...catNodes,
      winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", onclick: () => openDrawer(true) }, [WPS_ICONS.aiMark(), "WPS AI"]),
      winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("label", { class: "wps-search-box" }, [WPS_ICONS.search(13), wpsDom.findInput, wpsDom.findCount]),
    ]),
    winEl("div", { class: "wps-menu-right" }, [
      winEl("button", { type: "button", class: "wps-icon-plain wps-hide-sm", onclick: () => openAccountPanel() }, [WPS_ICONS.cloudUp(), wpsDom.cloudLabel]),
      winEl("button", {
        type: "button", class: "wps-share-btn wps-hide-sm",
        onclick: async () => { try { await navigator.clipboard.writeText(location.href); toast("已复制当前阅读链接"); } catch { toast(location.pathname + location.search); } },
      }, [WPS_ICONS.share(), "分享"]),
    ]),
    fileMenu,
  ]);

  wpsDom.ribbonPanes = buildWpsRibbonPanes(wpsDom);
  chrome.appendChild(winEl("div", { class: "wps-shell" }, [titlebar, menubar, winEl("div", { class: "wps-ribbon" }, wpsDom.ribbonPanes)]));

  const ticks = Array.from({ length: 10 }, (_, k) => winEl("span", { text: String(2 + k * 4) }));
  document.body.appendChild(winEl("div", { class: "wps-ruler-bar", "aria-hidden": "true" }, [winEl("div", { class: "wps-ruler-track" }, ticks)]));

  wpsDom.navFilter = winEl("input", { type: "search", class: "wps-nav-filter", placeholder: "筛选章节标题…", oninput: renderWpsOutline });
  wpsDom.navList = winEl("ul", { class: "wps-nav-list" });
  document.body.appendChild(winEl("aside", { class: "wps-nav-pane", "aria-label": "章节导航窗格" }, [
    winEl("div", { class: "wps-nav-head" }, ["章节目录", winEl("button", { type: "button", class: "wps-status-btn", text: "×", onclick: () => { winPrefs.wpsNavOpen = false; saveWinPrefs(); syncDocumentTheme(); } })]),
    wpsDom.navFilter, wpsDom.navList,
  ]));

  wpsDom.stPage = winEl("button", { type: "button", class: "wps-status-btn", title: "打开目录", onclick: () => openDrawer(true) });
  wpsDom.stWords = winEl("span", { text: "字数: 0" });
  wpsDom.zoomRange = winEl("input", { type: "range", class: "wps-zoom-range", min: "70", max: "200", step: "5", "aria-label": "缩放比例", oninput: (e) => stepWindowZoom(0, Number(e.target.value)) });
  wpsDom.zoomVal = winEl("button", { type: "button", class: "wps-status-btn", title: "重置为 100%", onclick: () => stepWindowZoom(0, 100) });

  const viewNavBtn = winEl("button", { type: "button", class: "wps-status-btn", title: "导航窗格", onclick: () => { winPrefs.wpsNavOpen = !winPrefs.wpsNavOpen; saveWinPrefs(); syncDocumentTheme(); } }, [WPS_ICONS.stOutline()]);
  wpsDom.syncers.push(() => viewNavBtn.classList.toggle("is-active", winPrefs.wpsNavOpen));

  footer.appendChild(winEl("div", { class: "wps-statusbar" }, [
    winEl("div", { class: "wps-status-left" }, [
      wpsDom.stPage, winEl("span", { class: "wps-vdiv" }),
      wpsDom.stWords, winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("span", { class: "wps-hide-sm", text: "拼写检查: 打开 ▾" }), winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("span", { class: "wps-hide-sm", text: "AI 校对" }), winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("span", { class: "wps-status-btn wps-hide-sm", style: "cursor:default" }, [WPS_ICONS.greenDot(), "本地备份开"]),
    ]),
    winEl("div", { class: "wps-status-right" }, [
      winEl("button", { type: "button", class: "wps-status-btn", title: "切换护眼/夜间", onclick: () => $("#rail-theme").click() }, [WPS_ICONS.eye()]),
      winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("button", { type: "button", class: "wps-status-btn is-active wps-hide-sm", title: "页面视图", onclick: () => { winPrefs.wpsDocTab = "reader"; saveWinPrefs(); syncDocumentTheme(); } }, [WPS_ICONS.stPage()]),
      viewNavBtn,
      winEl("button", { type: "button", class: "wps-status-btn wps-hide-sm", title: "切换页宽", onclick: () => { prefs.width = prefs.width === "auto" ? "1000" : "auto"; savePrefs(); applyPrefs(); } }, [WPS_ICONS.stGlobe()]),
      winEl("button", { type: "button", class: "wps-status-btn wps-hide-sm", title: "切换便签编辑页", onclick: () => {
        if (!winPrefs.wpsExtraTabs.includes("memo")) winPrefs.wpsExtraTabs.push("memo");
        winPrefs.wpsDocTab = winPrefs.wpsDocTab === "memo" ? "reader" : "memo"; saveWinPrefs(); syncDocumentTheme();
      } }, [WPS_ICONS.stPen()]),
      winEl("span", { class: "wps-vdiv wps-hide-sm" }),
      winEl("button", { type: "button", class: "wps-status-btn wps-hide-sm", title: "适配 100%", onclick: () => stepWindowZoom(0, 100) }, [WPS_ICONS.fitBox()]),
      wpsDom.zoomVal,
      winEl("button", { type: "button", class: "wps-status-btn", text: "−", onclick: () => stepWindowZoom(-10) }),
      wpsDom.zoomRange,
      winEl("button", { type: "button", class: "wps-status-btn", text: "+", onclick: () => stepWindowZoom(10) }),
      winEl("button", { type: "button", class: "wps-status-btn", title: "全屏阅读", onclick: () => fullscreenButton.click() }, [WPS_ICONS.expand()]),
    ]),
  ]));
}

function updateWpsStats() {
  if (!wpsDom.mounted) return;
  const s = collectReaderStats();
  wpsDom.stPage.textContent = s.totalChapters ? `页面: ${s.chapterIndex}/${s.totalChapters}` : "页面: 1/1";
  wpsDom.stWords.textContent = `字数: ${s.chars.toLocaleString()}`;
  if (wpsDom.cloudLabel) wpsDom.cloudLabel.textContent = accountState?.loggedIn ? "已上云" : "未上云";
}

function initDocumentTheme() {
  loadWinPrefs();
  applyWindowScale();
  window.addEventListener("resize", applyWindowScale, { passive: true });
  onWindowThemeUpdate(() => {
    syncDocumentTheme();
    if (typeof syncEditorTheme === "function") syncEditorTheme();
  });
  $$("[data-window-theme]").forEach(button => {
    button.onclick = () => {
      const theme = button.dataset.windowTheme;
      if (prefs.theme === theme) { exitWindowTheme(); return; }
      if (!usesWindowTheme()) prefs.previousReadingTheme = prefs.theme;
      prefs.theme = theme;
      $("#settings").classList.remove("show");
      savePrefs(); applyPrefs();
    };
  });
  $("#doc-exit").onclick = exitWindowTheme;
  $("#doc-toc").onclick = () => openDrawer(true);
  $("#doc-theme").onclick = () => $("#rail-theme").click();
  $("#doc-fullscreen").onclick = () => { $("#settings").classList.remove("show"); fullscreenButton.click(); };
  $("#doc-settings").onclick = toggleReaderSettings;
  $("#doc-fullscreen").hidden = fullscreenButton.hidden;

  mountWpsChrome();
  if (typeof initEditorTheme === "function") initEditorTheme();
}

function syncDocumentTheme() {
  applyWindowScale();
  $$("[data-window-theme]").forEach(button => {
    const active = prefs.theme === button.dataset.windowTheme;
    button.classList.toggle("sel", active);
    button.setAttribute("aria-pressed", String(active));
  });
  const editor = prefs.theme === "editor";
  $("#doc-exit").textContent = editor ? "退出 VS Code 主题" : "退出文档主题";
  $("#doc-theme").hidden = editor;
  $("#doc-theme").textContent = prefs.darkMode ? "日间" : "夜间";

  const rootEl = document.documentElement;
  const root = rootEl.style;
  const width = prefs.width === "auto" ? "" : prefs.width + "px";
  root.setProperty("--document-width", width || "calc(920px * var(--win-scale, 1))");
  root.setProperty("--editor-content-width", width || "none");
  root.setProperty("--wps-align", winPrefs.wpsAlign);
  root.setProperty("--wps-weight", winPrefs.wpsBold ? "600" : "400");
  root.setProperty("--wps-style", winPrefs.wpsItalic ? "italic" : "normal");
  root.setProperty("--wps-decor", winPrefs.wpsUnderline ? "underline" : "none");

  rootEl.dataset.wpsNav = winPrefs.wpsNavOpen ? "1" : "0";
  rootEl.dataset.wpsRuler = winPrefs.wpsRuler ? "1" : "0";
  rootEl.dataset.wpsMargin = winPrefs.wpsMargin;
  rootEl.dataset.wpsPaper = winPrefs.wpsPaper;

  if (wpsDom.mounted) {
    renderWpsDocTabs();
    wpsDom.syncers.forEach(fn => fn());
    wpsDom.ribbonPanes?.forEach(p => { p.hidden = p.dataset.pane !== winPrefs.wpsRibbonTab; });
    if (wpsDom.fontSel && prefs.font !== "custom") wpsDom.fontSel.value = prefs.font;
    if (wpsDom.sizeSel) wpsDom.sizeSel.value = String([14, 16, 18, 20, 22, 26].reduce((a, b) => Math.abs(b - prefs.fs) < Math.abs(a - prefs.fs) ? b : a));
    wpsDom.zoomRange.value = String(winPrefs.zoom);
    wpsDom.zoomVal.textContent = `${winPrefs.zoom}% ▾`;
    renderWpsDecoy(); renderWpsOutline(); updateWpsStats();
  }
  if (typeof syncEditorTheme === "function") syncEditorTheme();
}

function notifyWindowThemeChapterChange() {
  clearReaderSearch();
  if (wpsDom.findCount) wpsDom.findCount.textContent = "";
  renderWpsOutline();
  updateWpsStats();
  if (typeof refreshEditorChapterView === "function") refreshEditorChapterView();
}
