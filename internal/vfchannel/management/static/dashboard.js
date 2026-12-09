"use strict";
const ROOT = "#/apps/midjourney/";
const $ = (id) => document.getElementById(id);
const esc = (value) =>
  String(value ?? "").replace(
    /[&<>"']/g,
    (c) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        c
      ],
  );
const state = {
  accounts: [],
  desktop: {},
  proxies: null,
  filter: "",
  edit: null,
  revision: 0,
};
let renderID = 0;
let currentRoute = "";
async function api(path, method = "GET", body) {
  const sdk = window.$wujie?.props?.appSDK;
  if (sdk) {
    const response = await sdk.app.request({method, path: "/v1/" + path, ...(body === undefined ? {} : {body})});
    if (response.status < 200 || response.status >= 300) throw new Error(response.data?.error?.code || "请求失败");
    return response.data;
  }
  const response = await fetch("./v1/" + path, {
    method,
    credentials: "same-origin",
    headers: body ? { "Content-Type": "application/json" } : {},
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await response.json();
  if (!response.ok) throw new Error(data.error?.code || "请求失败");
  return data;
}
const mutation = (revision, fields = {}) => ({
  ...fields,
  expected_revision: revision,
  operation_id: crypto.randomUUID(),
});
function notice(text) {
  $("notice").textContent = text;
}
function button(text, action, style = "") {
  const node = document.createElement("button");
  node.className = "btn " + style;
  node.textContent = text;
  node.onclick = async () => {
    node.disabled = true;
    try {
      await action();
    } catch (e) {
      notice(e.message);
    } finally {
      node.disabled = false;
    }
  };
  return node;
}
function bind(target, action) {
  const resolve = () => (typeof target === "string" ? $(target) : target);
  resolve().onclick = async () => {
    const node = resolve();
    if (node) node.disabled = true;
    try {
      await action();
    } catch (e) {
      notice(e.message);
    } finally {
      const current = resolve();
      if (current) current.disabled = false;
    }
  };
}
function status(a) {
  return !a.enabled ? "已停用" : a.pause_reason || a.slot_state;
}
function facts(a) {
  return `<div class="facts"><div class="fact"><small>套餐与资格</small><strong>${esc(a.cached.plan_type || "待刷新")}</strong><span class="sub">Relax ${a.cached.can_relax ? "可用" : "不可用"}</span></div><div class="fact"><small>今日提交</small><strong>${esc(a.today_count)}</strong></div><div class="fact"><small>未决任务</small><strong>${a.counts_unavailable ? "暂不可用" : esc(a.pending_count)}</strong><span class="sub">排队 ${esc(a.state_counts.queued)} · 受理不明 ${esc(a.state_counts.acceptance_unknown)}</span></div></div>`;
}
function dialog(account = null) {
  state.edit = account;
  $("dlg-title").textContent = account ? "编辑账号" : "新增 Midjourney 账号";
  $("f-label").value = account?.label || "";
  $("f-priority").value = account?.priority || 100;
  $("f-proxy").value = account?.proxy_url || "";
  $("f-proxy").disabled = !!account;
  $("f-enabled").value = String(account?.enabled ?? false);
  $("dialog-error").textContent = "";
  $("acct-dialog").showModal();
}
$("cancel-dialog").onclick = () => $("acct-dialog").close();
$("account-form").onsubmit = async (event) => {
  event.preventDefault();
  const save = event.submitter;
  save.disabled = true;
  try {
    const a = state.edit;
    const fields = {
      label: $("f-label").value.trim(),
      priority: Number($("f-priority").value),
      enabled: $("f-enabled").value === "true",
    };
    if (!a) fields.proxy_url = $("f-proxy").value.trim();
    await api(
      "accounts" + (a ? "/" + encodeURIComponent(a.account_id) : ""),
      a ? "PATCH" : "POST",
      mutation(a?.revision || 0, fields),
    );
    $("acct-dialog").close();
    await render();
  } catch (e) {
    $("dialog-error").textContent = e.message;
  } finally {
    save.disabled = false;
  }
};
async function accountAction(a, route, fields, method = "POST") {
  await api(
    "accounts/" + encodeURIComponent(a.account_id) + "/" + route,
    method,
    mutation(a.revision, fields),
  );
  await render();
}
function desktopBanner() {
  if (!state.desktop.open) return "";
  return `<div class="banner"><div><strong>远程桌面已开启</strong> · 当前聚焦：${esc(state.desktop.focus_account_id || "未聚焦")}</div><div class="actions"><a class="btn" href="/apps/midjourney/desktop/" target="_blank" rel="noopener">打开桌面</a><button class="btn" id="close-desktop">关闭桌面</button></div></div>`;
}
async function openDesktopFor(a, pauseQueue = true) {
  const popup = window.open("about:blank", "_blank");
  try {
    await accountAction(a, "desktop/focus", { pause_queue: pauseQueue });
    if (popup && !popup.closed) {
      popup.opener = null;
      popup.location.href = "/apps/midjourney/desktop/";
    } else {
      window.open("/apps/midjourney/desktop/", "_blank", "noopener");
    }
  } catch (e) {
    if (popup && !popup.closed) popup.close();
    throw e;
  }
}
function bindDesktop() {
  if ($("close-desktop"))
    bind("close-desktop", async () => {
      await api("desktop/close", "POST", mutation(state.desktop.revision));
      await render();
    });
}
function list() {
  $("head-actions").append(button("新增账号", () => dialog(), "primary"));
  $("view").innerHTML =
    desktopBanner() +
    state.accounts
      .map(
        (a) =>
          `<section class="card"><div class="card-head"><div class="acct-title"><h2><a href="${ROOT}accounts/${encodeURIComponent(a.account_id)}">${esc(a.label)}</a></h2><span class="badge">${esc(status(a))}</span><span class="badge muted">优先级 ${esc(a.priority)}</span></div><div class="actions"><button class="btn primary" data-open-desktop="${esc(a.account_id)}">打开桌面</button><a class="btn" href="${ROOT}accounts/${encodeURIComponent(a.account_id)}">管理</a></div></div>${facts(a)}<p class="help-note">出口：${esc(a.proxy_url || (state.proxies?.default ? "默认出口 (" + state.proxies.default + ")" : "默认出口"))}</p></section>`,
      )
      .join("") +
    (state.accounts.length
      ? ""
      : '<section class="card">暂无账号，请新增账号。</section>');
  bindDesktop();
  for (const el of $("view").querySelectorAll("[data-open-desktop]")) {
    const a = state.accounts.find((x) => x.account_id === el.dataset.openDesktop);
    if (a) bind(el, () => openDesktopFor(a, true));
  }
}
const policyFields = {
  min_submit_gap_seconds: ["最小提交间隔（秒）", 12],
  max_inflight_jobs: ["最大在途任务", 1],
  daily_submit_limit: ["每日提交上限（0 为不限）", 0],
  rate_limit_pause_threshold: ["429 暂停阈值", 1],
  cooldown_minutes: ["冷却分钟数", 0],
  post_takeover_grace_seconds: ["接管结束宽限秒数", 0],
};
async function detail(id, serial) {
  const { account: a } = await api("accounts/" + encodeURIComponent(id));
  if (serial !== renderID) return;
  $("breadcrumb").hidden = false;
  $("breadcrumb").innerHTML =
    `<a href="${ROOT}">Midjourney</a><span>/</span><span>${esc(a.label)}</span>`;
  $("tabs").hidden = true;
  $("page-title").textContent = a.label;
  $("head-actions").append(button("编辑名称 / 优先级 / 启停", () => dialog(a)));
  const takeover = !!a.pause.holds.human_operating;
  $("view").innerHTML =
    desktopBanner() +
    `<section class="card"><div class="card-head"><h2>槽位与会话</h2><span class="badge">${esc(status(a))}</span><button class="btn" id="refresh-account">只读刷新</button></div>${facts(a)}<dl class="kv"><dt>槽位</dt><dd>${esc(a.slot_state)}</dd><dt>出口 IP / 地区</dt><dd>${esc(a.cached.egress_ip || "待探测")} / ${esc(a.cached.egress_region || "—")}</dd><dt>会话更新时间</dt><dd>${esc(a.cached.refreshed_at || "—")}</dd></dl><div class="reason-chips">${Object.keys(
      a.pause.blocks,
    )
      .map(
        (reason) =>
          `<button class="btn" data-clear="${esc(reason)}">核验后清除 ${esc(reason)}</button>`,
      )
      .join("")}</div></section>
 <section class="card"><h2>单账号人工接管</h2><p class="help-note">仅暂停本账号队列，其余账号照常服务。结束接管不清除其他暂停原因。</p><div class="actions"><button class="btn" id="takeover">${takeover ? "结束接管" : "开始接管"}</button><button class="btn" id="pause">${a.pause.holds.manual ? "解除手动暂停" : "手动暂停"}</button><label class="check"><input type="checkbox" id="pause-queue" checked>聚焦时暂停本账号队列</label><button class="btn primary" id="focus">打开桌面并聚焦</button></div></section>
 <section class="card"><h2>出口代理</h2><label class="field">代理 URL<input id="proxy-url" value="${esc(a.proxy_url)}" placeholder="${esc(state.proxies?.default || "留空使用默认出口")}"></label><p class="help-note">默认出口：${esc(state.proxies?.default || "—")}；允许主机：${esc((state.proxies?.allowed_hosts || []).join(", ") || "—")}（端口 ${esc(state.proxies?.min_port ?? 1080)}–${esc(state.proxies?.max_port ?? 1099)}）。更改前须人工暂停或接管，且没有未决任务。</p><div class="actions"><button class="btn" id="probe">只读探测</button><button class="btn" id="save-proxy">保存出口</button></div><p id="probe-result" role="status"></p></section>
 <section class="card"><h2>调度与风控策略</h2><form id="policy-form"><div class="form-grid">${Object.entries(
   policyFields,
 )
   .map(
     ([key, [label, min]]) =>
       `<label class="field">${label}<input name="${key}" type="number" min="${min}" value="${esc(a.policy[key] ?? min)}" required></label>`,
   )
   .join(
     "",
   )}<label class="field">默认速度<select name="default_speed">${["relax", "fast", "turbo"].map((speed) => `<option ${a.policy.default_speed === speed ? "selected" : ""}>${speed}</option>`).join("")}</select></label></div><button class="btn primary">保存策略</button></form></section>
 <section class="card"><h2>账号管理</h2><div class="actions"><button class="btn" id="reset-count">重置计数</button><button class="btn danger" id="archive">归档账号</button></div><p class="help-note">归档前须停用账号并结清任务。调用与审计记录保留。</p></section>`;
  bindDesktop();
  bind("refresh-account", async () => {
    await api("accounts/" + encodeURIComponent(id) + "/refresh", "POST", {});
    await render();
  });
  bind("takeover", () =>
    accountAction(a, "takeover", { action: takeover ? "end" : "start" }),
  );
  bind("pause", () =>
    accountAction(a, "action", {
      action: a.pause.holds.manual ? "resume" : "pause",
    }),
  );
  bind("focus", () => openDesktopFor(a, $("pause-queue").checked));
  bind("save-proxy", () =>
    accountAction(
      a,
      "credential",
      { proxy_url: $("proxy-url").value.trim() },
      "PUT",
    ),
  );
  bind("probe", async () => {
    const result = await api("egress/probe", "POST", {
      proxy_url: $("proxy-url").value.trim(),
    });
    $("probe-result").textContent = JSON.stringify(result.egress);
  });
  bind("reset-count", () =>
    accountAction(a, "action", { action: "counters_reset" }),
  );
  bind("archive", async () => {
    if (!confirm("归档此账号并回收其浏览器资料？调用与审计保留。")) return;
    await api(
      "accounts/" + encodeURIComponent(id),
      "DELETE",
      mutation(a.revision),
    );
    location.hash = ROOT;
  });
  document.querySelectorAll("[data-clear]").forEach((node) => {
    node.onclick = async () => {
      try {
        await accountAction(a, "action", {
          action: "clear_block",
          reason: node.dataset.clear,
        });
      } catch (e) {
        notice(e.message);
      }
    };
  });
  $("policy-form").onsubmit = async (e) => {
    e.preventDefault();
    e.submitter.disabled = true;
    try {
      const fields = Object.fromEntries(new FormData(e.target));
      for (const key of Object.keys(policyFields))
        fields[key] = Number(fields[key]);
      await accountAction(
        a,
        "policy",
        { policy: { ...a.policy, ...fields } },
        "PUT",
      );
    } catch (error) {
      notice(error.message);
    } finally {
      e.submitter.disabled = false;
    }
  };
}
async function records(kind, serial) {
  const result = await api(kind + "/search", "POST", {
    account_id: state.filter,
    limit: 100,
  });
  if (serial !== renderID) return;
  $("view").innerHTML =
    `<section class="card"><label class="field">筛选账号<select id="filter"><option value="">全部账号（含归档记录）</option>${state.accounts.map((a) => `<option value="${esc(a.account_id)}" ${a.account_id === state.filter ? "selected" : ""}>${esc(a.label)}</option>`).join("")}</select></label><p>${esc(JSON.stringify(result.state_counts))}</p><div class="table-wrap"><table><thead><tr>${(kind === "calls" ? ["调用 / 时间", "账号", "模型 / 操作", "状态 / 结果"] : ["时间", "账号", "操作人", "操作"]).map((x) => `<th>${x}</th>`).join("")}</tr></thead><tbody>${result.items.map((item) => (kind === "calls" ? `<tr><td>${esc(item.call.call_id)} · ${esc(item.created_at)}</td><td>${esc(item.account_label)}</td><td>${esc(item.model_id)} · ${esc(item.capability_id)} · ${esc(item.speed)}</td><td>${esc(item.call.state)} · ${esc(item.call.reason_code)}</td></tr>` : `<tr><td>${esc(item.at)}</td><td>${esc(item.account_label)}</td><td>${esc(item.actor)}</td><td>${esc(item.action)} ${esc(JSON.stringify(item.detail))}</td></tr>`)).join("")}</tbody></table></div>${result.items.length ? "" : "<p>暂无记录</p>"}</section>`;
  $("filter").onchange = () => {
    goRoute(
      ROOT +
        kind +
        ($("filter").value
          ? "?account=" + encodeURIComponent($("filter").value)
          : ""),
    );
  };
}
function getRoute() {
  if (currentRoute && currentRoute.startsWith(ROOT)) return currentRoute;
  const navPath = window.$wujie?.props?.appSDK?.navigation?.get?.()?.path;
  if (typeof navPath === "string" && navPath.length > 0) {
    return ROOT + navPath.replace(/^\//, "");
  }
  return location.hash && location.hash.startsWith(ROOT) ? location.hash : ROOT;
}
function goRoute(targetHash) {
  const next = targetHash && targetHash.startsWith(ROOT) ? targetHash : ROOT;
  currentRoute = next;
  const subPath = "/" + next.slice(ROOT.length);
  const nav = window.$wujie?.props?.appSDK?.navigation;
  if (nav?.request) {
    nav.request({ target: "app", path: subPath }).catch((error) => notice(error.message));
  } else if (location.hash !== next) {
    location.hash = next;
    return;
  }
  render();
}
async function render() {
  const serial = ++renderID;
  notice("加载中…");
  $("head-actions").replaceChildren();
  $("breadcrumb").hidden = true;
  $("tabs").hidden = false;
  $("page-title").textContent = "Midjourney";
  try {
    const [accounts, desktop, proxies] = await Promise.all([
      api("accounts/search", "POST", {}),
      api("desktop"),
      api("proxies").catch(() => state.proxies),
    ]);
    if (serial !== renderID) return;
    state.accounts = accounts.accounts;
    state.desktop = desktop;
    state.proxies = proxies;
    const hash = getRoute();
    if (!hash.startsWith(ROOT)) throw new Error("页面路径不存在");
    const [path, query = ""] = hash.slice(ROOT.length).split("?");
    state.filter = new URLSearchParams(query).get("account") || "";
    if (state.filter && !/^(default|acct_[a-f0-9]{8})$/.test(state.filter))
      throw new Error("账号筛选无效");
    document
      .querySelectorAll("#tabs a")
      .forEach((a) =>
        a.setAttribute("aria-current", a.hash === hash ? "page" : "false"),
      );
    if (!path) list();
    else if (/^accounts\/(default|acct_[a-f0-9]{8})$/.test(path))
      await detail(path.split("/")[1], serial);
    else if (path === "calls" || path === "audit") await records(path, serial);
    else if (path === "models") {
      const data = await api("models");
      if (serial !== renderID) return;
      $("view").innerHTML =
        '<section class="card"><h2>模型目录</h2>' +
        data.capabilities
          .map(
            (c) =>
              `<article><h3>${esc(c.model_id)}</h3><p>${esc(c.capability_id)} · ${esc(c.operation)} · ${esc(c.execution_state)}</p></article>`,
          )
          .join("") +
        (data.capabilities.length ? "" : "<p>尚未配置模型目录</p>") +
        "</section>";
    } else throw new Error("页面路径不存在");
    if (serial === renderID) notice("");
  } catch (e) {
    if (serial === renderID) {
      $("view").replaceChildren();
      notice(e.message);
    }
  }
}
// Only the same-origin Studio host controls theme. Never accept arbitrary origins.
function hostTheme(theme) {
  if (theme === "light" || theme === "dark")
    document.documentElement.dataset.theme = theme;
}
try {
  if (parent !== window)
    hostTheme(parent.document.documentElement.dataset.theme);
} catch {}
window.addEventListener("message", (event) => {
  if (
    event.source === parent &&
    event.origin === location.origin &&
    event.data?.type === "theme"
  )
    hostTheme(event.data.theme);
});
window.addEventListener("hashchange", () => {
  if (location.hash && location.hash.startsWith(ROOT)) currentRoute = location.hash;
  render();
});
const sdk = window.$wujie?.props?.appSDK;
const host = window.$wujie?.props?.dashboardHost;
const subscriptions = [];
if (sdk?.theme?.subscribe) subscriptions.push(sdk.theme.subscribe(hostTheme));
if (sdk?.navigation?.subscribe) subscriptions.push(sdk.navigation.subscribe(({path}) => {
  const target = ROOT + String(path || "/").replace(/^\//, "");
  if (currentRoute !== target) {
    currentRoute = target;
    render();
  }
}));
document.addEventListener("click", (event) => {
  const link = event.target.closest?.("a");
  if (!link || !link.hash || !link.hash.startsWith(ROOT)) return;
  event.preventDefault();
  goRoute(link.hash);
});
function syncHeight() {
  if (!host?.resize) return;
  const h = Math.ceil(Math.max(document.documentElement.scrollHeight || 0, document.body?.scrollHeight || 0, 640));
  host.resize(Math.min(Math.max(h, 0), 1000000));
}
if (typeof ResizeObserver === "function" && host?.resize) {
  const ro = new ResizeObserver(syncHeight);
  ro.observe(document.documentElement);
  subscriptions.push(() => ro.disconnect());
}
window.addEventListener("pagehide", () => subscriptions.forEach((unsubscribe) => unsubscribe?.()));
Promise.resolve(render()).finally(() => {
  syncHeight();
  host?.ready?.();
});
