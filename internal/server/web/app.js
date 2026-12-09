"use strict";

const UNINSTALL_STEP_DEFINITIONS = [
  { name: "stop-service", label: "停止 Windows 服务" },
  { name: "move-directory", label: "移动项目目录" },
  { name: "delete-service", label: "注销 Windows 服务" },
  { name: "remove-ingress", label: "移除 nginx 入口" },
  { name: "archive-manifest", label: "归档服务清单" },
];

const RETIRED_DELETE_STEP_DEFINITIONS = [
  { name: "record-delete", label: "记录永久删除任务" },
  { name: "preflight", label: "复核路径与隔离状态" },
  { name: "stage-directory", label: "暂存隔离目录" },
  { name: "remove-directory", label: "永久删除隔离目录" },
  { name: "remove-archive", label: "永久删除归档清单" },
  { name: "remove-uninstall-state", label: "移除卸载状态记录" },
];

const DEPLOY_STEP_DEFINITIONS = [
  { name: "record-operation", label: "记录部署操作" },
  { name: "validate-package", label: "校验发布包与当前状态" },
  { name: "stop-service", label: "停止现有 Windows 服务" },
  { name: "backup-data", label: "备份数据和服务配置" },
  { name: "activate-release", label: "切换程序目录" },
  { name: "configure-service", label: "更新 Windows 服务配置" },
  { name: "start-service", label: "启动新版本服务" },
  { name: "health-check", label: "执行健康检查" },
  { name: "configure-ingress", label: "配置 HTTPS 入口" },
  { name: "publish-manifest", label: "发布服务清单" },
  { name: "rollback", label: "回滚上一版本" },
];

const ACTION_META = {
  start: {
    label: "启动服务",
    busy: "正在启动…",
    icon: "play",
  },
  stop: {
    label: "停止服务",
    busy: "正在停止…",
    icon: "stop",
  },
  restart: {
    label: "重启服务",
    busy: "正在重启…",
    icon: "restart",
  },
};

const state = {
  session: null,
  data: null,
  filter: "all",
  query: "",
  loading: false,
  busyServices: new Map(),
  pollTimer: null,
  detailService: null,
  detailInfo: null,
  detailView: { status: "idle", code: "", message: "" },
  detailToken: 0,
  detailTrigger: null,
  detailSizeTimer: null,
  detailSizeBusy: false,
  detailLogs: createDetailLogsState(),
  uninstallContext: null,
  uninstallOperation: null,
  uninstallRunning: false,
  uninstallBlocked: false,
  cleanupContext: null,
  cleanupPreview: null,
  cleanupView: { status: "idle", error: "" },
  cleanupRequest: 0,
  cleanupRunning: false,
  cleanupResult: null,
  deployments: [],
  deploymentsView: { status: "idle", error: "" },
  deploymentFilter: "pending",
  deploymentRequest: 0,
  deploymentPollTimer: null,
  deploymentBusy: new Set(),
  approveJob: null,
  deploymentHadActive: false,
  detailDeployments: [],
  detailDeploymentsView: { status: "idle", error: "" },
  detailTokens: [],
  detailTokensView: { status: "idle", error: "" },
  createdToken: null,
  tokenBusy: false,
  tokenLabelDraft: "",
  pendingTokenRevoke: "",
  standaloneTokenBusy: false,
  retiredServices: [],
  retiredView: { status: "idle", error: "" },
  retiredRequest: 0,
  retiredShowVisible: readRetiredVisibility(),
  retiredSelectedKey: "",
  retiredDetail: null,
  retiredDetailView: { status: "idle", error: "" },
  retiredDetailToken: 0,
  retiredDeleteContext: null,
  retiredDeleteJob: null,
  retiredDeleteRunning: false,
  retiredPollTimer: null,
};

const elements = {
  loginButton: document.querySelector("#login-button"),
  logoutButton: document.querySelector("#logout-button"),
  loginDialog: document.querySelector("#login-dialog"),
  loginForm: document.querySelector("#login-form"),
  loginUsername: document.querySelector("#login-username"),
  loginPassword: document.querySelector("#login-password"),
  loginSubmit: document.querySelector("#login-submit"),
  loginError: document.querySelector("#login-error"),
  deploymentButton: document.querySelector("#deployment-button"),
  deploymentBadge: document.querySelector("#deployment-badge"),
  retiredButton: document.querySelector("#retired-button"),
  retiredBadge: document.querySelector("#retired-badge"),
  retiredDialog: document.querySelector("#retired-dialog"),
  retiredSubtitle: document.querySelector("#retired-subtitle"),
  retiredListView: document.querySelector("#retired-list-view"),
  retiredDetailView: document.querySelector("#retired-detail-view"),
  retiredVisibility: document.querySelector("#retired-visibility"),
  retiredActiveDeletion: document.querySelector("#retired-active-deletion"),
  retiredError: document.querySelector("#retired-error"),
  retiredErrorMessage: document.querySelector("#retired-error-message"),
  retiredList: document.querySelector("#retired-list"),
  retiredBack: document.querySelector("#retired-back"),
  retiredDetailContent: document.querySelector("#retired-detail-content"),
  retiredDeleteDialog: document.querySelector("#retired-delete-dialog"),
  retiredDeleteForm: document.querySelector("#retired-delete-form"),
  retiredDeleteService: document.querySelector("#retired-delete-service"),
  retiredDeleteQuarantine: document.querySelector("#retired-delete-quarantine"),
  retiredDeleteArchive: document.querySelector("#retired-delete-archive"),
  retiredDeleteSteps: document.querySelector("#retired-delete-steps"),
  retiredDeleteError: document.querySelector("#retired-delete-error"),
  retiredDeleteErrorMessage: document.querySelector("#retired-delete-error-message"),
  retiredDeleteExpectedID: document.querySelector("#retired-delete-expected-id"),
  retiredDeleteConfirmID: document.querySelector("#retired-delete-confirm-id"),
  retiredDeleteSubmit: document.querySelector("#retired-delete-submit"),
  deploymentDialog: document.querySelector("#deployment-dialog"),
  deploymentSummary: document.querySelector("#deployment-summary"),
  deploymentList: document.querySelector("#deployment-list"),
  deploymentRefresh: document.querySelector("#deployment-refresh"),
  deploymentTokenButton: document.querySelector("#deployment-token-button"),
  deploymentTokenDialog: document.querySelector("#deployment-token-dialog"),
  deploymentTokenForm: document.querySelector("#deployment-token-form"),
  deploymentTokenServiceID: document.querySelector("#deployment-token-service-id"),
  deploymentTokenLabel: document.querySelector("#deployment-token-label"),
  deploymentTokenSubmit: document.querySelector("#deployment-token-submit"),
  deploymentTokenError: document.querySelector("#deployment-token-error"),
  deploymentTokenErrorMessage: document.querySelector("#deployment-token-error-message"),
  deploymentTokenResult: document.querySelector("#deployment-token-result"),
  deploymentFilters: Array.from(document.querySelectorAll("[data-deploy-filter]")),
  approveDialog: document.querySelector("#deploy-approve-dialog"),
  approveTitle: document.querySelector("#deploy-approve-title"),
  approveSubtitle: document.querySelector("#deploy-approve-subtitle"),
  approveBody: document.querySelector("#deploy-approve-body"),
  approveWarning: document.querySelector("#deploy-approve-warning"),
  approveError: document.querySelector("#deploy-approve-error"),
  approveErrorMessage: document.querySelector("#deploy-approve-error-message"),
  approveSubmit: document.querySelector("#deploy-approve-submit"),
  approveReject: document.querySelector("#deploy-approve-reject"),
  confirmDialog: document.querySelector("#confirm-dialog"),
  confirmTitle: document.querySelector("#confirm-title"),
  confirmMessage: document.querySelector("#confirm-message"),
  confirmNote: document.querySelector("#confirm-note"),
  confirmCancel: document.querySelector("#confirm-cancel"),
  confirmAccept: document.querySelector("#confirm-accept"),
  detailDialog: document.querySelector("#detail-dialog"),
  detailTitle: document.querySelector("#detail-title"),
  detailSubtitle: document.querySelector("#detail-subtitle"),
  detailBody: document.querySelector("#detail-body"),
  uninstallDialog: document.querySelector("#uninstall-dialog"),
  uninstallForm: document.querySelector("#uninstall-form"),
  uninstallServiceName: document.querySelector("#uninstall-service-name"),
  uninstallDirectory: document.querySelector("#uninstall-directory"),
  uninstallDestination: document.querySelector("#uninstall-destination"),
  uninstallSteps: document.querySelector("#uninstall-steps"),
  uninstallError: document.querySelector("#uninstall-error"),
  uninstallErrorMessage: document.querySelector("#uninstall-error-message"),
  uninstallExpectedID: document.querySelector("#uninstall-expected-id"),
  uninstallConfirmID: document.querySelector("#uninstall-confirm-id"),
  uninstallSubmit: document.querySelector("#uninstall-submit"),
  cleanupDialog: document.querySelector("#cleanup-dialog"),
  cleanupForm: document.querySelector("#cleanup-form"),
  cleanupServiceName: document.querySelector("#cleanup-service-name"),
  cleanupTarget: document.querySelector("#cleanup-target"),
  cleanupBlocked: document.querySelector("#cleanup-blocked"),
  cleanupBlockedReasons: document.querySelector("#cleanup-blocked-reasons"),
  cleanupFailedJobs: document.querySelector("#cleanup-failed-jobs"),
  cleanupFailedJobsSummary: document.querySelector("#cleanup-failed-jobs-summary"),
  cleanupFailedJobsList: document.querySelector("#cleanup-failed-jobs-list"),
  cleanupLogs: document.querySelector("#cleanup-logs"),
  cleanupLogsSummary: document.querySelector("#cleanup-logs-summary"),
  cleanupLogsList: document.querySelector("#cleanup-logs-list"),
  cleanupBackups: document.querySelector("#cleanup-backups"),
  cleanupBackupsSummary: document.querySelector("#cleanup-backups-summary"),
  cleanupBackupsList: document.querySelector("#cleanup-backups-list"),
  cleanupBackupKeep: document.querySelector("#cleanup-backup-keep"),
  cleanupError: document.querySelector("#cleanup-error"),
  cleanupErrorMessage: document.querySelector("#cleanup-error-message"),
  cleanupResultPanel: document.querySelector("#cleanup-result"),
  cleanupExpectedID: document.querySelector("#cleanup-expected-id"),
  cleanupConfirmID: document.querySelector("#cleanup-confirm-id"),
  cleanupSubmit: document.querySelector("#cleanup-submit"),
  refreshButton: document.querySelector("#refresh-button"),
  searchInput: document.querySelector("#search-input"),
  filters: Array.from(document.querySelectorAll("[data-filter]")),
  grid: document.querySelector("#services-grid"),
  resultNote: document.querySelector("#result-note"),
  controlBanner: document.querySelector("#control-banner"),
  errorBanner: document.querySelector("#error-banner"),
  errorList: document.querySelector("#error-list"),
  footerVersion: document.querySelector("#footer-version"),
  toastRegion: document.querySelector("#toast-region"),
};

class APIError extends Error {
  constructor(message, status, code, payload = null) {
    super(message);
    this.name = "APIError";
    this.status = status;
    this.code = code;
    this.operation = payload?.operation || null;
    this.deployment = payload?.deployment || null;
    this.deletion = payload?.deletion || null;
    this.payload = payload;
  }
}

async function api(path, options = {}) {
  const request = {
    method: options.method || "GET",
    credentials: "same-origin",
    headers: {
      Accept: "application/json",
      ...(options.headers || {}),
    },
  };
  if (options.body !== undefined) {
    request.headers["Content-Type"] = "application/json";
    request.body = JSON.stringify(options.body);
  }
  if (request.method !== "GET" && request.method !== "HEAD") {
    request.headers["X-SuperWisdom-CSRF"] = "1";
  }
  if (options.signal) {
    request.signal = options.signal;
  }

  const response = await fetch(path, request);
  let payload = null;
  const contentType = response.headers.get("content-type") || "";
  if (contentType.includes("application/json")) {
    payload = await response.json().catch(() => null);
  }
  if (!response.ok) {
    throw new APIError(
      payload?.error || `请求失败（HTTP ${response.status}）`,
      response.status,
      payload?.code || "request_failed",
      payload,
    );
  }
  return payload;
}

function createElement(tag, className, text) {
  const element = document.createElement(tag);
  if (className) {
    element.className = className;
  }
  if (text !== undefined) {
    element.textContent = text;
  }
  return element;
}

function icon(name, className = "icon") {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("class", className);
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
  use.setAttribute("href", `#icon-${name}`);
  svg.append(use);
  return svg;
}

function spinner() {
  const element = createElement("span", "spinner");
  element.setAttribute("aria-hidden", "true");
  return element;
}

function setButtonContent(button, iconName, label) {
  if (iconName === "spinner") {
    button.replaceChildren(spinner(), document.createTextNode(label));
    return;
  }
  button.replaceChildren(icon(iconName), document.createTextNode(label));
}

function initials(name) {
  const cleaned = String(name || "").trim();
  if (!cleaned) {
    return "A";
  }
  const words = cleaned.split(/\s+/).filter(Boolean);
  if (words.length > 1) {
    return (words[0][0] + words[1][0]).toUpperCase();
  }
  return Array.from(cleaned).slice(0, 2).join("").toUpperCase();
}

function statusPill(label, tone, title = "") {
  const pill = createElement("span", `status-pill is-${tone}`);
  const dot = createElement("span", "status-dot");
  dot.setAttribute("aria-hidden", "true");
  pill.append(dot, document.createTextNode(label));
  if (title) {
    pill.title = title;
  }
  return pill;
}

function controlStateLabel(value) {
  const labels = {
    running: "运行中",
    stopped: "已停止",
    starting: "启动中",
    stopping: "停止中",
    resuming: "恢复中",
    pausing: "暂停中",
    paused: "已暂停",
    unavailable: "不可查询",
    unknown: "状态未知",
  };
  return labels[value] || value || "状态未知";
}

function isTransitional(value) {
  return ["starting", "stopping", "resuming", "pausing"].includes(value);
}

const SERVICE_STATUS_META = {
  normal: {
    label: "正常",
    tone: "good",
    description: "服务运行正常",
  },
  abnormal: {
    label: "异常",
    tone: "danger",
    description: "服务状态或健康检查异常",
  },
  stopped: {
    label: "未运行",
    tone: "neutral",
    description: "Windows 服务已停止",
  },
  transitioning: {
    label: "切换中",
    tone: "warn",
    description: "服务状态正在切换",
  },
  unprobed: {
    label: "未探测",
    tone: "neutral",
    description: "尚未获得可判断的服务状态",
  },
};

const FILTER_LABELS = {
  all: "全部",
  normal: "正常",
  managed: "可管理",
  abnormal: "异常",
};

function aggregateServiceStatus(service) {
  const control = service.control || {};
  const health = service.health || {};
  const busyAction = state.busyServices.get(service.id);
  const controlState = control.state || "";

  if (busyAction) {
    const action = ACTION_META[busyAction];
    return {
      key: "transitioning",
      ...SERVICE_STATUS_META.transitioning,
      description: action ? action.busy : "面板操作正在执行",
    };
  }
  if (control.managed && isTransitional(controlState)) {
    return {
      key: "transitioning",
      ...SERVICE_STATUS_META.transitioning,
      description: `Windows 服务${controlStateLabel(controlState)}`,
    };
  }
  if (control.error) {
    return {
      key: "abnormal",
      ...SERVICE_STATUS_META.abnormal,
      description: control.error,
    };
  }
  if (control.managed && controlState === "stopped") {
    return { key: "stopped", ...SERVICE_STATUS_META.stopped };
  }
  if (control.managed && ["paused", "unavailable", "unknown"].includes(controlState)) {
    return {
      key: "abnormal",
      ...SERVICE_STATUS_META.abnormal,
      description: control.error || `Windows 服务${controlStateLabel(controlState)}`,
    };
  }
  if (health.status === "unhealthy") {
    return {
      key: "abnormal",
      ...SERVICE_STATUS_META.abnormal,
      description: health.error || "健康检查失败",
    };
  }
  if (control.managed && controlState === "running") {
    if (!health.status || health.status === "healthy" || health.status === "unknown") {
      return {
        key: "normal",
        ...SERVICE_STATUS_META.normal,
        description: health.status === "healthy"
          ? "Windows 服务运行中，健康检查通过"
          : "Windows 服务运行中",
      };
    }
  }
  if (health.status === "healthy") {
    return { key: "normal", ...SERVICE_STATUS_META.normal };
  }
  return { key: "unprobed", ...SERVICE_STATUS_META.unprobed };
}

function statusLamp(status, decorative = false) {
  const lamp = createElement("span", `status-lamp is-${status.key}`);
  if (decorative) {
    lamp.setAttribute("aria-hidden", "true");
  } else {
    lamp.setAttribute("role", "img");
    lamp.setAttribute("aria-label", `状态：${status.label}`);
  }
  lamp.title = status.description;
  return lamp;
}

function aggregateStatusBadge(status) {
  const badge = createElement("span", `aggregate-status is-${status.key}`);
  badge.setAttribute("aria-label", `状态：${status.label}`);
  badge.append(statusLamp(status, true), document.createTextNode(status.label));
  badge.title = status.description;
  return badge;
}

function formatDate(timestamp) {
  if (!timestamp) return "未知";
  const value = new Date(timestamp);
  if (Number.isNaN(value.getTime())) return "未知";
  return value.toLocaleString("zh-CN", { hour12: false });
}

function formatBytes(bytes) {
  if (typeof bytes !== "number" || !Number.isFinite(bytes) || bytes < 0) {
    return "暂不可用";
  }
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  const digits = value >= 100 || unit === 0 ? 0 : value >= 10 ? 1 : 2;
  return `${value.toFixed(digits)} ${units[unit]}`;
}

function formatLatency(healthResult) {
  if (!healthResult || healthResult.status === "unknown" || typeof healthResult.latencyMs !== "number") {
    return "";
  }
  return `${healthResult.latencyMs} ms`;
}

function healthDetailLabel(service) {
  const health = service.health || {};
  if (health.status === "healthy") {
    const latency = formatLatency(health);
    return latency ? `健康 · ${latency}` : "健康";
  }
  if (health.status === "unhealthy") {
    return health.error ? `异常 · ${health.error}` : "异常";
  }
  return "未配置";
}

function pendingDeploymentCount() {
  return state.deployments.filter(
    (job) => job.status === "uploaded" && !job.packageExpired,
  ).length;
}

function updateDeploymentBadge() {
  const authenticated = Boolean(state.session?.authenticated);
  const enabled = Boolean(state.session?.deployEnabled);
  elements.deploymentButton.hidden = !(authenticated && enabled);
  if (!authenticated || !enabled) {
    elements.deploymentBadge.hidden = true;
    return;
  }
  const count = pendingDeploymentCount();
  elements.deploymentBadge.hidden = count === 0;
  elements.deploymentBadge.textContent = count > 99 ? "99+" : String(count);
  const label = count > 0 ? `待部署，${count} 个发布包等待批准` : "待部署";
  elements.deploymentButton.setAttribute("aria-label", label);
  elements.deploymentButton.title = label;
}

function updateRetiredBadge() {
  const authenticated = Boolean(state.session?.authenticated);
  elements.retiredButton.hidden = !authenticated;
  if (!authenticated) {
    elements.retiredBadge.hidden = true;
    return;
  }
  const count = state.retiredServices.length;
  elements.retiredBadge.hidden = count === 0;
  elements.retiredBadge.textContent = count > 99 ? "99+" : String(count);
  const label = count > 0 ? `隔离区，${count} 条记录` : "隔离区";
  elements.retiredButton.setAttribute("aria-label", label);
  elements.retiredButton.title = label;
}

function renderSession() {
  const session = state.session;
  if (!session) {
    elements.loginButton.hidden = false;
    elements.logoutButton.hidden = true;
    elements.deploymentButton.hidden = true;
    elements.retiredButton.hidden = true;
    return;
  }
  elements.footerVersion.textContent = `v${session.version || "—"}`;
  if (session.authenticated) {
    elements.loginButton.hidden = true;
    elements.logoutButton.hidden = false;
  } else {
    elements.loginButton.hidden = !session.canLogin;
    elements.logoutButton.hidden = true;
  }
  updateDeploymentBadge();
  updateRetiredBadge();
}

function renderErrors(errors) {
  elements.errorList.replaceChildren();
  if (!errors || errors.length === 0) {
    elements.errorBanner.hidden = true;
    return;
  }
  for (const item of errors) {
    const row = createElement("li");
    row.textContent = item.file ? `${item.file}：${item.message}` : item.message;
    elements.errorList.append(row);
  }
  elements.errorBanner.hidden = false;
}

function matchesStatusFilter(service, filter) {
  if (filter === "managed" && !service.control?.managed) {
    return false;
  }
  const status = aggregateServiceStatus(service);
  if (filter === "normal" && status.key !== "normal") {
    return false;
  }
  if (filter === "abnormal" && status.key !== "abnormal") {
    return false;
  }
  return true;
}

function matchesSearch(service) {
  if (!state.query) {
    return true;
  }
  const haystack = [
    service.name,
    service.id,
    service.description,
    service.host,
    ...(service.tags || []),
  ]
    .join(" ")
    .toLowerCase();
  return haystack.includes(state.query);
}

function matchesFilter(service) {
  return matchesStatusFilter(service, state.filter) && matchesSearch(service);
}

function renderFilterCounts() {
  const services = state.data?.services || [];
  const counts = {
    all: services.length,
    normal: services.filter((service) => matchesStatusFilter(service, "normal")).length,
    managed: services.filter((service) => matchesStatusFilter(service, "managed")).length,
    abnormal: services.filter((service) => matchesStatusFilter(service, "abnormal")).length,
  };
  for (const element of document.querySelectorAll("[data-filter-count]")) {
    const key = element.dataset.filterCount;
    element.textContent = String(counts[key] ?? 0);
  }
}

function clearDetailSizePolling() {
  if (state.detailSizeTimer !== null) {
    window.clearTimeout(state.detailSizeTimer);
    state.detailSizeTimer = null;
  }
}

function scheduleDetailSizePolling() {
  clearDetailSizePolling();
  if (
    !state.session?.authenticated ||
    !elements.detailDialog.open ||
    state.detailInfo?.size?.status !== "scanning"
  ) {
    return;
  }
  state.detailSizeTimer = window.setTimeout(() => {
    state.detailSizeTimer = null;
    if (
      state.detailService &&
      state.session?.authenticated &&
      elements.detailDialog.open
    ) {
      loadManagementInfo(state.detailService, state.detailToken, {
        sizeOnly: true,
        poll: true,
      });
    }
  }, 1500);
}

function createDetailLogsState() {
  return {
    expanded: false,
    files: [],
    selected: "",
    content: "",
    truncated: false,
    filesTruncated: false,
    view: { status: "idle", error: "" },
    timer: null,
    controller: null,
    request: 0,
    followBottom: true,
  };
}

function clearDetailLogsTimer() {
  if (state.detailLogs.timer !== null) {
    window.clearTimeout(state.detailLogs.timer);
    state.detailLogs.timer = null;
  }
}

function abortDetailLogsRequest() {
  if (state.detailLogs.controller) {
    state.detailLogs.controller.abort();
    state.detailLogs.controller = null;
  }
  state.detailLogs.request += 1;
}

function stopDetailLogs() {
  clearDetailLogsTimer();
  abortDetailLogsRequest();
}

function resetDetailLogs() {
  stopDetailLogs();
  state.detailLogs = createDetailLogsState();
}

function scheduleDetailLogsPolling() {
  clearDetailLogsTimer();
  if (
    !state.detailLogs.expanded ||
    !state.session?.authenticated ||
    !state.detailService ||
    !elements.detailDialog.open ||
    document.hidden
  ) {
    return;
  }
  state.detailLogs.timer = window.setTimeout(() => {
    state.detailLogs.timer = null;
    loadDetailLogs();
  }, 2000);
}

function logFileLabel(file) {
  return `${file.path} · ${formatBytes(file.size)} · ${formatDate(file.modifiedAt)}`;
}

function updateDetailLogsView({ followBottom = false } = {}) {
  const section = elements.detailBody.querySelector("[data-log-section]");
  if (!section) {
    return;
  }
  const logs = state.detailLogs;
  const files = Array.isArray(logs.files) ? logs.files : [];
  const select = section.querySelector("[data-log-select]");
  const refresh = section.querySelector("[data-log-refresh]");
  const copy = section.querySelector("[data-log-copy]");
  const error = section.querySelector("[data-log-error]");
  const errorMessage = section.querySelector("[data-log-error-message]");
  const empty = section.querySelector("[data-log-empty]");
  const viewport = section.querySelector("[data-log-viewport]");
  const pre = section.querySelector("[data-log-content]");
  const notices = section.querySelector("[data-log-notices]");

  const signature = files.map((file) => file.path).join("\n");
  if (select.dataset.signature !== signature) {
    const options = files.map((file) => {
      const option = document.createElement("option");
      option.value = file.path;
      option.textContent = logFileLabel(file);
      return option;
    });
    select.replaceChildren(...options);
    select.dataset.signature = signature;
  }
  for (const [index, file] of files.entries()) {
    const option = select.options[index];
    const label = logFileLabel(file);
    if (option && option.textContent !== label) {
      option.textContent = label;
    }
  }
  select.value = logs.selected;
  select.disabled = files.length === 0 || logs.view.status === "loading";

  const busy = logs.view.status === "loading" || logs.view.status === "refreshing";
  refresh.disabled = busy || files.length === 0;
  refresh.setAttribute("aria-busy", busy ? "true" : "false");
  refresh.replaceChildren(busy ? spinner() : icon("refresh"));
  refresh.title = busy ? "正在刷新日志" : "刷新日志";
  copy.disabled = logs.content === "";

  const showError = logs.view.status === "error" && logs.view.error !== "";
  error.hidden = !showError;
  errorMessage.textContent = showError ? logs.view.error : "";

  const noticeItems = [];
  if (logs.filesTruncated) {
    noticeItems.push("文件较多，仅列出最近 200 个");
  }
  if (logs.truncated) {
    noticeItems.push("内容较长，仅显示末尾部分（最多 300 行）");
  }
  notices.textContent = noticeItems.join(" · ");
  notices.hidden = noticeItems.length === 0;

  const hasContent = logs.content !== "";
  const showViewport = hasContent && !(showError && files.length === 0);
  viewport.hidden = !showViewport;
  const showEmpty = !showViewport && !(showError && files.length === 0);
  empty.hidden = !showEmpty;
  if (showEmpty) {
    if (logs.view.status === "loading" || logs.view.status === "idle") {
      empty.textContent = "正在读取日志…";
    } else if (files.length === 0) {
      empty.textContent = "暂无日志";
    } else {
      empty.textContent = "日志文件为空";
    }
  }

  const previousScroll = viewport.scrollTop;
  pre.textContent = logs.content;
  if (showViewport) {
    const shouldFollow = followBottom || logs.followBottom;
    viewport.scrollTop = shouldFollow
      ? viewport.scrollHeight
      : Math.min(previousScroll, viewport.scrollHeight);
    logs.followBottom = shouldFollow;
  }
}

async function loadDetailLogs({ file, initial = false } = {}) {
  const logs = state.detailLogs;
  const service = state.detailService;
  const token = state.detailToken;
  if (
    !service ||
    !logs.expanded ||
    !state.session?.authenticated ||
    !elements.detailDialog.open ||
    document.hidden
  ) {
    return;
  }

  clearDetailLogsTimer();
  abortDetailLogsRequest();
  const controller = new AbortController();
  logs.controller = controller;
  const request = logs.request;
  const switched = file !== undefined;
  if (switched) {
    logs.selected = file;
    logs.content = "";
    logs.followBottom = true;
  }
  if (switched || logs.view.status === "idle" || logs.view.status === "error") {
    logs.view = { status: "loading", error: "" };
  } else {
    logs.view = { status: "refreshing", error: "" };
  }
  updateDetailLogsView({ followBottom: switched });

  try {
    const query = logs.selected ? `?file=${encodeURIComponent(logs.selected)}` : "";
    const page = await api(
      `/api/services/${encodeURIComponent(service.id)}/logs${query}`,
      { signal: controller.signal },
    );
    if (
      controller !== logs.controller ||
      request !== logs.request ||
      token !== state.detailToken ||
      service.id !== state.detailService?.id ||
      !elements.detailDialog.open ||
      !logs.expanded
    ) {
      return;
    }
    const selectedChanged = logs.selected !== (page.selected || "");
    logs.files = Array.isArray(page.files) ? page.files : [];
    logs.selected = page.selected || "";
    logs.content = page.content || "";
    logs.truncated = Boolean(page.truncated);
    logs.filesTruncated = Boolean(page.filesTruncated);
    logs.view = { status: "ready", error: "" };
    if (initial || switched || selectedChanged) {
      logs.followBottom = true;
    }
    updateDetailLogsView({
      followBottom: initial || switched || selectedChanged,
    });
  } catch (error) {
    if (error.name === "AbortError" || request !== logs.request) {
      return;
    }
    if (error.status === 401) {
      stopDetailLogs();
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    logs.view = {
      status: "error",
      error: error.message || "无法读取日志",
    };
    updateDetailLogsView();
  } finally {
    if (logs.controller === controller) {
      logs.controller = null;
    }
    if (request === logs.request) {
      scheduleDetailLogsPolling();
    }
  }
}

function detailLogsSection() {
  const section = createElement("section", "detail-section log-section");
  section.dataset.logSection = "";
  const disclosure = createElement("details", "log-disclosure");
  disclosure.open = state.detailLogs.expanded;
  const summary = createElement("summary", "log-summary");
  const title = createElement("span", "log-summary-title");
  title.append(icon("log"), createElement("span", "", "日志"));
  summary.append(title, icon("chevron-down", "icon icon-small log-chevron"));

  const body = createElement("div", "log-body");
  const toolbar = createElement("div", "log-toolbar");
  const select = createElement("select", "log-select");
  select.dataset.logSelect = "";
  select.setAttribute("aria-label", "选择日志文件");
  const actions = createElement("div", "log-toolbar-actions");
  const refresh = createElement("button", "button button-icon");
  refresh.type = "button";
  refresh.dataset.logRefresh = "";
  refresh.setAttribute("aria-label", "刷新日志");
  refresh.title = "刷新日志";
  const copy = createElement("button", "button button-icon");
  copy.type = "button";
  copy.dataset.logCopy = "";
  copy.append(icon("copy"));
  copy.setAttribute("aria-label", "复制当前日志内容");
  copy.title = "复制当前日志内容";
  actions.append(refresh, copy);
  toolbar.append(select, actions);

  const notices = createElement("p", "log-notices");
  notices.dataset.logNotices = "";
  notices.hidden = true;
  const error = createElement("div", "inline-alert log-error");
  error.dataset.logError = "";
  error.hidden = true;
  const errorCopy = createElement("div");
  errorCopy.append(
    createElement("strong", "", "日志刷新失败"),
    (() => {
      const message = createElement("p");
      message.dataset.logErrorMessage = "";
      return message;
    })(),
  );
  error.append(icon("alert"), errorCopy);
  const empty = createElement("div", "log-empty");
  empty.dataset.logEmpty = "";
  const viewport = createElement("div", "log-viewport");
  viewport.dataset.logViewport = "";
  viewport.tabIndex = 0;
  viewport.setAttribute("role", "region");
  viewport.setAttribute("aria-label", "日志内容");
  const pre = createElement("pre");
  pre.dataset.logContent = "";
  viewport.append(pre);

  select.addEventListener("change", () => {
    loadDetailLogs({ file: select.value });
  });
  refresh.addEventListener("click", () => loadDetailLogs());
  copy.addEventListener("click", () => copyText(state.detailLogs.content, copy, "日志已复制"));
  viewport.addEventListener("scroll", () => {
    const atBottom =
      viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight <= 8;
    state.detailLogs.followBottom = atBottom;
  });
  disclosure.addEventListener("toggle", () => {
    state.detailLogs.expanded = disclosure.open;
    if (disclosure.open) {
      loadDetailLogs();
    } else {
      stopDetailLogs();
    }
  });

  body.append(toolbar, notices, error, empty, viewport);
  disclosure.append(summary, body);
  section.append(disclosure);
  return section;
}

function actionDisabledReason(service, action) {
  const session = state.session;
  if (!service.control?.managed) {
    return "该服务未声明 Windows 服务控制";
  }
  if (!session?.authenticated) {
    return "请先登录";
  }
  if (!service.control.enabled) {
    return "Windows 服务控制未启用";
  }
  if (state.busyServices.has(service.id)) {
    const current = ACTION_META[state.busyServices.get(service.id)];
    return current ? `${current.busy.replace("…", "")}，请稍候` : "操作正在进行";
  }
  const currentState = service.control.state;
  if (isTransitional(currentState)) {
    return `服务${controlStateLabel(currentState)}，暂不可操作`;
  }
  if (currentState === "paused") {
    return "服务已暂停，请先在服务管理器中恢复";
  }
  if (currentState === "unavailable") {
    return service.control.error || "无法查询 Windows 服务状态";
  }
  if (currentState === "unknown") {
    return "Windows 服务状态未知";
  }
  if (action === "start") {
    return currentState === "stopped" ? "" : "仅停止状态可启动";
  }
  if (action === "stop") {
    return currentState === "running" ? "" : "仅运行状态可停止";
  }
  if (action === "restart") {
    return currentState === "running" ? "" : "仅运行状态可重启";
  }
  return "不支持的操作";
}

function createActionButton(service, action, primary) {
  const meta = ACTION_META[action];
  const busy = state.busyServices.get(service.id) === action;
  const reason = actionDisabledReason(service, action);
  const button = createElement(
    "button",
    `button button-icon ${primary ? "button-primary" : "button-quiet"}`,
  );
  button.type = "button";
  button.dataset.action = action;
  if (busy) {
    button.append(spinner());
    button.disabled = true;
    button.setAttribute("aria-busy", "true");
    button.setAttribute("aria-label", `${meta.busy.replace("…", "")}：${service.name}`);
    button.title = meta.busy;
  } else {
    button.append(icon(meta.icon));
    button.disabled = reason !== "";
    button.setAttribute("aria-label", `${meta.label}：${service.name}`);
    button.title = reason || `${meta.label}：${service.name}`;
  }
  button.addEventListener("click", () => performAction(service, action, button));
  return button;
}

function createLifecycleButton(service) {
  const actions = service.control?.actions || [];
  const action = service.control?.state === "stopped" ? "start" : "stop";
  const meta = ACTION_META[action];
  const busyAction = state.busyServices.get(service.id);
  const transitioning = isTransitional(service.control?.state);
  const declared = actions.includes(action);
  const reason = actionDisabledReason(service, action) || (
    declared ? "" : `清单未授权${meta.label}`
  );
  const busy = Boolean(busyAction) || transitioning;
  const button = createElement(
    "button",
    `button button-icon ${action === "start" && !busy && reason === "" ? "button-primary" : "button-quiet"}`,
  );
  button.type = "button";
  button.dataset.action = action;

  if (busy) {
    const activeMeta = ACTION_META[busyAction];
    const busyLabel = activeMeta?.busy || `服务${controlStateLabel(service.control?.state)}`;
    button.append(spinner());
    button.disabled = true;
    button.setAttribute("aria-busy", "true");
    button.setAttribute("aria-label", `${busyLabel.replace("…", "")}：${service.name}`);
    button.title = busyLabel;
  } else {
    button.append(icon(meta.icon));
    button.disabled = reason !== "";
    button.setAttribute("aria-label", `${meta.label}：${service.name}`);
    button.title = reason || `${meta.label}：${service.name}`;
  }
  button.addEventListener("click", () => performAction(service, action, button));
  return button;
}

function createOpenLink(service, primary) {
  const link = createElement(
    "a",
    `button button-icon ${primary ? "button-primary" : "button-quiet"}`,
  );
  link.href = service.homepage;
  link.target = "_blank";
  link.rel = "noopener noreferrer";
  link.append(icon("external"));
  link.setAttribute("aria-label", `打开 ${service.name}`);
  link.title = `在新窗口打开 ${service.host || service.name}`;
  return link;
}

function createServiceCard(service) {
  const aggregateStatus = aggregateServiceStatus(service);
  const card = createElement(
    "article",
    `service-card${aggregateStatus.key === "abnormal" ? " has-abnormal-status" : ""}`,
  );
  card.dataset.serviceId = service.id;

  const detailTrigger = createElement("button", "card-detail-trigger");
  detailTrigger.type = "button";
  detailTrigger.setAttribute("aria-label", `查看服务详情：${service.name}`);
  detailTrigger.title = `查看 ${service.name} 详情`;
  detailTrigger.addEventListener("click", () => openDetails(service, detailTrigger));

  const head = createElement("div", "card-head");
  const serviceIcon = createElement("div", "service-icon");
  const fallbackText = () => serviceIcon.replaceChildren(document.createTextNode(initials(service.name)));
  if (service.icon) {
    const image = document.createElement("img");
    image.src = service.icon;
    image.alt = "";
    image.loading = "lazy";
    image.referrerPolicy = "no-referrer";
    image.addEventListener("error", fallbackText);
    serviceIcon.append(image);
  } else {
    serviceIcon.textContent = initials(service.name);
  }

  const title = createElement("div", "card-title");
  title.append(
    createElement("h3", "", service.name),
    createElement("p", "service-host", service.host || service.id),
  );

  const cardStatus = createElement("div", "card-status");
  cardStatus.append(statusLamp(aggregateStatus));
  head.append(serviceIcon, title, cardStatus);

  const description = createElement(
    "p",
    "service-description",
    service.description || "该项目尚未填写描述。",
  );

  const tags = createElement("div", "tag-row");
  for (const tag of (service.tags || []).slice(0, 4)) {
    tags.append(createElement("span", "tag", tag));
  }
  if ((service.version || "").trim()) {
    tags.append(createElement("span", "tag tag-version", `v${service.version}`));
  }

  const footer = createElement("div", "card-footer");
  const actions = createElement("div", "service-actions");
  const declaredActions = service.control?.managed ? service.control.actions || [] : [];
  if (state.session?.authenticated && service.control?.managed) {
    actions.append(createLifecycleButton(service));
    if (
      service.control.state === "running" &&
      declaredActions.includes("restart")
    ) {
      actions.append(createActionButton(service, "restart", false));
    }
  }
  actions.append(createOpenLink(service, false));
  footer.append(actions);
  card.append(detailTrigger, head, description, tags, footer);
  return card;
}

function renderServices() {
  if (!state.data) {
    return;
  }
  const services = state.data.services || [];
  const visible = services.filter(matchesFilter);
  renderFilterCounts();
  elements.grid.replaceChildren();
  elements.resultNote.textContent = `显示 ${visible.length} / ${services.length} 个服务`;

  if (visible.length === 0) {
    const empty = createElement("div", "empty-state");
    const mark = createElement("div", "empty-mark");
    mark.append(icon("server"));
    const heading = createElement(
      "h3",
      "",
      services.length === 0 ? "服务目录还是空的" : "没有匹配的服务",
    );
    const message = createElement(
      "p",
      "",
      services.length === 0
        ? "项目发布清单后会自动出现在这里，无需重启面板。"
        : "换一个关键词或筛选条件试试。",
    );
    empty.append(mark, heading, message);
    if (services.length === 0) {
      empty.append(createElement("code", "", "swpctl publish -file <manifest.json>"));
    }
    elements.grid.append(empty);
    return;
  }

  for (const service of visible) {
    elements.grid.append(createServiceCard(service));
  }
}

function render() {
  renderSession();
  renderErrors(state.data?.errors);
  renderServices();
  elements.controlBanner.hidden = Boolean(state.session?.controlEnabled);
}

async function loadSession() {
  state.session = await api("/api/session");
}

async function loadServices(force = false) {
  state.data = await api(`/api/services${force ? "?refresh=1" : ""}`);
}

async function refresh({ force = false, quiet = false } = {}) {
  if (state.loading) return false;
  state.loading = true;
  elements.refreshButton.disabled = true;
  elements.refreshButton.classList.add("is-loading");
  elements.refreshButton.setAttribute("aria-busy", "true");
  elements.refreshButton.setAttribute("aria-label", "正在同步服务状态");
  elements.refreshButton.title = "正在同步服务状态";
  try {
    await Promise.all([loadSession(), loadServices(force)]);
    if (state.session?.authenticated && state.session?.deployEnabled) {
      await loadDeployments({ quiet: true });
    }
    await loadRetired({ quiet: true });
    render();
    if (!quiet) {
      toast("服务状态已同步", "success");
    }
    return true;
  } catch (error) {
    if (!quiet) {
      toast(error.message || "无法连接 SuperWisdom panel", "error");
    }
    if (!state.data) {
      elements.resultNote.textContent = "服务目录暂时无法加载";
    }
    return false;
  } finally {
    state.loading = false;
    elements.refreshButton.disabled = false;
    elements.refreshButton.classList.remove("is-loading");
    elements.refreshButton.removeAttribute("aria-busy");
    elements.refreshButton.setAttribute("aria-label", "刷新服务状态");
    elements.refreshButton.title = "刷新服务状态";
  }
}

function openLogin() {
  if (!state.session?.canLogin && !state.session?.authenticated) {
    toast("登录入口未启用", "error");
    return;
  }
  elements.loginError.hidden = true;
  elements.loginError.textContent = "";
  elements.loginDialog.showModal();
  window.setTimeout(() => elements.loginUsername.focus(), 30);
}

function closeLogin() {
  if (elements.loginDialog.open) {
    elements.loginDialog.close();
  }
}

async function submitLogin(event) {
  event.preventDefault();
  elements.loginError.hidden = true;
  elements.loginSubmit.disabled = true;
  setButtonContent(elements.loginSubmit, "spinner", "正在验证…");
  try {
    state.session = await api("/api/login", {
      method: "POST",
      body: {
        username: elements.loginUsername.value,
        password: elements.loginPassword.value,
      },
    });
    elements.loginForm.reset();
    closeLogin();
    await loadServices(true);
    if (state.session?.deployEnabled) {
      await loadDeployments({ quiet: true });
    }
    await loadRetired({ quiet: true });
    render();
    toast("登录成功", "success");
  } catch (error) {
    elements.loginError.textContent = error.message || "登录失败";
    elements.loginError.hidden = false;
  } finally {
    elements.loginSubmit.disabled = false;
    setButtonContent(elements.loginSubmit, "login", "验证并登录");
  }
}

async function logout() {
  try {
    await api("/api/logout", { method: "POST" });
    closeDialog("detail-dialog");
    closeDialog("uninstall-dialog");
    closeDialog("deployment-dialog");
    closeDialog("deploy-approve-dialog");
    closeDialog("retired-dialog");
    closeDialog("retired-delete-dialog");
    window.clearTimeout(state.deploymentPollTimer);
    state.deploymentPollTimer = null;
    state.deployments = [];
    state.deploymentsView = { status: "idle", error: "" };
    state.deploymentHadActive = false;
    window.clearTimeout(state.retiredPollTimer);
    state.retiredPollTimer = null;
    state.retiredServices = [];
    state.retiredView = { status: "idle", error: "" };
    state.retiredSelectedKey = "";
    state.retiredDetail = null;
    state.retiredDetailView = { status: "idle", error: "" };
    state.retiredDeleteContext = null;
    state.retiredDeleteJob = null;
    state.retiredDeleteRunning = false;
    state.retiredRequest += 1;
    state.retiredDetailToken += 1;
    await loadSession();
    render();
    toast("已退出管理会话", "success");
  } catch (error) {
    toast(error.message || "退出失败", "error");
  }
}

function confirmAction({ title, message, acceptLabel, note = "", danger = false }) {
  elements.confirmTitle.textContent = title;
  elements.confirmMessage.textContent = message;
  elements.confirmAccept.textContent = acceptLabel;
  elements.confirmAccept.className = `button ${danger ? "button-danger" : "button-primary"}`;
  elements.confirmNote.textContent = note;
  elements.confirmNote.hidden = !note;
  elements.confirmDialog.showModal();

  return new Promise((resolve) => {
    const closeButton = elements.confirmDialog.querySelector("[data-confirm-cancel]");
    const finish = (value) => {
      elements.confirmAccept.removeEventListener("click", onAccept);
      elements.confirmCancel.removeEventListener("click", onCancel);
      closeButton.removeEventListener("click", onCancel);
      elements.confirmDialog.removeEventListener("cancel", onCancel);
      elements.confirmDialog.removeEventListener("click", onBackdrop);
      if (elements.confirmDialog.open) {
        elements.confirmDialog.close();
      }
      resolve(value);
    };
    const onAccept = () => finish(true);
    const onCancel = (event) => {
      if (event) event.preventDefault();
      finish(false);
    };
    const onBackdrop = (event) => {
      if (event.target === elements.confirmDialog) {
        finish(false);
      }
    };
    elements.confirmAccept.addEventListener("click", onAccept);
    elements.confirmCancel.addEventListener("click", onCancel);
    closeButton.addEventListener("click", onCancel);
    elements.confirmDialog.addEventListener("cancel", onCancel);
    elements.confirmDialog.addEventListener("click", onBackdrop);
    window.setTimeout(() => elements.confirmCancel.focus(), 30);
  });
}

async function performAction(service, action, trigger) {
  const meta = ACTION_META[action];
  let confirmed = true;
  if (action === "stop" || action === "restart") {
    confirmed = await confirmAction({
      title: action === "stop" ? `停止「${service.name}」` : `重启「${service.name}」`,
      message:
        action === "stop"
          ? `Windows 服务 ${service.control?.target || service.name} 将停止，依赖它的页面会暂时不可用。`
          : `Windows 服务 ${service.control?.target || service.name} 将短暂中断，然后重新启动。`,
      note:
        action === "stop"
          ? "已有连接可能被中断。服务停止后，可从面板再次启动。"
          : "正在处理的请求可能失败；确认没有关键任务正在运行时再继续。",
      acceptLabel: action === "stop" ? "停止服务" : "立即重启",
      danger: action === "stop",
    });
    if (!confirmed) {
      trigger?.focus();
      return;
    }
  }

  state.busyServices.set(service.id, action);
  renderServices();
  try {
    const result = await api(
      `/api/services/${encodeURIComponent(service.id)}/actions/${encodeURIComponent(action)}`,
      { method: "POST" },
    );
    toast(result.message || `${meta.label}已完成`, "success");
    if (result.warning) {
      toast(result.warning, "error");
    }
  } catch (error) {
    if (error.status === 401) {
      await loadSession().catch(() => {});
      render();
      openLogin();
    }
    toast(error.message || `${meta.label}失败`, "error");
  } finally {
    state.busyServices.delete(service.id);
    try {
      await loadServices(true);
      render();
    } catch {
      renderServices();
    }
  }
}

const DEPLOYMENT_STATUS = {
  uploaded: { label: "待批准", tone: "warn" },
  approved: { label: "已批准", tone: "warn" },
  running: { label: "部署中", tone: "warn" },
  succeeded: { label: "部署成功", tone: "good" },
  failed: { label: "部署失败", tone: "danger" },
  rejected: { label: "已拒绝", tone: "neutral" },
  "needs-attention": { label: "需人工处理", tone: "danger" },
};

function deploymentStatus(job) {
  if (job.packageExpired && job.status === "uploaded") {
    return { label: "发布包已过期", tone: "danger" };
  }
  return DEPLOYMENT_STATUS[job.status] || {
    label: job.status || "状态未知",
    tone: "neutral",
  };
}

function deploymentIsActive(job) {
  return job.status === "approved" || job.status === "running";
}

function deploymentIsPending(job) {
  return ["uploaded", "approved", "running", "failed", "needs-attention"].includes(
    job.status,
  );
}

function deploymentDuration(job) {
  if (!job.startedAt) {
    return "";
  }
  const start = new Date(job.startedAt).getTime();
  const end = job.completedAt ? new Date(job.completedAt).getTime() : Date.now();
  if (Number.isNaN(start) || Number.isNaN(end)) {
    return "";
  }
  const seconds = Math.max(0, Math.round((end - start) / 1000));
  if (seconds < 60) {
    return `${seconds} 秒`;
  }
  const minutes = Math.floor(seconds / 60);
  const remainder = seconds % 60;
  if (minutes < 60) {
    return `${minutes} 分 ${remainder} 秒`;
  }
  return `${Math.floor(minutes / 60)} 小时 ${minutes % 60} 分`;
}

function deploymentCurrentStep(job) {
  const steps = job.steps || [];
  const running = steps.find((step) => step.status === "running");
  if (running) {
    const definition = DEPLOY_STEP_DEFINITIONS.find((item) => item.name === running.name);
    return definition?.label || running.name;
  }
  const changed = [...steps]
    .reverse()
    .find((step) => step.status && step.status !== "pending");
  if (!changed) {
    return job.status === "uploaded" ? "等待管理员批准" : "等待执行";
  }
  const definition = DEPLOY_STEP_DEFINITIONS.find((item) => item.name === changed.name);
  return definition?.label || changed.name;
}

function shortHash(hash) {
  if (!hash) return "—";
  if (hash.length <= 24) return hash;
  return `${hash.slice(0, 12)}…${hash.slice(-8)}`;
}

function mergeDeploymentJob(job) {
  if (!job?.id) return;
  const index = state.deployments.findIndex((item) => item.id === job.id);
  if (index >= 0) {
    state.deployments[index] = job;
  } else {
    state.deployments.unshift(job);
  }
  state.deployments.sort(
    (left, right) => new Date(right.uploadedAt).getTime() - new Date(left.uploadedAt).getTime(),
  );
  state.deploymentsView = { status: "ready", error: "" };
  updateDeploymentBadge();
}

function deploymentCard(job) {
  const status = deploymentStatus(job);
  const card = createElement("article", `deployment-card is-${status.tone}`);
  card.dataset.deploymentId = job.id;

  const head = createElement("div", "deployment-card-head");
  const mark = createElement("span", "deployment-mark");
  mark.append(icon("rocket"));
  const heading = createElement("div", "deployment-heading");
  const titleRow = createElement("div", "deployment-title-row");
  titleRow.append(
    createElement("h3", "", job.name || job.serviceId),
    statusPill(status.label, status.tone, job.error || ""),
  );
  heading.append(
    titleRow,
    createElement(
      "p",
      "deployment-subtitle",
      `${job.serviceId} · ${job.firstInstall ? "首次安装" : `从 ${job.previousVersion || "未知版本"} 更新`} → v${job.version}`,
    ),
  );
  head.append(mark, heading);

  const facts = createElement("dl", "deployment-facts");
  facts.append(
    detailRow("Windows 服务", job.targetService || "—", { mono: true }),
    detailRow("发布包", `${formatBytes(job.packageBytes)} · ${shortHash(job.packageSha256)}`, {
      mono: true,
      title: job.packageSha256,
    }),
    detailRow("上传时间", formatDate(job.uploadedAt)),
    detailRow("当前步骤", deploymentCurrentStep(job)),
  );
  const duration = deploymentDuration(job);
  if (duration) {
    facts.append(detailRow(job.completedAt ? "执行耗时" : "已运行", duration));
  }
  card.append(head, facts);

  if (!job.firstInstall && job.backupMode === "none") {
    const warning = createElement("p", "deployment-inline-warning");
    warning.append(
      icon("alert", "icon icon-small"),
      document.createTextNode("此更新未声明数据副本；健康检查失败时只恢复程序目录。"),
    );
    card.append(warning);
  }
  if (job.packageExpired) {
    const expired = createElement("p", "deployment-inline-error");
    expired.append(
      icon("alert", "icon icon-small"),
      document.createTextNode(job.warning || "发布包已超过保留期，请从开发机重新上传。"),
    );
    card.append(expired);
  } else if (job.warning && !["approved", "running"].includes(job.status)) {
    const note = createElement("p", "deployment-inline-note");
    note.append(
      icon("info", "icon icon-small"),
      document.createTextNode(`提示：${job.warning}`),
    );
    card.append(note);
  }
  if (job.error && !job.packageExpired) {
    card.append(createElement("p", "deployment-inline-error", job.error));
  }

  if (
    ["running", "failed", "needs-attention", "succeeded"].includes(job.status) ||
    job.steps?.some((step) => step.status !== "pending")
  ) {
    const disclosure = document.createElement("details");
    disclosure.className = "deployment-steps-disclosure";
    const summary = document.createElement("summary");
    summary.append(
      icon("chevron-down", "icon icon-small disclosure-icon"),
      document.createTextNode("查看固定部署步骤"),
    );
    const steps = createElement("div", "operation-steps deployment-steps");
    renderOperationSteps(steps, job.steps, DEPLOY_STEP_DEFINITIONS);
    disclosure.append(summary, steps);
    disclosure.open =
      job.status === "running" ||
      job.status === "failed" ||
      job.status === "needs-attention";
    card.append(disclosure);
  }

  const actions = createElement("div", "deployment-card-actions");
  if (job.status === "uploaded" && !job.packageExpired) {
    const approve = createElement("button", "button button-primary");
    approve.type = "button";
    approve.append(icon("shield"), document.createTextNode("审核并批准"));
    approve.addEventListener("click", () => openApprove(job));
    const reject = createElement("button", "button button-quiet");
    reject.type = "button";
    reject.append(icon("close"), document.createTextNode("拒绝发布"));
    reject.addEventListener("click", () => rejectDeployment(job));
    actions.append(approve, reject);
  } else if (job.packageExpired && job.status === "uploaded") {
    const label = createElement("span", "deployment-action-note");
    label.append(icon("upload", "icon icon-small"), document.createTextNode("请在开发机重新上传"));
    actions.append(label);
  } else if (deploymentIsActive(job)) {
    const label = createElement("span", "deployment-action-note");
    if (job.status === "approved") {
      label.append(spinner(), document.createTextNode("已批准，等待执行"));
    } else {
      label.append(spinner(), document.createTextNode(`正在${deploymentCurrentStep(job)}`));
    }
    actions.append(label);
  }
  if (actions.childNodes.length > 0) {
    card.append(actions);
  }
  return card;
}

function renderDeployments() {
  updateDeploymentBadge();
  const jobs = state.deployments;
  const uploaded = jobs.filter((job) => job.status === "uploaded" && !job.packageExpired).length;
  const active = jobs.filter(deploymentIsActive).length;
  const attention = jobs.filter((job) => job.status === "needs-attention").length;
  const summary = [];
  if (uploaded > 0) summary.push(`${uploaded} 个待批准`);
  if (active > 0) summary.push(`${active} 个执行中`);
  if (attention > 0) summary.push(`${attention} 个需人工处理`);
  elements.deploymentSummary.textContent =
    summary.length > 0 ? summary.join(" · ") : "没有待处理的发布任务";

  for (const filter of elements.deploymentFilters) {
    const activeFilter = filter.dataset.deployFilter === state.deploymentFilter;
    filter.classList.toggle("is-active", activeFilter);
    filter.setAttribute("aria-pressed", activeFilter ? "true" : "false");
  }

  elements.deploymentList.replaceChildren();
  if (state.deploymentsView.status === "loading" && jobs.length === 0) {
    for (let index = 0; index < 2; index += 1) {
      const skeleton = createElement("div", "deployment-card skeleton-card");
      skeleton.append(
        createElement("span", "skeleton-line short"),
        createElement("span", "skeleton-line"),
        createElement("span", "skeleton-line medium"),
      );
      elements.deploymentList.append(skeleton);
    }
    return;
  }
  if (state.deploymentsView.status === "error" && jobs.length === 0) {
    const alert = createElement("div", "inline-alert");
    alert.append(
      icon("alert"),
      (() => {
        const copy = createElement("div");
        copy.append(
          createElement("strong", "", "部署队列不可用"),
          createElement("p", "", state.deploymentsView.error || "暂时无法读取部署任务。"),
        );
        return copy;
      })(),
    );
    const retry = createElement("button", "button button-icon");
    retry.type = "button";
    retry.append(icon("refresh"));
    retry.setAttribute("aria-label", "重试读取部署队列");
    retry.title = "重试读取部署队列";
    retry.addEventListener("click", () => loadDeployments());
    elements.deploymentList.append(alert, retry);
    return;
  }

  const visible =
    state.deploymentFilter === "pending" ? jobs.filter(deploymentIsPending) : jobs;
  if (visible.length === 0) {
    const empty = createElement("div", "deployment-empty");
    const mark = createElement("span", "deployment-empty-mark");
    mark.append(icon("rocket"));
    empty.append(
      mark,
      createElement(
        "h3",
        "",
        state.deploymentFilter === "pending" ? "没有待处理的发布" : "还没有部署记录",
      ),
      createElement(
        "p",
        "",
        state.deploymentFilter === "pending"
          ? "开发机完成本地构建后执行 swpctl deploy，新的发布包会出现在这里。"
          : "首次部署成功后，版本历史也会显示在这个队列中。",
      ),
    );
    elements.deploymentList.append(empty);
    return;
  }
  for (const job of visible) {
    elements.deploymentList.append(deploymentCard(job));
  }
}

async function loadDeployments({ quiet = false } = {}) {
  if (!state.session?.authenticated || !state.session?.deployEnabled) {
    state.deployments = [];
    state.deploymentsView = { status: "idle", error: "" };
    renderDeployments();
    return false;
  }
  const request = ++state.deploymentRequest;
  if (!quiet || state.deployments.length === 0) {
    state.deploymentsView = { status: "loading", error: "" };
    renderDeployments();
  }
  elements.deploymentRefresh.disabled = true;
  try {
    const payload = await api("/api/deployments");
    if (request !== state.deploymentRequest) {
      return false;
    }
    const wasActive = state.deploymentHadActive;
    state.deployments = Array.isArray(payload?.deployments) ? payload.deployments : [];
    state.deploymentsView = { status: "ready", error: "" };
    const hasActive = state.deployments.some(deploymentIsActive);
    state.deploymentHadActive = hasActive;
    renderDeployments();
    syncDeploymentPolling();
    if (wasActive && !hasActive) {
      refresh({ quiet: true });
    }
    return true;
  } catch (error) {
    if (request !== state.deploymentRequest) {
      return false;
    }
    if (error.status === 401) {
      closeDialog("deployment-dialog");
      closeDialog("deploy-approve-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return false;
    }
    state.deploymentsView = {
      status: "error",
      error: error.message || "无法读取部署队列",
    };
    renderDeployments();
    return false;
  } finally {
    if (request === state.deploymentRequest) {
      elements.deploymentRefresh.disabled = false;
    }
  }
}

function syncDeploymentPolling() {
  window.clearTimeout(state.deploymentPollTimer);
  state.deploymentPollTimer = null;
  if (
    !elements.deploymentDialog.open ||
    document.hidden ||
    !state.session?.authenticated ||
    !state.deployments.some(deploymentIsActive)
  ) {
    return;
  }
  state.deploymentPollTimer = window.setTimeout(async () => {
    await loadDeployments({ quiet: true });
    syncDeploymentPolling();
  }, 2500);
}

function openDeployments() {
  if (!state.session?.authenticated) {
    openLogin();
    return;
  }
  if (!state.session.deployEnabled) {
    toast("部署功能未启用", "error");
    return;
  }
  state.deploymentFilter = "pending";
  elements.deploymentDialog.showModal();
  loadDeployments();
}

function retiredDeletionStateLabel(value) {
  const labels = {
    queued: "排队中",
    running: "删除中",
    succeeded: "已永久删除",
    failed: "删除失败",
    "needs-attention": "需人工处理",
  };
  return labels[value] || value || "状态未知";
}

function retiredDeletionTriggerLabel(value) {
  return value === "retention" ? "自动回收" : "管理员手动";
}

function retiredDeletionTone(value) {
  if (value === "succeeded") return "good";
  if (value === "failed" || value === "needs-attention") return "danger";
  if (value === "queued" || value === "running") return "warn";
  return "neutral";
}

function retiredDeletionIsActive(job) {
  return job?.state === "queued" || job?.state === "running";
}

function retiredDeletionIsTerminal(job) {
  return ["succeeded", "failed", "needs-attention"].includes(job?.state);
}

function readRetiredVisibility() {
  try {
    return window.localStorage.getItem("superwisdom.showRetired") === "true";
  } catch {
    return false;
  }
}

function writeRetiredVisibility(value) {
  try {
    window.localStorage.setItem("superwisdom.showRetired", value ? "true" : "false");
  } catch {
    // A blocked localStorage must not prevent session-only use of the toggle.
  }
}

function retiredRecordTime(item) {
  const value = new Date(item?.completedAt || 0).getTime();
  return Number.isNaN(value) ? 0 : value;
}

function retentionRemaining(expiresAt) {
  const expiry = new Date(expiresAt || 0).getTime();
  if (Number.isNaN(expiry) || expiry <= 0) {
    return "到期时间未知";
  }
  const remaining = expiry - Date.now();
  if (remaining <= 0) {
    return "已到期，等待自动回收";
  }
  const totalMinutes = Math.ceil(remaining / 60000);
  const days = Math.floor(totalMinutes / 1440);
  const hours = Math.floor((totalMinutes % 1440) / 60);
  const minutes = totalMinutes % 60;
  if (days > 0) {
    return `约 ${days} 天 ${hours} 小时`;
  }
  if (hours > 0) {
    return `约 ${hours} 小时 ${minutes} 分钟`;
  }
  return `约 ${Math.max(1, minutes)} 分钟`;
}

function retentionStateMeta(item) {
  const deletion = item?.deletion;
  if (retiredDeletionIsActive(deletion)) {
    return deletion.trigger === "retention"
      ? { label: "正在自动回收", tone: "warn" }
      : { label: "正在永久删除", tone: "warn" };
  }
  switch (item?.retentionState) {
    case "due":
      return { label: "等待自动回收", tone: "warn" };
    case "deleting":
      return { label: "正在删除", tone: "warn" };
    case "blocked":
      return { label: "自动回收受阻", tone: "danger" };
    case "pending":
      return { label: "保留中", tone: "neutral" };
    default:
      return deletion
        ? {
            label: retiredDeletionStateLabel(deletion.state),
            tone: retiredDeletionTone(deletion.state),
          }
        : { label: "保留中", tone: "neutral" };
  }
}

function retiredDeletionForServices(items) {
  const candidates = (items || [])
    .map((item) => item.deletion)
    .filter(Boolean)
    .sort((left, right) => {
      const leftTime = new Date(left.updatedAt || left.startedAt || 0).getTime();
      const rightTime = new Date(right.updatedAt || right.startedAt || 0).getTime();
      return (rightTime || 0) - (leftTime || 0);
    });
  return candidates[0] || null;
}

function updateRetiredRecordDeletion(job) {
  if (!job?.key) return;
  state.retiredServices = state.retiredServices.map((item) =>
    item.key === job.key ? { ...item, deletion: job } : item,
  );
  if (state.retiredDetail?.key === job.key) {
    state.retiredDetail = { ...state.retiredDetail, deletion: job };
  }
}

function retiredDeleteProgress(job, { showOpen = false } = {}) {
  const wrapper = createElement("div", "retired-deletion-progress");
  const head = createElement("div", "operation-head");
  head.append(
    statusPill(
      retiredDeletionStateLabel(job.state),
      retiredDeletionTone(job.state),
      job.error || "",
    ),
    createElement(
      "span",
      "operation-time",
      `${retiredDeletionTriggerLabel(job.trigger)} · 更新于 ${formatDate(job.updatedAt)}`,
    ),
  );
  wrapper.append(head);
  const steps = createElement("div", "operation-steps");
  renderOperationSteps(steps, job.steps, RETIRED_DELETE_STEP_DEFINITIONS);
  wrapper.append(steps);
  if (job.error) {
    wrapper.append(createElement("p", "operation-error", job.error));
  }
  if (showOpen && job.key && !retiredDeletionIsActive(job)) {
    const actions = createElement("div", "retired-progress-actions");
    const open = createElement("button", "button button-icon");
    open.type = "button";
    open.append(icon("archive"));
    open.setAttribute("aria-label", "查看隔离记录");
    open.title = "查看隔离记录";
    open.addEventListener("click", () => openRetiredDetailByKey(job.key));
    actions.append(open);
    wrapper.append(actions);
  }
  return wrapper;
}

function renderRetiredActiveDeletion() {
  const job = state.retiredDeleteJob;
  if (!job) {
    elements.retiredActiveDeletion.hidden = true;
    elements.retiredActiveDeletion.replaceChildren();
    return;
  }
  elements.retiredActiveDeletion.hidden = false;
  const heading = createElement("div", "retired-active-heading");
  heading.append(
    createElement("p", "section-kicker", `${retiredDeletionTriggerLabel(job.trigger)}任务`),
    createElement(
      "h3",
      "",
      retiredDeletionIsActive(job) ? "正在永久删除隔离文件" : "回收任务需要处理",
    ),
  );
  elements.retiredActiveDeletion.replaceChildren(
    heading,
    retiredDeleteProgress(job, { showOpen: true }),
  );
}

function retiredRecordStatus(item) {
  const meta = retentionStateMeta(item);
  return statusPill(
    meta.label,
    meta.tone,
    item.reason || item.deletion?.error || `自动删除时间：${formatDate(item.expiresAt)}`,
  );
}

function createRetiredCard(item) {
  const card = createElement("article", "retired-card");
  const head = createElement("div", "retired-card-head");
  const mark = createElement("span", "retired-card-mark");
  mark.append(icon("archive"));
  const copy = createElement("div", "retired-card-copy");
  copy.append(
    createElement("strong", "", item.serviceName || item.id),
    createElement("span", "", item.id),
  );
  head.append(mark, copy, retiredRecordStatus(item));

  const facts = createElement("dl", "retired-card-facts");
  facts.append(
    detailRow("隔离时间", formatDate(item.completedAt)),
    detailRow("自动删除", formatDate(item.expiresAt)),
    detailRow("剩余时间", retentionRemaining(item.expiresAt)),
    detailRow("磁盘占用", directorySizeLabel(item.size), { mono: true }),
  );
  if (item.deletion) {
    facts.append(
      detailRow(
        "最近任务",
        `${retiredDeletionTriggerLabel(item.deletion.trigger)} · ${retiredDeletionStateLabel(item.deletion.state)}`,
      ),
    );
  }
  if (item.deletion?.error) {
    facts.append(detailRow("删除任务", item.deletion.error));
  } else if (!item.canDelete && item.reason) {
    facts.append(detailRow("回收状态", item.reason));
  }

  const actions = createElement("div", "retired-card-actions");
  const open = createElement("button", "button button-icon");
  open.type = "button";
  open.append(icon("details"));
  open.setAttribute("aria-label", `查看 ${item.serviceName || item.id} 的隔离详情`);
  open.title = `查看 ${item.serviceName || item.id} 的隔离详情`;
  open.addEventListener("click", () => openRetiredDetail(item));
  actions.append(open);
  card.append(head, facts, actions);
  return card;
}

function retiredEmpty(iconName, title, message) {
  const box = createElement("div", "detail-empty retired-empty");
  const mark = createElement("span", "detail-empty-icon");
  mark.append(icon(iconName));
  box.append(mark, createElement("strong", "", title), createElement("p", "", message));
  return box;
}

function renderRetiredList() {
  elements.retiredList.replaceChildren();
  if (state.retiredView.status === "loading" && state.retiredServices.length === 0) {
    for (let index = 0; index < 2; index += 1) {
      const skeleton = createElement("div", "retired-card skeleton-card");
      skeleton.append(
        createElement("span", "skeleton-line short"),
        createElement("span", "skeleton-line"),
        createElement("span", "skeleton-line medium"),
      );
      elements.retiredList.append(skeleton);
    }
    return;
  }
  if (!state.retiredShowVisible) {
    elements.retiredList.append(
      retiredEmpty(
        "shield",
        "隔离区记录已隐藏",
        "文件仍会在卸载完成 7 天后自动永久删除；打开“显示隔离记录”可查看进度或提前删除。",
      ),
    );
    return;
  }
  if (state.retiredServices.length === 0) {
    elements.retiredList.append(
      retiredEmpty(
        "archive",
        "隔离区为空",
        "卸载后的项目文件会在这里保留 7 天，到期自动永久删除；也可以在到期前立即删除。",
      ),
    );
    return;
  }
  for (const item of state.retiredServices) {
    elements.retiredList.append(createRetiredCard(item));
  }
}

function retiredPathBlock(label, value) {
  const block = createElement("div", "retired-path-block");
  block.append(createElement("h4", "", label));
  const row = createElement("div", "path-row");
  row.append(createElement("code", "", value || "不可用"));
  if (value) {
    const copy = createElement("button", "button button-icon");
    copy.type = "button";
    copy.append(icon("copy"));
    copy.setAttribute("aria-label", `复制${label}`);
    copy.title = `复制${label}`;
    copy.addEventListener("click", () => copyText(value, copy, `${label}已复制`));
    row.append(copy);
  }
  block.append(row);
  return block;
}

function retiredDetailDangerZone(item) {
  const section = createElement("section", "danger-zone");
  const heading = createElement("div", "danger-heading");
  heading.append(
    icon("trash"),
    (() => {
      const copy = createElement("div");
      copy.append(
        createElement("h3", "", "立即永久删除"),
        createElement(
          "p",
          "",
          "可在自动删除前立即回收空间。项目数据会从磁盘永久移除，无法恢复。",
        ),
      );
      return copy;
    })(),
  );
  section.append(heading);

  const facts = createElement("dl", "detail-list detail-list-compact");
  facts.append(
    detailRow("自动删除", formatDate(item.expiresAt)),
    detailRow("剩余时间", retentionRemaining(item.expiresAt)),
  );
  if (item.deletion) {
    facts.append(
      detailRow(
        "最近任务",
        `${retiredDeletionTriggerLabel(item.deletion.trigger)} · ${retiredDeletionStateLabel(item.deletion.state)}`,
      ),
    );
  }
  section.append(facts);

  const reasons = [];
  if (!item.canDelete && item.reason) {
    reasons.push(item.reason);
  }
  if (retiredDeletionIsActive(item.deletion)) {
    reasons.push("永久删除任务正在执行，完成前不能重复提交。");
  }
  if (reasons.length > 0) {
    const list = createElement("ul", "danger-reasons");
    for (const reason of reasons) {
      list.append(createElement("li", "", reason));
    }
    section.append(list);
  }

  const canRetry = Boolean(item.deletion?.canRetry);
  const button = createElement("button", "button button-danger");
  button.type = "button";
  const label = retiredDeletionIsActive(item.deletion)
    ? "永久删除进行中"
    : "立即永久删除";
  button.append(icon("trash"), document.createTextNode(label));
  button.disabled =
    retiredDeletionIsActive(item.deletion) || (!item.canDelete && !canRetry);
  button.addEventListener("click", () => openRetiredDelete(item));
  section.append(button);
  return section;
}

function renderRetiredDetailContent() {
  elements.retiredDetailContent.replaceChildren();
  if (state.retiredDetailView.status === "loading") {
    const skeleton = createElement("div", "detail-skeleton");
    skeleton.append(
      createElement("span", "skeleton-line short"),
      createElement("span", "skeleton-line"),
      createElement("span", "skeleton-line medium"),
      createElement("span", "skeleton-line"),
    );
    elements.retiredDetailContent.append(skeleton);
    return;
  }
  if (state.retiredDetailView.status === "error") {
    elements.retiredDetailContent.append(
      auxiliaryError(
        state.retiredDetailView.error || "无法读取隔离记录。",
        () => loadRetiredDetail(state.retiredSelectedKey),
        "隔离记录不可用",
      ),
    );
    return;
  }

  const item = state.retiredDetail;
  if (!item) {
    elements.retiredDetailContent.append(
      retiredEmpty("archive", "记录不存在", "该隔离记录可能已被永久删除。"),
    );
    return;
  }

  const summary = createElement("div", "retired-detail-summary");
  const mark = createElement("span", "retired-detail-mark");
  mark.append(icon("archive"));
  const summaryCopy = createElement("div", "retired-detail-heading");
  summaryCopy.append(
    createElement("strong", "", item.serviceName || item.id),
    createElement("span", "", item.id),
    retiredRecordStatus(item),
  );
  summary.append(mark, summaryCopy);

  const facts = createElement("dl", "detail-list");
  facts.append(
    detailRow("服务 ID", item.id, { mono: true }),
    detailRow("Windows 服务", item.serviceName || "—", { mono: true }),
    detailRow("隔离完成", formatDate(item.completedAt)),
    detailRow("自动删除", formatDate(item.expiresAt)),
    detailRow("剩余时间", retentionRemaining(item.expiresAt)),
    detailRow("磁盘占用", directorySizeLabel(item.size), { mono: true }),
  );
  if (item.deletion) {
    facts.append(
      detailRow(
        "最近任务",
        `${retiredDeletionTriggerLabel(item.deletion.trigger)} · ${retiredDeletionStateLabel(item.deletion.state)}`,
      ),
    );
  }
  if (!item.canDelete && item.reason) {
    facts.append(detailRow("回收状态", item.reason));
  }

  elements.retiredDetailContent.append(summary, facts);
  elements.retiredDetailContent.append(
    retiredPathBlock("隔离目录", item.quarantinePath),
    retiredPathBlock("归档清单", item.archivePath),
  );

  if (item.deletion) {
    const deletionSection = detailSection("永久删除任务");
    deletionSection.append(retiredDeleteProgress(item.deletion));
    elements.retiredDetailContent.append(deletionSection);
  }

  elements.retiredDetailContent.append(retiredDetailDangerZone(item));
}

function renderRetired() {
  updateRetiredBadge();
  elements.retiredVisibility.checked = state.retiredShowVisible;
  elements.retiredVisibility.closest(".visibility-switch")?.classList.toggle(
    "is-checked",
    state.retiredShowVisible,
  );
  elements.retiredError.hidden = state.retiredView.status !== "error";
  elements.retiredErrorMessage.textContent = state.retiredView.error || "";
  renderRetiredActiveDeletion();

  const selected = state.retiredSelectedKey;
  elements.retiredListView.hidden = Boolean(selected);
  elements.retiredDetailView.hidden = !selected;
  if (selected) {
    elements.retiredSubtitle.textContent =
      state.retiredDetail?.id || state.retiredDetail?.serviceName || "隔离记录详情";
    renderRetiredDetailContent();
    return;
  }
  elements.retiredSubtitle.textContent =
    state.retiredServices.length > 0
      ? `${state.retiredServices.length} 条隔离记录 · 仅管理员可见`
      : "查看隔离文件和永久删除任务";
  renderRetiredList();
}

function syncRetiredPolling() {
  window.clearTimeout(state.retiredPollTimer);
  state.retiredPollTimer = null;
  if (
    document.hidden ||
    !state.session?.authenticated ||
    !retiredDeletionIsActive(state.retiredDeleteJob)
  ) {
    return;
  }
  const jobID = state.retiredDeleteJob.id;
  state.retiredPollTimer = window.setTimeout(async () => {
    await pollRetiredDeletion(jobID);
    syncRetiredPolling();
  }, 1400);
}

async function pollRetiredDeletion(jobID) {
  if (!jobID || !state.session?.authenticated) {
    return;
  }
  try {
    const job = await api(`/api/retired-deletions/${encodeURIComponent(jobID)}`);
    if (state.retiredDeleteJob?.id !== jobID) {
      return;
    }
    const wasTerminal = retiredDeletionIsTerminal(state.retiredDeleteJob);
    state.retiredDeleteJob = job;
    updateRetiredRecordDeletion(job);
    renderRetired();
    if (job.state === "succeeded") {
      state.retiredDeleteJob = null;
      state.retiredSelectedKey = "";
      state.retiredDetail = null;
      state.retiredDetailView = { status: "idle", error: "" };
      closeDialog("retired-delete-dialog");
      toast("隔离文件已永久删除", "success");
      await loadRetired({ quiet: true });
      return;
    }
    if (
      !wasTerminal &&
      (job.state === "failed" || job.state === "needs-attention")
    ) {
      toast(job.error || "永久删除未完成，请检查任务步骤", "error");
    }
  } catch (error) {
    if (error.status === 401) {
      closeDialog("retired-dialog");
      closeDialog("retired-delete-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    state.retiredDeleteJob = {
      ...(state.retiredDeleteJob || {}),
      error: error.message || "无法读取永久删除任务状态",
    };
    renderRetired();
  }
}

async function loadRetired({ quiet = false } = {}) {
  if (!state.session?.authenticated) {
    state.retiredServices = [];
    state.retiredView = { status: "idle", error: "" };
    state.retiredSelectedKey = "";
    state.retiredDetail = null;
    state.retiredDeleteJob = null;
    window.clearTimeout(state.retiredPollTimer);
    state.retiredPollTimer = null;
    renderRetired();
    return false;
  }
  const request = ++state.retiredRequest;
  if (!quiet || state.retiredServices.length === 0) {
    state.retiredView = { status: "loading", error: "" };
    renderRetired();
  }
  try {
    const payload = await api("/api/retired-services");
    if (request !== state.retiredRequest) {
      return false;
    }
    state.retiredServices = (Array.isArray(payload) ? payload : []).sort(
      (left, right) => retiredRecordTime(right) - retiredRecordTime(left),
    );
    state.retiredView = { status: "ready", error: "" };
    const deletion = retiredDeletionForServices(state.retiredServices);
    if (deletion && deletion.state !== "succeeded") {
      state.retiredDeleteJob = deletion;
    } else if (!retiredDeletionIsActive(state.retiredDeleteJob)) {
      state.retiredDeleteJob = null;
    }
    if (state.retiredSelectedKey) {
      const selected = state.retiredServices.find(
        (item) => item.key === state.retiredSelectedKey,
      );
      if (!selected) {
        state.retiredSelectedKey = "";
        state.retiredDetail = null;
        state.retiredDetailView = { status: "idle", error: "" };
      } else {
        state.retiredDetail = selected;
      }
    }
    renderRetired();
    syncRetiredPolling();
    return true;
  } catch (error) {
    if (request !== state.retiredRequest) {
      return false;
    }
    if (error.status === 401) {
      closeDialog("retired-dialog");
      closeDialog("retired-delete-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return false;
    }
    state.retiredView = {
      status: "error",
      error: error.message || "无法读取隔离区记录",
    };
    renderRetired();
    return false;
  }
}

async function loadRetiredDetail(key, token = ++state.retiredDetailToken) {
  if (!key) return;
  state.retiredDetailView = { status: "loading", error: "" };
  renderRetired();
  try {
    const item = await api(`/api/retired-services/${encodeURIComponent(key)}`);
    if (
      token !== state.retiredDetailToken ||
      key !== state.retiredSelectedKey ||
      !elements.retiredDialog.open
    ) {
      return;
    }
    state.retiredDetail = item;
    if (item.deletion && item.deletion.state !== "succeeded") {
      state.retiredDeleteJob = item.deletion;
    }
    state.retiredDetailView = { status: "ready", error: "" };
    renderRetired();
    syncRetiredPolling();
  } catch (error) {
    if (
      token !== state.retiredDetailToken ||
      key !== state.retiredSelectedKey ||
      !elements.retiredDialog.open
    ) {
      return;
    }
    if (error.status === 401) {
      closeDialog("retired-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    if (error.status === 404) {
      state.retiredSelectedKey = "";
      state.retiredDetail = null;
      state.retiredDetailView = { status: "idle", error: "" };
      await loadRetired({ quiet: true });
      toast("该隔离记录已不存在", "error");
      return;
    }
    state.retiredDetailView = {
      status: "error",
      error: error.message || "无法读取隔离记录",
    };
    renderRetired();
  }
}

function openRetiredDetail(item) {
  if (!state.session?.authenticated) {
    openLogin();
    return;
  }
  state.retiredSelectedKey = item.key;
  state.retiredDetail = item;
  state.retiredDetailToken += 1;
  elements.retiredDialog.showModal();
  loadRetiredDetail(item.key, state.retiredDetailToken);
}

function openRetiredDetailByKey(key) {
  const item = state.retiredServices.find((entry) => entry.key === key);
  if (item) {
    openRetiredDetail(item);
    return;
  }
  loadRetired().then((loaded) => {
    if (!loaded) return;
    const current = state.retiredServices.find((entry) => entry.key === key);
    if (current) {
      openRetiredDetail(current);
    }
  });
}

function backToRetiredList() {
  state.retiredDetailToken += 1;
  state.retiredSelectedKey = "";
  state.retiredDetail = null;
  state.retiredDetailView = { status: "idle", error: "" };
  renderRetired();
  elements.retiredVisibility.focus();
}

function syncRetiredDeleteSubmit() {
  const item = state.retiredDeleteContext;
  if (!item) {
    elements.retiredDeleteSubmit.disabled = true;
    return;
  }
  const typed = elements.retiredDeleteConfirmID.value === item.id;
  const allowed = item.canDelete || Boolean(state.retiredDeleteJob?.canRetry);
  elements.retiredDeleteSubmit.disabled =
    state.retiredDeleteRunning ||
    !typed ||
    !allowed ||
    retiredDeletionIsActive(state.retiredDeleteJob);
}

function setRetiredDeleteBusy(busy) {
  state.retiredDeleteRunning = busy;
  elements.retiredDeleteConfirmID.disabled = busy;
  for (const closer of elements.retiredDeleteDialog.querySelectorAll("[data-close-dialog]")) {
    closer.disabled = busy;
  }
  if (busy) {
    elements.retiredDeleteSubmit.disabled = true;
    setButtonContent(elements.retiredDeleteSubmit, "spinner", "正在提交…");
  } else {
    setButtonContent(
      elements.retiredDeleteSubmit,
      "trash",
      "立即永久删除",
    );
    syncRetiredDeleteSubmit();
  }
}

function openRetiredDelete(item) {
  if (!item || retiredDeletionIsActive(item.deletion)) {
    return;
  }
  state.retiredDeleteContext = item;
  if (item.deletion) {
    state.retiredDeleteJob = item.deletion;
  }
  elements.retiredDeleteService.textContent = `${item.serviceName || item.id}（${item.id}）`;
  elements.retiredDeleteQuarantine.textContent = item.quarantinePath || "不可用";
  elements.retiredDeleteArchive.textContent = item.archivePath || "不可用";
  elements.retiredDeleteExpectedID.textContent = item.id;
  elements.retiredDeleteConfirmID.value = "";
  elements.retiredDeleteConfirmID.disabled = false;
  elements.retiredDeleteError.hidden = true;
  elements.retiredDeleteErrorMessage.textContent = "";
  renderOperationSteps(
    elements.retiredDeleteSteps,
    item.deletion?.steps,
    RETIRED_DELETE_STEP_DEFINITIONS,
  );
  state.retiredDeleteRunning = false;
  setRetiredDeleteBusy(false);
  elements.retiredDeleteDialog.showModal();
  window.setTimeout(() => elements.retiredDeleteConfirmID.focus(), 30);
}

async function submitRetiredDelete(event) {
  event.preventDefault();
  const item = state.retiredDeleteContext;
  if (!item || state.retiredDeleteRunning) {
    return;
  }
  if (elements.retiredDeleteConfirmID.value !== item.id) {
    return;
  }
  const canAttempt = item.canDelete || Boolean(state.retiredDeleteJob?.canRetry);
  if (!canAttempt) {
    return;
  }

  setRetiredDeleteBusy(true);
  elements.retiredDeleteError.hidden = true;
  let accepted = false;
  try {
    const job = await api(
      `/api/retired-services/${encodeURIComponent(item.key)}/delete`,
      {
        method: "POST",
        body: {
          confirmId: elements.retiredDeleteConfirmID.value,
          quarantinePath: item.quarantinePath,
          archivePath: item.archivePath,
          operationUpdatedAt: item.operationUpdatedAt,
        },
      },
    );
    accepted = true;
    state.retiredDeleteJob = job;
    updateRetiredRecordDeletion(job);
    closeDialog("retired-delete-dialog");
    renderRetired();
    syncRetiredPolling();
    toast("永久删除任务已开始，隔离文件正在清理", "success");
  } catch (error) {
    state.retiredDeleteJob = error.deletion || state.retiredDeleteJob;
    if (error.deletion) {
      updateRetiredRecordDeletion(error.deletion);
      renderOperationSteps(
        elements.retiredDeleteSteps,
        error.deletion.steps,
        RETIRED_DELETE_STEP_DEFINITIONS,
      );
    }
    elements.retiredDeleteErrorMessage.textContent = error.message || "永久删除请求失败";
    elements.retiredDeleteError.hidden = false;
    if (error.status === 401) {
      closeDialog("retired-delete-dialog");
      closeDialog("retired-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
    } else {
      renderRetired();
      toast(error.message || "永久删除未完成", "error");
    }
  } finally {
    setRetiredDeleteBusy(false);
    if (accepted) {
      state.retiredDeleteContext = null;
    }
  }
}

function openRetired() {
  if (!state.session?.authenticated) {
    openLogin();
    return;
  }
  state.retiredSelectedKey = "";
  state.retiredDetail = null;
  state.retiredDetailView = { status: "idle", error: "" };
  elements.retiredDialog.showModal();
  renderRetired();
  loadRetired();
}

function deploymentCopyButton(text, label, successMessage) {
  const button = createElement("button", "button button-icon");
  button.type = "button";
  button.append(icon("copy"));
  button.setAttribute("aria-label", label);
  button.title = label;
  button.addEventListener("click", () => copyText(text, button, successMessage));
  return button;
}

function tokenSecretCard(created, { dismissLabel, note, onDismiss }) {
  const secret = createElement("div", "token-secret");
  const head = createElement("div", "token-secret-head");
  head.append(
    icon("key"),
    (() => {
      const copy = createElement("div");
      copy.append(
        createElement("strong", "", "新令牌仅显示一次"),
        createElement("p", "", note),
      );
      return copy;
    })(),
  );
  const value = createElement("div", "token-secret-value");
  value.append(
    createElement("code", "", created.token),
    deploymentCopyButton(created.token, "复制令牌", "部署令牌已复制"),
  );
  const dismiss = createElement("button", "button button-quiet button-compact");
  dismiss.type = "button";
  dismiss.append(icon("check"), document.createTextNode(dismissLabel));
  dismiss.addEventListener("click", onDismiss);
  secret.append(head, value, dismiss);
  return secret;
}

function openDeploymentTokenDialog() {
  if (!state.session?.authenticated) {
    openLogin();
    return;
  }
  if (!state.session.deployEnabled) {
    toast("部署功能未启用", "error");
    return;
  }
  elements.deploymentTokenForm.hidden = false;
  elements.deploymentTokenForm.reset();
  elements.deploymentTokenResult.hidden = true;
  elements.deploymentTokenResult.replaceChildren();
  elements.deploymentTokenError.hidden = true;
  elements.deploymentTokenErrorMessage.textContent = "";
  elements.deploymentTokenDialog.showModal();
  window.setTimeout(() => elements.deploymentTokenServiceID.focus(), 0);
}

async function submitDeploymentToken(event) {
  event.preventDefault();
  if (state.standaloneTokenBusy) return;
  const serviceId = elements.deploymentTokenServiceID.value.trim();
  const label = elements.deploymentTokenLabel.value.trim();
  if (!serviceId) {
    elements.deploymentTokenErrorMessage.textContent = "请输入项目清单中的服务 ID。";
    elements.deploymentTokenError.hidden = false;
    elements.deploymentTokenServiceID.focus();
    return;
  }

  state.standaloneTokenBusy = true;
  elements.deploymentTokenServiceID.disabled = true;
  elements.deploymentTokenLabel.disabled = true;
  elements.deploymentTokenSubmit.disabled = true;
  elements.deploymentTokenError.hidden = true;
  setButtonContent(elements.deploymentTokenSubmit, "spinner", "正在创建…");
  try {
    const created = await api("/api/deployment-tokens", {
      method: "POST",
      body: { serviceId, label },
    });
    elements.deploymentTokenForm.hidden = true;
    elements.deploymentTokenResult.hidden = false;
    elements.deploymentTokenResult.replaceChildren(
      tokenSecretCard(created, {
        dismissLabel: "完成并关闭",
        note: "关闭此窗口后将无法再次查看。请先把令牌保存到开发机的安全位置。",
        onDismiss: () => closeDialog("deployment-token-dialog"),
      }),
    );
    toast("部署令牌已创建，请立即保存", "success");
  } catch (error) {
    if (error.status === 401) {
      closeDialog("deployment-token-dialog");
      closeDialog("deployment-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    elements.deploymentTokenErrorMessage.textContent =
      error.message || "暂时无法创建部署令牌。";
    elements.deploymentTokenError.hidden = false;
  } finally {
    state.standaloneTokenBusy = false;
    elements.deploymentTokenServiceID.disabled = false;
    elements.deploymentTokenLabel.disabled = false;
    elements.deploymentTokenSubmit.disabled = false;
    setButtonContent(elements.deploymentTokenSubmit, "key", "创建令牌");
  }
}

function renderApproveJob(job) {
  state.approveJob = job;
  elements.approveTitle.textContent = `批准部署：${job.name || job.serviceId}`;
  elements.approveSubtitle.textContent =
    `${job.serviceId} · v${job.previousVersion || "无"} → v${job.version}`;
  elements.approveError.hidden = true;
  elements.approveErrorMessage.textContent = "";

  const noBackup = job.backupMode === "none";
  elements.approveWarning.hidden = !noBackup;
  if (noBackup) {
    elements.approveWarning.replaceChildren(
      icon("alert"),
      (() => {
        const copy = createElement("div");
        copy.append(
          createElement("strong", "", "此发布没有数据副本"),
          createElement(
            "p",
            "",
            "更新失败时会先恢复旧程序并尝试启动旧版本。项目数据只会在原位置保留，不会自动还原。",
          ),
        );
        return copy;
      })(),
    );
  }

  const body = elements.approveBody;
  body.replaceChildren();
  const details = createElement("dl", "detail-list deployment-approve-details");
  details.append(
    detailRow("当前版本", job.firstInstall ? "无（首次安装）" : job.previousVersion || "未知"),
    detailRow("目标版本", `v${job.version}`),
    detailRow("Windows 服务", job.targetService, { mono: true }),
    detailRow("安装目录", job.installRoot || "由 SuperWisdom 分配", { mono: true }),
    detailRow("发布包大小", formatBytes(job.packageBytes)),
    detailRow(
      "包 SHA-256",
      (() => {
        const box = createElement("span", "copy-value");
        box.append(
          createElement("code", "", job.packageSha256),
          deploymentCopyButton(job.packageSha256, "复制", "包哈希已复制"),
        );
        return box;
      })(),
      { mono: true },
    ),
    detailRow(
      "备份策略",
      job.backupMode === "copy"
        ? `复制数据，保留最近 ${job.backupKeep || 2} 份`
        : "不创建数据副本",
    ),
    detailRow("上传时间", formatDate(job.uploadedAt)),
  );
  body.append(details);

  const release = job.release;
  if (release) {
    const releaseSection = detailSection("发布内容", "superwisdom-deploy/v1");
    if (release.description) {
      releaseSection.append(createElement("p", "detail-description", release.description));
    }
    const releaseList = createElement("dl", "detail-list");
    releaseList.append(
      detailRow("健康检查", release.health || "未声明", { mono: true }),
      detailRow(
        "数据目录",
        release.data?.directories?.length ? release.data.directories.join(" · ") : "无",
        { mono: true },
      ),
    );
    if (release.ingress?.host) {
      releaseList.append(detailRow("HTTPS 入口", release.ingress.host, { mono: true }));
    }
    releaseSection.append(releaseList);
    if (job.ingressConfig) {
      const ingressHead = createElement("div", "code-block-head");
      ingressHead.append(
        createElement("strong", "", "SuperWisdom 将写入的 nginx 入口配置"),
        deploymentCopyButton(job.ingressConfig, "复制配置", "入口配置已复制"),
      );
      releaseSection.append(
        ingressHead,
        createElement("pre", "code-block", job.ingressConfig),
      );
      releaseSection.append(
        createElement(
          "p",
          "detail-footnote",
          "部署成功后 SuperWisdom 会写入该站点、执行 nginx -t 并重新加载；DNS 记录和证书仍需管理员维护。",
        ),
      );
    }
    body.append(releaseSection);
  }

  if (job.packageExpired) {
    elements.approveErrorMessage.textContent =
      job.warning || "发布包已超过保留期，请从开发机重新上传后再批准。";
    elements.approveError.hidden = false;
  }
  const canApprove = job.status === "uploaded" && !job.packageExpired;
  elements.approveSubmit.disabled = !canApprove;
  elements.approveReject.disabled = job.status !== "uploaded";
  setButtonContent(
    elements.approveSubmit,
    canApprove ? "rocket" : "lock",
    canApprove ? "批准并开始部署" : "当前不能批准",
  );
}

async function openApprove(job) {
  closeDialog("deployment-dialog");
  state.approveJob = job;
  elements.approveBody.replaceChildren();
  elements.approveDialog.showModal();
  try {
    const current = await api(`/api/deployments/${encodeURIComponent(job.id)}`);
    if (!elements.approveDialog.open) return;
    renderApproveJob(current);
  } catch (error) {
    if (error.status === 401) {
      closeDialog("deploy-approve-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    renderApproveJob(error.deployment || job);
    elements.approveErrorMessage.textContent = error.message || "无法读取最新发布信息";
    elements.approveError.hidden = false;
    elements.approveSubmit.disabled = true;
  }
}

async function submitApproval() {
  const job = state.approveJob;
  if (!job || elements.approveSubmit.disabled) {
    return;
  }
  state.deploymentBusy.add(job.id);
  elements.approveSubmit.disabled = true;
  elements.approveReject.disabled = true;
  setButtonContent(elements.approveSubmit, "spinner", "正在批准…");
  elements.approveError.hidden = true;
  try {
    const updated = await api(
      `/api/deployments/${encodeURIComponent(job.id)}/approve`,
      {
        method: "POST",
        body: {
          serviceId: job.serviceId,
          packageSha256: job.packageSha256,
        },
      },
    );
    mergeDeploymentJob(updated);
    closeDialog("deploy-approve-dialog");
    toast("部署已批准，正在启动固定执行流程", "success");
    openDeployments();
  } catch (error) {
    if (error.deployment) {
      mergeDeploymentJob(error.deployment);
      renderApproveJob(error.deployment);
    }
    elements.approveErrorMessage.textContent = error.message || "批准部署失败";
    elements.approveError.hidden = false;
    if (error.status === 401) {
      closeDialog("deploy-approve-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
    } else if (error.status === 410) {
      elements.approveSubmit.disabled = true;
      setButtonContent(elements.approveSubmit, "lock", "发布包已过期");
    } else {
      elements.approveSubmit.disabled = false;
      elements.approveReject.disabled = state.approveJob?.status !== "uploaded";
      setButtonContent(elements.approveSubmit, "rocket", "批准并开始部署");
    }
  } finally {
    state.deploymentBusy.delete(job.id);
    syncDeploymentPolling();
  }
}

async function rejectDeployment(job) {
  if (job.status !== "uploaded") {
    return;
  }
  closeDialog("deploy-approve-dialog");
  closeDialog("deployment-dialog");
  const confirmed = await confirmAction({
    title: `拒绝「${job.name || job.serviceId}」`,
    message: `发布包 v${job.version} 将标记为已拒绝，不会修改服务或项目目录。`,
    note: "开发机可以重新上传同一版本；若需要再次审核，请重新执行 swpctl deploy。",
    acceptLabel: "拒绝此发布",
    danger: true,
  });
  if (!confirmed) {
    return;
  }
  state.deploymentBusy.add(job.id);
  try {
    const updated = await api(`/api/deployments/${encodeURIComponent(job.id)}/reject`, {
      method: "POST",
      body: { reason: "管理员在 SuperWisdom panel 拒绝了该发布包" },
    });
    mergeDeploymentJob(updated);
    toast(`已拒绝 ${job.name || job.serviceId} v${job.version}`, "success");
    renderDeployments();
  } catch (error) {
    if (error.deployment) {
      mergeDeploymentJob(error.deployment);
    }
    toast(error.message || "拒绝发布失败", "error");
  } finally {
    state.deploymentBusy.delete(job.id);
  }
}

function detailSection(title, kicker = "") {
  const section = createElement("section", "detail-section");
  const heading = createElement("div", "detail-section-head");
  heading.append(createElement("h3", "", title));
  if (kicker) {
    heading.append(createElement("span", "section-kicker", kicker));
  }
  section.append(heading);
  return section;
}

function detailRow(label, content, options = {}) {
  const row = createElement("div", "detail-row");
  row.append(createElement("dt", "", label));
  const value = createElement("dd", options.mono ? "mono" : "");
  if (content instanceof Node) {
    value.append(content);
  } else {
    value.textContent = content;
  }
  if (options.title) {
    value.title = options.title;
  }
  row.append(value);
  return row;
}

function externalLink(url, label) {
  const link = createElement("a", "external-link");
  link.href = url;
  link.target = "_blank";
  link.rel = "noopener noreferrer";
  link.append(document.createTextNode(label), icon("external", "icon icon-small"));
  return link;
}

function tagList(tags) {
  if (!tags || tags.length === 0) {
    return document.createTextNode("无");
  }
  const list = createElement("span", "tag-row");
  for (const tag of tags) {
    list.append(createElement("span", "tag", tag));
  }
  return list;
}

function operationStateLabel(value) {
  const labels = {
    attempted: "已开始",
    partial: "部分完成",
    completed: "已完成",
    failed: "失败",
    "needs-attention": "需人工处理",
  };
  return labels[value] || value || "状态未知";
}

function operationTone(value) {
  if (value === "completed") return "good";
  if (value === "needs-attention" || value === "failed") return "danger";
  if (value === "partial" || value === "attempted") return "warn";
  return "neutral";
}

function stepStatusLabel(value) {
  const labels = {
    pending: "待执行",
    running: "进行中",
    succeeded: "已完成",
    skipped: "已跳过",
    failed: "失败",
    "rolled-back": "已回滚",
  };
  return labels[value] || value;
}

function renderOperationSteps(container, steps, definitions = UNINSTALL_STEP_DEFINITIONS) {
  container.replaceChildren();
  const records = new Map((steps || []).map((step) => [step.name, step]));
  definitions.forEach((definition, index) => {
    const record = records.get(definition.name) || {};
    const status = record.status || "pending";
    const item = createElement("div", `operation-step is-${status}`);
    const marker = createElement("span", "step-marker");
    if (status === "running") {
      marker.append(spinner());
    } else if (status === "succeeded") {
      marker.append(icon("check", "icon icon-small"));
    } else if (status === "failed") {
      marker.append(icon("alert", "icon icon-small"));
    } else if (status === "rolled-back") {
      marker.append(icon("restart", "icon icon-small"));
    } else if (status === "skipped") {
      marker.append(icon("chevron", "icon icon-small"));
    } else {
      marker.append(document.createTextNode(String(index + 1)));
    }

    const copy = createElement("div", "step-copy");
    copy.append(createElement("strong", "", definition.label));
    if (record.message) {
      copy.append(createElement("p", "", record.message));
    }
    item.append(
      marker,
      copy,
      createElement("span", `step-status is-${status}`, stepStatusLabel(status)),
    );
    container.append(item);
  });
}

function operationBlock(operation) {
  const wrapper = createElement("div", "operation-block");
  const head = createElement("div", "operation-head");
  head.append(
    statusPill(
      operationStateLabel(operation.state),
      operationTone(operation.state),
      operation.error || "",
    ),
    createElement("span", "operation-time", `更新于 ${formatDate(operation.updatedAt)}`),
  );
  wrapper.append(head);
  const steps = createElement("div", "operation-steps");
  renderOperationSteps(steps, operation.steps);
  wrapper.append(steps);
  if (operation.quarantinePath) {
    const path = createElement("div", "path-row path-row-compact");
    path.append(createElement("code", "", operation.quarantinePath));
    wrapper.append(path);
  }
  if (operation.error) {
    wrapper.append(createElement("p", "operation-error", operation.error));
  }
  return wrapper;
}

function copyFallback(text) {
  const textarea = document.createElement("textarea");
  textarea.className = "copy-fallback";
  textarea.value = text;
  textarea.setAttribute("readonly", "");
  document.body.append(textarea);
  textarea.select();
  const copied = document.execCommand("copy");
  textarea.remove();
  if (!copied) {
    throw new Error("copy failed");
  }
}

async function copyText(text, button, successMessage = "已复制到剪贴板") {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
    } else {
      copyFallback(text);
    }
    button.classList.add("is-copied");
    window.setTimeout(() => button.classList.remove("is-copied"), 1800);
    toast(successMessage, "success");
  } catch {
    toast("无法复制，请手动选择文本", "error");
  }
}

function directorySizeLabel(size) {
  if (!size) {
    return "暂不可用";
  }
  if (size.status === "available") {
    return formatBytes(size.bytes);
  }
  if (size.status === "timeout") {
    return "扫描超时，暂不可用";
  }
  return size.error || "暂不可用";
}

function managementPlaceholder(iconName, title, message) {
  const box = createElement("div", "detail-empty");
  const mark = createElement("span", "detail-empty-icon");
  mark.append(icon(iconName));
  box.append(mark, createElement("strong", "", title), createElement("p", "", message));
  return box;
}

function directorySizeControl(size) {
  const wrapper = createElement("span", "directory-size-value");
  if (!size) {
    wrapper.textContent = "暂不可用";
    return wrapper;
  }
  if (size.status === "available") {
    wrapper.textContent = formatBytes(size.bytes);
    return wrapper;
  }
  if (size.status === "scanning") {
    if (typeof size.bytes === "number") {
      wrapper.append(
        createElement("span", "size-value", formatBytes(size.bytes)),
        (() => {
          const refreshing = createElement("span", "size-refreshing");
          refreshing.append(icon("refresh", "icon icon-small"), document.createTextNode("正在更新"));
          return refreshing;
        })(),
      );
    } else {
      wrapper.textContent = "正在计算…";
    }
    return wrapper;
  }

  const message = size.status === "timeout"
    ? "扫描超时"
    : (size.error || "暂不可用");
  wrapper.append(
    createElement("span", "size-error", message),
    (() => {
      const retry = createElement("button", "button button-icon size-retry");
      retry.type = "button";
      retry.append(icon("refresh"));
      retry.setAttribute("aria-label", "重新计算磁盘占用");
      retry.title = "重新计算磁盘占用";
      retry.addEventListener("click", async () => {
        if (!state.detailService) return;
        retry.disabled = true;
        retry.setAttribute("aria-busy", "true");
        retry.replaceChildren(spinner());
        await loadManagementInfo(
          state.detailService,
          state.detailToken,
          { refreshSize: true, sizeOnly: true },
        );
      });
      return retry;
    })(),
  );
  return wrapper;
}

function updateDetailSizeSlot() {
  const slot = elements.detailBody.querySelector("[data-directory-size]");
  if (!slot) return;
  slot.replaceChildren(directorySizeControl(state.detailInfo?.size));
}

function managementContent(info) {
  if (["idle", "not-declared"].includes(state.detailView.status)) {
    return null;
  }
  const section = detailSection("项目目录");
  if (state.detailView.status === "loading") {
    const skeleton = createElement("div", "detail-skeleton");
    skeleton.append(
      createElement("span", "skeleton-line medium"),
      createElement("span", "skeleton-line"),
      createElement("span", "skeleton-line short"),
    );
    section.append(skeleton);
    return section;
  }
  if (state.detailView.status === "error") {
    const alert = createElement("div", "inline-alert");
    alert.append(
      icon("alert"),
      (() => {
        const copy = createElement("div");
        copy.append(
          createElement("strong", "", "目录信息不可用"),
          createElement("p", "", state.detailView.message || "暂时无法读取管理信息。"),
        );
        return copy;
      })(),
    );
    const retry = createElement("button", "button button-icon");
    retry.type = "button";
    retry.append(icon("refresh"));
    retry.setAttribute("aria-label", "重试读取目录信息");
    retry.title = "重试读取目录信息";
    retry.addEventListener("click", () => {
      if (state.detailService) {
        loadManagementInfo(state.detailService, state.detailToken);
      }
    });
    section.append(alert, retry);
    return section;
  }

  if (!info) {
    return null;
  }

  if (!info.directoryExists || !info.directoryIsDirectory) {
    const alert = createElement("div", "inline-alert");
    alert.append(
      icon("alert"),
      (() => {
        const copy = createElement("div");
        copy.append(
          createElement("strong", "", info.directoryExists ? "项目路径不是目录" : "项目目录不存在"),
          createElement(
            "p",
            "",
            "面板不会对不存在的目录执行卸载；请先检查项目是否被移动或删除。",
          ),
        );
        return copy;
      })(),
    );
    section.append(alert);
  }

  const pathRow = createElement("div", "path-row");
  pathRow.append(createElement("code", "", info.directory || "未设置"));
  if (info.directory) {
    const copy = createElement("button", "button button-icon");
    copy.type = "button";
    copy.append(icon("copy"));
    copy.setAttribute("aria-label", "复制项目目录");
    copy.title = "复制项目目录";
    copy.addEventListener("click", () => copyText(info.directory, copy));
    pathRow.append(copy);
  }
  section.append(pathRow);

  const sizeValue = createElement("span");
  sizeValue.dataset.directorySize = "";
  sizeValue.append(directorySizeControl(info.size));

  const list = createElement("dl", "detail-list");
  list.append(
    detailRow("最近修改", formatDate(info.lastModified)),
    detailRow("磁盘占用", sizeValue, { mono: true }),
  );
  section.append(list);

  return section;
}

function cleanupSection(service, info) {
  const section = createElement("section", "danger-zone");
  const heading = createElement("div", "danger-heading");
  const copy = createElement("div");
  copy.append(
    createElement("h3", "", "清理维护数据"),
    createElement(
      "p",
      "",
      "清除部署失败记录、清空日志内容、永久删除旧备份和回滚快照；不会删除当前程序、数据目录或 _retained 归档。",
    ),
  );
  heading.append(icon("trash"), copy);
  section.append(heading);

  if (info.protected) {
    const note = createElement("ul", "danger-reasons");
    note.append(createElement("li", "", "该服务受保护，面板不会执行清理。"));
    section.append(note);
  }

  const button = createElement("button", "button button-danger");
  button.type = "button";
  button.append(icon("trash"), document.createTextNode("清理维护数据"));
  button.addEventListener("click", () => openCleanup(service, info));
  section.append(button);
  return section;
}

function dangerZone(service, info) {
  const section = createElement("section", "danger-zone");
  const heading = createElement("div", "danger-heading");
  heading.append(
    icon("shield"),
    (() => {
      const copy = createElement("div");
      copy.append(
        createElement("h3", "", "卸载"),
        createElement(
          "p",
          "",
          "卸载会停止并注销服务，将项目文件移入隔离区；文件会在 7 天后自动永久删除，也可在隔离区立即删除。",
        ),
      );
      return copy;
    })(),
  );
  section.append(heading);

  const details = [];
  if (!service.control?.managed) {
    details.push("该服务不是 Windows 服务，不能通过面板卸载。");
  }
  if (info.protected) {
    details.push("该服务位于 -protected-services 列表，面板不会执行卸载。");
  }
  if (!info.uninstall?.declared) {
    details.push("清单未声明 management.uninstall，当前只能查看目录。");
  }
  if (info.uninstall?.reason) {
    details.push(info.uninstall.reason);
  }
  if (info.operation?.state === "needs-attention" && !info.operation.canResume) {
    details.push("上次卸载需要人工检查，面板不会继续自动操作。");
  }
  if (details.length > 0) {
    const note = createElement("ul", "danger-reasons");
    for (const detail of details) {
      note.append(createElement("li", "", detail));
    }
    section.append(note);
  }

  const canResume = Boolean(info.operation?.canResume);
  const actionable = Boolean(service.control?.managed && (info.uninstall?.available || canResume));
  const button = createElement("button", "button button-danger");
  button.type = "button";
  button.append(icon("archive"), document.createTextNode(canResume ? "继续完成卸载" : "卸载服务"));
  button.disabled = !actionable;
  button.addEventListener("click", () => openUninstall(service, info, canResume));
  section.append(button);
  return section;
}

function auxiliaryPlaceholder(iconName, title, message) {
  return managementPlaceholder(iconName, title, message);
}

function auxiliaryError(message, retry, title = "暂时无法读取") {
  const wrapper = createElement("div", "detail-aux-error");
  const alert = createElement("div", "inline-alert");
  alert.append(
    icon("alert"),
    (() => {
      const copy = createElement("div");
      copy.append(createElement("strong", "", title), createElement("p", "", message));
      return copy;
    })(),
  );
  const button = createElement("button", "button button-icon");
  button.type = "button";
  button.append(icon("refresh"));
  button.setAttribute("aria-label", `重试${title}`);
  button.title = `重试${title}`;
  button.addEventListener("click", retry);
  wrapper.append(alert, button);
  return wrapper;
}

function deploymentHistorySection(service) {
  const section = detailSection("版本与部署", "本地推送");
  const view = state.detailDeploymentsView;
  if (view.status === "loading") {
    const skeleton = createElement("div", "detail-skeleton");
    skeleton.append(
      createElement("span", "skeleton-line medium"),
      createElement("span", "skeleton-line"),
      createElement("span", "skeleton-line short"),
    );
    section.append(skeleton);
    return section;
  }
  if (view.status === "error") {
    section.append(
      auxiliaryError(view.error || "无法读取此服务的部署记录。", () => {
        loadServiceDeployments(service, state.detailToken);
      }),
    );
    return section;
  }

  const jobs = state.detailDeployments;
  const currentVersion = service.version || "未声明";
  const summary = createElement("div", "version-current");
  summary.append(
    createElement("span", "version-current-mark"),
    (() => {
      const copy = createElement("div");
      copy.append(
        createElement("strong", "", `当前清单 v${currentVersion}`),
        createElement(
          "p",
          "",
          jobs.length > 0 ? `最近 ${jobs.length} 条部署记录` : "还没有通过 SuperWisdom 发布过版本",
        ),
      );
      return copy;
    })(),
  );
  section.append(summary);

  if (jobs.length === 0) {
    section.append(
      auxiliaryPlaceholder(
        "history",
        "暂无部署历史",
        "开发机执行 swpctl deploy 后，发布包会先进入待部署队列。",
      ),
    );
  } else {
    const history = createElement("div", "version-history");
    for (const job of jobs.slice(0, 6)) {
      const status = deploymentStatus(job);
      const row = createElement("div", "version-history-item");
      const mark = createElement("span", "version-history-mark");
      mark.append(icon(job.status === "succeeded" ? "check" : "rocket", "icon icon-small"));
      const copy = createElement("div", "version-history-copy");
      copy.append(
        createElement("strong", "", `v${job.version}`),
        createElement(
          "p",
          "",
          `${formatDate(job.completedAt || job.uploadedAt)} · ${job.firstInstall ? "首次安装" : "版本更新"}`,
        ),
      );
      row.append(mark, copy, statusPill(status.label, status.tone, job.error || ""));
      history.append(row);
    }
    section.append(history);
  }

  const actions = createElement("div", "detail-section-actions");
  const open = createElement("button", "button button-icon");
  open.type = "button";
  open.append(icon("rocket"));
  open.setAttribute("aria-label", "打开部署队列");
  open.title = "打开部署队列";
  open.addEventListener("click", () => {
    closeDialog("detail-dialog");
    openDeployments();
  });
  actions.append(open);
  if (state.session?.authenticated) {
    const refreshHistory = createElement("button", "button button-icon");
    refreshHistory.type = "button";
    refreshHistory.append(icon("refresh"));
    refreshHistory.setAttribute("aria-label", "刷新部署历史");
    refreshHistory.title = "刷新部署历史";
    refreshHistory.addEventListener("click", () => loadServiceDeployments(service, state.detailToken));
    actions.append(refreshHistory);
  }
  section.append(actions);
  return section;
}

function tokenState(token) {
  if (token.revokedAt) {
    return { label: "已撤销", tone: "neutral" };
  }
  if (new Date(token.expiresAt).getTime() <= Date.now()) {
    return { label: "已过期", tone: "danger" };
  }
  return { label: "有效", tone: "good" };
}

async function createToken(service, input, button) {
  if (state.tokenBusy) return;
  state.tokenBusy = true;
  state.tokenLabelDraft = input.value;
  input.disabled = true;
  button.disabled = true;
  setButtonContent(button, "spinner", "正在创建…");
  try {
    const created = await api("/api/deployment-tokens", {
      method: "POST",
      body: {
        serviceId: service.id,
        label: input.value.trim(),
      },
    });
    state.createdToken = created;
    const record = { ...created };
    delete record.token;
    state.detailTokens = [
      record,
      ...state.detailTokens.filter((token) => token.id !== record.id),
    ];
    state.detailTokensView = { status: "ready", error: "" };
    state.tokenLabelDraft = "";
    renderDetail();
    toast("部署令牌已创建，请立即保存", "success");
  } catch (error) {
    if (error.status === 401) {
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    toast(error.message || "创建部署令牌失败", "error");
    input.disabled = false;
    button.disabled = false;
    setButtonContent(button, "key", "创建令牌");
  } finally {
    state.tokenBusy = false;
  }
}

async function revokeToken(service, token) {
  try {
    await api(`/api/deployment-tokens/${encodeURIComponent(token.id)}`, {
      method: "DELETE",
    });
    const revokedAt = new Date().toISOString();
    state.detailTokens = state.detailTokens.map((item) =>
      item.id === token.id ? { ...item, revokedAt } : item,
    );
    state.pendingTokenRevoke = "";
    renderDetail();
    toast("部署令牌已撤销", "success");
  } catch (error) {
    if (error.status === 401) {
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    toast(error.message || "撤销部署令牌失败", "error");
  }
}

function deploymentTokensSection(service) {
  const section = detailSection("部署令牌", "Agent 上传");
  section.append(
    createElement(
      "p",
      "detail-description",
      "令牌只允许上传和查询此服务的发布包，不能启停、卸载或批准部署。",
    ),
  );

  if (state.createdToken) {
    section.append(
      tokenSecretCard(state.createdToken, {
        dismissLabel: "我已保存",
        note: "关闭服务详情后将无法再次查看，请保存到开发机的令牌文件。",
        onDismiss: () => {
          state.createdToken = null;
          renderDetail();
        },
      }),
    );
  }

  const form = document.createElement("form");
  form.className = "token-create-form";
  const field = createElement("label", "field");
  const label = createElement("span", "", "令牌用途");
  const input = document.createElement("input");
  input.type = "text";
  input.name = "label";
  input.maxLength = 64;
  input.placeholder = "例如：开发机";
  input.autocomplete = "off";
  input.value = state.tokenLabelDraft;
  input.addEventListener("input", () => {
    state.tokenLabelDraft = input.value;
  });
  field.append(label, input);
  const button = createElement("button", "button button-primary");
  button.type = "submit";
  button.append(icon("key"), document.createTextNode("创建令牌"));
  form.append(field, button);
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    createToken(service, input, button);
  });
  section.append(form);

  const view = state.detailTokensView;
  if (view.status === "loading") {
    const skeleton = createElement("div", "detail-skeleton");
    skeleton.append(createElement("span", "skeleton-line"), createElement("span", "skeleton-line short"));
    section.append(skeleton);
    return section;
  }
  if (view.status === "error") {
    section.append(
      auxiliaryError(view.error || "无法读取部署令牌。", () => {
        loadServiceTokens(service, state.detailToken);
      }),
    );
    return section;
  }

  if (state.detailTokens.length === 0) {
    section.append(
      auxiliaryPlaceholder(
        "key",
        "尚未创建部署令牌",
        "为每台开发机单独创建令牌，便于按需撤销和审计。",
      ),
    );
    return section;
  }

  const tokens = createElement("div", "token-list");
  for (const token of state.detailTokens) {
    const status = tokenState(token);
    const row = createElement("div", "token-row");
    const copy = createElement("div", "token-copy");
    const title = createElement("div", "token-title");
    title.append(
      createElement("strong", "", token.label || "未命名令牌"),
      statusPill(status.label, status.tone),
    );
    copy.append(
      title,
      createElement(
        "p",
        "",
        `创建于 ${formatDate(token.createdAt)} · 到期 ${formatDate(token.expiresAt)}`,
      ),
      createElement(
        "p",
        "",
        token.lastUsedAt ? `最近使用 ${formatDate(token.lastUsedAt)}` : "尚未使用",
      ),
    );
    row.append(copy);
    if (!token.revokedAt && new Date(token.expiresAt).getTime() > Date.now()) {
      const actions = createElement("div", "token-actions");
      if (state.pendingTokenRevoke === token.id) {
        const confirm = createElement("button", "button button-danger button-compact");
        confirm.type = "button";
        confirm.append(icon("alert"), document.createTextNode("确认撤销"));
        confirm.addEventListener("click", () => revokeToken(service, token));
        const cancel = createElement("button", "button button-quiet button-compact");
        cancel.type = "button";
        cancel.textContent = "取消";
        cancel.addEventListener("click", () => {
          state.pendingTokenRevoke = "";
          renderDetail();
        });
        actions.append(confirm, cancel);
      } else {
        const revoke = createElement("button", "button button-quiet button-compact");
        revoke.type = "button";
        revoke.textContent = "撤销";
        revoke.addEventListener("click", () => {
          state.pendingTokenRevoke = token.id;
          renderDetail();
        });
        actions.append(revoke);
      }
      row.append(actions);
    }
    tokens.append(row);
  }
  section.append(tokens);
  return section;
}

function renderDetail() {
  const service = state.detailService;
  if (!service) return;
  elements.detailTitle.textContent = service.name;
  elements.detailSubtitle.textContent = service.host || service.id;
  elements.detailBody.replaceChildren();

  const overview = createElement("div", "detail-overview");
  overview.append(aggregateStatusBadge(aggregateServiceStatus(service)));
  const statusList = createElement("dl", "detail-status-list");
  if (service.control?.managed) {
    statusList.append(
      detailRow("Windows 服务状态", controlStateLabel(service.control.state)),
    );
  }
  statusList.append(detailRow("健康检查", healthDetailLabel(service)));
  if (service.control?.error) {
    statusList.append(detailRow("控制错误", service.control.error));
  }
  overview.append(statusList);
  elements.detailBody.append(overview);

  const basic = detailSection("基本信息");
  const basicList = createElement("dl", "detail-list");
  basicList.append(detailRow("服务 ID", service.id, { mono: true }));
  if (service.control?.target) {
    basicList.append(detailRow("Windows 服务", service.control.target, { mono: true }));
  }
  if (service.version) {
    basicList.append(detailRow("版本", service.version));
  }
  basicList.append(detailRow("主页", externalLink(service.homepage, service.host || service.homepage)));
  basicList.append(detailRow("标签", tagList(service.tags || [])));
  basic.append(basicList);
  if (service.description) {
    basic.append(createElement("p", "detail-description", service.description));
  }
  elements.detailBody.append(basic);

  if (state.session?.authenticated) {
    const management = managementContent(state.detailInfo);
    if (management) {
      elements.detailBody.append(management);
    }
    if (state.detailInfo?.logs?.declared) {
      elements.detailBody.append(detailLogsSection());
      updateDetailLogsView();
    }
  }

  if (state.session?.authenticated && state.session?.deployEnabled) {
    elements.detailBody.append(deploymentHistorySection(service));
    elements.detailBody.append(deploymentTokensSection(service));
  }

  if (state.session?.authenticated && state.detailInfo?.operation) {
    const operationSection = detailSection("上次卸载操作");
    operationSection.append(operationBlock(state.detailInfo.operation));
    elements.detailBody.append(operationSection);
  }

  if (
    state.session?.authenticated &&
    state.session?.deployEnabled &&
    state.detailInfo &&
    service.control?.managed
  ) {
    elements.detailBody.append(cleanupSection(service, state.detailInfo));
  }

  if (state.session?.authenticated && state.detailInfo && service.control?.managed) {
    elements.detailBody.append(dangerZone(service, state.detailInfo));
  }
}

async function loadManagementInfo(service, token, options = {}) {
  const {
    refreshSize = false,
    sizeOnly = false,
    poll = false,
  } = options;
  if (!state.session?.authenticated || !elements.detailDialog.open) {
    return;
  }
  if (sizeOnly && state.detailSizeBusy) {
    return;
  }

  state.detailSizeBusy = true;
  if (!sizeOnly && !state.detailInfo) {
    state.detailView = { status: "loading", code: "", message: "" };
    renderDetail();
  }
  try {
    const query = refreshSize ? "?refreshSize=1" : "";
    const info = await api(
      `/api/services/${encodeURIComponent(service.id)}/management${query}`,
    );
    if (token !== state.detailToken || !elements.detailDialog.open) {
      return;
    }
    state.detailInfo = info;
    state.detailView = { status: "ready", code: "", message: "" };
    if (sizeOnly) {
      updateDetailSizeSlot();
    } else {
      renderDetail();
    }
    scheduleDetailSizePolling();
  } catch (error) {
    if (token !== state.detailToken || !elements.detailDialog.open) {
      return;
    }
    if (error.status === 401) {
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    if (error.status === 404 && error.code === "management_not_configured") {
      state.detailView = { status: "not-declared", code: error.code, message: error.message };
      state.detailInfo = null;
    } else {
      if (sizeOnly && state.detailInfo) {
        state.detailInfo = {
          ...state.detailInfo,
          size: {
            status: "unavailable",
            error: error.message || "无法计算目录大小",
          },
        };
      } else {
        state.detailView = { status: "error", code: error.code, message: error.message };
      }
    }
    if (sizeOnly) {
      updateDetailSizeSlot();
    } else {
      renderDetail();
    }
    clearDetailSizePolling();
  } finally {
    if (token === state.detailToken) {
      state.detailSizeBusy = false;
    }
    if (!poll && token === state.detailToken) {
      scheduleDetailSizePolling();
    }
  }
}

async function loadServiceDeployments(service, token) {
  state.detailDeploymentsView = { status: "loading", error: "" };
  renderDetail();
  try {
    const payload = await api(
      `/api/deployments?serviceId=${encodeURIComponent(service.id)}`,
    );
    if (token !== state.detailToken || !elements.detailDialog.open) {
      return;
    }
    state.detailDeployments = Array.isArray(payload?.deployments) ? payload.deployments : [];
    state.detailDeploymentsView = { status: "ready", error: "" };
    renderDetail();
  } catch (error) {
    if (token !== state.detailToken || !elements.detailDialog.open) {
      return;
    }
    if (error.status === 401) {
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    state.detailDeploymentsView = {
      status: "error",
      error: error.message || "无法读取部署记录",
    };
    renderDetail();
  }
}

async function loadServiceTokens(service, token) {
  state.detailTokensView = { status: "loading", error: "" };
  renderDetail();
  try {
    const payload = await api(
      `/api/deployment-tokens?serviceId=${encodeURIComponent(service.id)}`,
    );
    if (token !== state.detailToken || !elements.detailDialog.open) {
      return;
    }
    state.detailTokens = Array.isArray(payload?.tokens) ? payload.tokens : [];
    state.detailTokensView = { status: "ready", error: "" };
    renderDetail();
  } catch (error) {
    if (token !== state.detailToken || !elements.detailDialog.open) {
      return;
    }
    if (error.status === 401) {
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    state.detailTokensView = {
      status: "error",
      error: error.message || "无法读取部署令牌",
    };
    renderDetail();
  }
}

function openDetails(service, trigger) {
  state.detailService = service;
  state.detailInfo = null;
  state.detailToken += 1;
  state.detailTrigger = trigger || null;
  clearDetailSizePolling();
  resetDetailLogs();
  state.detailSizeBusy = false;
  state.detailDeployments = [];
  state.detailDeploymentsView = { status: "idle", error: "" };
  state.detailTokens = [];
  state.detailTokensView = { status: "idle", error: "" };
  state.createdToken = null;
  state.tokenLabelDraft = "";
  state.pendingTokenRevoke = "";
  elements.detailBody.replaceChildren();
  elements.detailDialog.showModal();
  elements.detailBody.scrollTop = 0;
  renderDetail();
  if (state.session?.authenticated) {
    loadManagementInfo(service, state.detailToken);
    if (state.session?.deployEnabled) {
      loadServiceDeployments(service, state.detailToken);
      loadServiceTokens(service, state.detailToken);
    }
  }
}

function uninstallDestination(info, serviceID) {
  const root = info?.quarantineRoot || "项目所在卷\\_superwisdom-retired";
  return `${root}\\${serviceID}-<UTC时间>`;
}

function syncUninstallSubmit() {
  const context = state.uninstallContext;
  if (!context) {
    elements.uninstallSubmit.disabled = true;
    return;
  }
  const typed = elements.uninstallConfirmID.value === context.service.id;
  elements.uninstallSubmit.disabled =
    state.uninstallRunning || state.uninstallBlocked || !typed || !context.info?.uninstall?.declared;
}

function setUninstallBusy(busy) {
  state.uninstallRunning = busy;
  elements.uninstallConfirmID.disabled = busy;
  for (const closer of elements.uninstallDialog.querySelectorAll("[data-close-dialog]")) {
    closer.disabled = busy;
  }
  if (busy) {
    elements.uninstallSubmit.disabled = true;
    setButtonContent(elements.uninstallSubmit, "spinner", "正在卸载…");
  } else {
    const label =
      state.uninstallOperation?.canResume || state.uninstallContext?.resume
        ? "继续完成卸载"
        : "卸载服务";
    setButtonContent(elements.uninstallSubmit, "archive", label);
    syncUninstallSubmit();
  }
}

function openUninstall(service, info, resume = false) {
  state.uninstallContext = { service, info, resume };
  state.uninstallOperation = info.operation || null;
  state.uninstallBlocked = info.operation?.state === "needs-attention" && !info.operation?.canResume;
  elements.uninstallServiceName.textContent = `${service.name}（${service.id}）`;
  elements.uninstallDirectory.textContent = info.directory || "未声明";
  elements.uninstallDestination.textContent = uninstallDestination(info, service.id);
  elements.uninstallExpectedID.textContent = service.id;
  elements.uninstallConfirmID.value = "";
  elements.uninstallConfirmID.disabled = false;
  elements.uninstallError.hidden = true;
  elements.uninstallErrorMessage.textContent = "";
  renderOperationSteps(elements.uninstallSteps, info.operation?.steps);
  setButtonContent(
    elements.uninstallSubmit,
    "archive",
    resume ? "继续完成卸载" : "卸载服务",
  );
  state.uninstallRunning = false;
  syncUninstallSubmit();
  elements.uninstallDialog.showModal();
  window.setTimeout(() => elements.uninstallConfirmID.focus(), 30);
}

async function submitUninstall(event) {
  event.preventDefault();
  const context = state.uninstallContext;
  if (!context || state.uninstallRunning) {
    return;
  }
  if (elements.uninstallConfirmID.value !== context.service.id) {
    return;
  }

  setUninstallBusy(true);
  elements.uninstallError.hidden = true;
  try {
    const result = await api(`/api/services/${encodeURIComponent(context.service.id)}/uninstall`, {
      method: "POST",
      body: {
        confirmId: elements.uninstallConfirmID.value,
        directory: context.info.directory,
        target: context.info.target,
      },
    });
    if (state.data?.services) {
      state.data.services = state.data.services.filter(
        (service) => service.id !== context.service.id,
      );
      renderServices();
    }
    closeDialog("uninstall-dialog");
    closeDialog("detail-dialog");
    const destination = result.quarantinePath ? `，位置：${result.quarantinePath}` : "";
    toast(
      result.message
        ? `${result.message}${destination}；文件将在 7 天后自动永久删除`
        : `服务已卸载并进入隔离区${destination}；文件将在 7 天后自动永久删除`,
      "success",
    );
    if (result.warning) {
      toast(result.warning, "error");
    }
    await refresh({ force: true, quiet: true });
  } catch (error) {
    state.uninstallOperation = error.operation || state.uninstallOperation;
    renderOperationSteps(elements.uninstallSteps, state.uninstallOperation?.steps || []);
    elements.uninstallErrorMessage.textContent = error.message || "卸载请求失败";
    elements.uninstallError.hidden = false;
    state.uninstallBlocked =
      state.uninstallOperation?.state === "needs-attention" && !state.uninstallOperation?.canResume;
    if (error.status === 401) {
      closeDialog("uninstall-dialog");
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
    } else {
      toast(error.message || "卸载未完成", "error");
    }
  } finally {
    setUninstallBusy(false);
  }
}

function openCleanup(service, info) {
  state.cleanupContext = { service, info };
  state.cleanupPreview = null;
  state.cleanupView = { status: "loading", error: "" };
  state.cleanupRequest += 1;
  state.cleanupRunning = false;
  state.cleanupResult = null;
  elements.cleanupServiceName.textContent = `${service.name}（${service.id}）`;
  elements.cleanupTarget.textContent = info.target || "—";
  elements.cleanupExpectedID.textContent = service.id;
  elements.cleanupConfirmID.value = "";
  elements.cleanupConfirmID.disabled = false;
  elements.cleanupBackupKeep.disabled = false;
  elements.cleanupBackupKeep.value = "2";
  elements.cleanupBlocked.hidden = true;
  elements.cleanupBlockedReasons.textContent = "";
  elements.cleanupError.hidden = true;
  elements.cleanupErrorMessage.textContent = "";
  elements.cleanupResultPanel.hidden = true;
  elements.cleanupResultPanel.replaceChildren();
  elements.cleanupFailedJobs.checked = true;
  elements.cleanupLogs.checked = true;
  elements.cleanupBackups.checked = true;
  elements.cleanupFailedJobsSummary.textContent = "正在读取…";
  elements.cleanupLogsSummary.textContent = "正在读取…";
  elements.cleanupBackupsSummary.textContent = "正在读取…";
  elements.cleanupFailedJobsList.replaceChildren();
  elements.cleanupLogsList.replaceChildren();
  elements.cleanupBackupsList.replaceChildren();
  setButtonContent(elements.cleanupSubmit, "trash", "清理所选数据");
  syncCleanupSubmit();
  elements.cleanupDialog.showModal();
  loadCleanupPreview();
}

function cleanupBackupKeep() {
  const value = Number.parseInt(elements.cleanupBackupKeep.value, 10);
  if (!Number.isFinite(value)) {
    return 2;
  }
  return Math.min(10, Math.max(1, value));
}

async function loadCleanupPreview() {
  const context = state.cleanupContext;
  if (!context) {
    return;
  }
  const keep = cleanupBackupKeep();
  const releaseJobRefs = elements.cleanupFailedJobs.checked ? 1 : 0;
  const requestID = ++state.cleanupRequest;
  state.cleanupView = { status: "loading", error: "" };
  state.cleanupPreview = null;
  syncCleanupSubmit();
  try {
    const preview = await api(
      `/api/services/${encodeURIComponent(context.service.id)}/cleanup?backupKeep=${keep}&releaseJobRefs=${releaseJobRefs}`,
    );
    if (requestID !== state.cleanupRequest || !state.cleanupContext) {
      return;
    }
    state.cleanupPreview = preview;
    state.cleanupView = { status: "ready", error: "" };
    renderCleanupPreview();
  } catch (error) {
    if (requestID !== state.cleanupRequest) {
      return;
    }
    state.cleanupView = { status: "error", error: error.message || "读取清理预览失败" };
    elements.cleanupFailedJobsSummary.textContent = "读取失败";
    elements.cleanupLogsSummary.textContent = "读取失败";
    elements.cleanupBackupsSummary.textContent = "读取失败";
    elements.cleanupErrorMessage.textContent = state.cleanupView.error;
    elements.cleanupError.hidden = false;
    if (error.status === 401) {
      closeDialog("cleanup-dialog");
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
      return;
    }
    toast(state.cleanupView.error, "error");
  } finally {
    if (requestID === state.cleanupRequest) {
      syncCleanupSubmit();
    }
  }
}

function renderCleanupPreview() {
  const preview = state.cleanupPreview;
  if (!preview) {
    return;
  }
  elements.cleanupBlocked.hidden = !preview.blocked;
  elements.cleanupBlockedReasons.textContent = preview.blocked
    ? (preview.reasons || []).join("；")
    : "";
  if (preview.blocked) {
    for (const checkbox of [
      elements.cleanupFailedJobs,
      elements.cleanupLogs,
      elements.cleanupBackups,
    ]) {
      checkbox.checked = false;
      checkbox.disabled = true;
    }
    elements.cleanupBackupKeep.disabled = true;
    syncCleanupSubmit();
    return;
  }

  const failed = preview.failedJobs || { count: 0, bytes: 0, jobs: [] };
  const logs = preview.logs || { declared: false, files: [], totalBytes: 0 };
  const backups = preview.backups || { applicable: false, entries: [] };

  elements.cleanupFailedJobsSummary.textContent =
    failed.count > 0
      ? `${failed.count} 条记录 · ${formatBytes(failed.bytes || 0)}`
      : "没有可删除的失败记录";
  elements.cleanupFailedJobs.disabled = failed.count === 0;
  if (failed.count === 0) {
    elements.cleanupFailedJobs.checked = false;
  }
  elements.cleanupFailedJobsList.replaceChildren(
    ...(failed.jobs || []).slice(0, 20).map((job) =>
      createElement(
        "li",
        "",
        `${job.id} · v${job.version} · ${deploymentStatus({ status: job.status }).label}`,
      ),
    ),
  );

  if (!logs.declared) {
    elements.cleanupLogsSummary.textContent = "该服务未声明日志目录";
    elements.cleanupLogs.disabled = true;
    elements.cleanupLogs.checked = false;
  } else {
    elements.cleanupLogsSummary.textContent =
      logs.files?.length > 0
        ? `${logs.files.length} 个文件 · ${formatBytes(logs.totalBytes || 0)}`
        : "没有可清空的日志文件";
    elements.cleanupLogs.disabled = !(logs.files?.length > 0);
    if (!(logs.files?.length > 0)) {
      elements.cleanupLogs.checked = false;
    }
  }
  elements.cleanupLogsList.replaceChildren(
    ...(logs.files || []).slice(0, 30).map((file) =>
      createElement("li", "", `${file.path} · ${formatBytes(file.size || 0)}`),
    ),
  );

  if (!backups.applicable) {
    elements.cleanupBackupsSummary.textContent = backups.reason || "备份目录不可用";
    elements.cleanupBackups.disabled = true;
    elements.cleanupBackups.checked = false;
  } else {
    const excluded = (backups.entries || []).filter((entry) => !entry.eligible).length;
    elements.cleanupBackupsSummary.textContent =
      backups.eligibleCount > 0
        ? `${backups.eligibleCount} 个可删除 · ${formatBytes(backups.eligibleBytes || 0)}${excluded > 0 ? `；${excluded} 个保留或受保护` : ""}`
        : `没有可删除的旧备份${excluded > 0 ? `；${excluded} 个保留或受保护` : ""}`;
    elements.cleanupBackups.disabled = backups.eligibleCount === 0;
    if (backups.eligibleCount === 0) {
      elements.cleanupBackups.checked = false;
    }
  }
  elements.cleanupBackupsList.replaceChildren(
    ...(backups.entries || []).slice(0, 30).map((entry) => {
      const reason = entry.eligible ? "" : ` · ${cleanupBackupReason(entry.reason)}`;
      return createElement(
        "li",
        entry.eligible ? "" : "is-excluded",
        `${entry.name} · ${entry.kind === "rollback" ? "回滚快照" : "普通备份"} · ${formatBytes(entry.bytes || 0)}${reason}`,
      );
    }),
  );
  elements.cleanupBackupKeep.disabled = false;
  if (document.activeElement !== elements.cleanupBackupKeep) {
    elements.cleanupBackupKeep.value = String(preview.backupKeep || 2);
  }
  syncCleanupSubmit();
}

function cleanupBackupReason(reason) {
  switch (reason) {
    case "keep":
      return "保留";
    case "referenced":
      return "被任务引用";
    case "reparse":
      return "重解析点";
    case "unreadable":
      return "无法读取";
    default:
      return reason || "不可删除";
  }
}

function cleanupSelectedOperations() {
  const operations = [];
  if (elements.cleanupFailedJobs.checked) operations.push("failed-jobs");
  if (elements.cleanupBackups.checked) operations.push("backups");
  if (elements.cleanupLogs.checked) operations.push("logs");
  return operations;
}

function syncCleanupSubmit() {
  const context = state.cleanupContext;
  if (!context) {
    elements.cleanupSubmit.disabled = true;
    return;
  }
  const ready = state.cleanupView.status === "ready" && state.cleanupPreview && !state.cleanupPreview.blocked;
  const typed = elements.cleanupConfirmID.value === context.service.id;
  elements.cleanupSubmit.disabled =
    state.cleanupRunning || !ready || !typed || cleanupSelectedOperations().length === 0;
}

function setCleanupBusy(busy) {
  state.cleanupRunning = busy;
  elements.cleanupConfirmID.disabled = busy;
  elements.cleanupBackupKeep.disabled = busy;
  for (const checkbox of [
    elements.cleanupFailedJobs,
    elements.cleanupLogs,
    elements.cleanupBackups,
  ]) {
    checkbox.disabled = busy;
  }
  for (const closer of elements.cleanupDialog.querySelectorAll("[data-close-dialog]")) {
    closer.disabled = busy;
  }
  if (busy) {
    elements.cleanupSubmit.disabled = true;
    setButtonContent(elements.cleanupSubmit, "spinner", "正在清理…");
  } else {
    setButtonContent(elements.cleanupSubmit, "trash", "清理所选数据");
    if (state.cleanupPreview) {
      renderCleanupPreview();
    } else {
      syncCleanupSubmit();
    }
  }
}

async function submitCleanup(event) {
  event.preventDefault();
  const context = state.cleanupContext;
  if (!context || state.cleanupRunning) {
    return;
  }
  if (elements.cleanupConfirmID.value !== context.service.id) {
    return;
  }
  const operations = cleanupSelectedOperations();
  if (operations.length === 0) {
    return;
  }

  setCleanupBusy(true);
  elements.cleanupError.hidden = true;
  try {
    const result = await api(`/api/services/${encodeURIComponent(context.service.id)}/cleanup`, {
      method: "POST",
      body: {
        confirmId: elements.cleanupConfirmID.value,
        backupKeep: cleanupBackupKeep(),
        operations,
      },
    });
    state.cleanupResult = result;
    renderCleanupResult(result);
    toast(result.message || "清理完成", result.state === "partial" ? "error" : "success");
    if (state.detailService) {
      await loadManagementInfo(context.service, state.detailToken);
      if (state.session?.deployEnabled) {
        await loadServiceDeployments(context.service, state.detailToken);
      }
      if (state.detailInfo?.logs?.declared) {
        loadDetailLogs().catch(() => {});
      }
    }
    await loadCleanupPreview();
  } catch (error) {
    elements.cleanupErrorMessage.textContent = error.message || "清理请求失败";
    elements.cleanupError.hidden = false;
    if (error.status === 401) {
      closeDialog("cleanup-dialog");
      closeDialog("detail-dialog");
      await loadSession().catch(() => {});
      render();
      openLogin();
    } else {
      toast(error.message || "清理未完成", "error");
      if (error.status === 409) {
        await loadCleanupPreview();
      }
    }
  } finally {
    setCleanupBusy(false);
  }
}

function renderCleanupResult(result) {
  const panel = elements.cleanupResultPanel;
  panel.replaceChildren();
  const title = createElement(
    "h3",
    "subsection-title",
    result.state === "succeeded" ? "清理完成" : result.state === "partial" ? "部分清理完成" : "清理未完成",
  );
  panel.append(title, createElement("p", "", result.message || ""));
  const addList = (heading, items) => {
    if (!items || items.length === 0) return;
    panel.append(createElement("h4", "cleanup-result-heading", heading));
    const list = createElement("ul", "cleanup-list");
    list.append(...items.map((item) => createElement("li", "", item)));
    panel.append(list);
  };
  if (result.failedJobs) {
    panel.append(
      createElement(
        "p",
        "",
        `失败记录：已删除 ${result.failedJobs.deleted} 条，包文件 ${result.failedJobs.packagesDeleted} 个。`,
      ),
    );
    addList("包文件未能删除", result.failedJobs.packageErrors || []);
  }
  if (result.logs) {
    panel.append(
      createElement(
        "p",
        "",
        `日志：已清空 ${result.logs.cleared} 个文件，释放 ${formatBytes(result.logs.bytesFreed || 0)}。`,
      ),
    );
    addList(
      "日志文件被占用或未完成",
      [
        ...(result.logs.skipped || []).map((item) => `${item.path}（${item.reason === "locked" ? "被占用" : item.reason}）`),
        ...(result.logs.failed || []).map((item) => `${item.path}（${item.error || "失败"}）`),
        ...(result.logs.missing || []).map((path) => `${path}（已不存在）`),
      ],
    );
  }
  if (result.backups) {
    panel.append(
      createElement(
        "p",
        "",
        `备份：已永久删除 ${result.backups.deleted} 个目录，释放 ${formatBytes(result.backups.bytesFreed || 0)}。`,
      ),
    );
    addList("备份未能删除", result.backups.failed || []);
  }
  panel.hidden = false;
}

function toast(message, type = "success") {
  const item = createElement("div", `toast is-${type}`);
  item.setAttribute("role", type === "error" ? "alert" : "status");
  item.append(
    icon(type === "error" ? "alert" : "check", "icon icon-small"),
    document.createTextNode(message),
  );
  elements.toastRegion.append(item);
  window.setTimeout(() => item.remove(), type === "error" ? 7000 : 4200);
}

function debounce(callback, delay) {
  let timer = null;
  return (...args) => {
    window.clearTimeout(timer);
    timer = window.setTimeout(() => callback(...args), delay);
  };
}

function modalOpen() {
  return Boolean(document.querySelector("dialog[open]"));
}

function schedulePolling() {
  window.clearInterval(state.pollTimer);
  state.pollTimer = window.setInterval(() => {
    if (document.hidden || modalOpen() || state.busyServices.size > 0 || state.uninstallRunning) {
      return;
    }
    refresh({ quiet: true });
  }, 20000);
}

function closeDialog(id) {
  const dialog = document.querySelector(`#${id}`);
  if (!dialog?.open) return;
  dialog.close();
}

function wireEvents() {
  elements.refreshButton.addEventListener("click", () => refresh({ force: true }));
  elements.loginButton.addEventListener("click", openLogin);
  elements.logoutButton.addEventListener("click", logout);
  elements.deploymentButton.addEventListener("click", openDeployments);
  elements.deploymentRefresh.addEventListener("click", () => loadDeployments());
  elements.deploymentTokenButton.addEventListener("click", openDeploymentTokenDialog);
  elements.deploymentTokenForm.addEventListener("submit", submitDeploymentToken);
  elements.retiredButton.addEventListener("click", openRetired);
  elements.retiredBack.addEventListener("click", backToRetiredList);
  elements.retiredVisibility.addEventListener("change", () => {
    state.retiredShowVisible = elements.retiredVisibility.checked;
    writeRetiredVisibility(state.retiredShowVisible);
    renderRetired();
  });
  elements.retiredDeleteForm.addEventListener("submit", submitRetiredDelete);
  elements.retiredDeleteConfirmID.addEventListener("input", syncRetiredDeleteSubmit);
  elements.approveSubmit.addEventListener("click", submitApproval);
  elements.approveReject.addEventListener("click", () => {
    if (state.approveJob) {
      rejectDeployment(state.approveJob);
    }
  });
  elements.loginForm.addEventListener("submit", submitLogin);
  elements.uninstallForm.addEventListener("submit", submitUninstall);
  elements.uninstallConfirmID.addEventListener("input", syncUninstallSubmit);
  elements.cleanupForm.addEventListener("submit", submitCleanup);
  elements.cleanupConfirmID.addEventListener("input", syncCleanupSubmit);
  elements.cleanupFailedJobs.addEventListener("change", () => {
    loadCleanupPreview();
  });
  elements.cleanupLogs.addEventListener("change", syncCleanupSubmit);
  elements.cleanupBackups.addEventListener("change", syncCleanupSubmit);
  elements.cleanupBackupKeep.addEventListener(
    "input",
    debounce(() => {
      loadCleanupPreview();
    }, 300),
  );

  for (const filter of elements.deploymentFilters) {
    filter.addEventListener("click", () => {
      state.deploymentFilter = filter.dataset.deployFilter || "pending";
      renderDeployments();
    });
  }

  elements.searchInput.addEventListener(
    "input",
    debounce((event) => {
      state.query = event.target.value.trim().toLowerCase();
      renderServices();
    }, 120),
  );

  for (const filter of elements.filters) {
    filter.addEventListener("click", () => {
      state.filter = filter.dataset.filter || "all";
      for (const other of elements.filters) {
        const active = other === filter;
        other.classList.toggle("is-active", active);
        other.setAttribute("aria-pressed", active ? "true" : "false");
      }
      renderServices();
    });
  }

  for (const closer of document.querySelectorAll("[data-close-dialog]")) {
    closer.addEventListener("click", () => {
      if (state.uninstallRunning && closer.closest("#uninstall-dialog")) {
        return;
      }
      if (state.retiredDeleteRunning && closer.closest("#retired-delete-dialog")) {
        return;
      }
      if (state.cleanupRunning && closer.closest("#cleanup-dialog")) {
        return;
      }
      closeDialog(closer.dataset.closeDialog);
    });
  }

  elements.loginDialog.addEventListener("click", (event) => {
    if (event.target === elements.loginDialog) {
      closeLogin();
    }
  });
  elements.detailDialog.addEventListener("click", (event) => {
    if (event.target === elements.detailDialog) {
      closeDialog("detail-dialog");
    }
  });
  elements.uninstallDialog.addEventListener("click", (event) => {
    if (event.target === elements.uninstallDialog && !state.uninstallRunning) {
      closeDialog("uninstall-dialog");
    }
  });
  elements.uninstallDialog.addEventListener("cancel", (event) => {
    if (state.uninstallRunning) {
      event.preventDefault();
    }
  });
  elements.cleanupDialog.addEventListener("click", (event) => {
    if (event.target === elements.cleanupDialog && !state.cleanupRunning) {
      closeDialog("cleanup-dialog");
    }
  });
  elements.cleanupDialog.addEventListener("cancel", (event) => {
    if (state.cleanupRunning) {
      event.preventDefault();
    }
  });
  elements.deploymentDialog.addEventListener("click", (event) => {
    if (event.target === elements.deploymentDialog) {
      closeDialog("deployment-dialog");
    }
  });
  elements.deploymentTokenDialog.addEventListener("click", (event) => {
    if (event.target === elements.deploymentTokenDialog && !state.standaloneTokenBusy) {
      closeDialog("deployment-token-dialog");
    }
  });
  elements.deploymentTokenDialog.addEventListener("cancel", (event) => {
    if (state.standaloneTokenBusy) {
      event.preventDefault();
    }
  });
  elements.approveDialog.addEventListener("click", (event) => {
    if (event.target === elements.approveDialog) {
      closeDialog("deploy-approve-dialog");
    }
  });
  elements.retiredDialog.addEventListener("click", (event) => {
    if (event.target === elements.retiredDialog) {
      closeDialog("retired-dialog");
    }
  });
  elements.retiredDeleteDialog.addEventListener("click", (event) => {
    if (event.target === elements.retiredDeleteDialog && !state.retiredDeleteRunning) {
      closeDialog("retired-delete-dialog");
    }
  });
  elements.retiredDeleteDialog.addEventListener("cancel", (event) => {
    if (state.retiredDeleteRunning) {
      event.preventDefault();
    }
  });

  elements.detailDialog.addEventListener("close", () => {
    if (!state.cleanupRunning) {
      closeDialog("cleanup-dialog");
    }
    clearDetailSizePolling();
    resetDetailLogs();
    const trigger = state.detailTrigger;
    state.detailToken += 1;
    state.detailService = null;
    state.detailInfo = null;
    state.detailView = { status: "idle", code: "", message: "" };
    state.detailTrigger = null;
    state.detailSizeBusy = false;
    state.detailDeployments = [];
    state.detailDeploymentsView = { status: "idle", error: "" };
    state.detailTokens = [];
    state.detailTokensView = { status: "idle", error: "" };
    state.createdToken = null;
    state.tokenLabelDraft = "";
    state.pendingTokenRevoke = "";
    if (trigger?.isConnected) {
      trigger.focus();
    }
  });
  elements.uninstallDialog.addEventListener("close", () => {
    if (state.uninstallRunning) return;
    state.uninstallContext = null;
    state.uninstallOperation = null;
    state.uninstallBlocked = false;
  });
  elements.cleanupDialog.addEventListener("close", () => {
    if (state.cleanupRunning) return;
    state.cleanupRequest += 1;
    state.cleanupContext = null;
    state.cleanupPreview = null;
    state.cleanupView = { status: "idle", error: "" };
    state.cleanupResult = null;
  });
  elements.loginDialog.addEventListener("close", () => {
    elements.loginError.hidden = true;
    elements.loginError.textContent = "";
  });
  elements.deploymentDialog.addEventListener("close", () => {
    window.clearTimeout(state.deploymentPollTimer);
    state.deploymentPollTimer = null;
  });
  elements.deploymentTokenDialog.addEventListener("close", () => {
    elements.deploymentTokenForm.reset();
    elements.deploymentTokenResult.replaceChildren();
    elements.deploymentTokenResult.hidden = true;
    elements.deploymentTokenError.hidden = true;
    elements.deploymentTokenErrorMessage.textContent = "";
  });
  elements.approveDialog.addEventListener("close", () => {
    if (!state.approveJob || !state.deploymentBusy.has(state.approveJob.id)) {
      state.approveJob = null;
    }
  });
  elements.retiredDialog.addEventListener("close", () => {
    state.retiredDetailToken += 1;
    state.retiredSelectedKey = "";
    state.retiredDetail = null;
    state.retiredDetailView = { status: "idle", error: "" };
    renderRetired();
  });
  elements.retiredDeleteDialog.addEventListener("close", () => {
    if (state.retiredDeleteRunning) {
      return;
    }
    state.retiredDeleteContext = null;
  });

  document.addEventListener("visibilitychange", () => {
    if (document.hidden) {
      clearDetailLogsTimer();
      abortDetailLogsRequest();
      return;
    }
    if (!document.hidden) {
      refresh({ quiet: true });
      if (elements.deploymentDialog.open) {
        syncDeploymentPolling();
      }
      syncRetiredPolling();
      if (elements.detailDialog.open && state.detailLogs.expanded) {
        loadDetailLogs();
      }
    }
  });
}

async function start() {
  wireEvents();
  await refresh({ quiet: true });
  schedulePolling();
}

start();
