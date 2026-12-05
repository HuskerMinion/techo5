// Polar's own numerals: one stroke each on a 100 x 160 box, drawn as they change.
const PATHS = [
  "M50 10C22 10 14 40 14 80s8 70 36 70 36-30 36-70S78 10 50 10Z",
  "M28 36 58 12V150",
  "M17 44C19 22 33 10 51 10c21 0 35 14 35 34 0 16-8 27-23 43L16 150H88",
  "M18 27C26 16 37 10 50 10c20 0 32 13 32 31 0 20-14 33-38 33 27 0 42 15 42 37 0 23-16 39-37 39-15 0-27-7-35-19",
  "M68 150V10L12 108H90",
  "M80 11H27l-7 66c8-8 19-12 30-12 23 0 37 17 37 41 0 26-16 44-39 44-15 0-26-7-34-18",
  "M72 12C38 28 15 66 15 107c0 26 14 43 36 43s36-17 36-41-14-40-35-40c-17 0-29 9-36 24",
  "M13 11H87L40 150",
  "M50 74C32 74 20 61 20 42s12-32 30-32 30 13 30 32-12 32-30 32c-22 0-36 16-36 38s14 38 36 38 36-16 36-38-14-38-36-38",
];
// A nine is a six turned over.
const NINE = 6;

const NS = "http://www.w3.org/2000/svg";

function digitElement(digit, changed) {
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("viewBox", "0 0 100 160");
  svg.setAttribute("class", changed ? "digit changed" : "digit");
  const path = document.createElementNS(NS, "path");
  path.setAttribute("d", PATHS[digit === 9 ? NINE : digit]);
  path.setAttribute("pathLength", "1");
  if (digit === 9) path.setAttribute("transform", "rotate(180 50 80)");
  svg.append(path);
  return svg;
}

let shown = "";

export function renderClock(container, date) {
  const text = [date.getHours(), date.getMinutes()].map((n) => String(n).padStart(2, "0")).join("");
  if (text === shown) return;
  const digits = [...text].map((char, i) => digitElement(Number(char), shown[i] !== char));
  const colon = document.createElement("div");
  colon.className = "colon";
  colon.append(document.createElement("i"), document.createElement("i"));
  container.replaceChildren(digits[0], digits[1], colon, digits[2], digits[3]);
  container.setAttribute("aria-label", `${text.slice(0, 2)}:${text.slice(2)}`);
  shown = text;
}
