"use strict";

const $ = (id) => document.getElementById(id);
const nav = [...document.querySelectorAll("[data-page]")];
const state = {
  active: false, page: "devices", runners: [], runnerId: "", testId: "", history: [],
  jobId: "", toolId: "", toolPending: false, jobs: [], older: [], more: false, refreshing: false,
};
const names = {
  online: "在线", offline: "离线", queued: "排队中", running: "执行中", succeeded: "成功", failed: "失败",
  blocked: "需要处理", applying: "更新中", idle: "已是当前版本", disabled: "更新器未配置",
  unavailable: "更新器暂不可用", available: "有新版本",
};
const byId = (id) => state.runners.find((runner) => runner.id === id);
const toolLabels = new Map([
  ["bash", "Bash"], ["powershell", "PowerShell"], ["list_files", "列出目录"],
  ["read_file", "读取文件"], ["write_file", "写入文件"],
]);
const isShellTool = (name) => name === "bash" || name === "powershell";
const runnerName = (id) => byId(id)?.name || id || "等待分配";
const date = (ms) => new Date(ms).toLocaleString("zh-CN", { hour12: false });
const time = (ms) => new Date(ms).toLocaleTimeString("zh-CN", { hour12: false });
const pct = (number) => Number.isFinite(number) ? `${number.toFixed(1)}%` : "—";
const use = (usage) => usage?.total_bytes ? 100 * usage.used_bytes / usage.total_bytes : null;
const bytes = (number) => `${(number / 2 ** 30).toFixed(1)} GiB`;
const npu = (sample) => {
  const values = Object.values(sample?.npu || {});
  return values.length ? Math.max(...values) : null;
};

function el(tag, text, className) {
  const node = document.createElement(tag);
  if (text != null) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function button(label, key, click, className = "cell-button") {
  const node = el("button", label, className);
  node.type = "button";
  node.dataset.key = key;
  node.addEventListener("click", () => click(node));
  return node;
}

function row(...fields) {
  const item = el("tr");
  for (const field of fields) {
    const cell = el("td");
    cell.append(field);
    item.append(cell);
  }
  return item;
}

function replaceRows(id, items) {
  const container = $(id);
  const focused = container.contains(document.activeElement) ? document.activeElement.dataset.key : "";
  container.replaceChildren(...items);
  if (focused) {
    for (const item of container.querySelectorAll("button")) {
      if (item.dataset.key === focused) item.focus({ preventScroll: true });
    }
  }
}

function badge(status) {
  return el("span", names[status] || "—", "badge " + (names[status] ? status : ""));
}

function notice(message, isError = false) {
  $("notice").hidden = !message;
  $("notice").textContent = message;
  $("notice").className = isError ? "notice error" : "notice";
}

async function api(path, data) {
  const post = data !== undefined;
  const headers = { "X-DeviceAVG-Request": "1" };
  if (post) headers["Content-Type"] = "application/json";
  const response = await fetch("/api/v1" + path, {
    method: post ? "POST" : "GET", headers, credentials: "same-origin",
    body: post ? JSON.stringify(data) : undefined, signal: AbortSignal.timeout(10000),
  });
  const result = await response.json().catch(() => ({}));
  if (!response.ok) {
    const error = new Error(result.error || `请求失败（${response.status}）`);
    error.status = response.status;
    throw error;
  }
  return result;
}

function showLogin(message = "") {
  state.active = false;
  $("console").hidden = true;
  $("ticket-dialog").close();
  $("login").hidden = false;
  $("admin-token").value = "";
  $("login-error").hidden = !message;
  $("login-error").textContent = message;
  $("admin-token").focus();
}

function showConsole(version) {
  state.active = true;
  $("login").hidden = true;
  $("console").hidden = false;
  $("hub-version").textContent = "Hub " + version;
  notice("");
  refresh();
}

function report(error) {
  if (error.status === 401) showLogin("会话已过期，请重新登录。");
  else notice(error.message || "请求暂时失败。", true);
}

function renderRunners() {
  const { runners } = state;
  $("count-total").textContent = runners.length;
  $("count-online").textContent = runners.filter((runner) => runner.online).length;
  $("count-busy").textContent = runners.filter((runner) => runner.online && runner.busy).length;
  $("count-pools").textContent = new Set(runners.map((runner) => runner.platform.pool).filter(Boolean)).size;
  const query = $("search").value.trim().toLowerCase();
  const visible = runners.filter((runner) =>
    [runner.name, runner.platform.device, runner.platform.pool || ""].some((value) => value.toLowerCase().includes(query)));
  replaceRows("runner-rows", visible.map((runner) => {
    const device = el("div");
    device.append(button(runner.name, runner.id, () => selectRunner(runner.id)), el("small", runner.platform.device || runner.platform.os));
    const sample = runner.metrics;
    const status = runner.online ? (runner.busy ? "running" : "online") : "offline";
    const item = row(device, badge(status), pct(sample?.cpu), pct(use(sample?.memory)), pct(npu(sample)), runner.platform.pool || "—");
    item.toggleAttribute("data-selected", runner.id === state.runnerId);
    return item;
  }));
  $("no-runners").hidden = visible.length > 0;
  $("no-runners").textContent = runners.length ? "没有匹配的设备。" : "等待 Runner 接入。";
}

function selectRunner(id) {
  if (state.runnerId !== id) {
    state.runnerId = id;
    state.testId = "";
    state.toolId = "";
    state.history = [];
    $("action").replaceChildren();
    $("mode").value = "pool";
    $("test-result").hidden = true;
    $("tool-form").reset();
    $("tool-result").hidden = true;
  }
  renderRunners();
  renderDevice();
  drawChart();
  showHistory(id).catch(report);
  if (window.innerWidth <= 690) $("device-detail").scrollIntoView({ block: "start" });
}

function poolInfo() {
  const current = byId(state.runnerId);
  if (!current) return;
  const keys = ["pool", "device", "cpu", "os", "release", "kernel", "arch"];
  const auto = $("mode").options[0];
  auto.disabled = !keys.every((key) => Boolean(current.platform[key]));
  if (auto.disabled) $("mode").value = "direct";
  if ($("mode").value !== "pool") {
    $("pool-info").textContent = auto.disabled ? "配置设备组和完整设备信息后可用自动分配。" : "任务只分配给所选设备。";
    return;
  }
  const action = current.actions.find((item) => item.id === $("action").value);
  const peers = state.runners.filter((runner) =>
    keys.every((key) => runner.platform[key] === current.platform[key]) &&
    runner.actions.some((item) => item.id === action?.id && item.revision === action?.revision));
  const idle = peers.filter((runner) => runner.online && !runner.busy).length;
  $("pool-info").textContent = `${peers.length} 台同规格设备 · ${idle} 台空闲。全忙时任务排队。`;
}

function renderDevice() {
  const runner = byId(state.runnerId);
  $("device-detail").hidden = !runner;
  if (!runner) return;
  const p = runner.platform;
  $("device-name").textContent = runner.name;
  $("device-platform").textContent = [p.device, p.cpu, p.os + "/" + p.arch, p.release, p.kernel].filter(Boolean).join(" · ");
  const sample = runner.metrics;
  const capacity = (usage) => usage ? `${bytes(usage.used_bytes)} / ${bytes(usage.total_bytes)}` : "";
  const cards = [
    ["CPU", pct(sample?.cpu), ""], ["内存", pct(use(sample?.memory)), capacity(sample?.memory)],
    ["NPU", pct(npu(sample)), npu(sample) == null ? "无指标" : `${Object.keys(sample.npu).length} 项 · 最高`],
    ["磁盘", pct(use(sample?.disk)), capacity(sample?.disk)],
  ];
  $("resource-cards").replaceChildren(...cards.map(([label, value, detail]) => {
    const card = el("div", null, "resource");
    card.append(el("span", label), el("strong", value), el("small", detail));
    if (label === "NPU" && sample?.npu) {
      card.title = Object.entries(sample.npu).map(([source, load]) => source + " " + pct(load)).join("\n");
    }
    return card;
  }));
  const actions = $("action");
  if (actions.options.length !== runner.actions.length ||
      runner.actions.some((action, index) => actions.options[index]?.value !== action.id || actions.options[index]?.text !== action.label)) {
    const selected = actions.value;
    actions.replaceChildren(...runner.actions.map((action) => new Option(action.label, action.id)));
    if (runner.actions.some((action) => action.id === selected)) actions.value = selected;
  }
  poolInfo();
  renderToolForm(runner);
}

function renderToolForm(runner) {
  const tools = (runner.tools || []).filter((tool) => toolLabels.has(tool));
  const select = $("tool-name");
  if (select.options.length !== tools.length || tools.some((tool, index) => select.options[index]?.value !== tool)) {
    const selected = select.value;
    select.replaceChildren(...tools.map((tool) => new Option(toolLabels.get(tool), tool)));
    if (tools.includes(selected)) select.value = selected;
  }
  $("no-tools").hidden = tools.length > 0;
  $("tool-form").hidden = tools.length === 0;
  $("run-tool").disabled = state.toolPending || !runner.online || tools.length === 0;
  renderToolFields();
}

function renderToolFields() {
  const name = $("tool-name").value;
  const shell = isShellTool(name);
  $("tool-script-field").hidden = !shell;
  $("tool-path-field").hidden = shell;
  $("tool-content-field").hidden = name !== "write_file";
  $("tool-script").required = shell;
  $("tool-path").required = name === "read_file" || name === "write_file";
}

async function showHistory(id) {
  const samples = await api(`/runners/${id}/metrics?limit=180`);
  if (state.runnerId !== id || state.page !== "devices") return;
  state.history = samples;
  drawChart();
}

const series = [
  ["CPU", "cpu", "#246bd5", (sample) => sample.cpu],
  ["内存", "memory", "#06977c", (sample) => use(sample.memory)],
  ["NPU 最高", "npu", "#9259d4", npu],
  ["磁盘", "disk", "#cb7522", (sample) => use(sample.disk)],
];

function drawChart() {
  const canvas = $("chart");
  if (canvas.offsetWidth === 0) return;
  const samples = state.history;
  const width = canvas.clientWidth, height = canvas.clientHeight, ratio = window.devicePixelRatio || 1;
  canvas.width = width * ratio;
  canvas.height = height * ratio;
  const ctx = canvas.getContext("2d");
  ctx.scale(ratio, ratio);
  ctx.font = "11px system-ui";
  const left = 36, right = width - 8, bottom = height - 24;
  const y = (value) => bottom - (bottom - 11) * value / 100;
  ctx.strokeStyle = "#e3eaf2";
  ctx.fillStyle = "#63748b";
  for (const value of [0, 25, 50, 75, 100]) {
    ctx.fillText(value + "%", 0, y(value) + 4);
    ctx.beginPath();
    ctx.moveTo(left, y(value));
    ctx.lineTo(right, y(value));
    ctx.stroke();
  }
  $("chart-empty").hidden = samples.length > 0;
  const start = samples[0]?.at, end = samples.at(-1)?.at;
  $("chart-period").textContent = start ? `${time(start)} – ${time(end)}` : "";
  const x = (at) => left + (right - left) * (end === start ? 0.5 : (at - start) / (end - start));
  const legend = [];
  for (const [label, name, color, getValue] of series) {
    const available = samples.filter((sample) => Number.isFinite(getValue(sample)));
    if (!available.length) continue;
    const item = el("span");
    item.append(el("i", null, "dot " + name), label);
    legend.push(item);
    ctx.beginPath();
    ctx.strokeStyle = color;
    ctx.fillStyle = color;
    ctx.lineWidth = 1.65;
    let open = false;
    for (const sample of samples) {
      const value = getValue(sample);
      if (!Number.isFinite(value)) { open = false; continue; }
      if (open) ctx.lineTo(x(sample.at), y(value));
      else ctx.moveTo(x(sample.at), y(value));
      open = true;
    }
    ctx.stroke();
    if (available.length === 1) {
      const sample = available[0];
      ctx.beginPath();
      ctx.arc(x(sample.at), y(getValue(sample)), 2.45, 0, 2 * Math.PI);
      ctx.fill();
    }
  }
  if (start) {
    ctx.fillStyle = "#63748b";
    ctx.fillText(time(start), left, height - 5);
    if (start !== end) ctx.fillText(time(end), right - ctx.measureText(time(end)).width, height - 5);
  }
  $("chart-legend").replaceChildren(...legend);
}

const jobLabel = (job) => job.kind === "update" ? `更新至 ${job.target}` :
  job.kind === "tool" ? (toolLabels.get(job.action) || job.action) :
  (byId(job.reference_id)?.actions.find((action) => action.id === job.action)?.label || job.action);

function renderJobs() {
  const list = [...new Map([...state.jobs, ...state.older].map((job) => [job.id, job])).values()];
  replaceRows("job-rows", list.map((job) => {
    const mode = job.mode === "pool" ? `自动 · ${job.pool}` : "指定设备";
    const item = row(button(jobLabel(job), job.id, () => selectJob(job.id)), mode, runnerName(job.runner_id), badge(job.status), date(job.created_at));
    item.toggleAttribute("data-selected", job.id === state.jobId);
    return item;
  }));
  $("no-jobs").hidden = list.length > 0;
  $("job-pagination").hidden = !state.more;
}

async function listJobs(older = false) {
  const filter = $("job-filter").value;
  const before = older ? (state.older.at(-1) || state.jobs.at(-1))?.id : null;
  const query = new URLSearchParams({ limit: "40", status: filter });
  if (before) query.set("before", before);
  const jobs = await api("/jobs?" + query);
  if (state.page !== "jobs" || $("job-filter").value !== filter) return;
  if (older) state.older.push(...jobs);
  else state.jobs = jobs;
  if (older || state.older.length === 0) state.more = jobs.length === 40;
  renderJobs();
}

function selectJob(id) {
  state.jobId = id;
  renderJobs();
  refreshJob(id, "job").catch(report);
}

async function refreshJob(id, view) {
  const job = await api("/jobs/" + id);
  const result = job.result;
  const output = result ? [`退出码 ${result.exit_code}`, result.error, result.output, result.truncated ? "输出已截断" : ""]
    .filter(Boolean).join("\n") : "";
  if (view === "job" && state.page === "jobs" && state.jobId === id) {
    $("job-detail").hidden = false;
    $("job-name").textContent = jobLabel(job);
    $("job-meta").textContent = `${runnerName(job.runner_id)} · ${date(job.created_at)} · ${job.id}`;
    $("job-status").replaceChildren(badge(job.status));
    $("job-output").textContent = output || names[job.status];
  }
  if (view === "test" && state.page === "devices" && state.testId === id) {
    $("test-result").hidden = false;
    $("test-status").replaceChildren(badge(job.status));
    $("test-assignment").textContent = runnerName(job.runner_id);
    $("test-output").textContent = output;
    $("test-output").hidden = !result;
  }
  if (view === "tool" && state.page === "devices" && state.toolId === id) {
    $("tool-result").hidden = false;
    $("tool-status").replaceChildren(badge(job.status));
    $("tool-output").textContent = output;
    $("tool-output").hidden = !result;
  }
}

function renderUpdates(hub) {
  const components = [
    { label: "Hub", id: "", update: hub, online: true },
    ...state.runners.map((runner) => ({ ...runner, label: runner.name })),
  ];
  replaceRows("update-rows", components.map(({ label, id, update, online, update_queued: queued }) => {
    const canUpdate = online && update.latest && !queued && update.status !== "applying" && update.status !== "blocked";
    const status = el("div");
    let code = update.status;
    if (queued && code !== "applying") code = "queued";
    else if (canUpdate && code === "idle") code = "available";
    status.append(badge(code));
    if (update.message || update.check_error) status.append(el("p", update.message || update.check_error, "muted"));
    const control = button("立即更新", id || "hub", (node) => applyUpdate(id, update.latest, node), "secondary");
    control.disabled = !canUpdate;
    return row(label, update.current || "—", update.latest || "—", status, control);
  }));
}

async function applyUpdate(id, version, control) {
  control.disabled = true;
  try {
    await api(id ? `/runners/${id}/update` : "/updates/hub", { version });
    notice(id ? "更新任务已进入设备队列。" : "Hub 更新已启动，服务重启后页面会自动重新连接。");
    await refresh();
  } catch (error) {
    report(error);
    control.disabled = false;
  }
}

async function refresh() {
  if (!state.active || state.refreshing) return;
  state.refreshing = true;
  let connected = false;
  try {
    state.runners = await api("/runners");
    connected = true;
    if (state.page === "devices") {
      if (!state.runnerId && state.runners.length) state.runnerId = state.runners[0].id;
      renderRunners();
      renderDevice();
      await Promise.all([
        state.runnerId ? showHistory(state.runnerId) : null,
        state.testId ? refreshJob(state.testId, "test") : null,
        state.toolId ? refreshJob(state.toolId, "tool") : null,
      ]);
    } else if (state.page === "jobs") {
      await Promise.all([listJobs(), state.jobId ? refreshJob(state.jobId, "job") : null]);
    } else {
      const hub = await api("/updates/hub");
      if (state.page === "updates") {
        renderUpdates(hub);
        $("hub-version").textContent = "Hub " + hub.current;
      }
    }
  } catch (error) {
    if (error.status === 401 || connected) report(error);
  } finally {
    $("connection").replaceChildren(el("i", null, connected ? "dot good" : "dot amber"),
      connected ? "Hub 已连接" : "Hub 暂不可达");
    state.refreshing = false;
  }
}

for (const item of nav) {
  item.addEventListener("click", () => {
    state.page = item.dataset.page;
    for (const other of nav) {
      $(other.dataset.page).hidden = other !== item;
      if (other === item) other.setAttribute("aria-current", "page");
      else other.removeAttribute("aria-current");
    }
    notice("");
    refresh();
  });
}

async function submit(event, handler) {
  event.preventDefault();
  const control = event.submitter || event.target;
  control.disabled = true;
  try { await handler(); } finally { control.disabled = false; }
}

$("login-form").addEventListener("submit", (event) => submit(event, async () => {
  $("login-error").hidden = true;
  try {
    await api("/login", { token: $("admin-token").value.trim() });
    $("admin-token").value = "";
    showConsole((await api("/session")).version);
  } catch (error) {
    showLogin(error.status === 401 ? "管理员令牌不正确。" : "暂时无法连接 Hub。");
  }
}));

$("logout").addEventListener("click", async () => {
  try { await api("/logout", {}); showLogin(); } catch (error) { report(error); }
});
const enrollment = { bundle: null, pending: false, sequence: 0, timer: 0 };
const platformInputs = [...document.querySelectorAll('[name="runner-platform"]')];

function installStatus(message, error = false) {
  $("install-status").textContent = message;
  $("install-status").classList.toggle("error", error);
}

function readEnrollmentOrigin() {
  const url = new URL($("runner-hub-url").value.trim());
  const loopback = url.hostname === "localhost" || url.hostname === "[::1]" || /^127(?:\.\d{1,3}){3}$/.test(url.hostname);
  if (url.username || url.password || url.pathname !== "/" || url.search || url.hash ||
      (url.protocol !== "https:" && url.protocol !== "http:")) {
    throw new Error("请输入 Hub 的 HTTP 或 HTTPS 访问地址。");
  }
  return { origin: url.origin, loopback };
}

function renderInstall() {
  const platform = platformInputs.find((item) => item.checked).value;
  const { bundle, pending } = enrollment;
  $("runner-install-command").value = bundle?.commands[platform] || "";
  $("ticket-token").value = bundle?.token || "";
  $("runner-install-hint").textContent = platform === "windows"
    ? "在目标机的管理员 PowerShell 中粘贴并执行。"
    : "在目标机的 Bash 中粘贴并执行。";
  let loopback = false;
  try { loopback = readEnrollmentOrigin().loopback; } catch {}
  $("runner-address-hint").hidden = !loopback;
  $("runner-address-hint").textContent = loopback ? "跨设备接入时，请使用 Hub 的局域网 IP 地址或 HTTPS 地址。" : "";
  $("copy-install").disabled = pending;
  $("copy-ticket").disabled = pending;
  if (pending) installStatus("正在生成安装命令…");
  else if (bundle) installStatus("一次性接入 · " + date(bundle.expires_at) + " 前有效");
  else installStatus("");
}

async function prepareInstall() {
  clearTimeout(enrollment.timer);
  const sequence = ++enrollment.sequence;
  enrollment.bundle = null;
  enrollment.pending = false;
  let origin;
  try {
    ({ origin } = readEnrollmentOrigin());
  } catch {
    renderInstall();
    installStatus("请输入 Hub 的 HTTP 或 HTTPS 访问地址。", true);
    return;
  }
  enrollment.pending = true;
  renderInstall();
  try {
    const bundle = await api("/enrollments/install", { hub_url: origin });
    if (sequence !== enrollment.sequence || !$("ticket-dialog").open) return;
    enrollment.bundle = bundle;
    enrollment.pending = false;
    renderInstall();
  } catch (error) {
    if (sequence !== enrollment.sequence || !$("ticket-dialog").open) return;
    enrollment.pending = false;
    renderInstall();
    if (error.status === 401) report(error);
    else if (error.status === 400) installStatus("请输入 Hub 的局域网 IP 地址或 HTTPS 地址。", true);
    else installStatus("安装命令生成失败，请重试。", true);
  }
}

async function copyEnrollment(field) {
  if (!enrollment.bundle || enrollment.bundle.expires_at <= Date.now()) await prepareInstall();
  if (!$("ticket-dialog").open || !field.value) return;
  try {
    await navigator.clipboard.writeText(field.value);
  } catch {
    field.focus();
    field.select();
    let copied = false;
    try { copied = document.execCommand("copy"); } catch {}
    if (!copied) {
      installStatus("已选中全部内容，可用复制快捷键。");
      return;
    }
  }
  installStatus("已复制");
}

$("enroll").addEventListener("click", () => {
  $("runner-hub-url").value = location.origin;
  $("manual-enroll").open = false;
  $("ticket-dialog").showModal();
  prepareInstall();
});
for (const input of platformInputs) input.addEventListener("change", renderInstall);
$("runner-hub-url").addEventListener("input", () => {
  clearTimeout(enrollment.timer);
  enrollment.sequence++;
  enrollment.bundle = null;
  enrollment.pending = false;
  renderInstall();
  enrollment.timer = setTimeout(prepareInstall, 350);
});
$("copy-install").addEventListener("click", () => copyEnrollment($("runner-install-command")));
$("copy-ticket").addEventListener("click", () => copyEnrollment($("ticket-token")));
$("ticket-dialog").addEventListener("close", () => {
  clearTimeout(enrollment.timer);
  enrollment.sequence++;
  enrollment.bundle = null;
  enrollment.pending = false;
  renderInstall();
});
$("search").addEventListener("input", renderRunners);
$("mode").addEventListener("change", poolInfo);
$("action").addEventListener("change", poolInfo);
$("tool-name").addEventListener("change", renderToolFields);
$("tool-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const runner = byId(state.runnerId);
  const name = $("tool-name").value;
  if (state.toolPending || !runner?.online || !runner.tools?.includes(name)) return;
  const input = isShellTool(name) ? { script: $("tool-script").value } : { path: $("tool-path").value };
  if (name === "write_file") input.content = $("tool-content").value;
  state.toolPending = true;
  $("run-tool").disabled = true;
  try {
    const job = await api(`/runners/${runner.id}/tools/${name}`, input);
    if (state.runnerId === runner.id && state.page === "devices") {
      state.toolId = job.id;
      await refreshJob(job.id, "tool");
    }
    notice("工具任务已进入队列。");
  } catch (error) {
    report(error);
  } finally {
    state.toolPending = false;
    const selected = byId(state.runnerId);
    if (selected) renderToolForm(selected);
  }
});
$("test-form").addEventListener("submit", (event) => submit(event, async () => {
  const runner = state.runnerId;
  try {
    const job = await api("/jobs", { runner_id: runner, action: $("action").value, mode: $("mode").value });
    if (state.runnerId === runner) {
      state.testId = job.id;
      await refreshJob(job.id, "test");
    }
    notice("测试任务已进入队列。");
  } catch (error) { report(error); }
}));
$("job-filter").addEventListener("change", () => {
  state.older = [];
  listJobs().catch(report);
});
$("more-jobs").addEventListener("click", (event) => submit(event, () => listJobs(true).catch(report)));
new ResizeObserver(drawChart).observe($("chart-space"));
setInterval(refresh, 4000);
api("/session").then((session) => showConsole(session.version)).catch((error) =>
  showLogin(error.status === 401 ? "" : "暂时无法连接 Hub。"));
