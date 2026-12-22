// Wails가 window.go.main.App(바인딩)와 window.runtime(이벤트)를 넣어 준다.
// 호출은 trackBusy를 거쳐, 버튼을 누른 직후 시작한 호출이면 끝날 때까지 그 버튼에 처리 중 표시를 한다.
const api = () => new Proxy(window.go.main.App, {
  get: (t, k) => (typeof t[k] === "function" ? (...a) => trackBusy(k, t[k](...a)) : t[k]),
});

// ---- OS별 글자 ----
// 화면 글자는 Mac 기준으로 쓰고, Windows에서는 단축키·Finder·Mac을 그 OS 말로 바꿔 보인다.
const IS_WIN = /Windows/.test(navigator.userAgent);
const OS_WORDS = [[/⌃⌘F/g, "F11"], [/⌘/g, "Ctrl+"], [/Finder/g, "탐색기"], [/Mac 설정/g, "Windows 설정"], [/Mac/g, "PC"]];
function osText(s) {
  if (!IS_WIN || !s) return s;
  return OS_WORDS.reduce((t, [re, to]) => t.replace(re, to), s);
}
function osTextTree(root) {
  if (!IS_WIN) return;
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let n = walk.nextNode(); n; n = walk.nextNode()) n.nodeValue = osText(n.nodeValue);
  root.querySelectorAll("[title], [aria-label], [placeholder], [data-tip]").forEach((el) => {
    for (const a of ["title", "aria-label", "placeholder", "data-tip"]) if (el.hasAttribute(a)) el.setAttribute(a, osText(el.getAttribute(a)));
  });
}
document.documentElement.classList.toggle("os-win", IS_WIN);
osTextTree(document.body);

// ---- 누른 버튼 처리 중 표시 ----
// 화면이 스스로 부르는 주기 호출은 버튼과 상관없으므로 표시하지 않는다.
const BACKGROUND_CALLS = new Set(["Status", "StatusFor", "ReportScopes", "IsRefreshAdmin", "CheckUpdate", "ScenarioState", "OpenAnnotation", "RecentPins", "AppVersion", "GetConfig", "SaveWindowState", "ScenarioOwner", "RunServerView",
  "HasGrafanaToken", "HasAdminToken", "SSHKeyState", "CheckClients", "ListPresets", "LastSpec", "LatestAgentVersion"]);
// 누른 뒤 이 시간 안에 시작한 호출만 그 버튼 몫으로 본다. 확인 창(ask)에서 누른 버튼은
// 원래 버튼의 연장으로 보고 시각만 늦춘다.
const PRESS_WINDOW_MS = 1500;
// 너무 빨리 끝나면 깜박이기만 하므로 최소 이만큼은 보인다.
const BUSY_MIN_MS = 300;
let pressed = null;
document.addEventListener("click", (e) => {
  const b = e.target.closest("button");
  if (!b) return;
  if (b.closest(".modal")) { if (pressed) pressed.at = Date.now(); return; }
  pressed = { b, at: Date.now() };
}, true);
function trackBusy(name, p) {
  if (!(p instanceof Promise) || BACKGROUND_CALLS.has(name) || !pressed || Date.now() - pressed.at > PRESS_WINDOW_MS) return p;
  const b = pressed.b;
  if (!b.isConnected) return p;
  const started = Date.now();
  b.dataset.busy = String((Number(b.dataset.busy) || 0) + 1);
  b.classList.add("is-busy");
  b.setAttribute("aria-busy", "true");
  const done = () => setTimeout(() => {
    const n = (Number(b.dataset.busy) || 1) - 1;
    if (n > 0) { b.dataset.busy = String(n); return; }
    delete b.dataset.busy;
    b.classList.remove("is-busy");
    b.removeAttribute("aria-busy");
  }, Math.max(0, BUSY_MIN_MS - (Date.now() - started)));
  p.then(done, done);
  return p;
}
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
// input을 주면 글 칸을 함께 보여 주고, 확인하면 true 대신 입력한 글을 돌려준다.
function ask(text, okLabel = "확인", input) {
  return new Promise((resolve) => {
    const box = $("#ask");
    const field = $("#ask-input");
    $("#ask-text").textContent = text;
    $("#ask-ok").textContent = okLabel;
    field.hidden = !input;
    if (input) { field.value = input.value || ""; field.placeholder = input.placeholder || ""; field.type = input.password ? "password" : "text"; }
    box.hidden = false;
    const done = (v) => { box.hidden = true; $("#ask-ok").onclick = null; $("#ask-cancel").onclick = null; field.onkeydown = null; resolve(v); };
    const ok = () => done(input ? field.value : true);
    $("#ask-ok").onclick = ok;
    $("#ask-cancel").onclick = () => done(false);
    field.onkeydown = (e) => { if (e.key === "Enter") ok(); };
    box.onkeydown = (e) => { if (e.key === "Escape") done(false); };
    box.onclick = (e) => { if (e.target === box) done(false); };
    (input ? field : $("#ask-ok")).focus();
  });
}

// ---- 탭 ----
// 사이드바 메뉴와 화면 안의 바로 가기(data-goto)가 같은 탭 전환을 쓴다.
// 차량 띄우기·사용법은 메뉴에 없는 탭이라 가까운 메뉴(차량·없음)를 켜 둔다.
const TABS = {
  home: { title: "홈", nav: "home" },
  vehicles: { title: "차량", nav: "vehicles" },
  launch: { title: "차량 띄우기", nav: "vehicles", sub: "프리셋 · 분포 · 대수를 정해 io에 띄웁니다" },
  campaign: { title: "시나리오", nav: "campaign" },
  faults: { title: "장애 주입", nav: "faults" },
  logs: { title: "로그", nav: "logs" },
  settings: { title: "설정", nav: "settings" },
  help: { title: "사용법", nav: "" },
  demo: { title: "시연 모드", nav: "", sub: "차량 상태 히트맵만 짧은 주기로 갱신합니다" },
};
state.tab = "home";
function showTab(name) {
  const t = TABS[name];
  if (!t) return;
  if (state.demo && name !== "demo") setDemo(false);
  const prev = state.tab;
  if (prev === "logs" && name !== "logs") pauseLogFollow();
  state.tab = name;
  if (name === "logs" && prev !== "logs") resumeLogFollow();
  $$("nav button").forEach((x) => x.classList.toggle("active", x.dataset.tab === t.nav));
  $$(".tab").forEach((x) => x.classList.toggle("active", x.id === `tab-${name}`));
  $("#page-title").textContent = t.title;
  $("#campaign-seg").hidden = name !== "campaign";
  $("#head-launch").hidden = name !== "vehicles";
  if (name === "faults") { updateFaultTarget(); if (!(vfCamps && vfCamps.length)) loadVerifyCampaigns(); if (!infraOpts.kinds.length) loadInfraOptions(); else refreshInfra(); }
  updatePageSub();
  hideHeatTip();
  $("main").scrollTop = 0;
  window.scrollTo(0, 0);
  // 이 화면에 필요한 조각을 한 주기보다 오래전에 읽었으면 바로 다시 읽는다.
  if (partsStale()) refresh();
}
// updatePageSub는 제목 아래 한 줄을 탭에 맞춰 쓴다.
function updatePageSub() {
  const t = TABS[state.tab];
  let sub = t.sub || "";
  const vs = state.snapshot?.vehicles;
  if (vs && (state.tab === "home")) {
    const running = vs.filter((v) => v.container === "running").length;
    sub = `io 차량 ${running.toLocaleString()} / ${vs.length.toLocaleString()}대 실행 중`;
  }
  if (vs && state.tab === "vehicles") {
    const c = state.counts || { shown: 0, total: 0 };
    sub = `표시 ${c.shown.toLocaleString()} / 전체 ${c.total.toLocaleString()} · 선택 ${state.selected.size.toLocaleString()}`;
  }
  if (state.tab === "campaign") sub = window.campaignSub?.() || "";
  $("#page-sub").textContent = sub;
}
$$("nav button").forEach((b) => b.addEventListener("click", () => showTab(b.dataset.tab)));
document.addEventListener("click", (e) => {
  const g = e.target.closest("[data-goto]");
  if (g && !g.disabled) showTab(g.dataset.goto);
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "Enter") return;
  const g = e.target.closest?.("article[data-goto]");
  if (g) showTab(g.dataset.goto);
});
// 캠페인 탭 안의 실행·만들기·펌웨어 나누기.
function showCampaignPane(sub) {
  $$("#campaign-seg button").forEach((b) => b.classList.toggle("on", b.dataset.sub === sub));
  $$(".camp-pane").forEach((p) => { p.hidden = p.id !== `camp-${sub}`; });
  updatePageSub();
}
$$("#campaign-seg button").forEach((b) => b.addEventListener("click", () => showCampaignPane(b.dataset.sub)));

// ---- 도움말 툴팁 ----
// 입력 칸 이름 옆에 ?를 붙이고, 마우스를 올리거나 Tab으로 가면 설명을 보여 준다.
const HELP = {
  "#preset": "자주 쓰는 띄우기 값을 이름으로 저장해 두고 불러옵니다. Mac에만 저장됩니다.",
  "[name=title]": "묶음 이름과 차량 ID에 들어갑니다(영문·숫자 24자까지). 예: LoadTest → 1207-1-LoadTest-0001",
  "[name=count]": "이번 묶음에서 띄울 차량 수입니다. 차량마다 컨테이너 하나입니다.",
  "[name=durationMinutes]": "이 시간이 지나면 묶음의 컨테이너를 자동으로 멈춥니다(지우지 않음). 0이면 직접 멈출 때까지 돕니다.",
  "[name=agentVersion]": "차량 agent 이미지 태그입니다. 비우면 GHCR의 가장 높은 x.y.z를 씁니다. roam 모드는 1.1.0 이상입니다.",
  "[name=initialVersion]": "차량이 처음 등록할 때 알리는 펌웨어 버전입니다. 캠페인의 대상 버전보다 낮아야 업데이트를 받습니다.",
  "[name=checkInInterval]": "서버가 다음 체크인 시각을 주지 않거나 체크인이 실패했을 때만 쓰는 주기(초)입니다.",
  "[name=installDelaySeconds]": "펌웨어를 다 받은 뒤 설치에 걸리는 시간(초)입니다. 그동안 차량은 INSTALLING이라 장애 주입의 설치 중 장애를 걸 수 있습니다. 에이전트 1.4.0부터 쓰고, 낮은 버전은 무시합니다.",
  "[name=ratePerSecond]": "1초에 새로 띄우는 차량 수입니다. 크게 하면 등록 요청이 한꺼번에 몰립니다.",
  "[name=phases]": "대수를 몇 단계로 나눠 띄울지 정합니다. 한 단계를 다 띄우면 io 부하가 내려갈 때까지 기다렸다가 다음 단계를 띄웁니다. 1이면 나누지 않습니다.",
  "[name=phaseLoadPercent]": "다음 단계를 띄우는 기준입니다. io CPU 부하(1분 평균을 코어 수로 나눈 %)가 이 값 이하이고 이 묶음에 재시작 중인 차량이 없으면 시작합니다. 단계를 띄운 뒤 30초 쉬고 10초마다 봅니다. 5분이 지나도 안 되면 오류에 남기고 넘어갑니다. 0이면 기다리지 않습니다.",
  "[name=memoryMb]": "컨테이너 하나의 메모리 상한(MB)입니다. 실제 사용은 대기 중 약 10MB, 다운로드 중에는 더 씁니다.",
  "[name=cpus]": "컨테이너 하나가 쓸 수 있는 CPU 코어 수입니다(0.2 = 한 코어의 20%).",
  "[name=locationMode]": "fixed: 한 자리. wander: 출발점 둘레 반경 안. route: 서울·대전·부산 경로 왕복. roam: 남한 육지 안 무작위 출발·이동.",
  "[name=latitude]": "fixed·wander의 출발 위도입니다. 위도·경도를 비우면 차량을 서울·대전·부산 근처에 나눕니다.",
  "[name=longitude]": "fixed·wander의 출발 경도입니다. 위도·경도를 비우면 차량을 서울·대전·부산 근처에 나눕니다.",
  "[name=wanderRadiusKm]": "wander 모드에서 출발점에서 벗어나는 최대 거리(km)입니다. 비우면 1입니다.",
  "[name=routeSpeedKmh]": "route 모드에서 경로를 따라가는 속도(km/h)입니다. 비우면 90입니다.",
  "[name=roamSpeedKmh]": "roam 모드에서 돌아다니는 속도(km/h)입니다. 비우면 90입니다.",
  "#filter-batch": "차량 표를 묶음 하나로 좁힙니다.",
  "#filter-status": "agent 상태로 좁힙니다. UNKNOWN은 상태 파일을 아직 못 읽은 차량입니다.",
  "#filter-container": "컨테이너 상태로 좁힙니다. restarting은 재시작을 기다리는 차량입니다.",
  "#filter-model": "차종으로 좁힙니다.",
  "#pick-range": "차량 ID 끝 번호 범위입니다(예: 2501-2850). 지금 거른 차량 안에서 고릅니다.",
  "#pick-n": "앞·뒤·무작위로 고를 대수입니다. 지금 거른 차량의 정렬 순서를 따릅니다.",
  "#log-vehicle": "실시간 로그를 볼 차량 ID입니다. 목록에서 고르거나 입력하고 Enter를 누릅니다.",
  "#err-batch": "경고·오류 로그를 모을 묶음입니다.",
  "#err-since": "최근 몇 분 동안의 로그만 모읍니다. 0이면 전체입니다.",
  "#netem-delay": "고른 차량의 네트워크에 더할 지연(ms)입니다.",
  "#netem-jitter": "지연에 더하는 흔들림 폭(ms)입니다.",
  "#netem-loss": "버릴 패킷 비율(%)입니다.",
  "#netem-rate": "차량 네트워크 대역을 이 속도(kbit/s)로 묶습니다. 1000 = 1Mbps. 다운로드가 느린 환경을 흉내 냅니다.",
  "#netem-duration": "이 시간이 지나면 io에서 스스로 풉니다. 앱을 닫아도 풀립니다. 0이면 풀기를 누를 때까지 계속됩니다.",
  "#net-duration": "이 시간이 지나면 io에서 원래 네트워크에 스스로 다시 붙입니다. 0이면 다시 붙이기를 누를 때까지 끊겨 있습니다.",
  "#ft-percent": "묶음에서 실행 중인 차량 가운데 이 비율만 무작위로 고릅니다. 누를 때마다 새로 고릅니다.",
  "#ft-status": "누르는 순간 이 상태인 차량만 고릅니다. 예: DOWNLOADING이면 다운로드 중 끊김을 볼 수 있습니다.",
  "#scenario": "대상과 장애를 함께 정해 둔 묶음입니다. 고르면 아래 칸에 값이 채워지고, 시나리오 실행으로 한 번에 겁니다.",
  "#kill-after": "강제 종료 뒤 다시 켜기까지 기다릴 시간(초)입니다. -1이면 다시 켜지 않습니다.",
  "[name=sshHost]": "io에 붙는 SSH 대상입니다. Mac 키가 io에 등록되어 있어야 합니다(아래 Mac 공개 키). 예: orbit@io.orbit-labs.space",
  "[name=grafanaUrl]": "시험 구간 annotation과 결과 요약 링크에 쓰는 Grafana 주소입니다.",
  "[name=otaUrl]": "지우기 때 차량을 서버 DB에서 지울 OTA 서버 주소입니다.",
  "[name=agentImage]": "차량 agent 이미지(태그 제외)입니다. 띄울 때 agent 버전을 붙입니다.",
  "[name=dockerCliImage]": "유지 시간이 끝나면 묶음을 멈추는 타이머 컨테이너 이미지입니다.",
  "[name=netshootImage]": "지연·손실을 걸 때 차량 네트워크에 붙는 도구 이미지입니다.",
  "[name=envFile]": "io에 있는 등록 키·OTA 주소 파일입니다. 모든 차량 컨테이너가 읽습니다.",
  "[name=pinnedAddress]": "차량 컨테이너의 OTA 서버·CDN 이름에 넣을 주소입니다. fw 바깥 VIP를 넣으면 실제 차량처럼 fw의 주소 변환을 거칩니다. 비우면 띄울 때 io에서 이름을 풀어 나온 주소를 넣습니다. 이미 뜬 차량은 다시 띄워야 바뀝니다.",
  "[name=reportDir]": "결과 요약(Markdown·CSV)을 저장할 Mac 폴더입니다.",
  "[name=refreshSeconds]": "현황을 io에서 다시 읽는 주기(초)입니다. 기본 30초, 최소 5초입니다. 차량이 수천 대일 때 짧게 하면 io dockerd가 CPU를 다 씁니다.",
  "#default-mix [data-k=model]": "띄우기 화면과 기본값으로 버튼의 기본 차종입니다.",
  "#default-mix [data-k=hwVersion]": "띄우기 화면과 기본값으로 버튼의 기본 HW 버전입니다.",
  "#default-mix [data-k=region]": "띄우기 화면과 기본값으로 버튼의 기본 지역입니다.",
  "#default-mix [data-k=factory]": "띄우기 화면과 기본값으로 버튼의 기본 공장입니다.",
};
const MIX_HELP = [
  "차종입니다. 캠페인 대상 조건의 차종과 같아야 업데이트를 받습니다.",
  "HW 버전입니다. 캠페인 대상 조건의 HW와 같아야 합니다.",
  "지역입니다. 캠페인 대상 조건의 지역과 같아야 합니다.",
  "공장입니다. 캠페인에 공장 조건이 없으면 아무 값이나 됩니다.",
  "이 조합으로 띄울 비율(%)입니다. 모든 줄의 합이 100이어야 합니다.",
];
function tip(text) {
  const t = document.createElement("span");
  t.className = "help-tip";
  t.tabIndex = 0;
  t.textContent = "?";
  t.dataset.tip = osText(text);
  t.setAttribute("aria-label", osText(text));
  const place = () => { t.dataset.side = t.getBoundingClientRect().left > document.documentElement.clientWidth / 2 ? "left" : "right"; };
  t.addEventListener("mouseenter", place);
  t.addEventListener("focus", place);
  return t;
}
function addHelpTips() {
  for (const [sel, text] of Object.entries(HELP)) {
    const el = $(sel);
    const label = el?.closest("label");
    if (!label || label.querySelector(".help-tip")) continue;
    if (label.classList.contains("radio")) { label.insertBefore(tip(text), el); continue; }
    // 세로 칸(이름 위, 입력 아래)에서는 이름과 ?를 한 줄로 묶어 이름 바로 옆에 둔다.
    const head = document.createElement("span");
    head.className = "lbl";
    while (label.firstChild && label.firstChild !== el && label.firstChild.nodeType === Node.TEXT_NODE) head.append(label.firstChild);
    head.append(tip(text));
    label.insertBefore(head, label.firstChild);
  }
  $$("#mix thead th").forEach((th, i) => { if (MIX_HELP[i]) th.append(" ", tip(MIX_HELP[i])); });
}
addHelpTips();

// ---- 테마 ----
// 자동(Mac 설정 따름) → 밝게 → 어둡게 순서로 바꾼다. 고른 값은 다음에 켤 때도 쓴다.
const THEMES = { auto: "◐", light: "☀︎", dark: "☾" };
const THEME_NAMES = { auto: "자동(Mac 설정)", light: "밝게", dark: "어둡게" };
const darkQuery = window.matchMedia("(prefers-color-scheme: dark)");
function applyTheme() {
  const pref = localStorage.getItem("theme") || "auto";
  const dark = pref === "dark" || (pref === "auto" && darkQuery.matches);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  $("#theme-toggle").textContent = THEMES[pref];
  $("#theme-toggle").title = `화면 테마: ${THEME_NAMES[pref]}. 눌러서 바꾸기`;
  // 창 바탕도 화면 바탕색에 맞춘다. 크기를 바꾸는 동안이나 캡처에 흰 테두리가 남지 않게 한다.
  const bg = getComputedStyle(document.body).backgroundColor.match(/\d+/g);
  if (bg && window.runtime?.WindowSetBackgroundColour) window.runtime.WindowSetBackgroundColour(+bg[0], +bg[1], +bg[2], 255);
}
$("#theme-toggle").addEventListener("click", () => {
  const order = Object.keys(THEMES);
  const cur = localStorage.getItem("theme") || "auto";
  localStorage.setItem("theme", order[(order.indexOf(cur) + 1) % order.length]);
  applyTheme();
});
darkQuery.addEventListener("change", applyTheme);
applyTheme();

// ---- 사이드바 접기 ----
// 아주 좁은 창(w-tiny)에서는 본문 자리를 위해 늘 접고, 사용자가 고른 값은 넓어지면 되살린다.
function setSidebar(collapsed) {
  localStorage.setItem("sidebarCollapsed", collapsed ? "1" : "");
  applySidebar();
}
function applySidebar() {
  const tiny = document.documentElement.classList.contains("w-tiny");
  const collapsed = tiny || localStorage.getItem("sidebarCollapsed") === "1";
  $(".app").classList.toggle("collapsed", collapsed);
  $("#sidebar-toggle").setAttribute("aria-expanded", String(!collapsed));
  $("#sidebar-toggle").disabled = tiny;
  $("#sidebar-toggle").title = tiny ? "창이 좁아 사이드바를 접어 둡니다" : "사이드바 접기·펼치기 (⌘B)";
}
$("#sidebar-toggle").addEventListener("click", () => setSidebar(!$(".app").classList.contains("collapsed")));
document.addEventListener("keydown", (e) => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "b") { e.preventDefault(); $("#sidebar-toggle").click(); }
});

// ---- 화면 배율 ----
// ⌘+ / ⌘- 로 화면 전체를 키우고 줄인다. ⌘0은 100%로 되돌린다. 다음에 켤 때도 쓴다.
const ZOOMS = [0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2];
function applyZoom(z) {
  document.documentElement.style.zoom = String(z);
  localStorage.setItem("zoom", String(z));
  applyLayout();
}

// ---- 창 크기에 맞춘 배치 ----
// 화면 배율(CSS zoom)을 쓰면 vh와 미디어 쿼리가 배율을 모른다. 100vh가 배율만큼 커지거나 작아져
// 사이드바가 창보다 길거나 짧아지고, 125%에서도 미디어 쿼리는 원래 창 폭으로 판단한다.
// 그래서 배율을 나눈 실제 보이는 폭·높이를 px 변수(--app-h, --app-w)와 폭 단계 클래스로 넣는다.
// 단계: w-narrow(1180 미만, 오른쪽 칸을 아래로), w-tiny(860 미만, 사이드바 접음·여백 줄임).
function applyLayout() {
  const z = parseFloat(localStorage.getItem("zoom")) || 1;
  const w = innerWidth / z, h = innerHeight / z;
  const root = document.documentElement;
  root.style.setProperty("--app-w", `${w}px`);
  root.style.setProperty("--app-h", `${h}px`);
  root.classList.toggle("w-wide", w >= 1800);
  root.classList.toggle("w-narrow", w < 1180);
  root.classList.toggle("w-tiny", w < 860);
  root.classList.toggle("h-short", h < 640);
  root.classList.toggle("h-tiny", h < 480);
  applySidebar();
}
addEventListener("resize", applyLayout);

// ---- 전체 화면·창 상태 ----
// 버튼, ⌃⌘F(Mac), F11(Windows)로 전체 화면을 켜고 끈다. 창 크기가 바뀌면 잠깐 기다렸다가
// 크기·위치를 남겨 다음에 켤 때 그대로 연다(앱을 닫을 때도 남긴다).
async function toggleFullscreen() {
  try {
    const on = await api().ToggleFullscreen();
    $("#fullscreen-toggle").setAttribute("aria-pressed", String(on));
    $("#fullscreen-toggle").title = on ? "전체 화면 끝내기 (⌃⌘F)" : "전체 화면 (⌃⌘F)";
  } catch (e) { toast(`전체 화면 전환 실패: ${errText(e)}`, 4000, true); }
}
$("#fullscreen-toggle").addEventListener("click", toggleFullscreen);
document.addEventListener("keydown", (e) => {
  const macKey = e.metaKey && e.ctrlKey && e.key.toLowerCase() === "f";
  if (macKey || e.key === "F11") { e.preventDefault(); toggleFullscreen(); }
});
let windowSaveTimer = null;
addEventListener("resize", () => {
  clearTimeout(windowSaveTimer);
  windowSaveTimer = setTimeout(() => api().SaveWindowState().catch(() => {}), 800);
});
applyZoom(parseFloat(localStorage.getItem("zoom")) || 1);
document.addEventListener("keydown", (e) => {
  if (!(e.metaKey || e.ctrlKey) || e.altKey) return;
  const cur = parseFloat(localStorage.getItem("zoom")) || 1;
  let i = ZOOMS.findIndex((z) => Math.abs(z - cur) < 0.001);
  if (i < 0) i = ZOOMS.indexOf(1);
  let next = null;
  if (e.key === "=" || e.key === "+") next = ZOOMS[Math.min(ZOOMS.length - 1, i + 1)];
  else if (e.key === "-" || e.key === "_") next = ZOOMS[Math.max(0, i - 1)];
  else if (e.key === "0") next = 1;
  if (next === null) return;
  e.preventDefault();
  applyZoom(next);
  toast(`화면 배율 ${Math.round(next * 100)}%`);
});

// toast는 화면 아래에 잠깐 알림을 띄운다.
let toastTimer = null;
function toast(text, ms = 1800, isErr = false) {
  const t = $("#toast");
  t.textContent = text;
  t.classList.toggle("error", isErr);
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, ms);
}

// ---- 분포 ----
function addMixRow(m = { model: "", hwVersion: "", region: "", factory: "", percent: 100 }) {
  const tr = document.createElement("tr");
  tr.innerHTML = `
    <td><input data-k="model" list="models" placeholder="고르거나 입력" value="${esc(m.model)}"></td>
    <td><input data-k="hwVersion" list="hws" placeholder="고르거나 입력" value="${esc(m.hwVersion)}"></td>
    <td><input data-k="region" value="${esc(m.region)}"></td>
    <td><input data-k="factory" list="factories" placeholder="고르거나 입력" value="${esc(m.factory)}"></td>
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
  const phases = Math.max(1, Math.min(parseInt(f.elements.phases.value || "1", 10) || 1, Math.max(count, 1)));
  const perPhase = Math.ceil(count / phases);
  $("#phases-out").textContent = phases > 1 ? `${phases}단계 · 단계당 ${perPhase.toLocaleString()}대` : "1단계 (나누지 않음)";
  f.elements.phaseLoadPercent.closest("label").classList.toggle("off", phases <= 1);
  const secs = rate > 0 ? Math.ceil(count / rate) : 0;
  const t = secs >= 60 ? `${Math.floor(secs / 60)}분 ${secs % 60}초` : `${secs}초`;
  const wait = phases > 1 && parseInt(f.elements.phaseLoadPercent.value || "0", 10) > 0 ? " + 단계 사이 대기(최대 5분씩)" : "";
  $("#launch-est").textContent = count > 0
    ? `${count.toLocaleString()}대 · 띄우는 데 약 ${t}${wait} · 메모리 상한 합 ${bytes(count * mem * 1024 * 1024)} · ${dur ? dur + "분 뒤 자동 멈춤" : "끝없음"}`
    : "";
}
$("#launch-form").addEventListener("input", updateLaunchHints);
$("#mix-add").addEventListener("click", () => addMixRow({ model: "", hwVersion: "", region: "", factory: "", percent: 0 }));

// ---- 띄우기 값 ----
const numFields = ["count", "checkInInterval", "ratePerSecond", "phases", "phaseLoadPercent", "durationMinutes", "memoryMb", "installDelaySeconds"];

function readSpec() {
  const f = $("#launch-form");
  const spec = {};
  for (const el of f.elements) {
    if (!el.name) continue;
    spec[el.name] = el.disabled ? "" : el.value.trim();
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
  updateLocationFields();
  updateLaunchHints();
}

// 위치 모드마다 쓰는 칸만 켠다. route·roam은 위도·경도를 쓰지 않고, 반경·속도는 그 모드에서만 쓴다.
// 꺼진 칸은 값을 남겨 두되 띄울 때 보내지 않는다(readSpec).
const LOCATION_FIELDS = {
  latitude: ["fixed", "wander"],
  longitude: ["fixed", "wander"],
  wanderRadiusKm: ["wander"],
  routeSpeedKmh: ["route"],
  roamSpeedKmh: ["roam"],
};
function updateLocationFields() {
  const f = $("#launch-form");
  const mode = f.elements.locationMode.value || "fixed";
  for (const [name, modes] of Object.entries(LOCATION_FIELDS)) {
    const el = f.elements[name];
    const on = modes.includes(mode);
    el.disabled = !on;
    el.closest("label").classList.toggle("off", !on);
    el.title = on ? "" : `${mode} 모드에서는 쓰지 않음`;
  }
}
$("#launch-form").elements.locationMode.addEventListener("change", updateLocationFields);

// 띄우기 기본값이다. agent 버전을 비우면 앱이 GHCR 최신 버전을 쓴다.
const DEFAULT_SPEC = {
  title: "LoadTest", count: 10, durationMinutes: 30, agentVersion: "",
  initialVersion: "1.0.0", checkInInterval: 30, ratePerSecond: 5, phases: 1, phaseLoadPercent: 70, memoryMb: 64, cpus: 0.2, installDelaySeconds: 0,
  locationMode: "fixed", latitude: "", longitude: "", wanderRadiusKm: "", routeSpeedKmh: "", roamSpeedKmh: "",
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
  if (!name) return alertMsg("#launch-msg", "프리셋 이름을 넣어 주십시오", true);
  try {
    await api().SavePreset(name, readSpec());
    await loadPresets();
    $("#preset").value = name;
    alertMsg("#launch-msg", `프리셋 ${name} 저장됨`);
  } catch (e) { alertMsg("#launch-msg", errText(e), true); }
});
$("#preset-delete").addEventListener("click", async () => {
  const name = $("#preset").value;
  if (!name || !(await ask(`프리셋 ${name}을 지울까요?`, "지우기"))) return;
  try {
    await api().DeletePreset(name);
    await loadPresets();
    $("#preset-name").value = "";
    alertMsg("#launch-msg", `프리셋 ${name} 삭제됨`);
  } catch (e) { alertMsg("#launch-msg", errText(e), true); }
});

// alertMsg는 화면 안의 메시지 줄에 쓴다. 그 줄이 지금 안 보이거나(다른 화면, 스크롤 밖)
// 방금 누른 버튼과 다른 카드에 있으면 위쪽 알림으로도 띄워 누른 결과를 놓치지 않게 한다.
function alertMsg(sel, text, isErr = false) {
  const el = $(sel);
  el.textContent = text;
  el.classList.toggle("error", isErr);
  el.classList.toggle("note", !isErr && !!text);
  const far = pressed && Date.now() - pressed.at < 10 * 60e3 && pressed.b.isConnected && pressed.b.closest(".card") !== el.closest(".card");
  if (text && (!inView(el) || far)) toast(text, isErr ? 5000 : 2500, isErr);
}
function inView(el) {
  if (!el.offsetParent) return false;
  const r = el.getBoundingClientRect();
  return r.bottom > 0 && r.top < innerHeight;
}

// ---- 띄우기 ----
$("#launch").addEventListener("click", async () => {
  if (!$("#launch-form").reportValidity()) return;
  const spec = readSpec();
  const sum = spec.mix.reduce((a, m) => a + m.percent, 0);
  if (sum !== 100) return alertMsg("#launch-msg", `분포 비율 합이 ${sum}%입니다. 100으로 맞춰 주십시오`, true);
  const ver = spec.agentVersion || "최신";
  const phaseText = spec.phases > 1
    ? `${spec.phases}단계로 나눠${spec.phaseLoadPercent > 0 ? ` (단계 사이 io CPU 부하 ${spec.phaseLoadPercent}% 이하·재시작 0까지, 최대 5분 대기)` : ""} `
    : "";
  if (!(await ask(`${spec.count}대를 ${phaseText}초당 ${spec.ratePerSecond}대씩 띄울까요? (agent ${ver}, ${spec.durationMinutes ? spec.durationMinutes + "분 뒤 자동 멈춤" : "끝없음"})`, "띄우기"))) return;
  $("#launch").disabled = true;
  try {
    const batch = await api().Launch(spec);
    alertMsg("#launch-msg", `묶음 ${batch} 띄우는 중. 진행은 아래, 차량은 차량 화면에서 봅니다`);
  } catch (e) {
    alertMsg("#launch-msg", errText(e), true);
    $("#launch").disabled = false;
  }
});

window.runtime.EventsOn("launch:progress", (p) => {
  const pct = p.total ? Math.round((p.started + p.failed) * 100 / p.total) : 100;
  const errs = p.errors || [];
  const st = p.canceled ? `<span class="badge warn">중단됨</span>`
    : p.done ? (p.failed ? `<span class="badge warn">끝 · 실패 있음</span>` : `<span class="badge ok">끝</span>`)
    : p.waiting ? `<span class="badge busy">다음 단계 대기</span>`
    : `<span class="badge busy">띄우는 중</span>`;
  const phase = p.phases > 1 ? ` · ${p.phase}/${p.phases}단계` : "";
  const load = p.loadPercent >= 0 ? ` · io CPU 부하 ${p.loadPercent.toFixed(0)}%` : p.waiting ? " · io 부하 읽는 중" : "";
  const pin = p.pinnedHost ? ` · 이름 고정${p.pinnedFixed ? "(접속 주소 고정)" : ""} ${esc(p.pinnedHost)}` : " · 이름 고정 안 됨(Docker DNS)";
  const restarting = p.restarting >= 0 && (p.waiting || p.restarting > 0) ? ` · 재시작 중 ${p.restarting.toLocaleString()}대` : "";
  const cancelBtn = p.done ? "" : `<button type="button" class="danger" data-cancel-launch="${esc(p.batch)}">띄우기 중단</button>`;
  $("#launch-progress").innerHTML = `
    <div class="progress-head"><b>${esc(p.batch)}</b> ${st}
      <span class="sub">${(p.started + p.failed).toLocaleString()} / ${p.total.toLocaleString()} · 성공 ${p.started.toLocaleString()} · 실패 ${p.failed.toLocaleString()}${phase}${load}${restarting}${pin}</span>
      ${cancelBtn}</div>
    <div class="meter big"><i style="width:${pct}%"></i></div>
    ${errs.length ? `<details class="errs"><summary>오류 ${errs.length}건</summary>${errs.slice(-50).map((e) => `<div class="error">${esc(e)}</div>`).join("")}</details>` : ""}`;
  if (p.done) $("#launch").disabled = false;
});

// 띄우기 중단: 남은 차량을 띄우지 않는다. 이미 뜬 차량은 현황에서 멈추거나 지운다.
$("#launch-progress").addEventListener("click", async (e) => {
  const b = e.target.closest("[data-cancel-launch]");
  if (!b) return;
  if (!(await ask(`${b.dataset.cancelLaunch} 띄우기를 중단할까요? 이미 뜬 차량은 그대로 돕니다.`, "중단"))) return;
  b.disabled = true;
  await api().CancelLaunch(b.dataset.cancelLaunch);
});

// ---- 현황 ----
// 갱신이 도는 중에 또 부르면(지금 갱신, 멈추기 뒤 갱신) 버리지 않고 끝난 뒤 한 번 더 읽는다.
// 차량이 수천 대면 한 번에 몇 초 걸려, 버리면 방금 한 동작이 다음 주기까지 안 보인다.
async function refresh() {
  if (state.refreshing) { state.refreshAgain = true; return; }
  state.refreshing = true;
  state.refreshAgain = false;
  $("#refresh-now").classList.add("spinning");
  try {
    const s = await api().StatusFor(wantParts());
    state.snapshot = s;
    applyRefreshRule(s.refresh);
    $("#conn").textContent = `io 연결됨 · ${new Date().toLocaleTimeString("ko-KR", { hour12: false })}`;
    $("#conn").title = "마지막 갱신 시각";
    $("#conn").classList.remove("error");
    $("#conn").classList.add("ok");
    renderHost(s.host);
    renderBatches(s.batches || []);
    renderVehicles(s.vehicles || []);
    renderBatchOptions(s.batches || []);
    renderHeatmaps();
    window.campaignShared?.(s);
    renderClients(s);
    renderFwModels();
    updatePageSub();
    $("#vehicle-ids").innerHTML = (s.vehicles || []).map((v) => `<option value="${esc(v.id)}">`).join("");
  } catch (e) {
    $("#io-fab").dataset.level = "crit";
    $("#io-fab-text").textContent = "연결 실패";
    $("#conn").textContent = "io 연결 실패";
    $("#conn").title = errText(e);
    $("#conn").classList.remove("ok");
    $("#conn").classList.add("error");
  } finally {
    state.refreshing = false;
    $("#refresh-now").classList.remove("spinning");
    if (state.refreshAgain) refresh();
    else startTimer();
  }
}

// NIC_MBPS는 io 유선 NIC 속도를 못 읽었을 때 쓰는 100% 기준이다(1 Gbps).
const NIC_MBPS = 1000;

// meter는 값 카드에 사용률 막대를 붙인다. 70% 이상은 주의, 90% 이상은 위험으로
// 색과 글자를 함께 바꾼다(색만으로 구분하지 않음). big을 주면 큰 글자를 비율 대신 그 값으로 쓴다.
function meter(label, pct, text, big, hint = "") {
  const p = Math.max(0, Math.min(100, pct || 0));
  const level = p >= 90 ? "crit" : p >= 70 ? "warn" : "ok";
  const tag = level === "crit" ? `<span class="lvl crit">▲ 위험</span>` : level === "warn" ? `<span class="lvl warn">▲ 주의</span>` : "";
  return `<div class="card meter-card lv-${level}" title="${esc(hint || `${label} ${p.toFixed(0)}%`)}">
    <div class="k">${esc(label)} ${tag}</div>
    <div class="v"><span class="pct">${big ?? `${p.toFixed(0)}%`}</span> <span class="sub">${text}</span></div>
    <div class="meter" role="meter" aria-label="${esc(label)}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${p.toFixed(0)}"><i style="width:${p}%"></i></div>
  </div>`;
}

function renderHost(h) {
  let rx = null, tx = null;
  // 유선 NIC 수가 바뀌었거나 카운터가 처음부터 다시 셌으면(재부팅) 이번엔 계산하지 않는다.
  const sameNICs = state.prevHost && (state.prevHost.nics || []).join() === (h.nics || []).join();
  if (sameNICs && h.time > state.prevHost.time && h.netRxBytes >= state.prevHost.netRxBytes && h.netTxBytes >= state.prevHost.netTxBytes) {
    const dt = h.time - state.prevHost.time;
    rx = (h.netRxBytes - state.prevHost.netRxBytes) * 8 / dt / 1e6;
    tx = (h.netTxBytes - state.prevHost.netTxBytes) * 8 / dt / 1e6;
  }
  state.prevHost = h;
  const memUsed = h.memTotalBytes - h.memAvailBytes;
  const pct = (a, b) => (b > 0 ? (a * 100) / b : 0);
  // 유선 NIC만 센다(USB 무선·tailscale0·Docker 가상 장치 제외). 기준은 링크 속도다.
  const nics = (h.nics || []).join("+");
  const speed = h.netSpeedMbps > 0 ? h.netSpeedMbps : NIC_MBPS;
  const speedText = speed >= 1000 ? `${speed / 1000}Gbps` : `${speed}Mbps`;
  const netLabel = "유선 네트워크";
  const net = !nics
    ? `<div class="card"><div class="k">유선 네트워크</div><div class="v">-</div><div class="sub">켜진 유선 NIC 없음</div></div>`
    : rx === null
    ? `<div class="card" title="${esc(nics)} · ${speedText} 기준"><div class="k">${esc(netLabel)}</div><div class="v">-</div><div class="sub">다음 갱신 때 계산</div></div>`
    : meter(netLabel, pct(Math.max(rx, tx), speed), `수신 ${rx.toFixed(0)} · 송신 ${rx >= 0 ? tx.toFixed(0) : "-"} Mbps`, undefined, `${nics} · ${speedText} 기준`);
  // 띄우기 화면에도 같은 내용을 그린다. 같은 현황 결과를 쓰므로 io 조회는 늘지 않는다.
  const html = `
    ${meter("CPU 부하", pct(h.load1, h.cpus), `${h.load1.toFixed(2)} / ${h.cpus}코어`, undefined, "1분 평균 부하 ÷ 코어 수")}
    ${meter("메모리", pct(memUsed, h.memTotalBytes), `${bytes(memUsed)} / ${bytes(h.memTotalBytes)}`)}
    ${meter("디스크", pct(h.diskUsedBytes, h.diskTotalBytes), `${bytes(h.diskUsedBytes)} / ${bytes(h.diskTotalBytes)}`, undefined, "Docker 저장 위치 기준")}
    ${net}
    ${tempCard(h)}
    ${vehicleCard(state.snapshot.vehicles || [])}`;
  $("#host").innerHTML = html;
  const lh = $("#launch-host");
  if (lh) lh.innerHTML = html;
  renderIoPanel(h, pct(h.load1, h.cpus), pct(memUsed, h.memTotalBytes), pct(h.diskUsedBytes, h.diskTotalBytes), html);
  // 접었을 때 머리에 남기는 한 줄 요약
  const vs = state.snapshot.vehicles || [];
  $("#host-mini").textContent = `CPU ${pct(h.load1, h.cpus).toFixed(0)}% · 메모리 ${pct(memUsed, h.memTotalBytes).toFixed(0)}% · 디스크 ${pct(h.diskUsedBytes, h.diskTotalBytes).toFixed(0)}% · 차량 ${vs.filter((v) => v.container === "running").length.toLocaleString()} / ${vs.length.toLocaleString()}대`;
}

// ---- io 현황 플로팅 버튼 ----
// 어느 화면에서든 오른쪽 아래 버튼으로 io 현황을 펼친다. 홈과 같은 현황 결과를 그리므로 io 조회는 늘지 않는다.
// 버튼 점은 CPU·메모리·디스크 중 가장 나쁜 값의 단계 색이다.
function renderIoPanel(h, cpu, mem, disk, html) {
  const worst = Math.max(cpu, mem, disk);
  const fab = $("#io-fab");
  fab.dataset.level = worst >= 90 ? "crit" : worst >= 70 ? "warn" : "ok";
  $("#io-fab-text").textContent = `CPU ${cpu.toFixed(0)}% · RAM ${mem.toFixed(0)}%`;
  $("#io-panel-body").innerHTML = html;
  $("#io-panel-time").textContent = `${new Date().toLocaleTimeString("ko-KR", { hour12: false })} 갱신`;
}
// ---- 접속한 앱 ----
// 앱마다 30초에 한 번 io에 알린다(share.go). 90초 넘게 소식이 없으면 끊긴 것으로 본다.
const CLIENT_STALE = 90;
const OS_NAMES = { darwin: "macOS", windows: "Windows", linux: "Linux" };
function renderClients(snap) {
  const now = snap.host?.time || Math.floor(Date.now() / 1000);
  const me = state.owner || "";
  const mine = state.appVersion || "";
  const list = (snap.clients || []).map((c) => ({ ...c.doc, age: Math.max(0, now - c.modTime) }))
    .filter((c) => c.owner)
    .sort((a, b) => (a.owner === me ? -1 : b.owner === me ? 1 : a.age - b.age));
  const live = list.filter((c) => c.age < CLIENT_STALE);
  $("#clients-count").textContent = `${live.length}개 접속`;
  $("#clients-count").className = `badge ${live.length > 1 ? "busy" : ""}`;
  $("#clients-list").innerHTML = list.length ? list.map((c) => {
    const off = c.age >= CLIENT_STALE;
    const other = mine && c.version && c.version !== mine;
    return `<li class="${off ? "off" : ""}"><span class="dot ${off ? "" : "on"}"></span>
      <span class="who"><span class="who-name"><b>${esc(c.owner)}</b>${c.owner === me ? '<span class="badge">이 앱</span>' : ""}</span><small>${esc(OS_NAMES[c.os] || c.os || "")} · v${esc(c.version || "-")}${c.scenario ? ` · 시나리오 ${esc(c.scenario)} 실행 중` : ""}</small></span>
      ${other ? '<span class="badge warn" title="이 앱과 버전이 다릅니다">다른 버전</span>' : ""}
      ${clientRefreshCell(c, off)}
      <span class="muted small">${off ? `끊김 · ${agoText(c.age)}` : agoText(c.age)}</span></li>`;
  }).join("") : '<li class="muted">아직 알린 앱이 없습니다</li>';
  $("#io-panel-clients").innerHTML = live.length ? `<b>접속한 앱 ${live.length}개</b> <span class="muted">${live.map((c) => esc(c.owner)).join(" · ")}</span>` : "";
}
// clientRefreshCell은 앱 줄 끝의 새로고침 주기다. hyn128 계정이면 고를 수 있고, 아니면 지정된 값만 보인다.
const CLIENT_REFRESH = [5, 10, 15, 30, 60, 120, 300];
function clientRefreshCell(c, off) {
  const rule = state.refreshRule && state.refreshRule.by === REFRESH_ADMIN ? state.refreshRule.clients || {} : {};
  const cur = rule[c.owner] || 0;
  if (!state.isRefreshAdmin) return cur ? `<span class="badge busy" title="${REFRESH_ADMIN}이 정한 갱신 주기">${secText(cur)}마다</span>` : "";
  return `<select class="client-refresh" data-owner="${esc(c.owner)}" aria-label="${esc(c.owner)} 갱신 주기" ${off ? "disabled" : ""}>
    <option value="0">각자 설정</option>${CLIENT_REFRESH.map((s) => `<option value="${s}" ${s === cur ? "selected" : ""}>${secText(s)}마다</option>`).join("")}</select>`;
}
$("#clients-list").addEventListener("change", async (e) => {
  const sel = e.target.closest(".client-refresh");
  if (!sel) return;
  sel.disabled = true;
  try {
    await api().SetClientRefresh(sel.dataset.owner, parseInt(sel.value, 10) || 0);
    toast(`${sel.dataset.owner} 갱신 주기 ${sel.value === "0" ? "각자 설정으로" : `${secText(Number(sel.value))}마다로`} 바뀜`);
    refresh();
  } catch (err) {
    await ask(`갱신 주기 바꾸기 실패: ${errText(err)}`, "닫기");
  } finally { sel.disabled = false; }
});
api().IsRefreshAdmin?.().then((ok) => {
  state.isRefreshAdmin = !!ok;
  $("#clients-admin").hidden = !ok;
  if (state.snapshot) renderClients(state.snapshot);
}).catch(() => {});

function agoText(s) {
  if (s < 60) return `${s}초 전`;
  if (s < 3600) return `${Math.floor(s / 60)}분 전`;
  return `${Math.floor(s / 3600)}시간 전`;
}
api().ScenarioOwner?.().then((o) => { state.owner = o; }).catch(() => {});
api().AppVersion?.().then((v) => { state.appVersion = v; }).catch(() => {});

function setIoPanel(open) {
  $("#io-panel").hidden = !open;
  $("#io-fab").setAttribute("aria-expanded", String(open));
  localStorage.setItem("ioPanel", open ? "1" : "0");
}
$("#io-fab").addEventListener("click", () => setIoPanel($("#io-panel").hidden));
$("#io-panel-close").addEventListener("click", () => setIoPanel(false));
$("#io-panel-refresh").addEventListener("click", () => {
  if (state.refreshing) toast("갱신 중입니다. 끝나면 한 번 더 읽습니다");
  refresh();
});
document.addEventListener("keydown", (e) => { if (e.key === "Escape" && !$("#io-panel").hidden) setIoPanel(false); });
setIoPanel(localStorage.getItem("ioPanel") === "1");

// TEMP_CRIT_C는 CPU가 위험 온도를 알려 주지 않을 때 쓰는 기준이다(Intel 데스크톱 TjMax 100°C).
const TEMP_CRIT_C = 100;

// tempCard는 CPU 패키지 온도를 위험 온도 대비 비율로 보인다. 70%·90%에서
// 주의·위험이 되니 위험 온도 100°C면 70°C·90°C다.
function tempCard(h) {
  if (!(h.tempC > 0)) {
    return `<div class="card"><div class="k">CPU 온도</div><div class="v">-</div><div class="sub">온도 센서 읽기 실패</div></div>`;
  }
  const crit = h.tempCritC > 0 ? h.tempCritC : TEMP_CRIT_C;
  return meter("CPU 온도", (h.tempC * 100) / crit, `위험 ${crit.toFixed(0)}°C`, `${h.tempC.toFixed(0)}°C`);
}

function vehicleCard(vs) {
  const running = vs.filter((v) => v.container === "running").length;
  return `<div class="card meter-card lv-ok vehicles-card" title="실행 중 / 전체">
    <div class="k">차량</div>
    <div class="v"><span class="pct">${running.toLocaleString()}대</span> <span class="sub">전체 ${vs.length.toLocaleString()}대</span></div>
    <div class="meter ok"><i style="width:${vs.length ? (running * 100) / vs.length : 0}%"></i></div></div>`;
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

// 묶음 멈추기·켜기·지우기가 도는 동안 묶음 카드에 보일 말이다. 2,500대를 멈추면 몇 분 걸리고,
// 그동안 아직 도는 차량은 체크인을 계속하므로 진행 중임을 카드에 남긴다.
const BUSY_TEXT = { stop: "멈추는 중", start: "켜는 중", delete: "지우는 중", clear: "서버 기록 지우는 중", fwclear: "펌웨어 파일 지우는 중", reset: "상태 지우는 중" };
state.busy = {};
function busyBadge(b) {
  const act = state.busy[b.name];
  if (!act) return "";
  const left = act === "stop" ? ` · 실행 ${b.running.toLocaleString()} 남음` : "";
  return `<span class="badge busy"><i class="spin" aria-hidden="true"></i>${BUSY_TEXT[act]}${left}</span>`;
}

function renderBatches(batches) {
  $("#batch-head").textContent = batches.length ? `묶음 ${batches.length}개` : "묶음";
  if (!batches.length) {
    $("#batches").innerHTML = `<div class="card empty">띄운 묶음이 없습니다. 차량 화면의 차량 띄우기로 시작합니다.</div>`;
    return;
  }
  $("#batches").innerHTML = batches.map((b) => {
    const done = b.succeeded + b.failed;
    const target = Math.max(b.target || 0, b.total);
    const sp = target ? (b.succeeded * 100) / target : 0;
    const fp = target ? (b.failed * 100) / target : 0;
    const launching = target > b.total ? ` · 목표 ${target.toLocaleString()}` : "";
    const folded = batchFolded(b.name);
    return `<article class="batch${folded ? " folded" : ""}" data-name="${esc(b.name)}">
      <header>
        <button type="button" class="batch-fold" aria-expanded="${!folded}" title="${folded ? "펼치기" : "접기"}" aria-label="${esc(b.name)} ${folded ? "펼치기" : "접기"}"><i class="chev-ud" aria-hidden="true"></i></button>
        <b>${esc(b.name)}</b>
        ${folded ? `<span class="batch-mini">성공 ${b.succeeded.toLocaleString()} · 실패 ${b.failed.toLocaleString()}</span>` : ""}
        ${badge(`실행 ${b.running.toLocaleString()} / ${b.total.toLocaleString()}${launching}`, b.running === b.total ? "ok" : "warn")}
        ${b.restarts ? badge(`재시작 ${b.restarts}`, "warn") : ""}
        ${busyBadge(b)}
        <span class="actions${state.busy[b.name] ? " busy" : ""}" data-batch="${esc(b.name)}">
          <button data-act="report">결과 요약</button>
          <button data-act="stop">멈추기</button>
          <button data-act="start">켜기</button>
          <button data-act="reset" title="차량을 멈추고 상태·받은 펌웨어를 지운 뒤 다시 켭니다. 시작 버전으로 돌아갑니다">상태 지우기</button>
          <button data-act="fwclear" title="컨테이너는 그대로 두고 차량이 받은 펌웨어 파일만 지웁니다">펌웨어 파일 지우기</button>
          <button data-act="clear" title="컨테이너는 그대로 두고 OTA 서버 DB의 차량 기록만 지웁니다">서버 기록 지우기</button>
          <button data-act="delete" class="danger">지우기</button>
        </span>
      </header>
      <div class="split" role="img" aria-label="성공 ${b.succeeded}, 실패 ${b.failed}, 목표 ${target}">
        <i class="s" style="width:${sp}%"></i><i class="f" style="width:${fp}%"></i>
      </div>
      <p class="result-line"><span class="s">성공 ${b.succeeded.toLocaleString()}</span><span class="f">실패 ${b.failed.toLocaleString()}</span><span class="muted">결과 없음 ${(b.total - done).toLocaleString()}</span></p>
      <dl>
        <div><dt>상태</dt><dd>${countBadges(b.byStatus, (k) => STATUS_CLASS[k] ?? "")}</dd></div>
        <div><dt>버전</dt><dd>${countBadges(b.byVersion)}</dd></div>
        ${b.failed ? `<div><dt>실패 이유</dt><dd>${countBadges(b.byFailure, () => "bad")}</dd></div>` : ""}
      </dl>
    </article>`;
  }).join("");
  $$("#batches .actions button").forEach((btn) => btn.addEventListener("click", () => batchAction(btn.closest(".actions").dataset.batch, btn.dataset.act, btn)));
  $$("#batches .batch-fold").forEach((btn) => btn.addEventListener("click", () => {
    const name = btn.closest(".batch").dataset.name;
    setBatchFolded(name, !batchFolded(name));
    renderBatches(state.snapshot?.batches || []);
  }));
  const all = batches.length && batches.every((b) => batchFolded(b.name));
  $("#batch-fold-all").textContent = all ? "모두 펼치기" : "모두 접기";
  $("#batch-fold-all").hidden = !batches.length;
}

// ---- 접기·펼치기 ----
// 묶음 카드는 이름마다, 홈 현황 카드는 한 번에 접는다. 상태는 앱을 다시 켜도 남는다.
function foldedBatches() { return JSON.parse(localStorage.getItem("batchFolded") || "[]"); }
function batchFolded(name) { return foldedBatches().includes(name); }
function setBatchFolded(name, on) {
  const rest = foldedBatches().filter((n) => n !== name);
  localStorage.setItem("batchFolded", JSON.stringify(on ? [...rest, name] : rest));
}
$("#batch-fold-all").addEventListener("click", () => {
  const batches = state.snapshot?.batches || [];
  const fold = !batches.every((b) => batchFolded(b.name));
  batches.forEach((b) => setBatchFolded(b.name, fold));
  renderBatches(batches);
});
function applyFold(sec) {
  const folded = localStorage.getItem(`fold:${sec.dataset.fold}`) === "1";
  sec.classList.toggle("folded", folded);
  const btn = sec.querySelector(".fold-btn");
  btn.setAttribute("aria-expanded", String(!folded));
  btn.querySelector("span").textContent = folded ? "펼치기" : "접기";
}
$$(".foldable").forEach((sec) => {
  applyFold(sec);
  sec.querySelector(".fold-btn").addEventListener("click", () => {
    localStorage.setItem(`fold:${sec.dataset.fold}`, sec.classList.contains("folded") ? "0" : "1");
    applyFold(sec);
  });
});

// clearAsk는 서버 기록만 지울 때 묻는 글이다. what은 묶음 이름이나 "N대"다.
function clearAsk(what) {
  return `${what}의 컨테이너는 그대로 두고 OTA 서버 DB에서 차량 기록(업데이트 결과·이벤트 포함)만 지울까요? 켜져 있는 차량은 다음 체크인 때 다시 등록됩니다. 되돌릴 수 없습니다.`;
}

// fwClearAsk·fwClearText는 차량 컨테이너 안 펌웨어 파일을 지울 때 묻는 글과 결과 글이다.
function fwClearAsk(what) {
  return `${what} 컨테이너 안에 받은 펌웨어 파일(downloads·firmware 폴더)을 지울까요? 컨테이너·상태·현재 버전은 그대로이고, 업데이트 중인 차량은 건너뜁니다.`;
}
function fwClearText(r) {
  const mb = (r.freedKB / 1024).toLocaleString(undefined, { maximumFractionDigits: 1 });
  const busy = r.busy?.length ? ` · 업데이트 중이라 건너뜀 ${r.busy.length}대` : "";
  const gone = r.missing ? ` · 볼륨 없음 ${r.missing}대` : "";
  return `펌웨어 파일 ${r.cleared.toLocaleString()}대에서 ${mb}MB 지움${busy}${gone}`;
}

// resetAsk·resetText는 차량 상태를 지울 때 묻는 글과 결과 글이다.
function resetAsk(what) {
  return `${what}을(를) 멈추고 상태 파일과 받은 펌웨어를 지운 뒤 다시 켤까요? 차량은 시작 버전·대기 상태로 돌아갑니다. 서버 기록은 그대로이고, 되돌릴 수 없습니다.`;
}
function resetText(r) {
  const gone = r.missing ? ` · 볼륨 없음 ${r.missing}대` : "";
  return `상태 ${r.reset.toLocaleString()}대 지움 · 다시 켬 ${r.restarted.toLocaleString()}대${gone}`;
}

// askReport는 결과 요약 범위(묶음, 모든 캠페인·시나리오·캠페인)를 고르게 한다.
// 고르지 않고 닫으면 null이다.
async function askReport(batch) {
  const box = $("#report-modal");
  const sel = $("#report-batch"), scen = $("#report-scenario"), list = $("#report-campaigns"), note = $("#report-note");
  const names = (state.snapshot?.batches || []).map((b) => b.name);
  sel.innerHTML = `<option value="">모든 묶음</option>` + names.map((n) => `<option value="${esc(n)}"${n === batch ? " selected" : ""}>${esc(n)}</option>`).join("");
  let kind = "all";
  const setKind = (k) => {
    kind = k;
    box.querySelectorAll("#report-kind button").forEach((b) => b.classList.toggle("on", b.dataset.k === k));
    scen.hidden = k !== "scenario";
    list.hidden = k !== "campaign";
  };
  setKind("all");
  scen.innerHTML = ""; list.innerHTML = ""; note.textContent = "시나리오·캠페인 불러오는 중…";
  box.hidden = false;
  let scopes = { scenarios: [], campaigns: [] };
  api().ReportScopes().then((r) => {
    scopes = r;
    const sc = r.scenarios || [];
    scen.innerHTML = sc.length ? sc.map((x, i) => `<option value="${i}">${esc(x.title)} · ${new Date(x.startedAt).toLocaleString(undefined, { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false })} · 캠페인 ${x.campaignIds.length}개 · ${esc(x.owner)}</option>`).join("")
      : `<option value="" disabled selected>캠페인을 등록한 시나리오 실행이 없습니다</option>`;
    const cs = r.campaigns || [];
    list.innerHTML = cs.length ? cs.map((c) => `<label><input type="checkbox" value="${c.campaignId}"> #${c.campaignId} ${esc(c.name)} <small>${esc(c.model)} · ${esc(c.targetVersion)} · ${esc(c.status)}</small></label>`).join("")
      : `<p class="muted">${esc(r.campaignError ? "캠페인 목록을 읽지 못했습니다" : "캠페인이 없습니다")}</p>`;
    note.textContent = r.campaignError ? `캠페인 목록을 읽지 못함: ${r.campaignError}` : "";
  }).catch((e) => { note.textContent = errText(e); });
  return new Promise((resolve) => {
    const done = (v) => { box.hidden = true; $("#report-ok").onclick = null; $("#report-cancel").onclick = null; box.onkeydown = null; box.onclick = null; resolve(v); };
    $("#report-kind").onclick = (e) => { const b = e.target.closest("button[data-k]"); if (b) setKind(b.dataset.k); };
    $("#report-cancel").onclick = () => done(null);
    box.onkeydown = (e) => { if (e.key === "Escape") done(null); };
    box.onclick = (e) => { if (e.target === box) done(null); };
    $("#report-ok").onclick = () => {
      const req = { batch: sel.value, campaignIds: [], label: "" };
      if (kind === "scenario") {
        const x = (scopes.scenarios || [])[Number(scen.value)];
        if (!x) { note.textContent = "시나리오를 골라 주십시오"; return; }
        req.campaignIds = x.campaignIds; req.label = x.title;
      }
      if (kind === "campaign") {
        req.campaignIds = [...list.querySelectorAll("input:checked")].map((i) => Number(i.value));
        if (!req.campaignIds.length) { note.textContent = "캠페인을 하나 이상 골라 주십시오"; return; }
        if (req.campaignIds.length === 1) {
          const c = (scopes.campaigns || []).find((c) => c.campaignId === req.campaignIds[0]);
          if (c) req.label = c.name;
        }
      }
      done(req);
    };
    $("#report-ok").focus();
  });
}

async function batchAction(batch, act, btn) {
  const msg = state.tab === "home" ? "#status-msg-home" : "#status-msg";
  if (act === "stop" && !(await ask(`${batch}의 컨테이너를 모두 멈출까요? 상태와 받은 펌웨어는 남습니다.`, "멈추기"))) return;
  if (act === "delete" && !(await ask(`${batch}의 컨테이너와 상태를 지우고, 서버 DB에서도 차량을 지울까요? 되돌릴 수 없습니다.`, "지우기"))) return;
  if (act === "clear" && !(await ask(clearAsk(batch), "서버 기록 지우기"))) return;
  if (act === "fwclear" && !(await ask(fwClearAsk(batch), "펌웨어 파일 지우기"))) return;
  if (act === "reset" && !(await ask(resetAsk(batch), "상태 지우기"))) return;
  if (btn) btn.disabled = true;
  if (BUSY_TEXT[act]) {
    state.busy[batch] = act;
    if (state.snapshot) renderBatches(state.snapshot.batches || []);
  }
  alertMsg(msg, `${batch} ${BUSY_TEXT[act] || "처리 중"}…`);
  try {
    if (act === "stop") await api().StopBatch(batch);
    if (act === "start") await api().StartBatch(batch);
    if (act === "delete") {
      alertMsg(msg, `${batch} 지우는 중… (${DELETE_CHUNK}대씩)`);
      const server = await api().DeleteBatch(batch);
      alertMsg(msg, `${batch} 삭제됨. ${server}`);
      refresh();
      return;
    }
    if (act === "clear") {
      const server = await api().ClearServerBatch(batch);
      alertMsg(msg, `${batch} 서버 기록: ${server}`);
      return;
    }
    if (act === "fwclear") {
      alertMsg(msg, `${batch} ${fwClearText(await api().ClearFirmwareBatch(batch))}`);
      return;
    }
    if (act === "reset") {
      alertMsg(msg, `${batch} ${resetText(await api().ResetStateBatch(batch))}`);
      refresh();
      return;
    }
    if (act === "report") {
      const req = await askReport(batch);
      if (!req) { alertMsg(msg, ""); return; }
      alertMsg(msg, "결과 요약 만드는 중…");
      const path = await api().ExportReportFor(req);
      alertMsg(msg, `결과 저장됨: ${path}`);
      return;
    }
    alertMsg(msg, `${batch} ${act === "stop" ? "멈춤" : "켜짐"}`);
    refresh();
  } catch (e) { alertMsg(msg, errText(e), true); } finally {
    if (btn) btn.disabled = false;
    if (state.busy[batch]) {
      delete state.busy[batch];
      if (state.snapshot) renderBatches(state.snapshot.batches || []);
    }
  }
}

function renderBatchOptions(batches) {
  const cur = $("#filter-batch").value;
  const all = (state.snapshot?.vehicles || []).length;
  $("#batch-chips").innerHTML = `<button data-b="" class="${cur ? "" : "on"}">전체 ${all.toLocaleString()}</button>` +
    batches.map((b) => `<button data-b="${esc(b.name)}" class="${cur === b.name ? "on" : ""}">${esc(b.name)} ${b.total.toLocaleString()}</button>`).join("");
  for (const sel of ["#filter-batch", "#err-batch", "#ft-batch", "#ft-batch2"]) {
    const el = $(sel);
    const cur = el.value;
    const first = sel === "#filter-batch" ? `<option value="">전체</option>` : "";
    el.innerHTML = first + batches.map((b) => `<option>${esc(b.name)}</option>`).join("");
    el.value = cur;
    if (el.selectedIndex < 0 && el.options.length) el.selectedIndex = 0;
  }
}

$("#batch-chips").addEventListener("click", (e) => {
  const b = e.target.closest("button[data-b]");
  if (!b) return;
  $("#filter-batch").value = b.dataset.b;
  $$("#batch-chips button").forEach((x) => x.classList.toggle("on", x === b));
  state.page = 0;
  redrawVehicles();
  renderHeatmaps();
});

// 차량 표: 거르기 → 정렬 → 쪽 나누기. 쪽·정렬은 현황을 다시 읽어도 유지한다.
state.page = 0;
state.sort = { key: "id", dir: 1 };
const NUMERIC_SORT = new Set(["campaignId", "restarts"]);
// 시각 열은 "지난 시간"으로 보여 주므로 오름차순이 오래된 것(긴 것) 먼저다. 모르는 값(0)은 늘 뒤로 보낸다.
const TIME_SORT = new Set(["startedAt", "stateSince", "updateFinishedAt"]);

// ago는 io 시각(now) 기준으로 지난 시간을 짧게 쓴다. 0이면 빈 칸이다.
function ago(ts, now) {
  if (!ts || !now) return "";
  const s = Math.max(0, now - ts);
  if (s < 60) return `${s}초`;
  if (s < 3600) return `${Math.floor(s / 60)}분`;
  if (s < 86400) return `${Math.floor(s / 3600)}시간 ${Math.floor((s % 3600) / 60)}분`;
  return `${Math.floor(s / 86400)}일 ${Math.floor((s % 86400) / 3600)}시간`;
}
// 다운로드·설치에 오래 머문 차량을 눈에 띄게 한다(10분 이상 주의, 30분 이상 위험).
function stuckClass(v, now) {
  if (!v.stateSince || !now || !["DOWNLOADING", "INSTALLING"].includes(v.status)) return "";
  const s = now - v.stateSince;
  return s >= 1800 ? "error" : s >= 600 ? "warn-text" : "";
}
function attrs(v) {
  const p = [v.model, v.hwVersion, v.region, v.factory].filter(Boolean);
  return p.length ? esc(p.join(" · ")) : `<span class="muted" title="이 기능 전에 띄운 차량은 라벨 없음">-</span>`;
}

// vehicleFilter는 차량 화면의 묶음·거르기 조건을 함수 하나로 만든다. 표와 히트맵이 함께 쓴다.
function vehicleFilter() {
  const fb = $("#filter-batch").value;
  const fs = $("#filter-status").value;
  const ff = $("#filter-failed").checked;
  const fc = $("#filter-container").value;
  const fm = $("#filter-model").value;
  const fr = $("#filter-restarted").checked;
  const q = $("#filter-id").value.trim().toLowerCase();
  return (v) => (!fb || v.batch === fb) && (!fs || (v.status || "UNKNOWN") === fs) &&
    (!ff || v.lastResult === "FAILED") && (!fc || v.container === fc) && (!fm || v.model === fm) &&
    (!fr || v.restarts > 0) && (!q || v.id.toLowerCase().includes(q));
}

function filteredVehicles(vs) {
  const rows = vs.filter(vehicleFilter());
  const { key, dir } = state.sort;
  const val = (v) => (key === "status" ? v.status || "UNKNOWN" : v[key] ?? "");
  rows.sort((a, b) => {
    const x = val(a), y = val(b);
    if (TIME_SORT.has(key)) {
      if (!x !== !y) return x ? -1 : 1;
      return ((x - y) * dir) || a.id.localeCompare(b.id, "ko", { numeric: true });
    }
    const c = NUMERIC_SORT.has(key) ? (Number(x) || 0) - (Number(y) || 0) : String(x).localeCompare(String(y), "ko", { numeric: true });
    return c * dir || a.id.localeCompare(b.id, "ko", { numeric: true });
  });
  return rows;
}

function renderVehicles(vs) {
  const rows = filteredVehicles(vs);
  const ids = new Set(vs.map((v) => v.id));
  for (const id of state.selected) if (!ids.has(id)) state.selected.delete(id);
  const size = parseInt($("#page-size").value, 10);
  const pages = Math.max(1, Math.ceil(rows.length / size));
  state.page = Math.min(state.page, pages - 1);
  const from = state.page * size;
  const shown = rows.slice(from, from + size);
  const now = state.snapshot?.host?.time || 0;
  renderModelOptions(vs);
  $("#vehicles tbody").innerHTML = shown.map((v) => `<tr class="${v.lastResult === "FAILED" ? "failed" : ""} ${state.selected.has(v.id) ? "picked" : ""}" data-row="${esc(v.id)}">
    <td><input type="checkbox" data-id="${esc(v.id)}" ${state.selected.has(v.id) ? "checked" : ""}></td>
    <td class="mono">${esc(v.id)}</td><td class="attrs">${attrs(v)}</td>
    <td>${containerBadge(v.container)}</td><td class="num">${v.container === "running" ? ago(v.startedAt, now) : ""}</td>
    <td>${badge(v.status || "UNKNOWN", STATUS_CLASS[v.status || "UNKNOWN"] ?? "")}</td><td class="num ${stuckClass(v, now)}">${ago(v.stateSince, now)}</td>
    <td>${esc(v.currentVersion)}</td><td>${esc(v.targetVersion)}</td><td>${v.campaignId || ""}</td>
    <td>${esc(v.edgeId)}</td><td>${v.lastResult ? badge(v.lastResult, RESULT_CLASS[v.lastResult] ?? "") : ""}</td><td class="num">${ago(v.updateFinishedAt, now)}</td>
    <td class="reason" title="${esc(v.failureReason)}">${esc(v.failureReason)}</td>
    <td class="${v.restarts ? "error" : ""}">${v.restarts}</td><td>${v.network ? badge(v.network, "warn") : ""}</td></tr>`).join("") +
    (!rows.length ? `<tr><td colspan="16" class="empty">${vs.length ? "거르기에 맞는 차량 없음" : "차량 없음"}</td></tr>` : "");
  state.counts = { shown: rows.length, total: vs.length };
  state.filteredIds = rows.map((v) => v.id);

  state.visibleIds = shown.map((v) => v.id);
  $("#page-info").textContent = rows.length
    ? `${(from + 1).toLocaleString()}–${(from + shown.length).toLocaleString()} / ${rows.length.toLocaleString()} (${state.page + 1}/${pages}쪽)`
    : "";
  $("#page-first").disabled = $("#page-prev").disabled = state.page === 0;
  $("#page-next").disabled = $("#page-last").disabled = state.page >= pages - 1;
  $$("#vehicles th[data-sort]").forEach((th) => {
    const on = th.dataset.sort === state.sort.key;
    th.classList.toggle("sorted", on);
    th.dataset.dir = on ? (state.sort.dir > 0 ? "▲" : "▼") : "";
    th.setAttribute("aria-sort", on ? (state.sort.dir > 0 ? "ascending" : "descending") : "none");
  });
  updateSelection();
}

// 차종 거르기 목록을 현황의 차종으로 채운다. 고른 값은 남긴다.
function renderModelOptions(vs) {
  const sel = $("#filter-model");
  const models = [...new Set(vs.map((v) => v.model).filter(Boolean))].sort();
  const key = models.join("|");
  if (sel.dataset.key === key) return;
  const cur = sel.value;
  sel.innerHTML = `<option value="">전체</option>` + models.map((m) => `<option>${esc(m)}</option>`).join("");
  sel.value = models.includes(cur) ? cur : "";
  sel.dataset.key = key;
}

// 행이나 체크 칸을 누르면 고르고, Shift를 누른 채 누르면 마지막으로 누른 차량부터
// 여기까지(거른 순서 기준, 쪽을 넘어서도) 같은 상태로 맞춘다.
$("#vehicles tbody").addEventListener("click", (e) => {
  const tr = e.target.closest("tr[data-row]");
  if (!tr || e.target.closest("a, button")) return;
  const id = tr.dataset.row;
  const box = tr.querySelector("input[type=checkbox]");
  const on = e.target === box ? box.checked : !state.selected.has(id);
  const order = state.filteredIds || [];
  const at = order.indexOf(id);
  const from = order.indexOf(state.anchor);
  if (e.shiftKey && from >= 0 && at >= 0) {
    window.getSelection()?.removeAllRanges();
    const [a, b] = from < at ? [from, at] : [at, from];
    for (const x of order.slice(a, b + 1)) on ? state.selected.add(x) : state.selected.delete(x);
  } else {
    on ? state.selected.add(id) : state.selected.delete(id);
  }
  state.anchor = id;
  redrawVehicles();
});

// 지금 거른 차량 가운데 조건에 맞는 것을 더 고른다.
function pick(ids) {
  ids.forEach((id) => state.selected.add(id));
  redrawVehicles();
  alertMsg("#status-msg", `${ids.length.toLocaleString()}대 더 선택됨`);
}
const pickN = () => Math.max(0, parseInt($("#pick-n").value, 10) || 0);
$("#pick-range-btn").addEventListener("click", () => {
  const m = $("#pick-range").value.trim().match(/^(\d+)\s*[-~]\s*(\d+)$/) || $("#pick-range").value.trim().match(/^(\d+)$/);
  if (!m) return alertMsg("#status-msg", "번호 범위는 2501-2850처럼 넣어 주십시오", true);
  const lo = Number(m[1]), hi = Number(m[2] ?? m[1]);
  const [a, b] = lo <= hi ? [lo, hi] : [hi, lo];
  pick((state.filteredIds || []).filter((id) => {
    const n = Number(id.split("-").pop());
    return n >= a && n <= b;
  }));
});
$("#pick-first").addEventListener("click", () => pick((state.filteredIds || []).slice(0, pickN())));
$("#pick-last").addEventListener("click", () => pick(pickN() ? (state.filteredIds || []).slice(-pickN()) : []));
$("#pick-random").addEventListener("click", () => {
  const ids = [...(state.filteredIds || [])];
  for (let i = ids.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [ids[i], ids[j]] = [ids[j], ids[i]];
  }
  pick(ids.slice(0, pickN()));
});

const redrawVehicles = () => state.snapshot && renderVehicles(state.snapshot.vehicles || []);
["#filter-batch", "#filter-status", "#filter-failed", "#filter-container", "#filter-model", "#filter-restarted", "#page-size"].forEach((s) => $(s).addEventListener("change", () => { state.page = 0; redrawVehicles(); renderHeatmaps(); }));
$("#filter-id").addEventListener("input", () => { state.page = 0; redrawVehicles(); renderHeatmaps(); });
const gotoPage = (fn) => () => { state.page = Math.max(0, fn(state.page)); redrawVehicles(); const tw = $(".table-wrap"); if (tw) tw.scrollTop = 0; };
$("#page-first").addEventListener("click", gotoPage(() => 0));
$("#page-prev").addEventListener("click", gotoPage((p) => p - 1));
$("#page-next").addEventListener("click", gotoPage((p) => p + 1));
$("#page-last").addEventListener("click", gotoPage(() => 1e9));
$$("#vehicles th[data-sort]").forEach((th) => th.addEventListener("click", () => {
  const key = th.dataset.sort;
  state.sort = { key, dir: state.sort.key === key ? -state.sort.dir : 1 };
  state.page = 0;
  redrawVehicles();
}));
$("#sel-filtered").addEventListener("click", () => { (state.filteredIds || []).forEach((id) => state.selected.add(id)); redrawVehicles(); });
$("#sel-clear").addEventListener("click", () => { state.selected.clear(); redrawVehicles(); });
$("#sel-all").addEventListener("change", (e) => {
  (state.visibleIds || []).forEach((id) => (e.target.checked ? state.selected.add(id) : state.selected.delete(id)));
  redrawVehicles();
});

// 고른 차량 수를 현황 줄, 장애 주입 탭, 버튼 상태에 맞춘다.
function updateSelection() {
  const n = state.selected.size;
  $("#fault-count").textContent = n.toLocaleString();
  const shown = state.visibleIds || [];
  $("#sel-all").checked = shown.length > 0 && shown.every((id) => state.selected.has(id));
  $("#selection-bar").hidden = n === 0;
  $("#selection-count").textContent = `${n.toLocaleString()}대 선택됨`;
  ["#sel-stop", "#sel-start", "#sel-server-clear", "#sel-fw-clear", "#sel-reset", "#sel-log-export", "#sel-delete"].forEach((s) => { $(s).disabled = n === 0; });
  $("#sel-log").disabled = n !== 1;
  $("#sel-log").title = n === 1 ? "" : "한 대만 골랐을 때 씁니다";
  updatePageSub();
  updateFaultTarget();
}

async function vehicleAction(action) {
  const ids = [...state.selected];
  if (!ids.length) return alertMsg("#status-msg", "차량을 먼저 골라 주십시오", true);
  if (action === "delete" && !(await ask(`${ids.length}대의 컨테이너를 지우고, 서버 DB에서도 지울까요? 되돌릴 수 없습니다.`, "지우기"))) return;
  try {
    if (action === "delete") alertMsg("#status-msg", `${ids.length}대 지우는 중… (${DELETE_CHUNK}대씩)`);
    const server = await api().VehicleAction(action, ids);
    const done = { stop: "멈춤", start: "켜짐", delete: "삭제됨" }[action] || "완료";
    alertMsg("#status-msg", `${ids.length}대 ${done}${server ? ". " + server : ""}`);
    if (action === "delete") { state.selected.clear(); updateSelection(); }
    refresh();
  } catch (e) { alertMsg("#status-msg", errText(e), true); }
}
$("#sel-stop").addEventListener("click", () => vehicleAction("stop"));
$("#sel-start").addEventListener("click", () => vehicleAction("start"));
$("#sel-delete").addEventListener("click", () => vehicleAction("delete"));
$("#sel-fw-clear").addEventListener("click", async () => {
  const ids = [...state.selected];
  if (!ids.length || !(await ask(fwClearAsk(`고른 ${ids.length}대`), "펌웨어 파일 지우기"))) return;
  alertMsg("#status-msg", `고른 ${ids.length}대 펌웨어 파일 지우는 중…`);
  try {
    alertMsg("#status-msg", fwClearText(await api().ClearFirmwareVehicles(ids)));
  } catch (e) { alertMsg("#status-msg", errText(e), true); }
});
$("#sel-reset").addEventListener("click", async () => {
  const ids = [...state.selected];
  if (!ids.length || !(await ask(resetAsk(`고른 ${ids.length}대`), "상태 지우기"))) return;
  alertMsg("#status-msg", `고른 ${ids.length}대 상태 지우는 중…`);
  try {
    alertMsg("#status-msg", resetText(await api().ResetStateVehicles(ids)));
    refresh();
  } catch (e) { alertMsg("#status-msg", errText(e), true); }
});
$("#sel-server-clear").addEventListener("click", async () => {
  const ids = [...state.selected];
  if (!ids.length || !(await ask(clearAsk(`고른 ${ids.length}대`), "서버 기록 지우기"))) return;
  try {
    const server = await api().ClearServerVehicles(ids);
    alertMsg("#status-msg", `서버 기록: ${server}`);
  } catch (e) { alertMsg("#status-msg", errText(e), true); }
});
$("#sel-log").addEventListener("click", () => { const [id] = [...state.selected]; if (id) openVehicleLog(id); });
$("#sel-log-export").addEventListener("click", () => exportLogs([...state.selected], "#status-msg"));

// exportLogs는 고른 차량의 컨테이너 로그를 결과 저장 폴더 아래 logs-<시각> 폴더에
// 차량마다 파일로 저장하고 Finder로 보여 준다. 줄마다 이 컴퓨터 시간대의 시각이 붙는다.
let logExportMsg = "#status-msg";
async function exportLogs(ids, msg) {
  if (!ids.length) return;
  const what = ids.length === 1 ? ids[0] : `고른 ${ids.length.toLocaleString()}대`;
  if (!(await ask(`${what}의 컨테이너 로그 전체를 시각과 함께 결과 저장 폴더(${state.config?.reportDir || "설정"})에 차량마다 파일로 저장합니까?`, "로그 뽑기"))) return;
  logExportMsg = msg;
  alertMsg(msg, `${what} 로그 뽑는 중…`);
  try {
    const r = await api().ExportVehicleLogs(ids, 0);
    alertMsg(msg, `로그 ${r.files.toLocaleString()}개 파일 · ${r.lines.toLocaleString()}줄 저장됨${r.missing ? ` · 못 읽음 ${r.missing}대` : ""}: ${r.dir}`);
    api().RevealInFinder(r.dir).catch(() => {});
  } catch (e) { alertMsg(msg, errText(e), true); }
}
window.runtime.EventsOn("logs:export", (p) => {
  if (p.done < p.total) alertMsg(logExportMsg, `로그 뽑는 중… ${p.done.toLocaleString()} / ${p.total.toLocaleString()}대`);
});

// 지우기는 io에서 50대씩 나눠 하고, 한 번 끝날 때마다 진행을 알린다(fleet.DeleteChunk).
const DELETE_CHUNK = 50;
window.runtime.EventsOn("delete:progress", (p) => {
  const what = p.key === "selected" ? "고른 차량" : p.key;
  alertMsg("#status-msg", `${what} 지우는 중… ${p.done} / ${p.total}대${p.done === p.total ? " (서버 DB 지우는 중)" : ""}`);
});

// ---- 차량 상태 히트맵 ----
// 묶음마다 목표 대수(띄우기 값의 count)만큼 칸을 두고, 차량 ID 끝 번호 자리에 상태 색을 채운다.
// 아직 안 뜬 자리(띄우는 중·중단·지운 차량)는 점선 칸이다. 홈은 전부, 차량 화면은 묶음·거르기 조건에
// 맞는 차량만 진하게 보인다. 칸에 올리면 차량 정보, 누르면 로그 화면에서 그 차량 로그를 연다.
// 범례 순서: 뜨기 전 → 꺼짐 → 생성 → 재시작 → 대기 → 다운로드 → 설치 → 결과.
const HEAT = [
  { k: "empty", label: "아직 안 뜸" },
  { k: "off", label: "꺼짐", color: "linear-gradient(to top right, transparent calc(50% - .75px), var(--grey500) calc(50% - .75px), var(--grey500) calc(50% + .75px), transparent calc(50% + .75px)), var(--grey200)", ring: "var(--grey500)" },
  { k: "created", label: "생성 중", ring: "var(--yellow300)" },
  { k: "restarting", label: "재시작 중", color: "var(--orange50)", ring: "var(--orange400)" },
  { k: "idle", label: "대기", ring: "var(--green300)" },
  { k: "down", label: "다운로드 중", color: "var(--violet400)" },
  { k: "inst", label: "설치 중", color: "var(--orange400)" },
  { k: "ok", label: "성공", color: "var(--green400)" },
  { k: "bad", label: "실패", color: "var(--red400)" },
  { k: "unk", label: "상태 모름", color: "var(--grey400)", optional: true },
];
// 범례에 올리면 보이는 설명이다. 성공·실패와 꺼짐이 겹쳐 세어지는 것을 알린다.
const HEAT_NOTE = {
  off: "멈춘 차량입니다. 마지막 결과가 있으면 그 색 위에 빗금을 긋습니다",
  ok: "멈춘 차량의 마지막 결과도 셉니다",
  bad: "멈춘 차량의 마지막 결과도 셉니다",
};
const HEAT_BY_KEY = Object.fromEntries(HEAT.map((h) => [h.k, h]));
const STATUS_TEXT = { IDLE: "대기", DOWNLOADING: "다운로드 중", INSTALLING: "설치 중", UNKNOWN: "상태 모름" };
const CONTAINER_TEXT = { created: "생성 중", restarting: "재시작 중", exited: "꺼짐", dead: "꺼짐", paused: "일시 정지", removing: "지우는 중" };
// 큰 묶음은 칸을 작게 그린다.
const HEAT_SMALL_FROM = 1500;

// heatStyle은 칸 색이다. 생성 중·대기는 테두리만, 재시작 중은 옅은 바탕에 테두리, 꺼짐은 빗금 하나로 구분한다.
function heatStyle(h) {
  return `--h:${h.color || "transparent"}${h.ring ? `;box-shadow:inset 0 0 0 1.5px ${h.ring}` : ""}`;
}

// heatKind는 칸 종류다. 꺼진 차량은 볼륨에 남은 마지막 상태를 함께 본다(heatStopped).
function heatKind(v) {
  if (v.container === "created") return "created";
  if (v.container === "restarting") return "restarting";
  if (v.container !== "running") return "off";
  return heatState(v);
}
function heatState(v) {
  if (v.status === "DOWNLOADING") return "down";
  if (v.status === "INSTALLING") return "inst";
  if (v.lastResult === "FAILED") return "bad";
  if (v.lastResult === "SUCCEEDED") return "ok";
  if (!v.status || v.status === "UNKNOWN") return "unk";
  return "idle";
}
// heatStopped는 꺼진 차량의 마지막 결과·진행 상태다. 대기·상태 모름이면 ""이다.
// 성공·실패는 범례 대수에도 더해 멈춘 뒤에도 결과를 셀 수 있게 하고, 다운로드·설치 중에
// 꺼진 차량은 색만 남긴다(진행 중 대수에는 넣지 않는다).
function heatStopped(v) {
  const k = heatState(v);
  return ["down", "inst", "ok", "bad"].includes(k) ? k : "";
}
// 꺼진 칸은 마지막 상태 색 위에 빗금을 긋는다. 상태가 없으면 꺼짐 기본 모양이다.
const STOPPED_STRIPE = "linear-gradient(to top right, transparent calc(50% - .75px), var(--grey700) calc(50% - .75px), var(--grey700) calc(50% + .75px), transparent calc(50% + .75px))";
function heatCellStyle(v, k) {
  const last = k === "off" ? heatStopped(v) : "";
  if (!last) return heatStyle(HEAT_BY_KEY[k]);
  return heatStyle({ color: `${STOPPED_STRIPE}, ${HEAT_BY_KEY[last].color}`, ring: "var(--grey500)" });
}

// slotOf는 차량 ID 끝 번호(1부터)를 칸 자리로 쓴다. 번호를 못 읽으면 0이다.
function slotOf(id) {
  const n = parseInt(String(id).split("-").pop(), 10);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

state.heat = {};
function renderHeatmaps() {
  $$(".heat").forEach(renderHeatmap);
  renderVersionAggs();
}

// ---- 버전 집계 ----
// 지금 버전(state.json current_version)별로 차량 수를 센다. '업데이트 성공'은 그 버전에서
// 마지막 업데이트 결과가 성공인 차량, '받는 중'은 그 버전을 목표로 받거나 설치 중인 차량이다.
// 차량 화면은 묶음·거르기 조건에 맞는 차량만, 시연 모드는 전부 센다.
function versionAgg(vs) {
  const by = new Map();
  const row = (ver) => {
    if (!by.has(ver)) by.set(ver, { ver, total: 0, ok: 0, coming: 0, models: {} });
    return by.get(ver);
  };
  for (const v of vs) {
    const r = row(v.currentVersion || "");
    r.total++;
    if (v.lastResult === "SUCCEEDED") r.ok++;
    const m = v.model || "-";
    r.models[m] = (r.models[m] || 0) + 1;
    if (v.targetVersion && v.targetVersion !== v.currentVersion) row(v.targetVersion).coming++;
  }
  return [...by.values()].sort((a, b) => cmpVersion(b.ver, a.ver));
}
// cmpVersion은 점으로 나눈 숫자를 차례로 견준다. 숫자가 아니면 글자로 견준다. 빈 버전은 맨 뒤다.
function cmpVersion(a, b) {
  if (!a || !b) return a ? 1 : b ? -1 : 0;
  const x = a.split(/[.-]/), y = b.split(/[.-]/);
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const p = x[i] ?? "", q = y[i] ?? "";
    const d = /^\d+$/.test(p) && /^\d+$/.test(q) ? Number(p) - Number(q) : p.localeCompare(q);
    if (d) return d;
  }
  return 0;
}
function renderVersionAggs() {
  $$(".ver-agg").forEach(renderVersionAgg);
}
function renderVersionAgg(card) {
  const scope = card.dataset.ver;
  const folded = localStorage.getItem(`verFolded:${scope}`) === "1";
  card.classList.toggle("folded", folded);
  const fold = card.querySelector(".ver-fold");
  fold.setAttribute("aria-expanded", String(!folded));
  fold.querySelector("span").textContent = folded ? "펼치기" : "접기";
  const all = state.snapshot?.vehicles || [];
  const vs = scope === "vehicles" ? all.filter(vehicleFilter()) : all;
  const rows = versionAgg(vs);
  card.querySelector(".ver-agg-sub").textContent = `${vs.length.toLocaleString()}대 · 버전 ${rows.filter((r) => r.total).length}개`;
  const max = Math.max(1, ...rows.map((r) => r.total));
  card.querySelector(".ver-agg-body").innerHTML = rows.length ? `<table class="dense ver-table">
    <thead><tr><th>버전</th><th class="num">대수</th><th class="bar-col"></th><th class="num">업데이트 성공</th><th class="num">받는 중</th><th>차종별</th></tr></thead>
    <tbody>${rows.map((r) => `<tr><td class="mono"><b>${r.ver ? esc(r.ver) : '<span class="muted">모름</span>'}</b></td>
      <td class="num"><b>${r.total.toLocaleString()}</b></td>
      <td class="bar-col"><div class="meter"><i style="width:${(r.total * 100) / max}%"></i></div></td>
      <td class="num">${r.ok ? `<span class="ok-text">${r.ok.toLocaleString()}</span>` : "-"}</td>
      <td class="num">${r.coming ? r.coming.toLocaleString() : "-"}</td>
      <td>${Object.entries(r.models).sort((a, b) => b[1] - a[1]).map(([m, n]) => `<span class="badge">${esc(m)} ${n.toLocaleString()}</span>`).join(" ")}</td></tr>`).join("")}</tbody></table>`
    : `<p class="heat-empty">띄운 차량이 없습니다</p>`;
}
document.addEventListener("click", (e) => {
  const fold = e.target.closest(".ver-fold");
  if (!fold) return;
  const card = fold.closest(".ver-agg");
  const key = `verFolded:${card.dataset.ver}`;
  localStorage.setItem(key, localStorage.getItem(key) === "1" ? "" : "1");
  renderVersionAgg(card);
});
function renderHeatmap(card) {
  const scope = card.dataset.heat;
  const folded = localStorage.getItem(`heatFolded:${scope}`) === "1";
  card.classList.toggle("folded", folded);
  const fold = card.querySelector(".heat-fold");
  fold.setAttribute("aria-expanded", String(!folded));
  fold.querySelector("span").textContent = folded ? "펼치기" : "접기";
  const snap = state.snapshot;
  if (!snap) return;
  const onlyBatch = scope === "vehicles" ? $("#filter-batch").value : "";
  const match = scope === "vehicles" ? vehicleFilter() : () => true;
  const byBatch = new Map();
  for (const v of snap.vehicles || []) {
    if (!byBatch.has(v.batch)) byBatch.set(v.batch, []);
    byBatch.get(v.batch).push(v);
  }
  const counts = Object.fromEntries(HEAT.map((h) => [h.k, 0]));
  const cells = [];
  const rows = [];
  for (const b of snap.batches || []) {
    if (onlyBatch && b.name !== onlyBatch) continue;
    const slots = [];
    const extra = [];
    for (const v of byBatch.get(b.name) || []) {
      const n = slotOf(v.id);
      if (n && !slots[n - 1]) slots[n - 1] = v;
      else extra.push(v);
    }
    const size = Math.max(b.target || 0, b.total, slots.length);
    // 번호를 못 읽거나 겹친 차량은 빈 자리에 차례로 넣는다.
    for (let i = 0; i < size && extra.length; i++) if (!slots[i]) slots[i] = extra.shift();
    const html = [];
    for (let i = 0; i < size; i++) {
      const v = slots[i];
      const idx = cells.length;
      cells.push({ v, batch: b.name, slot: i + 1 });
      if (!v) {
        counts.empty++;
        html.push(`<i class="vacant" data-i="${idx}"></i>`);
        continue;
      }
      const k = heatKind(v);
      const on = match(v);
      if (on) {
        counts[k]++;
        const last = k === "off" ? heatStopped(v) : "";
        if (last === "ok" || last === "bad") counts[last]++;
      }
      html.push(`<i class="${on ? "" : "dim"}" style="${heatCellStyle(v, k)}" data-i="${idx}"></i>`);
    }
    const launching = size > b.total ? " · 띄우는 중" : "";
    rows.push(`<div class="heat-row"><div class="lab"><b title="${esc(b.name)}">${esc(b.name)}</b>
      <small>${b.running.toLocaleString()} / ${size.toLocaleString()} 실행${launching}</small></div>
      <div class="heat-cells${size >= HEAT_SMALL_FROM ? " small" : ""}">${html.join("")}</div></div>`);
  }
  state.heat[scope] = cells;
  card.querySelector(".heat-legend").innerHTML = HEAT.filter((h) => !h.optional || counts[h.k] > 0).map((h) =>
    `<span${HEAT_NOTE[h.k] ? ` title="${HEAT_NOTE[h.k]}"` : ""}><i class="${h.k === "empty" ? "vacant" : ""}" style="${heatStyle(h)}"></i>${h.label} <b>${counts[h.k].toLocaleString()}</b></span>`).join("");
  card.querySelector(".heat-body").innerHTML = rows.length ? rows.join("") : `<p class="heat-empty">띄운 차량이 없습니다</p>`;
}

function heatTipHTML(c) {
  const now = state.snapshot?.host?.time || 0;
  if (!c.v) return `<b>${esc(c.batch)} · ${c.slot.toLocaleString()}번 자리</b><div class="dim">아직 안 뜸</div>`;
  const v = c.v;
  const last = v.container !== "running" && v.status ? ` (마지막 ${STATUS_TEXT[v.status] || v.status})` : "";
  const st = v.container === "running" ? STATUS_TEXT[v.status || "UNKNOWN"] || v.status : `${CONTAINER_TEXT[v.container] || v.container || "컨테이너 없음"}${last}`;
  const ver = v.targetVersion && v.targetVersion !== v.currentVersion
    ? `${esc(v.currentVersion || "-")} → ${esc(v.targetVersion)}` : esc(v.currentVersion || "-");
  const result = v.lastResult === "FAILED" ? ` · 실패 ${esc(v.failureReason || "")}` : v.lastResult === "SUCCEEDED" ? " · 마지막 업데이트 성공" : "";
  const attrsText = [v.model, v.hwVersion, v.region, v.factory].filter(Boolean).join(" · ");
  const times = [
    v.container === "running" && v.startedAt ? `켜진 지 ${ago(v.startedAt, now)}` : "",
    v.stateSince ? `상태 바뀐 지 ${ago(v.stateSince, now)}` : "",
  ].filter(Boolean).join(" · ");
  return `<b>${esc(v.id)}</b>
    <div>${esc(st)} · ${ver}${v.campaignId ? ` · 캠페인 ${v.campaignId}` : ""}${result}</div>
    <div class="dim">${esc(attrsText || "라벨 없음")}${v.restarts ? ` · 재시작 ${v.restarts}` : ""}${v.edgeId ? ` · ${esc(v.edgeId)}` : ""}</div>
    ${times ? `<div class="dim">${times}</div>` : ""}
    <div class="go">셀을 클릭하여 로그로 이동</div>`;
}
function hideHeatTip() { $("#heat-tip").hidden = true; }
function heatCellAt(e) {
  const cell = e.target.closest?.(".heat-cells i[data-i]");
  if (!cell) return null;
  const card = cell.closest(".heat");
  return { cell, card, c: (state.heat[card.dataset.heat] || [])[Number(cell.dataset.i)] };
}
document.addEventListener("mouseover", (e) => {
  const hit = heatCellAt(e);
  if (!hit || !hit.c) {
    hideHeatTip();
    return;
  }
  const tip = $("#heat-tip");
  if (tip.parentElement !== hit.card) hit.card.appendChild(tip);
  tip.innerHTML = heatTipHTML(hit.c);
  tip.hidden = false;
  // 카드 안 좌표로 놓는다(화면 배율과 상관없음). 오른쪽이 모자라면 칸 왼쪽에 둔다.
  let x = 0, y = 0;
  for (let el = hit.cell; el && el !== hit.card; el = el.offsetParent) { x += el.offsetLeft; y += el.offsetTop; }
  const w = tip.offsetWidth;
  const right = x + hit.cell.offsetWidth + 10;
  const left = right + w > hit.card.clientWidth ? x - w - 10 : right;
  tip.style.left = `${Math.max(8, left)}px`;
  tip.style.top = `${Math.max(8, y - 12)}px`;
});
document.addEventListener("click", (e) => {
  const hit = heatCellAt(e);
  if (hit?.c?.v) {
    hideHeatTip();
    openVehicleLog(hit.c.v.id);
    return;
  }
  const fold = e.target.closest(".heat-fold");
  if (fold) {
    const card = fold.closest(".heat");
    const key = `heatFolded:${card.dataset.heat}`;
    localStorage.setItem(key, localStorage.getItem(key) === "1" ? "" : "1");
    renderHeatmap(card);
  }
});

// openVehicleLog는 로그 화면으로 넘어가 그 차량 로그를 따라 본다.
function openVehicleLog(id) {
  showTab("logs");
  $("#log-vehicle").value = id;
  $("#log-follow").click();
}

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
// followLog는 차량 한 대의 로그를 따라 본다. 줄 앞에는 이 컴퓨터 시간대의 시각이 붙어 온다.
function followLog(id, note = "보는 중") {
  $("#log-out").textContent = "";
  logLines = 0;
  state.logFollowing = id;
  state.logPaused = "";
  setLogState(`${id} ${note}`, "busy");
  api().FollowLogs(id).catch((e) => { $("#log-out").textContent = errText(e); });
}
function setLogState(text, cls = "") {
  $("#log-state").textContent = text;
  $("#log-state").className = `badge ${cls}`;
}
// 로그 화면을 떠나면 따라 보기를 멈춘다. 다른 화면에서 io 로그를 계속 받지 않게 하고,
// 돌아오면 같은 차량을 다시 이어 본다(최근 200줄부터).
function pauseLogFollow() {
  if (!state.logFollowing) return;
  api().StopLogs();
  state.logPaused = state.logFollowing;
  state.logFollowing = "";
  setLogState(`${state.logPaused} 쉬는 중 · 로그 화면에서 다시 이어 봄`);
}
function resumeLogFollow() {
  if (state.logPaused) followLog(state.logPaused, "다시 보는 중");
}
$("#log-follow").addEventListener("click", () => {
  const id = $("#log-vehicle").value.trim();
  if (id) followLog(id);
});
$("#log-stop").addEventListener("click", () => {
  api().StopLogs();
  state.logFollowing = state.logPaused = "";
  setLogState("멈춤");
});
$("#log-export").addEventListener("click", () => {
  const id = $("#log-vehicle").value.trim() || state.logFollowing || state.logPaused;
  if (id) exportLogs([id], "#log-msg");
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
// 대상은 현황에서 고른 차량, 묶음의 무작위 비율, 묶음의 특정 상태 차량 가운데 하나다.
// 자동 풀기는 io에서 따로 돌기 때문에 앱을 닫아도 정해진 시간에 풀린다.
function faultTargets() {
  const mode = $("input[name=fault-target]:checked").value;
  const vs = state.snapshot?.vehicles || [];
  if (mode === "selected") return [...state.selected];
  if (mode === "status") {
    const b = $("#ft-batch2").value, st = $("#ft-status").value;
    return vs.filter((v) => v.batch === b && (v.status || "UNKNOWN") === st && v.container === "running").map((v) => v.id);
  }
  const b = $("#ft-batch").value;
  const pool = vs.filter((v) => v.batch === b && v.container === "running").map((v) => v.id);
  const n = Math.max(0, Math.round(pool.length * Math.min(100, Math.max(0, parseFloat($("#ft-percent").value) || 0)) / 100));
  for (let i = pool.length - 1; i > 0; i--) { const j = Math.floor(Math.random() * (i + 1)); [pool[i], pool[j]] = [pool[j], pool[i]]; }
  return pool.slice(0, n);
}

function updateFaultTarget() {
  const mode = $("input[name=fault-target]:checked").value;
  const vs = state.snapshot?.vehicles || [];
  let n;
  if (mode === "random") {
    const pool = vs.filter((v) => v.batch === $("#ft-batch").value && v.container === "running").length;
    n = Math.round(pool * Math.min(100, Math.max(0, parseFloat($("#ft-percent").value) || 0)) / 100);
  } else n = faultTargets().length;
  $("#fault-target-count").textContent = n.toLocaleString();
  $("#fault-none").hidden = n > 0;
  $$("#tab-faults .fault-box button").forEach((b) => { b.disabled = n === 0; });
}
["#ft-batch", "#ft-batch2", "#ft-status", "#ft-percent"].forEach((s) => $(s).addEventListener("input", updateFaultTarget));
$$("input[name=fault-target]").forEach((r) => r.addEventListener("change", updateFaultTarget));

function faultLog(text, isErr = false) {
  const out = $("#fault-out");
  out.textContent = `${new Date().toLocaleTimeString()}  ${isErr ? "✕ " : ""}${text}\n` + out.textContent;
}
$("#fault-log-clear").addEventListener("click", () => { $("#fault-out").textContent = ""; });

async function fault(label, fn, ids = faultTargets()) {
  if (!ids.length) return faultLog(`${label}: 대상 차량 없음`, true);
  if (!(await ask(`${ids.length.toLocaleString()}대에 ${label}을(를) 걸까요?`, "걸기"))) return;
  faultLog(`${label}: ${ids.length.toLocaleString()}대 진행 중…`);
  try {
    const r = await fn(ids);
    faultLog(r && r.ok !== undefined ? `${label}: 성공 ${r.ok}, 실패 ${r.failed}` : `${label}: 완료`, !!(r && r.failed));
  } catch (e) { faultLog(`${label}: ${errText(e)}`, true); }
}

const num = (sel, f = parseInt) => f($(sel).value || "0", 10) || 0;
const after = (sec) => (sec > 0 ? `, ${sec}초 뒤 자동 풀기` : "");
function netemLabel(n, sec) {
  const p = [];
  if (n.delayMs) p.push(`지연 ${n.delayMs}${n.jitterMs ? "±" + n.jitterMs : ""}ms`);
  if (n.lossPercent) p.push(`손실 ${n.lossPercent}%`);
  if (n.rateKbit) p.push(`대역 ${n.rateKbit}kbit/s`);
  return `${p.join(" · ")}${after(sec)}`;
}
function readNetem() {
  return { delayMs: num("#netem-delay"), jitterMs: num("#netem-jitter"), lossPercent: num("#netem-loss", parseFloat), rateKbit: num("#netem-rate") };
}
$("#netem-apply").addEventListener("click", () => {
  const n = readNetem(), sec = num("#netem-duration");
  fault(netemLabel(n, sec), (ids) => api().InjectNetem(ids, n, sec));
});
$("#netem-clear").addEventListener("click", () => fault("지연·손실 풀기", (ids) => api().ClearNetem(ids)));
$("#net-off").addEventListener("click", () => { const sec = num("#net-duration"); fault(`네트워크 끊기${after(sec)}`, (ids) => api().Disconnect(ids, sec)); });
$("#net-on").addEventListener("click", () => fault("다시 붙이기", (ids) => api().Reconnect(ids)));
$("#kill").addEventListener("click", () => { const s = num("#kill-after"); fault(`강제 종료${s >= 0 ? `, ${s}초 뒤 다시 켜기` : ""}`, (ids) => api().KillAndRestart(ids, s)); });

// 설치 중 장애: 상태는 io에서 누르는 순간 다시 확인하므로 현황이 늦어도 된다.
$("#pc-cut").addEventListener("click", () => {
  const sec = num("#pc-after");
  fault(`설치 중 전원 차단${sec >= 0 ? `, ${sec}초 뒤 다시 켜기` : ""}`, async (ids) => {
    const r = await api().PowerCut(ids, sec);
    faultLog(`  ${r.checked}대 중 설치 중이던 ${r.cut.length}대 끔${r.cut.length ? ": " + r.cut.slice(0, 10).join(", ") + (r.cut.length > 10 ? " …" : "") : ""}`, r.cut.length === 0);
  });
});
$("#pc-corrupt").addEventListener("click", () => fault("펌웨어 파일 손상 후 재부팅", async (ids) => {
  const r = await api().CorruptFirmware(ids);
  faultLog(`  손상 ${r.corrupted}, 설치 중 아님 ${r.skipped}, 파일 없음 ${r.missing}, 다시 켬 ${r.restarted}`, r.corrupted === 0);
}));

// 설치 검증 실패: 결과를 서버 캠페인에 보고하므로 실제 캠페인을 고른다.
var vfCamps = [];
async function loadVerifyCampaigns() {
  const sel = $("#vf-campaign");
  try { vfCamps = (await api().ServerCampaigns()) || []; } catch (e) { vfCamps = []; faultLog(`캠페인 읽기: ${errText(e)}`, true); }
  sel.innerHTML = vfCamps.length ? vfCamps.map((c) => `<option value="${c.campaignId}">#${c.campaignId} ${esc(c.name || "")} · ${esc(c.model || "")} ${esc(c.targetVersion || "")} · ${esc(c.status || "")}</option>`).join("")
    : `<option value="">캠페인 없음</option>`;
}
$("#vf-reload").addEventListener("click", loadVerifyCampaigns);
$("#vf-kind").addEventListener("change", () => { $("#vf-key").disabled = $("#vf-kind").value === "unknown_key"; });
$("#vf-apply").addEventListener("click", () => {
  const c = vfCamps.find((x) => String(x.campaignId) === $("#vf-campaign").value);
  if (!c) return faultLog("설치 검증 실패: 캠페인을 골라 주십시오", true);
  const kindText = $("#vf-kind").selectedOptions[0].textContent;
  const f = { kind: $("#vf-kind").value, campaignId: c.campaignId, targetVersion: c.targetVersion, keyId: $("#vf-key").value.trim() };
  fault(`설치 검증 실패(${kindText}, 캠페인 #${c.campaignId})`, async (ids) => {
    const r = await api().InjectVerifyFault(ids, f);
    faultLog(`  바꿈 ${r.applied}, 업데이트 중이라 건너뜀 ${r.busy}, 볼륨 없음 ${r.missing}, 다시 켬 ${r.restarted}`, r.applied === 0);
  });
});

// 인프라 장애: 종류·대상은 앱(catalog)이 준 목록만 고른다. 실행 서버 모드면 실행 서버가 길이 뒤 되돌리고,
// 화면은 진행(감지·복구 시작·복구 끝)을 주기적으로 읽어 기록에 남기며 복구 실패를 경고한다.
// 앱 직접 실행이면 길이 뒤 복구까지 앱이 기다리고, 진행 줄(넣음·핀·되돌림)은 이벤트로 받는다.
var infraOpts = { kinds: [], targets: [] };
async function loadInfraOptions() {
  try { infraOpts = await api().InfraFaultOptions(); } catch (e) { faultLog(`인프라 장애 목록: ${errText(e)}`, true); return; }
  $("#infra-kind").innerHTML = infraOpts.kinds.map((k) => `<option value="${esc(k.id)}">${esc(k.name)}</option>`).join("");
  renderInfraTargets();
  refreshInfra();
}

// 실행 서버의 인프라 장애 진행을 읽는다. 진행 중이면 infraPollMs마다 다시 읽고, 단계가 바뀌면 기록에 남긴다.
const infraPollMs = 5000;
var infraSeen = {}, infraTimer = null, infraServer = false, infraActive = false;
const infraStepText = { injected: "넣음 · 길이 기다림", recovering: "복구 시작", settling: "복구 짝 끝 · 원래대로 돌아오기 기다림" };
function infraTime(t) { return t ? new Date(t).toLocaleTimeString() : "-"; }
function infraSecs(from, to) { return from && to ? `${Math.round((new Date(to) - new Date(from)) / 1000)}초` : "-"; }
function noteInfraChange(r) {
  const prev = infraSeen[r.id];
  infraSeen[r.id] = { state: r.state, detected: r.detected };
  if (!prev) return;
  if (r.detected && !prev.detected) faultLog(`인프라 ${r.label}: 감지됨 ${infraTime(r.detected)} (넣고 ${infraSecs(r.injected, r.detected)})`);
  if (r.state === prev.state) return;
  if (r.state === "done") faultLog(`인프라 ${r.label}: 복구 끝 ${infraTime(r.recovered)} (복구 시작부터 ${infraSecs(r.recoveryStarted, r.recovered)})`);
  else if (r.state === "failed") { faultLog(`인프라 ${r.label}: 복구 실패 · ${r.error}`, true); toast(`인프라 장애 복구 실패: ${r.label}`, 6000, true); }
  else if (infraStepText[r.state]) faultLog(`인프라 ${r.label}: ${infraStepText[r.state]}`);
}
async function refreshInfra() {
  clearTimeout(infraTimer);
  infraTimer = null;
  let v;
  try { v = await api().InfraFaultView(); } catch (e) { return faultLog(`인프라 장애 상태: ${errText(e)}`, true); }
  infraServer = v.server;
  $("#infra-recover").hidden = v.server;
  $("#infra-export").hidden = !v.server;
  if (!v.server) { $("#infra-warn").hidden = true; $("#infra-active").hidden = true; $("#infra-apply").disabled = false; return; }
  if (v.error) {
    // 잠깐 못 붙은 것일 수 있다. 진행 중이던 장애의 복구 실패를 놓치지 않게 다시 읽는다.
    if (infraActive) infraTimer = setTimeout(refreshInfra, infraPollMs);
    return faultLog(`인프라 장애 상태: ${v.error}`, true);
  }
  (v.recent || []).slice().reverse().forEach(noteInfraChange);
  // 목록은 새것부터 온다. 화면에는 넣은 순서로 보인다.
  const actives = (v.actives || []).slice().reverse(), blocked = (v.blockedAll || []).slice().reverse();
  $("#infra-active").hidden = !actives.length;
  $("#infra-active").textContent = `진행 중 ${actives.length}개: ` + actives.map((r) => `${r.label} (${infraStepText[r.state] || r.state})`).join(" · ");
  // 복구에 실패한 장애가 여럿일 수 있어 장애마다 기록 번호로 따로 푼다.
  $("#infra-warn").hidden = !blocked.length;
  $("#infra-warn-list").innerHTML = blocked.map((r) => `<p>${esc(r.label)}: ${esc(r.error)}</p>`
    + `<div class="row"><button data-infra-retry="${r.id}">다시 복구</button><button data-infra-dismiss="${r.id}">손으로 되돌렸음 (막힘 풀기)</button></div>`).join("");
  infraActive = actives.length > 0;
  // 장비가 다르면 함께 넣을 수 있으므로 진행 중이어도 잠그지 않는다. 복구 실패가 있을 때만 잠근다.
  $("#infra-apply").disabled = blocked.length > 0;
  if (infraActive) infraTimer = setTimeout(refreshInfra, infraPollMs);
}
function infraKind() { return infraOpts.kinds.find((k) => k.id === $("#infra-kind").value); }
function renderInfraTargets() {
  const k = infraKind();
  if (!k) return;
  const keep = $("#infra-target").value;
  $("#infra-target").innerHTML = infraOpts.targets.filter((t) => t.class === k.targets)
    .map((t) => `<option value="${esc(t.name)}"${t.name === keep ? " selected" : ""}>${esc(t.name)}</option>`).join("");
  $("#infra-duration").disabled = !k.timed;
}
$("#infra-kind").addEventListener("change", renderInfraTargets);
$("#infra-apply").addEventListener("click", async () => {
  const k = infraKind(), target = $("#infra-target").value;
  if (!k || !target) return faultLog("인프라 장애: 종류와 대상을 골라 주십시오", true);
  const sec = k.timed ? num("#infra-duration") : 0;
  const label = `${k.name} ${target}${sec ? ` ${sec}초` : ""}`;
  let impact;
  try { impact = await api().InfraFaultImpact(k.id, target, sec); } catch (e) { return faultLog(`인프라 장애: ${errText(e)}`, true); }
  if (!(await ask(`${impact}\n\n${label}를 넣을까요?`, "넣기"))) return;
  // 실행 서버 모드는 넣기만 기다리므로 그동안만 잠근다. 앱 직접 실행은 복구 짝을 부를 때까지 돌아오지 않으므로
  // 잠그지 않아야 그동안 다른 장비에 넣을 수 있다(함께 넣을 수 없는 장애는 장애 스크립트가 거부한다).
  const btn = $("#infra-apply");
  if (infraServer) btn.disabled = true;
  faultLog(`인프라 장애 ${label}: 진행 중…`);
  try { await api().InjectInfraFault(k.id, target, sec); } catch (e) { /* 오류 줄은 이벤트로 남는다 */ }
  finally { btn.disabled = false; }
  if (infraServer) refreshInfra(); // 복구 실패가 있으면 여기서 다시 잠근다
});
$("#infra-warn-list").addEventListener("click", async (ev) => {
  const btn = ev.target.closest("button");
  if (!btn) return;
  if (btn.dataset.infraRetry) {
    try { faultLog(`인프라: ${await api().RetryInfraFault(Number(btn.dataset.infraRetry))}`); } catch (e) { faultLog(`인프라 다시 복구: ${errText(e)}`, true); }
  } else if (btn.dataset.infraDismiss) {
    if (!(await ask("대상을 손으로 원래대로 돌려놓았나요? 복구에 실패한 장애를 모두 풀면 실행 서버가 새 장애를 다시 받습니다.", "막힘 풀기"))) return;
    try { faultLog(`인프라: ${await api().DismissInfraFault(Number(btn.dataset.infraDismiss))}`); } catch (e) { faultLog(`인프라 막힘 풀기: ${errText(e)}`, true); }
  } else return;
  refreshInfra();
});
$("#infra-export").addEventListener("click", async () => {
  try {
    const p = await api().ExportInfraSheet();
    if (p) faultLog(`장애 기록지 저장: ${p} (같은 이름의 .md도)`);
  } catch (e) { faultLog(`장애 기록지: ${errText(e)}`, true); }
});
$("#infra-recover").addEventListener("click", async () => {
  const k = infraKind(), target = $("#infra-target").value;
  if (!k || !target) return;
  if (!(await ask(`${target}에 ${k.recoveryName}을(를) 부를까요? 그 장비의 지금 장애의 복구 짝·대상이 아니면 스크립트가 거부합니다.`, "되돌리기"))) return;
  try { faultLog(`인프라 ${k.recoveryName} ${target}: ${await api().RecoverInfraFault(k.id, target)}`); } catch (e) { faultLog(`인프라 ${k.recoveryName} ${target}: ${errText(e)}`, true); }
});
$("#infra-status").addEventListener("click", async () => {
  try { faultLog(`인프라 지금 장애: ${(await api().InfraFaultStatus()).replace(/\n/g, " · ")}`); } catch (e) { faultLog(`인프라 지금 장애: ${errText(e)}`, true); }
  refreshInfra();
});
window.runtime.EventsOn("infra-fault:log", (l) => faultLog(l.text, l.err));

// 시나리오: 대상과 장애를 한 번에 정한다. 고르면 아래 칸에도 값이 채워져 손으로 바꿔 쓸 수 있다.
const SCENARIOS = [
  { name: "불안정한 모바일망", desc: "무작위 30%에 지연 300±150ms, 손실 3%를 5분 동안 겁니다.",
    target: { mode: "random", percent: 30 }, kind: "netem", netem: { delayMs: 300, jitterMs: 150, lossPercent: 3, rateKbit: 0 }, sec: 300 },
  { name: "느린 회선 (1Mbps)", desc: "무작위 20%의 대역을 1Mbps로 묶고 지연 80ms를 10분 동안 겁니다. 다운로드 시간이 길어지는지 봅니다.",
    target: { mode: "random", percent: 20 }, kind: "netem", netem: { delayMs: 80, jitterMs: 0, lossPercent: 0, rateKbit: 1000 }, sec: 600 },
  { name: "심한 패킷 손실", desc: "무작위 10%에 손실 20%를 2분 동안 겁니다. 재시도와 실패 처리를 봅니다.",
    target: { mode: "random", percent: 10 }, kind: "netem", netem: { delayMs: 0, jitterMs: 0, lossPercent: 20, rateKbit: 0 }, sec: 120 },
  { name: "터널 통과 (60초 끊김)", desc: "무작위 20%의 네트워크를 끊고 60초 뒤 다시 붙입니다.",
    target: { mode: "random", percent: 20 }, kind: "disconnect", sec: 60 },
  { name: "다운로드 중 끊김", desc: "지금 DOWNLOADING인 차량을 모두 끊고 30초 뒤 다시 붙입니다. 이어받기나 재시도를 봅니다.",
    target: { mode: "status", status: "DOWNLOADING" }, kind: "disconnect", sec: 30 },
  { name: "설치 중 전원 꺼짐", desc: "지금 INSTALLING인 차량을 강제 종료하고 20초 뒤 다시 켭니다. 설치 복구를 봅니다.",
    target: { mode: "status", status: "INSTALLING" }, kind: "kill", sec: 20 },
  { name: "대량 재부팅", desc: "무작위 10%를 강제 종료하고 30초 뒤 다시 켭니다. 재등록·체크인이 몰리는지 봅니다.",
    target: { mode: "random", percent: 10 }, kind: "kill", sec: 30 },
];
$("#scenario").innerHTML = SCENARIOS.map((s, i) => `<option value="${i}">${esc(s.name)}</option>`).join("");
function applyScenario() {
  const s = SCENARIOS[$("#scenario").value];
  $("#scenario-desc").textContent = s.desc;
  $(`input[name=fault-target][value=${s.target.mode}]`).checked = true;
  if (s.target.percent) $("#ft-percent").value = s.target.percent;
  if (s.target.status) $("#ft-status").value = s.target.status;
  if (s.kind === "netem") {
    $("#netem-delay").value = s.netem.delayMs; $("#netem-jitter").value = s.netem.jitterMs;
    $("#netem-loss").value = s.netem.lossPercent; $("#netem-rate").value = s.netem.rateKbit; $("#netem-duration").value = s.sec;
  }
  if (s.kind === "disconnect") $("#net-duration").value = s.sec;
  if (s.kind === "kill") $("#kill-after").value = s.sec;
  updateFaultTarget();
}
$("#scenario").addEventListener("change", applyScenario);
$("#scenario-run").addEventListener("click", () => {
  const s = SCENARIOS[$("#scenario").value];
  const ids = faultTargets();
  const label = `[${s.name}]`;
  if (s.kind === "netem") return fault(`${label} ${netemLabel(s.netem, s.sec)}`, (x) => api().InjectNetem(x, s.netem, s.sec), ids);
  if (s.kind === "disconnect") return fault(`${label} 네트워크 끊기${after(s.sec)}`, (x) => api().Disconnect(x, s.sec), ids);
  return fault(`${label} 강제 종료, ${s.sec}초 뒤 다시 켜기`, (x) => api().KillAndRestart(x, s.sec), ids);
});
$("#scenario-desc").textContent = SCENARIOS[0].desc;

// ---- 펌웨어 만들기 ----
let fwLast = "";
const fwCount = (s) => s.split(/[,\s]+/).filter(Boolean).length;

// 차종은 io 차량 차종을 칩으로 고르고(목록에 없으면 입력해 추가), 버전은 쉼표·Space·Enter를
// 누를 때마다 칩이 된다. 만들기는 숨은 칸의 쉼표 목록을 그대로 쓴다.
const fwSel = { models: [], versions: [] };
function fwSync() {
  $("#fw-models").value = fwSel.models.join(", ");
  $("#fw-versions").value = fwSel.versions.join(", ");
  const pending = $("#fw-ver-input")?.value.trim() && !fwSel.versions.includes($("#fw-ver-input").value.trim()) ? 1 : 0;
  const n = fwSel.models.length * (fwSel.versions.length + pending);
  $("#fw-make").textContent = n ? `${n}개 만들기` : "만들기";
}
function renderFwModels() {
  const box = $("#fw-model-chips");
  // 차종을 입력하는 중에는 갱신으로 칸을 다시 그리지 않는다.
  const typing = document.activeElement?.classList.contains("model-add") && box.contains(document.activeElement) && document.activeElement.value;
  if (typing) return;
  const counts = {};
  for (const v of state.snapshot?.vehicles || []) if (v.model) counts[v.model] = (counts[v.model] || 0) + 1;
  const all = [...new Set([...Object.keys(counts), ...fwSel.models])].sort();
  box.innerHTML = all.map((m) => `<button type="button" class="chip-check ${fwSel.models.includes(m) ? "on" : ""}" data-m="${esc(m)}">${esc(m)} <span class="muted">${counts[m] || 0}대</span></button>`).join("")
    + `<input class="model-add" placeholder="차종 추가 후 Enter" aria-label="차종 추가">`;
  fwSync();
}
function renderFwVersions() {
  $("#fw-ver-tokens").innerHTML = fwSel.versions.map((v, i) => `<span class="ver-token">${esc(v)}<button type="button" data-i="${i}" aria-label="${esc(v)} 빼기">×</button></span>`).join("");
  fwSync();
}
function addFwVersions(text) {
  for (const v of text.split(/[,\s]+/).map((x) => x.trim()).filter(Boolean)) if (!fwSel.versions.includes(v)) fwSel.versions.push(v);
  renderFwVersions();
}
// 다른 화면(시나리오 실행 전 확인의 '펌웨어 화면')에서 차종·버전을 채운다.
window.fwSet = (models, versions) => {
  fwSel.models = [...models]; fwSel.versions = [];
  renderFwModels();
  addFwVersions(versions.join(","));
};
$("#fw-model-chips").addEventListener("click", (e) => {
  const b = e.target.closest("button[data-m]");
  if (!b) return;
  const m = b.dataset.m, at = fwSel.models.indexOf(m);
  if (at >= 0) fwSel.models.splice(at, 1); else fwSel.models.push(m);
  renderFwModels();
});
$("#fw-model-chips").addEventListener("keydown", (e) => {
  if (!e.target.classList.contains("model-add") || e.key !== "Enter" || e.isComposing) return;
  const m = e.target.value.trim().toUpperCase();
  if (!m) return;
  if (!fwSel.models.includes(m)) fwSel.models.push(m);
  e.target.blur();
  renderFwModels();
  $("#fw-model-chips .model-add").focus();
});
$("#fw-ver-box").addEventListener("click", (e) => {
  const x = e.target.closest(".ver-token button");
  if (x) { e.preventDefault(); fwSel.versions.splice(+x.dataset.i, 1); renderFwVersions(); }
  $("#fw-ver-input").focus();
});
$("#fw-ver-input").addEventListener("keydown", (e) => {
  const inp = e.target;
  if (e.isComposing) return;
  if (e.key === "," || e.key === " " || e.key === "Enter") {
    e.preventDefault();
    addFwVersions(inp.value); inp.value = "";
  } else if (e.key === "Backspace" && !inp.value && fwSel.versions.length) {
    fwSel.versions.pop(); renderFwVersions();
  }
});
// 붙여 넣기처럼 쉼표·공백이 한꺼번에 들어오면 마지막 조각만 칸에 남긴다.
$("#fw-ver-input").addEventListener("input", (e) => {
  const parts = e.target.value.split(/[,\s]+/);
  if (parts.length < 2) return;
  e.target.value = parts.pop();
  addFwVersions(parts.join(","));
});
// 칸을 떠날 때는 칩으로 바꾸지 않는다. 칸이 두 줄이 되면 누르던 만들기 버튼이 밀려 눌리지 않았다.
// 남은 글은 만들기를 누를 때 칩으로 바꾼다.
$("#fw-ver-input").addEventListener("input", fwSync);
renderFwModels();
renderFwVersions();
window.runtime.EventsOn("firmware:progress", (p) => {
  alertMsg("#fw-msg", `만드는 중… ${p.done} / ${p.total}개 (${p.file.name})`);
});
$("#fw-dir-pick").addEventListener("click", async () => {
  try {
    const d = await api().ChooseFirmwareDir();
    if (d) $("#fw-dir").value = d;
  } catch (e) { alertMsg("#fw-msg", errText(e), true); }
});
$("#fw-make").addEventListener("click", async () => {
  const btn = $("#fw-make");
  if ($("#fw-ver-input").value.trim()) { addFwVersions($("#fw-ver-input").value); $("#fw-ver-input").value = ""; }
  const models = $("#fw-models").value, versions = $("#fw-versions").value;
  const size = parseInt($("#fw-size").value || "0", 10) || 0;
  const n = fwCount(models) * fwCount(versions);
  if (n > 0 && size > 0 && !(await ask(`${n}개 × ${size}MB = ${n * size}MB를 ${$("#fw-dir").value}에 만들까요? 같은 이름이 있으면 덮어씁니다.`, "만들기"))) return;
  btn.disabled = true;
  alertMsg("#fw-msg", "만드는 중…");
  const sign = $("#fw-sign").checked;
  try {
    const files = await api().GenerateFirmware(models, versions, size, $("#fw-dir").value.trim(), sign);
    fwServer = {};
    showFirmware(files);
    refreshFwServer();
    alertMsg("#fw-msg", `${files.length}개 만들어짐${sign ? " · 서명됨" : ""}. 목록은 같은 폴더의 firmware.csv`);
  } catch (e) {
    alertMsg("#fw-msg", errText(e), true);
  } finally { btn.disabled = false; state.config = await api().GetConfig().catch(() => state.config); }
});
let fwFiles = [];
let fwServer = {};
function showFirmware(files) {
  fwFiles = files;
  fwLast = files.length ? files[files.length - 1].path : "";
  $("#fw-register").disabled = !files.length;
  $("#fw-register").textContent = files.length ? `만든 파일 서버에 등록 (${files.length}개)` : "만든 파일 서버에 등록";
  $("#fw-reveal").disabled = !fwLast;
  // 값 칸 안에 앞부분과 복사 버튼을 함께 둬서 표가 카드 폭을 넘지 않게 한다.
  const copyCell = (i, k, n) => {
    const v = files[i][k];
    if (!v) return `<td>-</td>`;
    return `<td class="mono copy-cell" title="${esc(v)}"><span>${esc(v.slice(0, n))}…</span><button type="button" class="mini-btn" data-copy="${i}" data-k="${k}" data-label="복사">복사</button></td>`;
  };
  const tb = $("#fw-files tbody");
  tb.innerHTML = files.map((f, i) => `<tr><td>${esc(f.name)}</td><td>${esc(f.model)}</td><td>${esc(f.version)}</td><td class="num">${bytes(f.size)}</td>
    ${copyCell(i, "sha256", 12)}<td>${esc(f.keyId || "-")}</td>${copyCell(i, "signature", 12)}<td>${fwServerBadge(f)}</td></tr>`).join("");
  tb.querySelectorAll("[data-copy]").forEach((b) => b.addEventListener("click", async () => {
    const ok = await window.runtime.ClipboardSetText(files[b.dataset.copy][b.dataset.k]);
    b.textContent = ok === false ? "복사 실패" : "복사됨";
    setTimeout(() => { b.textContent = b.dataset.label; }, 1500);
  }));
  $("#fw-result").hidden = !files.length;
  $("#fw-files-delete").disabled = !files.some((f) => f.path);
  $("#fw-count").textContent = `만든 파일 ${files.length}개`;
  $("#fw-signed").hidden = !files.length || !files.every((f) => f.signature);
}
// fwServerBadge는 서버 등록 상태다. 아직 모르면(토큰 없음·조회 전) 비워 둔다.
function fwServerBadge(f) {
  const v = fwServer[`${f.model} ${f.version}`];
  if (v === undefined) return "";
  if (v === true) return `<span class="badge ok">서버 등록됨</span>`;
  if (v === false) return `<span class="badge">등록 안 됨</span>`;
  return `<span class="badge bad" title="${esc(v)}">실패</span>`;
}
async function refreshFwServer() {
  if (!fwFiles.length) return;
  try {
    const m = await api().FirmwareServerStatus(fwFiles);
    fwServer = {};
    for (const f of fwFiles) fwServer[`${f.model} ${f.version}`] = !!m[`${f.model} ${f.version}`];
  } catch { fwServer = {}; }
  showFirmware(fwFiles);
}
window.runtime.EventsOn("firmware:register", (p) => {
  if (p.done < p.total) alertMsg("#fw-reg-msg", `올리는 중… ${p.done + 1} / ${p.total}개 (${p.name})`);
});
async function registerFirmware(files) {
  const todo = files.filter((f) => fwServer[`${f.model} ${f.version}`] !== true);
  if (!todo.length) { alertMsg("#fw-reg-msg", "모두 이미 서버에 등록되어 있습니다"); return; }
  const total = todo.reduce((n, f) => n + f.size, 0);
  if (!(await ask(`${todo.length}개(${bytes(total)})를 OTA 서버에 등록합니까? 이미 등록된 차종·버전은 건너뜁니다.`, "등록"))) return;
  const btns = [$("#fw-register"), $("#fw-register-csv")];
  btns.forEach((b) => { b.disabled = true; });
  alertMsg("#fw-reg-msg", "올리는 중…");
  try {
    const res = await api().RegisterFirmware(files);
    for (const r of res) fwServer[`${r.model} ${r.version}`] = r.state === "failed" ? (r.error || "실패") : true;
    const n = (s) => res.filter((r) => r.state === s).length;
    const failed = res.filter((r) => r.state === "failed");
    alertMsg("#fw-reg-msg", `등록됨 ${n("registered")}개 · 건너뜀 ${n("skipped")}개 · 실패 ${failed.length}개${failed.length ? ` (${failed[0].name}: ${failed[0].error})` : ""}`, failed.length > 0);
    showFirmware(fwFiles);
  } catch (e) {
    alertMsg("#fw-reg-msg", errText(e), true);
  } finally { btns.forEach((b) => { b.disabled = false; }); $("#fw-register").disabled = !fwFiles.length; }
}
$("#fw-register").addEventListener("click", () => registerFirmware(fwFiles));
$("#fw-register-csv").addEventListener("click", async () => {
  try {
    const files = await api().FirmwareFromCSV();
    if (!files?.length) return;
    fwServer = {};
    showFirmware(files);
    await refreshFwServer();
    await registerFirmware(files);
  } catch (e) { alertMsg("#fw-reg-msg", errText(e), true); }
});
$("#fw-reveal").addEventListener("click", () => api().RevealInFinder(fwLast).catch((e) => alertMsg("#fw-msg", errText(e), true)));
// 서명은 파일마다 다르다. 만든 폴더의 firmware.csv(서명 포함)를 Finder에서 고른 곳에 저장한다.
$("#fw-csv").addEventListener("click", async () => {
  try {
    const path = await api().ExportFirmwareCSV(fwLast);
    if (path) toast(`CSV 저장됨: ${path}`, 3000);
  } catch (e) { alertMsg("#fw-msg", errText(e), true); }
});

// 만든 파일 지우기: 이 컴퓨터의 .bin과 firmware.csv 줄만 지운다. 서버에 등록된 것은 그대로다.
$("#fw-files-delete").addEventListener("click", async () => {
  const files = fwFiles.filter((f) => f.path);
  if (!files.length) return;
  if (!(await ask(`만든 파일 ${files.length}개를 이 컴퓨터에서 지웁니까? firmware.csv에서도 빠지고, 서버에 등록된 펌웨어는 그대로입니다.`, "만든 파일 지우기"))) return;
  try {
    const n = await api().DeleteFirmwareFiles(files);
    showFirmware([]);
    alertMsg("#fw-msg", `만든 파일 ${n}개 지워짐`);
  } catch (e) { alertMsg("#fw-msg", errText(e), true); }
});

// ---- 서버 펌웨어 ----
// 서버에 등록된 펌웨어를 불러와 골라 지운다. 지우면 서버 기록과 Origin 저장소 파일이
// 함께 지워진다(DELETE /api/v1/admin/artifacts/{id}). 캠페인이 쓰는 펌웨어는 서버가 거절한다.
let fwServerArts = [];
let fwCamps = [];
let fwCampsLoaded = false;
const fwServerPicked = new Set();
const FW_STATUS = { ACTIVE: ["사용 가능", "ok"], REVOKED: ["폐기됨", "warn"] };
function renderFwServerList(fails = {}) {
  $("#fw-server-count").textContent = fwServerArts.length ? `${fwServerArts.length}개` : "";
  $("#fw-server-list").innerHTML = fwServerArts.length ? fwServerArts.map((a) => {
    const [label, cls] = FW_STATUS[a.status] || [a.status || "-", ""];
    const err = fails[a.artifactId];
    return `<li class="${err ? "failed" : ""}"><label class="chip-check"><input type="checkbox" data-art="${a.artifactId}" ${fwServerPicked.has(a.artifactId) ? "checked" : ""}>
      <span class="fw-art"><b>${esc(a.model)} ${esc(a.version)}</b><small>#${a.artifactId} · ${bytes(a.fileSize || 0)}${campUse(a)}${err ? ` · <span class="error">${esc(err)}</span>` : ""}</small></span></label>
      <span class="badge ${cls}">${esc(label)}</span></li>`;
  }).join("") : '<li class="muted">불러오기를 누르면 서버 펌웨어 목록이 나옵니다</li>';
  $("#fw-server-delete").disabled = !fwServerPicked.size;
  $("#fw-server-delete").textContent = fwServerPicked.size ? `고른 펌웨어 ${fwServerPicked.size}개 삭제 (서버 · Origin)` : "고른 펌웨어 삭제 (서버 · Origin)";
}
// campUse는 펌웨어(차종·버전)를 쓰는 캠페인 수다. 캠페인을 불러오기 전에는 비운다.
function campUse(a) {
  if (!fwCampsLoaded) return "";
  const n = fwCamps.filter((c) => c.model === a.model && c.targetVersion === a.version).length;
  return n ? ` · 캠페인 ${n}개가 씀` : "";
}
async function loadFwServer() {
  if (!fwCampsLoaded) loadFwCamps();
  alertMsg("#fw-server-msg", "불러오는 중…");
  try {
    fwServerArts = (await api().ServerFirmware()) || [];
    const ids = new Set(fwServerArts.map((a) => a.artifactId));
    for (const id of [...fwServerPicked]) if (!ids.has(id)) fwServerPicked.delete(id);
    renderFwServerList();
    alertMsg("#fw-server-msg", "");
  } catch (e) { alertMsg("#fw-server-msg", errText(e), true); }
}
$("#fw-server-load").addEventListener("click", loadFwServer);
$("#fw-server-list").addEventListener("change", (e) => {
  const c = e.target.closest("[data-art]");
  if (!c) return;
  const id = Number(c.dataset.art);
  if (c.checked) fwServerPicked.add(id); else fwServerPicked.delete(id);
  renderFwServerList();
});
$("#fw-server-delete").addEventListener("click", async () => {
  const ids = [...fwServerPicked];
  const names = fwServerArts.filter((a) => fwServerPicked.has(a.artifactId)).map((a) => `${a.model} ${a.version}`);
  if (!ids.length || !(await ask(`펌웨어 ${ids.length}개(${names.slice(0, 5).join(", ")}${names.length > 5 ? " 외" : ""})를 서버와 Origin 저장소에서 지웁니까? 되돌릴 수 없습니다.`, "삭제"))) return;
  alertMsg("#fw-server-msg", "지우는 중…");
  try {
    const res = await api().DeleteServerFirmware(ids);
    const fails = {};
    for (const r of res) if (r.error) fails[r.artifactId] = r.error;
    const ok = res.length - Object.keys(fails).length;
    for (const r of res) if (!r.error) fwServerPicked.delete(r.artifactId);
    fwServerArts = fwServerArts.filter((a) => !res.some((r) => r.artifactId === a.artifactId && !r.error));
    renderFwServerList(fails);
    alertMsg("#fw-server-msg", `삭제됨 ${ok}개${Object.keys(fails).length ? ` · 실패 ${Object.keys(fails).length}개` : ""}`, Object.keys(fails).length > 0);
    if (ok) refreshFwServer();
  } catch (e) { alertMsg("#fw-server-msg", errText(e), true); }
});
renderFwServerList();

// 서버 캠페인을 불러와 골라 지운다(DELETE /api/v1/admin/campaigns/{id}). 펌웨어가
// ARTIFACT_IN_USE로 지워지지 않을 때 그 펌웨어를 쓰는 캠페인을 먼저 지우는 데 쓴다.
const fwCampPicked = new Set();
const CAMP_STATUS = { ACTIVE: ["진행 중", "ok"], PAUSED: ["멈춤", "warn"], INACTIVE: ["비활성", ""] };
function renderFwCamps(fails = {}) {
  $("#fw-camp-count").textContent = fwCamps.length ? `${fwCamps.length}개` : "";
  $("#fw-camp-list").innerHTML = fwCamps.length ? fwCamps.map((c) => {
    const [label, cls] = CAMP_STATUS[c.status] || [c.status || "-", ""];
    const err = fails[c.campaignId];
    return `<li class="${err ? "failed" : ""}"><label class="chip-check"><input type="checkbox" data-camp="${c.campaignId}" ${fwCampPicked.has(c.campaignId) ? "checked" : ""}>
      <span class="fw-art"><b>${esc(c.name)}</b><small>#${c.campaignId} · ${esc(c.model)} ${esc(c.targetVersion)}${err ? ` · <span class="error">${esc(err)}</span>` : ""}</small></span></label>
      <span class="badge ${cls}">${esc(label)}</span></li>`;
  }).join("") : `<li class="muted">${fwCampsLoaded ? "캠페인이 없습니다" : "불러오기를 누르면 서버 캠페인 목록이 나옵니다"}</li>`;
  $("#fw-camp-delete").disabled = !fwCampPicked.size;
  $("#fw-camp-delete").textContent = fwCampPicked.size ? `고른 캠페인 ${fwCampPicked.size}개 삭제` : "고른 캠페인 삭제";
}
async function loadFwCamps() {
  alertMsg("#fw-camp-msg", "불러오는 중…");
  try {
    fwCamps = (await api().ServerCampaigns()) || [];
    fwCampsLoaded = true;
    const ids = new Set(fwCamps.map((c) => c.campaignId));
    for (const id of [...fwCampPicked]) if (!ids.has(id)) fwCampPicked.delete(id);
    renderFwCamps();
    renderFwServerList();
    alertMsg("#fw-camp-msg", "");
  } catch (e) { alertMsg("#fw-camp-msg", errText(e), true); }
}
$("#fw-camp-load").addEventListener("click", loadFwCamps);
$("#fw-camp-list").addEventListener("change", (e) => {
  const c = e.target.closest("[data-camp]");
  if (!c) return;
  const id = Number(c.dataset.camp);
  if (c.checked) fwCampPicked.add(id); else fwCampPicked.delete(id);
  renderFwCamps();
});
// 캠페인 정리는 "비활성 → 유실 집계 → 삭제" 순서다(DeleteServerCampaigns). 진행 중·멈춤
// 캠페인은 먼저 비활성으로 바꾸고, io에서 그 캠페인을 받는 중·설치 중인 차량이 남으면 지우지
// 않고 알린다. 사용자가 그래도 지우기를 고르면 그 캠페인만 다시 보내 지운다.
const flightText = (f) => `받는 중 ${f?.downloading || 0}대 · 설치 중 ${f?.installing || 0}대`;
const flightTotal = (f) => (f?.downloading || 0) + (f?.installing || 0);
$("#fw-camp-delete").addEventListener("click", async () => {
  const ids = [...fwCampPicked];
  if (!ids.length) return;
  alertMsg("#fw-camp-msg", "캠페인 상태와 io 차량을 확인하는 중…");
  let checks;
  try { checks = (await api().CheckServerCampaigns(ids)) || []; } catch (e) { alertMsg("#fw-camp-msg", errText(e), true); return; }
  alertMsg("#fw-camp-msg", "");
  const nameOf = (id) => fwCamps.find((c) => c.campaignId === id)?.name || `#${id}`;
  const lines = checks.map((c) => `· ${nameOf(c.campaignId)} — ${(CAMP_STATUS[c.status] || [c.status || "서버에 없음"])[0]} · ${flightText(c.inFlight)}`);
  const live = checks.filter((c) => c.status === "ACTIVE" || c.status === "PAUSED").length;
  const busy = checks.filter((c) => flightTotal(c.inFlight) > 0).length;
  if (!(await ask(`캠페인 ${ids.length}개를 서버에서 지웁니까? 업데이트 결과·차량 이벤트 이력도 함께 지워지고 되돌릴 수 없습니다. 지우기 전 집계는 결과 저장 폴더의 CSV에 남깁니다.\n${lines.slice(0, 10).join("\n")}${lines.length > 10 ? `\n외 ${lines.length - 10}개` : ""}${live ? `\n진행 중·멈춤 캠페인 ${live}개는 먼저 비활성으로 바꿉니다.` : ""}${busy ? `\n받는 중·설치 중 차량이 남은 캠페인 ${busy}개는 비활성으로만 바꾸고 지우지 않습니다.` : ""}`, "삭제"))) return;
  alertMsg("#fw-camp-msg", "비활성으로 바꾸고 지우는 중…");
  try {
    let out = await api().DeleteServerCampaigns(ids, false);
    let res = out.results || [];
    const statsFiles = [out.statsFile].filter(Boolean);
    const statsErrors = [out.statsError].filter(Boolean);
    const held = res.filter((r) => !r.deleted && flightTotal(r.inFlight) > 0);
    if (held.length && await ask(`캠페인 ${held.length}개는 비활성으로 바꿨지만 차량이 남아 지우지 않았습니다.\n${held.map((r) => `· ${r.name || `#${r.campaignId}`} — ${flightText(r.inFlight)}`).join("\n")}\n지금 지우면 이 차량들의 결과가 서버에 남지 않습니다. 0대가 된 뒤 다시 지우는 것을 권합니다. 그래도 지웁니까?`, "그래도 삭제")) {
      alertMsg("#fw-camp-msg", "지우는 중…");
      // 두 번째 호출이 실패해도 첫 호출에서 지운 결과와 집계 파일은 화면에 반영한다.
      try {
        out = await api().DeleteServerCampaigns(held.map((r) => r.campaignId), true);
        const again = new Map((out.results || []).map((r) => [r.campaignId, r]));
        res = res.map((r) => again.has(r.campaignId) ? { ...again.get(r.campaignId), status: r.status, deactivated: r.deactivated } : r);
        if (out.statsFile) statsFiles.push(out.statsFile);
        if (out.statsError) statsErrors.push(out.statsError);
      } catch (e) {
        const heldIds = new Set(held.map((r) => r.campaignId));
        res = res.map((r) => heldIds.has(r.campaignId) ? { ...r, error: errText(e) } : r);
      }
    }
    const fails = {};
    for (const r of res) if (!r.deleted) fails[r.campaignId] = r.error || "지우지 않음";
    const ok = res.filter((r) => r.deleted).length;
    for (const r of res) if (r.deleted) fwCampPicked.delete(r.campaignId);
    const deactivated = new Set(res.filter((r) => r.deactivated).map((r) => r.campaignId));
    fwCamps = fwCamps.filter((c) => !res.some((r) => r.campaignId === c.campaignId && r.deleted))
      .map((c) => deactivated.has(c.campaignId) ? { ...c, status: "INACTIVE" } : c);
    renderFwCamps(fails);
    renderFwServerList();
    const nFail = Object.keys(fails).length;
    const tail = [
      statsFiles.length ? `집계 ${statsFiles.join(", ")}` : "",
      statsErrors.length ? `집계 파일 쓰기 실패: ${statsErrors.join(", ")}` : "",
    ].filter(Boolean).join(" · ");
    alertMsg("#fw-camp-msg", `삭제됨 ${ok}개${nFail ? ` · 지우지 않음 ${nFail}개` : ""}${tail ? ` · ${tail}` : ""}`, nFail > 0 || statsErrors.length > 0);
  } catch (e) { alertMsg("#fw-camp-msg", errText(e), true); }
});
renderFwCamps();

// ---- 설정 ----
async function loadSettings() {
  const c = await api().GetConfig();
  state.config = c;
  const f = $("#settings-form");
  for (const el of f.elements) if (el.name) el.value = c[el.name] ?? "";
  const m = c.defaultMix?.[0] || {};
  $$("#default-mix input").forEach((i) => { i.value = m[i.dataset.k] ?? ""; });
  $("#fw-dir").value = c.firmwareDir || "";
  $("#use-run-server").checked = !!c.useRunServer;
  window.refreshRunServer?.();
  await showTokenState();
  await showAdminTokenState();
}
$("#settings-save").addEventListener("click", async () => {
  const c = { ...state.config };
  for (const el of $("#settings-form").elements) if (el.name) c[el.name] = el.value.trim();
  c.refreshSeconds = Math.max(5, parseInt(c.refreshSeconds || "30", 10));
  const m = { percent: 100 };
  $$("#default-mix input").forEach((i) => { m[i.dataset.k] = i.value.trim(); });
  c.defaultMix = [m];
  c.useRunServer = $("#use-run-server").checked;
  try {
    await api().SaveConfig(c);
    state.config = c;
    window.refreshRunServer?.();
    startTimer();
    alertMsg("#settings-msg", "저장되었습니다");
  } catch (e) { alertMsg("#settings-msg", errText(e), true); }
});
$("#conn-check").addEventListener("click", async () => {
  alertMsg("#settings-msg", "확인 중…");
  try {
    const out = await api().CheckConnection();
    alertMsg("#settings-msg", `연결됨 · Docker ${out.trim().replace("\n", ", ")}`);
  } catch (e) { alertMsg("#settings-msg", errText(e), true); }
});
async function showTokenState(note = "") {
  const el = $("#token-state");
  try {
    const has = await api().HasGrafanaToken();
    el.textContent = has ? `저장됨${note}` : "없음";
    el.title = has ? "" : "없으면 Grafana 구간 표시를 건너뜁니다";
    el.classList.toggle("ok", has);
    el.classList.toggle("warn", !has);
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
    el.textContent = has ? `저장됨${note}` : "없음";
    el.title = has ? "" : "없으면 지우기 때 서버 차량이 남고, 캠페인 시나리오를 실행할 수 없습니다";
    el.classList.toggle("ok", has);
    el.classList.toggle("warn", !has);
    el.classList.remove("error");
  } catch (e) {
    el.textContent = `키체인 확인 실패: ${errText(e)}`;
    el.classList.add("error");
  }
}
$("#admin-token-save").addEventListener("click", async () => {
  const t = $("#admin-token").value.trim();
  if (!t) return alertMsg("#admin-token-state", "토큰을 넣어 주십시오", true);
  try {
    await api().SetAdminToken(t);
    $("#admin-token").value = "";
    await showAdminTokenState(` · ${new Date().toLocaleTimeString("ko-KR", { hour12: false })}`);
  } catch (e) { alertMsg("#admin-token-state", `키체인 저장 실패: ${errText(e)}`, true); }
});
$("#token-save").addEventListener("click", async () => {
  const t = $("#token").value.trim();
  if (!t) return alertMsg("#token-state", "토큰을 넣어 주십시오", true);
  try {
    await api().SetGrafanaToken(t);
    $("#token").value = "";
    await showTokenState(` · ${new Date().toLocaleTimeString("ko-KR", { hour12: false })}`);
  } catch (e) { alertMsg("#token-state", `키체인 저장 실패: ${errText(e)}`, true); }
});

// 경로 칸 옆 Finder 버튼. 파일·폴더를 고르면 칸에 넣고, 저장은 저장 버튼으로 한다.
$$("[data-pick-file], [data-pick-dir]").forEach((b) => b.addEventListener("click", async () => {
  const name = b.dataset.pickFile || b.dataset.pickDir;
  const el = $("#settings-form").elements[name];
  try {
    const path = b.dataset.pickFile ? await api().ChooseFile("파일 선택", el.value) : await api().ChooseDir("폴더 선택", el.value);
    if (path) el.value = path;
  } catch (e) { alertMsg("#settings-msg", errText(e), true); }
}));

// Mac 공개 키를 io의 authorized_keys에 넣는다. 키가 없으면 만들고, 지금 SSH로 못 붙으면
// io 비밀번호를 한 번 물어 그걸로 붙어 넣는다. 비밀번호는 저장하지 않는다.
// 앱이 부르는 ssh·ssh-keygen이 이 컴퓨터에 있는지 본다. Windows는 'OpenSSH 클라이언트'
// 기능이 꺼져 있으면 없다. 없으면 켤 때 한 번 위쪽 알림으로도 알린다.
async function showClients(startup = false) {
  const el = $("#clients-state");
  try {
    const tools = await api().CheckClients();
    const missing = tools.filter((t) => !t.ok);
    el.textContent = missing.length ? `${missing.map((t) => t.name).join(" · ")} 없음` : "모두 있음";
    el.className = `badge ${missing.length ? "bad" : "ok"}`;
    el.title = tools.map((t) => `${t.name} (${t.purpose}): ${t.ok ? t.path : "없음"}`).join("\n");
    $("#clients-detail").textContent = missing.length ? missing[0].hint : (tools.find((t) => t.version)?.version || "");
    if (startup && missing.length) toast(osText(`${missing.map((t) => t.name).join(", ")}이 없어 io에 접속할 수 없습니다. 설정 → 연결을 확인합니다`), 10000);
  } catch (e) {
    el.textContent = "확인 실패";
    el.title = errText(e);
    el.className = "badge bad";
  }
}
$("#clients-check").addEventListener("click", () => showClients());

async function showSSHKeyState() {
  const el = $("#sshkey-state");
  try {
    const st = await api().SSHKeyState();
    el.textContent = st.registered ? "등록됨" : st.exists ? "미등록" : "키 없음";
    el.title = st.path || "";
    el.className = `badge ${st.registered ? "ok" : "warn"}`;
  } catch (e) {
    el.textContent = "확인 실패";
    el.title = errText(e);
    el.className = "badge bad";
  }
}
$("#sshkey-register").addEventListener("click", async () => {
  const btn = $("#sshkey-register");
  btn.disabled = true;
  try {
    let r = await api().RegisterSSHKey("");
    if (r.needPassword) {
      const pw = await ask(`${r.host}에 SSH 키로 붙지 못했습니다. io 비밀번호를 한 번 넣으면 공개 키를 등록합니다. 비밀번호는 저장하지 않습니다.`, "등록", { placeholder: "io 비밀번호", password: true });
      if (pw === false) return;
      r = await api().RegisterSSHKey(pw);
    }
    alertMsg("#settings-msg", r.message);
  } catch (e) {
    alertMsg("#settings-msg", errText(e), true);
  } finally {
    btn.disabled = false;
    showSSHKeyState();
  }
});

// ---- 앱 업데이트 ----
// 시작할 때와 1분마다 GitHub Release의 최신 버전을 보고, 새 버전이 있으면
// 사이드바에 업데이트 버튼을 띄운다. 누르면 새 버전을 받아 앱을 바꾸고 다시 연다.
async function checkUpdate(manual = false) {
  const ver = $("#version-check");
  const btn = $("#update-btn");
  // 위 줄은 상태(최신·확인 중·확인 실패), 아래 줄은 버전이다. 새 버전이 있으면 상태 줄은 비운다.
  const show = (state, v) => {
    ver.innerHTML = `${state ? `<span class="ver-state">${esc(state)}</span>` : ""}<span class="ver-num mono">${esc(v)}</span>`;
  };
  if (manual) show("확인 중…", ver.querySelector(".ver-num")?.textContent || "v-");
  try {
    const u = await api().CheckUpdate();
    show(u.available ? "" : "최신", `v${u.current}`);
    ver.title = `최신 v${u.latest}. 눌러서 다시 확인`;
    $("#update-card").hidden = !u.available;
    $("#update-versions").textContent = `v${u.current} → v${u.latest}`;
    btn.textContent = "업데이트 및 재시작";
    btn.dataset.latest = u.latest;
    btn.dataset.current = u.current;
  } catch (e) {
    show("확인 실패", `v${await api().AppVersion().catch(() => "-")}`);
    ver.title = errText(e);
  }
}
$("#version-check").addEventListener("click", () => checkUpdate(true));
$("#update-btn").addEventListener("click", async () => {
  const btn = $("#update-btn");
  const { latest, current } = btn.dataset;
  if (!(await ask(`v${current} → v${latest}로 업데이트할까요? 새 버전을 받아 바꾸고 앱을 다시 엽니다. 띄운 차량은 io에서 계속 돕니다.`, "업데이트"))) return;
  btn.disabled = true;
  btn.textContent = "받는 중…";
  try {
    await api().InstallUpdate();
    btn.textContent = "다시 여는 중…";
  } catch (e) {
    btn.disabled = false;
    btn.textContent = "업데이트 및 재시작";
    await ask(`업데이트 실패: ${errText(e)}`, "닫기");
  }
});
// 로그인 없는 GitHub API는 IP마다 1시간 60번이다. 같은 공유기 뒤 앱 5개 기준 10분이면 30번이라
// 손으로 다시 확인할 여유가 남는다(ETag 304는 한도에 세지 않는다).
setInterval(() => { if (!state.demo) checkUpdate(); }, 10 * 60 * 1000);

$("#refresh-now").addEventListener("click", () => {
  if (state.refreshing) toast("갱신 중입니다. 끝나면 한 번 더 읽습니다");
  refresh();
});

// startTimer는 다음 갱신을 지금부터 갱신 주기 뒤로 잡는다. setInterval로 두면
// io가 바빠 현황 한 번이 주기보다 오래 걸릴 때 겹친 틱이 건너뛰어져 실제 주기가
// 설정과 어긋난다. 그래서 갱신이 끝날 때마다, 그리고 주기를 바꿀 때 다시 잡는다.
function startTimer() {
  if (state.timer) clearTimeout(state.timer);
  const sec = refreshSeconds();
  state.timer = setTimeout(refresh, sec * 1000);
  showRefreshEvery(state.forcedRefresh || Math.max(5, state.config?.refreshSeconds || 30));
}
// refreshSeconds는 지금 쓰는 갱신 주기다. 시연 모드 주기 > 관리자 지정 > 내 설정 순이다.
function refreshSeconds() {
  if (state.demo) return Math.max(3, parseInt($("#demo-every").value, 10) || 5);
  return state.forcedRefresh || Math.max(5, state.config?.refreshSeconds || 30);
}

// ---- 화면별 현황 조각 ----
// 현황은 조각으로 나눠 읽는다(fleet.Part*). 화면에 필요한 조각만 io에서 읽고, 나머지는
// 앱이 마지막으로 읽은 내용을 그대로 보인다. io 조각(자원·접속한 앱·주기 지정)은 늘 읽는다.
// 상태 파일을 모으는 states 조각이 가장 무겁다.
const TAB_PARTS = {
  home: ["vehicles", "states", "scenario"],
  vehicles: ["vehicles", "states"],
  launch: ["vehicles"],
  campaign: ["vehicles", "states", "scenario"],
  faults: ["vehicles", "states"],
  logs: ["vehicles"],
  settings: [],
  help: [],
  demo: ["vehicles", "states"],
};
function wantParts() {
  return TAB_PARTS[state.demo ? "demo" : state.tab] || [];
}
// partsStale은 이 화면 조각 가운데 한 주기보다 오래전에 읽은(또는 안 읽은) 것이 있는지다.
function partsStale() {
  const at = state.snapshot?.partsAt || {};
  const limit = refreshSeconds() * 1000;
  return wantParts().some((p) => !at[p] || Date.now() - at[p] > limit);
}

// ---- 관리자 주기 지정 ----
// hyn128 계정이 설정 → 접속한 앱에서 앱마다 주기를 정하면 io의 refresh.json에 남는다.
// 내 몫이 있으면 그 주기를 쓰고 위쪽 주기 고르기를 잠근다.
const REFRESH_ADMIN = "hyn128";
function applyRefreshRule(rule) {
  state.refreshRule = rule || null;
  const mine = rule && rule.by === REFRESH_ADMIN ? rule.clients?.[state.owner] || 0 : 0;
  const changed = mine !== (state.forcedRefresh || 0);
  state.forcedRefresh = mine || 0;
  $("#refresh-every").disabled = !!mine;
  const badge = $("#refresh-forced");
  badge.hidden = !mine;
  badge.textContent = mine ? `${REFRESH_ADMIN} 지정` : "";
  badge.title = mine ? `${REFRESH_ADMIN} 계정이 이 앱의 갱신 주기를 ${secText(mine)}로 정했습니다. 내 설정은 지정이 풀리면 다시 씁니다` : "";
  if (changed && !state.demo) toast(mine ? `${REFRESH_ADMIN}이 갱신 주기를 ${secText(mine)}로 정함` : "갱신 주기 지정이 풀려 내 설정으로 돌아감");
}
function secText(sec) { return sec % 60 ? `${sec}초` : `${sec / 60}분`; }

// ---- 시연 모드 ----
// 히트맵만 짧은 주기로 읽는다. 버전 업데이트 확인·핀 목록 같은 다른 주기 호출도 쉰다.
function setDemo(on) {
  if (state.demo === on) return;
  state.demo = on;
  document.body.classList.toggle("demo", on);
  $("#demo-toggle").classList.toggle("on", on);
  $("#demo-toggle").setAttribute("aria-pressed", String(on));
  $("#demo-toggle").textContent = on ? "시연 끝내기" : "시연 모드";
  if (on) {
    state.beforeDemo = state.tab;
    showTab("demo");
    refresh();
  } else {
    if (state.tab === "demo") showTab(state.beforeDemo && state.beforeDemo !== "demo" ? state.beforeDemo : "home");
    startTimer();
  }
}
$("#demo-toggle").addEventListener("click", () => setDemo(!state.demo));
$("#demo-every").addEventListener("change", () => { localStorage.setItem("demoEvery", $("#demo-every").value); startTimer(); });
if (localStorage.getItem("demoEvery")) $("#demo-every").value = localStorage.getItem("demoEvery");

// 위쪽 갱신 주기 고르기. 설정의 현황 갱신(초)과 같은 값이며, 바꾸면 바로 저장한다.
// 설정에서 목록에 없는 값을 넣었으면 그 값도 고를 수 있게 더한다.
function showRefreshEvery(sec) {
  const sel = $("#refresh-every");
  if (![...sel.options].some((o) => o.value === String(sec))) {
    const o = new Option(sec % 60 ? `${sec}초` : `${sec / 60}분`, String(sec));
    const after = [...sel.options].find((x) => Number(x.value) > sec);
    sel.add(o, after || null);
  }
  sel.value = String(sec);
}
$("#refresh-every").addEventListener("change", async (e) => {
  const sec = Math.max(5, parseInt(e.target.value, 10) || 30);
  const prev = state.config.refreshSeconds;
  const c = { ...state.config, refreshSeconds: sec };
  try {
    await api().SaveConfig(c);
    state.config = c;
    $("#settings-form").elements.refreshSeconds.value = sec;
    toast(`갱신 주기 ${e.target.selectedOptions[0]?.textContent || `${sec}초`}로 바뀜`);
    refresh();
  } catch (err) {
    showRefreshEvery(prev);
    await ask(`갱신 주기 저장 실패: ${errText(err)}`, "닫기");
  }
});

// ---- Grafana 구간 ----
// 위쪽 버튼으로 원할 때 구간을 시작하고 마감한다. 띄우기는 구간을 만들지 않는다.
// 열린 구간은 앱 설정 폴더에 남아 앱을 껐다 켜도 이어서 마감할 수 있다.
let openAnnot = null;
function showAnnot() {
  const btn = $("#annot-btn");
  btn.classList.toggle("on", !!openAnnot);
  if (!openAnnot) {
    btn.textContent = "구간 시작";
    btn.title = "Grafana에 부하 시험 구간(태그 loadtest)을 지금 시각으로 시작합니다";
    return;
  }
  const sec = Math.max(0, Math.floor(Date.now() / 1000) - openAnnot.startedAt);
  const hh = Math.floor(sec / 3600), mm = String(Math.floor((sec % 3600) / 60)).padStart(2, "0"), ss = String(sec % 60).padStart(2, "0");
  btn.textContent = `● 구간 기록 중 ${hh ? hh + ":" : ""}${mm}:${ss}`;
  btn.title = `${openAnnot.text} (${new Date(openAnnot.startedAt * 1000).toLocaleTimeString()} 시작). 누르면 지금 시각으로 마감합니다`;
}
setInterval(() => { if (openAnnot) showAnnot(); }, 1000);
$("#annot-btn").addEventListener("click", async () => {
  const btn = $("#annot-btn");
  try {
    if (openAnnot) {
      if (!(await ask(`"${openAnnot.text}" 구간을 지금 마감할까요?`, "마감"))) return;
      btn.disabled = true;
      await api().EndAnnotation();
      openAnnot = null;
    } else {
      const text = await ask("Grafana에 남길 구간 이름 (비우면 \"부하 시험 <날짜 시각>\")", "시작", { placeholder: "예: phase 1 SONATA 1.1.0" });
      if (text === false) return;
      btn.disabled = true;
      openAnnot = await api().StartAnnotation(text);
    }
  } catch (e) {
    await ask(`Grafana 구간 실패: ${errText(e)}`, "닫기");
  } finally {
    btn.disabled = false;
    showAnnot();
  }
});
// ---- 핀 ----
// 문제가 보인 한 시점을 Grafana에 남긴다(태그 loadtest-pin). 시각은 창을 연 때로
// 고정해, 메모를 쓰는 동안 시각이 밀리지 않게 한다. 분류는 마지막 고른 것을 기억한다.
const PIN_CAT_KEY = "pinCategory";
let pinAt = 0;
function pinCat() { return localStorage.getItem(PIN_CAT_KEY) || "POINT"; }
function showPinCats() {
  const cur = pinCat();
  $$("#pin-cats button").forEach((b) => { const on = b.dataset.cat === cur; b.classList.toggle("on", on); b.setAttribute("aria-checked", on); });
}
function pinParts(text) {
  const m = /^\[([A-Z]+)\]\s*(.*)$/.exec(text || "");
  return m ? { cat: m[1], memo: m[2] } : { cat: "", memo: text || "" };
}
const isPin = (a) => (a.tags || []).includes("loadtest-pin");
const pinClock = (ms) => { const d = new Date(ms); return [d.getHours(), d.getMinutes(), d.getSeconds()].map((n) => String(n).padStart(2, "0")).join(":"); };
async function loadPins() {
  const ul = $("#pin-list");
  try {
    const list = (await api().RecentPins()) || [];
    ul.innerHTML = list.length ? list.map((p) => {
      const { cat, memo } = pinParts(p.text);
      return `<li><span class="mono">${pinClock(p.time)}</span>${cat ? `<span class="pin-tag">${esc(cat)}</span>` : ""}<span class="pin-memo" title="${esc(memo)}">${esc(memo || "메모 없음")}</span></li>`;
    }).join("") : `<li class="muted">아직 찍은 핀이 없습니다</li>`;
  } catch (e) { ul.innerHTML = `<li class="muted">${esc(errText(e))}</li>`; }
}
function setPinPop(open) {
  $("#pin-pop").hidden = !open;
  $("#pin-btn").classList.toggle("open", open);
  $("#pin-btn").setAttribute("aria-expanded", open);
  if (!open) return;
  pinAt = Date.now();
  $("#pin-time").textContent = pinClock(pinAt);
  $("#pin-memo").value = "";
  showPinCats();
  $("#pin-memo").focus();
  loadPins();
}
async function dropPin() {
  const ok = $("#pin-ok");
  if (ok.disabled) return;
  ok.disabled = true;
  try {
    const p = await api().AddPin(pinCat(), $("#pin-memo").value, pinAt);
    setPinPop(false);
    toast(`핀 남김 ${pinClock(p.time)} · ${p.text}`, 2400);
  } catch (e) {
    toast(`핀 실패: ${errText(e)}`, 4000, true);
  } finally { ok.disabled = false; }
}
$("#pin-btn").addEventListener("click", () => setPinPop($("#pin-pop").hidden));
$("#pin-cats").addEventListener("click", (e) => {
  const b = e.target.closest("button[data-cat]");
  if (!b) return;
  localStorage.setItem(PIN_CAT_KEY, b.dataset.cat);
  showPinCats();
  $("#pin-memo").focus();
});
$("#pin-ok").addEventListener("click", dropPin);
$("#pin-cancel").addEventListener("click", () => setPinPop(false));
$("#pin-pop").addEventListener("keydown", (e) => {
  if (e.key === "Escape") { e.stopPropagation(); setPinPop(false); $("#pin-btn").focus(); }
  if (e.key === "Enter" && e.target.id === "pin-memo" && !e.isComposing) { e.preventDefault(); dropPin(); }
});
document.addEventListener("mousedown", (e) => {
  if (!$("#pin-pop").hidden && !e.target.closest(".pin-wrap")) setPinPop(false);
});

// ---- 설정: Grafana 구간 목록·삭제 ----
state.annots = [];
const annotSelected = new Set();
function annotRange(a) {
  const f = (ms) => new Date(ms).toLocaleString("ko-KR", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
  const open = !a.timeEnd || a.timeEnd === a.time;
  return { open, text: `${f(a.time)} ~ ${open ? "열림" : f(a.timeEnd).split(" ").pop()}` };
}
function annotLength(a) {
  const sec = Math.round((a.timeEnd - a.time) / 1000);
  if (sec < 60) return `${sec}초`;
  const m = Math.round(sec / 60);
  return m < 60 ? `${m}분` : `${Math.floor(m / 60)}시간${m % 60 ? ` ${m % 60}분` : ""}`;
}
function renderAnnots() {
  const list = state.annots;
  $("#annot-list").hidden = !list.length;
  $("#annot-foot").hidden = !list.length;
  $("#annot-count").hidden = false;
  const pins = list.filter(isPin).length;
  $("#annot-count").textContent = `구간 ${(list.length - pins).toLocaleString()}개 · 핀 ${pins.toLocaleString()}개`;
  $("#annot-list tbody").innerHTML = list.map((a) => {
    const pin = isPin(a);
    const r = pin ? { open: false, text: `${annotRange(a).text.split(" ~ ")[0]} 시점` } : annotRange(a);
    const on = annotSelected.has(a.id);
    return `<tr class="${on ? "on" : ""}" data-id="${a.id}"><td class="check"><input type="checkbox" ${on ? "checked" : ""} aria-label="${esc(a.text)} 고르기"></td>
      <td class="name" title="${esc(a.text)}">${esc(a.text || "(이름 없음)")}</td><td>${esc(r.text)}</td>
      <td class="${pin ? "pin" : r.open ? "open" : ""}">${pin ? "핀" : r.open ? "진행 중" : annotLength(a)}</td></tr>`;
  }).join("");
  $("#annot-sel").textContent = `${annotSelected.size}개 선택됨`;
  $("#annot-delete").disabled = !annotSelected.size;
  const one = annotSelected.size === 1 ? list.find((a) => annotSelected.has(a.id)) : null;
  $("#annot-report").disabled = !one || isPin(one) || annotRange(one).open;
  $("#annot-all").checked = list.length > 0 && annotSelected.size === list.length;
}
async function loadAnnots(quiet = false) {
  if (!quiet) alertMsg("#annot-msg", "불러오는 중…");
  try {
    state.annots = (await api().ListAnnotations()) || [];
    for (const id of [...annotSelected]) if (!state.annots.some((a) => a.id === id)) annotSelected.delete(id);
    renderAnnots();
    if (!quiet) alertMsg("#annot-msg", state.annots.length ? `${state.annots.length}개 불러옴` : "남긴 구간과 핀이 없습니다");
  } catch (e) { alertMsg("#annot-msg", errText(e), true); }
}
$("#annot-load").addEventListener("click", loadAnnots);
$("#annot-list").addEventListener("click", (e) => {
  const tr = e.target.closest("tr[data-id]");
  if (!tr) return;
  const id = Number(tr.dataset.id);
  if (annotSelected.has(id)) annotSelected.delete(id); else annotSelected.add(id);
  renderAnnots();
});
$("#annot-all").addEventListener("change", (e) => {
  annotSelected.clear();
  if (e.target.checked) state.annots.forEach((a) => annotSelected.add(a.id));
  renderAnnots();
});
$("#annot-report").addEventListener("click", async () => {
  const [id] = [...annotSelected];
  if (!id) return;
  alertMsg("#annot-msg", "구간 리포트 만드는 중… (지표·로그 조회)");
  try {
    alertMsg("#annot-msg", `리포트 저장됨: ${await api().RangeReport(id)}`);
  } catch (e) { alertMsg("#annot-msg", errText(e), true); }
});
$("#annot-delete").addEventListener("click", async () => {
  const picked = state.annots.filter((a) => annotSelected.has(a.id));
  if (!picked.length) return;
  const names = picked.slice(0, 5).map((a) => `· ${a.text || a.id}`).join("\n") + (picked.length > 5 ? `\n· 외 ${picked.length - 5}개` : "");
  if (!(await ask(`Grafana 구간·핀 ${picked.length}개를 지울까요? 되돌릴 수 없습니다.\n${names}`, "지우기"))) return;
  alertMsg("#annot-msg", `${picked.length}개 지우는 중…`);
  try {
    const n = await api().DeleteAnnotations(picked.map((a) => a.id));
    alertMsg("#annot-msg", `${n}개 지워짐`);
  } catch (e) { alertMsg("#annot-msg", errText(e), true); }
  annotSelected.clear();
  await loadAnnot();
  await loadAnnots(true);
});

async function loadAnnot() {
  try { openAnnot = await api().OpenAnnotation(); } catch (e) { openAnnot = null; }
  showAnnot();
}

// ---- 시작 ----
(async () => {
  loadAnnot();
  await loadSettings();
  showClients(true);
  showSSHKeyState();
  renderHeatmaps();
  await loadLaunchDefaults();
  await loadPresets();
  refresh();
  checkUpdate();
})();

// 앱 창(WKWebView)은 화면 배율(zoom)을 쓰면 기본 title 말풍선을 창 왼쪽 위에 띄운다.
// 그래서 title을 data-title로 옮기고 요소 옆에 직접 그린다.
const uiTip = document.createElement("div");
uiTip.className = "ui-tip";
uiTip.hidden = true;
document.body.appendChild(uiTip);
let uiTipFor = null;
function tipScale() {
  uiTip.style.left = "1000px";
  return uiTip.getBoundingClientRect().left / 1000 || 1;
}
function showUiTip(el) {
  uiTipFor = el;
  uiTip.textContent = osText(el.dataset.title);
  uiTip.style.visibility = "hidden";
  uiTip.hidden = false;
  const k = tipScale();
  uiTip.style.left = "0px";
  const r = el.getBoundingClientRect();
  const w = uiTip.offsetWidth, h = uiTip.offsetHeight;
  const vw = document.documentElement.clientWidth, vh = document.documentElement.clientHeight;
  let left = r.left / k + r.width / k / 2 - w / 2;
  left = Math.max(8, Math.min(left, vw / k - w - 8));
  let top = r.bottom / k + 6;
  if (top + h > vh / k - 8) top = r.top / k - h - 6;
  uiTip.style.left = `${left}px`;
  uiTip.style.top = `${Math.max(8, top)}px`;
  uiTip.style.visibility = "";
}
function hideUiTip() { uiTipFor = null; uiTip.hidden = true; }
document.addEventListener("mouseover", (e) => {
  const el = e.target.closest?.("[title], [data-title]");
  if (!el) { hideUiTip(); return; }
  if (el.hasAttribute("title")) {
    const t = el.getAttribute("title");
    el.removeAttribute("title");
    if (t) el.dataset.title = t; else delete el.dataset.title;
  }
  if (!el.dataset.title) { hideUiTip(); return; }
  if (el !== uiTipFor) showUiTip(el);
});
document.addEventListener("mousedown", hideUiTip, true);
document.addEventListener("scroll", hideUiTip, true);
addEventListener("blur", hideUiTip);
