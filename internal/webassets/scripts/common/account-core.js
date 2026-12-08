// 全站共享的番茄账号会话与扫码 / Cookie 登录核心状态机（供首页弹窗与阅读页侧栏复用）。
(() => {
  const state = { loggedIn: false, user: null, mode: "browser" };
  const listeners = new Set();
  let pollTimer;

  function notify() {
    listeners.forEach((fn) => {
      try { fn(state); } catch {}
    });
  }

  function cancelPolling() {
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = undefined;
    }
  }

  async function refresh() {
    try {
      const account = await api("/api/account", { cache: "no-store" });
      state.loggedIn = Boolean(account.loggedIn);
      state.user = account.user || null;
      state.mode = account.mode || "browser";
      if (state.mode === "browser" && !state.loggedIn) {
        try { localStorage.removeItem(FQ_COOKIE_KEY); } catch {}
      }
    } catch {
      // 网络瞬时波动保留当前已知状态，避免误清登录信息
    }
    notify();
    return state;
  }

  async function logout() {
    await api("/api/account/logout", { method: "POST" });
    try { localStorage.removeItem(FQ_COOKIE_KEY); } catch {}
    state.loggedIn = false;
    state.user = null;
    notify();
  }

  async function loginWithCookie(rawCookie) {
    const cookie = String(rawCookie || "").trim();
    if (!cookie) throw new Error("请先粘贴 Cookie");
    await api("/api/account/cookie", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ cookie }),
    });
    return refresh();
  }

  function computeQRDeadline(expireAt) {
    const expiry = Number(expireAt);
    if (expiry > 1e12) return expiry;
    if (expiry > 1e9) return expiry * 1000;
    return Date.now() + (expiry > 0 ? expiry : 180) * 1000;
  }

  async function startQRFlow(handlers = {}) {
    cancelPolling();
    const qr = await api("/api/account/qr", { method: "POST" });
    if (!qr.image || !qr.token) throw new Error("二维码为空，请重试");
    handlers.onCode?.(qr);
    const deadline = computeQRDeadline(qr.expireAt);

    function scheduleNext() {
      if (Date.now() >= deadline) {
        handlers.onExpired?.("二维码已过期，请重新获取");
        return;
      }
      pollTimer = setTimeout(async () => {
        try {
          const result = await api("/api/account/qr/poll?token=" + encodeURIComponent(qr.token), { cache: "no-store" });
          if (result.state === "success") {
            cancelPolling();
            await refresh();
            handlers.onSuccess?.(state);
            return;
          }
          if (result.state === "error" || result.state === "expired") {
            cancelPolling();
            handlers.onError?.(result.message || "扫码登录失败，请重试");
            return;
          }
          if (result.state === "scanned") {
            handlers.onScanned?.("已扫码，请在手机上确认登录");
          }
        } catch {
          handlers.onRetry?.("暂时无法检查扫码状态，正在重试…");
        }
        scheduleNext();
      }, 2000);
    }

    scheduleNext();
    return qr;
  }

  function onChange(fn) {
    listeners.add(fn);
    return () => listeners.delete(fn);
  }

  window.FQAccountCore = {
    state,
    refresh,
    logout,
    loginWithCookie,
    startQRFlow,
    cancelPolling,
    onChange,
  };
})();
