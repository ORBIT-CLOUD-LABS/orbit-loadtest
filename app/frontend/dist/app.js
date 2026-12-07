// Wails가 window.go.main.App(바인딩)와 window.runtime(이벤트)를 넣어 준다.
const api = () => window.go.main.App;
const $ = (sel) => document.querySelector(sel);
const $$ = (sel) => Array.from(document.querySelectorAll(sel));

const state = {
  config: null,
  snapshot: null,
  selected: new Set(),
  prevHost: null,
  timer: null,
};

function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}

function errText(e) {
  return typeof e === "string" ? e : e?.message || JSON.stringify(e);
}

function bytes(n) {
  if (!n) return "0";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return `${n.toFixed(1)}${u[i]}`;
}

// Mac WKWebView(Wails)는 confirm()을 띄우지 않고 false를 돌려준다. 화면 안 확인 창을 쓴다.
function ask(text, okLabel = "확인") {
  return new Promise((resolve) => {
    const box = $("#ask");
    $("#ask-text").textContent = text;
    $("#ask-ok").textContent = okLabel;
    box.hidden = false;
    const done = (v) => { box.hidden = true; $("#ask-ok").onclick = null; $("#ask-cancel").onclick = null; resolve(v); };
    $("#ask-ok").onclick = () => done(true);
    $("#ask-cancel").onclick = () => done(false);
    $("#ask-ok").focus();
  });
}

// ---- 탭 ----
$$("nav button").forEach((b) => b.addEventListener("click", () => {
  $$("nav button").forEach((x) => x.classList.toggle("active", x === b));
  $$(".tab").forEach((t) => t.classList.toggle("active", t.id === `tab-${b.dataset.tab}`));
  if (b.dataset.tab === "faults") $("#fault-count").textContent = state.selected.size;
}));

// ---- 분포 ----
function addMixRow(m = { model: "", hwVersion: "", region: "", factory: "", percent: 100 }) {
  const tr = document.createElement("tr");
  tr.innerHTML = `
    <td><input data-k="model" value="${esc(m.model)}"></td>
    <td><input data-k="hwVersion" value="${esc(m.hwVersion)}"></td>
    <td><input data-k="region" value="${esc(m.region)}"></td>
    <td><input data-k="factory" value="${esc(m.factory)}"></td>
    <td><input data-k="percent" type="number" min="1" max="100" value="${esc(m.percent)}"></td>
    <td><button type="button" class="danger">빼기</button></td>`;
  tr.querySelector("button").addEventListener("click", () => tr.remove());
  $("#mix tbody").appendChild(tr);
}
$("#mix-add").addEventListener("click", () => addMixRow({ model: "", hwVersion: "", region: "", factory: "", percent: 0 }));

// ---- 띄우기 값 ----
const numFields = ["count", "checkInInterval", "ratePerSecond", "durationMinutes", "memoryMb"];

function readSpec() {
  const f = $("#launch-form");
  const spec = {};
  for (const el of f.elements) {
    if (!el.name) continue;
    spec[el.name] = el.value.trim();
  }
  for (const k of numFields) spec[k] = parseInt(spec[k] || "0", 10);
  spec.cpus = parseFloat(spec.cpus || "0");
  spec.mix = $$("#mix tbody tr").map((tr) => {
    const m = {};
    tr.querySelectorAll("input").forEach((i) => { m[i.dataset.k] = i.value.trim(); });
    m.percent = parseInt(m.percent || "0", 10);
    return m;
  });
  return spec;
}

function writeSpec(spec) {
  const f = $("#launch-form");
  for (const el of f.elements) {
    if (el.name && spec[el.name] !== undefined && spec[el.name] !== null) el.value = spec[el.name];
  }
  $("#mix tbody").innerHTML = "";
  (spec.mix && spec.mix.length ? spec.mix : defaultMix()).forEach(addMixRow);
}

// 띄우기 기본값이다. agent 버전을 비우면 앱이 GHCR 최신 버전을 쓴다.
const DEFAULT_SPEC = {
  title: "LoadTest", count: 10, durationMinutes: 30, agentVersion: "",
  initialVersion: "1.0.0", checkInInterval: 30, ratePerSecond: 5, memoryMb: 64, cpus: 0.2,
  locationMode: "fixed", latitude: "", longitude: "", wanderRadiusKm: "", routeSpeedKmh: "",
};

function defaultMix() {
  const m = state.config?.defaultMix?.[0] || { model: "", hwVersion: "", region: "", factory: "" };
  return [{ ...m, percent: 100 }];
}

function resetSpec() { writeSpec({ ...DEFAULT_SPEC, mix: defaultMix() }); }
$("#launch-reset").addEventListener("click", resetSpec);

async function loadLaunchDefaults() {
  const last = await api().LastSpec().catch(() => null);
  if (last) writeSpec({ ...DEFAULT_SPEC, ...last });
  else resetSpec();
  api().LatestAgentVersion()
    .then((v) => { $("#agent-version").placeholder = `비우면 최신 (지금 ${v})`; })
    .catch(() => { $("#agent-version").placeholder = "비우면 최신 (GHCR 조회 실패, 직접 넣기)"; });
}

// ---- 프리셋 ----
async function loadPresets() {
  const presets = await api().ListPresets();
  const sel = $("#preset");
  sel.innerHTML = `<option value="">(새로)</option>` + presets.map((p) => `<option>${esc(p.name)}</option>`).join("");
  state.presets = Object.fromEntries(presets.map((p) => [p.name, p.spec]));
}
$("#preset-load").addEventListener("click", () => {
  const name = $("#preset").value;
  if (name && state.presets[name]) {
    writeSpec(state.presets[name]);
    $("#preset-name").value = name;
  }
});
$("#preset-save").addEventListener("click", async () => {
  const name = $("#preset-name").value.trim() || $("#preset").value;
  if (!name) return alertMsg("#launch-msg", "프리셋 이름을 넣는다");
  try {
    await api().SavePreset(name, readSpec());
    await loadPresets();
    $("#preset").value = name;
    alertMsg("#launch-msg", `프리셋 ${name} 저장`);
  } catch (e) { alertMsg("#launch-msg", errText(e), true); }
});
$("#preset-delete").addEventListener("click", async () => {
  const name = $("#preset").value;
  if (!name || !(await ask(`프리셋 ${name}을 지울까요?`, "지우기"))) return;
  await api().DeletePreset(name);
  await loadPresets();
});

function alertMsg(sel, text, isErr = false) {
  const el = $(sel);
  el.textContent = text;
  el.classList.toggle("error", isErr);
}

// ---- 띄우기 ----
$("#launch").addEventListener("click", async () => {
  const spec = readSpec();
  const ver = spec.agentVersion || "최신";
  if (!(await ask(`${spec.count}대를 초당 ${spec.ratePerSecond}대씩 띄울까요? (agent ${ver}, ${spec.durationMinutes ? spec.durationMinutes + "분 뒤 자동 멈춤" : "끝없음"})`, "띄우기"))) return;
  $("#launch").disabled = true;
  try {
    const batch = await api().Launch(spec);
    alertMsg("#launch-msg", `묶음 ${batch} 띄우는 중`);
  } catch (e) {
    alertMsg("#launch-msg", errText(e), true);
    $("#launch").disabled = false;
  }
});

window.runtime.EventsOn("launch:progress", (p) => {
  const pct = p.total ? Math.round((p.started + p.failed) * 100 / p.total) : 100;
  $("#launch-progress").innerHTML = `
    <div><b>${esc(p.batch)}</b> ${p.started + p.failed}/${p.total} (성공 ${p.started}, 실패 ${p.failed}) ${p.done ? "끝" : ""}</div>
    <progress max="100" value="${pct}"></progress>
    ${(p.errors || []).map((e) => `<div class="error">${esc(e)}</div>`).join("")}`;
  if (p.done) $("#launch").disabled = false;
});

// ---- 현황 ----
async function refresh() {
  if (state.refreshing) return;
  state.refreshing = true;
  try {
    const s = await api().Status();
    state.snapshot = s;
    $("#conn").textContent = `io 연결됨 ${new Date().toLocaleTimeString()}`;
    $("#conn").classList.remove("error");
    renderHost(s.host);
    renderBatches(s.batches || []);
    renderVehicles(s.vehicles || []);
    renderBatchOptions(s.batches || []);
    $("#vehicle-ids").innerHTML = (s.vehicles || []).map((v) => `<option value="${esc(v.id)}">`).join("");
  } catch (e) {
    $("#conn").textContent = `io 연결 실패: ${errText(e)}`;
    $("#conn").classList.add("error");
  } finally {
    state.refreshing = false;
  }
}

function renderHost(h) {
  let net = "";
  if (state.prevHost && h.time > state.prevHost.time) {
    const dt = h.time - state.prevHost.time;
    const rx = (h.netRxBytes - state.prevHost.netRxBytes) * 8 / dt / 1e6;
    const tx = (h.netTxBytes - state.prevHost.netTxBytes) * 8 / dt / 1e6;
    net = `수신 ${rx.toFixed(1)} Mbps / 송신 ${tx.toFixed(1)} Mbps`;
  }
  state.prevHost = h;
  const memUsed = h.memTotalBytes - h.memAvailBytes;
  $("#host").innerHTML = `
    <div class="card"><div class="k">CPU 부하(1분)</div><div class="v">${h.load1.toFixed(2)} / ${h.cpus}코어</div></div>
    <div class="card"><div class="k">메모리</div><div class="v">${bytes(memUsed)} / ${bytes(h.memTotalBytes)}</div></div>
    <div class="card"><div class="k">디스크(Docker)</div><div class="v">${bytes(h.diskUsedBytes)} / ${bytes(h.diskTotalBytes)}</div></div>
    <div class="card"><div class="k">네트워크</div><div class="v">${net || "-"}</div></div>
    <div class="card"><div class="k">차량</div><div class="v">${(state.snapshot.vehicles || []).length}대</div></div>`;
}

function kv(m) {
  const keys = Object.keys(m || {}).sort();
  return keys.length ? keys.map((k) => `${esc(k || "-")} ${m[k]}`).join(", ") : "-";
}

function renderBatches(batches) {
  $("#batches").innerHTML = batches.length ? `
    <table class="dense"><thead><tr>
      <th>묶음</th><th>차량</th><th>실행 중</th><th>상태</th><th>버전</th><th>성공</th><th>실패</th><th>실패 이유</th><th>재시작</th><th></th>
    </tr></thead><tbody>
    ${batches.map((b) => `<tr>
      <td><b>${esc(b.name)}</b></td><td>${b.total}</td><td>${b.running}</td>
      <td>${kv(b.byStatus)}</td><td>${kv(b.byVersion)}</td>
      <td>${b.succeeded}</td><td>${b.failed}</td><td>${kv(b.byFailure)}</td><td>${b.restarts}</td>
      <td class="actions" data-batch="${esc(b.name)}">
        <button data-act="stop">멈추기</button>
        <button data-act="start">켜기</button>
        <button data-act="report">결과 요약</button>
        <button data-act="delete" class="danger">지우기</button>
      </td></tr>`).join("")}
    </tbody></table>` : `<p class="muted">띄운 묶음이 없다</p>`;
  $$("#batches td.actions button").forEach((btn) => btn.addEventListener("click", () => batchAction(btn.closest("td").dataset.batch, btn.dataset.act)));
}

async function batchAction(batch, act) {
  try {
    if (act === "stop") await api().StopBatch(batch);
    if (act === "start") await api().StartBatch(batch);
    if (act === "delete") {
      if (!(await ask(`${batch}의 컨테이너와 상태를 지우고, 서버 DB에서도 차량을 지울까요? 되돌릴 수 없다.`, "지우기"))) return;
      const server = await api().DeleteBatch(batch);
      alertMsg("#status-msg", `${batch} 지움. ${server}`);
      refresh();
      return;
    }
    if (act === "report") {
      const path = await api().ExportReport(batch);
      alertMsg("#status-msg", `결과 저장: ${path}`);
      return;
    }
    alertMsg("#status-msg", `${batch} ${act} 완료`);
    refresh();
  } catch (e) { alertMsg("#status-msg", errText(e), true); }
}

function renderBatchOptions(batches) {
  for (const sel of ["#filter-batch", "#err-batch"]) {
    const el = $(sel);
    const cur = el.value;
    const first = sel === "#filter-batch" ? `<option value="">전체</option>` : "";
    el.innerHTML = first + batches.map((b) => `<option>${esc(b.name)}</option>`).join("");
    el.value = cur;
  }
}

function renderVehicles(vs) {
  const fb = $("#filter-batch").value;
  const fs = $("#filter-status").value;
  const ff = $("#filter-failed").checked;
  const rows = vs.filter((v) => (!fb || v.batch === fb) && (!fs || (v.status || "UNKNOWN") === fs) && (!ff || v.lastResult === "FAILED"));
  const ids = new Set(vs.map((v) => v.id));
  for (const id of state.selected) if (!ids.has(id)) state.selected.delete(id);
  // 1,000대가 넘으면 표가 무거워지므로 1,000줄까지만 그린다.
  const shown = rows.slice(0, 1000);
  $("#vehicles tbody").innerHTML = shown.map((v) => `<tr class="${v.lastResult === "FAILED" ? "failed" : ""}">
    <td><input type="checkbox" data-id="${esc(v.id)}" ${state.selected.has(v.id) ? "checked" : ""}></td>
    <td>${esc(v.id)}</td><td>${esc(v.container)}</td><td>${esc(v.status || "-")}</td>
    <td>${esc(v.currentVersion)}</td><td>${esc(v.targetVersion)}</td><td>${v.campaignId || ""}</td>
    <td>${esc(v.edgeId)}</td><td>${esc(v.lastResult)}</td><td>${esc(v.failureReason)}</td>
    <td>${v.restarts}</td><td>${esc(v.network)}</td></tr>`).join("") +
    (rows.length > shown.length ? `<tr><td colspan="12" class="muted">${rows.length - shown.length}대 더 있음 (거르기로 좁힌다)</td></tr>` : "");
  $$("#vehicles tbody input[type=checkbox]").forEach((c) => c.addEventListener("change", () => {
    if (c.checked) state.selected.add(c.dataset.id); else state.selected.delete(c.dataset.id);
    $("#fault-count").textContent = state.selected.size;
  }));
  state.visibleIds = shown.map((v) => v.id);
}

["#filter-batch", "#filter-status", "#filter-failed"].forEach((s) => $(s).addEventListener("change", () => state.snapshot && renderVehicles(state.snapshot.vehicles || [])));
$("#sel-all").addEventListener("change", (e) => {
  (state.visibleIds || []).forEach((id) => (e.target.checked ? state.selected.add(id) : state.selected.delete(id)));
  renderVehicles(state.snapshot?.vehicles || []);
  $("#fault-count").textContent = state.selected.size;
});

async function vehicleAction(action) {
  const ids = [...state.selected];
  if (!ids.length) return alertMsg("#status-msg", "차량을 고른다", true);
  if (action === "delete" && !(await ask(`${ids.length}대의 컨테이너를 지우고, 서버 DB에서도 지울까요? 되돌릴 수 없다.`, "지우기"))) return;
  try {
    const server = await api().VehicleAction(action, ids);
    alertMsg("#status-msg", `${ids.length}대 ${action} 완료${server ? ". " + server : ""}`);
    if (action === "delete") state.selected.clear();
    refresh();
  } catch (e) { alertMsg("#status-msg", errText(e), true); }
}
$("#sel-stop").addEventListener("click", () => vehicleAction("stop"));
$("#sel-start").addEventListener("click", () => vehicleAction("start"));
$("#sel-delete").addEventListener("click", () => vehicleAction("delete"));

// ---- 로그 ----
const LOG_MAX = 2000;
window.runtime.EventsOn("logs:line", (l) => {
  const out = $("#log-out");
  out.textContent += l.line + "\n";
  const lines = out.textContent.split("\n");
  if (lines.length > LOG_MAX) out.textContent = lines.slice(-LOG_MAX).join("\n");
  out.scrollTop = out.scrollHeight;
});
$("#log-follow").addEventListener("click", () => {
  const id = $("#log-vehicle").value.trim();
  if (!id) return;
  $("#log-out").textContent = "";
  api().FollowLogs(id);
});
$("#log-stop").addEventListener("click", () => api().StopLogs());
$("#log-clear").addEventListener("click", () => { $("#log-out").textContent = ""; });
$("#err-load").addEventListener("click", async () => {
  const batch = $("#err-batch").value;
  if (!batch) return;
  $("#err-out").textContent = "모으는 중…";
  try {
    const lines = await api().BatchErrors(batch, parseInt($("#err-since").value || "0", 10));
    $("#err-out").textContent = (lines || []).map((l) => `${l.vehicle}\t${l.line}`).join("\n") || "경고·오류 없음";
  } catch (e) { $("#err-out").textContent = errText(e); }
});

// ---- 장애 주입 ----
function faultIds() {
  const ids = [...state.selected];
  if (!ids.length) { $("#fault-out").textContent = "현황 탭에서 차량을 고른다"; return null; }
  return ids;
}
async function fault(label, fn) {
  const ids = faultIds();
  if (!ids) return;
  $("#fault-out").textContent = `${label}: ${ids.length}대 진행 중…`;
  try {
    const r = await fn(ids);
    $("#fault-out").textContent = r && r.ok !== undefined ? `${label}: 성공 ${r.ok}, 실패 ${r.failed}` : `${label}: 완료`;
  } catch (e) { $("#fault-out").textContent = `${label}: ${errText(e)}`; }
}
$("#netem-apply").addEventListener("click", () => fault("지연·손실", (ids) => api().InjectNetem(ids, {
  delayMs: parseInt($("#netem-delay").value || "0", 10),
  jitterMs: parseInt($("#netem-jitter").value || "0", 10),
  lossPercent: parseFloat($("#netem-loss").value || "0"),
})));
$("#netem-clear").addEventListener("click", () => fault("지연·손실 풀기", (ids) => api().ClearNetem(ids)));
$("#net-off").addEventListener("click", () => fault("네트워크 끊기", (ids) => api().Disconnect(ids)));
$("#net-on").addEventListener("click", () => fault("다시 붙이기", (ids) => api().Reconnect(ids)));
$("#kill").addEventListener("click", () => fault("강제 종료", (ids) => api().KillAndRestart(ids, parseInt($("#kill-after").value || "0", 10))));

// ---- 설정 ----
async function loadSettings() {
  const c = await api().GetConfig();
  state.config = c;
  const f = $("#settings-form");
  for (const el of f.elements) if (el.name) el.value = c[el.name] ?? "";
  const m = c.defaultMix?.[0] || {};
  $$("#default-mix input").forEach((i) => { i.value = m[i.dataset.k] ?? ""; });
  await showTokenState();
  await showAdminTokenState();
}
$("#settings-save").addEventListener("click", async () => {
  const c = { ...state.config };
  for (const el of $("#settings-form").elements) if (el.name) c[el.name] = el.value.trim();
  c.refreshSeconds = Math.max(30, parseInt(c.refreshSeconds || "30", 10));
  const m = { percent: 100 };
  $$("#default-mix input").forEach((i) => { m[i.dataset.k] = i.value.trim(); });
  c.defaultMix = [m];
  try {
    await api().SaveConfig(c);
    state.config = c;
    startTimer();
    alertMsg("#settings-msg", "저장했다");
  } catch (e) { alertMsg("#settings-msg", errText(e), true); }
});
$("#conn-check").addEventListener("click", async () => {
  alertMsg("#settings-msg", "확인 중…");
  try {
    const out = await api().CheckConnection();
    alertMsg("#settings-msg", `Docker ${out.trim().replace("\n", ", ")}`);
  } catch (e) { alertMsg("#settings-msg", errText(e), true); }
});
async function showTokenState(note = "") {
  const el = $("#token-state");
  try {
    const has = await api().HasGrafanaToken();
    el.textContent = has ? `저장됨${note}` : "없음 (Grafana 구간 표시를 건너뜀)";
    el.classList.toggle("ok", has);
    el.classList.remove("error");
  } catch (e) {
    el.textContent = `키체인 확인 실패: ${errText(e)}`;
    el.classList.add("error");
  }
}
async function showAdminTokenState(note = "") {
  const el = $("#admin-token-state");
  try {
    const has = await api().HasAdminToken();
    el.textContent = has ? `저장됨${note}` : "없음 (지우기 때 서버 차량은 남음)";
    el.classList.toggle("ok", has);
    el.classList.remove("error");
  } catch (e) {
    el.textContent = `키체인 확인 실패: ${errText(e)}`;
    el.classList.add("error");
  }
}
$("#admin-token-save").addEventListener("click", async () => {
  const t = $("#admin-token").value.trim();
  if (!t) return alertMsg("#admin-token-state", "토큰을 넣는다", true);
  try {
    await api().SetAdminToken(t);
    $("#admin-token").value = "";
    await showAdminTokenState(` (${new Date().toLocaleTimeString()}에 저장)`);
  } catch (e) { alertMsg("#admin-token-state", `키체인 저장 실패: ${errText(e)}`, true); }
});
$("#token-save").addEventListener("click", async () => {
  const t = $("#token").value.trim();
  if (!t) return alertMsg("#token-state", "토큰을 넣는다", true);
  try {
    await api().SetGrafanaToken(t);
    $("#token").value = "";
    await showTokenState(` (${new Date().toLocaleTimeString()}에 저장)`);
  } catch (e) { alertMsg("#token-state", `키체인 저장 실패: ${errText(e)}`, true); }
});

function startTimer() {
  if (state.timer) clearInterval(state.timer);
  const sec = Math.max(30, state.config?.refreshSeconds || 30);
  state.timer = setInterval(refresh, sec * 1000);
}

// ---- 시작 ----
(async () => {
  await loadSettings();
  await loadLaunchDefaults();
  await loadPresets();
  refresh();
  startTimer();
})();
