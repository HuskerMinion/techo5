import { bridge } from "./bridge.js";
import { renderClock } from "./digits.js";
import { reloadOnChange } from "./reload.js";

const ACCENTS = [
  ["Ghiaccio", "#7cc4e8"],
  ["Aurora", "#7fe0b0"],
  ["Ambra", "#f2b35b"],
  ["Corallo", "#ff8a75"],
  ["Bianco", "#ededed"],
];
const PHASES = { listening: "Ti ascolto", thinking: "Ci penso", speaking: "Rispondo" };
// Pages other than the clock go back to it when left alone.
const RETURN_AFTER = 45_000;

const $ = (id) => document.getElementById(id);
const dateFormat = new Intl.DateTimeFormat("it-IT", { weekday: "long", day: "numeric", month: "long" });

let page = "home";
let state;
let returnTimer;

function show() {
  const view = state.voice.phase === "idle" ? page : "voice";
  for (const section of document.querySelectorAll(".view")) section.hidden = section.id !== view;
}

function open(next) {
  page = next;
  show();
}

function stayAwhile() {
  clearTimeout(returnTimer);
  returnTimer = setTimeout(() => open("home"), RETURN_AFTER);
}

function remaining() {
  const seconds = Math.max(0, Math.ceil((state.timerEnds - Date.now()) / 1000));
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

function tick() {
  const now = new Date();
  renderClock($("clock"), now);
  const date = dateFormat.format(now);
  $("date").textContent = date.charAt(0).toUpperCase() + date.slice(1);
  if (state.timerEnds && state.timerEnds <= Date.now()) bridge.send("timer", 0);
  $("countdown").textContent = remaining();
  $("timer-now").textContent = state.timerEnds ? remaining() : "";
}

function stationItem(name) {
  const button = document.createElement("button");
  button.textContent = name;
  button.setAttribute("aria-pressed", String(state.playing === name));
  button.addEventListener("click", () => bridge.send("play", name));
  const item = document.createElement("li");
  item.append(button);
  return item;
}

function renderStations() {
  if (!state.stations.length) {
    const empty = document.createElement("p");
    empty.textContent = "Nessuna stazione salvata.";
    $("stations").replaceChildren(empty);
    return;
  }
  const focused = document.activeElement?.closest("#stations") ? document.activeElement.textContent : null;
  $("stations").replaceChildren(...state.stations.map(stationItem));
  if (focused) [...document.querySelectorAll("#stations button")].find((b) => b.textContent === focused)?.focus();
}

function render(next) {
  state = next;
  const { weather, voice } = state;
  $("weather").textContent = `${weather.place}, ${weather.temperature}°, ${weather.summary.toLowerCase()}`;

  $("voice").dataset.phase = voice.phase;
  $("voice-phase").textContent = PHASES[voice.phase] ?? "";
  $("heard").textContent = voice.heard;
  $("said").textContent = voice.said;

  $("radio-now").textContent = state.playing;
  renderStations();

  for (const id of ["volume", "brightness"]) {
    $(id).value = state[id];
    $(id).nextElementSibling.textContent = `${state[id]}%`;
  }
  $("mic").textContent = state.micOn ? "Acceso" : "Spento";
  $("mic").setAttribute("aria-pressed", String(state.micOn));
  document.querySelector('[data-action="talk"]').disabled = !state.micOn;

  document.documentElement.style.setProperty("--accent", state.accent);
  for (const swatch of $("accents").children) {
    swatch.setAttribute("aria-pressed", String(swatch.value === state.accent));
  }
  show();
  tick();
}

function buildWave() {
  const bars = Array.from({ length: 40 }, (_, i) => {
    const bar = document.createElement("i");
    // Uneven delays, so the bars read as a voice rather than a single swell.
    bar.style.animationDelay = `${-((i * 137) % 900)}ms`;
    return bar;
  });
  $("wave").append(...bars);
}

function buildAccents() {
  const swatches = ACCENTS.map(([name, color]) => {
    const button = document.createElement("button");
    button.value = color;
    button.style.setProperty("--swatch", color);
    button.setAttribute("aria-label", name);
    button.addEventListener("click", () => bridge.send("accent", color));
    return button;
  });
  $("accents").append(...swatches);
}

document.addEventListener("click", (event) => {
  const button = event.target.closest("button");
  if (!button) return;
  const { view, action, timer } = button.dataset;
  if (view) open(view);
  if (action === "talk") bridge.send("talk");
  if (action === "stop-talk") bridge.send("stopTalk");
  if (timer !== undefined) bridge.send("timer", Number(timer));
  if (button.id === "mic") bridge.send("mic");
});
document.addEventListener("input", (event) => {
  if (event.target.type === "range") bridge.send(event.target.id, Number(event.target.value));
});
document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape") return;
  bridge.send("stopTalk");
  open("home");
});
document.addEventListener("pointerdown", stayAwhile);
document.addEventListener("keydown", stayAwhile);

buildWave();
buildAccents();
bridge.subscribe(render);
setInterval(tick, 1000);
reloadOnChange(["index.html", "styles.css", "js/app.js", "js/bridge.js", "js/digits.js"]);
