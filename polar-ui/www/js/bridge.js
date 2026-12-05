// What the page knows about the device, and what it can ask of it. This one is simulated: the real
// one will speak to the daemon and keep the same two methods, subscribe and send.
const state = {
  weather: { place: "Città di esempio", temperature: 14, summary: "Sereno" },
  voice: { phase: "idle", heard: "", said: "" },
  stations: ["Radio Uno", "Radio Jazz", "Radio Classica", "Radio Notizie"],
  playing: "",
  timerEnds: 0,
  volume: 40,
  brightness: 60,
  micOn: true,
  accent: "#7cc4e8",
};

const listeners = new Set();
let voiceSteps = [];

function publish() {
  for (const listener of listeners) listener(state);
}

function stopVoice() {
  voiceSteps.forEach(clearTimeout);
  voiceSteps = [];
  state.voice = { phase: "idle", heard: "", said: "" };
}

function startVoice() {
  stopVoice();
  if (!state.micOn) return;
  const question = "Che notizie ci sono oggi?";
  const steps = [
    [0, { phase: "listening", heard: "", said: "" }],
    [2200, { phase: "thinking", heard: question, said: "" }],
    [4200, { phase: "speaking", heard: question, said: "Questa è una risposta di prova: sull'Echo qui comparirà quello che dice l'assistente." }],
    [10000, { phase: "idle", heard: "", said: "" }],
  ];
  voiceSteps = steps.map(([after, voice]) => setTimeout(() => { state.voice = voice; publish(); }, after));
}

const actions = {
  talk: startVoice,
  stopTalk: stopVoice,
  play: (name) => { state.playing = state.playing === name ? "" : name; },
  timer: (minutes) => { state.timerEnds = minutes ? Date.now() + minutes * 60_000 : 0; },
  volume: (value) => { state.volume = value; },
  brightness: (value) => { state.brightness = value; },
  mic: () => { state.micOn = !state.micOn; },
  accent: (value) => { state.accent = value; },
};

export const bridge = {
  subscribe(listener) {
    listeners.add(listener);
    listener(state);
  },
  send(action, value) {
    actions[action](value);
    publish();
  },
};
