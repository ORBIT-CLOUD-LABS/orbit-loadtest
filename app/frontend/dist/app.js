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
    box.onkeydown = (e) => { if (e.key === "Escape") done(false); };
    box.onclick = (e) => { if (e.target === box) done(false); };
    $("#ask-ok").focus();
  });
}

// ---- 탭 ----
$$("nav button").forEach((b) => b.addEventListener("click", () => {
  $$("nav button").forEach((x) => x.classList.toggle("active", x === b));
  $$(".tab").forEach((t) => t.classList.toggle("active", t.id === `tab-${b.dataset.tab}`));
  $("#page-title").textContent = b.textContent.trim();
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
  tr.querySelector("button").addEventListener("click", () => { tr.remove(); updateLaunchHints(); });
  tr.querySelectorAll("input").forEach((i) => i.addEventListener("input", updateLaunchHints));
  $("#mix tbody").appendChild(tr);
  updateLaunchHints();
}

// 분포 비율 합과 띄우기 예상(걸리는 시간, 메모리)을 입력할 때마다 보여 준다.
function updateLaunchHints() {
  const sum = $$("#mix tbody input[data-k=percent]").reduce((a, i) => a + (parseInt(i.value || "0", 10) || 0), 0);
  const el = $("#mix-sum");
  if (el) {
    el.textContent = `합 ${sum}%`;
    el.className = `badge ${sum === 100 ? "ok" : "bad"}`;
  }
  const f = $("#launch-form");
  const count = parseInt(f.elements.count.value || "0", 10) || 0;
  const rate = parseInt(f.elements.ratePerSecond.value || "0", 10) || 0;
  const mem = parseInt(f.elements.memoryMb.value || "0", 10) || 0;
  const dur = parseInt(f.elements.durationMinutes.value || "0", 10) || 0;
  const secs = rate > 0 ? Math.ceil(count / rate) : 0;
  const t = secs >= 60 ? `${Math.floor(secs / 60)}분 ${secs % 60}초` : `${secs}초`;
  $("#launch-est").textContent = count > 0
    ? `${count.toLocaleString()}대 · 띄우는 데 약 ${t} · 메모리 상한 합 ${bytes(count * mem * 1024 * 1024)} · ${dur ? dur + "분 뒤 자동 멈춤" : "끝없음"}`
    : "";
}
$("#launch-form").addEventListener("input", updateLaunchHints);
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
  updateLaunchHints();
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
  try {
    await api().DeletePreset(name);
    await loadPresets();
    $("#preset-name").value = "";
    alertMsg("#launch-msg", `프리셋 ${name} 삭제`);
  } catch (e) { alertMsg("#launch-msg", errText(e), true); }
});

function alertMsg(sel, text, isErr = false) {
  const el = $(sel);
  el.textContent = text;
  el.classList.toggle("error", isErr);
  el.classList.toggle("note", !isErr && !!text);
}

// ---- 띄우기 ----
$("#launch").addEventListener("click", async () => {
  if (!$("#launch-form").reportValidity()) return;
  const spec = readSpec();
  const sum = spec.mix.reduce((a, m) => a + m.percent, 0);
  if (sum !== 100) return alertMsg("#launch-msg", `분포 비율 합이 ${sum}%다. 100으로 맞춘다`, true);
  const ver = spec.agentVersion || "최신";
  if (!(await ask(`${spec.count}대를 초당 ${spec.ratePerSecond}대씩 띄울까요? (agent ${ver}, ${spec.durationMinutes ? spec.durationMinutes + "분 뒤 자동 멈춤" : "끝없음"})`, "띄우기"))) return;
  $("#launch").disabled = true;
  try {
    const batch = await api().Launch(spec);
    alertMsg("#launch-msg", `묶음 ${batch} 띄우는 중. 진행은 아래, 차량은 현황에서 본다`);
  } catch (e) {
    alertMsg("#launch-msg", errText(e), true);
    $("#launch").disabled = false;
  }
});

window.runtime.EventsOn("launch:progress", (p) => {
  const pct = p.total ? Math.round((p.started + p.failed) * 100 / p.total) : 100;
  const errs = p.errors || [];
  const st = p.done ? (p.failed ? `<span class="badge warn">끝 · 실패 있음</span>` : `<span class="badge ok">끝</span>`) : `<span class="badge busy">띄우는 중</span>`;
  $("#launch-progress").innerHTML = `
    <div class="progress-head"><b>${esc(p.batch)}</b> ${st}
      <span class="sub">${(p.started + p.failed).toLocaleString()} / ${p.total.toLocaleString()} · 성공 ${p.started.toLocaleString()} · 실패 ${p.failed.toLocaleString()}</span></div>
    <div class="meter big"><i style="width:${pct}%"></i></div>
    ${errs.length ? `<details class="errs"><summary>오류 ${errs.length}건</summary>${errs.slice(-50).map((e) => `<div class="error">${esc(e)}</div>`).join("")}</details>` : ""}`;
  if (p.done) $("#launch").disabled = false;
});

// ---- 현황 ----
async function refresh() {
  if (state.refreshing) return;
  state.refreshing = true;
  $("#refresh-now").disabled = true;
  try {
    const s = await api().Status();
    state.snapshot = s;
    $("#conn").textContent = `io 연결됨 · ${new Date().toLocaleTimeString()} 갱신`;
    $("#conn").title = "";
    $("#conn").classList.remove("error");
    $("#conn").classList.add("ok");
    renderHost(s.host);
    renderBatches(s.batches || []);
    renderVehicles(s.vehicles || []);
    renderBatchOptions(s.batches || []);
    $("#vehicle-ids").innerHTML = (s.vehicles || []).map((v) => `<option value="${esc(v.id)}">`).join("");
  } catch (e) {
    $("#conn").textContent = `io 연결 실패: ${errText(e)}`;
    $("#conn").title = errText(e);
    $("#conn").classList.remove("ok");
    $("#conn").classList.add("error");
  } finally {
    state.refreshing = false;
    $("#refresh-now").disabled = false;
  }
}

// NIC_MBPS는 io 물리 NIC 속도다(1 Gbps). 네트워크 게이지의 100% 기준이다.
const NIC_MBPS = 1000;

// meter는 값 카드에 사용률 막대를 붙인다. 70% 이상은 주의, 90% 이상은 위험으로
// 색과 글자를 함께 바꾼다(색만으로 구분하지 않음).
function meter(label, pct, text) {
  const p = Math.max(0, Math.min(100, pct || 0));
  const level = p >= 90 ? "crit" : p >= 70 ? "warn" : "ok";
  const tag = level === "crit" ? `<span class="lvl crit">▲ 위험</span>` : level === "warn" ? `<span class="lvl warn">▲ 주의</span>` : "";
  return `<div class="card meter-card lv-${level}" title="${esc(label)} ${p.toFixed(0)}%">
    <div class="k">${esc(label)} ${tag}</div>
    <div class="v"><span class="pct">${p.toFixed(0)}%</span> <span class="sub">${text}</span></div>
    <div class="meter" role="meter" aria-label="${esc(label)}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${p.toFixed(0)}"><i style="width:${p}%"></i></div>
  </div>`;
}

function renderHost(h) {
  let rx = null, tx = null;
  if (state.prevHost && h.time > state.prevHost.time) {
    const dt = h.time - state.prevHost.time;
    rx = (h.netRxBytes - state.prevHost.netRxBytes) * 8 / dt / 1e6;
    tx = (h.netTxBytes - state.prevHost.netTxBytes) * 8 / dt / 1e6;
  }
  state.prevHost = h;
  const memUsed = h.memTotalBytes - h.memAvailBytes;
  const pct = (a, b) => (b > 0 ? (a * 100) / b : 0);
  const net = rx === null
    ? `<div class="card"><div class="k">네트워크</div><div class="v">-</div><div class="sub">다음 갱신 때 계산</div></div>`
    : meter("네트워크(1Gbps 기준)", pct(Math.max(rx, tx), NIC_MBPS), `수신 ${rx.toFixed(1)} / 송신 ${tx.toFixed(1)} Mbps`);
  $("#host").innerHTML = `
    ${meter("CPU 부하(1분)", pct(h.load1, h.cpus), `${h.load1.toFixed(2)} / ${h.cpus}코어`)}
    ${meter("메모리", pct(memUsed, h.memTotalBytes), `${bytes(memUsed)} / ${bytes(h.memTotalBytes)}`)}
    ${meter("디스크(Docker)", pct(h.diskUsedBytes, h.diskTotalBytes), `${bytes(h.diskUsedBytes)} / ${bytes(h.diskTotalBytes)}`)}
    ${net}
    ${vehicleCard(state.snapshot.vehicles || [])}`;
}

function vehicleCard(vs) {
  const running = vs.filter((v) => v.container === "running").length;
  return `<div class="card"><div class="k">차량 (실행 중 / 전체)</div>
    <div class="v">${running.toLocaleString()} <span class="sub">/ ${vs.length.toLocaleString()}대</span></div>
    <div class="meter"><i style="width:${vs.length ? (running * 100) / vs.length : 0}%"></i></div></div>`;
}

function kv(m) {
  const keys = Object.keys(m || {}).sort();
  return keys.length ? keys.map((k) => `${esc(k || "-")} ${m[k]}`).join(", ") : "-";
}

// 상태·결과·컨테이너 값을 색과 글자를 함께 쓰는 배지로 바꾼다.
const STATUS_CLASS = { IDLE: "", DOWNLOADING: "busy", INSTALLING: "busy", UNKNOWN: "warn" };
const RESULT_CLASS = { SUCCEEDED: "ok", FAILED: "bad" };
function badge(text, cls = "") { return text ? `<span class="badge ${cls}">${esc(text)}</span>` : `<span class="muted">-</span>`; }
function containerBadge(c) { return badge(c || "없음", c === "running" ? "ok" : c === "exited" || c === "dead" ? "bad" : "warn"); }

function countBadges(m, classOf) {
  const keys = Object.keys(m || {}).sort();
  return keys.length ? keys.map((k) => `<span class="badge ${classOf ? classOf(k) : ""}">${esc(k || "-")} ${m[k].toLocaleString()}</span>`).join(" ") : `<span class="muted">-</span>`;
}

function renderBatches(batches) {
  if (!batches.length) {
    $("#batches").innerHTML = `<div class="empty">띄운 묶음이 없다. 띄우기 탭에서 시작한다.</div>`;
    return;
  }
  $("#batches").innerHTML = batches.map((b) => {
    const done = b.succeeded + b.failed;
    const sp = b.total ? (b.succeeded * 100) / b.total : 0;
    const fp = b.total ? (b.failed * 100) / b.total : 0;
    return `<article class="batch">
      <header>
        <b>${esc(b.name)}</b>
        ${badge(`실행 ${b.running.toLocaleString()}/${b.total.toLocaleString()}`, b.running === b.total ? "ok" : "warn")}
        ${b.restarts ? badge(`재시작 ${b.restarts}`, "warn") : ""}
        <span class="actions" data-batch="${esc(b.name)}">
          <button data-act="stop">멈추기</button>
          <button data-act="start">켜기</button>
          <button data-act="report">결과 요약</button>
          <button data-act="delete" class="danger">지우기</button>
        </span>
      </header>
      <div class="split" role="img" aria-label="성공 ${b.succeeded}, 실패 ${b.failed}, 전체 ${b.total}">
        <i class="s" style="width:${sp}%"></i><i class="f" style="width:${fp}%"></i>
      </div>
      <dl>
        <div><dt>업데이트 결과</dt><dd>성공 <b>${b.succeeded.toLocaleString()}</b> · 실패 <b class="${b.failed ? "error" : ""}">${b.failed.toLocaleString()}</b> · 결과 없음 ${(b.total - done).toLocaleString()}</dd></div>
        <div><dt>상태</dt><dd>${countBadges(b.byStatus, (k) => STATUS_CLASS[k] ?? "")}</dd></div>
        <div><dt>버전</dt><dd>${countBadges(b.byVersion)}</dd></div>
        ${b.failed ? `<div><dt>실패 이유</dt><dd>${countBadges(b.byFailure, () => "bad")}</dd></div>` : ""}
      </dl>
    </article>`;
  }).join("");
  $$("#batches .actions button").forEach((btn) => btn.addEventListener("click", () => batchAction(btn.closest(".actions").dataset.batch, btn.dataset.act, btn)));
}

async function batchAction(batch, act, btn) {
  if (act === "stop" && !(await ask(`${batch}의 컨테이너를 모두 멈출까요? 상태와 받은 펌웨어는 남는다.`, "멈추기"))) return;
  if (btn) btn.disabled = true;
  alertMsg("#status-msg", `${batch} 처리 중…`);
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
    alertMsg("#status-msg", `${batch} ${act === "stop" ? "멈춤" : "켬"}`);
    refresh();
  } catch (e) { alertMsg("#status-msg", errText(e), true); } finally { if (btn) btn.disabled = false; }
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
    <td class="mono">${esc(v.id)}</td><td>${containerBadge(v.container)}</td><td>${badge(v.status || "UNKNOWN", STATUS_CLASS[v.status || "UNKNOWN"] ?? "")}</td>
    <td>${esc(v.currentVersion)}</td><td>${esc(v.targetVersion)}</td><td>${v.campaignId || ""}</td>
    <td>${esc(v.edgeId)}</td><td>${v.lastResult ? badge(v.lastResult, RESULT_CLASS[v.lastResult] ?? "") : ""}</td><td class="reason" title="${esc(v.failureReason)}">${esc(v.failureReason)}</td>
    <td class="${v.restarts ? "error" : ""}">${v.restarts}</td><td>${v.network ? badge(v.network, "warn") : ""}</td></tr>`).join("") +
    (rows.length > shown.length ? `<tr><td colspan="12" class="muted">${(rows.length - shown.length).toLocaleString()}대 더 있음 (거르기로 좁힌다)</td></tr>` : "") +
    (!rows.length ? `<tr><td colspan="12" class="empty">${vs.length ? "거르기에 맞는 차량이 없다" : "차량이 없다"}</td></tr>` : "");
  state.counts = { shown: rows.length, total: vs.length };
  $$("#vehicles tbody input[type=checkbox]").forEach((c) => c.addEventListener("change", () => {
    if (c.checked) state.selected.add(c.dataset.id); else state.selected.delete(c.dataset.id);
    updateSelection();
  }));
  state.visibleIds = shown.map((v) => v.id);
  updateSelection();
}

["#filter-batch", "#filter-status", "#filter-failed"].forEach((s) => $(s).addEventListener("change", () => state.snapshot && renderVehicles(state.snapshot.vehicles || [])));
$("#sel-all").addEventListener("change", (e) => {
  (state.visibleIds || []).forEach((id) => (e.target.checked ? state.selected.add(id) : state.selected.delete(id)));
  renderVehicles(state.snapshot?.vehicles || []);
  updateSelection();
});

// 고른 차량 수를 현황 줄, 장애 주입 탭, 버튼 상태에 맞춘다.
function updateSelection() {
  const n = state.selected.size;
  $("#fault-count").textContent = n.toLocaleString();
  const shown = state.visibleIds || [];
  $("#sel-all").checked = shown.length > 0 && shown.every((id) => state.selected.has(id));
  const c = state.counts || { shown: 0, total: 0 };
  $("#vehicle-count").textContent = `표시 ${c.shown.toLocaleString()} / 전체 ${c.total.toLocaleString()} · 고름 ${n.toLocaleString()}`;
  ["#sel-stop", "#sel-start", "#sel-delete"].forEach((s) => { $(s).disabled = n === 0; });
  $$("#tab-faults fieldset button").forEach((b) => { b.disabled = n === 0; });
  $("#fault-none").hidden = n > 0;
}

async function vehicleAction(action) {
  const ids = [...state.selected];
  if (!ids.length) return alertMsg("#status-msg", "차량을 고른다", true);
  if (action === "delete" && !(await ask(`${ids.length}대의 컨테이너를 지우고, 서버 DB에서도 지울까요? 되돌릴 수 없다.`, "지우기"))) return;
  try {
    const server = await api().VehicleAction(action, ids);
    alertMsg("#status-msg", `${ids.length}대 ${action} 완료${server ? ". " + server : ""}`);
    if (action === "delete") { state.selected.clear(); updateSelection(); }
    refresh();
  } catch (e) { alertMsg("#status-msg", errText(e), true); }
}
$("#sel-stop").addEventListener("click", () => vehicleAction("stop"));
$("#sel-start").addEventListener("click", () => vehicleAction("start"));
$("#sel-delete").addEventListener("click", () => vehicleAction("delete"));

// ---- 로그 ----
// 줄마다 전체 글을 나누면 로그가 빠를 때 화면이 멈춘다. 줄 수를 세다가 넘으면 한 번에 자른다.
const LOG_MAX = 2000;
let logLines = 0;
window.runtime.EventsOn("logs:line", (l) => {
  const out = $("#log-out");
  const atBottom = out.scrollHeight - out.scrollTop - out.clientHeight < 40;
  out.append(l.line + "\n");
  if (++logLines > LOG_MAX * 1.2) {
    out.textContent = out.textContent.split("\n").slice(-LOG_MAX - 1).join("\n");
    logLines = LOG_MAX;
  }
  if (atBottom) out.scrollTop = out.scrollHeight;
});
$("#log-follow").addEventListener("click", () => {
  const id = $("#log-vehicle").value.trim();
  if (!id) return;
  $("#log-out").textContent = "";
  logLines = 0;
  $("#log-state").textContent = `${id} 따라 보는 중`;
  $("#log-state").className = "badge busy";
  api().FollowLogs(id).catch((e) => { $("#log-out").textContent = errText(e); });
});
$("#log-stop").addEventListener("click", () => {
  api().StopLogs();
  $("#log-state").textContent = "멈춤";
  $("#log-state").className = "badge";
});
$("#log-clear").addEventListener("click", () => { $("#log-out").textContent = ""; logLines = 0; });
$("#log-vehicle").addEventListener("keydown", (e) => { if (e.key === "Enter") $("#log-follow").click(); });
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
  if (!ids.length) { $("#fault-out").textContent = "현황 탭에서 차량을 먼저 고른다"; return null; }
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

// ---- 앱 업데이트 ----
// 시작할 때와 6시간마다 GitHub Release의 최신 버전을 보고, 새 버전이 있으면
// 사이드바에 업데이트 버튼을 띄운다. 누르면 dmg를 받아 앱을 바꾸고 다시 연다.
async function checkUpdate(manual = false) {
  const ver = $("#version-check");
  const btn = $("#update-btn");
  if (manual) ver.textContent = "확인 중…";
  try {
    const u = await api().CheckUpdate();
    ver.textContent = `v${u.current}${u.available ? "" : " · 최신"}`;
    ver.title = `최신 v${u.latest}. 눌러서 다시 확인`;
    btn.hidden = !u.available;
    btn.textContent = `업데이트 v${u.latest}`;
    btn.dataset.latest = u.latest;
    btn.dataset.current = u.current;
  } catch (e) {
    ver.textContent = `v${await api().AppVersion().catch(() => "-")} · 확인 실패`;
    ver.title = errText(e);
  }
}
$("#version-check").addEventListener("click", () => checkUpdate(true));
$("#update-btn").addEventListener("click", async () => {
  const btn = $("#update-btn");
  const { latest, current } = btn.dataset;
  if (!(await ask(`v${current} → v${latest}로 업데이트할까요? 새 버전을 받아 바꾸고 앱을 다시 엽니다. 띄운 차량은 io에서 계속 돈다.`, "업데이트"))) return;
  btn.disabled = true;
  btn.textContent = "받는 중…";
  try {
    await api().InstallUpdate();
    btn.textContent = "다시 여는 중…";
  } catch (e) {
    btn.disabled = false;
    btn.textContent = `업데이트 v${latest}`;
    await ask(`업데이트 실패: ${errText(e)}`, "닫기");
  }
});
setInterval(checkUpdate, 6 * 60 * 60 * 1000);

$("#refresh-now").addEventListener("click", refresh);
$("#go-status").addEventListener("click", () => $('nav button[data-tab="status"]').click());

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
  checkUpdate();
})();
