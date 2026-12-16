// 캠페인 탭의 시나리오 만들기·실행 화면. app.js의 $, esc, api, ask, toast, state를 쓴다.
// 시나리오는 .scenario 파일 하나이고, 여러 파일을 탭처럼 열어 두고 고친다.

const camp = {
  files: [], // { path, name, s, dirty }
  cur: 0,
  check: null,
  checking: false,
  run: null, // 화면에 보이는 실행 상태: 이 앱 것(ScenarioState) 또는 다른 앱이 io에 올린 것
  local: null, // 이 앱의 실행 상태
  shared: null, // io에 올라온 진행 {owner, state, ageSeconds}
  owner: "", // 이 앱 이름(계정@컴퓨터)
  readonly: null, // 다른 앱 진행을 보는 중이면 그 진행
  server: null, // 실행 서버 모드의 화면 {enabled, version, error, jobs, current: {job, state}}
  serverJob: null, // 화면에 그리는 실행 서버 작업(누가 시작했는지, 조작할 작업 ID)
  faultOpts: null, // 시나리오 장애에 고를 수 있는 인프라 장애 종류·대상 {kinds, targets}
};

// serverMode면 시나리오 실행·조작을 io 실행 서버에 맡긴다(설정 '실행 서버 사용').
const serverMode = () => !!state.config?.useRunServer;

const curFile = () => camp.files[camp.cur];

function minutesText(m) {
  if (m == null || !isFinite(m) || m < 0) return "-";
  if (m < 1) return "1분 안";
  if (m < 60) return `${Math.round(m)}분`;
  return `${Math.floor(m / 60)}시간 ${Math.round(m % 60)}분`;
}

function clock(t) {
  if (!t || t.startsWith("0001")) return "";
  const d = new Date(t);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

// ---- 만들기 ----

function ioModelCounts() {
  const out = {};
  for (const v of state.snapshot?.vehicles || []) if (v.model) out[v.model] = (out[v.model] || 0) + 1;
  return out;
}

const PIN_CATS = ["POINT", "SERVER", "CDN", "AWS", "AGENT", "NETWORK"];

// ---- 시나리오 장애 ----
// 장애 항목은 상시 시험 목록의 장애 항목(catalog.Step)과 같은 형식이다. 화면은 값 하나만 받으므로 범위의
// min과 max를 같게 둔다. 종류·대상은 장애 주입의 인프라 카드와 같은 목록(InfraFaultOptions)이다.

// 장애 종류는 앱에 들어 있는 목록이라 한 번만 읽는다. 읽지 못하면 다시 읽지 않고 이유를 보인다.
let faultOptsLoading = false;
let faultOptsError = "";
async function loadFaultOpts() {
  if (camp.faultOpts || faultOptsLoading || faultOptsError) return;
  faultOptsLoading = true;
  try { camp.faultOpts = await api().InfraFaultOptions(); } catch (e) { faultOptsError = errText(e); }
  faultOptsLoading = false;
  renderEdit();
}

// faultList는 path("0"·"1"… 단계 번호, "steady" 유지 구간)의 장애 목록이다. 없으면 만든다.
function faultList(s, path) {
  return path === "steady" ? (s.steady.faults ||= []) : (s.phases[+path].faults ||= []);
}

const faultKind = (id) => camp.faultOpts?.kinds.find((k) => k.id === id);
const faultTargets = (kind) => (camp.faultOpts?.targets || []).filter((t) => kind && t.class === kind.targets);
const one = (v) => ({ min: v, max: v });
// FAULT_RECOVERY_GAP_MIN은 장애끼리 비워 둘 복구 여유(분)다. Go의 scenario.faultRecoveryGap과 같게 둔다.
const FAULT_RECOVERY_GAP_MIN = 1;

// setFaultKind는 종류를 바꾸고, 대상·길이·복구 짝을 그 종류에 맞춘다.
function setFaultKind(f, id) {
  const k = faultKind(id);
  if (!k) return;
  f.part = k.id;
  f.recovery = k.recovery;
  f.maxTargets = 1;
  if (!faultTargets(k).some((t) => t.name === f.targets?.[0])) f.targets = [faultTargets(k)[0]?.name || ""];
  if (k.timed) f.values = { durationSec: one(f.values?.durationSec?.min || 60) };
  else delete f.values;
}

function newFault(afterMinutes) {
  const f = { at: { from: "start", ...one(afterMinutes) } };
  setFaultKind(f, camp.faultOpts?.kinds[0]?.id);
  return f;
}

function faultsHTML(path, list, base) {
  if (faultOptsError) return `<p class="muted small">장애 종류를 읽지 못했습니다: ${esc(faultOptsError)}</p>`;
  if (!camp.faultOpts) { loadFaultOpts(); return '<p class="muted small">장애 종류를 읽는 중</p>'; }
  const rows = (list || []).map((f, j) => {
    const k = faultKind(f.part);
    const attr = `data-fault="${path}" data-j="${j}"`;
    return `<div class="rem-row fault-row">
      <label class="inline">${base} <input type="number" min="0" ${attr} data-f="at" value="${f.at?.min ?? 0}"> 분</label>
      <select ${attr} data-f="part" aria-label="장애 종류">${camp.faultOpts.kinds.map((x) => `<option value="${esc(x.id)}" ${x.id === f.part ? "selected" : ""}>${esc(x.name)}</option>`).join("")}</select>
      <select ${attr} data-f="target" aria-label="장애 대상">${faultTargets(k).map((t) => `<option ${t.name === f.targets?.[0] ? "selected" : ""}>${esc(t.name)}</option>`).join("")}</select>
      ${k?.timed ? `<label class="inline"><input type="number" min="1" max="3600" ${attr} data-f="dur" value="${f.values?.durationSec?.min ?? 0}"> 초</label>` : '<span class="muted small">길이 없음</span>'}
      <button type="button" class="mini-btn" data-act="del-fault" data-path="${path}" data-j="${j}" aria-label="장애 지우기">×</button>
    </div>`;
  }).join("");
  return `${rows}<button type="button" class="link" data-act="add-fault" data-path="${path}">+ 장애 추가</button>`;
}

// onFaultInput은 장애 줄의 입력을 장애 항목에 넣는다. 종류를 바꾸면 대상 목록이 바뀌므로 다시 그린다.
function onFaultInput(el) {
  const f = faultList(curFile().s, el.dataset.fault)[+el.dataset.j];
  const v = el.type === "number" ? parseInt(el.value || "0", 10) || 0 : el.value;
  switch (el.dataset.f) {
    case "at": f.at = { from: "start", ...one(v) }; break;
    case "part": setFaultKind(f, v); break;
    case "target": f.targets = [v]; break;
    case "dur": f.values = { durationSec: one(v) }; break;
  }
  markDirty();
  if (el.dataset.f === "part") renderEdit();
}

const FAULT_NOTE = "인프라 장애만 넣고, 길이가 지나면 복구 짝으로 되돌립니다(실행 서버면 서버가, 앱 직접 실행이면 앱이). 한 번에 하나만 넣고 앞 장애가 안 풀렸으면 건너뛰어 실행 기록에 남깁니다";

function phaseHTML(p, i) {
  const first = i === 0;
  const mode = p.start?.mode || "after";
  const rems = (p.reminders || []).map((r, j) => `
    <div class="rem-row">
      <label class="inline">시작 후 <input type="number" min="0" data-k="phases.${i}.reminders.${j}.afterMinutes" value="${r.afterMinutes ?? 0}"> 분</label>
      ${first ? "" : `<select data-k="phases.${i}.reminders.${j}.when" aria-label="알림 조건" title="앞 단계 완료 뒤: 시간이 지나도 앞 단계가 끝날 때까지 미룹니다. 시간만: 앞 단계가 안 끝났으면 진행률을 붙여 띄웁니다">
        <option value="" ${r.when !== "prevDone" ? "selected" : ""}>시간만</option>
        <option value="prevDone" ${r.when === "prevDone" ? "selected" : ""}>앞 단계 완료 뒤</option>
      </select>`}
      <input data-k="phases.${i}.reminders.${j}.text" value="${esc(r.text)}" placeholder="예: 서버 파드 수 확인 후 Edge 캐시 비우기">
      <button type="button" class="mini-btn" data-act="del-rem" data-i="${i}" data-j="${j}" aria-label="알림 지우기">×</button>
    </div>`).join("");
  const pins = (p.pins || []).map((pin, j) => `
    <div class="rem-row pin-row">
      <select data-k="phases.${i}.pins.${j}.at" aria-label="핀 찍는 때">
        <option value="start" ${pin.at !== "done" ? "selected" : ""}>시작 후</option>
        <option value="done" ${pin.at === "done" ? "selected" : ""}>단계 끝날 때</option>
      </select>
      ${pin.at === "done" ? "" : `<label class="inline"><input type="number" min="0" data-k="phases.${i}.pins.${j}.afterMinutes" value="${pin.afterMinutes ?? 0}"> 분</label>`}
      <select data-k="phases.${i}.pins.${j}.category" aria-label="핀 분류">${PIN_CATS.map((c) => `<option ${c === pin.category ? "selected" : ""}>${c}</option>`).join("")}</select>
      <input data-k="phases.${i}.pins.${j}.text" value="${esc(pin.text)}" placeholder="예: 1단계 캠페인 시작, Edge 캐시 확인">
      <button type="button" class="mini-btn" data-act="del-pin" data-i="${i}" data-j="${j}" aria-label="핀 지우기">×</button>
    </div>`).join("");
  const startRule = first
    ? `<p class="muted small">실행 후 ${camp.files.length ? curFile().s.startDelayMinutes : 0}분 뒤 캠페인 시작</p>`
    : `<div class="seg" data-seg="phases.${i}.start.mode">
         <button type="button" data-v="after" class="${mode === "after" ? "on" : ""}">앞 단계 끝난 뒤</button>
         <button type="button" data-v="overlap" class="${mode === "overlap" ? "on" : ""}">진행 중에 겹쳐</button>
       </div>
       ${mode === "overlap" ? `<label class="inline">앞 단계 <input type="number" min="1" max="99" data-k="phases.${i}.start.overlapPercent" value="${p.start.overlapPercent || 50}"> % 진행 때</label>` : ""}
       <label class="inline" title="시나리오 대상 차량 가운데 다운로드·설치 중인 차량이 이 수 이하일 때만 시작합니다. 0이면 하나도 없어야 합니다">받는 중 차량 <input type="number" min="0" data-k="phases.${i}.start.maxUpdating" value="${p.start?.maxUpdating || 0}"> 대 이하</label>
       ${mode === "overlap" && !p.start?.maxUpdating ? '<p class="muted small">받는 중 차량 기준이 0이면 대상 차량이 모두 받기를 마칠 때까지 기다려 겹치지 않습니다. 겹쳐 시작하려면 허용할 대수를 넣습니다</p>' : ""}`;
  return `<div class="phase" data-i="${i}">
    <div class="phase-num">${i + 1}</div>
    <div class="phase-body">
      <div class="phase-top">
        <label>버전 <input data-k="phases.${i}.version" value="${esc(p.version)}" placeholder="예: 1.1.0"></label>
        <label class="grow">메모 <input data-k="phases.${i}.note" value="${esc(p.note)}" placeholder="예: 첫 배포"></label>
        ${camp.files.length && curFile().s.phases.length > 1 ? `<button type="button" class="mini-btn" data-act="del-phase" data-i="${i}">단계 지우기</button>` : ""}
      </div>
      <div class="field-label">시작</div>
      <div class="row">${startRule}</div>
      ${first ? "" : `<div class="list-row static">
        <span><b>확인 후 시작</b><small>조건이 맞아도 '다음 단계 시작'을 눌러야 시작합니다</small></span>
        <label class="switch"><input type="checkbox" data-k="phases.${i}.start.confirm" ${p.start?.confirm ? "checked" : ""}><i></i></label>
      </div>`}
      <div class="field-label">손 작업 알림 <span class="muted">· 앱은 알림만 띄웁니다</span></div>
      ${rems}
      <button type="button" class="link" data-act="add-rem" data-i="${i}">+ 알림 추가</button>
      <div class="field-label">Grafana 핀 <span class="muted">· 정한 때에 자동으로 찍고, 글 앞에 '${i + 1}단계 버전'이 붙습니다</span></div>
      ${pins}
      <button type="button" class="link" data-act="add-pin" data-i="${i}">+ 핀 추가</button>
      <div class="field-label" title="${FAULT_NOTE}">장애 <span class="muted">· 이 단계 캠페인 시작 기준, 한 번에 하나만</span></div>
      ${faultsHTML(String(i), p.faults, "시작 후")}
    </div>
  </div>`;
}

// STEADY_DEFAULT는 일정 부하로 바꿀 때 채우는 기준 시험 값이다(120초 간격, 올리기 10분, 유지 60분, 내리기 10분).
const STEADY_DEFAULT = { intervalSeconds: 120, rampUpMinutes: 10, holdMinutes: 60, rampDownMinutes: 10 };

const isSteady = (s) => s?.kind === "steady";

const steadyPlanText = (c) => `캠페인 ${c.campaigns.toLocaleString()}개 예정 · 차종마다 버전 ${c.versionsNeeded}개 필요`;

function steadyCardHTML(s) {
  const st = s.steady || {};
  const c = camp.check;
  const plan = c ? steadyPlanText(c) : "";
  return `<div class="card">
    <div class="card-head"><h3>일정 부하</h3><span class="badge">묶음 ${(s.models || []).length}개</span></div>
    <p class="muted small">차종 하나가 묶음 하나입니다. 간격마다 다음 묶음에 그 묶음의 다음 버전 캠페인을 시작합니다. 올리기 구간은 간격 2배에서 정한 값까지 줄이고, 내리기 구간은 새 캠페인 없이 남은 다운로드를 기다립니다. 구간마다 시작·끝 핀을 남깁니다.</p>
    <div class="grid">
      <label>간격 (초) <input type="number" min="1" data-k="steady.intervalSeconds" value="${st.intervalSeconds ?? 0}"></label>
      <label>올리기 (분) <input type="number" min="0" data-k="steady.rampUpMinutes" value="${st.rampUpMinutes ?? 0}"></label>
      <label>유지 (분) <input type="number" min="1" data-k="steady.holdMinutes" value="${st.holdMinutes ?? 0}"></label>
      <label>내리기 (분) <input type="number" min="0" data-k="steady.rampDownMinutes" value="${st.rampDownMinutes ?? 0}"></label>
    </div>
    <label class="grow">버전 목록 <span class="muted">· 묶음마다 차례로 씀, 쉼표로 나눔</span>
      <input data-k="steady.versions" data-list="1" value="${esc((st.versions || []).join(", "))}" placeholder="예: 1.1.0, 1.2.0, 1.3.0"></label>
    <p class="muted small" id="steady-plan">${plan}</p>
    <div class="field-label" title="${FAULT_NOTE}">장애 <span class="muted">· 유지 구간 시작 기준(예: 유지 20 · 35 · 50분), 한 번에 하나만</span></div>
    ${faultsHTML("steady", st.faults, "유지 시작 후")}
  </div>`;
}

function renderEdit() {
  const el = $("#camp-edit");
  const tabs = camp.files.map((f, i) => `
    <button type="button" class="file-tab ${i === camp.cur ? "on" : ""}" data-act="tab" data-i="${i}" title="${esc(f.path || "저장 안 됨")}">
      ${esc(f.name)}${f.dirty ? ' <i class="dot" aria-label="저장 안 됨"></i>' : ""}
      <span class="x" data-act="close" data-i="${i}" aria-label="닫기">×</span>
    </button>`).join("");
  const bar = `<div class="file-bar">
    <div class="file-tabs">${tabs}</div><span class="spacer"></span>
    <button type="button" class="mini-btn" data-act="new">새로 만들기</button>
    <button type="button" class="mini-btn" data-act="open">불러오기(.scenario)</button>
    <button type="button" class="mini-btn" data-act="save-as" ${camp.files.length ? "" : "disabled"}>다른 이름으로 저장</button>
    <button type="button" class="mini-btn primary" data-act="save" ${camp.files.length ? "" : "disabled"}>저장</button>
  </div>`;
  if (!camp.files.length) {
    el.innerHTML = `${bar}<div class="card empty-card"><h3>열린 시나리오 없음</h3>
      <p class="muted">단계별로 버전을 올리는 배포를 .scenario 파일 하나로 만듭니다. 여러 파일을 한 번에 열 수 있습니다.</p>
      <div class="row"><button type="button" class="primary" data-act="new">새로 만들기</button><button type="button" data-act="open">불러오기(.scenario)</button></div></div>`;
    return;
  }
  const s = curFile().s;
  const counts = ioModelCounts();
  const chosen = new Set((s.models || []).map((m) => m.model));
  const allModels = [...new Set([...Object.keys(counts), ...chosen])].sort();
  const chips = allModels.map((m) => `<button type="button" class="chip-check ${chosen.has(m) ? "on" : ""}" data-act="model" data-m="${esc(m)}">${esc(m)} <span class="muted">${counts[m] || 0}대</span></button>`).join("")
    || `<span class="muted small">io에 차량이 없습니다. 차종 이름을 아래에 입력합니다.</span>`;
  const ap = s.autoPause || {};
  el.innerHTML = `${bar}
  <div class="cols">
    <div class="col-main">
      <div class="card">
        <div class="card-head"><h3>기본</h3></div>
        <div class="grid">
          <label>시나리오 이름 <input data-k="title" value="${esc(s.title)}" placeholder="예: 1208 단계별 배포"></label>
          <label>시작 버전 <input data-k="baseVersion" value="${esc(s.baseVersion)}" placeholder="예: 1.0.0"></label>
          <label>캠페인 이름 규칙 <input data-k="namePattern" value="${esc(s.namePattern)}"></label>
        </div>
        <div class="field-label">종류</div>
        <div class="seg">
          <button type="button" data-act="kind" data-v="" class="${isSteady(s) ? "" : "on"}" title="단계마다 버전 하나를 대상 전체에 배포합니다">단계별 배포</button>
          <button type="button" data-act="kind" data-v="steady" class="${isSteady(s) ? "on" : ""}" title="차종 묶음마다 정한 간격으로 새 버전 캠페인을 돌아가며 시작해 부하를 일정하게 줍니다">일정 부하</button>
        </div>
        <div class="field-label">차종 <span class="muted">· io 차량 수</span></div>
        <div class="row chips">${chips}<input class="model-add" data-act="model-add" placeholder="차종 추가 후 Enter"></div>
        <div class="grid">
          <label>시작 지연 (분) <input type="number" min="0" data-k="startDelayMinutes" value="${s.startDelayMinutes}"></label>
          <label>캠페인 기간 (분) <input type="number" min="1" data-k="durationMinutes" value="${s.durationMinutes}"></label>
          ${isSteady(s) ? "" : `<label title="캠페인 시작에서 이만큼 지나도 끝나지 않은 단계는 끝내고 실행 기록과 핀에 '제한 시간'으로 남깁니다">단계 제한 시간 (분) <input type="number" min="1" data-k="phaseTimeoutMinutes" value="${s.phaseTimeoutMinutes || 120}"></label>
          <label>배포 방식 <input value="한 번에 전체" readonly title="단계마다 대상 차량 전체에 한 번에 배포합니다"></label>`}
        </div>
      </div>
      ${isSteady(s) ? steadyCardHTML(s) : `<div class="card">
        <div class="card-head"><h3>단계</h3><span class="badge">${s.phases.length}단계</span><span class="spacer"></span><button type="button" class="mini-btn" data-act="add-phase">+ 단계 추가</button></div>
        <div class="phases">${s.phases.map(phaseHTML).join("")}</div>
      </div>`}
      <div class="card">
        <div class="card-head"><h3>자동 일시 중지</h3></div>
        <p class="muted small">하나라도 넘으면 진행 중 캠페인을 PAUSED로 바꿉니다${isSteady(s) ? ". 일정 부하는 io 디스크와 재시작 중 차량만 봅니다" : ""}</p>
        <div class="grid">
          <label>io 디스크 (%) <input type="number" min="1" max="100" data-k="autoPause.diskPercent" value="${ap.diskPercent}"></label>
          <label>진행 멈춤 (분) <input type="number" min="1" data-k="autoPause.stallMinutes" value="${ap.stallMinutes}"></label>
          <label>재시작 중 차량 (대) <input type="number" min="1" data-k="autoPause.restartingVehicles" value="${ap.restartingVehicles}"></label>
          <label>업데이트 실패율 (%) <input type="number" min="1" max="100" data-k="autoPause.failurePercent" value="${ap.failurePercent}"></label>
        </div>
      </div>
    </div>
    <div class="col-side">
      <div class="card" id="camp-summary">${summaryHTML()}</div>
    </div>
  </div>`;
}

function summaryHTML() {
  const s = curFile().s;
  const c = camp.check;
  const head = `<div class="card-head"><h3>요약</h3>${camp.checking ? '<span class="badge busy">확인 중</span>' : ""}</div>`;
  const facts = `<div class="cards mini">
    ${isSteady(s) ? `<div class="card"><div class="k">묶음</div><div class="v">${(s.models || []).length}</div></div>`
      : `<div class="card"><div class="k">단계</div><div class="v">${s.phases.length}</div></div>`}
    <div class="card"><div class="k">캠페인</div><div class="v">${c ? c.campaigns : s.phases.length * (s.models || []).length}</div></div>
    <div class="card"><div class="k">대상 차량</div><div class="v">${c ? c.vehicles.toLocaleString() : "-"}</div></div>
    <div class="card"><div class="k">시작 버전 차량</div><div class="v">${c ? c.atBase.toLocaleString() : "-"}</div></div>
  </div>`;
  if (!c) return head + facts;
  const disk = c.phaseBytes ? `<p class="muted small">${isSteady(s) ? "버전마다" : "단계마다"} 받는 양 ${bytes(c.phaseBytes)} · io 남은 디스크 ${bytes(c.diskFree)}</p>` : "";
  const probs = (c.problems || []).map((p) => `<li class="bad">${esc(p)}</li>`).join("");
  const items = (c.items || []).map((it) => `<li class="${it.ok ? "ok" : "bad"}"><span>${esc(it.label)}</span>${!it.ok && it.model ? `<button type="button" class="link" data-act="make-fw" data-m="${esc(it.model)}" data-v="${esc(it.version)}" title="펌웨어 화면에서 만들고 CSV로 캠페인 대시보드에 등록합니다">펌웨어 화면</button>` : ""}</li>`).join("");
  const server = c.serverError ? `<p class="msg error">${esc(c.serverError)}</p>` : "";
  // 실행 서버 큐에는 서버 작업이 돌고 있어도 넣을 수 있다. 이 앱 안 실행이 돌고 있을 때만 막는다.
  const running = camp.run?.running && !camp.run?.finished && !camp.serverJob;
  const queued = serverMode() && camp.serverJob?.status === "running";
  return `${head}${facts}${disk}
    <div class="field-label" style="margin-top:16px">실행 전 확인</div>
    <ul class="checks">${probs}${items}</ul>${server}
    <button type="button" class="primary full" data-act="run" ${c.canRun && !running ? "" : "disabled"}>${running ? (camp.readonly ? `${esc(camp.readonly.owner)}에서 실행 중` : "다른 시나리오 실행 중") : queued ? "실행 서버 큐에 넣기" : "실행"}</button>
    <p class="muted small">${serverMode() ? "실행 서버가 차례가 되면" : "실행하면"} ${isSteady(s) ? "첫 묶음" : "1단계"} 캠페인을 서버에 바로 등록합니다</p>`;
}

function setPath(obj, path, v) {
  const ks = path.split(".");
  let o = obj;
  for (const k of ks.slice(0, -1)) o = o[k];
  o[ks.at(-1)] = v;
}

function markDirty() {
  const f = curFile();
  if (!f.dirty) { f.dirty = true; const t = $(`#camp-edit .file-tab[data-i="${camp.cur}"]`); if (t && !t.querySelector(".dot")) t.firstChild.after(Object.assign(document.createElement("i"), { className: "dot" })); }
  scheduleCheck();
}

let checkTimer = null;
function scheduleCheck(now) {
  clearTimeout(checkTimer);
  checkTimer = setTimeout(runCheck, now ? 0 : 600);
}
async function runCheck() {
  if (!camp.files.length) return;
  camp.checking = true;
  const box = $("#camp-summary");
  if (box) box.innerHTML = summaryHTML();
  try {
    camp.check = await api().CheckScenario(curFile().s);
  } catch (e) {
    camp.check = { problems: [errText(e)], items: [], campaigns: 0, vehicles: 0, atBase: 0, canRun: false };
  }
  camp.checking = false;
  const b = $("#camp-summary");
  if (b) b.innerHTML = summaryHTML();
  const plan = $("#steady-plan");
  if (plan && camp.check) plan.textContent = steadyPlanText(camp.check);
  updatePageSub();
}

function openFile(f) {
  f.s.models ||= [];
  camp.files.push(f);
  camp.cur = camp.files.length - 1;
  camp.check = null;
  renderEdit();
  scheduleCheck(true);
}

async function saveFile(as) {
  const f = curFile();
  try {
    const p = await api().SaveScenario(as ? "" : f.path, f.s);
    if (!p) return;
    f.path = p;
    f.name = p.split("/").pop();
    f.dirty = false;
    renderEdit();
    toast("저장되었습니다");
  } catch (e) { toast(errText(e), 4000); }
}

const editEl = $("#camp-edit");
editEl.addEventListener("input", (e) => {
  if (e.target.dataset.fault && camp.files.length) { onFaultInput(e.target); return; }
  const k = e.target.dataset.k;
  if (!k || !camp.files.length) return;
  let v = e.target.type === "checkbox" ? e.target.checked : e.target.value;
  if (e.target.type === "number") v = parseInt(v || "0", 10) || 0;
  if (e.target.dataset.list) v = v.split(/[\s,]+/).filter(Boolean);
  setPath(curFile().s, k, v);
  markDirty();
  if (/\.pins\.\d+\.at$/.test(k)) renderEdit();
  if (k === "startDelayMinutes") { const p = editEl.querySelector('.phase[data-i="0"] .row .muted'); if (p) p.textContent = `실행 후 ${v}분 뒤 캠페인 시작`; }
});
editEl.addEventListener("keydown", (e) => {
  if (e.target.dataset.act !== "model-add" || e.key !== "Enter") return;
  const m = e.target.value.trim();
  if (!m) return;
  const s = curFile().s;
  if (!s.models.some((x) => x.model === m)) s.models.push({ model: m });
  markDirty();
  renderEdit();
});
editEl.addEventListener("click", async (e) => {
  const segBtn = e.target.closest("[data-seg] button");
  if (segBtn) {
    setPath(curFile().s, segBtn.parentElement.dataset.seg, segBtn.dataset.v);
    const p = curFile().s.phases[segBtn.closest(".phase").dataset.i];
    if (segBtn.dataset.v === "overlap" && !p.start.overlapPercent) p.start.overlapPercent = 50;
    markDirty();
    renderEdit();
    return;
  }
  const b = e.target.closest("[data-act]");
  if (!b) return;
  const i = +b.dataset.i;
  const s = curFile()?.s;
  switch (b.dataset.act) {
    case "new":
      openFile({ path: "", name: "새 시나리오.scenario", s: await api().NewScenario(), dirty: true });
      break;
    case "open":
      try {
        const got = await api().OpenScenarios();
        for (const o of got || []) {
          if (o.error) { toast(`${o.name}: ${o.error}`, 4000); continue; }
          const at = camp.files.findIndex((f) => f.path === o.path);
          if (at >= 0) { camp.cur = at; continue; }
          o.scenario.models ||= [];
          camp.files.push({ path: o.path, name: o.name, s: o.scenario, dirty: false });
          camp.cur = camp.files.length - 1;
        }
        camp.check = null;
        renderEdit();
        scheduleCheck(true);
      } catch (err) { toast(errText(err), 4000); }
      break;
    case "save": saveFile(false); break;
    case "save-as": saveFile(true); break;
    case "close": {
      e.stopPropagation();
      const f = camp.files[i];
      if (f.dirty && !(await ask(`${f.name}을 저장하지 않고 닫습니까?`, "닫기"))) return;
      camp.files.splice(i, 1);
      camp.cur = Math.max(0, Math.min(camp.cur, camp.files.length - 1));
      camp.check = null;
      renderEdit();
      scheduleCheck(true);
      break;
    }
    case "tab":
      if (e.target.closest(".x")) return;
      camp.cur = i; camp.check = null; renderEdit(); scheduleCheck(true);
      break;
    case "kind":
      s.kind = b.dataset.v;
      if (isSteady(s) && !s.steady?.intervalSeconds) s.steady = { ...STEADY_DEFAULT, versions: s.steady?.versions || [] };
      markDirty(); renderEdit();
      break;
    case "model": {
      const m = b.dataset.m;
      const at = s.models.findIndex((x) => x.model === m);
      if (at >= 0) s.models.splice(at, 1); else s.models.push({ model: m });
      markDirty(); renderEdit();
      break;
    }
    case "add-phase": {
      const last = s.phases.at(-1);
      s.phases.push({ version: "", note: "", start: { mode: "after", overlapPercent: 0, confirm: !!last?.start?.confirm }, reminders: [] });
      markDirty(); renderEdit();
      break;
    }
    case "del-phase":
      s.phases.splice(i, 1); markDirty(); renderEdit();
      break;
    case "add-rem":
      (s.phases[i].reminders ||= []).push({ afterMinutes: 10, text: "" });
      markDirty(); renderEdit();
      break;
    case "add-pin":
      (s.phases[i].pins ||= []).push({ at: "start", afterMinutes: 0, category: "POINT", text: "" });
      markDirty(); renderEdit();
      break;
    case "del-pin":
      s.phases[i].pins.splice(+b.dataset.j, 1); markDirty(); renderEdit();
      break;
    case "del-rem":
      s.phases[i].reminders.splice(+b.dataset.j, 1); markDirty(); renderEdit();
      break;
    case "add-fault": {
      const list = faultList(s, b.dataset.path);
      // 앞 장애 길이와 복구 여유 뒤로 띄워 시작해, 추가하자마자 겹침 검사에 걸리지 않게 한다.
      const last = list.at(-1);
      const after = last ? (last.at?.min || 0) + Math.ceil((last.values?.durationSec?.min || 0) / 60) + FAULT_RECOVERY_GAP_MIN : (b.dataset.path === "steady" ? 20 : 5);
      list.push(newFault(after));
      markDirty(); renderEdit();
      break;
    }
    case "del-fault":
      faultList(s, b.dataset.path).splice(+b.dataset.j, 1); markDirty(); renderEdit();
      break;
    case "make-fw":
      window.fwSet([b.dataset.m], [b.dataset.v]);
      showCampaignPane("fw");
      break;
    case "run": {
      const f = curFile();
      const n = f.s.phases.length;
      const msg = isSteady(f.s)
        ? `${f.s.title || f.name}을 실행합니까? 첫 묶음(${f.s.models[0]?.model} ${f.s.steady.versions[0]}) 캠페인을 서버에 지금 등록하고, ${f.s.steady.intervalSeconds}초 간격으로 캠페인 ${camp.check?.campaigns ?? "-"}개를 차종마다 돌아가며 시작합니다.`
        : `${f.s.title || f.name}을 실행합니까? 1단계(${f.s.phases[0]?.version}) 캠페인 ${f.s.models.length}개를 서버에 지금 등록합니다. 전체 ${n}단계입니다.`;
      const where = serverMode() ? " io 실행 서버 큐에 넣으며, 돌고 있는 작업이 있으면 그 작업이 끝난 뒤 등록합니다. 앱을 닫아도 실행은 이어집니다." : "";
      const nFaults = isSteady(f.s) ? (f.s.steady.faults || []).length : f.s.phases.reduce((a, p) => a + (p.faults || []).length, 0);
      const faultsText = !nFaults ? "" : ` 인프라 장애 ${nFaults}개를 정한 때에 넣고 길이가 지나면 되돌립니다${serverMode() ? "" : "(앱 직접 실행이라 그동안 앱을 닫으면 복구가 불리지 않습니다)"}.`;
      if (!(await ask(msg + where + faultsText, "실행"))) return;
      if (f.dirty || !f.path) { await saveFile(false); if (f.dirty) return; }
      b.disabled = true;
      try {
        if (serverMode()) {
          const j = await api().SubmitServerScenario(f.path, f.s);
          const ahead = (camp.server?.jobs || []).filter((x) => x.status === "queued" || x.status === "running").length;
          toast(ahead ? `실행 서버 큐에 넣었습니다 · 작업 #${j.id} · 앞 작업 ${ahead}개가 끝나면 시작합니다` : `실행 서버에 넣었습니다 · 작업 #${j.id}`, 4000);
          await refreshRunServer();
          b.disabled = false;
        } else {
          await api().StartScenario(f.path, f.s);
          toast(isSteady(f.s) ? "첫 묶음 캠페인이 등록되었습니다" : "1단계 캠페인이 등록되었습니다");
        }
        showCampaignPane("run");
      } catch (err) { toast(errText(err), 5000); b.disabled = false; }
      break;
    }
  }
});

// ---- 실행 ----

const PHASE_STATUS = { waiting: "대기", running: "진행 중", done: "끝남" };

function curPhase(r) {
  return r.phases.find((p) => p.status === "running") || [...r.phases].reverse().find((p) => p.status === "done") || r.phases[0];
}

function watchRow(label, now, limit, unit, over) {
  const pct = limit ? Math.min(100, (now / limit) * 100) : 0;
  return `<div class="watch-row ${over ? "over" : ""}">
    <div class="watch-top"><span>${esc(label)}</span><span><b>${now}${unit}</b> <span class="muted">/ ${limit}${unit}</span></span></div>
    <div class="meter"><i style="width:${pct}%"></i></div></div>`;
}

// runPinDraft는 실행 화면 핀 칸에 쓰던 값이다. 화면은 갱신마다 다시 그려지므로 따로 들고 있다.
const runPinDraft = { cat: "POINT", text: "" };
$("#camp-run").addEventListener("input", (e) => {
  if (e.target.id === "run-pin-text") runPinDraft.text = e.target.value;
  if (e.target.id === "run-pin-cat") runPinDraft.cat = e.target.value;
});
$("#camp-run").addEventListener("keydown", (e) => {
  if (e.target.id === "run-pin-text" && e.key === "Enter" && !e.isComposing) $('#camp-run [data-run="pin"]')?.click();
});

function renderRun() {
  const typing = document.activeElement?.id === "run-pin-text" ? document.activeElement.selectionStart : null;
  renderRunBody();
  if (serverMode()) $("#camp-run").insertAdjacentHTML("afterbegin", serverQueueHTML());
  const t = $("#run-pin-text");
  if (typing !== null && t) { t.focus(); t.setSelectionRange(typing, typing); }
}

const JOB_STATUS = { queued: ["대기", ""], running: ["진행 중", "busy"], done: ["끝남", "ok"], failed: ["실패", "bad"], canceled: ["취소", "warn"] };

// serverQueueHTML은 실행 서버 모드에서 실행 화면 맨 위에 붙는 서버 상태와 큐(기다리는 작업, 최근에 끝난 작업)다.
function serverQueueHTML() {
  const v = camp.server;
  if (!v) return `<div class="card"><div class="card-head"><h3>실행 서버</h3><span class="badge">붙는 중</span></div></div>`;
  if (v.error) {
    return `<div class="card"><div class="card-head"><h3>실행 서버</h3><span class="badge bad">연결 안 됨</span>${v.version ? `<span class="muted small">서버 ${esc(v.version)}</span>` : ""}</div>
      <p class="msg error">${esc(v.error)}</p>
      <p class="muted small">서버가 설치되지 않았거나 판이 다르면 설정에서 '실행 서버 사용'을 끄고 앱 안에서 실행합니다.</p></div>`;
  }
  const rows = (v.jobs || []).slice().reverse().map((j) => {
    const [label, cls] = JOB_STATUS[j.status] || [j.status, ""];
    const mine = j.owner === camp.owner;
    return `<div class="list-row static">
      <span><b>#${j.id} ${esc(j.title)}</b><small>${esc(j.owner)}${mine ? " (이 앱)" : ""} · 넣음 ${clock(j.createdAt)}${j.startedAt ? ` · 시작 ${clock(j.startedAt)}` : ""}${j.endedAt ? ` · 끝 ${clock(j.endedAt)}` : ""}${j.error ? ` · ${esc(j.error)}` : ""}</small></span>
      <span class="row"><span class="badge ${cls}">${label}</span>${j.status === "queued" ? `<button type="button" class="mini-btn" data-run="cancel-job" data-id="${j.id}">취소</button>` : ""}</span>
    </div>`;
  }).join("");
  const waiting = (v.jobs || []).filter((j) => j.status === "queued").length;
  return `<div class="card">
    <div class="card-head"><h3>실행 서버 큐</h3><span class="badge ok">연결됨</span>${waiting ? `<span class="badge">대기 ${waiting}개</span>` : ""}<span class="muted small">서버 ${esc(v.version)}</span></div>
    ${rows || '<p class="muted small">넣은 작업이 없습니다</p>'}
  </div>`;
}

// canControl이면 실행 화면에서 일시 중지·중지·다음 단계를 누를 수 있다. 다른 앱이 앱 안에서 돌리는
// 진행(읽기 전용)이나, 실행 서버에서 이미 끝난 작업은 조작하지 않는다.
function canControl(r) {
  return !r.finished && !camp.readonly && (!camp.serverJob || camp.serverJob.status === "running");
}

// runHeadHTML은 실행 화면 머리 카드다. steps는 단계(일정 부하면 구간) 표시줄이다.
function runHeadHTML(r, steps) {
  const ro = camp.readonly;
  const sj = camp.serverJob;
  const state = r.finished ? ["끝남", "ok"] : r.paused ? [r.pause?.auto ? "자동 일시 중지" : "일시 중지", "warn"] : ["진행 중", "busy"];
  const roBadge = ro ? `<span class="badge" title="다른 앱이 실행 중인 시나리오입니다. 이 앱에서는 보기만 합니다">${esc(ro.owner)} · 읽기 전용</span>${ro.ageSeconds >= SHARE_STALE ? `<span class="badge warn">${Math.floor(ro.ageSeconds / 60)}분째 갱신 없음</span>` : ""}` : "";
  const sjBadge = sj ? `<span class="badge" title="실행 서버 작업 #${sj.id}">시작 ${esc(sj.owner)}${sj.owner === camp.owner ? " (이 앱)" : ""}</span>` : "";
  return `<div class="card run-head">
    <div class="card-head"><h3>${esc(r.scenario.title || r.file.split("/").pop())}</h3><span class="badge ${state[1]}">${state[0]}</span>
      ${roBadge}${sjBadge}<span class="muted small">시작 ${clock(r.startedAt)}</span><span class="spacer"></span>
      ${!canControl(r) ? "" : r.paused ? '<button type="button" class="primary" data-run="resume">다시 진행</button>' : '<button type="button" data-run="pause">일시 중지</button>'}
      ${!canControl(r) ? "" : '<button type="button" class="danger" data-run="stop">중지</button>'}</div>
    ${r.pause ? `<p class="msg error">${r.pause.auto ? "자동 일시 중지" : "일시 중지"} · ${esc(r.pause.reason)} · ${clock(r.pause.at)}</p>` : ""}
    ${r.error ? `<p class="msg error">${esc(r.error)}</p>` : ""}
    ${sj?.error ? `<p class="msg error">실행 서버 작업 #${sj.id} ${JOB_STATUS[sj.status]?.[0] || ""} · ${esc(sj.error)}</p>` : ""}
    <ol class="stepper">${steps}</ol>
  </div>`;
}

// runPinHTML은 지금 시각에 핀을 남기는 줄이다. 핀 글 앞에 prefix가 붙는다.
function runPinHTML(r, title, prefix) {
  if (r.finished) return "";
  return `<div class="field-label" style="margin-top:16px">${title}</div>
    <div class="rem-row pin-row">
      <select id="run-pin-cat" aria-label="핀 분류">${PIN_CATS.map((c) => `<option ${c === runPinDraft.cat ? "selected" : ""}>${c}</option>`).join("")}</select>
      <input id="run-pin-text" value="${esc(runPinDraft.text)}" placeholder="메모 · 앞에 '${esc(prefix)}' 붙음">
      <button type="button" data-run="pin" data-prefix="${esc(prefix)}">핀 찍기</button>
    </div>`;
}

function runLogHTML(r) {
  const log = (r.log || []).slice(-30).reverse().map((l) => `<li><span class="muted">${clock(l.at)}</span> ${esc(l.text)}</li>`).join("");
  return `<div class="card">
    <div class="card-head"><h3>실행 기록</h3></div>
    <ul class="run-log">${log || '<li class="muted">기록 없음</li>'}</ul>
  </div>`;
}

const SECTION_LABELS = { rampUp: "올리기", hold: "유지", rampDown: "내리기", done: "끝남" };

// leftText는 t까지 남은 시간(분:초)이다.
function leftText(t) {
  if (!t || t.startsWith("0001")) return "-";
  const sec = Math.max(0, Math.round((new Date(t) - Date.now()) / 1000));
  return `${Math.floor(sec / 60)}:${String(sec % 60).padStart(2, "0")}`;
}

// 다음 묶음까지 남은 시간은 상태가 15초마다 오므로 1초마다 따로 고친다.
setInterval(() => {
  const el = $("#steady-next-left");
  if (el && camp.run?.steady && !camp.run.paused) el.textContent = leftText(camp.run.steady.nextAt);
}, 1000);

function renderSteadyRun(el, r) {
  const st = r.steady;
  const order = ["rampUp", "hold", "rampDown"];
  const cur = order.indexOf(st.section);
  const steps = (st.sections || []).map((sp, i) => {
    const status = st.section === "done" || i < cur ? "done" : i === cur ? "running" : "waiting";
    return `<li class="step ${status} ${i === cur ? "cur" : ""}">
      <span class="step-dot">${status === "done" ? "✓" : i + 1}</span>
      <span class="step-text"><b>${SECTION_LABELS[sp.name]}</b><small>${clock(sp.start)}~${clock(sp.end)}</small></span></li>`;
  }).join("");
  const w = r.watch || {};
  const ap = r.scenario.autoPause || {};
  const cfg = r.scenario.steady || {};
  const pct = st.planned ? Math.min(100, (st.launches * 100) / st.planned) : 0;
  const byModel = (st.byModel || []).map((m) => `<div class="model-row"><span>${esc(m.model)}</span><span class="muted">${m.done.toLocaleString()} / ${m.total.toLocaleString()} · 마지막 버전</span>
    <div class="meter"><i style="width:${m.total ? (m.done * 100) / m.total : 0}%"></i></div></div>`).join("");
  const recent = (st.campaigns || []).slice(-10).reverse().map((c) => `<span class="badge" title="${esc(c.name)} · ${clock(c.startAt)} 시작">#${c.id} ${esc(c.model)} ${esc(c.version)}</span>`).join(" ");
  const label = SECTION_LABELS[st.section] || "";
  el.innerHTML = `${runHeadHTML(r, steps)}
  <div class="cols">
    <div class="col-main">
      <div class="card">
        <div class="card-head"><h3>일정 부하 · ${label}</h3><span class="badge ${st.section === "done" ? "ok" : "busy"}">${label}</span><span class="muted small">간격 ${cfg.intervalSeconds}초</span></div>
        <div class="big-count"><b>${st.launches.toLocaleString()}</b> <span class="muted">/ ${st.planned.toLocaleString()} 캠페인 시작</span></div>
        <div class="meter big ${st.section === "done" ? "ok" : ""}"><i style="width:${pct}%"></i></div>
        <div class="cards mini three">
          <div class="card"><div class="k">다음 묶음까지</div><div class="v" id="steady-next-left">${r.paused ? "일시 중지" : leftText(st.nextAt)}</div></div>
          <div class="card"><div class="k">받는 중</div><div class="v">${st.updating.toLocaleString()}대</div></div>
          <div class="card"><div class="k">켜진 차량</div><div class="v">${st.total.toLocaleString()}대${st.off ? ` <span class="sub">꺼짐 ${st.off.toLocaleString()}</span>` : ""}</div></div>
        </div>
        ${!st.nextAt && st.section !== "done" ? '<p class="muted small">새 캠페인은 더 시작하지 않고 남은 다운로드를 기다립니다</p>' : ""}
        ${byModel ? `<div class="field-label" style="margin-top:16px">묶음(차종)별</div>${byModel}` : ""}
        ${recent ? `<div class="field-label" style="margin-top:16px">최근 캠페인</div><div class="row">${recent}</div>` : ""}
        ${runPinHTML(r, "지금 핀", `일정 부하 · ${label}`)}
      </div>
      ${runLogHTML(r)}
    </div>
    <div class="col-side">
      <div class="card">
        <div class="card-head"><h3>자동 일시 중지 감시</h3></div>
        ${watchRow("io 디스크", Math.round(w.diskPercent || 0), ap.diskPercent, "%", w.diskPercent >= ap.diskPercent)}
        ${watchRow("재시작 중 차량", w.restarting || 0, ap.restartingVehicles, "대", w.restarting >= ap.restartingVehicles)}
      </div>
    </div>
  </div>`;
}

function renderRunBody() {
  const el = $("#camp-run");
  const r = camp.run;
  if (!r || (!r.running && !r.finished)) {
    el.innerHTML = `<div class="card empty-card"><h3>실행 중인 시나리오 없음</h3>
      <p class="muted">만들기에서 시나리오를 열고 실행합니다. 단계마다 캠페인을 등록하고, 진행률을 보며 다음 단계를 시작합니다.</p>
      <div class="row"><button type="button" class="primary" data-sub-go="edit">만들기로 가기</button></div></div>`;
    return;
  }
  if (r.steady) { renderSteadyRun(el, r); return; }
  const s = r.scenario;
  const p = curPhase(r);
  const pct = p.total ? (p.done * 100) / p.total : 0;
  const steps = r.phases.map((ph) => `<li class="step ${ph.status} ${ph === p ? "cur" : ""}">
    <span class="step-dot">${ph.status === "done" ? "✓" : ph.index + 1}</span>
    <span class="step-text"><b>${esc(ph.version)}</b><small>${ph.timedOut ? "제한 시간" : PHASE_STATUS[ph.status] || ""}${ph.status === "running" && ph.total ? ` · ${Math.floor((ph.done * 100) / ph.total)}%` : ""}${ph.doneAt ? ` · ${clock(ph.doneAt)}` : ""}</small></span></li>`).join("");
  const w = r.watch || {};
  const ap = s.autoPause || {};
  const byModel = (p.byModel || []).map((m) => `<div class="model-row"><span>${esc(m.model)}</span><span class="muted">${m.done.toLocaleString()} / ${m.total.toLocaleString()}</span>
    <div class="meter"><i style="width:${m.total ? (m.done * 100) / m.total : 0}%"></i></div></div>`).join("");
  const ids = (p.campaigns || []).map((c) => `<span class="badge" title="${esc(c.name)}">#${c.id} ${esc(c.model)}</span>`).join(" ");
  const next = r.next;
  const conds = next ? next.conditions.map((c) => `<li class="${c.ok ? "ok" : "bad"}"><span>${esc(c.label)}</span>${c.detail ? `<small>${esc(c.detail)}</small>` : ""}</li>`).join("") : "";
  const nextCard = next ? `<div class="card">
      <div class="card-head"><h3>다음 단계 · ${esc(r.phases[next.index]?.version)}</h3>${next.ready ? '<span class="badge ok">조건 충족</span>' : '<span class="badge">기다리는 중</span>'}</div>
      <ul class="checks">${conds}</ul>
      ${next.ready && !next.needsConfirm ? '<p class="muted small">조건이 맞아 곧 자동으로 시작합니다</p>' : ""}
      ${!canControl(r) ? "" : `<button type="button" class="${next.ready ? "primary" : ""} full" data-run="next" data-force="${next.ready ? "" : "1"}" ${r.paused ? "disabled" : ""}>${next.ready ? "다음 단계 시작" : "조건 무시하고 시작"}</button>`}
    </div>` : r.finished ? "" : `<div class="card"><div class="card-head"><h3>다음 단계</h3></div><p class="muted small">마지막 단계입니다</p></div>`;
  el.innerHTML = `${runHeadHTML(r, steps)}
  <div class="cols">
    <div class="col-main">
      <div class="card">
        <div class="card-head"><h3>${p.index + 1}단계 · ${esc(p.version)}</h3><span class="badge ${p.status === "done" ? "ok" : p.status === "running" ? "busy" : ""}">${PHASE_STATUS[p.status]}</span>${p.startAt ? `<span class="muted small">시작 ${clock(p.startAt)}</span>` : ""}</div>
        <div class="big-count"><b>${p.done.toLocaleString()}</b> <span class="muted">/ ${p.total.toLocaleString()}대 · ${pct.toFixed(0)}%${p.off ? ` · 꺼진 차량 ${p.off.toLocaleString()}대 제외` : ""}${p.timedOut ? " · 제한 시간으로 끝냄" : ""}</span></div>
        <div class="meter big ${p.status === "done" ? "ok" : ""}"><i style="width:${pct}%"></i></div>
        <div class="cards mini three">
          <div class="card"><div class="k">1분에</div><div class="v">${(w.perMinute || 0).toFixed(0)}대</div></div>
          <div class="card"><div class="k">남은 시간</div><div class="v">${p.status === "running" ? minutesText(w.remainingMinutes) : "-"}</div></div>
          <div class="card"><div class="k">실패</div><div class="v">${p.failed.toLocaleString()} <span class="sub">${(w.failurePercent || 0).toFixed(1)}%</span></div></div>
        </div>
        ${byModel ? `<div class="field-label" style="margin-top:16px">차종별</div>${byModel}` : ""}
        ${ids ? `<div class="field-label" style="margin-top:16px">캠페인</div><div class="row">${ids}</div>` : ""}
        ${runPinHTML(r, "이 단계에 핀", `${p.index + 1}단계 ${p.version}`)}
      </div>
      ${runLogHTML(r)}
    </div>
    <div class="col-side">
      ${nextCard}
      <div class="card">
        <div class="card-head"><h3>자동 일시 중지 감시</h3></div>
        ${watchRow("io 디스크", Math.round(w.diskPercent || 0), ap.diskPercent, "%", w.diskPercent >= ap.diskPercent)}
        ${watchRow("진행 멈춤", Math.round(w.stallMinutes || 0), ap.stallMinutes, "분", w.stallMinutes >= ap.stallMinutes)}
        ${watchRow("재시작 중 차량", w.restarting || 0, ap.restartingVehicles, "대", w.restarting >= ap.restartingVehicles)}
        ${watchRow("업데이트 실패율", +(w.failurePercent || 0).toFixed(1), ap.failurePercent, "%", w.failurePercent >= ap.failurePercent)}
        <p class="muted small">실패율은 보고 ${(w.reports || 0).toLocaleString()}건 기준 · 20건부터 봅니다</p>
      </div>
    </div>
  </div>`;
}

$("#camp-run").addEventListener("click", async (e) => {
  if (e.target.closest("[data-sub-go]")) { showCampaignPane("edit"); return; }
  const b = e.target.closest("[data-run]");
  if (!b) return;
  const act = b.dataset.run;
  try {
    if (act === "pin") {
      const at = Date.now();
      const memo = $("#run-pin-text").value.trim();
      const text = `${b.dataset.prefix}${memo ? " · " + memo : ""}`;
      b.disabled = true;
      await api().AddPin($("#run-pin-cat").value, text, at);
      toast(`핀 남김 · ${text}`, 3000);
      runPinDraft.text = "";
      b.disabled = false;
      $("#run-pin-text").value = "";
      return;
    }
    // 실행 서버 모드면 화면에 그린 작업(serverJob)을 서버에 요청한다. 그 사이 다른 작업으로 바뀌었으면 서버가 거절한다.
    const sj = camp.serverJob;
    if (act === "cancel-job") {
      if (!(await ask(`실행 서버 큐에서 작업 #${b.dataset.id}를 뺍니까?`, "빼기"))) return;
      await api().CancelServerJob(+b.dataset.id);
    }
    if (act === "pause") await (sj ? api().PauseServerJob(sj.id) : api().PauseScenario());
    if (act === "resume") await (sj ? api().ResumeServerJob(sj.id) : api().ResumeScenario());
    if (act === "stop") {
      if (!(await ask("시나리오를 중지합니까? 진행 중 캠페인을 INACTIVE로 바꿉니다. 되돌릴 수 없습니다.", "중지"))) return;
      await (sj ? api().CancelServerJob(sj.id) : api().StopScenario());
    }
    if (act === "next") {
      const force = !!b.dataset.force;
      const n = camp.run?.next || {};
      if (force && !(await ask(`조건이 다 맞지 않았습니다. 앞 단계 ${n.prevPercent ?? 0}% · 남은 차량 ${(n.prevRemaining ?? 0).toLocaleString()}대 · 받는 중 ${(n.prevUpdating ?? 0).toLocaleString()}대 · 꺼진 차량 ${(n.prevOff ?? 0).toLocaleString()}대입니다. 그래도 다음 단계 캠페인을 등록합니까? 강제 시작과 이 진행률은 실행 기록에 남습니다.`, "시작"))) return;
      b.disabled = true;
      await (sj ? api().ServerJobStartNext(sj.id, force) : api().ScenarioStartNext(force));
    }
    if (serverMode()) await refreshRunServer();
    else setRun(await api().ScenarioState());
  } catch (err) { toast(errText(err), 5000); b.disabled = false; }
});

// ---- 홈 카드 · 머리 부제 ----

// steadySub는 일정 부하 진행 한 줄이다.
function steadySub(r) {
  const st = r.steady;
  return `일정 부하 · ${SECTION_LABELS[st.section] || ""} · 캠페인 ${st.launches} / ${st.planned}${r.paused ? " · 일시 중지" : ""}`;
}

function renderHomeScenario() {
  const r = camp.run;
  const on = r && (r.running || r.finished);
  $("#home-scenario-title").textContent = on ? (r.scenario.title || r.file.split("/").pop()) : "없음";
  $("#home-scenario-meter").hidden = !on;
  const owner = camp.readonly?.owner || (camp.serverJob ? `실행 서버 · ${camp.serverJob.owner}` : "");
  $("#home-scenario-owner").hidden = !(on && owner);
  $("#home-scenario-owner").textContent = owner;
  if (!on) {
    $("#home-scenario-sub").textContent = "캠페인 탭에서 시나리오를 열고 실행합니다";
    return;
  }
  const p = r.steady ? null : curPhase(r);
  const [done, total] = p ? [p.done, p.total] : [r.steady.launches, r.steady.planned];
  $("#home-scenario-meter i").style.width = `${total ? (done * 100) / total : 0}%`;
  $("#home-scenario-sub").textContent = !p ? steadySub(r)
    : r.finished ? `${r.phases.length}단계 모두 끝남`
    : `${p.index + 1} / ${r.phases.length}단계 · ${p.version} · ${p.done.toLocaleString()} / ${p.total.toLocaleString()}대${r.paused ? " · 일시 중지" : ""}`;
}

window.campaignSub = () => {
  const sub = $("#campaign-seg button.on")?.dataset.sub;
  if (sub === "edit") return camp.files.length ? `${camp.files.length}개 열림 · ${curFile().name}` : "시나리오(.scenario) 만들기";
  if (sub === "fw") return "시험용 펌웨어 만들기 · 서명";
  const r = camp.run;
  if (!r || (!r.running && !r.finished)) return "실행 중인 시나리오 없음";
  if (r.steady) return steadySub(r);
  const p = curPhase(r);
  return `${p.index + 1} / ${r.phases.length}단계 · ${r.finished ? "끝남" : r.paused ? "일시 중지" : "진행 중"}`;
};

// SHARE_STALE은 다른 앱 진행이 이 시간(초) 넘게 안 바뀌면 그 앱이 꺼졌다고 알리는 기준이다(share.go와 같음).
const SHARE_STALE = 120;

// pickRun은 이 앱이 돌리는 시나리오를 먼저 보이고, 없으면 다른 앱이 돌리는 시나리오를 보인다.
// 실행 서버 모드면 서버의 작업을 보인다. 다만 모드를 바꾸기 전에 이 앱 안에서 시작한 실행이 아직 돌고
// 있으면 끝날 때까지 그쪽을 보인다(조작도 앱 안 실행기로 간다). [실행 상태, 읽기 전용 진행, 실행 서버 작업]이다.
function pickRun() {
  const mine = camp.local;
  if (mine?.running && !mine.finished) return [mine, null, null];
  if (serverMode()) {
    const cur = camp.server?.current;
    return cur?.state ? [cur.state, null, cur.job] : [null, null, null];
  }
  const other = camp.shared && camp.shared.owner !== camp.owner && camp.shared.state?.running && !camp.shared.state?.finished ? camp.shared : null;
  if (other) return [other.state, other, null];
  return [mine, null, null];
}

// refreshRunServer는 실행 서버의 큐와 진행을 다시 읽어 그린다. 실행 서버를 쓰지 않으면 지운다.
// 터널을 여는 동안(수 초) 주기 호출이 겹쳐 쌓이지 않게 하나씩만 부른다.
let runServerLoading = null;
function refreshRunServer() {
  runServerLoading ||= loadRunServer().finally(() => { runServerLoading = null; });
  return runServerLoading;
}

async function loadRunServer() {
  if (!serverMode()) {
    if (camp.server) { camp.server = null; showRun(); }
    showRunServerState();
    return;
  }
  let next;
  try { next = await api().RunServerView(); } catch (err) { next = { error: errText(err), jobs: [] }; }
  // 진행은 서버가 15초마다 남기므로 대부분의 주기 호출은 같은 내용이다. 바뀌었을 때만 다시 그린다.
  if (JSON.stringify(next) === JSON.stringify(camp.server)) return;
  camp.server = next;
  showRunServerState();
  showRun();
}
window.refreshRunServer = refreshRunServer;

// showRunServerState는 설정 화면의 실행 서버 연결 표시다.
function showRunServerState() {
  const el = $("#run-server-state");
  if (!el) return;
  const v = serverMode() ? camp.server : null;
  el.className = `badge ${!v ? "" : v.error ? "bad" : "ok"}`;
  el.textContent = !serverMode() ? "앱 안에서 실행" : !v ? "붙는 중" : v.error ? "연결 안 됨" : `연결됨 · ${v.version}`;
  el.title = v?.error || "";
}

// 실행 서버 진행은 다른 앱이 바꿀 수 있으므로 주기적으로 다시 읽는다. 서버 실행기는 15초마다 상태를 남긴다.
// 진행이 보이는 화면(시나리오, 홈)에서만 읽는다.
const RUN_SERVER_POLL_MS = 5000;
setInterval(() => {
  if (serverMode() && !document.hidden && (state.tab === "campaign" || state.tab === "home")) refreshRunServer();
}, RUN_SERVER_POLL_MS);

function setRun(r) {
  camp.local = r;
  showRun();
}

// io 현황을 읽을 때마다 app.js가 부른다. 다른 앱이 올린 진행을 받아 둔다.
window.campaignShared = (snap) => {
  const sh = snap?.sharedScenario;
  let next = null;
  if (sh?.doc) {
    next = { ...sh.doc, ageSeconds: snap.host?.time ? Math.max(0, snap.host.time - sh.modTime) : 0 };
  }
  const changed = JSON.stringify(next) !== JSON.stringify(camp.shared);
  camp.shared = next;
  if (changed) showRun();
};

function showRun() {
  const [r, ro, sj] = pickRun();
  camp.run = r;
  camp.readonly = ro;
  camp.serverJob = sj;
  renderRun();
  renderHomeScenario();
  if (state.tab === "campaign") updatePageSub();
  const box = $("#camp-summary");
  if (box && camp.files.length) box.innerHTML = summaryHTML();
}

// beep은 손 작업 알림 소리다. 앱이 뒤에 있어도 들리게 짧게 두 번 울린다.
function beep() {
  try {
    const ac = new AudioContext();
    [0, 0.25].forEach((t) => {
      const o = ac.createOscillator(), g = ac.createGain();
      o.frequency.value = 880; g.gain.value = 0.12;
      o.connect(g).connect(ac.destination);
      o.start(ac.currentTime + t); o.stop(ac.currentTime + t + 0.15);
    });
  } catch { /* 소리를 못 내도 알림 글은 보인다 */ }
}

window.runtime?.EventsOn("scenario:state", setRun);
window.runtime?.EventsOn("scenario:reminder", (m) => {
  beep();
  toast(`손 작업 · ${m.phase}단계: ${m.text}${m.progress ? ` (${m.progress})` : ""}`, 15000);
});

renderEdit();
api().ScenarioOwner?.().then((o) => { camp.owner = o; showRun(); }).catch(() => {});
api().ScenarioState().then(setRun).catch(() => setRun(null));
