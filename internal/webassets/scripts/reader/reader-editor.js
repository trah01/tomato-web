const vscDom = { syncers: [] };

function openVscTab(id) {
  if (id !== "reader" && !winPrefs.vscExtraTabs.includes(id)) winPrefs.vscExtraTabs.push(id);
  winPrefs.vscActiveTab = id;
  saveWinPrefs();
  syncEditorTheme();
}

function renderVscTabs() {
  if (!vscDom.tabsHost) return;
  const defs = [["reader", "json", "{}", "font_map.json"]];
  winPrefs.vscExtraTabs.forEach(id => defs.push(id === "go" ? ["go", "go", "GO", "server.go"] : ["notes", "md", "MD", "README.md"]));
  vscDom.tabsHost.replaceChildren(...defs.map(([id, cls, ext, name]) => winEl("button", {
    type: "button", class: "vsc-tab" + (winPrefs.vscActiveTab === id ? " is-active" : ""),
    onclick: () => { winPrefs.vscActiveTab = id; saveWinPrefs(); syncEditorTheme(); },
  }, [
    winEl("span", { class: "vsc-ext " + cls, text: ext }),
    winEl("span", { text: name }),
    winEl("span", {
      class: "vsc-tab-x", text: "×", title: id === "reader" ? "退出 VS Code 主题" : "关闭标签",
      onclick: (e) => {
        e.stopPropagation();
        if (id === "reader") {
          if (winPrefs.vscExtraTabs.length) { winPrefs.vscActiveTab = winPrefs.vscExtraTabs[0]; saveWinPrefs(); syncEditorTheme(); }
          else exitWindowTheme();
          return;
        }
        winPrefs.vscExtraTabs = winPrefs.vscExtraTabs.filter(t => t !== id);
        if (winPrefs.vscActiveTab === id) winPrefs.vscActiveTab = "reader";
        saveWinPrefs(); syncEditorTheme();
      },
    }),
  ])));
}

function renderEditorDecoy() {
  if (prefs.theme !== "editor") return;
  const stage = ensureDecoyStage();
  const tab = winPrefs.vscActiveTab;
  if (tab === "reader") { stage.classList.remove("is-active"); $("#reader").hidden = false; return; }
  $("#reader").hidden = true;
  stage.classList.add("is-active");
  if (tab === "go") { stage.replaceChildren(buildGoCodeView()); return; }
  const memos = loadWinMemos();
  stage.replaceChildren(winEl("div", {
    class: "vsc-notes-editor", contenteditable: "true", spellcheck: "false", "aria-label": "Markdown 调试备忘",
    text: memos["vsc-notes"] != null ? memos["vsc-notes"] : DEFAULT_VSC_NOTES,
    oninput: (e) => saveWinMemo("vsc-notes", e.currentTarget.textContent),
  }));
}

function runTerminalCommand(raw) {
  const cmd = String(raw || "").trim();
  if (!cmd || !vscDom.termLog) return;
  const log = (t) => { vscDom.termLog.appendChild(winEl("div", { text: t })); vscDom.termLog.scrollTop = vscDom.termLog.scrollHeight; };
  log(`$ ${cmd}`);
  if (cmd === "clear") vscDom.termLog.textContent = "";
  else if (cmd === "next" || cmd === "n") { gotoChapter(state.idx + 1); log("switched to next chapter buffer"); }
  else if (cmd === "prev" || cmd === "p") { gotoChapter(state.idx - 1); log("switched to previous chapter buffer"); }
  else if (cmd === "exit" || cmd === "q") exitWindowTheme();
  else if (cmd.startsWith("go test") || cmd === "test") {
    log("ok   github.com/local/fanqieweb/internal/webapp   0.184s");
    log("ok   github.com/local/fanqieweb/internal/fqsign   0.092s");
  } else if (cmd === "status") {
    const s = collectReaderStats();
    log(`buffer: ch_${String(s.chapterIndex).padStart(3, "0")}/${s.totalChapters}, lines=${s.lines}, chars=${s.chars}`);
  } else log("commands: go test ./... | status | next | prev | clear | exit");
}

function renderVscSidebar() {
  if (!vscDom.sideTree) return;
  const mode = winPrefs.vscSidebar;
  const kw = (vscDom.sideInput?.value || "").trim();
  vscDom.sideTree.textContent = "";
  if (!mode) return;
  vscDom.sideTitle.textContent = mode === "search" ? "搜索" : mode === "outline" ? "源代码管理 · 章节列表" : "资源管理器 · WORKSPACE";
  vscDom.sideInput.placeholder = mode === "search" ? "在当前章节查找词句 (回车跳转)…" : "筛选文件或章节…";

  if (mode === "search") {
    const hits = winRuntime.searchHits || [];
    if (!kw) vscDom.sideTree.appendChild(winEl("li", { class: "is-folder", text: "输入关键词并按回车高亮定位" }));
    else if (!hits.length) vscDom.sideTree.appendChild(winEl("li", { class: "is-folder", text: "未找到匹配段落" }));
    else hits.forEach((node, idx) => vscDom.sideTree.appendChild(winEl("li", {
      class: idx === winRuntime.searchIndex ? "is-active" : "",
      text: `${idx + 1}: ${(node.textContent || "").trim().slice(0, 34)}`,
      onclick: () => {
        winRuntime.searchHits[winRuntime.searchIndex]?.classList.remove("win-search-current");
        winRuntime.searchIndex = idx;
        node.classList.add("win-search-current");
        node.scrollIntoView({ behavior: "smooth", block: "center" });
        renderVscSidebar();
      },
    })));
    return;
  }

  const lower = kw.toLowerCase();
  if (mode === "explorer") {
    vscDom.sideTree.appendChild(winEl("li", { class: "is-folder", text: "WORKSPACE / DATA" }));
    [["reader", "json", "{}", "font_map.json"], ["go", "go", "GO", "server.go"], ["notes", "md", "MD", "README.md"]].forEach(([tab, cls, ext, name]) => {
      if (!lower || name.toLowerCase().includes(lower)) {
        vscDom.sideTree.appendChild(winEl("li", { class: winPrefs.vscActiveTab === tab ? "is-active" : "", onclick: () => openVscTab(tab) }, [
          winEl("span", { class: "vsc-ext " + cls, text: ext }), name,
        ]));
      }
    });
    vscDom.sideTree.appendChild(winEl("li", { class: "is-folder", text: "CHAPTER BUFFERS" }));
  }
  (state.chapters || []).forEach((ch, idx) => {
    const code = `ch_${String(idx + 1).padStart(3, "0")}.json`;
    const title = ch.title || code;
    if (lower && !title.toLowerCase().includes(lower) && !code.includes(lower)) return;
    vscDom.sideTree.appendChild(winEl("li", {
      class: winPrefs.vscActiveTab === "reader" && idx === state.idx ? "is-active" : "", title,
      onclick: () => { winPrefs.vscActiveTab = "reader"; saveWinPrefs(); renderEditorDecoy(); gotoChapter(idx); },
    }, [winEl("span", { class: "vsc-ext json", text: "{}" }), `${code}  ${title}`]));
  });
}

function renderMinimap() {
  if (!vscDom.mmBars) return;
  vscDom.mmBars.textContent = "";
  const nodes = [...document.querySelectorAll("#reader .chapter-block h2, #reader .chapter-block p")];
  const totalRows = Math.max(110, Math.min(190, nodes.length * 7));
  for (let i = 0; i < totalRows; i++) {
    const src = nodes.length ? (nodes[i % nodes.length].textContent || "") : "";
    const val = winEl("span", { class: "vsc-mm-v", style: `width:${4 + ((src.length * 5 + i * 11) % 8)}px` });
    vscDom.mmBars.appendChild(winEl("div", { class: "vsc-mm-row" }, [winEl("span", { class: "vsc-mm-k" }), val]));
  }
  syncMinimapSlider();
}

function syncMinimapSlider() {
  if (!vscDom.mmSlider || !vscDom.minimap) return;
  const sc = $("#scroll-area");
  const mmH = vscDom.minimap.clientHeight || 1;
  const total = Math.max(1, sc.scrollHeight);
  const sliderH = Math.max(26, Math.round(mmH * Math.min(1, sc.clientHeight / total)));
  const top = Math.round((sc.scrollTop / Math.max(1, total - sc.clientHeight)) * Math.max(0, mmH - sliderH));
  vscDom.mmSlider.style.height = `${sliderH}px`;
  vscDom.mmSlider.style.transform = `translateY(${Math.max(0, top)}px)`;
}

function openCommandPalette(prefill = "") {
  if (!vscDom.paletteMask) return;
  vscDom.paletteMask.classList.add("is-open");
  vscDom.paletteInput.value = prefill;
  renderPaletteItems();
  requestAnimationFrame(() => vscDom.paletteInput.focus());
}

function closeCommandPalette() { vscDom.paletteMask?.classList.remove("is-open"); }

function renderPaletteItems() {
  const raw = (vscDom.paletteInput.value || "").trim();
  const isCmd = raw.startsWith(">");
  const q = (isCmd ? raw.slice(1) : raw).trim().toLowerCase();
  const items = [];
  if (isCmd || !raw) {
    [
      ["> 打开 Go 源码掩护页 (server.go)", "Code", () => openVscTab("go")],
      ["> 打开调试备忘录 (README.md)", "Memo", () => openVscTab("notes")],
      ["> 返回正文阅读视图 (font_map.json)", "Read", () => openVscTab("reader")],
      ["> 打开完整章节目录弹窗", "TOC", () => openDrawer(true)],
      ["> 放大界面比例 (+15%)", "Zoom+", () => stepWindowZoom(15)],
      ["> 缩小界面比例 (-15%)", "Zoom-", () => stepWindowZoom(-15)],
      ["> 重置界面比例 (100%)", "100%", () => stepWindowZoom(0, 100)],
      ["> 退出 VS Code 主题", "Exit", exitWindowTheme],
    ].forEach(([label, hint, act]) => { if (!q || label.toLowerCase().includes(q)) items.push({ label, hint, act }); });
  }
  if (!isCmd) {
    (state.chapters || []).forEach((ch, idx) => {
      const label = `ch_${String(idx + 1).padStart(3, "0")}.json — ${ch.title || ""}`;
      if (!q || label.toLowerCase().includes(q)) items.push({ label, hint: `第 ${idx + 1} 章`, act: () => { openVscTab("reader"); gotoChapter(idx); } });
    });
  }
  vscDom.paletteActions = items.slice(0, 60);
  vscDom.paletteSel = 0;
  vscDom.paletteList.textContent = "";
  vscDom.paletteActions.forEach((it, idx) => vscDom.paletteList.appendChild(winEl("li", {
    class: idx === 0 ? "is-sel" : "", onclick: () => { closeCommandPalette(); it.act(); },
  }, [winEl("span", { text: it.label }), winEl("span", { style: "color:#858585", text: it.hint })])));
}

function updateVscStatus() {
  if (!vscDom.mounted) return;
  const s = collectReaderStats();
  document.documentElement.style.setProperty("--vsc-line-base", String(s.lineBase));
  vscDom.bcExt.textContent = (winPrefs.vscActiveTab === "go" ? "GO" : winPrefs.vscActiveTab === "notes" ? "MD" : "{}") + " ";
  vscDom.bcFile.textContent = winPrefs.vscActiveTab === "go" ? "server.go" : winPrefs.vscActiveTab === "notes" ? "README.md" : "font_map.json";
  vscDom.stPos.textContent = `行 ${s.activeLine}, 列 ${s.activeCol}`;
  vscDom.stLang.textContent = winPrefs.vscActiveTab === "go" ? "{ } Go" : winPrefs.vscActiveTab === "notes" ? "{ } Markdown" : "{ } JSON";
  if (vscDom.loginBtn) vscDom.loginBtn.textContent = accountState?.loggedIn && accountState.user?.name ? accountState.user.name : "登录";
}

function initEditorTheme() {
  const [chrome, footer, actBar, bcBar, minimap] = [".document-chrome", ".document-status-chrome", ".editor-activity", ".editor-breadcrumbs", ".editor-minimap"].map(s => document.querySelector(s));
  if (!chrome || !footer || !actBar || !bcBar || !minimap || vscDom.mounted) return;
  vscDom.mounted = true;
  vscDom.minimap = minimap;
  [actBar, bcBar, minimap].forEach(n => n.removeAttribute("aria-hidden"));

  const iconBtn = (title, iconFn, onclick, cls = "") => winEl("button", { type: "button", class: ("vsc-icon-btn " + cls).trim(), title, "aria-label": title, onclick }, [iconFn()]);
  const toggleSide = (m) => () => { winPrefs.vscSidebar = winPrefs.vscSidebar === m ? "" : m; saveWinPrefs(); syncEditorTheme(); };

  vscDom.btnLayLeft = iconBtn("切换主侧边栏", VSC_ICONS.layLeft, () => { winPrefs.vscSidebar = winPrefs.vscSidebar ? "" : "explorer"; saveWinPrefs(); syncEditorTheme(); });
  vscDom.btnLayPanel = iconBtn("切换终端面板", VSC_ICONS.layPanel, () => { winPrefs.vscPanelOpen = !winPrefs.vscPanelOpen; saveWinPrefs(); syncEditorTheme(); });
  vscDom.btnLayRight = iconBtn("切换缩略图", VSC_ICONS.layRight, () => { winPrefs.vscMinimap = !winPrefs.vscMinimap; saveWinPrefs(); syncEditorTheme(); });
  vscDom.loginBtn = winEl("button", { type: "button", class: "vsc-login-pill", text: "登录", onclick: () => openAccountPanel() });

  const titlebar = winEl("div", { class: "vsc-titlebar" }, [
    winEl("div", { class: "vsc-traffic" }, [
      winEl("button", { type: "button", class: "wps-dot close", title: "退出 VS Code 主题", "aria-label": "退出 VS Code 主题", onclick: exitWindowTheme }),
      winEl("button", { type: "button", class: "wps-dot min", title: "切换源码掩护页", "aria-label": "切换源码掩护页", onclick: () => openVscTab(winPrefs.vscActiveTab === "reader" ? "go" : "reader") }),
      winEl("button", { type: "button", class: "wps-dot max", title: "全屏阅读", "aria-label": "全屏阅读", onclick: () => fullscreenButton.click() }),
    ]),
    winEl("div", { class: "vsc-center-bar" }, [
      iconBtn("上一章", VSC_ICONS.arrowL, () => gotoChapter(state.idx - 1)),
      iconBtn("下一章", VSC_ICONS.arrowR, () => gotoChapter(state.idx + 1)),
      winEl("button", { type: "button", class: "vsc-search-bar", title: "快速跳转与命令面板 (Ctrl/Cmd+P)", onclick: () => openCommandPalette("") }, [
        winEl("span", { text: "搜索" }),
        winEl("span", { class: "vsc-search-right" }, [VSC_ICONS.copilotChat(), WPS_ICONS.chevDown(9)]),
      ]),
      vscDom.loginBtn,
    ]),
    winEl("div", { class: "vsc-title-right" }, [
      iconBtn("命令面板", VSC_ICONS.hexHalf, () => openCommandPalette(">"), "vsc-hide-sm"),
      winEl("span", { class: "vsc-vsep vsc-hide-sm" }),
      vscDom.btnLayLeft,
      iconBtn("切换版面宽度", VSC_ICONS.layGrid, () => { prefs.width = prefs.width === "auto" ? "900" : "auto"; savePrefs(); applyPrefs(); }, "vsc-hide-sm"),
      vscDom.btnLayPanel,
      vscDom.btnLayRight,
    ]),
  ]);

  vscDom.tabsHost = winEl("div", { class: "vsc-tabs", role: "tablist" });
  chrome.appendChild(winEl("div", { class: "vsc-shell" }, [titlebar, winEl("div", { class: "vsc-tabbar" }, [
    vscDom.tabsHost,
    winEl("div", { class: "vsc-tab-actions" }, [
      iconBtn("运行测试输出", VSC_ICONS.play, () => { winPrefs.vscPanelOpen = true; saveWinPrefs(); syncEditorTheme(); runTerminalCommand("go test ./..."); }),
      iconBtn("切换滚动/单章模式", VSC_ICONS.splitH, () => { prefs.mode = prefs.mode === "scroll" ? "chapter" : "scroll"; savePrefs(); applyPrefs(); renderCurrentChapter(); }),
      iconBtn("更多操作", VSC_ICONS.dots, () => openCommandPalette(">")),
    ]),
  ])]));

  const mkAct = (label, iconFn, onClick, isActive) => {
    const b = winEl("button", { type: "button", class: "vsc-act-btn", title: label, "aria-label": label, onclick: onClick }, [iconFn()]);
    if (isActive) vscDom.syncers.push(() => b.classList.toggle("is-active", Boolean(isActive())));
    return b;
  };
  actBar.replaceChildren(
    winEl("div", { class: "vsc-act-group" }, [
      mkAct("资源管理器", VSC_ICONS.actFiles, toggleSide("explorer"), () => winPrefs.vscSidebar === "explorer"),
      mkAct("查找章节词句", VSC_ICONS.actSearch, toggleSide("search"), () => winPrefs.vscSidebar === "search"),
      mkAct("章节列表", VSC_ICONS.actGit, toggleSide("outline"), () => winPrefs.vscSidebar === "outline"),
      mkAct("运行与终端", VSC_ICONS.actDebug, () => { winPrefs.vscPanelOpen = !winPrefs.vscPanelOpen; saveWinPrefs(); syncEditorTheme(); }, () => winPrefs.vscPanelOpen),
      mkAct("扩展与阅读设置", VSC_ICONS.actExt, toggleReaderSettings),
    ]),
    winEl("div", { class: "vsc-act-group" }, [
      mkAct("账号与书架", VSC_ICONS.actUser, () => openAccountPanel()),
      mkAct("设置", VSC_ICONS.actGear, toggleReaderSettings),
    ]),
  );

  vscDom.sideTitle = winEl("span", { text: "资源管理器" });
  vscDom.sideInput = winEl("input", {
    type: "search", class: "vsc-side-input",
    onkeydown: (e) => { if (e.key === "Enter" && winPrefs.vscSidebar === "search") { findInReader(vscDom.sideInput.value, e.shiftKey ? -1 : 1); renderVscSidebar(); } },
    oninput: () => { if (winPrefs.vscSidebar !== "search") renderVscSidebar(); },
  });
  vscDom.sideTree = winEl("ul", { class: "vsc-tree" });
  document.body.appendChild(winEl("aside", { class: "vsc-sidebar", "aria-label": "编辑器侧边栏" }, [
    winEl("div", { class: "vsc-side-head" }, [vscDom.sideTitle, winEl("button", { type: "button", class: "vsc-icon-btn", text: "×", onclick: () => { winPrefs.vscSidebar = ""; saveWinPrefs(); syncEditorTheme(); } })]),
    vscDom.sideInput, vscDom.sideTree,
  ]));

  vscDom.bcExt = winEl("span", { style: "color:#a0a0a0", text: "{} " });
  vscDom.bcFile = winEl("button", { type: "button", text: "font_map.json", onclick: () => openCommandPalette(">") });
  bcBar.replaceChildren(
    winEl("button", { type: "button", text: "workspace", onclick: toggleSide("explorer") }), " > ",
    winEl("button", { type: "button", text: "data", onclick: () => openDrawer(true) }), " > ",
    vscDom.bcExt, vscDom.bcFile, " > ", winEl("button", { type: "button", text: "...", onclick: () => openCommandPalette("") }),
  );

  vscDom.mmBars = winEl("div", { class: "vsc-mm-bars" });
  vscDom.mmSlider = winEl("div", { class: "vsc-mm-slider" });
  minimap.replaceChildren(vscDom.mmBars, vscDom.mmSlider);
  const jumpMinimap = (y) => {
    const r = minimap.getBoundingClientRect();
    const sc = $("#scroll-area");
    sc.scrollTop = Math.min(1, Math.max(0, (y - r.top) / Math.max(1, r.height))) * Math.max(0, sc.scrollHeight - sc.clientHeight);
  };
  minimap.addEventListener("pointerdown", (e) => {
    jumpMinimap(e.clientY);
    const move = (ev) => jumpMinimap(ev.clientY);
    const up = () => { window.removeEventListener("pointermove", move); window.removeEventListener("pointerup", up); };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  });

  vscDom.termLog = winEl("div", { class: "vsc-term-log" }, [winEl("div", { text: "tomato-web workspace ready — 输入 help 查看可用终端命令" })]);
  const termInput = winEl("input", {
    type: "text", class: "vsc-term-input", placeholder: "输入命令 (如 go test ./... / status / next / clear)…",
    onkeydown: (e) => { if (e.key === "Enter") { runTerminalCommand(e.target.value); e.target.value = ""; } },
  });
  document.body.appendChild(winEl("section", { class: "vsc-panel", "aria-label": "终端面板" }, [
    winEl("div", { class: "vsc-panel-head" }, [
      winEl("span", { class: "is-on", text: "终端" }), winEl("span", { text: "输出" }), winEl("span", { text: "问题 (0)" }),
      winEl("button", { type: "button", class: "vsc-icon-btn", style: "margin-left:auto", text: "×", onclick: () => { winPrefs.vscPanelOpen = false; saveWinPrefs(); syncEditorTheme(); } }),
    ]),
    vscDom.termLog, winEl("div", { class: "vsc-term-row" }, [winEl("span", { style: "color:#7da682", text: ">" }), termInput]),
  ]));

  vscDom.stPos = winEl("button", { type: "button", class: "vsc-st-btn", onclick: () => $("#scroll-area").scrollTo({ top: 0, behavior: "smooth" }) });
  vscDom.stLang = winEl("button", { type: "button", class: "vsc-st-btn vsc-hide-sm", onclick: () => openCommandPalette("") });
  footer.appendChild(winEl("div", { class: "vsc-statusbar" }, [
    winEl("div", { class: "vsc-st-left" }, [
      winEl("button", { type: "button", class: "vsc-st-btn", title: "章节目录", onclick: () => openDrawer(true) }, [VSC_ICONS.remote()]),
      winEl("button", { type: "button", class: "vsc-st-btn", title: "问题与终端面板", onclick: () => { winPrefs.vscPanelOpen = !winPrefs.vscPanelOpen; saveWinPrefs(); syncEditorTheme(); } }, [VSC_ICONS.errCircle(), "0", VSC_ICONS.warnTri(), "0"]),
    ]),
    winEl("div", { class: "vsc-st-right" }, [
      winEl("button", {
        type: "button", class: "vsc-st-zoom", title: "切换 4K 界面缩放比例 (Shift+点击重置 100%)",
        onclick: (e) => {
          if (e.shiftKey) { stepWindowZoom(0, 100); toast("界面比例已重置为 100%"); return; }
          const steps = [100, 125, 150, 175];
          const next = steps[(steps.indexOf(winPrefs.zoom) + 1) % steps.length] || 125;
          stepWindowZoom(0, next); toast(`界面比例：${next}%`);
        },
      }, [VSC_ICONS.zoomPlus()]),
      vscDom.stPos,
      winEl("button", { type: "button", class: "vsc-st-btn vsc-hide-sm", text: "空格: 4", onclick: toggleReaderSettings }),
      winEl("span", { class: "vsc-st-btn vsc-hide-sm", style: "cursor:default", text: "UTF-8" }),
      winEl("button", { type: "button", class: "vsc-st-btn vsc-hide-sm", text: "LF", onclick: () => { prefs.mode = prefs.mode === "scroll" ? "chapter" : "scroll"; savePrefs(); applyPrefs(); renderCurrentChapter(); } }),
      vscDom.stLang,
      winEl("button", { type: "button", class: "vsc-st-btn", onclick: () => { const s = collectReaderStats(); toast(`第 ${s.chapterIndex}/${s.totalChapters} 章 · ${s.chars.toLocaleString()} 字 · 缩放 ${winPrefs.zoom}%`); } }, [VSC_ICONS.bell()]),
    ]),
  ]));

  vscDom.paletteInput = winEl("input", {
    type: "text", placeholder: "输入章节名称跳转，或输入 > 查看命令…", oninput: renderPaletteItems,
    onkeydown: (e) => {
      const items = vscDom.paletteActions || [];
      if (e.key === "Escape") { e.preventDefault(); closeCommandPalette(); }
      else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && items.length) {
        e.preventDefault();
        vscDom.paletteSel = (vscDom.paletteSel + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
        [...vscDom.paletteList.children].forEach((li, i) => li.classList.toggle("is-sel", i === vscDom.paletteSel));
      } else if (e.key === "Enter" && items[vscDom.paletteSel]) {
        e.preventDefault(); const act = items[vscDom.paletteSel].act; closeCommandPalette(); act();
      }
    },
  });
  vscDom.paletteList = winEl("ul");
  vscDom.paletteMask = winEl("div", { class: "vsc-palette-mask", onclick: (e) => { if (e.target === vscDom.paletteMask) closeCommandPalette(); } }, [
    winEl("div", { class: "vsc-palette" }, [vscDom.paletteInput, vscDom.paletteList]),
  ]);
  document.body.appendChild(vscDom.paletteMask);

  $("#reader").addEventListener("click", (e) => {
    if (prefs.theme !== "editor") return;
    const line = e.target.closest(".chapter-block h2, .chapter-block p");
    if (!line) return;
    document.querySelector("#reader .vsc-active-line")?.classList.remove("vsc-active-line");
    line.classList.add("vsc-active-line");
    const all = [...document.querySelectorAll("#reader .chapter-block h2, #reader .chapter-block p")];
    winRuntime.activeLine = collectReaderStats().lineBase + Math.max(1, all.indexOf(line) + 1);
    winRuntime.activeCol = Math.max(1, Math.min(48, (window.getSelection()?.focusOffset || 0) + 1));
    updateVscStatus();
  });
  $("#scroll-area").addEventListener("scroll", () => { if (prefs.theme === "editor") syncMinimapSlider(); }, { passive: true });
  document.addEventListener("keydown", (e) => {
    if (prefs.theme === "editor" && (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "p") { e.preventDefault(); openCommandPalette(e.shiftKey ? ">" : ""); }
  });
}

function refreshEditorChapterView() {
  winRuntime.activeLine = 14; winRuntime.activeCol = 10;
  renderVscSidebar(); renderMinimap(); updateVscStatus();
}

function syncEditorTheme() {
  if (!vscDom.mounted) return;
  const rootEl = document.documentElement;
  rootEl.dataset.vscSidebarOpen = prefs.theme === "editor" && Boolean(winPrefs.vscSidebar) ? "1" : "0";
  rootEl.dataset.vscPanel = prefs.theme === "editor" && winPrefs.vscPanelOpen ? "1" : "0";
  rootEl.dataset.vscMinimap = winPrefs.vscMinimap ? "1" : "0";
  renderVscTabs();
  vscDom.syncers.forEach(fn => fn());
  vscDom.btnLayLeft?.classList.toggle("is-active", Boolean(winPrefs.vscSidebar));
  vscDom.btnLayPanel?.classList.toggle("is-active", winPrefs.vscPanelOpen);
  vscDom.btnLayRight?.classList.toggle("is-active", winPrefs.vscMinimap);
  if (!usesWindowTheme()) { document.querySelector("#win-decoy-stage")?.classList.remove("is-active"); $("#reader").hidden = false; }
  else if (prefs.theme === "editor") { renderEditorDecoy(); renderVscSidebar(); renderMinimap(); updateVscStatus(); }
}
