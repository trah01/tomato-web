// 全站共享的前端基础工具函数：选择器、DOM 构建、请求封装（含浏览器模式 Cookie 透传）与明暗主题切换。
const FQ_COOKIE_KEY = "fq-fanqie-cookie";

const $ = (s) => document.querySelector(s);
const $$ = (s) => [...document.querySelectorAll(s)];

function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => (
    { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]
  ));
}

function el(tag, attrs, children) {
  const node = document.createElement(tag);
  if (attrs) {
    for (const k in attrs) {
      const val = attrs[k];
      if (val == null || val === false) continue;
      if (k === "class") node.className = val;
      else if (k === "text") node.textContent = val;
      else if (k === "hidden") node.hidden = Boolean(val);
      else if (k.startsWith("on") && typeof val === "function") node.addEventListener(k.slice(2), val);
      else node.setAttribute(k, val === true ? "" : String(val));
    }
  }
  if (children != null) {
    if (Array.isArray(children)) {
      children.forEach((c) => {
        if (c == null || c === false) return;
        node.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
      });
    } else if (typeof children === "string") {
      node.textContent = children;
    } else if (children !== false) {
      node.appendChild(children);
    }
  }
  return node;
}

function fmtNum(n) {
  const num = Number(n) || 0;
  if (num >= 100000000) return (num / 100000000).toFixed(1) + "亿";
  if (num >= 10000) return (num / 10000).toFixed(1) + "万";
  return String(num);
}

async function api(path, opts) {
  const options = Object.assign({}, opts);
  const headers = new Headers(options.headers || {});
  if (!headers.has("X-FQ-Cookie")) {
    try {
      const saved = localStorage.getItem(FQ_COOKIE_KEY);
      if (saved) headers.set("X-FQ-Cookie", saved);
    } catch {}
  }
  options.headers = headers;
  const resp = await fetch(path, options);
  const data = await resp.json().catch(() => ({ error: "响应异常" }));
  if (!resp.ok) {
    const err = new Error(data.detail || data.error || ("HTTP " + resp.status));
    err.status = resp.status;
    err.data = data;
    throw err;
  }
  if (data && data.cookie) {
    try { localStorage.setItem(FQ_COOKIE_KEY, data.cookie); } catch {}
  }
  return data;
}

function initPageThemeToggle(selector = "#btn-theme") {
  const btn = $(selector);
  if (!btn) return;
  const root = document.documentElement;
  function apply(theme) {
    root.dataset.theme = theme;
    const label = theme === "dark" ? "切换到浅色模式" : "切换到深色模式";
    btn.title = label;
    btn.setAttribute("aria-label", label);
  }
  let saved = "light";
  try { saved = localStorage.getItem("fq-theme") || "light"; } catch {}
  apply(saved);
  btn.onclick = () => {
    const next = root.dataset.theme === "dark" ? "light" : "dark";
    apply(next);
    try { localStorage.setItem("fq-theme", next); } catch {}
  };
}
