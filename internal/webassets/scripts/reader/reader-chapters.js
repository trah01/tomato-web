// 阅读器目录弹层、书籍与章节拉取渲染、顺读预取、滚动进度与快捷键交互。
let tocReversed = false;

function openDrawer(open) {
  $("#drawer").classList.toggle("open", open);
  $("#drawer-mask").classList.toggle("show", open);
  if (open) scrollTocToActive();
}

function scrollTocToActive() {
  const active = $("#toc li.active");
  if (active) requestAnimationFrame(() => active.scrollIntoView({ block: "center" }));
}

$("#rail-toc").onclick = () => openDrawer(true);
$("#btn-drawer-close").onclick = () => openDrawer(false);
$("#drawer-mask").onclick = () => openDrawer(false);
$("#btn-reverse").onclick = () => {
  tocReversed = !tocReversed;
  $("#btn-reverse").classList.toggle("on", tocReversed);
  renderToc();
  scrollTocToActive();
};

document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape" || e.defaultPrevented) return;
  if ($("#drawer").classList.contains("open") ||
      $("#settings").classList.contains("show") ||
      $("#acct-panel").classList.contains("show")) {
    openDrawer(false);
    $("#settings").classList.remove("show");
    closeAccountPanel();
    return;
  }
  if (isReaderFullscreen()) {
    e.preventDefault();
    fullscreenButton.click();
    return;
  }
  setBar(true);
});

/* ---------- 滚动监听（阅读进度与自动续读） ---------- */
let scrollFrame = 0;
scrollArea.addEventListener("scroll", () => {
  if (prefs.mode !== "scroll" || scrollFrame) return;
  scrollFrame = requestAnimationFrame(() => {
    scrollFrame = 0;
    if (prefs.mode !== "scroll" || !state.blocks.length) return;
    const readingLine = scrollArea.getBoundingClientRect().top + Math.min(120, scrollArea.clientHeight * 0.25);
    let left = 0, right = state.blocks.length - 1;
    while (left < right) {
      const mid = Math.ceil((left + right) / 2);
      if (state.blocks[mid].getBoundingClientRect().top <= readingLine) left = mid;
      else right = mid - 1;
    }
    const i = Number(state.blocks[left].dataset.i);
    if (i !== state.idx) recordChapter(i);
    if (state.autoNext && scrollArea.scrollHeight - scrollArea.scrollTop - scrollArea.clientHeight < 1400) {
      loadNextIntoScroll();
    }
  });
}, { passive: true });

/* ---------- 书籍目录与地址同步 ---------- */
async function loadBook(bookId, chapterId = "", forceJump = false) {
  state.bookId = bookId;
  refreshShelfButton();
  state.bookName = "";
  const version = ++state.renderVersion;
  state.idx = -1;
  state.chapters = [];
  state.blocks = [];
  updateReaderHeading();
  $("#chapter-progress").hidden = true;
  $("#chapter-progress").textContent = "";
  showLoading($("#reader"), "加载目录中…");
  updateReaderURL(chapterId);
  $("#book-meta").textContent = "加载目录中…";
  $("#toc").textContent = "";
  try {
    const j = await api("/api/book/" + encodeURIComponent(bookId));
    if (version !== state.renderVersion) return;
    state.chapters = j.chapters || [];
    state.bookName = j.title || "";
    updateReaderHeading();
    document.title = (j.title ? j.title + " · " : "") + "番茄阅读器-网页版";
    $("#book-meta").textContent = (j.title ? j.title + " · " : "") + "共 " + state.chapters.length + " 章";
    if (!state.chapters.length) {
      $("#toc").appendChild(el("li", { class: "toc-empty", text: "目录为空" }));
      showError($("#reader"), "目录为空");
      return;
    }
    renderToc();
    if (typeof notifyWindowThemeChapterChange === "function") notifyWindowThemeChapterChange();
    const resumeInfo = await resolveLatestBookResume(bookId, chapterId, forceJump);
    if (version === state.renderVersion) applyResolvedResume(bookId, resumeInfo);
  } catch (e) {
    if (version !== state.renderVersion) return;
    $("#book-meta").replaceChildren(el("span", { class: "err", text: e.message }));
    showError($("#reader"), "目录加载失败：" + e.message, () => loadBook(bookId, chapterId, forceJump));
  }
}

function updateReaderURL(chapterId) {
  const url = new URL(location.href);
  url.searchParams.set("book", state.bookId);
  url.searchParams.delete("jump");
  if (chapterId) url.searchParams.set("chapter", chapterId);
  else url.searchParams.delete("chapter");
  if (url.href !== location.href) history.replaceState(history.state, "", url);
}

function renderToc() {
  const toc = $("#toc");
  toc.textContent = "";
  if (!state.chapters.length) {
    toc.appendChild(el("li", { class: "toc-empty", text: "目录为空" }));
    return;
  }
  const list = state.chapters.map((c, i) => ({ c, i }));
  if (tocReversed) list.reverse();
  list.forEach(({ c, i }) => {
    const li = el("li", { "data-i": String(i), title: c.title || "", text: c.title || "" });
    if (i === state.idx) li.classList.add("active");
    li.addEventListener("click", () => { openDrawer(false); gotoChapter(i); });
    toc.appendChild(li);
  });
}

function markTocActive(i) {
  $("#toc li.active")?.classList.remove("active");
  const active = $(`#toc li[data-i="${i}"]`);
  active?.classList.add("active");
  if (active && $("#drawer").classList.contains("open")) active.scrollIntoView({ block: "nearest" });
}

/* ---------- 章节渲染 ---------- */
function paraList(content) {
  return (content || "")
    .split(/\n+/)
    .map((p) => p.replace(/[\u00a0\u3000\s]+$/, "").replace(/^[\u00a0\u3000\s]+/, ""))
    .filter(Boolean);
}

async function fetchChapter(i) {
  const ch = state.chapters[i];
  const j = await api(`/api/chapter/${encodeURIComponent(ch.itemId)}?bookId=${encodeURIComponent(state.bookId)}`);
  if (j.status) {
    updatePfBadge(j.status);
    if (j.status.inflight > 0) startPfPolling();
  }
  return j;
}

function stripTitlePrefix(title, content) {
  const want = String(title || "").replace(/\s+/g, "");
  const text = content || "";
  if (!want || !text) return text;
  let ti = 0, i = 0;
  for (; i < text.length && ti < want.length; i++) {
    const c = text[i];
    if (/\s/.test(c)) continue;
    if (c !== want[ti]) return text;
    ti++;
  }
  if (ti < want.length) return text;
  return text.slice(i).replace(/^[\s\u3000\u00a0]+/, "");
}

const SOURCE_LABELS = {
  "novel-service": "unidbg 通道",
  "pure-sign": "纯算通道",
  "full-mget": "DH 保底通道",
  "app-channel": "App 通道",
  "web-channel": "网页通道",
};

function buildChapterBlock(i, title, content, hasPUA, source) {
  const sec = el("section", { class: "chapter-block", "data-i": String(i) }, [el("h2", { text: title || "" })]);
  const label = SOURCE_LABELS[String(source || "").replace(/\+cache$/, "")];
  if (label) sec.appendChild(el("div", { class: "src-tag", text: "来源：" + label }));
  if (hasPUA) {
    sec.appendChild(el("div", { class: "banner" }, [
      "本章含", el("b", { text: "未还原的字体混淆字符" }), "。请配置 data/font_map.json。",
    ]));
  }
  const paras = paraList(stripTitlePrefix(title, content));
  if (!paras.length) {
    sec.appendChild(el("div", { class: "placeholder", text: "本章无内容" }));
    return sec;
  }
  for (const p of paras) sec.appendChild(el("p", { text: p }));
  return sec;
}

function buildChapterNavigation(i) {
  const prev = el("button", { type: "button", text: "上一章", onclick: () => gotoChapter(i - 1) });
  const next = el("button", { type: "button", text: "下一章", onclick: () => gotoChapter(i + 1) });
  prev.disabled = i === 0;
  next.disabled = i === state.chapters.length - 1;
  return el("nav", { class: "chapter-nav", "aria-label": "章节翻页" }, [prev, next]);
}

async function renderCurrentChapter(syncMeta = null) {
  const i = state.idx;
  const ch = state.chapters[i];
  if (!ch) return;
  const version = ++state.renderVersion;
  const host = $("#reader");
  state.blocks = [];
  state.renderedTo = -1;
  state.loadingNext = false;
  state.nextFailed = false;
  state.atEnd = false;
  showLoading(host, "加载中…");
  try {
    const j = await fetchChapter(i);
    if (version !== state.renderVersion) return;
    const block = buildChapterBlock(i, ch.title, j.content, j.hasPUA, j.source);
    if (prefs.mode === "chapter") block.appendChild(buildChapterNavigation(i));
    host.replaceChildren(block);
    state.blocks.push(block);
    state.renderedTo = i;
    state.atEnd = i >= state.chapters.length - 1;
    scrollArea.scrollTop = 0;
    setBar(false);
    recordChapter(i, syncMeta);
    warmChapters(i + 1, 12);
    if (version !== state.renderVersion) return;
    if (prefs.mode === "scroll" && state.autoNext) loadNextIntoScroll(1);
  } catch (e) {
    if (version !== state.renderVersion) return;
    showError(host, "加载失败：" + e.message, () => renderCurrentChapter(syncMeta), isRateLimited(e), e);
  }
}

async function appendNextChapter(version) {
  const next = state.renderedTo + 1;
  const ch = state.chapters[next];
  const sep = el("div", { class: "chapter-sep" });
  const holder = el("div", {}, el("div", { class: "loading", text: "加载 " + ch.title + "…" }));
  $("#reader").append(sep, holder);
  try {
    const j = await fetchChapter(next);
    if (version !== state.renderVersion) return false;
    const block = buildChapterBlock(next, ch.title, j.content, j.hasPUA, j.source);
    holder.replaceChildren(block);
    state.blocks.push(block);
    state.renderedTo = next;
    state.atEnd = next >= state.chapters.length - 1;
    if (typeof notifyWindowThemeChapterChange === "function") notifyWindowThemeChapterChange();
    if ((next - state.idx) % 5 === 0) warmChapters(next + 1, 12);
    return true;
  } catch (e) {
    if (version !== state.renderVersion) return false;
    state.nextFailed = true;
    showError(holder, ch.title + " 加载失败：" + e.message, () => {
      if (version !== state.renderVersion) return;
      sep.remove(); holder.remove();
      state.nextFailed = false;
      loadNextIntoScroll();
    }, isRateLimited(e), e);
    return false;
  }
}

async function loadNextIntoScroll(count = 1) {
  if (state.loadingNext || state.nextFailed || state.atEnd) return;
  const version = state.renderVersion;
  state.loadingNext = true;
  try {
    for (let i = 0; i < count && !state.atEnd; i++) {
      if (!await appendNextChapter(version) || !state.autoNext) break;
    }
  } finally {
    if (version === state.renderVersion) state.loadingNext = false;
  }
}

/* ---------- 批量预取与状态轮询 ---------- */
const warmInFlight = new Set();
async function warmIndices(indices) {
  if (!state.bookId) return;
  const ids = [];
  const seen = new Set();
  for (const i of indices) {
    if (i < 0 || i >= state.chapters.length) continue;
    const id = state.chapters[i].itemId;
    if (!id || seen.has(id) || warmInFlight.has(id)) continue;
    seen.add(id); ids.push(id);
  }
  if (!ids.length) return;
  ids.forEach((id) => warmInFlight.add(id));
  try {
    const j = await api("/api/prefetch", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ bookId: state.bookId, itemIds: ids }),
    });
    if (j.status) {
      updatePfBadge(j.status);
      if (j.status.inflight > 0) startPfPolling();
    }
  } catch {} finally {
    ids.forEach((id) => warmInFlight.delete(id));
  }
}

function warmChapters(from, count = 5) {
  const list = [];
  for (let i = from; i < state.chapters.length && list.length < count; i++) {
    if (i >= 0) list.push(i);
  }
  return warmIndices(list);
}

let pfTimer = null;
function updatePfBadge(st) {
  const badge = $("#pf-badge");
  if (!st || !prefs.showPf) { badge.classList.add("hide"); return; }
  badge.classList.remove("hide");
  badge.textContent = st.inflight > 0 ? `缓存中 ${st.ready}` : `已缓存 ${st.ready || 0}`;
}

function startPfPolling() {
  clearInterval(pfTimer);
  pfTimer = setInterval(async () => {
    try {
      const j = await api("/api/prefetch/status");
      if (j.enabled) {
        updatePfBadge(j.status);
        if (j.status.inflight === 0) clearInterval(pfTimer);
      }
    } catch { clearInterval(pfTimer); }
  }, 2500);
}

/* ---------- 章节标题、记录与键盘翻页 ---------- */
function updateReaderHeading(i = -1) {
  const heading = $("#reader-heading");
  const chapter = state.chapters[i];
  let label = chapter?.title?.trim() || "";
  if (chapter && !/^第\s*[\d０-９零〇一二两三四五六七八九十百千万]+\s*[章节回话]/.test(label)) {
    label = [`第${i + 1}章`, label].filter(Boolean).join(" ");
  }
  const text = [state.bookName, label].filter(Boolean).join(" - ");
  heading.textContent = text;
  heading.title = text;
}

function recordChapter(i, syncMeta = null) {
  state.idx = i;
  updateReaderHeading(i);
  const progress = $("#chapter-progress");
  progress.textContent = `第 ${i + 1} / ${state.chapters.length} 章`;
  progress.hidden = !prefs.showProgress;
  updateReaderURL(state.chapters[i].itemId);
  markTocActive(i);
  if (typeof notifyWindowThemeChapterChange === "function") notifyWindowThemeChapterChange();
  const atMs = syncMeta?.preserveTimestampMs || Date.now();
  saveLastChapter(syncMeta ? { ...syncMeta, preserveTimestampMs: atMs } : { preserveTimestampMs: atMs });
  syncProgress(i, atMs);
}

function gotoChapter(i, syncMeta = null) {
  if (i < 0 || i >= state.chapters.length) return;
  state.idx = i;
  renderCurrentChapter(syncMeta);
}

document.addEventListener("keydown", (e) => {
  if (e.target.closest?.("input, textarea, select, [contenteditable]")) return;
  if (prefs.mode !== "chapter") return;
  if (e.key === " " && e.target.closest?.("button, a[href]")) return;
  if (e.key === "ArrowLeft") gotoChapter(state.idx - 1);
  if (e.key === "ArrowRight" || e.key === " ") { e.preventDefault(); gotoChapter(state.idx + 1); }
});
