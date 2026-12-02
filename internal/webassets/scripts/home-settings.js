// 全站共享的「站点设置」面板（首页、搜索页、书籍阅读页顶栏通用）：签名渠道、设备池、访问密码、两步验证、番茄账号绑定方式。
// 这里只负责界面与交互，凭据校验和持久化都在服务端完成。
(() => {
  const button = $("#btn-settings");
  if (!button) return;
  let dialog = $("#home-settings-dialog");
  if (!dialog) {
    dialog = el("dialog", {class: "account-dialog set-dialog", id: "home-settings-dialog", "aria-labelledby": "home-settings-title"}, [
      el("div", {class: "account-head"}, [
        el("h2", {id: "home-settings-title", text: "站点设置"}),
        el("form", {method: "dialog"}, [el("button", {"aria-label": "关闭设置面板", text: "关闭"})])
      ]),
      el("div", {class: "account-body", id: "home-settings-body"})
    ]);
    document.body.appendChild(dialog);
  }
  const body = $("#home-settings-body");

  let settings = null, signStatus = null, poolStatus = null, appInfo = null, signDraft = null, pending2FA = null;

  function postJSON(url, payload) {
    return api(url, {method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify(payload || {})});
  }

  async function load() {
    const about = window.FQSettingsAbout;
    const [s, st, pl, info] = await Promise.all([
      api("/api/settings", {cache: "no-store"}),
      api("/api/sign/status", {cache: "no-store"}).catch(() => null),
      api("/api/device/pool", {cache: "no-store"}).catch(() => null),
      about ? about.fetchAppInfo() : api("/api/app/info", {cache: "no-store"}).catch(() => null)
    ]);
    settings = s; signStatus = st; poolStatus = pl; appInfo = info;
    return settings;
  }

  function stateText(on, onLabel, offLabel) { return el("span", {class: "set-state", text: on ? onLabel : offLabel}); }
  function appendNote(sec, kind, notes) {
    const item = notes[kind];
    if (item) sec.append(el("p", {class: "set-msg" + (item.error ? " err" : ""), text: item.text}));
  }

  /* ---- 访问密码 ---- */

  function accessSection(notes) {
    const sec = el("section", {class: "set-sec"});
    sec.append(el("h3", {}, [
      document.createTextNode("访问密码"),
      stateText(settings.access.enabled, "已开启", "未开启")
    ]));
    sec.append(el("p", {
      class: "set-desc",
      text: "开启后，必须先输入账号密码才能打开首页和阅读内容。密码至少 6 位，大小写和字符类型不限。"
    }));

    const enable = el("input", {type: "checkbox"});
    enable.checked = !!settings.access.enabled;
    const enableLabel = el("label", {class: "set-check"}, [enable, document.createTextNode("需要账号密码才能访问本站")]);

    const username = el("input", {type: "text", autocomplete: "username", placeholder: "访问账号", "aria-label": "访问账号"});
    username.value = settings.access.username || "";
    const password = el("input", {type: "password", autocomplete: "new-password", "aria-label": "访问密码"});
    password.placeholder = settings.access.enabled ? "新密码（留空则不改）" : "访问密码（至少 6 位）";
    const save = el("button", {type: "button", text: "保存"});

    const fields = el("div", {class: "set-field"}, [username, password]);
    const syncFields = () => { fields.hidden = !enable.checked; };
    enable.onchange = syncFields;
    syncFields();

    save.onclick = async () => {
      save.disabled = true;
      const payload = {enabled: enable.checked, username: username.value.trim(), password: password.value};
      try {
        const result = await postJSON("/api/settings/access", payload);
        settings = result.settings;
        pending2FA = null;
        render({access: {text: payload.enabled ? "已保存，下次访问需要先登录" : "已关闭访问密码"}});
      } catch (error) {
        render({access: {text: error.message, error: true}});
      }
    };

    sec.append(enableLabel, fields, el("div", {class: "set-row"}, [save]));
    appendNote(sec, "access", notes);
    return sec;
  }

  /* ---- 两步验证 ---- */

  function twofaSection(notes) {
    const sec = el("section", {class: "set-sec"});
    sec.append(el("h3", {}, [
      document.createTextNode("两步验证"),
      stateText(settings.twofa.enabled, "已开启", "未开启")
    ]));

    if (!settings.access.enabled) {
      sec.append(el("p", {class: "set-desc", text: "需要先开启访问密码，才能使用两步验证。"}));
      return sec;
    }

    if (settings.twofa.enabled) {
      sec.append(el("p", {
        class: "set-desc",
        text: "登录时需要输入验证器 App（如 Google Authenticator、微软 Authenticator）里的 6 位验证码。关闭时也要输入当前验证码。"
      }));
      const code = el("input", {type: "text", inputmode: "numeric", maxlength: "6", placeholder: "6 位验证码", "aria-label": "两步验证码"});
      const off = el("button", {type: "button", text: "关闭两步验证"});
      off.onclick = async () => {
        off.disabled = true;
        try {
          const result = await postJSON("/api/settings/2fa/disable", {code: code.value.trim()});
          settings = result.settings;
          render({twofa: {text: "已关闭两步验证"}});
        } catch (error) {
          off.disabled = false;
          render({twofa: {text: error.message, error: true}});
        }
      };
      sec.append(el("div", {class: "set-field"}, [code]), el("div", {class: "set-row"}, [off]));
      appendNote(sec, "twofa", notes);
      return sec;
    }

    sec.append(el("p", {
      class: "set-desc",
      text: "开启后，除密码外还要输入验证器 App 生成的 6 位验证码，账号更安全。"
    }));

    if (!pending2FA) {
      const start = el("button", {type: "button", text: "开始设置"});
      start.onclick = async () => {
        start.disabled = true;
        try {
          pending2FA = await api("/api/settings/2fa/start", {method: "POST"});
          render();
        } catch (error) {
          start.disabled = false;
          render({twofa: {text: error.message, error: true}});
        }
      };
      sec.append(el("div", {class: "set-row"}, [start]));
      appendNote(sec, "twofa", notes);
      return sec;
    }

    sec.append(el("p", {
      class: "set-desc",
      text: "在验证器 App 里选择「手动输入密钥」，粘贴下面的密钥并保存；也可以把密钥填入支持 otpauth 链接的 App。"
    }));
    const secretInput = el("input", {class: "set-secret", type: "text", readonly: "", "aria-label": "两步验证密钥"});
    secretInput.value = pending2FA.secret;
    secretInput.onclick = () => secretInput.select();
    const uriInput = el("input", {class: "set-secret", type: "text", readonly: "", "aria-label": "otpauth 链接"});
    uriInput.value = pending2FA.uri;
    uriInput.onclick = () => uriInput.select();

    const code = el("input", {type: "text", inputmode: "numeric", maxlength: "6", placeholder: "App 中显示的 6 位验证码", "aria-label": "两步验证码"});
    const confirm = el("button", {type: "button", text: "确认开启"});
    confirm.onclick = async () => {
      confirm.disabled = true;
      try {
        const result = await postJSON("/api/settings/2fa/enable", {code: code.value.trim()});
        settings = result.settings;
        pending2FA = null;
        render({twofa: {text: "已开启两步验证，下次登录需要输入验证码"}});
      } catch (error) {
        confirm.disabled = false;
        render({twofa: {text: error.message, error: true}});
      }
    };

    sec.append(secretInput, uriInput, el("div", {class: "set-field"}, [code]), el("div", {class: "set-row"}, [confirm]));
    appendNote(sec, "twofa", notes);
    return sec;
  }

  /* ---- 番茄账号绑定 ---- */

  function fanqieSection(notes) {
    const sec = el("section", {class: "set-sec"});
    sec.append(el("h3", {}, [document.createTextNode("番茄账号")]));
    sec.append(el("p", {
      class: "set-desc",
      text: "这里只决定登录凭据存在哪里。登录和退出在首页右上角的账号按钮里操作，两边不重复。"
    }));

    const modes = [
      ["browser", "仅当前浏览器保存", "登录凭据和 Cookie 只存在这个浏览器里。别人访问本站，或换一个浏览器打开，都是未登录状态。"],
      ["server", "保存到 Docker 容器", "登录凭据和 Cookie 存在服务端数据卷里。任何打开本站的人都会使用这个番茄账号，建议同时开启访问密码。"]
    ];
    modes.forEach(([value, title, desc]) => {
      const field = el("input", {type: "radio", name: "fanqie-mode", value});
      field.checked = settings.fanqie.mode === value;
      const label = el("label", {class: "set-radio"}, [
        field,
        el("div", {}, [el("strong", {text: title}), el("em", {text: desc})])
      ]);
      field.onchange = async () => {
        if (!field.checked) return;
        try {
          const result = await postJSON("/api/settings/fanqie", {mode: value});
          settings = result.settings;
          render({fanqie: {text: value === "browser"
            ? "已切换为仅当前浏览器保存，请到首页右上角重新登录"
            : "已切换为保存到服务端，请到首页右上角重新登录"}});
        } catch (error) {
          render({fanqie: {text: error.message, error: true}});
        }
      };
      sec.append(label);
    });

    appendNote(sec, "fanqie", notes);
    return sec;
  }

  /* ---- 签名与取数渠道 ---- */

  function signSection(notes) {
    const rawSaved = (settings && settings.sign) || {mode: "pure", serviceUrl: "", novelUrl: ""};
    const effectiveMode = (!rawSaved.serviceUrl && signStatus && signStatus.mode && signStatus.mode !== "pure")
      ? signStatus.mode : (rawSaved.mode || "pure");
    const saved = {
      mode: effectiveMode,
      serviceUrl: rawSaved.serviceUrl || (signStatus && signStatus.serviceURL) || "",
      novelUrl: rawSaved.novelUrl || (signStatus && signStatus.novelURL) || ""
    };
    const cfg = signDraft || saved;
    const modeLabels = {pure: "本地纯算", auto: "unidbg 优先", unidbg: "仅 unidbg"};
    let badge = modeLabels[saved.mode] || "本地纯算";
    if (saved.mode !== "pure" && signStatus) {
      badge += signStatus.unidbg ? " · 已连接" : " · 熔断回退";
    }

    const sec = el("section", {class: "set-sec"});
    sec.append(el("h3", {}, [
      document.createTextNode("签名与取数渠道"),
      el("span", {class: "set-state", text: badge})
    ]));

    let selectedMode = cfg.mode || "pure";
    const serviceInput = el("input", {type: "url", placeholder: "远程签名地址，如 http://127.0.0.1:9999", "aria-label": "远程签名服务地址"});
    serviceInput.value = cfg.serviceUrl || (signStatus && signStatus.serviceURL) || "";
    const novelInput = el("input", {type: "url", placeholder: "正文服务地址（可选，留空复用签名地址）", "aria-label": "正文服务地址"});
    novelInput.value = cfg.novelUrl || (signStatus && signStatus.novelURL) || "";

    const fields = el("div", {class: "set-field"}, [serviceInput, novelInput]);
    const syncRemoteFields = () => { fields.hidden = selectedMode === "pure"; };

    [
      ["pure", "本地纯算", "内置签名与多通道保底，不依赖外部服务。"],
      ["auto", "优先 unidbg 远程签名（推荐）", "优先走远程签名与正文服务，不可达或异常时自动熔断回退纯算。"],
      ["unidbg", "仅使用 unidbg 远程签名", "严格走远程服务，不回退纯算，便于排查远程通道。"]
    ].forEach(([value, title, desc]) => {
      const radio = el("input", {type: "radio", name: "sign-mode", value});
      radio.checked = selectedMode === value;
      radio.onchange = () => { if (radio.checked) { selectedMode = value; syncRemoteFields(); } };
      sec.append(el("label", {class: "set-radio"}, [radio, el("div", {}, [el("strong", {text: title}), el("em", {text: desc})])]));
    });
    syncRemoteFields();

    const testBtn = el("button", {type: "button", text: "测试连接"});
    const saveBtn = el("button", {type: "button", text: "保存并切换"});

    const captureDraft = () => {
      signDraft = {mode: selectedMode, serviceUrl: serviceInput.value.trim(), novelUrl: novelInput.value.trim()};
      return signDraft;
    };

    testBtn.onclick = async () => {
      const draft = captureDraft();
      if (selectedMode === "pure") return render({sign: {text: "本地纯算无需外部连接"}});
      testBtn.disabled = saveBtn.disabled = true;
      try {
        const res = await postJSON("/api/settings/sign", Object.assign({testOnly: true}, draft));
        render({sign: res.reachable ? {text: "远程签名服务连接正常"} : {text: res.error || "远程服务不可达", error: true}});
      } catch (error) {
        render({sign: {text: error.message, error: true}});
      }
    };

    saveBtn.onclick = async () => {
      const draft = captureDraft();
      testBtn.disabled = saveBtn.disabled = true;
      try {
        const res = await postJSON("/api/settings/sign", Object.assign({testOnly: false}, draft));
        settings = res.settings;
        signStatus = res.sign || signStatus;
        signDraft = null;
        let msg = "已切换为 " + (modeLabels[selectedMode] || selectedMode) + "，立即生效";
        if (selectedMode !== "pure" && !res.reachable) {
          msg = selectedMode === "auto"
            ? "已保存配置，当前远程暂不可达（" + (res.warning || "连接失败") + "），已自动回退纯算并等待恢复"
            : "已保存配置，但远程服务暂不可达：" + (res.warning || "连接失败");
        }
        render({sign: {text: msg, error: selectedMode === "unidbg" && !res.reachable}});
      } catch (error) {
        render({sign: {text: error.message, error: true}});
      }
    };

    sec.append(fields, el("div", {class: "set-row"}, [testBtn, saveBtn]));
    appendNote(sec, "sign", notes);
    return sec;
  }

  /* ---- 设备池 ---- */

  function poolSection(notes) {
    const sec = el("section", {class: "set-sec"});
    const p = poolStatus && poolStatus.enabled ? poolStatus.pool : null;
    const badge = !p ? "未启用"
      : (p.slots && p.slots.length ? `${p.healthy}/${p.size} 健康 · 槽 #${p.activeIndex}` : `待注册（容量 ${p.size}）`);
    sec.append(el("h3", {}, [document.createTextNode("设备池"), el("span", {class: "set-state", text: badge})]));

    if (!p) {
      sec.append(el("p", {class: "set-desc", text: (poolStatus && poolStatus.detail) || "当前未启用设备池。"}));
      return sec;
    }
    const minSize = p.minSize || 1, maxSize = p.maxSize || 20;
    const rawId = p.activeDeviceId || "";
    const id = rawId.length > 8 ? rawId.slice(0, 4) + "…" + rawId.slice(-4) : (rawId || "未就绪");
    const regCount = (p.slots && p.slots.length) || 0;
    sec.append(el("p", {
      class: "set-desc",
      text: `当前活跃设备 ${id}（已注册 ${regCount}/${p.size} 台）。系统会自动轮询、风控切设备、失效补员与耗尽自动重置；数量可在 ${minSize}-${maxSize} 台间调整。`
    }));

    const sizeInput = el("input", {type: "number", min: String(minSize), max: String(maxSize), step: "1", "aria-label": "设备池数量"});
    sizeInput.value = String(p.size || 5);
    const saveSizeBtn = el("button", {type: "button", text: "保存数量"});
    const rotateBtn = el("button", {type: "button", text: "手动轮换"});
    rotateBtn.disabled = p.healthy < 2;
    const resetBtn = el("button", {type: "button", text: "立即重置"});

    const run = async (url, payload, busyText, okMsg, btn) => {
      sizeInput.disabled = saveSizeBtn.disabled = rotateBtn.disabled = resetBtn.disabled = true;
      btn.textContent = busyText;
      try {
        const res = await postJSON(url, payload);
        poolStatus = {enabled: true, pool: res.pool};
        if (res.settings) settings = res.settings;
        render({pool: {text: typeof okMsg === "function" ? okMsg(res) : okMsg}});
      } catch (error) {
        render({pool: {text: error.message, error: true}});
      }
    };
    saveSizeBtn.onclick = () => {
      const n = parseInt(sizeInput.value, 10);
      if (!Number.isInteger(n) || n < minSize || n > maxSize) {
        return render({pool: {text: `请输入 ${minSize} 到 ${maxSize} 之间的整数`, error: true}});
      }
      run("/api/device/pool/size", {size: n}, "保存中…",
        res => res.expanded ? `设备数量已调整为 ${n} 台，新增槽位正在后台错峰注册` : `设备数量已调整为 ${n} 台`, saveSizeBtn);
    };
    rotateBtn.onclick = () => run("/api/device/pool/rotate", {}, "轮换中…", "已切换到下一台健康设备，并清除限流退避", rotateBtn);
    resetBtn.onclick = () => run("/api/device/pool/reset", {}, "重置中…", "设备池已重置，新设备已按新协议就绪（其余槽位后台补齐）", resetBtn);

    sec.append(el("div", {class: "set-field"}, [sizeInput, saveSizeBtn]), el("div", {class: "set-row"}, [rotateBtn, resetBtn]));
    appendNote(sec, "pool", notes);
    return sec;
  }

  /* ---- 面板 ---- */

  let notes = {};

  function render(nextNotes) {
    notes = nextNotes || {};
    const titleEl = $("#home-settings-title");
    if (titleEl) titleEl.textContent = (appInfo && appInfo.desktop) ? "应用设置" : "站点设置";
    const sections = [signSection(notes), poolSection(notes)];
    if (!appInfo || !appInfo.desktop) sections.push(accessSection(notes), twofaSection(notes), fanqieSection(notes));
    if (window.FQSettingsAbout) sections.push(window.FQSettingsAbout.buildSection(appInfo, () => render(notes)));
    body.replaceChildren(...sections);
  }

  async function open() {
    body.replaceChildren(el("p", {role: "status", text: "加载中…"}));
    pending2FA = null; signDraft = null;
    if (!dialog.open) dialog.showModal();
    try { await load(); render(); } catch (error) {
      body.replaceChildren(el("p", {class: "set-msg err", text: "设置加载失败：" + error.message}));
    }
  }

  button.onclick = open;
  dialog.addEventListener("close", () => {
    pending2FA = null; signDraft = null;
    if (window.FQSettingsAbout) window.FQSettingsAbout.stopPolling();
  });
})();
