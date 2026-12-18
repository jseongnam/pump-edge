"use strict";

const byId = (id) => document.getElementById(id);
const text = (id, value) => { byId(id).textContent = value; };
const signedNumber = (value, places) => Number.isFinite(value) ? value.toFixed(places) : "—";
const timeText = (value) => value && !value.startsWith("0001")
  ? new Date(value).toLocaleString("ko-KR", { hour12: false }) : "—";
const methodNames = {
  bisection: "이분법", closed_form: "해석해", taylor: "Taylor 후보 검증",
  taylor_newton: "Taylor + Newton", warm_start_newton: "Warm start + Newton", no_flow_boundary: "정지 / 차단",
};
const fallbackNames = {
  model_unavailable: "Python 모델 연결을 확인하세요. 이분법으로 계산했습니다.",
  candidate_out_of_range: "모델 후보가 탐색 범위를 벗어나 이분법으로 계산했습니다.",
  candidate_failed_residual_check: "모델 후보가 잔차 기준을 넘어서 이분법으로 계산했습니다.",
  newton_budget_exhausted: "Newton 보정 한도에 도달해 이분법으로 계산했습니다.",
};
const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
let mode = "sim";
let paused = reducedMotion.matches;
let latestPrediction = null;
let snapshot = null;
let healthy = false;
let pollFailed = false;
let pending = true;
let requestId = 0;
let predictionTimer;
let pollRunning = false;
let simulationTrend = [];
let predictionError = "";
let liveReceived = 0;
let lastCalibration = null;
let demoMode = false;
let previousFrame = 0;
let distance = 0;
let diagramFlow = 0;

async function json(route, options = {}) {
  const response = await fetch(route, { ...options, cache: "no-store", signal: AbortSignal.timeout(3000) });
  const payload = await response.json();
  if (!response.ok) throw new Error(payload.error || "요청 실패");
  return payload;
}


function serverNow() {
  return snapshot ? Date.parse(snapshot.server_time) + (performance.now() - liveReceived) * (snapshot.demo_speed ?? 1) : NaN;
}

function formulaText(equation) {
  return equation ? `${equation.head_intercept_m.toFixed(2)} − ${equation.quadratic_coefficient.toFixed(6)} Q² = 0` : "—";
}

function demoTime(seconds) {
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

function updateCountdown() {
  if (!demoMode) return;
  const next = snapshot?.next_update;
  const remaining = next ? Math.max(0, Math.ceil((Date.parse(next) - serverNow()) / (1000 * (snapshot?.demo_speed ?? 1)))) : null;
  text("demo-countdown", !healthy ? "서버 연결 확인 중" : remaining === null ? "데모 갱신 완료"
    : remaining === 0 ? "저항 갱신 처리 중" : `다음 갱신까지 ${demoTime(remaining)}`);
}

function paintDemo() {
  const visible = demoMode && mode === "live";
  byId("drift-panel").hidden = !visible;
  byId("comparison-panel").hidden = !visible;
  if (!visible) return;
  const d = snapshot?.demo;
  const rate = snapshot?.demo_speed ?? 1;
  const windowSeconds = snapshot?.calibration_window_s ?? 120;
  text("demo-window", `${windowSeconds / 60}분 데이터 창 · 실제 약 ${Math.ceil(windowSeconds / rate)}초마다 갱신 (${rate}배속)`);
  text("demo-progress", d ? (d.finished ? "재생 완료" : `${demoTime(d.elapsed_s)} / ${demoTime(d.duration_s)}`) : "재생 준비 중");
  text("demo-equation", formulaText(d?.equation));
  text("demo-true-b", signedNumber(d?.true_b, 6));
  text("demo-fit-b", signedNumber(snapshot?.demo_comparison?.points.at(-1)?.applied_b, 6));
  text("demo-fixed-flow", d ? `${signedNumber(d.fixed_flow_m3h, 2)} m³/h` : "—");
  text("demo-updated-flow", d ? `${signedNumber(d.updated_flow_m3h, 2)} m³/h` : "—");
  updateCountdown();
  paintComparison();
}

function sampleNow() {
  const sample = snapshot?.readings.at(-1);
  const stale = sample && !snapshot.demo?.finished && serverNow() - Date.parse(sample.at) >= snapshot.stale_after_seconds * 1000;
  return { sample, stale };
}

function series() { return mode === "sim" ? simulationTrend : (snapshot?.readings ?? []); }

function addSimulationPoint() {
  if (mode !== "sim" || pending || !latestPrediction || predictionError) return;
  simulationTrend.push({
    at: new Date().toISOString(),
    flow_m3h: latestPrediction.flow_m3h,
    pipe_head_loss_m: latestPrediction.calibration.b * latestPrediction.flow_m3h ** 2,
  });
  if (simulationTrend.length > 120) simulationTrend.shift();
}

function paintCalibration() {
  const value = mode === "sim" ? latestPrediction?.calibration ?? snapshot?.calibration : snapshot?.calibration;
  text("b-value", signedNumber(value?.b, 5));
  text("b-detail", value?.status === "initial" ? "초기 설정값" : value ? "현재 적용값" : "갱신 이력 확인 중");
  const labels = {
    initial: "초기 저항 사용 중",
    updated: "저항 갱신 완료",
    too_few_stable_blocks: "정상 데이터 부족 · 기존 저항 유지",
    coefficient_jump: "저항 급변 감지 · 기존 저항 유지",
  };
  text("cal-status", labels[value?.status] || "확인 중");
  byId("cal-status").classList.toggle("attention",
    value?.status === "too_few_stable_blocks" || value?.status === "coefficient_jump");
  text("cal-time", timeText(value?.window_end));
  text("cal-blocks", value && value.status !== "initial" ? String(value.stable_blocks) : "—");
  const quality = snapshot?.input_quality;
  const qualityLabels = {
    ready: "사용 가능", waiting_for_sensor: "센서 대기", sensor_stale: "센서 지연",
    waiting_for_calibration: "첫 보정 대기", calibration_held: "직전 저항 유지",
    calibration_stale: "저항 갱신 지연",
  };
  text("input-quality", qualityLabels[quality?.status] ?? "—");
  text("last-calibrated", timeText(quality?.last_calibrated_at));
  text("server-time", "서버 시각 " + timeText(snapshot?.server_time));
}

function paint() {
  const connection = byId("connection");
  connection.classList.toggle("ok", healthy);
  connection.classList.toggle("bad", pollFailed);
  connection.querySelector("span").textContent = healthy ? "서버 연결" : pollFailed ? "서버 연결 실패" : "서버 연결 확인 중";
  paintCalibration();
  paintDemo();
  if (mode === "sim") {
    const p = latestPrediction;
    text("flow-value", signedNumber(p?.flow_m3h, 2));
    text("head-value", signedNumber(p ? p.calibration.b * p.flow_m3h ** 2 : null, 2));
    text("flow-detail", pending ? "예측 계산 중" : "예측값");
    text("head-detail", "배관 구간 예측값");
    text("diagram-state", predictionError ? "계산 실패" : pending ? "계산 중" : p.flow_m3h > 0 ? "예측 흐름" : "정지 / 차단");
    text("method-used", methodNames[p?.method_used] ?? "—");
    text("sim-equation", formulaText(p?.equation));
    text("residual", p?.method_used === "no_flow_boundary" || !p ? "—" : p.residual_m.toExponential(2) + " m");
    const note = predictionError || fallbackNames[p?.fallback_reason];
    byId("prediction-note").hidden = !note;
    text("prediction-note", note || "");
    diagramFlow = !pending && !predictionError && p ? p.flow_m3h : 0;
  } else {
    const { sample, stale } = sampleNow();
    const finished = snapshot?.demo?.finished;
    const state = !healthy ? "연결 확인" : finished ? "재생 완료" : !sample ? "센서 대기" : stale ? "데이터 지연" : "수신 중";
    text("flow-value", signedNumber(sample?.flow_m3h, 2));
    text("head-value", signedNumber(sample?.pipe_head_loss_m, 2));
    const measurementLabel = demoMode ? "합성 센서값" : "실측값";
    const detail = sample ? (stale || !healthy || finished ? "마지막 수신값" : measurementLabel) : "센서 대기";
    text("flow-detail", detail);
    text("head-detail", detail);
    text("live-state", state);
    text("live-at", timeText(sample?.at));
    text("live-tag", sample?.operating_state ?? "—");
    text("diagram-state", state);
    text("live-note", !healthy ? "서버 연결을 확인하고 있습니다." : finished ? "CSV 재생이 끝났습니다. 다시 보려면 데모 서버를 재시작하세요." : !sample ? "센서 게이트웨이가 측정값을 보내면 화면이 갱신됩니다."
      : stale ? "최근 측정값이 지연되어 흐름 표시를 멈췄습니다."
      : demoMode ? "CSV에서 받은 합성 유량으로 흐름을 표시합니다." : "계통 모식도 · 수신한 유량으로 흐름을 표시합니다.");
    diagramFlow = healthy && sample && !stale && !finished ? sample.flow_m3h : 0;
  }
  byId("download").disabled = series().length === 0;
  drawTrend();
}

async function predict(id) {
  if (id !== requestId || mode !== "sim") return;
  try {
    const result = await json("/predict", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ speed_ratio: Number(byId("speed").value) / 100,
        valve_opening: Number(byId("valve").value) / 100, method: byId("method").value }),
    });
    if (mode !== "sim" || id !== requestId) return;
    latestPrediction = result;
    predictionError = "";
  } catch (error) {
    if (mode !== "sim" || id !== requestId) return;
    latestPrediction = null;
    predictionError = "예측 요청에 실패했습니다. 운전 조건과 서버 연결을 확인하세요.";
  }
  pending = false;
  addSimulationPoint();
  paint();
}

function queuePrediction() {
  text("speed-display", byId("speed").value + "%");
  text("valve-display", byId("valve").value + "%");
  pending = true;
  predictionError = "";
  clearTimeout(predictionTimer);
  const id = ++requestId;
  predictionTimer = setTimeout(() => predict(id), 130);
  paint();
}

async function poll() {
  if (pollRunning) return;
  pollRunning = true;
  try {
    const result = await json("/monitor");
    snapshot = result;
    liveReceived = performance.now();
    healthy = true;
    pollFailed = false;
    if (result.demo_mode && !demoMode) {
      demoMode = true;
      text("live-mode", "데모 재생");
      switchMode("live");
    }
    const calibrationKey = JSON.stringify(result.calibration);
    if (lastCalibration !== null && calibrationKey !== lastCalibration && mode === "sim") queuePrediction();
    lastCalibration = calibrationKey;
  } catch {
    healthy = false;
    pollFailed = true;
  } finally {
    pollRunning = false;
    paint();
  }
}

function switchMode(next) {
  if (mode === next) return;
  mode = next;
  ++requestId;
  clearTimeout(predictionTimer);
  const live = mode === "live";
  byId("sim-mode").setAttribute("aria-pressed", String(!live));
  byId("live-mode").setAttribute("aria-pressed", String(live));
  byId("simulation-controls").hidden = live;
  byId("live-controls").hidden = !live;
  text("operating-title", live ? "센서 수신" : "운전 조건");
  text("operating-description", live ? "수신 데이터 조회" : "가상 운전 조건 · 현재 브라우저에 적용");
  byId("source").querySelector("b").textContent = live ? (demoMode ? "합성 센서 CSV" : "센서 측정값") : "가상 운전 조건";
  text("diagram-caption", live ? (demoMode ? "합성 유량에 따라 흐름 속도가 달라집니다" : "실측 유량에 따라 흐름 속도가 달라집니다") : "예측 유량에 따라 흐름 속도가 달라집니다");
  text("trend-caption", live ? (demoMode ? "최근 합성 센서값 · 최대 120건" : "최근 센서 측정값 · 최대 120건") : "이 화면에서 계산한 최근 예측값");
  if (!live) queuePrediction();
  paint();
  poll();
}

function canvasContext(id) {
  const canvas = byId(id);
  const width = canvas.clientWidth;
  const height = canvas.clientHeight;
  const ratio = Math.min(2, window.devicePixelRatio || 1);
  if (width < 1 || height < 1) return null;
  const targetWidth = Math.round(width * ratio);
  const targetHeight = Math.round(height * ratio);
  if (canvas.width !== targetWidth || canvas.height !== targetHeight) {
    canvas.width = targetWidth;
    canvas.height = targetHeight;
  }
  const ctx = canvas.getContext("2d");
  ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
  ctx.clearRect(0, 0, width, height);
  return { ctx, width, height };
}

function path(ctx, points) {
  ctx.beginPath();
  points.forEach(([x, y], i) => i === 0 ? ctx.moveTo(x, y) : ctx.lineTo(x, y));
}

const route = [[105, 77], [670, 77], [670, 251], [105, 251], [105, 77]];
const lengths = route.slice(1).map(([x, y], i) => Math.hypot(x - route[i][0], y - route[i][1]));
const routeLength = lengths.reduce((sum, length) => sum + length, 0);
function pointOnRoute(offset) {
  let remaining = offset % routeLength;
  for (let i = 0; i < lengths.length; i++) {
    if (remaining <= lengths[i]) {
      const [x, y] = route[i];
      const [endX, endY] = route[i + 1];
      return [x + (endX - x) * remaining / lengths[i], y + (endY - y) * remaining / lengths[i]];
    }
    remaining -= lengths[i];
  }
  return route[0];
}

function rounded(ctx, x, y, width, height, radius, fill, line) {
  ctx.beginPath(); ctx.roundRect(x, y, width, height, radius);
  ctx.fillStyle = fill; ctx.fill();
  if (line) { ctx.strokeStyle = line; ctx.lineWidth = 1.5; ctx.stroke(); }
}

function label(ctx, x, y, id, name, boost) {
  ctx.textAlign = "center";
  ctx.font = `600 ${12 * boost}px monospace`; ctx.fillStyle = "#8ca6bd"; ctx.fillText(id, x, y);
  ctx.font = `600 ${15 * boost}px system-ui`; ctx.fillStyle = "#e5eef6"; ctx.fillText(name, x, y + 20 * boost);
  ctx.textAlign = "start";
}

function arrow(ctx, offset, direction) {
  const [x, y] = pointOnRoute(offset);
  ctx.save(); ctx.translate(x, y); ctx.rotate(direction);
  path(ctx, [[-4, -4], [2, 0], [-4, 4]]);
  ctx.strokeStyle = diagramFlow > 0 ? "#78dfd1" : "#738a9d";
  ctx.lineWidth = 1.7; ctx.stroke(); ctx.restore();
}

function drawPipe(frame) {
  const step = Math.min((frame - previousFrame) / 1000, .05);
  previousFrame = frame;
  if (!paused && diagramFlow > 0) distance = (distance + step * Math.min(165, Math.sqrt(diagramFlow) * 15)) % routeLength;
  const display = canvasContext("pipe");
  if (display) {
    const { ctx, width, height } = display;
    const scale = Math.min(width / 760, height / 322);
    ctx.translate((width - 760 * scale) / 2, (height - 322 * scale) / 2);
    ctx.scale(scale, scale);
    const boost = Math.max(1, .66 / scale);
    ctx.lineCap = "round"; ctx.lineJoin = "round";
    path(ctx, route); ctx.lineWidth = 14; ctx.strokeStyle = "#364f64"; ctx.stroke();
    ctx.lineWidth = 8; ctx.strokeStyle = "#101e2c"; ctx.stroke();
    if (diagramFlow > 0) {
      const gradient = ctx.createLinearGradient(0, 77, 0, 251);
      gradient.addColorStop(0, "#284e60"); gradient.addColorStop(1, "#164f52");
      ctx.lineWidth = 5; ctx.strokeStyle = gradient; ctx.stroke();
      for (let i = 0; i < 25; i++) {
        const [x, y] = pointOnRoute(distance + routeLength * i / 25);
        ctx.beginPath(); ctx.arc(x, y, 2.2, 0, Math.PI * 2);
        ctx.fillStyle = i % 4 === 0 ? "#a8fff0" : "#52b7b1"; ctx.fill();
      }
    }
    arrow(ctx, 90, 0); arrow(ctx, 478, 0); arrow(ctx, 645, Math.PI / 2); arrow(ctx, 904, Math.PI); arrow(ctx, 1105, Math.PI);

    // Components are drawn over the closed pipe path and keep the flow path legible.
    rounded(ctx, 69, 126, 72, 84, 9, "#152b3a", "#698499");
    rounded(ctx, 75, 169, 60, 34, 4, "#206261", null);
    path(ctx, [[78, 170], [89, 164], [101, 171], [115, 166], [129, 170]]);
    ctx.strokeStyle = "#75dbcc"; ctx.lineWidth = 1.6; ctx.stroke();
    label(ctx, 105, 274, "TK-101", "순환 탱크", boost);

    ctx.beginPath(); ctx.arc(268, 77, 25, 0, Math.PI * 2);
    ctx.fillStyle = "#163538"; ctx.fill(); ctx.strokeStyle = "#64d8c6"; ctx.lineWidth = 2; ctx.stroke();
    path(ctx, [[260, 67], [279, 77], [260, 87], [260, 67]]);
    ctx.fillStyle = "#78ead6"; ctx.fill();
    label(ctx, 268, 125, "P-101", "순환 펌프", boost);

    path(ctx, [[415, 65], [437, 77], [415, 89], [415, 65], [437, 77], [459, 65], [459, 89], [437, 77]]);
    ctx.strokeStyle = "#a6c4d6"; ctx.lineWidth = 2; ctx.fillStyle = "#1b3545"; ctx.fill(); ctx.stroke();
    path(ctx, [[437, 65], [437, 57]]); ctx.stroke();
    rounded(ctx, 428, 46, 18, 12, 3, "#546f86", "#a6c4d6");
    label(ctx, 437, 125, "CV-101", "조절밸브", boost);

    rounded(ctx, 634, 128, 72, 73, 8, "#182b3b", "#698499");
    path(ctx, [[648, 151], [657, 143], [666, 151], [675, 143], [684, 151], [692, 143]]);
    ctx.strokeStyle = "#65d5cd"; ctx.lineWidth = 2; ctx.stroke();
    path(ctx, [[648, 181], [657, 173], [666, 181], [675, 173], [684, 181], [692, 173]]);
    ctx.strokeStyle = "#adc0cf"; ctx.stroke();
    label(ctx, 670, 274, "HX-101", "열교환 부하", boost);

    ctx.font = "600 12px system-ui"; ctx.fillStyle = "#91aabd";
    ctx.fillText("공급 배관", 522, 54); ctx.fillText("환수 배관", 313, 282);
  }
  requestAnimationFrame(drawPipe);
}

function drawTrend() {
  const display = canvasContext("trend");
  if (!display) return;
  const { ctx, width, height } = display;
  const data = series();
  if (!data.length) {
    ctx.fillStyle = "#9aacbf"; ctx.font = "13px system-ui"; ctx.textAlign = "center";
    ctx.fillText("표시할 유량 기록이 없습니다", width / 2, height / 2);
    return;
  }
  const left = 43, right = width - 13, top = 13, bottom = height - 24;
  const ymax = Math.max(5, Math.ceil(Math.max(...data.map((p) => p.flow_m3h)) / 5) * 5);
  const first = Date.parse(data[0].at), last = Date.parse(data.at(-1).at);
  const span = Math.max(1000, last - first);
  const xAt = (p) => data.length === 1 ? right - 3 : left + (right - left) * (Date.parse(p.at) - first) / span;
  const yAt = (p) => bottom - (bottom - top) * p.flow_m3h / ymax;
  ctx.font = "10px monospace"; ctx.textAlign = "right";
  for (let i = 0; i <= 3; i++) {
    const y = top + (bottom - top) * i / 3;
    ctx.fillStyle = "#90a3ba"; ctx.fillText((ymax * (1 - i / 3)).toFixed(1), left - 7, y + 3);
    path(ctx, [[left, y], [right, y]]); ctx.lineWidth = 1; ctx.strokeStyle = "#253348"; ctx.stroke();
  }
  const gap = mode === "live" ? (snapshot?.stale_after_seconds ?? 30) * 1000 : 15000;
  ctx.beginPath();
  data.forEach((p, i) => {
    if (i === 0 || Date.parse(p.at) - Date.parse(data[i - 1].at) > gap) ctx.moveTo(xAt(p), yAt(p));
    else ctx.lineTo(xAt(p), yAt(p));
  });
  ctx.strokeStyle = "#6df1dc"; ctx.lineWidth = 2; ctx.stroke();
  ctx.fillStyle = "#6df1dc";
  for (const p of data) { ctx.beginPath(); ctx.arc(xAt(p), yAt(p), data.length > 60 ? 1 : 2, 0, Math.PI * 2); ctx.fill(); }
  const tick = (ms) => new Date(ms).toLocaleTimeString("ko-KR", { hour12: false });
  ctx.fillStyle = "#90a3ba";
  if (last - first > 1000) { ctx.textAlign = "left"; ctx.fillText(tick(first), left, bottom + 16); }
  ctx.textAlign = "right"; ctx.fillText(tick(last), right, bottom + 16);
}

function paintComparison() {
  const comparison = snapshot?.demo_comparison;
  const count = comparison?.cases ?? 0;
  const format = (value) => count > 0 ? `${value.toFixed(3)} m³/h` : "—";
  text("fixed-mae", format(comparison?.fixed_mae_m3h));
  text("adaptive-mae", format(comparison?.adaptive_mae_m3h));
  const ratio = comparison?.fixed_mae_m3h > 0
    ? 100 * (1 - comparison.adaptive_mae_m3h / comparison.fixed_mae_m3h) : null;
  text("mae-reduction", ratio === null ? "—" : `${ratio.toFixed(1)}%`);
  text("comparison-scope", count > 0
    ? `첫 보정 이후 ${count}건 · 합성 센서 기준 누적 MAE`
    : "첫 보정 이후부터 평가 · 합성 센서 기준");
  byId("download-comparison").disabled = !comparison?.points.length;
  drawComparison();
}

function drawComparison() {
  if (byId("comparison-panel").hidden) return;
  const display = canvasContext("comparison-canvas");
  if (!display) return;
  const { ctx, width, height } = display;
  const data = snapshot?.demo_comparison?.points ?? [];
  if (!data.length) return;

  const left = 47, right = width - 14, top = 12, bottom = height - 25;
  const curves = [
    { field: "fixed_m3h", color: "#f6c48b", dash: [6, 4] },
    { field: "adaptive_m3h", color: "#aab7ff", dash: [] },
    { field: "sensor_m3h", color: "#6df1dc", dash: [] },
  ];
  const range = data.flatMap((point) => curves.map(({ field }) => point[field]));
  const min = Math.min(...range), max = Math.max(...range);
  const pad = Math.max(0.05, (max - min) * 0.12);
  const low = Math.max(0, min - pad), high = max + pad;
  const duration = snapshot.demo.duration_s;
  const x = (seconds) => left + (right - left) * seconds / duration;
  const y = (flow) => bottom - (bottom - top) * (flow - low) / (high - low);

  ctx.font = "11px monospace";
  ctx.textAlign = "right";
  ctx.fillStyle = "#aabbd0";
  for (let i = 0; i <= 4; i++) {
    const value = low + i * (high - low) / 4;
    ctx.fillText(value.toFixed(2), left - 7, y(value) + 4);
    path(ctx, [[left, y(value)], [right, y(value)]]);
    ctx.strokeStyle = "#293951"; ctx.stroke();
  }

  const windowSeconds = snapshot.calibration_window_s;
  const tickCount = Math.min(5, duration / windowSeconds);
  for (let i = 0; i <= tickCount; i++) {
    const offset = Math.round(i * duration / tickCount);
    ctx.textAlign = i === 0 ? "left" : i === tickCount ? "right" : "center";
    ctx.fillText(demoTime(offset), x(offset), bottom + 17);
  }

  ctx.setLineDash([3, 4]);
  for (const point of data) {
    if (!point.resistance_updated) continue;
    const at = x(point.elapsed_s);
    path(ctx, [[at, top], [at, bottom]]);
    ctx.strokeStyle = "#687c98"; ctx.stroke();
  }
  for (const { field, color, dash } of curves) {
    ctx.beginPath();
    data.forEach((point, i) => {
      const at = x(point.elapsed_s), flow = y(point[field]);
      if (i === 0 || point.elapsed_s - data[i - 1].elapsed_s > 2) ctx.moveTo(at, flow);
      else if (field === "sensor_m3h") ctx.lineTo(at, flow);
      else {
        ctx.lineTo(at, y(data[i - 1][field]));
        ctx.lineTo(at, flow);
      }
    });
    ctx.strokeStyle = color; ctx.lineWidth = 2; ctx.setLineDash(dash); ctx.stroke();
    const last = data.at(-1);
    ctx.beginPath(); ctx.arc(x(last.elapsed_s), y(last[field]), 3, 0, 2 * Math.PI);
    ctx.fillStyle = color; ctx.fill();
  }
  ctx.setLineDash([]);
}

function downloadCSV(name, lines) {
  const href = URL.createObjectURL(new Blob([lines.join("\r\n")], { type: "text/csv;charset=utf-8" }));
  const link = document.createElement("a");
  link.href = href;
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}

byId("download-comparison").onclick = () => {
  const rows = snapshot?.demo_comparison?.points;
  if (!rows?.length) return;
  const fields = ["elapsed_s", "sensor_m3h", "fixed_m3h", "adaptive_m3h", "applied_b", "resistance_updated", "scored"];
  downloadCSV("demo-flow-comparison.csv", [fields.join(","), ...rows.map((row) => fields.map((field) => row[field]).join(","))]);
};

let benchmarkLoaded = false;
byId("benchmark-panel").addEventListener("toggle", async (event) => {
  if (!event.currentTarget.open || benchmarkLoaded) return;
  benchmarkLoaded = true;
  text("benchmark-status", "저장된 CPU 벤치마크를 불러오는 중");
  try {
    const rows = await json("/benchmark");
    const body = byId("benchmark-rows");
    body.replaceChildren();
    for (const row of rows) {
      const values = [
        [row.method, "th"], [`${Number(row.verified_pct).toFixed(1)}% (${row.accepted}/${row.n})`],
        [row.raw_mae_m3h === "" ? "—" : Number(row.raw_mae_m3h).toExponential(2)],
        ...["mean_nf", "mean_ndf", "p50_us", "p95_us"].map((key) => [Number(row[key]).toFixed(2)]),
      ];
      const tr = body.insertRow();
      for (const [value, tag = "td"] of values) {
        const cell = document.createElement(tag);
        if (tag === "th") cell.scope = "row";
        cell.textContent = value;
        tr.append(cell);
      }
    }
    text("benchmark-status", `저장된 CPU 측정 결과 · ${Number(rows[0].n).toLocaleString("ko-KR")}개 합성 테스트 식 · 시드 ${rows[0].test_seed}`);
  } catch {
    benchmarkLoaded = false;
    text("benchmark-status", "비교표를 불러오지 못했습니다. 닫았다가 다시 열어 주세요.");
  }
});

byId("sim-mode").onclick = () => switchMode("sim");
byId("live-mode").onclick = () => switchMode("live");
byId("speed").oninput = queuePrediction;
byId("valve").oninput = queuePrediction;
byId("method").onchange = queuePrediction;
for (const button of document.querySelectorAll("[data-speed]")) {
  button.onclick = () => {
    byId("speed").value = button.dataset.speed;
    byId("valve").value = button.dataset.valve;
    queuePrediction();
  };
}
function paintPause() {
  byId("pause-motion").setAttribute("aria-pressed", String(paused));
  text("pause-motion", paused ? "애니메이션 재개" : "애니메이션 일시정지");
}
byId("pause-motion").onclick = () => { paused = !paused; paintPause(); };
reducedMotion.addEventListener("change", (event) => { paused = event.matches; paintPause(); });
byId("download").onclick = () => {
  const rows = series();
  if (rows.length === 0) return;
  const body = ["source,measured_or_computed_at_utc,flow_m3h,pipe_head_loss_m",
    ...rows.map((row) => [mode === "sim" ? "simulation" : demoMode ? "demo" : "sensor", row.at, row.flow_m3h, row.pipe_head_loss_m].join(","))].join("\r\n");
  const href = URL.createObjectURL(new Blob([body], { type: "text/csv;charset=utf-8" }));
  const link = document.createElement("a");
  link.href = href; link.download = mode === "sim" ? "simulation-flow.csv" : demoMode ? "demo-flow.csv" : "sensor-flow.csv";
  link.click();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
};
window.addEventListener("resize", () => { drawTrend(); drawComparison(); });
paintPause();
requestAnimationFrame(drawPipe);
queuePrediction();
poll();
setInterval(poll, 2000);
setInterval(updateCountdown, 1000);
setInterval(() => { if (mode === "sim") { addSimulationPoint(); paint(); } }, 5000);
// 촬영용 화면. 기존 dashboard.js의 맨 아래에 추가합니다.
(() => {
  if (new URLSearchParams(location.search).get("view") !== "recording") return;
  const page = document.body;
  page.classList.add("recording");
  const style = document.createElement("style");
  style.textContent = `
    body.recording .topbar, body.recording .page-heading,
    body.recording .metrics, body.recording .grid,
    body.recording #benchmark-panel, body.recording #download-comparison { display:none }
    body.recording main { max-width:1600px; padding:clamp(12px,2vw,30px); }
    .recording h1 { font-size:clamp(25px,3.1vw,52px); letter-spacing:-.04em; }
    .recording h2 { font-size:clamp(16px,1.65vw,28px); }
    .recording .record-head { margin-bottom:14px; }
    .recording .record-head p, .recording .record-note { font-size:clamp(13px,1.1vw,20px); color:var(--muted); margin:6px 0; }
    .recording .record-actions { display:flex; align-items:center; gap:14px; flex-wrap:wrap; margin-top:12px; }
    .recording .record-actions button { font-size:16px; padding:8px 14px; }
    .recording .comparison-metrics { gap:12px clamp(18px,5vw,80px); padding:12px 16px; }
    .recording .comparison-metrics dt, .recording .panel-footer { font-size:clamp(12px,1.12vw,19px); }
    .recording .comparison-metrics dd { font-size:clamp(22px,3vw,48px); }
    .recording #mae-reduction { color:var(--cyan); }
    .recording .comparison-chart { height:clamp(185px,36vh,470px); }
    .recording .drift-panel { margin-bottom:12px; }
    .recording .drift-body { padding-block:9px; }
    .recording .panel-header p, .recording #demo-countdown { font-size:clamp(12px,1vw,17px); }
    .recording .record-results { display:grid; grid-template-columns:repeat(auto-fit,minmax(190px,1fr)); gap:12px; }
    .recording .record-results div { padding:14px; background:var(--inset); border-radius:8px; }
    .recording .record-results dt { color:var(--muted); }
    .recording .record-results dd { margin:5px 0 0; font:600 clamp(15px,1.5vw,25px) var(--mono); }
    .recording .benchmark-table table { font-size:clamp(12px,1.25vw,20px); }
  `;
  document.head.append(style);

  document.querySelector("main").insertAdjacentHTML("afterbegin", `
    <header class="record-head">
      <h1 id="record-title">배관 저항 갱신으로 유량 예측 개선</h1>
      <p id="record-caption">합성 냉각수 센서 데모 · 초기 저항 고정과 갱신 저항 비교</p>
    </header>`);
  byId("comparison-panel").insertAdjacentHTML("afterend", `
    <div id="record-next" class="record-actions" hidden>
      <button id="record-model" class="secondary" disabled>모델 검증 보기</button>
      <span id="record-hold" class="record-note" role="status"></span>
    </div>
    <section id="record-model-panel" class="panel" hidden>
      <header class="panel-header"><div><h2>실제 모델 요청 결과</h2><p>펌프 회전수 90% · 밸브 개도 80%</p></div></header>
      <div class="panel-body">
        <dl class="record-results">
          <div><dt>실제 사용 해법</dt><dd id="record-method">—</dd></div>
          <div><dt>검증 잔차</dt><dd id="record-residual">—</dd></div>
          <div><dt>원함수 평가 횟수</dt><dd id="record-calls">—</dd></div>
        </dl>
        <p id="record-model-status" class="record-note" role="status"></p>
        <h2>저장된 CPU 벤치마크</h2>
        <p class="record-note">동일한 합성 펌프 이차식 · CPU 시간에 모델 추론 포함 · HTTP 왕복 제외</p>
        <div class="benchmark-table" tabindex="0" role="region" aria-label="촬영용 벤치마크">
          <table><thead><tr><th scope="col">해법</th><th scope="col">잔차 통과율</th><th scope="col">평균 함수 평가</th><th scope="col">CPU p50 (µs)</th></tr></thead><tbody id="record-rows"></tbody></table>
        </div>
        <p id="record-benchmark-status" class="record-note" role="status"></p>
        <div class="record-actions">
          <button id="record-back" class="secondary">유량 비교로 돌아가기</button>
          <button id="record-retry" class="secondary">모델 다시 호출</button>
        </div>
      </div>
    </section>`);

  let scene = "drift";
  let finishedAt = null;

  async function renderBenchmark() {
    text("record-benchmark-status", "비교표 불러오는 중");
    try {
      const rows = await json("/benchmark");
      const choices = ["Analytic", "Newton midpoint", "MLP + Newton"];
      const table = byId("record-rows");
      table.replaceChildren();
      for (const name of choices) {
        const row = rows.find((entry) => entry.method === name);
        if (!row) continue;
        const tr = table.insertRow();
        const label = document.createElement("th");
        label.scope = "row";
        label.textContent = row.method;
        tr.append(label);
        for (const value of [
          `${Number(row.verified_pct).toFixed(1)}%`,
          Number(row.mean_nf).toFixed(2),
          Number(row.p50_us).toFixed(2),
        ]) tr.insertCell().textContent = value;
      }
      const mid = rows.find((r) => r.method === "Newton midpoint");
      const mlp = rows.find((r) => r.method === "MLP + Newton");
      text("record-benchmark-status", mid && mlp
        ? `${mlp.n}개 합성 테스트 식 · MLP 초기화로 평균 함수 평가 ${Number(mid.mean_nf).toFixed(2)} → ${Number(mlp.mean_nf).toFixed(2)}회 · 추론 포함 CPU p50 ${Number(mid.p50_us).toFixed(2)} → ${Number(mlp.p50_us).toFixed(2)} µs`
        : "현재 벤치마크 파일의 비교 결과입니다.");
    } catch {
      text("record-benchmark-status", "저장된 벤치마크를 불러오지 못했습니다.");
    }
  }

  byId("record-model").onclick = () => {
    if (byId("record-model").disabled) return;
    scene = "model";
    byId("record-next").hidden = true;
    byId("record-model-panel").hidden = false;
    text("record-title", "신경망 초기화와 Newton 잔차 검증");
    text("record-caption", "Python 모델이 초기 유량을 제안하고 Go가 보정과 잔차 검증을 수행합니다.");
    byId("speed").value = 90;
    byId("valve").value = 80;
    byId("method").value = "warm_start";
    switchMode("sim");
    renderBenchmark();
  };

  byId("record-back").onclick = () => {
    scene = "drift";
    byId("record-model-panel").hidden = true;
    text("record-title", "배관 저항 갱신으로 유량 예측 개선");
    text("record-caption", "합성 냉각수 센서 데모 · 초기 저항 고정과 갱신 저항 비교");
    switchMode("live");
  };
  byId("record-retry").onclick = queuePrediction;

  setInterval(() => {
    if (scene === "model") {
      const p = pending || predictionError ? null : latestPrediction;
      text("record-method", methodNames[p?.method_used] ?? "—");
      text("record-residual", p ? `${p.residual_m.toExponential(2)} m` : "—");
      text("record-calls", Number.isFinite(p?.function_calls) ? `${p.function_calls}회` : "—");
      text("record-model-status", pending ? "Python 모델 요청 중" : predictionError
        || fallbackNames[p?.fallback_reason]
        || (p?.method_used === "warm_start_newton" ? "모델 후보로 초기화 · 잔차 검증 통과" : "응답 대기 중"));
      return;
    }
    if (snapshot && !demoMode) {
      text("record-caption", "촬영 화면은 Go 서버를 -demo 옵션으로 시작하면 표시됩니다.");
      return;
    }
    if (!snapshot?.demo?.finished) return;
    finishedAt ??= performance.now();
    const holding = performance.now() - finishedAt < 3000;
    byId("record-next").hidden = false;
    byId("record-model").disabled = holding;
    text("record-hold", holding ? "재생 완료 · 최종 비교 결과 유지 중" : "재생 완료 · 모델 검증 장면으로 이동할 수 있습니다.");
  }, 150);
})();
