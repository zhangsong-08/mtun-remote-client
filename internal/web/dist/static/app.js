/* Copyright (c) 2026 song08 | SPDX-License-Identifier: MIT */

const $ = (id) => document.getElementById(id);

const state = {
  nodes: [],
  nodeQuery: "",
  ruleQuery: "",
  rulePage: 1,
  pageSize: 25,
  expanded: new Set(),
  updateAvailable: false,
  ipVisible: false,
  panel: null,
  autostart: null,
  pinSet: false,
  ruleTarget: null,
  ruleEditing: null,
  accessTarget: null,
  cryptoNode: "",
  cryptoQuery: "",
  cryptoNodeSig: "",
  sessions: [],
  sessionQuery: "",
  trendNode: "",
  trendSig: "",
  selectedRules: new Set(),
  mesh: null,
};

const ROUTES = new Set(["overview", "nodes", "sessions", "rules", "mesh", "crypto", "panel", "backup", "update"]);

async function getJSON(url) {
  const res = await fetch(url, { credentials: "same-origin" });
  if (res.status === 401) {
    location.href = "/login";
    throw new Error("unauthorized");
  }
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const data = await res.json();
      if (data.error) msg = data.error;
    } catch (_) {
      // 忽略非 JSON 响应
    }
    throw new Error(msg);
  }
  return res.json();
}

async function postJSON(url, body) {
  const res = await fetch(url, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body || {}),
  });
  if (res.status === 401) {
    location.href = "/login";
    throw new Error("unauthorized");
  }
  let data = {};
  try {
    data = await res.json();
  } catch (_) {
    // 忽略非 JSON 响应
  }
  if (!res.ok) {
    const err = new Error(data.error || `HTTP ${res.status}`);
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return data;
}

function fmtDuration(seconds) {
  const s = Math.max(0, Math.round(Number(seconds) || 0));
  if (s < 60) return `${s} 秒`;
  if (s < 3600) return `${Math.floor(s / 60)} 分钟`;
  if (s < 86400) return `${Math.floor(s / 3600)} 小时 ${Math.floor((s % 3600) / 60)} 分钟`;
  return `${Math.floor(s / 86400)} 天 ${Math.floor((s % 86400) / 3600)} 小时`;
}

function humanBytes(n) {
  const v = Number(n) || 0;
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let i = 0;
  let num = v;
  while (num >= 1024 && i < units.length - 1) {
    num /= 1024;
    i++;
  }
  return `${num >= 100 || i === 0 ? num.toFixed(0) : num.toFixed(2)} ${units[i]}`;
}

function cell(text, mono) {
  const td = document.createElement("td");
  td.textContent = text;
  if (mono) td.className = "mono";
  return td;
}

function badge(text, cls) {
  const span = document.createElement("span");
  span.className = "badge" + (cls ? " " + cls : "");
  span.textContent = text;
  return span;
}

function ruleBadge(st, message) {
  const map = {
    active: ["运行中", "ok"],
    error: ["错误", "err"],
    pending: ["待确认", "warn"],
    offline: ["离线", "offline"],
  };
  const [text, cls] = map[st] || [st || "-", ""];
  const span = badge(text, cls);
  if (message) span.title = message;
  return span;
}

function visibilityText(rule) {
  const mode = rule.visibility || "all";
  if (mode === "self") return "仅自己";
  if (mode === "nodes") {
    const ids = rule.visible_to || [];
    return ids.length ? `指定节点（${ids.join("、")}）` : "指定节点（无）";
  }
  return "所有人";
}

// changeVisibility 让管理员修改任意节点规则的可见范围，服务端随后下发到该客户端落盘。
async function changeVisibility(nodeID, rule) {
  const mode = rule.visibility || "all";
  const preset = mode === "nodes" ? `nodes:${(rule.visible_to || []).join(",")}` : mode;
  const input = prompt(
    `设置规则「${rule.name}」的可见范围：\n` +
      "all = 所有客户端可见\n" +
      "self = 仅规则所属客户端可见\n" +
      "nodes:节点1,节点2 = 仅指定节点可见",
    preset
  );
  if (input === null) return;
  let visibility = input.trim().toLowerCase();
  let visibleTo = [];
  if (visibility.startsWith("nodes:")) {
    visibility = "nodes";
    visibleTo = input.split(":").slice(1).join(":").split(",").map((s) => s.trim()).filter(Boolean);
  }
  if (!["all", "self", "nodes"].includes(visibility)) {
    alert("可见范围只能是 all / self / nodes");
    return;
  }
  if (visibility === "nodes" && !visibleTo.length) {
    alert("nodes 模式需要至少一个节点 ID");
    return;
  }
  try {
    await postJSON("/api/rules/visibility", {
      node: nodeID,
      name: rule.name,
      visibility,
      visible_to: visibleTo,
    });
    await refresh();
  } catch (err) {
    alert("修改可见范围失败：" + err.message);
  }
}

function setMsg(id, text, ok) {
  const el = $(id);
  el.textContent = text || "";
  el.className = "form-msg" + (ok ? " ok" : "");
}

function splitLines(value) {
  return String(value || "")
    .split(/[\n,，]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function listenText(rule) {
  return rule && rule.listen ? String(rule.listen) : "自动分配";
}

// limitText 展示规则级带宽/并发上限，0 表示不限制。
function limitText(rule) {
  const bw = rule.bandwidth_mbps > 0 ? `${rule.bandwidth_mbps} Mbps` : "不限速";
  const mc = rule.max_conns > 0 ? `${rule.max_conns} 连接` : "不限连接";
  return `${bw} / ${mc}`;
}

function openRuleDialog(nodeID, rule) {
  state.ruleTarget = nodeID;
  state.ruleEditing = rule ? rule.name : null;
  $("rule-dialog-title").textContent = rule ? "编辑规则" : "新增规则";
  $("r-node").value = nodeID;
  $("r-name").value = rule ? rule.name : "";
  $("r-name").readOnly = !!rule;
  $("r-proto").value = rule ? (rule.proto || "tcp") : "tcp";
  $("r-listen").value = rule ? rule.listen : "";
  $("r-target").value = rule ? rule.target : "";
  $("r-bandwidth").value = rule ? rule.bandwidth_mbps || 0 : 0;
  $("r-maxconns").value = rule ? rule.max_conns || 0 : 0;
  $("r-visibility").value = rule ? (rule.visibility || "all") : "all";
  $("r-visible-to").value = rule && rule.visible_to ? rule.visible_to.join(",") : "";
  setMsg("rule-msg", "");
  $("rule-dialog").showModal();
}

async function submitRule(event) {
  event.preventDefault();
  const rule = {
    name: $("r-name").value.trim(),
    proto: $("r-proto").value,
    listen: Number($("r-listen").value),
    target: $("r-target").value.trim(),
    bandwidth_mbps: Math.max(0, Math.round(Number($("r-bandwidth").value || 0))),
    max_conns: Math.max(0, Math.round(Number($("r-maxconns").value || 0))),
    visibility: $("r-visibility").value,
    visible_to: splitLines($("r-visible-to").value),
  };
  try {
    const data = await postJSON("/api/nodes/rules", {
      node: state.ruleTarget,
      op: state.ruleEditing ? "update" : "add",
      rule,
    });
    $("rule-dialog").close();
    await refresh();
    if (!data.online) alert("节点当前离线，规则将在其下次上线时自动同步");
  } catch (err) {
    setMsg("rule-msg", err.message);
  }
}

async function deleteRule(nodeID, name) {
  if (!confirm(`确定删除规则「${name}」？`)) return;
  try {
    const data = await postJSON("/api/nodes/rules", { node: nodeID, op: "delete", rule: { name } });
    await refresh();
    if (!data.online) alert("节点当前离线，删除操作将在其下次上线时自动同步");
  } catch (err) {
    alert("删除失败：" + err.message);
  }
}

// fmtMB 把 MB 数值格式化为两位以内小数的可读文本。
function fmtMB(v) {
  const n = Number(v || 0);
  if (n >= 1024) return `${(n / 1024).toFixed(2)} GB`;
  return `${n.toFixed(n >= 10 ? 0 : 2)} MB`;
}

// quotaText 展示配额上限，0 表示不限。
function quotaText(v) {
  return v > 0 ? fmtMB(v) : "不限";
}

// trafficText 汇总节点流量用量、配额与带宽上限。
function trafficText(node) {
  const u = node.usage || {};
  const q = node.access || {};
  const parts = [
    `今日 ${fmtMB(u.day_mb)}/${quotaText(q.quota_daily_mb)}`,
    `本周 ${fmtMB(u.week_mb)}/${quotaText(q.quota_weekly_mb)}`,
    `本月 ${fmtMB(u.month_mb)}/${quotaText(q.quota_monthly_mb)}`,
    `带宽 ${q.bandwidth_mbps > 0 ? q.bandwidth_mbps + " Mbps" : "不限"}`,
  ];
  if (u.exceeded) parts.push("已达配额，新连接将被拒绝");
  return `流量 ${parts.join(" · ")}`;
}

function openAccessDialog(node) {
  state.accessTarget = node.id;
  const p = node.access || {};
  $("a-node").value = node.id;
  $("a-ban").value = 0;
  $("a-permanent").checked = !!p.permanent;
  const w = (p.daily || [])[0] || {};
  $("a-start").value = w.start || "";
  $("a-end").value = w.end || "";
  $("a-allow").value = (p.allow_cidrs || []).join("\n");
  $("a-deny").value = (p.deny_cidrs || []).join("\n");
  document.querySelectorAll(".a-os").forEach((cb) => {
    cb.checked = (p.allow_os || []).includes(cb.value);
  });
  $("a-quota-day").value = p.quota_daily_mb || 0;
  $("a-quota-week").value = p.quota_weekly_mb || 0;
  $("a-quota-month").value = p.quota_monthly_mb || 0;
  $("a-bandwidth").value = p.bandwidth_mbps || 0;
  setMsg("access-msg", "");
  $("access-dialog").showModal();
}

async function submitAccess(event) {
  event.preventDefault();
  const daily = [];
  const start = $("a-start").value;
  const end = $("a-end").value;
  if (start && end) daily.push({ start, end });
  const body = {
    id: state.accessTarget,
    ban_seconds: Math.round(Number($("a-ban").value || 0) * 60),
    permanent: $("a-permanent").checked,
    daily,
    allow_cidrs: splitLines($("a-allow").value),
    deny_cidrs: splitLines($("a-deny").value),
    allow_os: Array.from(document.querySelectorAll(".a-os:checked")).map((cb) => cb.value),
    quota_daily_mb: Math.max(0, Math.round(Number($("a-quota-day").value || 0))),
    quota_weekly_mb: Math.max(0, Math.round(Number($("a-quota-week").value || 0))),
    quota_monthly_mb: Math.max(0, Math.round(Number($("a-quota-month").value || 0))),
    bandwidth_mbps: Math.max(0, Math.round(Number($("a-bandwidth").value || 0))),
  };
  try {
    await postJSON("/api/nodes/access", body);
    $("access-dialog").close();
    await refresh();
  } catch (err) {
    setMsg("access-msg", err.message);
  }
}

async function unbanNode() {
  if (!state.accessTarget) return;
  try {
    await postJSON("/api/nodes/unban", { id: state.accessTarget });
    $("access-dialog").close();
    await refresh();
  } catch (err) {
    setMsg("access-msg", err.message);
  }
}

// ==== 加密：节点独立接入密码 ====

function fmtTime(iso) {
  if (!iso) return "-";
  const d = new Date(iso);
  return isNaN(d.getTime()) ? "-" : d.toLocaleString();
}

function cryptoPIN() {
  const pin = $("crypto-pin").value.trim();
  if (!pin) {
    setMsg("crypto-msg", "请先在上方「操作 PIN」中填写 6 位 PIN");
    $("crypto-pin").focus();
    return "";
  }
  return pin;
}

function showCryptoResult(password) {
  $("c-result-value").value = password;
  $("crypto-result").hidden = false;
}

function hideCryptoResult() {
  $("c-result-value").value = "";
  $("crypto-result").hidden = true;
}

async function copyCryptoResult() {
  const value = $("c-result-value").value;
  if (!value) return;
  try {
    await navigator.clipboard.writeText(value);
    setMsg("crypto-msg", "已复制到剪贴板", true);
  } catch (_) {
    $("c-result-value").select();
    setMsg("crypto-msg", "浏览器未授予剪贴板权限，请手动复制");
  }
}

function cryptoNode() {
  return state.nodes.find((n) => n.id === state.cryptoNode) || null;
}

function updateCryptoTarget() {
  const node = cryptoNode();
  $("crypto-target-label").textContent = !node
    ? "暂无可用节点"
    : `${node.id} · ${node.has_password ? "已设置独立密码" : "当前使用默认密码"}`;
  $("c-save").disabled = !node;
  $("c-clear").disabled = !node || !node.has_password;
}

function renderCryptoSelect() {
  const sel = $("c-node");
  const sig = state.nodes.map((n) => n.id).join("|");
  if (sig !== state.cryptoNodeSig) {
    sel.replaceChildren();
    for (const node of state.nodes) {
      const opt = document.createElement("option");
      opt.value = node.id;
      opt.textContent = `${node.id}（${node.overlay_ip}）`;
      sel.appendChild(opt);
    }
    if (!state.nodes.length) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = "暂无节点";
      sel.appendChild(opt);
    }
    state.cryptoNodeSig = sig;
  }
  if (state.cryptoNode && state.nodes.some((n) => n.id === state.cryptoNode)) {
    sel.value = state.cryptoNode;
  } else {
    state.cryptoNode = sel.value || "";
  }
  updateCryptoTarget();
}

function selectCryptoNode(nodeID) {
  state.cryptoNode = nodeID;
  state.cryptoNodeSig = "";
  renderCryptoSelect();
}

function renderCryptoNodes() {
  const tbody = $("crypto-rows");
  tbody.replaceChildren();
  const q = state.cryptoQuery.trim().toLowerCase();
  const list = state.nodes.filter((n) => {
    if (!q) return true;
    return [n.id, n.overlay_ip].join(" ").toLowerCase().includes(q);
  });
  $("crypto-node-count").textContent = `${list.length} / ${state.nodes.length} 个节点`;

  if (!list.length) {
    emptyRow(tbody, 5, state.nodes.length ? "没有匹配的节点" : "还没有节点注册");
    return;
  }

  for (const node of list) {
    const tr = document.createElement("tr");
    const name = document.createElement("td");
    name.appendChild(document.createTextNode(node.id + " "));
    name.appendChild(badge(node.online !== false ? "在线" : "离线", node.online !== false ? "ok" : "offline"));
    tr.appendChild(name);
    tr.appendChild(cell(node.overlay_ip, true));

    const passTd = document.createElement("td");
    passTd.appendChild(node.has_password ? badge("独立密码", "ok") : badge("默认密码", "warn"));
    tr.appendChild(passTd);

    tr.appendChild(cell(node.has_password ? fmtTime(node.password_updated_at) : "-"));

    const opTd = document.createElement("td");
    if (node.has_password) {
      const view = document.createElement("button");
      view.type = "button";
      view.className = "btn-link";
      view.textContent = "查看密码";
      view.addEventListener("click", () => viewCryptoPassword(node.id));
      opTd.appendChild(view);
    }
    const pick = document.createElement("button");
    pick.type = "button";
    pick.className = "btn-link";
    pick.textContent = "选择";
    pick.style.marginLeft = node.has_password ? "8px" : "0";
    pick.addEventListener("click", () => selectCryptoNode(node.id));
    opTd.appendChild(pick);
    tr.appendChild(opTd);
    tbody.appendChild(tr);
  }
}

async function cryptoNodeAction(action, password) {
  const pin = cryptoPIN();
  if (!pin) return null;
  if (!state.cryptoNode) {
    setMsg("crypto-msg", "请先选择节点");
    return null;
  }
  const body = { pin, node: state.cryptoNode, action };
  if (password !== undefined) body.password = password;
  try {
    return await postJSON("/api/nodes/password", body);
  } catch (err) {
    setMsg("crypto-msg", err.message);
    return null;
  }
}

// viewCryptoPassword 让管理员随时查看某节点的接入密码（次数不限，需 PIN）。
async function viewCryptoPassword(nodeID) {
  const pin = cryptoPIN();
  if (!pin) return;
  try {
    const data = await postJSON("/api/nodes/password", { pin, node: nodeID, action: "show" });
    if (!data.set) {
      setMsg("crypto-msg", `节点「${nodeID}」尚未设置独立密码，当前使用默认密码`);
      return;
    }
    selectCryptoNode(nodeID);
    showCryptoResult(data.password);
    setMsg("crypto-msg", `已显示节点「${nodeID}」的接入密码，可随时再次查看`, true);
  } catch (err) {
    setMsg("crypto-msg", err.message);
  }
}

async function submitCryptoPassword(event) {
  event.preventDefault();
  const password = $("c-password").value.trim();
  const data = await cryptoNodeAction(password ? "set" : "random", password || undefined);
  if (!data) return;
  $("c-password").value = "";
  if (data.password) {
    showCryptoResult(data.password);
    setMsg("crypto-msg", "已生成随机密码；该密码可随时在本页查看", true);
  } else {
    hideCryptoResult();
    setMsg("crypto-msg", "已保存，可随时查看", true);
  }
  if (data.warning) {
    setMsg("crypto-msg", data.warning);
  } else if (data.pushed) {
    setMsg("crypto-msg", "已同步给在线客户端，客户端会用新密码自动重连", true);
  }
  await refresh();
}

async function clearCryptoPassword() {
  const node = cryptoNode();
  if (!node) return;
  if (!confirm(`确定清除节点「${node.id}」的独立接入密码？清除后将回落到默认密码策略。`)) return;
  const data = await cryptoNodeAction("clear");
  if (!data) return;
  hideCryptoResult();
  if (data.warning) {
    setMsg("crypto-msg", data.warning);
  } else if (data.pushed) {
    setMsg("crypto-msg", "已清除，默认密码已同步给在线客户端", true);
  } else {
    setMsg("crypto-msg", "已清除该节点的独立接入密码", true);
  }
  await refresh();
}

function renderCryptoDefaultState() {
  const on = $("allow-default-password").checked;
  $("crypto-default-state").textContent = on
    ? "允许未设置独立密码的节点接入"
    : "仅允许已设置独立密码的节点接入";
}

async function loadDefaultPassword() {
  try {
    const data = await getJSON("/api/nodes/password/default");
    $("allow-default-password").checked = !!data.allow_default;
    renderCryptoDefaultState();
  } catch (_) {
    /* 忽略：下次刷新重试 */
  }
}

async function toggleDefaultPassword(event) {
  const allow = event.target.checked;
  const pin = $("crypto-pin").value.trim();
  if (!pin) {
    event.target.checked = !allow;
    setMsg("crypto-default-msg", "请先在上方「操作 PIN」中填写 6 位 PIN");
    $("crypto-pin").focus();
    return;
  }
  try {
    const data = await postJSON("/api/nodes/password/default", { pin, allow });
    $("allow-default-password").checked = !!data.allow_default;
    setMsg(
      "crypto-default-msg",
      data.allow_default ? "已开启默认密码接入" : "已关闭默认密码接入，未设独立密码的节点将无法接入",
      true
    );
  } catch (err) {
    event.target.checked = !allow;
    setMsg("crypto-default-msg", err.message);
  }
  renderCryptoDefaultState();
}

async function loadJoinRequests() {
  try {
    const data = await getJSON("/api/join/requests");
    $("allow-join-request").checked = !!data.allow_request;
    renderJoinRows(data.requests || []);
  } catch (_) {
    /* 忽略：下次刷新重试 */
  }
}

function renderJoinRows(list) {
  const tbody = $("join-rows");
  tbody.textContent = "";
  $("join-count").textContent = list.length ? list.length + " 条待处理" : "暂无待处理申请";
  if (!list.length) {
    emptyRow(tbody, 5, "暂无接入申请");
    return;
  }
  for (const req of list) {
    const tr = document.createElement("tr");
    tr.appendChild(cell(req.node_id));
    tr.appendChild(cell(req.ip || "-", true));
    tr.appendChild(cell(req.version || "-"));
    tr.appendChild(cell(fmtTime(req.created_at)));

    const opTd = document.createElement("td");
    const approve = document.createElement("button");
    approve.type = "button";
    approve.className = "btn-link";
    approve.textContent = "同意";
    approve.addEventListener("click", () => joinAction("approve", req));
    const reject = document.createElement("button");
    reject.type = "button";
    reject.className = "btn-link link-danger";
    reject.style.marginLeft = "8px";
    reject.textContent = "拒绝";
    reject.addEventListener("click", () => joinAction("reject", req));
    opTd.append(approve, reject);
    tr.appendChild(opTd);
    tbody.appendChild(tr);
  }
}

function showJoinResult(label, password) {
  $("join-result-label").textContent = label;
  $("join-password").textContent = password;
  $("join-result").hidden = false;
}

async function joinAction(action, req) {
  const pin = cryptoPIN();
  if (!pin) return;
  let reason = "";
  if (action === "reject") {
    if (!confirm("确定拒绝节点「" + req.node_id + "」的接入申请？")) return;
    reason = "管理员拒绝了本次接入申请";
  }
  try {
    const data = await postJSON("/api/join/requests", { pin, action, id: req.id, reason });
    if (action === "approve") {
      showJoinResult("已批准「" + req.node_id + "」，该密码已自动下发给客户端，可留档保存", data.password);
      setMsg("join-msg", "已批准规则权限，客户端会自动保存新密码并重连", true);
    } else {
      setMsg("join-msg", "已拒绝该申请", true);
    }
    await loadJoinRequests();
    await refresh();
  } catch (err) {
    setMsg("join-msg", err.message);
  }
}

async function toggleJoinRequest(event) {
  const allow = event.target.checked;
  const pin = cryptoPIN();
  if (!pin) {
    event.target.checked = !allow;
    return;
  }
  try {
    await postJSON("/api/join/requests", { pin, action: "allow", allow });
    setMsg("join-msg", allow ? "已允许无密码受限接入，创建转发规则仍需逐个批准" : "已禁止无密码接入，受限客户端将被拒绝", true);
  } catch (err) {
    event.target.checked = !allow;
    setMsg("join-msg", err.message);
  }
}

async function copyJoinResult() {
  const value = $("join-password").textContent;
  if (!value) return;
  try {
    await navigator.clipboard.writeText(value);
    setMsg("join-msg", "密码已复制", true);
  } catch (_) {
    setMsg("join-msg", "复制失败，请手动选中复制");
  }
}

async function loadPasswordAlerts() {
  try {
    const data = await getJSON("/api/password/alerts");
    renderAlertRows(data.alerts || []);
  } catch (_) {
    /* 忽略：下次刷新重试 */
  }
}

function renderAlertRows(list) {
  const tbody = $("alert-rows");
  tbody.textContent = "";
  $("alert-count").textContent = list.length ? `${list.length} 条复用提醒` : "暂无复用提醒";
  if (!list.length) {
    emptyRow(tbody, 6, "暂未发现多设备共用同一密码");
    return;
  }
  for (const a of list) {
    const tr = document.createElement("tr");
    tr.appendChild(cell(a.owner));
    tr.appendChild(cell(a.used_by));
    tr.appendChild(cell(String(a.count || 0)));
    tr.appendChild(cell(fmtTime(a.last_at)));
    tr.appendChild(cell(a.synced_rules ? `${a.synced_rules} 条` : "-"));
    const opTd = document.createElement("td");
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn-link";
    btn.textContent = "清除";
    btn.addEventListener("click", () => clearPasswordAlert(a.key));
    opTd.appendChild(btn);
    tr.appendChild(opTd);
    tbody.appendChild(tr);
  }
}

async function clearPasswordAlert(key) {
  const pin = cryptoPIN();
  if (!pin) return;
  try {
    await postJSON("/api/password/alerts", { pin, key });
    setMsg("alert-msg", "已清除该提醒", true);
    await loadPasswordAlerts();
  } catch (err) {
    setMsg("alert-msg", err.message);
  }
}

async function clearAllPasswordAlerts() {
  const pin = cryptoPIN();
  if (!pin) return;
  if (!confirm("确定清空全部密码复用提醒？提醒只影响展示，不影响任何客户端连接。")) return;
  try {
    const data = await postJSON("/api/password/alerts", { pin, all: true });
    setMsg("alert-msg", `已清空 ${data.removed || 0} 条提醒`, true);
    await loadPasswordAlerts();
  } catch (err) {
    setMsg("alert-msg", err.message);
  }
}

async function submitPIN(event) {  event.preventDefault();
  const body = { pin: $("pin-new").value.trim(), confirm: $("pin-confirm").value.trim() };
  if (state.pinSet) body.current_pin = $("pin-current").value.trim();
  try {
    await postJSON("/api/pin", body);
    $("pin-new").value = "";
    $("pin-confirm").value = "";
    $("pin-current").value = "";
    setMsg("pin-msg", "PIN 已保存", true);
    await loadPanel();
  } catch (err) {
    setMsg("pin-msg", err.message);
  }
}

async function submitSecure(event) {
  event.preventDefault();
  const body = { pin: $("s-pin").value.trim() };
  const dash = $("s-dashboard").value.trim();
  const control = $("s-control").value.trim();
  const pass = $("s-admin-pass").value;
  const join = $("s-join-token").value;
  if (dash) body.dashboard = dash;
  if (control) body.control = control;
  if (pass) body.admin_password = pass;
  if (join) body.join_token = join;
  if (!dash && !control && !pass && !join) {
    setMsg("secure-msg", "没有需要修改的项");
    return;
  }
  try {
    const data = await postJSON("/api/panel/secure", body);
    $("s-admin-pass").value = "";
    $("s-join-token").value = "";
    $("s-pin").value = "";
    if (data.restarting) {
      setMsg("secure-msg", "已保存，服务端正在重启，约 5 秒后自动刷新...", true);
      setTimeout(() => location.reload(), 6000);
      return;
    }
    setMsg("secure-msg", data.relogin ? "已保存，请重新登录" : "已保存", true);
    if (data.relogin) setTimeout(() => (location.href = "/login"), 1500);
    await loadPanel();
  } catch (err) {
    if (err.data && err.data.need_setup) {
      setMsg("secure-msg", "请先在安全设置中设置 PIN");
      return;
    }
    setMsg("secure-msg", err.message);
  }
}

function emptyRow(tbody, cols, text) {
  const tr = document.createElement("tr");
  const td = document.createElement("td");
  td.colSpan = cols;
  td.className = "empty";
  td.textContent = text;
  tr.appendChild(td);
  tbody.appendChild(tr);
}

function setGauge(id, pct) {
  const value = Math.max(0, Math.min(100, Number(pct) || 0));
  $(id).style.setProperty("--p", value.toFixed(1));
  $(id + "-val").textContent = `${value.toFixed(value >= 10 ? 0 : 2)}%`;
}

function renderSystem(sys) {
  setGauge("g-cpu", sys.cpu_percent);
  setGauge("g-mem", sys.mem_percent);
  setGauge("g-swap", sys.swap_percent);
  setGauge("g-disk", sys.disk_percent);

  $("ov-os-uptime").textContent = fmtDuration(sys.uptime_seconds);
  $("ov-rss").textContent = humanBytes(sys.process_rss);
  $("ov-threads").textContent = sys.threads || "-";
  $("ov-goroutines").textContent = sys.goroutines || "-";
  $("ov-up").textContent = `${humanBytes(sys.net_up_bps)}/s`;
  $("ov-down").textContent = `${humanBytes(sys.net_down_bps)}/s`;
  $("ov-sent").textContent = humanBytes(sys.net_sent);
  $("ov-recv").textContent = humanBytes(sys.net_recv);
  $("ov-tcp").textContent = sys.tcp_count;
  $("ov-udp").textContent = sys.udp_count;

  const mask = (list) => {
    if (!list || !list.length) return "-";
    if (!state.ipVisible) return list.map(() => "••••••").join("、");
    return list.join("、");
  };
  $("ov-ipv4").textContent = mask(sys.ipv4);
  $("ov-ipv6").textContent = mask(sys.ipv6);
}

function renderStatus(s) {
  $("uptime").textContent = `已运行 ${fmtDuration(s.uptime_seconds)}`;
  $("side-version").textContent = s.version
    ? (s.version.startsWith("v") ? s.version : `v${s.version}`)
    : "mtun";
  // 仅在未注入版本号的开发构建中显示顶部滚动提示，发布构建自动隐藏。
  $("dev-banner").classList.toggle("on", !s.version || s.version === "dev");
  $("ov-nodes").textContent = s.nodes;
  $("ov-rules").textContent = s.publish_rules;
  $("ov-version").textContent = s.version || "-";
  $("ov-uptime").textContent = fmtDuration(s.uptime_seconds);
}

function renderPanelInfo(p) {
  state.panel = p;
  if (p.page_size > 0) state.pageSize = p.page_size;
  state.pinSet = !!p.pin_set;
  $("ov-panel-addr").textContent = p.dashboard || "-";
  $("ov-session").textContent = `${p.session_minutes} 分钟`;
  $("ov-pagesize").textContent = `${p.page_size} 条`;
  $("s-dashboard").value = p.dashboard || "";
  $("s-control").value = p.control || "";
  $("p-session").value = p.session_minutes;
  $("p-pagesize").value = p.page_size;
  $("panel-path").textContent = p.config_path || "";
  $("panel-config").textContent = p.config_path || "-";
  $("pin-status").textContent = state.pinSet ? "已设置 PIN" : "尚未设置 PIN";
  $("pin-current-label").hidden = !state.pinSet;
  $("btn-pin-save").textContent = state.pinSet ? "修改 PIN" : "设置 PIN";
  const addr = (p.dashboard || "").toLowerCase();
  const local = !addr || addr.startsWith("127.") || addr.startsWith("localhost") || addr.startsWith("[::1]") || addr.startsWith("::1");
  $("panel-scope").textContent = local ? "仅本机（回环地址）" : "可从外部网络访问";
}

async function loadPanel() {
  try {
    renderPanelInfo(await getJSON("/api/panel"));
  } catch (err) {
    $("panel-msg").textContent = `读取面板设置失败：${err.message}`;
  }
}

function nodeDetail(node) {
  const box = document.createElement("div");
  box.className = "detail";

  const info = document.createElement("div");
  info.className = "muted";
  const endpoints = (node.endpoints || []).join(", ") || "-";
  const parts = [
    `覆盖 IP ${node.overlay_ip}`,
    `系统 ${node.os || "未上报"}`,
    `来源 IP ${node.ip || "-"}`,
    `路径 ${node.path === "direct" ? "直连" : "中继"}`,
    `最后心跳 ${fmtDuration(node.last_seen_seconds)}`,
    `端点 ${endpoints}`,
  ];
  if (node.queued_rules) parts.push(`待同步 ${node.queued_rules} 条规则`);
  if (node.banned) parts.push(node.ban_until === "permanent" ? "已永久封禁" : `封禁至 ${node.ban_until}`);
  parts.push(node.has_password ? "独立接入密码已设置" : "使用默认接入密码");
  parts.push(trafficText(node));
  info.textContent = parts.join(" · ");
  box.appendChild(info);

  const toolbar = document.createElement("div");
  toolbar.className = "detail-toolbar";
  const addBtn = document.createElement("button");
  addBtn.type = "button";
  addBtn.className = "btn-link";
  addBtn.textContent = "新增规则";
  addBtn.addEventListener("click", () => openRuleDialog(node.id, null));
  const accessBtn = document.createElement("button");
  accessBtn.type = "button";
  accessBtn.className = "btn-link";
  accessBtn.textContent = "访问策略";
  accessBtn.addEventListener("click", () => openAccessDialog(node));
  const passBtn = document.createElement("button");
  passBtn.type = "button";
  passBtn.className = "btn-link";
  passBtn.textContent = "接入密码";
  passBtn.addEventListener("click", () => {
    location.hash = "#/crypto";
    selectCryptoNode(node.id);
  });
  toolbar.appendChild(addBtn);
  toolbar.appendChild(accessBtn);
  toolbar.appendChild(passBtn);
  box.appendChild(toolbar);

  const rules = node.rules || [];
  if (!rules.length) {
    const empty = document.createElement("div");
    empty.className = "muted";
    empty.textContent = "该节点暂无转发规则";
    box.appendChild(empty);
    return box;
  }

  const table = document.createElement("table");
  const thead = document.createElement("thead");
  const headRow = document.createElement("tr");
  for (const title of ["规则", "协议", "公网端口", "内网目标", "限速 / 并发", "可见范围", "状态", "操作"]) {
    const th = document.createElement("th");
    th.textContent = title;
    headRow.appendChild(th);
  }
  thead.appendChild(headRow);
  table.appendChild(thead);

  const tbody = document.createElement("tbody");
  for (const rule of rules) {
    const tr = document.createElement("tr");
    tr.appendChild(cell(rule.name || "-"));
    tr.appendChild(cell(rule.proto || "tcp"));
    tr.appendChild(cell(listenText(rule), true));
    tr.appendChild(cell(rule.target || "-", true));
    tr.appendChild(cell(limitText(rule)));
    tr.appendChild(cell(visibilityText(rule)));
    const statusTd = document.createElement("td");
    statusTd.appendChild(ruleBadge(rule.state, rule.message));
    if (rule.message) {
      const msg = document.createElement("span");
      msg.className = "rule-msg";
      msg.textContent = rule.message;
      statusTd.appendChild(msg);
    }
    tr.appendChild(statusTd);

    const opTd = document.createElement("td");
    const editBtn = document.createElement("button");
    editBtn.type = "button";
    editBtn.className = "btn-link";
    editBtn.textContent = "编辑";
    editBtn.addEventListener("click", () => openRuleDialog(node.id, rule));
    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn-link";
    delBtn.textContent = "删除";
    delBtn.addEventListener("click", () => deleteRule(node.id, rule.name));
    opTd.appendChild(editBtn);
    opTd.appendChild(delBtn);
    tr.appendChild(opTd);
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  box.appendChild(table);
  return box;
}

function renderNodes() {
  const tbody = $("node-rows");
  tbody.replaceChildren();
  const q = state.nodeQuery.trim().toLowerCase();
  const list = state.nodes.filter((n) => {
    if (!q) return true;
    const hay = [n.id, n.overlay_ip, n.path, (n.endpoints || []).join(" ")].join(" ").toLowerCase();
    return hay.includes(q);
  });
  $("node-count").textContent = `${list.length} / ${state.nodes.length} 个节点`;

  if (!list.length) {
    emptyRow(tbody, 6, state.nodes.length ? "没有匹配的节点" : "还没有节点注册");
    return;
  }

  for (const node of list) {
    const tr = document.createElement("tr");
    const online = node.online !== false;
    const pathLabel = !online ? "离线" : node.path === "direct" ? "直连" : "中继";

    const name = document.createElement("td");
    name.appendChild(document.createTextNode(node.id + " "));
    name.appendChild(badge(online ? "在线" : "离线", online ? "ok" : "offline"));
    if (node.banned) name.appendChild(badge("已封禁", "err"));
    if (node.usage && node.usage.exceeded) name.appendChild(badge("流量超限", "err"));

    const toggle = document.createElement("button");
    toggle.type = "button";
    toggle.className = "btn-link";
    toggle.textContent = state.expanded.has(node.id) ? "收起" : "详情";
    toggle.addEventListener("click", () => {
      if (state.expanded.has(node.id)) state.expanded.delete(node.id);
      else state.expanded.add(node.id);
      renderNodes();
    });
    name.appendChild(toggle);

    tr.appendChild(name);
    tr.appendChild(cell(node.overlay_ip, true));
    tr.appendChild(cell(pathLabel));
    tr.appendChild(cell(String(node.publish)));
    tr.appendChild(cell(fmtDuration(node.last_seen_seconds)));
    tr.appendChild(cell((node.endpoints || []).join(", "), true));
    tbody.appendChild(tr);

    if (state.expanded.has(node.id)) {
      const detailRow = document.createElement("tr");
      detailRow.className = "detail-row";
      const detailCell = document.createElement("td");
      detailCell.colSpan = 6;
      detailCell.appendChild(nodeDetail(node));
      detailRow.appendChild(detailCell);
      tbody.appendChild(detailRow);
    }
  }
}

// ==== 规则批量操作 ====

function ruleKey(nodeID, name) {
  return nodeID + "\u0000" + name;
}

// ruleRows 返回按搜索条件过滤后的全部规则行。
function ruleRows() {
  const q = state.ruleQuery.trim().toLowerCase();
  const rows = [];
  for (const node of state.nodes) {
    for (const rule of node.rules || []) {
      const hay = [node.id, rule.name, rule.proto, rule.listen, rule.target, limitText(rule), visibilityText(rule)]
        .join(" ")
        .toLowerCase();
      if (!q || hay.includes(q)) rows.push({ node, rule });
    }
  }
  return rows;
}

// pageRuleRows 按当前页码切片，并纠正越界页码。
function pageRuleRows(rows) {
  const size = Math.max(5, state.pageSize || 25);
  const pages = Math.max(1, Math.ceil(rows.length / size));
  if (state.rulePage > pages) state.rulePage = pages;
  if (state.rulePage < 1) state.rulePage = 1;
  const start = (state.rulePage - 1) * size;
  return { pageRows: rows.slice(start, start + size), pages };
}

function updateBatchBar(pageKeys) {
  const count = state.selectedRules.size;
  $("rule-selected").textContent = `已选 ${count} 条`;
  const allChecked = pageKeys.length > 0 && pageKeys.every((k) => state.selectedRules.has(k));
  $("rule-select-all").checked = allChecked;
  $("rule-select-all").indeterminate = !allChecked && pageKeys.some((k) => state.selectedRules.has(k));
  for (const id of ["batch-delete", "batch-visibility", "batch-limit"]) {
    $(id).disabled = count === 0;
  }
}

function selectedRuleTargets() {
  return Array.from(state.selectedRules).map((key) => {
    const sep = key.indexOf("\u0000");
    return { node: key.slice(0, sep), name: key.slice(sep + 1) };
  });
}

// parseVisibilityInput 解析 prompt 里输入的可见范围表达式。
function parseVisibilityInput(input) {
  let visibility = input.trim().toLowerCase();
  let visibleTo = [];
  if (visibility.startsWith("nodes:")) {
    visibility = "nodes";
    visibleTo = input.split(":").slice(1).join(":").split(",").map((s) => s.trim()).filter(Boolean);
  }
  if (!["all", "self", "nodes"].includes(visibility)) {
    return { error: "可见范围只能是 all / self / nodes" };
  }
  if (visibility === "nodes" && !visibleTo.length) {
    return { error: "nodes 模式需要至少一个节点 ID" };
  }
  return { visibility, visibleTo };
}

async function batchRuleOp(body, action) {
  try {
    const data = await postJSON("/api/rules/batch", body);
    state.selectedRules.clear();
    await refresh();
    const parts = [`已${action} ${data.applied || 0} 条规则`];
    if (data.queued) parts.push(`${data.queued} 条所属节点离线，将在其上线后同步`);
    const failed = data.failed || [];
    if (failed.length) {
      const detail = failed.slice(0, 5).map((f) => `${f.node}/${f.name}（${f.error}）`).join("；");
      parts.push(`${failed.length} 条失败：${detail}${failed.length > 5 ? " 等" : ""}`);
    }
    alert(parts.join("\n"));
  } catch (err) {
    alert("批量操作失败：" + err.message);
  }
}

async function batchDeleteRules() {
  const targets = selectedRuleTargets();
  if (!targets.length) return;
  if (!confirm(`确定删除选中的 ${targets.length} 条规则？`)) return;
  await batchRuleOp({ op: "delete", targets }, "删除");
}

async function batchSetVisibility() {
  const targets = selectedRuleTargets();
  if (!targets.length) return;
  const input = prompt(
    `为选中的 ${targets.length} 条规则设置可见范围：\n` +
      "all = 所有客户端可见\n" +
      "self = 仅规则所属客户端可见\n" +
      "nodes:节点1,节点2 = 仅指定节点可见",
    "all"
  );
  if (input === null) return;
  const parsed = parseVisibilityInput(input);
  if (parsed.error) {
    alert(parsed.error);
    return;
  }
  await batchRuleOp(
    { op: "update", targets, visibility: parsed.visibility, visible_to: parsed.visibleTo },
    "修改可见范围"
  );
}

async function batchSetLimit() {
  const targets = selectedRuleTargets();
  if (!targets.length) return;
  const input = prompt(
    `为选中的 ${targets.length} 条规则设置限速 / 并发：\n` +
      "格式：带宽Mbps,并发上限，例如 10,50\n" +
      "任意一项填 0 表示不限制",
    "0,0"
  );
  if (input === null) return;
  const parts = input.split(/[,，]/).map((s) => s.trim());
  const bandwidth = Number(parts[0]);
  const maxConns = Number(parts[1] || 0);
  if (!Number.isFinite(bandwidth) || !Number.isFinite(maxConns) || bandwidth < 0 || maxConns < 0) {
    alert("请输入两个非负数字，例如 10,50");
    return;
  }
  await batchRuleOp(
    { op: "update", targets, bandwidth_mbps: Math.round(bandwidth), max_conns: Math.round(maxConns) },
    "更新限速/并发"
  );
}

function renderRules() {
  const tbody = $("rule-rows");
  tbody.replaceChildren();

  // 清掉已不存在的选择，避免批量操作命中已删除的规则。
  const existing = new Set();
  for (const node of state.nodes) {
    for (const rule of node.rules || []) existing.add(ruleKey(node.id, rule.name));
  }
  for (const key of Array.from(state.selectedRules)) {
    if (!existing.has(key)) state.selectedRules.delete(key);
  }

  const rows = ruleRows();
  const { pageRows, pages } = pageRuleRows(rows);

  $("rule-count").textContent = `${rows.length} 条规则`;
  $("rule-page").textContent = `${state.rulePage} / ${pages} 页`;
  $("rule-prev").disabled = state.rulePage <= 1;
  $("rule-next").disabled = state.rulePage >= pages;

  const pageKeys = pageRows.map(({ node, rule }) => ruleKey(node.id, rule.name));
  updateBatchBar(pageKeys);

  if (!pageRows.length) {
    emptyRow(tbody, 10, "暂无匹配的转发规则");
    return;
  }

  for (const { node, rule } of pageRows) {
    const key = ruleKey(node.id, rule.name);
    const tr = document.createElement("tr");
    const checkTd = document.createElement("td");
    checkTd.className = "col-check";
    const box = document.createElement("input");
    box.type = "checkbox";
    box.checked = state.selectedRules.has(key);
    box.setAttribute("aria-label", `选择规则 ${rule.name}`);
    box.addEventListener("change", () => {
      if (box.checked) state.selectedRules.add(key);
      else state.selectedRules.delete(key);
      renderRules();
    });
    checkTd.appendChild(box);
    tr.appendChild(checkTd);

    tr.appendChild(cell(node.id));
    tr.appendChild(cell(rule.name || "-"));
    tr.appendChild(cell(rule.proto || "tcp"));
    tr.appendChild(cell(listenText(rule), true));
    tr.appendChild(cell(rule.target || "-", true));
    tr.appendChild(cell(limitText(rule)));
    tr.appendChild(cell(visibilityText(rule)));
    const statusTd = document.createElement("td");
    statusTd.appendChild(ruleBadge(rule.state, rule.message));
    if (rule.message) {
      const msg = document.createElement("span");
      msg.className = "rule-msg";
      msg.textContent = rule.message;
      statusTd.appendChild(msg);
    }
    tr.appendChild(statusTd);

    const opTd = document.createElement("td");
    const editBtn = document.createElement("button");
    editBtn.type = "button";
    editBtn.className = "btn-link";
    editBtn.textContent = "编辑";
    editBtn.addEventListener("click", () => openRuleDialog(node.id, rule));
    const visBtn = document.createElement("button");
    visBtn.type = "button";
    visBtn.className = "btn-link";
    visBtn.textContent = "修改可见";
    visBtn.addEventListener("click", () => changeVisibility(node.id, rule));
    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn-link";
    delBtn.textContent = "删除";
    delBtn.addEventListener("click", () => deleteRule(node.id, rule.name));
    opTd.appendChild(editBtn);
    opTd.appendChild(visBtn);
    opTd.appendChild(delBtn);
    tr.appendChild(opTd);
    tbody.appendChild(tr);
  }
}

// ==== 实时会话 ====

function activePage() {
  const a = document.querySelector(".nav a.active");
  return a ? a.dataset.page : "overview";
}

async function loadSessions() {
  try {
    const data = await getJSON("/api/sessions");
    state.sessions = Array.isArray(data) ? data : [];
    renderSessions();
  } catch (err) {
    $("session-count").textContent = "读取会话失败";
  }
}

function sessionDuration(started) {
  const t = new Date(started).getTime();
  if (isNaN(t)) return "-";
  return fmtDuration(Math.max(0, (Date.now() - t) / 1000));
}

function renderSessions() {
  const tbody = $("session-rows");
  tbody.replaceChildren();
  const q = state.sessionQuery.trim().toLowerCase();
  const list = state.sessions.filter((s) => {
    if (!q) return true;
    return [s.node, s.rule, s.remote].join(" ").toLowerCase().includes(q);
  });
  $("session-count").textContent = state.sessions.length
    ? `${list.length} / ${state.sessions.length} 条活跃连接`
    : "暂无活跃连接";
  if (!list.length) {
    emptyRow(tbody, 7, state.sessions.length ? "没有匹配的会话" : "暂无活跃连接，外部访问转发端口后会出现在这里");
    return;
  }
  for (const s of list) {
    const tr = document.createElement("tr");
    tr.appendChild(cell(s.node));
    tr.appendChild(cell(s.rule));
    tr.appendChild(cell(s.remote || "-", true));
    tr.appendChild(cell(fmtTime(s.started)));
    tr.appendChild(cell(sessionDuration(s.started)));
    tr.appendChild(cell(humanBytes(s.bytes)));
    const opTd = document.createElement("td");
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn-link link-danger";
    btn.textContent = "断开";
    btn.addEventListener("click", () => closeSession(s));
    opTd.appendChild(btn);
    tr.appendChild(opTd);
    tbody.appendChild(tr);
  }
}

async function closeSession(s) {
  if (!confirm(`确定断开 ${s.node} / ${s.rule} 的这条连接？`)) return;
  try {
    await postJSON("/api/sessions/close", { id: s.id });
    await loadSessions();
  } catch (err) {
    alert("断开失败：" + err.message);
  }
}

// ==== 隧道流量趋势（纯 SVG，无第三方库）====

const SVG_NS = "http://www.w3.org/2000/svg";

function svgEl(name, attrs) {
  const el = document.createElementNS(SVG_NS, name);
  for (const [k, v] of Object.entries(attrs || {})) el.setAttribute(k, v);
  return el;
}

function svgText(svg, x, y, text, anchor) {
  const t = svgEl("text", {
    x, y,
    fill: "#9797ab",
    "font-size": "11",
    "text-anchor": anchor || "start",
  });
  t.textContent = text;
  svg.appendChild(t);
}

function renderTrendNodeOptions() {
  const sel = $("trend-node");
  const sig = state.nodes.map((n) => n.id).join("|");
  if (sig === state.trendSig) return;
  const current = state.trendNode;
  sel.replaceChildren();
  const all = document.createElement("option");
  all.value = "";
  all.textContent = "全部节点";
  sel.appendChild(all);
  for (const n of state.nodes) {
    const opt = document.createElement("option");
    opt.value = n.id;
    opt.textContent = n.id;
    sel.appendChild(opt);
  }
  if (current && state.nodes.some((n) => n.id === current)) {
    sel.value = current;
  } else {
    state.trendNode = "";
    sel.value = "";
  }
  state.trendSig = sig;
}

async function loadTrend() {
  renderTrendNodeOptions();
  try {
    const data = await getJSON(`/api/usage/history?node=${encodeURIComponent(state.trendNode)}`);
    renderTrend(data.points || []);
  } catch (err) {
    $("trend-msg").textContent = "读取流量趋势失败：" + err.message;
  }
}

function renderTrend(points) {
  const svg = $("trend-chart");
  svg.replaceChildren();
  const W = 720;
  const H = 180;
  const left = 48;
  const right = 12;
  const top = 12;
  const bottom = 24;
  const plotW = W - left - right;
  const plotH = H - top - bottom;

  for (let i = 0; i <= 3; i++) {
    const y = top + (plotH * i) / 3;
    svg.appendChild(
      svgEl("line", {
        x1: left, y1: y, x2: W - right, y2: y,
        stroke: "rgba(255,255,255,0.08)", "stroke-width": 1,
      })
    );
  }

  if (!points.length) {
    $("trend-msg").textContent = "正在采集数据（每分钟一个点，最长保留 24 小时）";
    svgText(svg, W / 2, H / 2, "暂无数据", "middle");
    return;
  }
  $("trend-msg").textContent = "";

  const peak = Math.max(...points.map((p) => Number(p.mb) || 0), 0.0001);
  const stepX = points.length > 1 ? plotW / (points.length - 1) : 0;
  const coords = points.map((p, i) => {
    const x = left + (points.length > 1 ? i * stepX : plotW / 2);
    const y = top + plotH - (Math.max(0, Number(p.mb) || 0) / peak) * plotH;
    return [x, y];
  });

  const line = coords.map(([x, y], i) => `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`).join(" ");
  svg.appendChild(
    svgEl("path", {
      d: `${line} L${(left + plotW).toFixed(1)},${(top + plotH).toFixed(1)} L${left},${(top + plotH).toFixed(1)} Z`,
      fill: "rgba(124,92,255,0.18)",
      stroke: "none",
    })
  );
  svg.appendChild(
    svgEl("path", {
      d: line, fill: "none", stroke: "#7c5cff",
      "stroke-width": 2, "stroke-linejoin": "round", "stroke-linecap": "round",
    })
  );

  // Y 轴峰值与 0 刻度
  svgText(svg, left - 6, top + 4, fmtMB(peak), "end");
  svgText(svg, left - 6, top + plotH + 4, "0", "end");
  // X 轴首尾时间
  const short = (at) => {
    const d = new Date(at * 1000);
    return isNaN(d.getTime())
      ? "-"
      : d.toLocaleString([], { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" });
  };
  svgText(svg, left, H - 6, short(points[0].at), "start");
  svgText(svg, W - right, H - 6, short(points[points.length - 1].at), "end");
}

let updateLoading = false;

async function loadUpdate() {
  if (updateLoading) return;
  updateLoading = true;
  try {
    const res = await fetch("/api/update", { credentials: "same-origin" });
    const data = await res.json().catch(() => ({}));
    $("update-current").textContent = data.current ? `当前版本 ${data.current}` : "-";
    if (!res.ok) {
      $("update-status").textContent = data.error || "检查更新失败";
      $("update-notes").textContent = "";
      state.updateAvailable = false;
      $("btn-update").disabled = true;
      return;
    }
    $("update-status").textContent = data.available
      ? `发现新版本 ${data.latest}（来源 ${data.repo}）`
      : "已是最新版本";
    $("update-notes").textContent = data.notes || "";
    state.updateAvailable = !!data.available;
    $("btn-update").disabled = !state.updateAvailable;
  } catch (err) {
    $("update-status").textContent = "检查更新失败";
  } finally {
    updateLoading = false;
  }
}

async function applyUpdate() {
  if (!state.updateAvailable) return;
  if (!confirm("确定更新并重启服务？只会替换程序，配置文件与节点数据不会丢失。")) return;
  $("btn-update").disabled = true;
  $("update-status").textContent = "正在下载并替换程序...";
  try {
    const res = await fetch("/api/update", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      $("update-status").textContent = data.error || "更新失败";
      $("btn-update").disabled = false;
      return;
    }
    if (!data.updated) {
      $("update-status").textContent = "已是最新版本";
      state.updateAvailable = false;
      return;
    }
    $("update-status").textContent = `已更新到 ${data.to}，服务正在重启...`;
    setTimeout(() => location.reload(), 5000);
  } catch (err) {
    $("update-status").textContent = "更新请求失败";
    $("btn-update").disabled = false;
  }
}

async function restartPanel() {
  if (!confirm("确定重启面板？节点连接不受影响。")) return;
  try {
    await postJSON("/api/panel/restart");
    setPanelMsg("面板正在重启，稍后需要重新登录...", true);
    setTimeout(() => {
      location.href = "/login";
    }, 4000);
  } catch (err) {
    setPanelMsg(err.message);
  }
}

function setPanelMsg(text, ok) {
  const el = $("panel-msg");
  el.textContent = text;
  el.className = "form-msg" + (ok ? " ok" : "");
}

$("panel-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  setPanelMsg("");
  try {
    await postJSON("/api/panel", {
      session_minutes: Number($("p-session").value),
      page_size: Number($("p-pagesize").value),
    });
    state.pageSize = Number($("p-pagesize").value);
    setPanelMsg("已保存。", true);
    await loadPanel();
    renderRules();
  } catch (err) {
    setPanelMsg(err.message);
  }
});

let autostartLoading = false;

function renderAutostart() {
  const s = state.autostart;
  if (!s) return;
  const mode = {
    scheduled_task: "计划任务", task: "计划任务",
    nssm: "NSSM 系统服务", service: "Windows 服务",
    startup_folder: "启动文件夹", startup: "启动文件夹", startup_link: "旧版启动项",
    systemd: "systemd 服务",
  }[s.mode] || "";
  const trigger = {
    startup: "开机后，无需登录", boot: "开机后，无需登录", at_startup: "开机后，无需登录", atstartup: "开机后，无需登录",
    logon: "当前用户登录后", at_logon: "当前用户登录后", atlogon: "当前用户登录后",
    at_system_startup: "系统启动后",
  }[String(s.trigger || "").toLowerCase()] || "";
  $("autostart-status").textContent = !s.supported ? "当前系统不可用" : (s.conflict ? "配置冲突" : (s.enabled ? "已启用" : "未启用"));
  const detail = s.enabled ? [mode, trigger, s.message] : [s.message];
  $("autostart-detail").textContent = detail.filter(Boolean).join(" · ") || "只影响下次启动，不会停止当前服务";
  $("btn-autostart").textContent = autostartLoading ? "处理中..." : (s.enabled ? "禁用自启动" : "启用自启动");
  $("btn-autostart").disabled = autostartLoading || !s.supported;
}

async function loadAutostart() {
  if (autostartLoading) return;
  autostartLoading = true;
  $("autostart-msg").className = "form-msg";
  renderAutostart();
  try {
    state.autostart = await getJSON("/api/autostart");
    $("autostart-msg").textContent = "";
  } catch (err) {
    $("autostart-status").textContent = "读取失败";
    $("autostart-msg").textContent = err.message;
  } finally {
    autostartLoading = false;
    renderAutostart();
  }
}

async function toggleAutostart() {
  if (!state.autostart || autostartLoading) return;
  const enabled = !state.autostart.enabled;
  autostartLoading = true;
  $("autostart-msg").className = "form-msg";
  $("autostart-msg").textContent = "";
  renderAutostart();
  try {
    state.autostart = await postJSON("/api/autostart", { enabled });
    $("autostart-msg").className = "form-msg ok";
    $("autostart-msg").textContent = enabled ? "已启用开机自启动" : "已禁用开机自启动，当前服务保持运行";
  } catch (err) {
    $("autostart-msg").textContent = err.message;
  } finally {
    autostartLoading = false;
    renderAutostart();
  }
}

// ==== 异地组网 ====

function meshCard(label, value, cls) {
  const box = document.createElement("div");
  box.className = "card";
  const l = document.createElement("div");
  l.className = "label";
  l.textContent = label;
  const v = document.createElement("div");
  v.className = "value" + (cls ? " " + cls : "");
  v.textContent = value;
  box.appendChild(l);
  box.appendChild(v);
  return box;
}

// portRangesText 把端口区间列表转成展示文本（forPrompt 时留空表示不限）。
function portRangesText(list, forPrompt) {
  if (!list || !list.length) return forPrompt ? "" : "不限";
  return list.map((r) => (r.from === r.to ? String(r.from) : `${r.from}-${r.to}`)).join(", ");
}

// parsePortRanges 解析 "80,443,8000-8100" 形式的端口区间。
function parsePortRanges(text) {
  const out = [];
  for (const raw of text.split(/[,，\s]+/)) {
    const item = raw.trim();
    if (!item) continue;
    const matched = /^(\d+)(?:-(\d+))?$/.exec(item);
    if (!matched) throw new Error(`端口格式错误：${item}`);
    const from = Number(matched[1]);
    const to = matched[2] ? Number(matched[2]) : from;
    if (from < 1 || to > 65535) throw new Error(`端口需在 1-65535 之间：${item}`);
    out.push({ from, to });
  }
  return out;
}

async function loadMesh() {
  try {
    const data = await getJSON("/api/mesh");
    state.mesh = data;
    renderMesh();
  } catch (err) {
    setMsg("mesh-msg", err.message);
  }
}

function renderMesh() {
  const data = state.mesh || { nodes: [] };
  const nodes = data.nodes || [];
  const enabledToggle = $("mesh-enabled");
  if (enabledToggle) enabledToggle.checked = !!data.enabled;
  const cards = $("mesh-cards");
  cards.replaceChildren();
  cards.appendChild(meshCard("组网状态", data.enabled ? "已启用" : "未启用", data.enabled ? "ok" : "bad"));
  cards.appendChild(meshCard("虚拟网段", data.cidr || "-", "small"));
  cards.appendChild(meshCard("UDP 中继", data.relay || "-", "small"));
  // 分母用在线节点数，避免离线节点一直把“就绪率”拉低。
  const onlineNodes = nodes.filter((n) => n.online);
  cards.appendChild(meshCard("网卡就绪", `${nodes.filter((n) => n.ready).length} / ${onlineNodes.length}`));

  const tbody = $("mesh-rows");
  tbody.replaceChildren();
  if (!nodes.length) {
    emptyRow(tbody, 8, "还没有节点接入，先在客户端启用组网");
    return;
  }
  for (const n of nodes) {
    const policy = n.policy || {};
    const tr = document.createElement("tr");
    tr.appendChild(cell(n.id));
    tr.appendChild(cell(n.overlay_ip || "-", true));
    const readyTd = document.createElement("td");
    const readyBadge = badge(n.ready ? "已就绪" : n.online ? "未就绪" : "离线", n.ready ? "ok" : n.online ? "warn" : "offline");
    if (!n.ready && n.online) readyBadge.title = "该客户端缺少虚拟网卡权限或驱动，见页面顶部说明";
    readyTd.appendChild(readyBadge);
    tr.appendChild(readyTd);
    tr.appendChild(cell(policy.allow_lan ? "允许（仅声明）" : "不允许"));
    tr.appendChild(cell((policy.allow_nodes || []).join(", ") || "不限"));
    tr.appendChild(cell((policy.allow_cidrs || []).join(", ") || "仅本机 IP", true));
    tr.appendChild(cell(portRangesText(policy.allow_ports), true));
    const opTd = document.createElement("td");
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "btn-link";
    btn.textContent = "设置策略";
    btn.addEventListener("click", () => editMeshPolicy(n.id));
    opTd.appendChild(btn);
    tr.appendChild(opTd);
    tbody.appendChild(tr);
  }
}

// saveMeshEnabled 在面板上开关组网：服务端落盘后立即下发给所有在线客户端。
async function saveMeshEnabled(enabled) {
  setMsg("mesh-switch-msg", "正在下发…", true);
  try {
    await postJSON("/api/mesh", { enabled });
    setMsg(
      "mesh-switch-msg",
      enabled ? "已启用组网，客户端将陆续创建虚拟网卡" : "已关闭组网，客户端将释放虚拟网卡",
      true
    );
  } catch (err) {
    setMsg("mesh-switch-msg", err.message);
  }
  await loadMesh();
}

async function editMeshPolicy(nodeId) {
  const node = ((state.mesh && state.mesh.nodes) || []).find((n) => n.id === nodeId) || {};
  const policy = node.policy || {};
  const nodesInput = prompt(
    `允许访问节点 ${nodeId} 的源节点 ID（逗号分隔，留空表示不限）`,
    (policy.allow_nodes || []).join(",")
  );
  if (nodesInput === null) return;
  const cidrInput = prompt(
    "允许访问的目标网段（逗号分隔，留空表示仅本机虚拟 IP）",
    (policy.allow_cidrs || []).join(",")
  );
  if (cidrInput === null) return;
  const portInput = prompt(
    "允许访问的端口（如 80,443,8000-8100，留空表示不限）",
    portRangesText(policy.allow_ports, true)
  );
  if (portInput === null) return;
  let ports;
  try {
    ports = parsePortRanges(portInput);
  } catch (err) {
    setMsg("mesh-msg", err.message);
    return;
  }
  const split = (v) => v.split(/[,，\s]+/).map((s) => s.trim()).filter(Boolean);
  try {
    await postJSON("/api/nodes/mesh", {
      node: nodeId,
      allow_nodes: split(nodesInput),
      allow_cidrs: split(cidrInput),
      allow_ports: ports,
      subnets: policy.subnets || [],
    });
    setMsg("mesh-msg", `已保存 ${nodeId} 的组网策略并下发`, true);
    await loadMesh();
  } catch (err) {
    setMsg("mesh-msg", err.message);
  }
}

// ==== 备份与恢复 ====

async function downloadBackup() {
  const btn = $("btn-backup-download");
  btn.disabled = true;
  setMsg("backup-msg", "");
  try {
    const res = await fetch("/api/backup", { credentials: "same-origin" });
    if (res.status === 401) {
      location.href = "/login";
      return;
    }
    if (!res.ok) {
      let msg = `HTTP ${res.status}`;
      try {
        const data = await res.json();
        if (data.error) msg = data.error;
      } catch (_) {
        // 忽略非 JSON 响应
      }
      throw new Error(msg);
    }
    const blob = await res.blob();
    const matched = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") || "");
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = matched ? matched[1] : "mtun-server-backup.json";
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 2000);
    setMsg("backup-msg", "备份已下载，请妥善保管（含密码等敏感信息）", true);
  } catch (err) {
    setMsg("backup-msg", "下载失败：" + err.message);
  } finally {
    btn.disabled = false;
  }
}

async function submitBackupRestore(event) {
  event.preventDefault();
  const input = $("backup-file");
  if (!input.files || !input.files.length) {
    setMsg("backup-restore-msg", "请选择备份文件");
    return;
  }
  let archive;
  try {
    archive = JSON.parse(await input.files[0].text());
  } catch (_) {
    setMsg("backup-restore-msg", "备份文件不是有效的 JSON");
    return;
  }
  if (!confirm("恢复会覆盖当前配置文件与密码，并重启服务端，确定继续？")) return;
  try {
    const data = await postJSON("/api/backup", { pin: $("backup-pin").value.trim(), archive });
    input.value = "";
    $("backup-pin").value = "";
    if (data.restarting) {
      setMsg("backup-restore-msg", `已恢复 ${(data.files || []).length} 个文件，服务端正在重启，约 5 秒后刷新...`, true);
      setTimeout(() => location.reload(), 6000);
      return;
    }
    setMsg("backup-restore-msg", data.message || "已恢复文件，请手动重启服务端", true);
  } catch (err) {
    if (err.data && err.data.need_setup) {
      setMsg("backup-restore-msg", "请先在「面板管理」中设置 PIN");
      return;
    }
    setMsg("backup-restore-msg", err.message);
  }
}

function navigate() {
  const name = location.hash.replace(/^#\/?/, "") || "overview";
  const page = ROUTES.has(name) ? name : "overview";
  document.querySelectorAll(".page").forEach((el) => {
    el.hidden = el.id !== "page-" + page;
  });
  document.querySelectorAll(".nav a").forEach((a) => {
    a.classList.toggle("active", a.dataset.page === page);
  });
  if (page === "update") loadUpdate();
  if (page === "overview") loadTrend();
  if (page === "mesh") loadMesh();
  if (page === "sessions") loadSessions();
  if (page === "crypto") {
    renderCryptoNodes();
    renderCryptoSelect();
    loadDefaultPassword();
    loadJoinRequests();
    loadPasswordAlerts();
  }
  if (page === "panel") {
    loadPanel();
    loadAutostart();
  }
}

async function refresh() {
  const results = await Promise.allSettled([
    getJSON("/api/status"),
    getJSON("/api/nodes"),
    getJSON("/api/system"),
  ]);
  const [status, nodes, sys] = results;
  if (status.status === "fulfilled") renderStatus(status.value);
  if (nodes.status === "fulfilled") {
    state.nodes = nodes.value || [];
    renderNodes();
    renderRules();
    renderCryptoNodes();
    renderCryptoSelect();
    renderTrendNodeOptions();
  }
  if (sys.status === "fulfilled") renderSystem(sys.value);

  const failed = results.filter((r) => r.status === "rejected");
  failed.forEach((r) => console.warn("接口不可用:", r.reason));
  const activeNav = document.querySelector(".nav a.active");
  if (activeNav && activeNav.dataset.page === "crypto") {
    loadJoinRequests();
    loadPasswordAlerts();
  }
  if (failed.length === results.length) {
    $("uptime").textContent = "控制台连接中断";
  } else if (failed.length > 0) {
    $("uptime").textContent = "部分数据不可用";
  }
}

$("node-search").addEventListener("input", (e) => {
  state.nodeQuery = e.target.value;
  renderNodes();
});
$("rule-search").addEventListener("input", (e) => {
  state.ruleQuery = e.target.value;
  state.rulePage = 1;
  renderRules();
});
$("rule-prev").addEventListener("click", () => {
  state.rulePage -= 1;
  renderRules();
});
$("rule-next").addEventListener("click", () => {
  state.rulePage += 1;
  renderRules();
});
$("rule-select-all").addEventListener("change", (event) => {
  const { pageRows } = pageRuleRows(ruleRows());
  for (const { node, rule } of pageRows) {
    const key = ruleKey(node.id, rule.name);
    if (event.target.checked) state.selectedRules.add(key);
    else state.selectedRules.delete(key);
  }
  renderRules();
});
$("batch-delete").addEventListener("click", batchDeleteRules);
$("batch-visibility").addEventListener("click", batchSetVisibility);
$("batch-limit").addEventListener("click", batchSetLimit);
$("btn-check").addEventListener("click", loadUpdate);
$("session-search").addEventListener("input", (e) => {
  state.sessionQuery = e.target.value;
  renderSessions();
});
$("session-refresh").addEventListener("click", loadSessions);
$("trend-node").addEventListener("change", (e) => {
  state.trendNode = e.target.value;
  state.trendSig = "";
  loadTrend();
});
$("btn-update").addEventListener("click", applyUpdate);
$("btn-restart").addEventListener("click", restartPanel);
$("btn-autostart").addEventListener("click", toggleAutostart);
$("pin-form").addEventListener("submit", submitPIN);
$("secure-form").addEventListener("submit", submitSecure);
$("rule-form").addEventListener("submit", submitRule);
$("access-form").addEventListener("submit", submitAccess);
$("a-unban").addEventListener("click", unbanNode);
$("crypto-form").addEventListener("submit", submitCryptoPassword);
$("c-clear").addEventListener("click", clearCryptoPassword);
$("c-copy").addEventListener("click", copyCryptoResult);
$("c-node").addEventListener("change", (e) => {
  state.cryptoNode = e.target.value;
  hideCryptoResult();
  updateCryptoTarget();
});
$("crypto-search").addEventListener("input", (e) => {
  state.cryptoQuery = e.target.value;
  renderCryptoNodes();
});
$("allow-default-password").addEventListener("change", toggleDefaultPassword);
$("allow-join-request").addEventListener("change", toggleJoinRequest);
$("mesh-enabled").addEventListener("change", (event) => saveMeshEnabled(event.target.checked));
$("join-refresh").addEventListener("click", loadJoinRequests);
$("alert-clear-all").addEventListener("click", clearAllPasswordAlerts);
$("join-copy").addEventListener("click", copyJoinResult);
$("btn-backup-download").addEventListener("click", downloadBackup);
$("backup-form").addEventListener("submit", submitBackupRestore);
document.querySelectorAll("dialog [data-close]").forEach((btn) => {
  btn.addEventListener("click", () => btn.closest("dialog").close());
});
$("btn-toggle-ip").addEventListener("click", () => {
  state.ipVisible = !state.ipVisible;
  $("btn-toggle-ip").textContent = state.ipVisible ? "隐藏" : "显示";
  refresh();
});
window.addEventListener("hashchange", navigate);

navigate();
loadPanel();
refresh();
setInterval(refresh, 3000);
setInterval(() => {
  if (activePage() === "sessions") loadSessions();
}, 5000);
setInterval(() => {
  if (activePage() === "overview") loadTrend();
}, 30000);
