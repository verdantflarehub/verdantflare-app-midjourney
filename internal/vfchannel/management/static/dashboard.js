"use strict";

const ROOT = "#/apps/midjourney/";
const $ = (id) => document.getElementById(id);

if (Boolean(window.$wujie)) {
  document.documentElement.dataset.wujie = "1";
}

const esc = (value) =>
  String(value ?? "").replace(
    /[&<>"']/g,
    (c) =>
      ({
        "&": "&amp;",
        "<": "&lt;",
        ">": "&gt;",
        '"': "&quot;",
        "'": "&#39;",
      })[c],
  );

const ERROR_TEXT = {
  INVALID_FIELD: "请求参数校验未通过 (INVALID_FIELD)",
  UNSUPPORTED_PARAMETER: "当前模型不支持所选参数，请勿在提示词内手写双横线后缀 (UNSUPPORTED_PARAMETER)",
  CAPABILITY_NOT_SUPPORTED: "当前模型暂不支持该操作模式 (CAPABILITY_NOT_SUPPORTED)",
  NO_AVAILABLE_ACCOUNT: "暂无可用且已就绪的会员槽位，请在渠道管理检查登录与槽位状态 (NO_AVAILABLE_ACCOUNT)",
  AUTHORIZATION_REQUIRED: "会员账号尚未完成登录校验，请前往渠道管理打开远程桌面登录 (AUTHORIZATION_REQUIRED)",
  BROWSER_UNAVAILABLE: "会员浏览器槽位尚未就绪，请稍候或前往渠道管理查看 (BROWSER_UNAVAILABLE)",
  SPEED_NOT_ALLOWED: "所选会员账号当前不支持该生成速度（如 Relax 资格或 Turbo 策略开关）(SPEED_NOT_ALLOWED)",
  ACCOUNT_DISABLED: "指定会员账号已停用 (ACCOUNT_DISABLED)",
  ACCOUNT_NOT_FOUND: "指定会员账号不存在 (ACCOUNT_NOT_FOUND)",
  ACCOUNT_BUSY: "账号存在未决任务或尚未暂停队列 (ACCOUNT_BUSY)",
  ACCOUNT_LIMIT: "账号数量已达上限 (ACCOUNT_LIMIT)",
  SLOT_LIMIT: "活跃浏览器槽位数量已达上限 (SLOT_LIMIT)",
  SLOT_NOT_RUNNING: "该账号浏览器槽位未在运行 (SLOT_NOT_RUNNING)",
  DESKTOP_FOCUS_FAILED: "远程桌面窗口聚焦失败 (DESKTOP_FOCUS_FAILED)",
  PROXY_NOT_ALLOWED: "代理地址不在集群允许白名单内 (PROXY_NOT_ALLOWED)",
  PROXY_UNAVAILABLE: "代理出口探测不可达 (PROXY_UNAVAILABLE)",
  RESUME_CHECK_FAILED: "槽位会话只读核验未通过 (RESUME_CHECK_FAILED)",
  RECONCILE_NOT_ALLOWED: "当前调用状态不支持该对账操作或任务 ID 未核实 (RECONCILE_NOT_ALLOWED)",
  REVISION_CONFLICT: "状态版本已变更，请刷新后重试 (REVISION_CONFLICT)",
  IDEMPOTENCY_CONFLICT: "幂等操作冲突，请重试 (IDEMPOTENCY_CONFLICT)",
  CALL_NOT_FOUND: "未找到对应的调用记录 (CALL_NOT_FOUND)",
  MEDIA_NOT_FOUND: "图像文件尚未产出或已过期清理 (MEDIA_NOT_FOUND)",
  INPUT_NOT_FOUND: "暂存参考图已过期，请重新选择图片 (INPUT_NOT_FOUND)",
  MEDIA_TOO_LARGE: "图像体积超出传输上限 (MEDIA_TOO_LARGE)",
  HUMAN_OPERATING: "当前会员账号正处于「人工接管中」，请前往渠道管理结束接管后再生成 (HUMAN_OPERATING)",
  MANUAL: "当前会员账号已手动暂停队列，请前往渠道管理恢复调度后再生成 (MANUAL)",
  SOFTBAN: "当前会员账号触发风控冷却，请前往渠道管理查看状态 (SOFTBAN)",
  CLOUDFLARE_CHALLENGE: "当前会员账号触发人机验证，请前往渠道管理打开远程桌面处理 (CLOUDFLARE_CHALLENGE)",
  SUBMISSION_UNKNOWN: "当前账号存在未决提交记录，请先前往渠道管理完成对账后再生成 (SUBMISSION_UNKNOWN)",
  RATE_LIMITED: "当前会员账号触发限流，请稍后再试 (RATE_LIMITED)",
  CHANNEL_UNAVAILABLE: "当前渠道暂不可用，请前往渠道管理检查槽位状态 (CHANNEL_UNAVAILABLE)",
};

const MANAGE_ACTION_ERROR_CODES = new Set([
  "HUMAN_OPERATING",
  "MANUAL",
  "SOFTBAN",
  "CLOUDFLARE_CHALLENGE",
  "SUBMISSION_UNKNOWN",
  "NO_AVAILABLE_ACCOUNT",
  "AUTHORIZATION_REQUIRED",
  "BROWSER_UNAVAILABLE",
  "PROXY_UNAVAILABLE",
  "CHANNEL_UNAVAILABLE",
]);

function formatApiError(code) {
  if (!code) return "请求失败";
  return ERROR_TEXT[code] || code;
}

const CALL_REASON_TEXT = {
  prompt_moderation_rejected: "提示词触发 Midjourney 内容审核拦截，账号正常，请改写提示词后重试 (prompt_moderation_rejected)",
  provider_submit_rejected: "Midjourney 服务端拒绝本次提交，账号正常，请检查提示词或参数 (provider_submit_rejected)",
  submit_rejected: "提交被拒绝 (submit_rejected)",
};

function formatCallReason(code) {
  if (!code) return "";
  return CALL_REASON_TEXT[code] || code;
}

const state = {
  page: "studio",
  manageSub: "accounts",
  detailAccountId: "",
  accounts: [],
  maxSlots: 4,
  maxAccounts: 16,
  desktop: {},
  proxies: null,
  calls: [],
  stateCounts: {},
  worksStatus: "all",
  manageFilter: "",
  editAccount: null,
  reconcileTarget: null,
  studioMode: "generate",
  selectedModel: "midjourney-v9",
  selectedAccount: "",
  selectedRatio: "16:9",
  selectedSpeed: "fast",
  rawOn: true,
  thinkingOn: true,
  studioRefs: [],
  activeTaskId: "",
  defaultProjectId: "",
  selectedCellIdx: 0,
  stageView: "quad",
  submitting: false,
  imageMcpSsot: true,
};

const mediaCache = new Map();
const mediaInflight = new Map();
const mediaQueue = [];
let activeMediaLoads = 0;
let renderSerial = 0;
let currentRoute = "";
let pollTimer = null;
let cleanupCandidates = [];
let cleanupBusy = false;

async function api(path, method = "GET", body) {
  const sdk = window.$wujie?.props?.appSDK;
  if (sdk?.app?.request) {
    const response = await sdk.app.request({
      method,
      path: "/v1/" + path,
      ...(body === undefined ? {} : { body }),
    });
    if (response.status < 200 || response.status >= 300) {
      const code = response.data?.code || response.data?.error?.code;
      const err = new Error(formatApiError(code));
      err.code = code || "";
      throw err;
    }
    return response.data;
  }
  const response = await fetch("./v1/" + path, {
    method,
    credentials: "same-origin",
    headers: body !== undefined ? { "Content-Type": "application/json" } : {},
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    const code = data?.code || data?.error?.code;
    const err = new Error(formatApiError(code));
    err.code = code || "";
    throw err;
  }
  return data;
}

const mutation = (revision, fields = {}) => ({
  ...fields,
  expected_revision: revision,
  operation_id: crypto.randomUUID(),
});

function isHiddenError(err) {
  if (!err) return false;
  const code = typeof err === "string" ? err : (err.code || err.message || "");
  return code === "DASHBOARD_HIDDEN";
}

function notice(text) {
  const el = $("notice");
  if (!el) return;
  if (text === "DASHBOARD_HIDDEN") return;
  el.textContent = text || "";
}

function showSubmitFeedback(message, code = "", isError = true) {
  const el = $("submitFeedback");
  if (!el) return;
  if (!message) {
    el.hidden = true;
    el.innerHTML = "";
    el.classList.remove("is-error");
    return;
  }
  el.hidden = false;
  el.classList.toggle("is-error", Boolean(isError));
  const actionHtml = MANAGE_ACTION_ERROR_CODES.has(code)
    ? `<button type="button" class="submit-feedback-action" data-page="manage">前往渠道管理处理 →</button>`
    : "";
  el.innerHTML = `<div class="submit-feedback-head">
    <span>${esc(message)}</span>
    <button type="button" class="submit-feedback-close" data-close-feedback="1" aria-label="关闭提示">×</button>
  </div>${actionHtml}`;
}

function fetchRecords(kind, payload) {
  return api(kind + "/search", "POST", payload);
}

function candidateArtifactId(item, oneBasedIdx = 1) {
  const outs = item?.call?.outputs;
  if (!Array.isArray(outs) || !outs.length) return "";
  const exact = outs.find((o) => o && Number(o.index) === Number(oneBasedIdx));
  if (exact?.artifact_id) return exact.artifact_id;
  const fallback = outs[oneBasedIdx - 1];
  return fallback?.artifact_id || "";
}

function syncDefaultProjectId(doc) {
  const inferred =
    doc?.default_project_id ||
    doc?.items?.find((x) => x?.project_id || x?.call?.project_id)?.project_id ||
    doc?.items?.find((x) => x?.call?.project_id)?.call?.project_id ||
    "";
  if (inferred) {
    state.defaultProjectId = inferred;
    const el = $("projectIdInput");
    if (el && !el.value.trim()) {
      el.value = inferred;
    }
  }
}

function mediaKey(callId, kind, idx, thumb, artifactId = "") {
  if (artifactId) {
    return `art:${artifactId}:${thumb ? "1" : "0"}`;
  }
  return `${callId}:${kind}:${idx}:${thumb ? "1" : "0"}`;
}

function pumpMediaQueue() {
  while (activeMediaLoads < 4 && mediaQueue.length > 0) {
    const job = mediaQueue.shift();
    activeMediaLoads++;
    api("calls/media", "POST", {
      call_id: job.callId,
      ...(job.artifactId ? { artifact_id: job.artifactId } : {}),
      kind: job.kind,
      idx: job.idx,
      thumb: job.thumb,
    })
      .then((res) => {
        if (res?.data_url) {
          mediaCache.set(job.key, res.data_url);
        }
        job.resolve(res?.data_url || "");
      })
      .catch(() => {
        job.resolve("");
      })
      .finally(() => {
        activeMediaLoads--;
        mediaInflight.delete(job.key);
        pumpMediaQueue();
      });
  }
}

function loadMedia(callId, kind, idx, thumb = true, artifactId = "") {
  const key = mediaKey(callId, kind, idx, thumb, artifactId);
  if (mediaCache.has(key)) {
    return Promise.resolve(mediaCache.get(key));
  }
  if (mediaInflight.has(key)) {
    return mediaInflight.get(key);
  }
  const promise = new Promise((resolve) => {
    mediaQueue.push({ key, callId, artifactId, kind, idx, thumb, resolve });
    pumpMediaQueue();
  });
  mediaInflight.set(key, promise);
  return promise;
}

function hydrateLazyImages(root) {
  if (!root) return;
  const imgs = root.querySelectorAll("img[data-media-call]");
  imgs.forEach((img) => {
    const callId = img.dataset.mediaCall;
    const artifactId = img.dataset.mediaArtifact || "";
    const kind = img.dataset.mediaKind || "output";
    const idx = Number(img.dataset.mediaIdx || "1");
    const thumb = img.dataset.mediaThumb !== "0";
    const cached = mediaCache.get(mediaKey(callId, kind, idx, thumb, artifactId));
    if (cached) {
      if (img.getAttribute("src") !== cached) img.src = cached;
      return;
    }
    loadMedia(callId, kind, idx, thumb, artifactId).then((url) => {
      if (url && img.isConnected) {
        img.src = url;
      }
    });
  });
}

function shortModel(modelId) {
  if (modelId === "midjourney-v9") return "v9";
  if (modelId === "midjourney-v8.2") return "v8.2";
  if (modelId === "midjourney-niji-8") return "Niji 8";
  return modelId || "v9";
}

function fullModelName(modelId) {
  if (modelId === "midjourney-v9") return "Midjourney v9";
  if (modelId === "midjourney-v8.2") return "Midjourney v8.2";
  if (modelId === "midjourney-niji-8") return "Midjourney Niji 8";
  return modelId || "Midjourney v9";
}

function speedDisplay(speed) {
  const s = String(speed || "fast").toLowerCase();
  if (s === "relax") return "Relax";
  if (s === "turbo") return "Turbo";
  return "Fast";
}

function formatTime(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso).slice(0, 16);
  const pad = (n) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function itemCleanupKind(item) {
  if (!item || item.gallery_hidden) return "";
  if (typeof item.cleanup_kind === "string") return item.cleanup_kind;
  const st = item?.call?.state || "";
  const outLen = item?.call?.outputs?.length || 0;
  if ((st === "failed" || st === "rejected" || st === "cancelled") && outLen === 0) {
    return "failed";
  }
  if (st === "acceptance_unknown") return "review";
  if (st === "queued" || st === "submitting" || st === "running") {
    const ts = Date.parse(item.created_at || "");
    if (!Number.isNaN(ts) && Date.now() - ts >= 30 * 60 * 1000) return "review";
  }
  return "";
}

function isStudioStripItem(item) {
  if (!item || item.gallery_hidden) return false;
  const st = item?.call?.state || "";
  if (st === "succeeded" && (item?.call?.outputs?.length || 0) > 0) return true;
  return st === "queued" || st === "submitting" || st === "running";
}

function callStatusBadge(item) {
  const st = item?.call?.state || "";
  const outLen = item?.call?.outputs?.length || 0;
  if (st === "succeeded") {
    return { text: outLen === 4 ? "已出 4 图" : "已出图", cls: "ok" };
  }
  if (st === "queued") return { text: "排队中", cls: "warn" };
  if (st === "submitting" || st === "running") return { text: "生成中", cls: "warn" };
  if (st === "acceptance_unknown") return { text: "待核对", cls: "warn" };
  return { text: "失败", cls: "err" };
}

function isRunningState(st) {
  return st === "queued" || st === "submitting" || st === "running";
}

function activeTask() {
  const visible = state.calls.filter((x) => !x.gallery_hidden);
  if (!visible.length) return null;
  if (state.activeTaskId) {
    const found = visible.find((x) => x.call.call_id === state.activeTaskId);
    if (found) return found;
  }
  return visible.find(isStudioStripItem) || null;
}

function updateBreadcrumb() {
  const crumb = $("headerBreadcrumb");
  if (!crumb) return;
  if (state.page === "manage" && state.detailAccountId) {
    const acct = state.accounts.find((a) => a.account_id === state.detailAccountId);
    const label = acct ? acct.label : state.detailAccountId;
    crumb.hidden = false;
    crumb.innerHTML = `/ <button type="button" class="crumb-link" data-back-manage="1">渠道管理</button> / ${esc(label)}`;
  } else {
    crumb.hidden = true;
    crumb.textContent = "";
  }
}

function syncPageContainers() {
  $("pageWorks").hidden = state.page !== "works";
  $("pageStudio").hidden = state.page !== "studio";
  $("pageStyles").hidden = state.page !== "styles";
  $("navStyles").classList.toggle("active", state.page === "styles");
  $("pageManage").hidden = state.page !== "manage";
  $("navWorks").classList.toggle("active", state.page === "works");
  $("navStudio").classList.toggle("active", state.page === "studio");
  $("navManage").classList.toggle("active", state.page === "manage");
  document.documentElement.dataset.studioActive = state.page === "studio" ? "1" : "0";
  updateBreadcrumb();
  syncHeight();
}

function populateAccountSelects() {
  const worksSel = $("worksAcctFilter");
  if (worksSel) {
    const prev = worksSel.value || "all";
    worksSel.innerHTML =
      `<option value="all">全部会员号</option>` +
      state.accounts
        .map(
          (a) =>
            `<option value="${esc(a.account_id)}" ${a.account_id === prev ? "selected" : ""}>${esc(a.label)}</option>`,
        )
        .join("");
  }
  const studioSel = $("accountSelect");
  if (studioSel) {
    const enabledCount = state.accounts.filter((a) => a.enabled && !a.pause_reason).length;
    const prev = state.selectedAccount;
    const activeAccounts = state.accounts.filter((a) => a.enabled);
    studioSel.innerHTML =
      `<option value="">自动选号 (${enabledCount}/${state.maxSlots} 就绪)</option>` +
      activeAccounts
        .map(
          (a) =>
            `<option value="${esc(a.account_id)}" ${a.account_id === prev ? "selected" : ""}>${esc(a.label)}</option>`,
        )
        .join("");
    if (prev && !activeAccounts.some((a) => a.account_id === prev)) {
      state.selectedAccount = "";
      studioSel.value = "";
    }
  }
}

/* ==================== PAGE 1: 我的作品 ==================== */
function renderWorks() {
  const visibleCalls = state.calls.filter((x) => !x.gallery_hidden);
  const isInFlightNotReview = (x) =>
    itemCleanupKind(x) !== "review" &&
    (x.call.state === "queued" || x.call.state === "submitting" || x.call.state === "running");
  const isFailedState = (x) =>
    x.call.state === "failed" || x.call.state === "rejected" || x.call.state === "cancelled";

  const succeededTotal = visibleCalls.filter((x) => x.call.state === "succeeded").length;
  const runningTotal = visibleCalls.filter(isInFlightNotReview).length;
  const reviewTotal = visibleCalls.filter((x) => itemCleanupKind(x) === "review").length;
  const failedTotal = visibleCalls.filter(isFailedState).length;

  if (state.worksStatus === "review" && reviewTotal === 0) {
    state.worksStatus = "all";
  }

  $("worksCountBadge").textContent = String(succeededTotal);
  const reviewChip = $("worksReviewChip");
  if (reviewChip) {
    reviewChip.hidden = reviewTotal === 0;
  }

  const chipLabels = {
    all: `全部 ${visibleCalls.length}`,
    succeeded: `已出图 ${succeededTotal}`,
    running: `进行中 ${runningTotal}`,
    review: `待核对 ${reviewTotal}`,
    failed: `失败 ${failedTotal}`,
  };
  document.querySelectorAll("#statusChipBar .status-chip").forEach((btn) => {
    const st = btn.dataset.st;
    btn.textContent = chipLabels[st] || st;
    btn.classList.toggle("active", st === state.worksStatus);
  });

  const mf = $("worksModelFilter")?.value || "all";
  const modeF = $("worksModeFilter")?.value || "all";
  const af = $("worksAcctFilter")?.value || "all";
  const q = ($("worksSearch")?.value || "").trim().toLowerCase();

  const filtered = visibleCalls.filter((item) => {
    const st = item.call.state;
    if (state.worksStatus === "succeeded" && st !== "succeeded") return false;
    if (state.worksStatus === "running" && !isInFlightNotReview(item)) return false;
    if (state.worksStatus === "review" && itemCleanupKind(item) !== "review") return false;
    if (state.worksStatus === "failed" && !isFailedState(item)) return false;
    if (mf !== "all" && item.model_id !== mf) return false;
    const itemMode = item.params?.mode || "generate";
    if (modeF !== "all" && itemMode !== modeF) return false;
    if (af !== "all" && item.account_id !== af) return false;
    if (q) {
      const hay = `${item.call.call_id} ${item.prompt || ""} ${item.account_label || ""}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });

  cleanupCandidates = filtered.filter((item) => {
    const kind = itemCleanupKind(item);
    return kind === "review" || kind === "failed";
  });
  const cleanBtn = $("worksCleanBtn");
  if (cleanBtn) {
    cleanBtn.disabled = cleanupBusy || cleanupCandidates.length === 0;
    cleanBtn.textContent = cleanupBusy ? "清理中…" : "清理";
  }

  const grid = $("worksGrid");
  if (!filtered.length) {
    grid.innerHTML = `<div class="works-empty">暂无匹配的图像作品，可点击右上角「+ 创建 / 编辑图像」提交创作任务</div>`;
    return;
  }

  grid.innerHTML = filtered
    .map((item) => {
      const callId = item.call.call_id;
      const badge =
        itemCleanupKind(item) === "review"
          ? { text: "待核对", cls: "warn" }
          : callStatusBadge(item);
      const ar = item.params?.aspect_ratio || "1:1";
      const outLen = item.call.outputs?.length || 0;
      const hasThumb = item.call.state === "succeeded" && outLen > 0;
      const artId = hasThumb ? candidateArtifactId(item, 1) : "";
      const cached = hasThumb ? mediaCache.get(mediaKey(callId, "output", 1, true, artId)) : "";
      const quadTag = outLen === 4 ? " · 4 候选" : "";
      const sourceLabel = item.params?.source === "studio-ui" ? "工作台" : "MCP";
      const promptSummary = item.prompt || "（提示词已过保留期）";
      return `<article class="gallery-card" data-open-call="${esc(callId)}">
        <div class="card-thumb">
          ${
            hasThumb
              ? `<img ${cached ? `src="${esc(cached)}"` : ""} data-media-call="${esc(callId)}" ${artId ? `data-media-artifact="${esc(artId)}"` : ""} data-media-kind="output" data-media-idx="1" data-media-thumb="1" alt="${esc(promptSummary)}" />`
              : `<div class="thumb-placeholder">${esc(badge.text)}</div>`
          }
          <span class="pill-overlay pill-status ${badge.cls}">${esc(badge.text)}</span>
          <span class="pill-overlay pill-model num">${esc(shortModel(item.model_id))} · ${esc(ar)}${esc(quadTag)}</span>
          <span class="pill-overlay pill-acct">${esc(item.account_label)} · ${esc(sourceLabel)}</span>
          ${
            hasThumb
              ? `<button type="button" class="card-hover-edit" data-edit-call="${esc(callId)}">✎ 编辑此图</button>`
              : ""
          }
        </div>
        <div class="card-body">
          <div class="card-prompt">${esc(promptSummary)}</div>
          <div class="card-foot num">
            <span>${esc(callId)}</span>
            <span>${esc(formatTime(item.created_at))}</span>
          </div>
        </div>
      </article>`;
    })
    .join("");

  hydrateLazyImages(grid);
}

/* ==================== PAGE 2: 创建编辑 ==================== */
function syncRailUI() {
  const isEdit = state.studioMode === "edit";
  $("modeCreateBtn").classList.toggle("active", !isEdit);
  $("modeEditBtn").classList.toggle("active", isEdit);

  document.getElementById("modelSelect").value = state.selectedModel;
  const isV9 = library.render();
  $("pillThinking").hidden = !isV9;
  $("pillThinking").classList.toggle("on", isV9 && state.thinkingOn);
  $("pillRaw").classList.toggle("on", state.rawOn);
  $("ratioSelect").value = state.selectedRatio;
  $("speedSelect").value = state.selectedSpeed;
  $("chaosValue").value = $("chaosInput").value;
  $("baseBox").hidden = !isEdit;
  $("baseLabel").textContent = "编辑原图 · " + fullModelName(state.selectedModel) + " Edit";
  $("basePick").hidden = state.studioRefs.length > 0;
  $("refBox").hidden = isEdit && !state.studioRefs.length;
  const baseCount = Number(isEdit && state.studioRefs.length > 0);
  $("refTitle").textContent = "图片参考　" + (state.studioRefs.length - baseCount) + " / " + (isEdit ? 3 : 4);
  $("promptTitle").textContent = isEdit ? "编辑指令" : "提示词";
  const submitBtn = $("submitBtn");
  submitBtn.disabled = state.submitting || !state.imageMcpSsot;
  if (!state.imageMcpSsot) {
    submitBtn.textContent = "Image MCP 未就绪，已禁止直连提交";
  } else if (state.submitting) {
    submitBtn.innerHTML = `<span class="btn-spinner" aria-hidden="true"></span><span>正在提交创作任务…</span>`;
  } else {
    submitBtn.textContent = isEdit ? "生成 4 张编辑图" : "生成 4 张候选图";
  }
  $("clearRefsBtn").hidden = state.studioRefs.length === 0;

  const refTiles = $("refTiles");
  {
    const tiles = [];
    if (state.studioRefs.length < 4) {
      tiles.push(
        `<button type="button" class="ref-tile add-tile" id="tileAddBtn" title="上传或从作品选入参考图">＋</button>`,
      );
    }
    state.studioRefs.forEach((ref, i) => {
      const tag = i === 0 && library.original() ? "@底图" : `@图片${i + 1 - baseCount}`;
      const artAttr = ref.artifactId ? ` data-media-artifact="${esc(ref.artifactId)}"` : "";
      const imgAttrs = ref.preview
        ? `src="${esc(ref.preview)}"`
        : ref.mediaCallId
          ? `data-media-call="${esc(ref.mediaCallId)}"${artAttr} data-media-kind="${esc(ref.mediaKind || "output")}" data-media-idx="${esc(ref.mediaIdx ?? 1)}" data-media-thumb="1"`
          : "";
      tiles.push(`<div class="ref-tile">
        <img ${imgAttrs} alt="${esc(tag)}" />
        <span class="ref-tag-badge">${esc(tag)}</span>
        <button type="button" class="ref-del" data-del-ref="${i}" title="移除">×</button>
      </div>`);
    });
    const base = $("baseTile");
    base.innerHTML = baseCount ? tiles.splice(state.studioRefs.length < 4 ? 1 : 0, 1)[0] : "";
    hydrateLazyImages(base);
    if (state.studioRefs.length < 4) tiles.push(tiles.shift());
    refTiles.innerHTML = tiles.join("");
    hydrateLazyImages(refTiles);

    $("mentionChips").innerHTML = state.studioRefs
      .map((_, i) => {
        const tag = i === 0 && library.original() ? "@底图" : `@图片${i + 1 - baseCount}`;
        return `<button type="button" class="mention-chip" data-mention="${esc(tag)}">+ ${esc(tag)}</button>`;
      })
      .join("");
  }

  const completedWorks = state.calls.filter(
    (x) => x.call.state === "succeeded" && (x.call.outputs?.length || 0) > 0,
  );
  const drawerGrid = $("historyDrawerGrid");
  if (!completedWorks.length) {
    drawerGrid.innerHTML = `<div class="drawer-hint">暂无可选作品</div>`;
  } else {
    drawerGrid.innerHTML = completedWorks
      .slice(0, 24)
      .map((item) => {
        const cid = item.call.call_id;
        const artId = candidateArtifactId(item, 1);
        const cached = mediaCache.get(mediaKey(cid, "output", 1, true, artId));
        return `<div class="hist-pick" data-pick-call="${esc(cid)}" ${artId ? `data-pick-artifact="${esc(artId)}"` : ""} title="${esc(cid)}">
          <img ${cached ? `src="${esc(cached)}"` : ""} data-media-call="${esc(cid)}" ${artId ? `data-media-artifact="${esc(artId)}"` : ""} data-media-kind="output" data-media-idx="1" data-media-thumb="1" alt="${esc(cid)}" />
        </div>`;
      })
      .join("");
    hydrateLazyImages(drawerGrid);
  }



}

function parseAspectRatio(arStr) {
  if (!arStr) return null;
  const parts = String(arStr).trim().split(":");
  if (parts.length !== 2) return null;
  const w = Number(parts[0]);
  const h = Number(parts[1]);
  if (!Number.isFinite(w) || !Number.isFinite(h) || w <= 0 || h <= 0) return null;
  return w / h;
}

function applyQuadLayout(quadBox, outCount, cellAr) {
  const safeAr = Number.isFinite(cellAr) && cellAr > 0 ? cellAr : 1;
  let cols = 2;
  let rows = 2;
  if (outCount <= 1) {
    cols = 1;
    rows = 1;
  } else if (outCount === 2) {
    cols = 2;
    rows = 1;
  } else if (outCount === 3) {
    if (safeAr < 1.1) {
      cols = 3;
      rows = 1;
    } else {
      cols = 2;
      rows = 2;
    }
  } else if (safeAr < 0.9) {
    cols = 4;
    rows = 1;
  }
  quadBox.style.setProperty("--quad-cols", String(cols));
  quadBox.style.setProperty("--quad-rows", String(rows));
  quadBox.style.setProperty("--quad-ar", ((cols / rows) * safeAr).toFixed(4));
}

function syncLightboxImage() {
  const dlg = $("lightbox-dialog");
  const t = activeTask();
  const outCount = t?.call?.state === "succeeded" ? t.call.outputs?.length || 0 : 0;
  const showNav = outCount > 1;
  $("lightboxPrevBtn").hidden = !showNav;
  $("lightboxNextBtn").hidden = !showNav;
  if (!t || outCount === 0) {
    $("lightboxCounter").textContent = "";
    return;
  }
  const cid = t.call.call_id;
  const cellNum = state.selectedCellIdx + 1;
  const artId = candidateArtifactId(t, cellNum);
  $("lightboxCounter").textContent = `候选 #${cellNum} / ${outCount}`;
  const cachedFull = mediaCache.get(mediaKey(cid, "output", cellNum, false, artId));
  const cachedThumb = mediaCache.get(mediaKey(cid, "output", cellNum, true, artId));
  const lbImg = $("lightbox-img");
  if (cachedFull) {
    lbImg.src = cachedFull;
  } else {
    if (cachedThumb) lbImg.src = cachedThumb;
    loadMedia(cid, "output", cellNum, false, artId).then((fullUrl) => {
      const cur = activeTask();
      if (fullUrl && dlg.open && cur && cur.call.call_id === cid && state.selectedCellIdx + 1 === cellNum) {
        lbImg.src = fullUrl;
      }
    });
  }
}

function selectCell(idx) {
  const t = activeTask();
  const outCount = t?.call?.state === "succeeded" ? t.call.outputs?.length || 0 : 0;
  if (!outCount) return;
  state.selectedCellIdx = ((idx % outCount) + outCount) % outCount;
  renderStage();
  if ($("lightbox-dialog")?.open) {
    syncLightboxImage();
  }
}

function stepSelectedCell(delta) {
  selectCell(state.selectedCellIdx + delta);
}

function renderStage() {
  library.stageChanged();
  const t = activeTask();
  const quadBox = $("quadBox");
  const singleWrap = $("singleStageWrap");
  const singleImg = $("singleStageImg");
  const singleDots = $("singleStageDots");
  const emptyBox = $("stageEmptyState");
  const filmstrip = $("filmstrip");

  $("selCellNum").textContent = String(state.selectedCellIdx + 1);

  $("viewQuadBtn").classList.toggle("active", state.stageView === "quad");
  $("viewSingleBtn").classList.toggle("active", state.stageView === "single");

  filmstrip.innerHTML = state.calls
    .filter(isStudioStripItem)
    .slice(0, 16)
    .map((item) => {
      const cid = item.call.call_id;
      const isCurrent = t && cid === t.call.call_id;
      const hasOut = item.call.state === "succeeded" && (item.call.outputs?.length || 0) > 0;
      const artId = hasOut ? candidateArtifactId(item, 1) : "";
      const cached = hasOut ? mediaCache.get(mediaKey(cid, "output", 1, true, artId)) : "";
      const badge = callStatusBadge(item);
      const running = isRunningState(item.call.state);
      return `<div class="film-thumb ${isCurrent ? "active" : ""} ${running ? "is-running" : ""}" data-film-call="${esc(cid)}" title="${esc(cid)}">
        ${
          hasOut
            ? `<img ${cached ? `src="${esc(cached)}"` : ""} data-media-call="${esc(cid)}" ${artId ? `data-media-artifact="${esc(artId)}"` : ""} data-media-kind="output" data-media-idx="1" data-media-thumb="1" alt="${esc(cid)}" />`
            : `<span>${esc(badge.text)}</span>`
        }
      </div>`;
    })
    .join("");
  hydrateLazyImages(filmstrip);

  if (!t) {
    $("stageMeta").textContent = "等待选择或提交创作任务";
    $("editCurrentCellBtn").disabled = true;
    $("downloadCellBtn").disabled = true;
    quadBox.hidden = true;
    singleWrap.hidden = true;
    emptyBox.hidden = false;
    emptyBox.innerHTML = `<div class="stage-empty-title">准备就绪</div><div class="stage-empty-sub">在左侧配置模型与提示词后点击生成，产出的 4 宫格候选将在此处居中呈现</div>`;
    return;
  }

  const ar = t.params?.aspect_ratio || "1:1";
  const sp = speedDisplay(t.speed);
  const operation = t.params?.mode === "edit" ? "原图编辑" : t.inputs?.length || t.params?.style_references?.length ? "参考生成" : "文生图";
  const rawPart = t.params?.raw ? " · Raw" : "";
  const thinkPart = t.params?.thinking ? " · Thinking" : "";
  $("stageMeta").textContent = `${fullModelName(t.model_id)} · ${operation} · ${ar} · ${sp}${rawPart}${thinkPart} · Chaos ${t.params?.chaos ?? 0}`;

  const outCount = t.call.outputs?.length || 0;
  if (t.call.state !== "succeeded" || outCount === 0) {
    $("editCurrentCellBtn").disabled = true;
    $("downloadCellBtn").disabled = true;
    quadBox.hidden = true;
    singleWrap.hidden = true;
    emptyBox.hidden = false;
    const badge = callStatusBadge(t);
    const running = isRunningState(t.call.state);
    const sub = running
      ? "任务已入队并由对应会员槽位执行，舞台每 3 秒自动刷新进度…"
      : t.call.state === "acceptance_unknown"
        ? `提交结果未确认（${t.call.reason_code || "submit_unknown"}），请前往「我的作品 → 清理」移出或到「渠道管理 → 人工对账」处理`
        : `任务未产出图像（原因：${formatCallReason(t.call.reason_code) || t.call.state}）`;
    const loadingVisual = running
      ? `<div class="stage-spinner" aria-hidden="true"></div>`
      : "";
    const loadingGrid = running
      ? `<div class="stage-loading-grid" aria-hidden="true">
          <div class="stage-loading-cell"></div>
          <div class="stage-loading-cell"></div>
          <div class="stage-loading-cell"></div>
          <div class="stage-loading-cell"></div>
        </div>`
      : "";
    emptyBox.innerHTML = `${loadingVisual}<div class="stage-empty-title">${esc(badge.text)} · ${esc(t.call.call_id)}</div><div class="stage-empty-sub">${esc(sub)}</div>${loadingGrid}`;
    return;
  }

  if (state.selectedCellIdx >= outCount) {
    state.selectedCellIdx = 0;
  }
  $("selCellNum").textContent = String(state.selectedCellIdx + 1);

  $("editCurrentCellBtn").disabled = false;
  $("downloadCellBtn").disabled = false;
  emptyBox.hidden = true;

  const cid = t.call.call_id;
  if (state.stageView === "quad") {
    singleWrap.hidden = true;
    quadBox.hidden = false;
    applyQuadLayout(quadBox, outCount, parseAspectRatio(t.params?.aspect_ratio) || 1);
    const indices = [1, 2, 3, 4].slice(0, outCount);
    quadBox.innerHTML = indices
      .map((cellNum, i) => {
        const artId = candidateArtifactId(t, cellNum);
        const cachedFull = mediaCache.get(mediaKey(cid, "output", cellNum, false, artId));
        const cachedThumb = mediaCache.get(mediaKey(cid, "output", cellNum, true, artId));
        const src = cachedFull || cachedThumb || "";
        return `<div class="quad-cell ${i === state.selectedCellIdx ? "active" : ""}" data-cell-idx="${i}">
          <img ${src ? `src="${esc(src)}"` : ""} data-media-call="${esc(cid)}" ${artId ? `data-media-artifact="${esc(artId)}"` : ""} data-media-kind="output" data-media-idx="${cellNum}" data-media-thumb="1" alt="候选 #${cellNum}" />
          <span class="quad-idx num">#${cellNum}</span>
        </div>`;
      })
      .join("");
    const firstImg = quadBox.querySelector("img");
    if (firstImg) {
      const calibrate = () => {
        if (firstImg.naturalWidth > 0 && firstImg.naturalHeight > 0) {
          applyQuadLayout(quadBox, outCount, firstImg.naturalWidth / firstImg.naturalHeight);
        }
      };
      if (firstImg.complete && firstImg.naturalWidth > 0) {
        calibrate();
      } else {
        firstImg.addEventListener("load", calibrate, { once: true });
      }
    }
    hydrateLazyImages(quadBox);
  } else {
    quadBox.hidden = true;
    singleWrap.hidden = false;
    const showNav = outCount > 1;
    $("singlePrevBtn").hidden = !showNav;
    $("singleNextBtn").hidden = !showNav;
    singleDots.hidden = !showNav;
    if (showNav) {
      singleDots.innerHTML = Array.from({ length: outCount }, (_, i) => {
        return `<button type="button" class="stage-single-dot num ${i === state.selectedCellIdx ? "active" : ""}" data-single-dot="${i}" title="切换到候选 #${i + 1}">#${i + 1}</button>`;
      }).join("");
    } else {
      singleDots.innerHTML = "";
    }
    const cellNum = state.selectedCellIdx + 1;
    const artId = candidateArtifactId(t, cellNum);
    const cachedFull = mediaCache.get(mediaKey(cid, "output", cellNum, false, artId));
    const cachedThumb = mediaCache.get(mediaKey(cid, "output", cellNum, true, artId));
    if (cachedFull) {
      singleImg.src = cachedFull;
    } else {
      if (cachedThumb) singleImg.src = cachedThumb;
      loadMedia(cid, "output", cellNum, false, artId).then((fullUrl) => {
        const cur = activeTask();
        if (fullUrl && cur && cur.call.call_id === cid && state.selectedCellIdx + 1 === cellNum) {
          singleImg.src = fullUrl;
        }
      });
    }
    if (showNav) {
      const nextNum = ((state.selectedCellIdx + 1) % outCount) + 1;
      const prevNum = ((state.selectedCellIdx - 1 + outCount) % outCount) + 1;
      const nextArt = candidateArtifactId(t, nextNum);
      const prevArt = candidateArtifactId(t, prevNum);
      if (!mediaCache.has(mediaKey(cid, "output", nextNum, false, nextArt))) {
        loadMedia(cid, "output", nextNum, false, nextArt);
      }
      if (prevNum !== nextNum && !mediaCache.has(mediaKey(cid, "output", prevNum, false, prevArt))) {
        loadMedia(cid, "output", prevNum, false, prevArt);
      }
    }
  }
}

function hydrateFromTask(item) {
  if (!item) return;
  state.activeTaskId = item.call.call_id;
  state.selectedCellIdx = 0;
  const p = item.params || {};
  state.studioMode = p.mode === "edit" ? "edit" : "generate";
  state.selectedModel = item.model_id || "midjourney-v9";
  library.restore(state.studioMode === "edit",p,item);
  state.selectedModel = p.selected_model || state.selectedModel;
  if (library.original() && state.selectedModel === "midjourney-v9") state.selectedModel = "midjourney-v8.2";
  state.selectedRatio = p.aspect_ratio || "1:1";
  state.selectedSpeed = String(item.speed || p.speed || "fast").toLowerCase();
  state.rawOn = Boolean(p.raw);
  state.thinkingOn = Boolean(p.thinking);
  $("promptInput").value = item.prompt || "";
  $("stylizeInput").value = p.stylize ?? 150;
  $("weirdInput").value = p.weird ?? 0;
  $("chaosInput").value = p.chaos ?? 0;
  $("srefInput").value = p.sref ?? "";
  $("swInput").value = p.sw ?? 100;
  $("negInput").value = p.no ?? "";
  $("pInput").value = p.personalize ?? "";
  const taskProj = item.project_id || item.call?.project_id || state.defaultProjectId || "";
  if (taskProj && $("projectIdInput")) {
    $("projectIdInput").value = taskProj;
  }

  showSubmitFeedback("");
  const inputs = Array.isArray(item.inputs) ? item.inputs : [];
  state.studioRefs = inputs.slice(0, 4).map((inp, idx) => {
          const ord = inp.ordinal ?? idx;
          const artId = inp.artifact_id || "";
          return {
            type: artId ? "artifact" : "call_input",
            artifactId: artId,
            mediaCallId: item.call.call_id,
            mediaKind: "input",
            mediaIdx: ord,
            preview: mediaCache.get(mediaKey(item.call.call_id, "input", ord, true, artId)) || "",
          };
        });

  syncRailUI();
  renderStage();
}

async function fileToCompressedDataURL(file) {
  const bitmapUrl = URL.createObjectURL(file);
  try {
    const img = await new Promise((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error("图片解码失败"));
      el.src = bitmapUrl;
    });
    const edges = [2048, 1536, 1152];
    const qualities = [0.86, 0.72, 0.58, 0.45];
    const canvas = document.createElement("canvas");
    const ctx = canvas.getContext("2d");
    for (const maxEdge of edges) {
      let w = img.naturalWidth || img.width;
      let h = img.naturalHeight || img.height;
      if (w > maxEdge || h > maxEdge) {
        if (w >= h) {
          h = Math.max(1, Math.round((h * maxEdge) / w));
          w = maxEdge;
        } else {
          w = Math.max(1, Math.round((w * maxEdge) / h));
          h = maxEdge;
        }
      }
      canvas.width = w;
      canvas.height = h;
      ctx.fillStyle = "#111613";
      ctx.fillRect(0, 0, w, h);
      ctx.drawImage(img, 0, 0, w, h);
      for (const q of qualities) {
        const dataUrl = canvas.toDataURL("image/jpeg", q);
        const comma = dataUrl.indexOf(",");
        const approxBytes = Math.ceil(((dataUrl.length - (comma + 1)) * 3) / 4);
        if (approxBytes <= 650 * 1024) {
          return dataUrl;
        }
      }
    }
    return canvas.toDataURL("image/jpeg", 0.4);
  } finally {
    URL.revokeObjectURL(bitmapUrl);
  }
}

async function stageLocalFiles(fileList, asStyle = false) {
  const draftRefs = state.studioRefs;
  const files = Array.from(fileList || []).filter((f) => f && f.type && f.type.startsWith("image/"));
  if (!files.length) return;
  const slotsLeft = 4 - (asStyle ? library.styleCount() : draftRefs.length);
  if (slotsLeft <= 0) {
    notice("最多支持添加 4 张参考图");
    return;
  }
  notice("正在压缩并上传参考图…");
  try {
    const projectId = ($("projectIdInput")?.value || state.defaultProjectId || "").trim();
    for (const file of files.slice(0, slotsLeft)) {
      const dataUrl = await fileToCompressedDataURL(file);
      const res = await api("calls/inputs", "POST", {
        data_url: dataUrl,
        filename: file.name || "reference.jpg",
        ...(projectId ? { project_id: projectId } : {}),
      });
      if (state.studioRefs !== draftRefs) throw Error("草稿已切换，请重新选择图片");
      if (res?.project_id) {
        state.defaultProjectId = res.project_id;
        if ($("projectIdInput") && !$("projectIdInput").value.trim()) {
          $("projectIdInput").value = res.project_id;
        }
      }
      if (asStyle) {
        library.addStyle({artifact_id:res.artifact_id,source_project_id:res.project_id || projectId});
        syncRailUI();
      } else if (state.studioRefs.length < 4) {
        state.studioRefs.push({
          type: "staged",
          inputId: res.input_id,
          artifactId: res.artifact_id || "",
          preview: dataUrl,
        });
      }
    }
    notice("");
    syncRailUI();
  } catch (e) {
    notice(e.message);
  }
}

async function resolveInputRefForSubmit(ref) {
  if (ref.artifactId) {
    return { artifact_id: ref.artifactId };
  }
  if (ref.type === "staged" && ref.inputId) {
    return { input_id: ref.inputId };
  }
  if (ref.type === "work" && ref.sourceCallId) {
    return { source_call_id: ref.sourceCallId, output_idx: ref.outputIdx || 1 };
  }
  if (ref.type === "call_input" && ref.mediaCallId) {
    const dataUrl = await loadMedia(
      ref.mediaCallId,
      "input",
      ref.mediaIdx || 0,
      false,
      ref.artifactId || "",
    );
    if (!dataUrl) throw new Error("历史垫图无法读取，请重新上传参考图");
    const projectId = ($("projectIdInput")?.value || state.defaultProjectId || "").trim();
    const staged = await api("calls/inputs", "POST", {
      data_url: dataUrl,
      ...(projectId ? { project_id: projectId } : {}),
    });
    ref.type = "staged";
    ref.inputId = staged.input_id;
    ref.artifactId = staged.artifact_id || "";
    ref.preview = dataUrl;
    return staged.artifact_id ? { artifact_id: staged.artifact_id } : { input_id: staged.input_id };
  }
  throw new Error("无效的参考图项");
}

async function submitStudioTask() {
  if (state.submitting) return;
  const prompt = ($("promptInput").value || "").trim();
  showSubmitFeedback("");
  if (!prompt) {
    const msg = "请输入画面提示词或编辑指令";
    notice(msg);
    showSubmitFeedback(msg, "", false);
    $("promptInput").focus();
    return;
  }
  if (prompt.includes("--")) {
    const msg = "请勿在提示词中手写 -- 参数后缀，请通过下方胶囊与「更多」面板设置";
    notice(msg);
    showSubmitFeedback(msg, "UNSUPPORTED_PARAMETER", true);
    return;
  }
  let execution;
  try { execution = library.route(); }
  catch (error) { notice(error.message); showSubmitFeedback(error.message, "UNSUPPORTED_PARAMETER", true); return; }
  if (execution.action === "edit" && !state.studioRefs.length) {
    const msg = "请先指定要编辑的原图";
    notice(msg);
    showSubmitFeedback(msg, "", false);
    return;
  }
  if (!state.imageMcpSsot) {
    notice("Image MCP SSOT 未就绪，已禁止绕过 Image MCP 直连提交。", true);
    return;
  }
  state.submitting = true;
  syncRailUI();
  notice("正在提交创作任务…");
  try {
    const inputs = [];
    for (const ref of state.studioRefs) {
      inputs.push(await resolveInputRefForSubmit(ref));
    }
    const stylize = Number($("stylizeInput").value || 0);
    const weird = Number($("weirdInput").value || 0);
    const chaos = Number($("chaosInput").value || 0);
    const sref = ($("srefInput").value || "").trim();
    const sw = Number($("swInput").value || 100);
    const no = ($("negInput").value || "").trim();
    const personalize = ($("pInput").value || "").trim();

    const params = {
      aspect_ratio: state.selectedRatio,
      speed: state.selectedSpeed,
      raw: state.rawOn,
      thinking: execution.model === "midjourney-v9" && state.thinkingOn,
      stylize,
    };
    if (weird > 0) params.weird = weird;
    if (chaos > 0) params.chaos = chaos;
    if (sref) {
      params.sref = sref;
      params.sw = sw;
    }
    if (no) params.no = no;
    if (personalize) params.personalize = personalize;
    Object.assign(params,execution.params);

    const projectId = ($("projectIdInput")?.value || state.defaultProjectId || "").trim();
    const res = await api("calls/submit", "POST", {
      operation_id: crypto.randomUUID(),
      ...(projectId ? { project_id: projectId } : {}),
      account_id: $("accountSelect").value || "",
      model_id: execution.model,
      selected_model: state.selectedModel,
      mode: execution.action,
      prompt,
      params,
      inputs,
    });
    if (res?.project_id) {
      state.defaultProjectId = res.project_id;
      if ($("projectIdInput") && !$("projectIdInput").value.trim()) {
        $("projectIdInput").value = res.project_id;
      }
    }
    if (res?.call?.call_id) {
      state.activeTaskId = res.call.call_id;
      state.selectedCellIdx = 0;
      state.stageView = "quad";
    }
    await refreshCallsOnly();
    notice("任务已提交入队");
    ensurePolling();
  } catch (e) {
    notice(e.message);
    showSubmitFeedback(e.message, e.code || "", true);
  } finally {
    state.submitting = false;
    syncRailUI();
  }
}

async function downloadSelectedCandidate() {
  const t = activeTask();
  if (!t || t.call.state !== "succeeded" || !(t.call.outputs?.length > 0)) return;
  const idx = state.selectedCellIdx + 1;
  const artId = candidateArtifactId(t, idx);
  const btn = $("downloadCellBtn");
  btn.disabled = true;
  try {
    const fullUrl = await loadMedia(t.call.call_id, "output", idx, false, artId);
    if (!fullUrl) throw new Error("原图读取失败");
    const ext = fullUrl.startsWith("data:image/png") ? "png" : "jpg";
    const a = document.createElement("a");
    a.href = fullUrl;
    a.download = `${t.call.call_id}-${idx}.${ext}`;
    document.body.appendChild(a);
    a.click();
    a.remove();
  } catch (e) {
    notice(e.message);
  } finally {
    btn.disabled = false;
  }
}

/* ==================== PAGE 3: 渠道管理 ==================== */
function accountStatusText(a) {
  if (!a.enabled) return "已停用";
  if (a.pause_reason) return a.pause_reason;
  if (a.slot_state === "ready") return "槽位就绪";
  return a.slot_state || "stopped";
}

function accountStatusClass(a) {
  if (!a.enabled) return "";
  if (a.pause_reason) return "warn";
  if (a.slot_state === "ready") return "ok";
  return "";
}

function openAccountDialog(account = null) {
  state.editAccount = account;
  $("dlg-title").textContent = account ? "编辑会员账号" : "新增 Midjourney 会员账号";
  $("f-label").value = account?.label || "";
  $("f-priority").value = account?.priority || 100;
  $("f-proxy").value = account?.proxy_url || "";
  $("f-proxy").disabled = Boolean(account);
  $("f-enabled").value = String(account?.enabled ?? true);
  $("dialog-error").textContent = "";
  $("acct-dialog").showModal();
}

async function accountAction(a, route, fields, method = "POST") {
  await api(
    "accounts/" + encodeURIComponent(a.account_id) + "/" + route,
    method,
    mutation(a.revision, fields),
  );
  await render();
}

async function openDesktopWindow(focusAccount = null, pauseQueue = true) {
  const popup = window.open("about:blank", "_blank");
  try {
    if (focusAccount) {
      await api(
        "accounts/" + encodeURIComponent(focusAccount.account_id) + "/desktop/focus",
        "POST",
        mutation(focusAccount.revision, { pause_queue: pauseQueue }),
      );
    } else if (!state.desktop.open) {
      const autoAcct =
        state.accounts.find((a) => a.account_id === state.desktop.focus_account_id && a.enabled && !a.archived) ||
        state.accounts.find((a) => a.enabled && !a.archived);
      try {
        await api(
          "desktop/open",
          "POST",
          mutation(state.desktop.revision || 1, autoAcct ? { account_id: autoAcct.account_id } : {}),
        );
      } catch (err) {
        if (!autoAcct) throw err;
        await api("desktop/open", "POST", mutation(state.desktop.revision || 1));
      }
    }
    if (popup && !popup.closed) {
      popup.opener = null;
      popup.location.href = "/apps/midjourney/desktop/";
    } else {
      window.open("/apps/midjourney/desktop/", "_blank", "noopener");
    }
    await render();
  } catch (e) {
    if (popup && !popup.closed) popup.close();
    throw e;
  }
}

function renderDesktopBanner() {
  const enabledSlots = state.accounts.filter((a) => a.enabled).length;
  const focusId = state.desktop.focus_account_id || "";
  const focusAcct = state.accounts.find((a) => a.account_id === focusId);
  const focusLabel = focusAcct ? focusAcct.label : focusId || "未聚焦";
  const isOpen = Boolean(state.desktop.open);
  return `<div class="desktop-banner ${isOpen ? "" : "closed"}">
    <div>
      <strong>${isOpen ? "KasmVNC 远程浏览器桌面已开启" : "KasmVNC 远程浏览器桌面已就绪"}</strong>
      <span class="desktop-meta">活跃槽位 <span class="num">${enabledSlots} / ${esc(state.maxSlots)}</span> · 当前聚焦：${esc(focusLabel)}</span>
    </div>
    <div class="bar-group">
      <button type="button" class="btn" id="btnOpenDesktopGlobal">${isOpen ? "打开远程桌面窗口" : "开启并打开远程桌面"}</button>
      ${isOpen ? `<button type="button" class="btn" id="btnCloseDesktopGlobal">关闭远程桌面</button>` : ""}
      <button type="button" class="btn primary" id="btnCreateAccount">+ 新增会员账号</button>
    </div>
  </div>`;
}

function bindDesktopBannerEvents() {
  const openBtn = $("btnOpenDesktopGlobal");
  if (openBtn) {
    openBtn.onclick = async () => {
      openBtn.disabled = true;
      try {
        await openDesktopWindow(null, false);
      } catch (e) {
        notice(e.message);
      } finally {
        openBtn.disabled = false;
      }
    };
  }
  const closeBtn = $("btnCloseDesktopGlobal");
  if (closeBtn) {
    closeBtn.onclick = async () => {
      closeBtn.disabled = true;
      try {
        await api("desktop/close", "POST", mutation(state.desktop.revision));
        await render();
      } catch (e) {
        notice(e.message);
      } finally {
        closeBtn.disabled = false;
      }
    };
  }
  const addBtn = $("btnCreateAccount");
  if (addBtn) {
    addBtn.onclick = () => openAccountDialog(null);
  }
}

const POLICY_FIELDS = {
  min_submit_gap_seconds: ["最小提交间隔（秒）", 12],
  max_inflight_jobs: ["最大在途任务", 1],
  daily_submit_limit: ["每日提交上限（0 为不限）", 0],
  rate_limit_pause_threshold: ["429 暂停阈值", 1],
  cooldown_minutes: ["冷却分钟数", 0],
  post_takeover_grace_seconds: ["接管结束宽限秒数", 0],
};

async function renderManageAccountDetail(id, serial) {
  const { account: a } = await api("accounts/" + encodeURIComponent(id));
  if (serial !== renderSerial) return;
  updateBreadcrumb();
  const takeover = Boolean(a.pause?.holds?.human_operating);
  const manualPaused = Boolean(a.pause?.holds?.manual);
  const blocks = Object.keys(a.pause?.blocks || {});

  const container = $("manageView");
  container.innerHTML =
    renderDesktopBanner() +
    `<div class="manage-toolbar">
      <button type="button" class="btn" id="btnBackToAccounts">← 返回账号与槽位列表</button>
      <div class="bar-group">
        <button type="button" class="btn" id="btnEditAccountMeta">编辑名称 / 优先级 / 启停</button>
      </div>
    </div>
    <div class="detail-stack">
      <section class="panel-card">
        <div class="panel-head">
          <div class="panel-title-row">
            <strong class="panel-title">${esc(a.label)}</strong>
            <span class="spec-chip ${accountStatusClass(a)}">${esc(accountStatusText(a))}</span>
            <span class="spec-chip num">优先级 ${esc(a.priority)}</span>
          </div>
          <button type="button" class="btn" id="btnRefreshAccount">只读刷新资格</button>
        </div>
        <div class="fact-row num">
          <div>
            <div class="fact-label">套餐与资格</div>
            <strong>${esc(a.cached?.plan_type || "待刷新")}</strong>
            <div class="fact-sub ${a.cached?.can_relax ? "ok" : ""}">Relax ${a.cached?.can_relax ? "可用" : "不可用"}</div>
          </div>
          <div>
            <div class="fact-label">今日提交</div>
            <strong>${esc(a.today_count)} 次</strong>
            <div class="fact-sub">最小间隔 ${esc(a.policy?.min_submit_gap_seconds ?? 12)}s</div>
          </div>
          <div>
            <div class="fact-label">未决任务</div>
            <strong>${a.counts_unavailable ? "暂不可用" : esc(a.pending_count)}</strong>
            <div class="fact-sub">排队 ${esc(a.state_counts?.queued ?? 0)} · 待核对 ${esc(a.state_counts?.acceptance_unknown ?? 0)}</div>
          </div>
        </div>
        <dl class="kv-grid">
          <dt>账号标识</dt><dd>${esc(a.account_id)}</dd>
          <dt>浏览器槽位状态</dt><dd>${esc(a.slot_state)}</dd>
          <dt>出口 IP / 地区</dt><dd>${esc(a.cached?.egress_ip || "待探测")} / ${esc(a.cached?.egress_region || "—")}</dd>
          <dt>会话更新时间</dt><dd>${esc(a.cached?.refreshed_at || "—")}</dd>
        </dl>
        ${
          blocks.length
            ? `<div class="reason-chips">${blocks
                .map((reason) => {
                  const cooldownBtn =
                    reason === "rate_limited" || reason === "cloudflare_challenge"
                      ? `<button type="button" class="btn sm" data-cooldown-clear="${esc(reason)}">直接清除冷却 (${esc(reason)})</button>`
                      : "";
                  return `<button type="button" class="btn sm" data-clear-block="${esc(reason)}">核验后清除 ${esc(reason)}</button>${cooldownBtn}`;
                })
                .join("")}</div>`
            : ""
        }
      </section>

      <section class="panel-card">
        <strong class="panel-title">单账号人工接管与远程桌面聚焦</strong>
        <p class="help-note">仅暂停当前账号队列，其余会员槽位照常服务。结束接管不会自动清除风控阻塞原因。</p>
        <div class="bar-group">
          <button type="button" class="btn" id="btnTakeover">${takeover ? "结束人工接管" : "开始人工接管"}</button>
          <button type="button" class="btn" id="btnManualPause">${manualPaused ? "解除手动暂停" : "手动暂停队列"}</button>
          <label class="check"><input type="checkbox" id="chkPauseOnFocus" checked />聚焦桌面时自动暂停本号队列</label>
          <button type="button" class="btn primary" id="btnFocusDesktop">打开并聚焦桌面</button>
        </div>
      </section>

      <section class="panel-card">
        <strong class="panel-title">独立出口代理</strong>
        <p class="help-note">默认出口：${esc(state.proxies?.default || "—")}；允许主机：${esc((state.proxies?.allowed_hosts || []).join(", ") || "—")}（端口 ${esc(state.proxies?.min_port ?? 1080)}–${esc(state.proxies?.max_port ?? 1099)}）。修改前须先暂停或接管本账号，且结清全部未决任务。</p>
        <label class="field">
          <span>代理地址 (proxy_url)</span>
          <input id="inpProxyUrl" value="${esc(a.proxy_url || "")}" placeholder="${esc(state.proxies?.default || "留空使用默认出口")}" />
        </label>
        <div class="bar-group help-note">
          <button type="button" class="btn" id="btnProbeProxy">只读探测出口</button>
          <button type="button" class="btn primary" id="btnSaveProxy">保存出口设置</button>
          <span id="txtProbeResult" class="num muted-caption"></span>
        </div>
      </section>

      <section class="panel-card">
        <strong class="panel-title">调度与风控策略</strong>
        <form id="formAccountPolicy">
          <div class="form-grid">
            ${Object.entries(POLICY_FIELDS)
              .map(
                ([key, [label, min]]) =>
                  `<label class="field"><span>${esc(label)}</span><input name="${esc(key)}" type="number" min="${min}" value="${esc(a.policy?.[key] ?? min)}" required /></label>`,
              )
              .join("")}
            <label class="field">
              <span>默认速度</span>
              <select name="default_speed">
                ${["fast", "relax", "turbo"]
                  .map(
                    (sp) =>
                      `<option value="${sp}" ${a.policy?.default_speed === sp ? "selected" : ""}>${sp}</option>`,
                  )
                  .join("")}
              </select>
            </label>
            <label class="field">
              <span>极速模式许可</span>
              <select name="allow_turbo">
                <option value="false" ${!a.policy?.allow_turbo ? "selected" : ""}>禁止 Turbo</option>
                <option value="true" ${a.policy?.allow_turbo ? "selected" : ""}>允许 Turbo</option>
              </select>
            </label>
          </div>
          <button type="submit" class="btn primary">保存风控策略</button>
        </form>
      </section>

      <section class="panel-card">
        <strong class="panel-title">计数与归档治理</strong>
        <p class="help-note">归档前须先停用账号并结清全部未决任务；历史调用与审计日志长期保留。</p>
        <div class="bar-group">
          <button type="button" class="btn" id="btnResetCounters">重置今日计数</button>
          <button type="button" class="btn danger" id="btnArchiveAccount">归档此会员账号</button>
        </div>
      </section>
    </div>`;

  bindDesktopBannerEvents();
  $("btnBackToAccounts").onclick = () => goRoute(ROOT + "manage");
  $("btnEditAccountMeta").onclick = () => openAccountDialog(a);
  $("btnRefreshAccount").onclick = async () => {
    $("btnRefreshAccount").disabled = true;
    try {
      await api("accounts/" + encodeURIComponent(id) + "/refresh", "POST", {});
      await render();
    } catch (e) {
      notice(e.message);
    } finally {
      if ($("btnRefreshAccount")) $("btnRefreshAccount").disabled = false;
    }
  };
  $("btnTakeover").onclick = async () => {
    try {
      await accountAction(a, "takeover", { action: takeover ? "end" : "start" });
    } catch (e) {
      notice(e.message);
    }
  };
  $("btnManualPause").onclick = async () => {
    try {
      await accountAction(a, "action", { action: manualPaused ? "resume" : "pause" });
    } catch (e) {
      notice(e.message);
    }
  };
  $("btnFocusDesktop").onclick = async () => {
    $("btnFocusDesktop").disabled = true;
    try {
      await openDesktopWindow(a, $("chkPauseOnFocus").checked);
    } catch (e) {
      notice(e.message);
    } finally {
      if ($("btnFocusDesktop")) $("btnFocusDesktop").disabled = false;
    }
  };
  $("btnProbeProxy").onclick = async () => {
    $("btnProbeProxy").disabled = true;
    try {
      const res = await api("egress/probe", "POST", {
        proxy_url: $("inpProxyUrl").value.trim(),
      });
      $("txtProbeResult").textContent = JSON.stringify(res.egress);
    } catch (e) {
      notice(e.message);
    } finally {
      if ($("btnProbeProxy")) $("btnProbeProxy").disabled = false;
    }
  };
  $("btnSaveProxy").onclick = async () => {
    try {
      await accountAction(
        a,
        "credential",
        { proxy_url: $("inpProxyUrl").value.trim() },
        "PUT",
      );
    } catch (e) {
      notice(e.message);
    }
  };
  $("btnResetCounters").onclick = async () => {
    try {
      await accountAction(a, "action", { action: "counters_reset" });
    } catch (e) {
      notice(e.message);
    }
  };
  $("btnArchiveAccount").onclick = async () => {
    if (!confirm("确认归档该会员账号并回收其浏览器槽位目录？历史调用与审计记录将继续保留。")) return;
    try {
      await api("accounts/" + encodeURIComponent(id), "DELETE", mutation(a.revision));
      goRoute(ROOT + "manage");
    } catch (e) {
      notice(e.message);
    }
  };
  container.querySelectorAll("[data-clear-block]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        await accountAction(a, "action", {
          action: "clear_block",
          reason: btn.dataset.clearBlock,
        });
      } catch (e) {
        notice(e.message);
      }
    };
  });
  container.querySelectorAll("[data-cooldown-clear]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        await accountAction(a, "action", {
          action: "cooldown_clear",
          reason: btn.dataset.cooldownClear,
        });
      } catch (e) {
        notice(e.message);
      }
    };
  });
  $("formAccountPolicy").onsubmit = async (ev) => {
    ev.preventDefault();
    const submitter = ev.submitter;
    if (submitter) submitter.disabled = true;
    try {
      const fd = Object.fromEntries(new FormData(ev.target));
      const nextPolicy = { ...a.policy };
      for (const key of Object.keys(POLICY_FIELDS)) {
        nextPolicy[key] = Number(fd[key]);
      }
      nextPolicy.default_speed = fd.default_speed;
      nextPolicy.allow_turbo = fd.allow_turbo === "true";
      await accountAction(a, "policy", { policy: nextPolicy }, "PUT");
      notice("风控策略已保存");
    } catch (e) {
      notice(e.message);
    } finally {
      if (submitter) submitter.disabled = false;
    }
  };
}

async function renderManageOverview(serial) {
  const container = $("manageView");
  const subTabsHtml = `<div class="manage-toolbar">
    <div class="sub-tabs" id="manageSubTabs">
      <button type="button" class="sub-tab ${state.manageSub === "accounts" ? "active" : ""}" data-msub="accounts">账号与槽位 (${state.accounts.length})</button>
      <button type="button" class="sub-tab ${state.manageSub === "calls" ? "active" : ""}" data-msub="calls">调用与对账记录</button>
      <button type="button" class="sub-tab ${state.manageSub === "audit" ? "active" : ""}" data-msub="audit">审计日志</button>
      <button type="button" class="sub-tab ${state.manageSub === "models" ? "active" : ""}" data-msub="models">模型目录</button>
    </div>
    <span class="num muted-caption">默认出口：${esc(state.proxies?.default || "未配置")}</span>
  </div>`;

  if (state.manageSub === "accounts") {
    const cards = state.accounts.length
      ? `<div class="acct-grid">${state.accounts
          .map((a) => {
            const proxyText =
              a.proxy_url || (state.proxies?.default ? `默认出口 (${state.proxies.default})` : "默认出口");
            const takeover = Boolean(a.pause?.holds?.human_operating);
            const defaultSpeed = String(a.policy?.default_speed || "fast").toLowerCase();
            const speedOptions = a.policy?.allow_turbo || defaultSpeed === "turbo" ? ["fast", "relax", "turbo"] : ["fast", "relax"];
            return `<article class="panel-card">
              <div class="panel-head">
                <div class="panel-title-row">
                  <strong class="panel-title"><a href="${ROOT}accounts/${encodeURIComponent(a.account_id)}">${esc(a.label)}</a></strong>
                  <span class="spec-chip ${accountStatusClass(a)}">${esc(accountStatusText(a))}</span>
                  <span class="spec-chip ${defaultSpeed === "fast" ? "ok" : ""}">默认 ${esc(speedDisplay(defaultSpeed))}</span>
                  <span class="spec-chip num">优先级 ${esc(a.priority)}</span>
                </div>
                <div class="bar-group">
                  <button type="button" class="btn sm" data-refresh-acct="${esc(a.account_id)}">只读刷新</button>
                  <button type="button" class="btn sm primary" data-focus-acct="${esc(a.account_id)}">打开并聚焦桌面</button>
                </div>
              </div>
              <div class="fact-row num">
                <div>
                  <div class="fact-label">套餐与资格</div>
                  <strong>${esc(a.cached?.plan_type || "待刷新")}</strong>
                  <div class="fact-sub ${a.cached?.can_relax ? "ok" : ""}">Relax ${a.cached?.can_relax ? "可用" : "不可用"}</div>
                </div>
                <div>
                  <div class="fact-label">今日提交</div>
                  <strong>${esc(a.today_count)} 次</strong>
                  <div class="fact-sub">最小间隔 ${esc(a.policy?.min_submit_gap_seconds ?? 12)}s</div>
                </div>
                <div>
                  <div class="fact-label">未决任务</div>
                  <strong>${a.counts_unavailable ? "暂不可用" : esc(a.pending_count)}</strong>
                  <div class="fact-sub">排队 ${esc(a.state_counts?.queued ?? 0)} · 待核对 ${esc(a.state_counts?.acceptance_unknown ?? 0)}</div>
                </div>
              </div>
              <div class="panel-foot">
                <span class="num">出口：${esc(proxyText)}</span>
                <div class="bar-group">
                  <select class="select sm" data-default-speed="${esc(a.account_id)}" aria-label="默认速度">
                    ${speedOptions
                      .map(
                        (sp) =>
                          `<option value="${sp}" ${defaultSpeed === sp ? "selected" : ""}>默认 ${esc(speedDisplay(sp))}</option>`,
                      )
                      .join("")}
                  </select>
                  <button type="button" class="btn sm" data-toggle-takeover="${esc(a.account_id)}">${takeover ? "结束接管" : "人工接管"}</button>
                  <a class="btn sm" href="${ROOT}accounts/${encodeURIComponent(a.account_id)}">风控与详情</a>
                </div>
              </div>
            </article>`;
          })
          .join("")}</div>`
      : `<section class="panel-card">暂无会员账号，请点击右上角「+ 新增会员账号」。</section>`;

    container.innerHTML = renderDesktopBanner() + subTabsHtml + cards;
    bindDesktopBannerEvents();
    container.querySelectorAll("[data-focus-acct]").forEach((btn) => {
      const acct = state.accounts.find((x) => x.account_id === btn.dataset.focusAcct);
      if (acct) {
        btn.onclick = async () => {
          btn.disabled = true;
          try {
            await openDesktopWindow(acct, true);
          } catch (e) {
            notice(e.message);
          } finally {
            btn.disabled = false;
          }
        };
      }
    });
    container.querySelectorAll("[data-refresh-acct]").forEach((btn) => {
      btn.onclick = async () => {
        btn.disabled = true;
        try {
          await api("accounts/" + encodeURIComponent(btn.dataset.refreshAcct) + "/refresh", "POST", {});
          await render();
        } catch (e) {
          notice(e.message);
        } finally {
          btn.disabled = false;
        }
      };
    });
    container.querySelectorAll("[data-default-speed]").forEach((sel) => {
      const acct = state.accounts.find((x) => x.account_id === sel.dataset.defaultSpeed);
      if (acct) {
        sel.onchange = async () => {
          const prev = String(acct.policy?.default_speed || "fast").toLowerCase();
          const nextSpeed = sel.value;
          if (nextSpeed === prev) return;
          sel.disabled = true;
          try {
            const nextPolicy = { ...(acct.policy || {}), default_speed: nextSpeed };
            await accountAction(acct, "policy", { policy: nextPolicy }, "PUT");
            notice(`默认速度已切换为 ${speedDisplay(nextSpeed)}`);
          } catch (e) {
            sel.value = prev;
            notice(e.message);
          } finally {
            sel.disabled = false;
          }
        };
      }
    });
    container.querySelectorAll("[data-toggle-takeover]").forEach((btn) => {
      const acct = state.accounts.find((x) => x.account_id === btn.dataset.toggleTakeover);
      if (acct) {
        btn.onclick = async () => {
          btn.disabled = true;
          try {
            const active = Boolean(acct.pause?.holds?.human_operating);
            await accountAction(acct, "takeover", { action: active ? "end" : "start" });
          } catch (e) {
            notice(e.message);
          } finally {
            btn.disabled = false;
          }
        };
      }
    });
    return;
  }

  if (state.manageSub === "calls" || state.manageSub === "audit") {
    const kind = state.manageSub;
    const result = await fetchRecords(kind, {
      account_id: state.manageFilter,
      limit: 100,
      ...(kind === "calls" ? { exclude_hidden: false } : {}),
    });
    if (serial !== renderSerial) return;
    const filterSelect = `<div class="panel-head">
      <strong class="panel-title">${kind === "calls" ? "调用与异常对账台账" : "账号与桌面操作审计"}</strong>
      <div class="bar-group">
        <select id="manageRecordAcctFilter" class="select" aria-label="按账号筛选记录">
          <option value="">全部账号（含已归档）</option>
          ${state.accounts
            .map(
              (a) =>
                `<option value="${esc(a.account_id)}" ${a.account_id === state.manageFilter ? "selected" : ""}>${esc(a.label)}</option>`,
            )
            .join("")}
        </select>
      </div>
    </div>`;

    const countsLine =
      kind === "calls"
        ? `<p class="help-note num">状态统计：${esc(JSON.stringify(result.state_counts || {}))}</p>`
        : "";

    const rowsHtml =
      kind === "calls"
        ? (result.items || [])
            .map((item) => {
              const badge = callStatusBadge(item);
              const gpu = item.params?.gpu_minutes ? `${item.params.gpu_minutes} gpu_min` : "0 gpu_min";
              const canReconcile = item.call.state === "acceptance_unknown";
              return `<tr>
                <td>${esc(item.call.call_id)} · ${esc(formatTime(item.created_at))}</td>
                <td>${esc(item.account_label)}</td>
                <td>${esc(item.model_id)} · ${esc(item.capability_id)} · ${esc(speedDisplay(item.speed))}</td>
                <td>${esc(gpu)}</td>
                <td>
                  <span class="spec-chip ${badge.cls}">${esc(badge.text)}</span>
                  ${item.call.reason_code ? `<span class="muted-caption">${esc(formatCallReason(item.call.reason_code))}</span>` : ""}
                  ${
                    canReconcile
                      ? `<button type="button" class="btn sm primary" data-reconcile-call="${esc(item.call.call_id)}" data-reconcile-rev="${esc(item.call.revision)}">人工对账</button>`
                      : ""
                  }
                </td>
              </tr>`;
            })
            .join("")
        : (result.items || [])
            .map(
              (item) => `<tr>
                <td>${esc(formatTime(item.at))}</td>
                <td>${esc(item.account_label || item.account_id || "渠道级")}</td>
                <td>${esc(item.actor)}</td>
                <td>${esc(item.action)} · ${esc(JSON.stringify(item.detail))}</td>
              </tr>`,
            )
            .join("");

    const headers =
      kind === "calls"
        ? ["调用编号 / 时间", "会员账号", "模型 / 能力 / 速度", "估算耗时", "状态与对账"]
        : ["时间", "会员账号", "操作人", "动作摘要"];

    container.innerHTML =
      renderDesktopBanner() +
      subTabsHtml +
      `<section class="panel-card">
        ${filterSelect}
        ${countsLine}
        <div class="table-wrap">
          <table class="num">
            <thead><tr>${headers.map((h) => `<th>${esc(h)}</th>`).join("")}</tr></thead>
            <tbody>${rowsHtml}</tbody>
          </table>
        </div>
        ${(result.items || []).length ? "" : `<p class="help-note">暂无记录</p>`}
      </section>`;

    bindDesktopBannerEvents();
    $("manageRecordAcctFilter").onchange = () => {
      const val = $("manageRecordAcctFilter").value;
      goRoute(ROOT + kind + (val ? "?account=" + encodeURIComponent(val) : ""));
    };
    container.querySelectorAll("[data-reconcile-call]").forEach((btn) => {
      btn.onclick = () => {
        state.reconcileTarget = {
          callId: btn.dataset.reconcileCall,
          revision: Number(btn.dataset.reconcileRev || "1"),
        };
        $("reconcile-call-meta").textContent = `调用编号：${state.reconcileTarget.callId}（版本 r${state.reconcileTarget.revision}）`;
        $("r-action").value = "bind_job";
        $("r-job").value = "";
        $("r-job-wrap").hidden = false;
        $("reconcile-error").textContent = "";
        $("reconcile-dialog").showModal();
      };
    });
    return;
  }

  const modelsDoc = await api("models");
  if (serial !== renderSerial) return;
  const caps = Array.isArray(modelsDoc?.capabilities) ? modelsDoc.capabilities : [];
  container.innerHTML =
    renderDesktopBanner() +
    subTabsHtml +
    `<section class="panel-card">
      <strong class="panel-title">渠道模型能力目录</strong>
      <div class="table-wrap">
        <table class="num">
          <thead><tr><th>模型标识</th><th>能力标识</th><th>操作类型</th><th>准入状态</th></tr></thead>
          <tbody>
            ${caps
              .map(
                (c) => `<tr>
                  <td>${esc(c.model_id)}</td>
                  <td>${esc(c.capability_id)}</td>
                  <td>${esc(c.operation)}</td>
                  <td><span class="spec-chip ${c.execution_state === "enabled" ? "ok" : "warn"}">${esc(c.execution_state)}</span></td>
                </tr>`,
              )
              .join("")}
          </tbody>
        </table>
      </div>
      ${caps.length ? "" : `<p class="help-note">当前环境未挂载静态能力目录文件，管理面创作工作台仍支持直连提交。</p>`}
    </section>`;
  bindDesktopBannerEvents();
}

/* ==================== ROUTING & POLLING ==================== */
function getRoute() {
  if (currentRoute && currentRoute.startsWith(ROOT)) return currentRoute;
  const navPath = window.$wujie?.props?.appSDK?.navigation?.get?.()?.path;
  if (typeof navPath === "string" && navPath.length > 0) {
    return ROOT + navPath.replace(/^\//, "");
  }
  return location.hash && location.hash.startsWith(ROOT) ? location.hash : ROOT;
}

function applyRouteToState(hash) {
  const clean = hash.startsWith(ROOT) ? hash.slice(ROOT.length) : "";
  const [path, query = ""] = clean.split("?");
  const acctFilter = new URLSearchParams(query).get("account") || "";
  if (acctFilter && !/^(default|acct_[a-f0-9]{8})$/.test(acctFilter)) {
    state.manageFilter = "";
  } else {
    state.manageFilter = acctFilter;
  }

  state.detailAccountId = "";
  if (!path || path === "studio") {
    state.page = "studio";
  } else if (path === "works") {
    state.page = "works";
  } else if (path === "styles") {
    state.page = "styles";
  } else if (path === "manage") {
    state.page = "manage";
    state.manageSub = "accounts";
  } else if (/^accounts\/(default|acct_[a-f0-9]{8})$/.test(path)) {
    state.page = "manage";
    state.manageSub = "accounts";
    state.detailAccountId = path.split("/")[1];
  } else if (path === "calls" || path === "audit" || path === "models") {
    state.page = "manage";
    state.manageSub = path;
  } else {
    state.page = "studio";
  }
}

function goRoute(targetHash) {
  const next = targetHash && targetHash.startsWith(ROOT) ? targetHash : ROOT;
  currentRoute = next;
  const subPath = "/" + next.slice(ROOT.length);
  const nav = window.$wujie?.props?.appSDK?.navigation;
  if (nav?.request) {
    nav.request({ target: "app", path: subPath }).catch((err) => {
      if (!isHiddenError(err)) notice(err.message);
    });
  } else if (location.hash !== next) {
    location.hash = next;
    return;
  }
  render();
}

async function refreshCallsOnly() {
  const res = await fetchRecords("calls", { limit: 100, exclude_hidden: true });
  state.calls = Array.isArray(res.items) ? res.items : [];
  state.stateCounts = res.state_counts || {};
  syncDefaultProjectId(res);
  const firstStudio = state.calls.find(isStudioStripItem);
  if (!state.activeTaskId && firstStudio) {
    state.activeTaskId = firstStudio.call.call_id;
      syncRailUI();
      renderStage();
  } else {
    syncRailUI();
    renderStage();
  }
  renderWorks();
}

let dashboardHidden = false;

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
}

function ensurePolling() {
  if (dashboardHidden) {
    stopPolling();
    return;
  }
  const hasActive = state.calls.some((x) => isRunningState(x.call.state));
  if (!hasActive) {
    stopPolling();
    return;
  }
  if (!pollTimer) {
    pollTimer = setInterval(async () => {
      if (dashboardHidden) {
        stopPolling();
        return;
      }
      try {
        await refreshCallsOnly();
        ensurePolling();
      } catch {
        // Transient poll errors do not interrupt UI interaction.
      }
    }, 3000);
  }
}

let initialHydrated = false;

async function render() {
  const serial = ++renderSerial;
  applyRouteToState(getRoute());
  syncPageContainers();
  if (dashboardHidden) return;
  if (state.page === "styles") return library.open();
  try {
    const [accountsDoc, desktopDoc, proxiesDoc, callsDoc] = await Promise.all([
      api("accounts/search", "POST", {}),
      api("desktop"),
      api("proxies").catch(() => state.proxies),
      fetchRecords("calls", { limit: 100, exclude_hidden: true }),
    ]);
    if (serial !== renderSerial) return;
    state.accounts = accountsDoc.accounts || [];
    state.maxSlots = accountsDoc.max_active_slots || 4;
    state.maxAccounts = accountsDoc.max_accounts || 16;
    state.imageMcpSsot = accountsDoc.image_mcp_ssot !== false;
    state.desktop = desktopDoc || {};
    state.proxies = proxiesDoc;
    state.calls = Array.isArray(callsDoc.items) ? callsDoc.items : [];
    state.stateCounts = callsDoc.state_counts || {};
    syncDefaultProjectId(callsDoc);

    populateAccountSelects();

    if (!initialHydrated) {
      initialHydrated = true;
      const firstStudio = state.calls.find(isStudioStripItem);
      if (firstStudio) {
        state.activeTaskId = firstStudio.call.call_id;
      syncRailUI();
      renderStage();
      } else {
        syncRailUI();
        renderStage();
      }
    } else {
      syncRailUI();
      renderStage();
    }
    renderWorks();

    if (state.page === "manage") {
      if (state.detailAccountId) {
        await renderManageAccountDetail(state.detailAccountId, serial);
      } else {
        await renderManageOverview(serial);
      }
    }
    ensurePolling();
    if (serial === renderSerial) {
      syncHeight();
    }
  } catch (e) {
    if (serial === renderSerial && !isHiddenError(e)) {
      notice(e.message);
    }
  }
}

/* ==================== GLOBAL EVENTS & POPOVERS ==================== */
document.addEventListener("click", (e) => {
  const link = e.target.closest?.("a");
  if (link && link.hash && link.hash.startsWith(ROOT)) {
    e.preventDefault();
    goRoute(link.hash);
    return;
  }

  if (e.target.closest("[data-close-feedback]")) {
    showSubmitFeedback("");
    return;
  }

  if (e.target.closest("[data-back-manage]")) {
    goRoute(ROOT + "manage");
    return;
  }

  const pageBtn = e.target.closest("[data-page]");
  if (pageBtn) {
    const p = pageBtn.dataset.page;
    goRoute(ROOT + (p === "studio" ? "studio" : p));
    return;
  }

  const msub = e.target.closest("[data-msub]");
  if (msub) {
    const sub = msub.dataset.msub;
    goRoute(ROOT + (sub === "accounts" ? "manage" : sub));
    return;
  }

  const stBtn = e.target.closest("[data-st]");
  if (stBtn) {
    state.worksStatus = stBtn.dataset.st;
    renderWorks();
    return;
  }

  const modeBtn = e.target.closest("[data-mode]");
  if (modeBtn) {
    library.switchMode(modeBtn.dataset.mode);
    syncRailUI();
    return;
  }

  if (e.target.closest("#pillRaw")) {
    state.rawOn = !state.rawOn;
    syncRailUI();
    return;
  }
  if (e.target.closest("#pillThinking")) {
    state.thinkingOn = !state.thinkingOn;
    syncRailUI();
    return;
  }
  if (e.target.closest("#openHistoryDrawerBtn")) {
    const d = $("historyDrawer");
    d.hidden = !d.hidden;
    return;
  }
  if (e.target.closest("#tileAddBtn")) {
    $("localFileInput").click();
    return;
  }
  if (e.target.closest("#clearRefsBtn")) {
    state.studioRefs = [];
    syncRailUI();
    return;
  }
  const pickWork = e.target.closest("[data-pick-call]");
  if (pickWork) {
    if (state.studioRefs.length >= 4) {
      notice("最多支持添加 4 张参考图");
      return;
    }
    const cid = pickWork.dataset.pickCall;
    const found = state.calls.find((x) => x.call.call_id === cid);
    const artId = pickWork.dataset.pickArtifact || candidateArtifactId(found, 1);
    state.studioRefs.push({
      type: "work",
      artifactId: artId,
      sourceCallId: cid,
      outputIdx: 1,
      mediaCallId: cid,
      mediaKind: "output",
      mediaIdx: 1,
      preview: mediaCache.get(mediaKey(cid, "output", 1, true, artId)) || "",
    });
    syncRailUI();
    return;
  }

  const delRef = e.target.closest("[data-del-ref]");
  if (delRef) {
    if (library.original() && delRef.dataset.delRef === "0" && state.studioRefs.length > 1) {
      notice("请先移除其他参考图，或清空全部图片后重新指定原图");
      return;
    }
    state.studioRefs.splice(Number(delRef.dataset.delRef), 1);
    syncRailUI();
    return;
  }

  const mention = e.target.closest("[data-mention]");
  if (mention) {
    const ta = $("promptInput");
    const prefix = ta.value && !ta.value.endsWith(" ") ? ta.value + " " : ta.value;
    ta.value = prefix + mention.dataset.mention + " ";
    ta.focus();
    syncRailUI();
    return;
  }

  const cell = e.target.closest("[data-cell-idx]");
  if (cell) {
    state.selectedCellIdx = Number(cell.dataset.cellIdx);
    renderStage();
    return;
  }

  const sview = e.target.closest("[data-sview]");
  if (sview) {
    state.stageView = sview.dataset.sview;
    renderStage();
    return;
  }

  const film = e.target.closest("[data-film-call]");
  if (film) {
    const found = state.calls.find((x) => x.call.call_id === film.dataset.filmCall);
    if (found) { state.activeTaskId = found.call.call_id; state.selectedCellIdx = 0; renderStage(); }
    return;
  }

  if (e.target.closest("#editCurrentCellBtn")) {
    const cur = activeTask();
    if (!cur || cur.call.state !== "succeeded") return;
    const idx = state.selectedCellIdx + 1;
    const artId = candidateArtifactId(cur, idx);
    library.remember();
    library.beginEdit();
    state.studioRefs = [
      {
        type: "work",
        artifactId: artId,
        sourceCallId: cur.call.call_id,
        outputIdx: idx,
        mediaCallId: cur.call.call_id,
        mediaKind: "output",
        mediaIdx: idx,
        preview: mediaCache.get(mediaKey(cur.call.call_id, "output", idx, true, artId)) || "",
      },
    ];
    syncRailUI();
    return;
  }

  if (e.target.closest("#downloadCellBtn")) {
    downloadSelectedCandidate();
    return;
  }

  if (e.target.closest("#singlePrevBtn") || e.target.closest("#lightboxPrevBtn")) {
    stepSelectedCell(-1);
    return;
  }

  if (e.target.closest("#singleNextBtn") || e.target.closest("#lightboxNextBtn")) {
    stepSelectedCell(1);
    return;
  }

  const singleDot = e.target.closest("[data-single-dot]");
  if (singleDot) {
    selectCell(Number(singleDot.dataset.singleDot));
    return;
  }

  if (e.target.closest("#singleStageImg")) {
    const src = $("singleStageImg").getAttribute("src");
    if (src) {
      syncLightboxImage();
      $("lightbox-dialog").showModal();
    }
    return;
  }

  if (e.target.closest("#jumpWorksBtn")) {
    goRoute(ROOT + "works");
    return;
  }
  if (e.target.closest("#goStudioBtn")) {
    goRoute(ROOT + "studio");
    return;
  }
  if (e.target.closest("#worksCleanBtn")) {
    runCleanupDirect();
    return;
  }
  if (e.target.closest("#worksRefreshBtn")) {
    refreshCallsOnly().catch((err) => notice(err.message));
    return;
  }

  const editCard = e.target.closest("[data-edit-call]");
  if (editCard) {
    e.stopPropagation();
    const found = state.calls.find((x) => x.call.call_id === editCard.dataset.editCall);
    if (found) {
      const artId = candidateArtifactId(found, 1);
      library.remember();
      hydrateFromTask(found);
      library.beginEdit();
      state.studioRefs = [
        {
          type: "work",
          artifactId: artId,
          sourceCallId: found.call.call_id,
          outputIdx: 1,
          mediaCallId: found.call.call_id,
          mediaKind: "output",
          mediaIdx: 1,
          preview: mediaCache.get(mediaKey(found.call.call_id, "output", 1, true, artId)) || "",
        },
      ];
      syncRailUI();
      goRoute(ROOT + "studio");
    }
    return;
  }

  const openCard = e.target.closest("[data-open-call]");
  if (openCard) {
    const found = state.calls.find((x) => x.call.call_id === openCard.dataset.openCall);
    if (found) {
      state.stageView = "quad";
      state.activeTaskId = found.call.call_id;
      renderStage();
      goRoute(ROOT + "studio");
    }
  }
});

document.addEventListener("dblclick", (e) => {
  const cell = e.target.closest("[data-cell-idx]");
  if (cell) {
    state.selectedCellIdx = Number(cell.dataset.cellIdx);
    state.stageView = "single";
    renderStage();
  }
});

document.addEventListener("keydown", (e) => {
  const tag = e.target?.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || e.target?.isContentEditable) {
    return;
  }
  const lbOpen = Boolean($("lightbox-dialog")?.open);
  const inSingle = state.page === "studio" && state.stageView === "single";
  if (!lbOpen && !inSingle) return;
  if (e.key === "ArrowLeft") {
    e.preventDefault();
    stepSelectedCell(-1);
  } else if (e.key === "ArrowRight") {
    e.preventDefault();
    stepSelectedCell(1);
  } else if (e.key >= "1" && e.key <= "4") {
    const t = activeTask();
    const outCount = t?.call?.state === "succeeded" ? t.call.outputs?.length || 0 : 0;
    const idx = Number(e.key) - 1;
    if (idx < outCount) {
      e.preventDefault();
      selectCell(idx);
    }
  }
});

document.addEventListener("paste", (e) => {
  if (state.page !== "studio") return;
  const items = Array.from(e.clipboardData?.items || []);
  const files = items
    .filter((it) => it.kind === "file" && it.type.startsWith("image/"))
    .map((it) => it.getAsFile())
    .filter(Boolean);
  if (files.length > 0) {
    e.preventDefault();
    stageLocalFiles(files);
  }
});

$("modelSelect").addEventListener("change", (e) => {
  state.selectedModel = e.target.value;
  syncRailUI();
});
$("accountSelect").addEventListener("change", (e) => {
  state.selectedAccount = e.target.value;
});
$("promptInput").addEventListener("input", syncRailUI);
$("submitBtn").addEventListener("click", submitStudioTask);
$("uploadStyle").onclick = () => $("styleFiles").click();
$("styleFiles").onchange = event => {
  stageLocalFiles(event.target.files,true);
  event.target.value = "";
};
$("localFileInput").addEventListener("change", (e) => {
  stageLocalFiles(e.target.files);
  e.target.value = "";
});

$("worksSearch").addEventListener("input", renderWorks);
$("worksModelFilter").addEventListener("change", renderWorks);
$("worksModeFilter").addEventListener("change", renderWorks);
$("worksAcctFilter").addEventListener("change", renderWorks);

$("cancel-dialog").onclick = () => $("acct-dialog").close();
$("account-form").onsubmit = async (event) => {
  event.preventDefault();
  const save = event.submitter;
  if (save) save.disabled = true;
  try {
    const a = state.editAccount;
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
    if (save) save.disabled = false;
  }
};

$("r-action").addEventListener("change", () => {
  $("r-job-wrap").hidden = $("r-action").value !== "bind_job";
});
$("cancel-reconcile").onclick = () => $("reconcile-dialog").close();
$("reconcile-form").onsubmit = async (event) => {
  event.preventDefault();
  if (!state.reconcileTarget) return;
  const save = event.submitter;
  if (save) save.disabled = true;
  try {
    const action = $("r-action").value;
    const jobId = $("r-job").value.trim();
    await api(
      "calls/" + encodeURIComponent(state.reconcileTarget.callId) + "/reconcile",
      "POST",
      mutation(state.reconcileTarget.revision, {
        action,
        ...(action === "bind_job" ? { job_id: jobId } : {}),
      }),
    );
    $("reconcile-dialog").close();
    await render();
  } catch (e) {
    $("reconcile-error").textContent = e.message;
  } finally {
    if (save) save.disabled = false;
  }
};

async function runCleanupDirect() {
  if (!cleanupCandidates.length || cleanupBusy) return;
  const items = cleanupCandidates.slice(0, 200).map((item) => ({
    call_id: item.call.call_id,
    kind: itemCleanupKind(item),
  }));
  if (!items.length) return;
  cleanupBusy = true;
  const cleanBtn = $("worksCleanBtn");
  if (cleanBtn) {
    cleanBtn.disabled = true;
    cleanBtn.textContent = "清理中…";
  }
  let message = "清理失败，请刷新后重试。";
  try {
    const res = await api("calls/cleanup", "POST", { items });
    if (res && Number.isInteger(res.removed)) {
      const recovered = res.recovered ?? 0;
      const removed = res.removed ?? 0;
      const kept = res.kept ?? 0;
      const parts = [`已清理 ${removed} 条记录`];
      if (recovered > 0) parts.push(`找回 ${recovered} 张图片`);
      if (kept > 0) parts.push(`保留 ${kept} 条`);
      message = `${parts.join("，")}。`;
      if (
        state.activeTaskId &&
        items.some((it) => it.call_id === state.activeTaskId)
      ) {
        state.activeTaskId = "";
      }
      try {
        await refreshCallsOnly();
      } catch {
        message += " 列表更新失败，请刷新。";
      }
    }
  } catch (e) {
    message = e?.message || message;
  } finally {
    cleanupBusy = false;
    if (cleanBtn) {
      cleanBtn.disabled = cleanupCandidates.length === 0;
      cleanBtn.textContent = "清理";
    }
    notice(message);
  }
}

$("close-lightbox").onclick = () => $("lightbox-dialog").close();
$("lightbox-dialog").addEventListener("click", (e) => {
  if (e.target === $("lightbox-dialog")) $("lightbox-dialog").close();
});

/* ==================== STUDIO HOST THEME & LIFECYCLE ==================== */
function hostTheme(raw) {
  const theme = typeof raw === "string" ? raw : raw?.theme;
  if (theme === "light" || theme === "dark") {
    document.documentElement.dataset.theme = theme;
  }
}

try {
  if (parent !== window) {
    hostTheme(parent.document.documentElement.dataset.theme);
  }
} catch {
  // Cross-origin host frame uses SDK subscription instead.
}

window.addEventListener("message", (event) => {
  if (
    event.source === parent &&
    event.origin === location.origin &&
    event.data?.type === "theme"
  ) {
    hostTheme(event.data.theme);
  }
});

window.addEventListener("hashchange", () => {
  if (location.hash && location.hash.startsWith(ROOT)) {
    currentRoute = location.hash;
  }
  render();
});

const sdk = window.$wujie?.props?.appSDK;

// Private styles use Studio's session-bound SDK. No credentials or generated tasks here.
function mountStyleLibrary({ read, write, sync, fields, project, apiMart, active, hydrate }) {
  const el = id => document.getElementById(id);
  const editor = el("styleEditor");
  const kind = el("styleKind");
  const iw = el("imageWeight");
  const message = text => { el("styleMessage").textContent = text; };
  const guard = fn => async event => {
    try { await fn(event); } catch (error) { message(error.message || "读取失败，请重试"); }
  };
  const request = async (action, body) => {
    if (!sdk?.app?.request) throw Error("请在 Studio 中打开风格库");
    const result = await sdk.app.request({ method:"POST", path:"/image/styles/" + action, body });
    if (result.status !== 200 || !result.data) {
      const code = result.data?.code;
      if (code === "version_conflict") throw Error("已有更新，请刷新列表后重新编辑 · v" + result.data.current_version);
      if (code === "style_library_write_disabled") throw Error("风格库当前只读");
      throw Error(code || "风格库暂不可用");
    }
    return result.data;
  };
  let previous, editing, cursor, revision = 0, styles = [], seed = null, assets = [], saving = false;
  const values = () => Object.fromEntries(Object.entries(fields).map(([k,id]) => [k, el(id).value]));
  const setValues = data => {
    for (const [k,id] of Object.entries(fields)) if (k in data) el(id).value = data[k] ?? "";
  };
  const original = () => read().studioMode === "edit";
  const asset = r => ({ artifact_id:r.artifact_id || r.artifactId, source_project_id:r.source_project_id || project() });
  const controlled = r => {
    const ref = asset(r);
    if (!ref.source_project_id || !ref.artifact_id || r.unavailable) throw Error("请先替换缺失图片或上传到项目");
    return ref;
  };
  const recipe = () => {
    const d = read(), v = values();
    return { model:d.selectedModel, ar:d.selectedRatio, speed:d.selectedSpeed, raw:d.rawOn,
      hd:d.hdOn, thinking:d.thinkingOn && !original() && d.selectedModel === "midjourney-v9",
      images:d.studioRefs.slice(original() ? 1 : 0).map(controlled),
      styles:styles.map(r => ({...controlled(r),weight:r.weight})),
      profile:v.profile || null, sref:v.sref || null, negative_prompt:v.negative_prompt,
      iw:iw.value !== "" ? Number(iw.value) : null, sw:Number(v.sw || 100),
      stylize:Number(v.stylize || 100), chaos:Number(v.chaos || 0), weird:Number(v.weird || 0), seed };
  };
  function addStyle(item) {
    if (item.unavailable) throw Error("风格图已失权，请重新选择");
    if (styles.some(r => r.artifact_id === item.artifact_id)) throw Error("已添加这张风格图");
    if (styles.length >= 4) throw Error("风格图已满 4 张");
    styles.push({...controlled(item),weight:50});
  }
  function apply(item) {
    const d = read();
    const before = snapshot();
    if (item.kind === "profile" || item.kind === "sref") setValues({[item.kind]:item.code});
    if (item.kind === "image") addStyle(item);
    if (item.kind === "combo") {
      const c = item.combo;
      if (original() && c.model === "midjourney-v9") throw Error("请切回创建图像使用 V9 组合");
      const base = original() ? d.studioRefs.slice(0,1) : [];
      if (original() && !base.length && c.images.length) throw Error("请先选择底图，或切到创建图像");
      if (base.length + c.images.length > 4) throw Error("保留底图后最多 4 张，请调整组合");
      const refs = c.images.map(r => ({...r,artifactId:r.artifact_id,preview:thumb(r.artifact_id),thumb:thumb(r.artifact_id)}));
      write({selectedModel:c.model,selectedRatio:c.ar,selectedSpeed:c.speed,rawOn:c.raw,hdOn:c.hd,
        thinkingOn:c.thinking,studioMode:d.studioMode,
        studioRefs:base.concat(refs)});
      setValues(c);
      styles = c.styles.map(r => ({...r}));
      seed = c.seed;
      iw.value = c.iw ?? "";
    }
    previous = before;
    goRoute(ROOT + "studio");
    sync();
  }
  function thumb(id) {
    return /^art-[a-f0-9]{16}$/.test(id) ? "/apps/image/artifacts/" + id + "/thumbnail" : "";
  }
  function button(parent, label, action) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = label;
    b.onclick = guard(action);
    parent.append(b);
    return b;
  }
  function render() {
    const d = read(), edit = original();
    const v9 = d.selectedModel === "midjourney-v9";
    document.querySelectorAll(".vf-models button").forEach(b => {
      b.hidden = edit && b.dataset.model === "midjourney-v9";
      b.setAttribute("aria-pressed",String(b.dataset.model === d.selectedModel));
      if (b.dataset.model === "midjourney-v8.2") b.querySelector("small").textContent = edit ? "精细编辑" : "通用创作";
    });
    el("editIntent").hidden = !apiMart && !iw.value;
    el("styleUndo").disabled = !previous;
    el("seedInput").value = seed ?? "";
    el("styleCount").textContent = styles.length + " / 4";
    iw.max = d.selectedModel === "midjourney-niji-8" ? "2" : "3";
    iw.hidden = !apiMart && !iw.value;
    const missing = d.studioRefs.some(r => r.unavailable) || styles.some(r => r.unavailable);
    el("routeHint").textContent = [
      apiMart && v9 ? "APIMart V9 待验证，暂不可提交" : "",
      missing ? "缺少参考图，请移除或替换" : "",
      styles.length ? "相对权重无需合计为 100%" : ""
    ].filter(Boolean).join(" · ");
    const slots = el("styleSlots");
    slots.replaceChildren();
    styles.forEach((r,i) => {
      const row = document.createElement("div");
      row.className = "style-tile";
      const tile = button(row,"",() => { range.hidden = !range.hidden; if (!range.hidden) range.focus(); });
      tile.className = "ref-tile";
      tile.title = "调节相对权重";
      const img = document.createElement("img");
      img.alt = r.unavailable ? "图片缺失" : "风格参考 " + (i+1);
      if (r.artifact_id) img.src = thumb(r.artifact_id);
      const label = document.createElement("span");
      label.className = "ref-tag-badge";
      tile.append(img,label);
      const range = document.createElement("input");
      range.type = "range"; range.min = "1"; range.max = "100"; range.value = r.weight;
      range.hidden = true;
      range.setAttribute("aria-label","相对权重");
      range.oninput = () => { r.weight = Number(range.value); label.textContent = r.weight + "%"; };
      range.oninput();
      row.append(range);
      button(row,"×",() => { remember(); styles.splice(i,1); sync(); }).className = "ref-del";
      slots.append(row);
    });
    if (styles.length < 4) button(slots,"＋",() => el("styleFiles").click()).className = "ref-tile add-tile";
    return v9 && !edit;
  }
  function route() {
    const d = read(), edit = original();
    const model = d.selectedModel;
    if (edit && model === "midjourney-v9") throw Error("V9 仅支持创建图像");
    const params = {};
    if (!el("seedInput").checkValidity()) throw Error("请检查高级设置中的种子");
    if (seed != null) params.seed = seed;
    if (/--(?:v|niji|iw)\b/i.test(el("promptInput").value)) throw Error("请使用面板设置版本与 IW");
    {
      if (d.studioRefs.some(r => r.unavailable || (r.source_project_id && r.source_project_id !== project())))
        throw Error("请移除缺失图片或切回来源项目");
      if (styles.length) {
        params.style_references = styles.map(r => {
          const ref = controlled(r);
          if (ref.source_project_id !== project()) throw Error("请切回风格图来源项目");
          return {artifact_id:ref.artifact_id, weight:r.weight};
        });
        params.sw = Number(values().sw || 100);
      }
      if (iw.value !== "" || iw.validity.badInput) {
        if (!apiMart || !iw.checkValidity() || d.studioRefs.length <= Number(edit)) throw Error("当前渠道或图片参考不支持此 IW");
        params.iw = Number(iw.value);
      }
    }
    if (apiMart && model === "midjourney-v9") throw Error("APIMart V9 待验证，请手动选择其他模型");
    return {model, action:edit ? "edit" : "generate", params};
  }

  function edit(item) {
    editing = item;
    editor.reset();
    editor.hidden = false;
    kind.value = item?.kind || el("styleFilter").value || "profile";
    kind.disabled = !!item;
    el("styleName").value = item?.name || "";
    el("styleTags").value = item?.tags.join(", ") || "";
    el("styleNotes").value = item?.notes || "";
    assets = [...read().studioRefs,...styles].filter(r => !r.unavailable && asset(r).artifact_id);
    el("styleImage").replaceChildren(new Option("选择已上传图片",""));
    el("styleCover").replaceChildren(new Option(item ? "保留封面" : "默认封面",""),new Option("清空封面","clear"));
    assets.forEach((r,i) => {
      for (const id of ["styleImage","styleCover"]) el(id).add(new Option("图 " + (i+1) + " · " + asset(r).artifact_id,i));
    });
    kind.onchange();
    message("");
  }
  kind.onchange = () => {
    el("styleCode").hidden = !["profile","sref"].includes(kind.value);
    el("styleCode").disabled = !!editing;
    el("styleCode").value = editing?.code || values()[kind.value] || "";
    el("styleImage").hidden = !!editing || kind.value !== "image";
    el("replaceRecipe").hidden = !editing || kind.value !== "combo";
  };
  let pending;
  async function save(item, data) {
    if (saving) return;
    const payload = item ? {id:item.id,expected_version:item.version,patch:data} : {item:data};
    const key = JSON.stringify(payload);
    if (pending?.key !== key) pending = {key,operation_id:crypto.randomUUID()};
    saving = true;
    try {
      const result = await request(item ? "update" : "create",{...payload,operation_id:pending.operation_id});
      pending = null;
      editor.hidden = true;
      await list();
      if (result.created === false) message("该代码已收藏，原条目未修改");
    } finally { saving = false; }
  }
  editor.onsubmit = guard(async event => {
    event.preventDefault();
    const data = {name:el("styleName").value.trim(),notes:el("styleNotes").value,
      tags:el("styleTags").value.split(/[,，]/).map(t => t.trim()).filter(Boolean)};
    const cover = el("styleCover").value;
    if (cover) {
      const ref = cover === "clear" ? null : controlled(assets[cover]);
      data.cover_artifact_id = ref?.artifact_id ?? null;
      data.cover_source_project_id = ref?.source_project_id ?? null;
    }
    if (!editing) {
      data.kind = kind.value;
      if (data.kind === "image") {
        const r = assets[el("styleImage").value];
        if (!r) throw Error("请先在创建编辑中上传，再选择图片");
        Object.assign(data,controlled(r));
      } else if (data.kind !== "combo") data.code = el("styleCode").value.trim();
    }
    if (kind.value === "combo" && (!editing || el("recipeCheck").checked)) data.combo = recipe();
    await save(editing,data);
  });
  const numberOf = item => "MJ-" + item.id.replace(/^st_/, "").slice(0, 12).toUpperCase();
  async function list(more=false) {
    const seq = ++revision, cards = el("styleCards");
    const q = el("styleQuery").value.trim();
    const byNumber = /^MJ-[0-9A-F]{1,12}$/i.test(q);
    const filters = {kind:el("styleFilter").value || null, q:byNumber ? "" : q,
      starred:el("styleStars").checked || null};
    message("正在读取…");
    el("styleMore").hidden = true;
    if (!more) cards.replaceChildren();
    let next = more ? cursor : null;
    const items = [];
    do {
      const result = await request("list",{...filters,cursor:next});
      if (seq !== revision) return;
      items.push(...result.items.filter(item => !byNumber || numberOf(item).startsWith(q.toUpperCase())));
      next = result.next_cursor;
    } while (byNumber && next && !items.length);
    cursor = next;
    el("styleMore").hidden = !cursor;
    for (const item of items) {
      const card = document.createElement("article");
      const title = document.createElement("strong"), desc = document.createElement("small");
      title.textContent = item.name;
      desc.textContent = [item.kind,item.code,...item.tags,item.notes].filter(Boolean).join(" · ");
      const cover = thumb(item.cover_artifact_id || item.artifact_id || item.combo?.styles?.[0]?.artifact_id);
      const frame = document.createElement("div");
      frame.className = "style-cover";
      const number = document.createElement("code");
      number.textContent = numberOf(item);
      if (item.cover_unavailable || item.unavailable) frame.textContent = "图片不可用";
      else if (cover) {
        const img = document.createElement("img");
        img.onerror = () => img.replaceWith("封面暂不可用");
        img.loading = "lazy";
        img.alt = item.name;
        img.src = cover;
        frame.append(img);
      } else frame.textContent = "待添加封面";
      frame.append(number);
      card.append(frame);
      card.append(title,desc);
      const row = document.createElement("div");
      row.className = "vf-row";
      button(row,"应用",async () => apply(await request("get",{id:item.id})));
      button(row,"编辑",() => edit(item));
      button(row,item.starred ? "★" : "☆",() => save(item,{starred:!item.starred})).setAttribute("aria-label","切换收藏");
      card.append(row);
      cards.append(card);
    }
    message(cards.childElementCount ? "" : "暂无匹配风格");
  }
  let createKind = "";
  el("saveCombo").onclick = () => {
    el("styleQuery").value = "";
    el("styleStars").checked = false;
    el("styleFilter").value = "combo";
    createKind = "combo";
    goRoute(ROOT + "styles");
  };
  const open = guard(async () => {
    editor.hidden = true;
    if (createKind) { edit(null); createKind = ""; }
    await list();
    syncHeight();
  });
  el("styleNew").onclick = () => edit(null);
  el("styleExit").onclick = () => goRoute(ROOT + "studio");
  el("styleCancel").onclick = () => { editor.hidden = true; };
  el("styleMore").onclick = guard(() => list(true));
  for (const id of ["styleFilter","styleStars","styleQuery"]) el(id).oninput = guard(() => list());
  function snapshot() {
    return structuredClone({d:read(), values:values(), styles, seed, iw:iw.value,
      prompt:el("promptInput").value, project:el("projectIdInput")?.value});
  }
  function resume(draft) {
    write(draft.d);
    setValues(draft.values);
    styles = draft.styles;
    seed = draft.seed;
    iw.value = draft.iw;
    el("promptInput").value = draft.prompt;
    if (el("projectIdInput")) el("projectIdInput").value = draft.project || "";
  }
  const drafts = {};
  function switchMode(target) {
    const current = read();
    if (target === current.studioMode) return;
    drafts[current.studioMode] = snapshot();
    if (drafts[target]) resume(drafts[target]);
    else {
      el("promptInput").value = "";
      write({...current,studioMode:target,selectedModel:target === "edit" ? "midjourney-v8.2" : "midjourney-v9",studioRefs:[],thinkingOn:false});
      styles = [];
      seed = null;
      iw.value = "";
    }
    previous = null;
  }
  function remember() {
    previous = snapshot();
    drafts[previous.d.studioMode] = previous;
  }
  const historyActions = document.createElement("div");
  historyActions.className = "vf-row";
  el("reuseTools").append(historyActions);
  function reuse(label, fn) {
    button(historyActions,label,() => {
      const work = active();
      if (!work) return;
      remember();
      fn(work);
      sync();
    }).className = "btn";
  }
  reuse("使用提示词", work => { el("promptInput").value = work.prompt || ""; });
  function historyStyles(work) {
    return (work.params?.style_references || []).map(r => ({...r,
      source_project_id:r.source_project_id || work.project_id || work.call?.project_id || "",
      unavailable:!r.artifact_id || !(r.source_project_id || work.project_id || work.call?.project_id)}));
  }
  reuse("使用风格", work => {
    const p = work.params || {};
    setValues({sref:Array.isArray(p.sref) ? p.sref.join(" ") : p.sref,sw:p.sw ?? "",profile:p.personalize});
    styles = historyStyles(work);
  });
  reuse("复用全部", work => hydrate(work));
  function stageChanged() {
    historyActions.hidden = !active();
    el("workDetail").disabled = !active();
    el("asReference").disabled = active()?.call?.state !== "succeeded";
  }
  stageChanged();
  el("seedInput").oninput = e => { seed = e.target.value === "" ? null : e.target.valueAsNumber; };
  el("parsePrompt").onclick = () => {
    remember();
    const prompt = el("promptInput");
    const limits = {chaos:100, sw:1000, stylize:1000, weird:3000, seed:4294967295};
    let model = read().selectedModel;
    let text = prompt.value.replace(/(?:^|\s)--(v|niji)\s+(\S+)/gi,(all,k,v) => {
      const next = k.toLowerCase()==="niji" ? (v==="8" ? "midjourney-niji-8" : "") :
        (["9","8.2"].includes(v) ? "midjourney-v"+v : "");
      if (!next || (original() && v==="9")) return all;
      model = next;
      return "";
    });
    write({...read(),selectedModel:model,thinkingOn:model==="midjourney-v9" && read().thinkingOn});
    prompt.value = text.replace(/(?:^|\s)--(raw|thinking)(?=\s|$)/gi,(all,k)=>{
      if (k.toLowerCase()==="raw") write({...read(),rawOn:true});
      else if(model==="midjourney-v9") write({...read(),thinkingOn:true});
      else return all;
      return "";
    }).replace(/(?:^|\s)--(p|ar|sref|sw|chaos|c|stylize|s|weird|w|seed)\s+([^\s-]\S*)/gi,(all,k,v)=>{
      k=k.toLowerCase();
      k=({p:"profile",s:"stylize",c:"chaos",w:"weird"})[k] || k;
      if (k==="ar") {
        if (!Array.from(el("ratioSelect").options).some(o=>o.value===v)) return all;
        write({...read(),selectedRatio:v});
      } else if (k==="sref" || k==="profile") setValues({[k]:v});
      else if (!/^\d+$/.test(v) || +v>limits[k]) return all;
      else if (k==="seed") seed=+v;
      else setValues({[k]:v});
      return "";
    }).trim();
    sync();
    notice(prompt.value.includes("--") ? "未识别或不兼容的参数已保留" : "参数已填入，可撤销");
  };
  el("styleUndo").onclick = () => {
    if (!previous) return;
    resume(previous);
    previous = null;
    sync();
  };
  document.querySelectorAll(".vf-models button").forEach(b => {
    b.onclick = () => { write({...read(),selectedModel:b.dataset.model}); sync(); };
  });
  function beginEdit() {
    write({...read(),studioMode:"edit",selectedModel:"midjourney-v8.2",thinkingOn:false});
    styles = [];
    iw.value = "";
    seed = null;
    el("promptInput").value = "";
  }
  return { render, original, route, remember, switchMode, stageChanged, open, beginEdit, addStyle, styleCount:() => styles.length, restore(edit,p={},work={}) {
    styles = historyStyles({...work,params:p});
    iw.value = p.iw ?? "";
    seed = p.seed ?? null;
  }};
}

const library = mountStyleLibrary({
  active: activeTask, hydrate: hydrateFromTask,
  read: () => ({studioMode:state.studioMode,selectedModel:state.selectedModel,selectedRatio:state.selectedRatio,selectedSpeed:state.selectedSpeed,rawOn:state.rawOn,thinkingOn:state.thinkingOn,studioRefs:state.studioRefs,hdOn:false}),
  write: d => Object.assign(state,d),
  project: () => $("projectIdInput")?.value.trim() || state.defaultProjectId,
  fields: {profile:"pInput",sref:"srefInput",sw:"swInput",negative_prompt:"negInput",stylize:"stylizeInput",chaos:"chaosInput",weird:"weirdInput"},
  sync: syncRailUI, apiMart:false
});
$("ratioSelect").onchange = e => { state.selectedRatio = e.target.value; };
$("speedSelect").onchange = e => { state.selectedSpeed = e.target.value; };
$("chaosInput").oninput = e => { $("chaosValue").value = e.target.value; };
$("basePick").onclick = () => $("localFileInput").click();
$("expandPrompt").onclick = e => {
  const expanded = $("promptInput").classList.toggle("expanded");
  e.target.textContent = expanded ? "收起" : "展开";
};
$("historyFlow").onclick = () => goRoute(ROOT+"works");
$("workDetail").onclick = () => {
  $("workSummary").textContent = $("stageMeta").textContent;
  $("workPrompt").textContent = activeTask()?.prompt || "";
  $("workDialog").showModal();
};
$("asReference").onclick = () => {
  const t = activeTask(), idx = state.selectedCellIdx+1;
  if (!t) return;
  if (library.original() && !state.studioRefs.length) return notice("请先指定编辑原图");
  if (state.studioRefs.length >= 4) return notice("参考图已满");
  library.remember();
  state.studioRefs.push({type:"work",sourceCallId:t.call.call_id,outputIdx:idx,artifactId:candidateArtifactId(t,idx),
    mediaCallId:t.call.call_id,mediaKind:"output",mediaIdx:idx});
  syncRailUI();
};
const host = window.$wujie?.props?.dashboardHost;
const subscriptions = [];

if (sdk?.theme?.get) {
  try {
    hostTheme(sdk.theme.get());
  } catch {
    // Ignore if theme getter is unavailable.
  }
}
if (sdk?.theme?.subscribe) {
  subscriptions.push(sdk.theme.subscribe(hostTheme));
}
if (sdk?.navigation?.subscribe) {
  subscriptions.push(
    sdk.navigation.subscribe(({ path }) => {
      const target = ROOT + String(path || "/").replace(/^\//, "");
      if (currentRoute !== target) {
        currentRoute = target;
        render();
      }
    }),
  );
}
if (sdk?.lifecycle?.subscribe) {
  subscriptions.push(
    sdk.lifecycle.subscribe((phase) => {
      if (phase === "hidden" || phase === "dispose") {
        dashboardHidden = true;
        stopPolling();
      } else if (phase === "active") {
        dashboardHidden = false;
        if ($("notice")?.textContent === "DASHBOARD_HIDDEN") notice("");
        render();
      }
    }),
  );
}

function syncHeight() {
  if (!host?.resize) return;
  const appEl = document.querySelector(".channel-app");
  if (state.page === "studio") {
    const rawH = appEl ? Math.ceil(appEl.getBoundingClientRect().height) : 960;
    const h = Math.min(Math.max(480, (window.innerHeight || 1080) - 76), rawH);
    host.resize(h);
    return;
  }
  const h = Math.ceil(
    Math.max(
      document.documentElement.scrollHeight || 0,
      document.body?.scrollHeight || 0,
      640,
    ),
  );
  host.resize(Math.min(Math.max(h, 0), 1000000));
}

if (typeof ResizeObserver === "function" && host?.resize) {
  const ro = new ResizeObserver(syncHeight);
  ro.observe(document.documentElement);
  subscriptions.push(() => ro.disconnect());
}

window.addEventListener("pagehide", () => {
  if (pollTimer) clearInterval(pollTimer);
  subscriptions.forEach((unsubscribe) => unsubscribe?.());
});

Promise.resolve(render()).finally(() => {
  syncHeight();
  host?.ready?.();
});
