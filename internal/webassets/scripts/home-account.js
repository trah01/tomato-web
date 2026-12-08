// 首页顶栏「登录 / 书架 / 历史记录」弹窗视图，复用 window.FQAccountCore 会话核心。
(() => {
  const core = window.FQAccountCore;
  if (!core) return;
  const { state } = core;

  function renderStatus(host, onDone) {
    host.replaceChildren();
    const status = el("p", { role: "status" });
    const out = el("button", { type: "button", text: "退出登录" });
    host.append(el("p", { text: "已登录：" + ((state.user && state.user.name) || "番茄用户") }), out, status);
    out.onclick = async () => {
      out.disabled = true;
      try {
        await core.logout();
        onDone?.();
      } catch {
        out.disabled = false;
        status.textContent = "退出失败，请重试";
      }
    };
  }

  function renderLogin(host, onDone) {
    core.cancelPolling();
    host.replaceChildren();

    const qrButton = el("button", { type: "button", text: "扫码登录" });
    const qrArea = el("div");
    const qrStatus = el("p", { class: "account-status", role: "status" });
    qrArea.append(qrStatus);

    const resetQR = (msg) => {
      qrStatus.textContent = msg;
      qrButton.textContent = "重新获取二维码";
      qrButton.disabled = false;
    };

    qrButton.onclick = async () => {
      qrButton.disabled = true;
      qrStatus.textContent = "正在获取二维码…";
      try {
        await core.startQRFlow({
          onCode: (qr) => {
            qrArea.querySelector("img")?.remove();
            qrArea.prepend(el("img", { class: "account-qr", src: qr.image, alt: "番茄登录二维码" }));
            qrStatus.textContent = "用番茄小说或抖音 App 扫码登录";
          },
          onScanned: (msg) => { qrStatus.textContent = msg; },
          onRetry: (msg) => { qrStatus.textContent = msg; },
          onExpired: resetQR,
          onError: resetQR,
          onSuccess: () => onDone?.(),
        });
      } catch {
        resetQR("获取二维码失败，请重试");
      }
    };

    const cookie = el("input", {
      type: "password", autocomplete: "off", "aria-label": "番茄 Cookie",
      placeholder: "粘贴番茄 Cookie", required: "",
    });
    const submit = el("button", { type: "submit", text: "用 Cookie 登录" });
    const status = el("div", { role: "status", class: "account-status" });
    const form = el("form", {}, [cookie, submit]);
    form.onsubmit = async (event) => {
      event.preventDefault();
      if (!cookie.value.trim()) return;
      submit.disabled = true;
      status.textContent = "登录中…";
      try {
        await core.loginWithCookie(cookie.value);
        cookie.value = "";
        onDone?.();
      } catch {
        status.textContent = "登录失败，请检查 Cookie 后重试";
        submit.disabled = false;
      }
    };

    host.append(qrButton, qrArea, el("details", { class: "account-cookie" }, [
      el("summary", { text: "使用 Cookie 登录" }), form, status,
    ]));
  }

  const button = $("#home-account");
  const shelf = $("#home-shelf");
  const historyButton = $("#home-history");
  const dialog = $("#home-account-dialog");
  const title = $("#home-account-title");
  const body = $("#home-account-body");
  if (!button || !dialog) return;

  let request;

  function cancelView() {
    request?.abort();
    core.cancelPolling();
  }

  function showView(name) {
    cancelView();
    request = new AbortController();
    title.textContent = name;
    body.replaceChildren();
    if (!dialog.open) dialog.showModal();
  }

  function syncHeader() {
    button.textContent = state.loggedIn ? (state.user && state.user.name) || "我的账号" : "登录";
    button.title = button.textContent;
    shelf.hidden = !state.loggedIn;
    historyButton.hidden = !state.loggedIn && !(window.FQHistorySync && window.FQHistorySync.hasLocalHistory());
  }

  function renderBook(book) {
    const url = new URLSearchParams({ book: book.bookId });
    const item = book.lastReadItemId || book.lastReadItem;
    if (item && item !== "0") url.set("chapter", item);
    const link = el("a", { class: "account-book", href: "/reader?" + url });
    if (book.cover) link.append(el("img", { class: "account-cover", src: book.cover, alt: "", loading: "lazy" }));
    const note = book.chapterTitle ? "读到 " + book.chapterTitle : url.has("chapter") ? "继续阅读" : book.author;
    link.append(el("div", {}, [
      el("strong", { text: book.title || "书籍 " + book.bookId }),
      note && el("span", { class: "account-note", text: note }),
    ]));
    return el("li", {}, link);
  }

  function showCollection(path, label) {
    showView(label);
    if (!state.loggedIn && path === "history" && window.FQHistorySync) {
      const localBooks = window.FQHistorySync.localHistoryBooks();
      if (!localBooks.length) {
        body.append(el("p", { role: "status", text: "暂无本地阅读记录" }));
        return;
      }
      body.replaceChildren(el("ul", { class: "account-list" }, localBooks.map(renderBook)));
      return;
    }
    const signal = request.signal;
    const status = el("p", { role: "status", text: "加载中…" });
    body.append(status);
    const pending = window.FQHistorySync
      ? window.FQHistorySync.fetchSyncedCollection(api, path, { signal })
      : api("/api/account/" + path, { signal, cache: "no-store" });
    pending.then((result) => {
      if (signal.aborted) return;
      const books = result.books || [];
      if (!books.length) {
        status.textContent = path === "shelf" ? "书架还是空的" : "暂无云端阅读记录";
        return;
      }
      body.replaceChildren(el("ul", { class: "account-list" }, books.map(renderBook)));
    }).catch(() => {
      if (signal.aborted) return;
      status.textContent = "加载失败，请重试";
      body.append(el("button", { type: "button", text: "重试", onclick: () => showCollection(path, label) }));
    });
  }

  core.onChange(syncHeader);
  dialog.addEventListener("close", () => { if (!dialog.open) cancelView(); });
  button.onclick = async () => {
    await accountReady;
    if (state.loggedIn) {
      showView("我的账号");
      renderStatus(body, () => { syncHeader(); dialog.close(); });
      return;
    }
    showView("登录番茄账号");
    renderLogin(body, () => { syncHeader(); dialog.close(); });
  };
  shelf.onclick = () => showCollection("shelf", "我的书架");
  historyButton.onclick = () => showCollection("history", "阅读历史");

  let accountReady = core.refresh();
  window.addEventListener("pageshow", (event) => {
    if (event.persisted) accountReady = core.refresh();
  });

  window.FQAccount = { state, refresh: core.refresh, logout: core.logout, renderLogin, renderStatus, syncHeader };
})();
