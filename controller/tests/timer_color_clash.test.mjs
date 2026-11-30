// Tests for the timer countdown colour warning: _timerColorClash().
//
//     node controller/tests/timer_color_clash.test.mjs
//
// The ring has no legend, so a colour that already means something (red is
// mute, orange no controller, cyan the volume arc, amber a ringing timer,
// violet Identify) must not be picked for the countdown without a warning.
// The warning never blocks the choice. Brightness does not change what a
// colour reads as on the ring, so a dark red is still the mute ring.
import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";

const HERE = dirname(fileURLToPath(import.meta.url));
const src = readFileSync(join(HERE, "..", "static", "dashboard.jsx"), "utf8");

function liftConst(name) {
  const start = src.indexOf(`const ${name} =`);
  if (start < 0) throw new Error(`dashboard.jsx no longer defines ${name}`);
  const open = src.indexOf("=", start) + 1;
  let depth = 0, i = open;
  for (; i < src.length; i++) {
    if (src[i] === "[" || src[i] === "{") depth++;
    else if (src[i] === "]" || src[i] === "}") { depth--; if (depth === 0) break; }
  }
  return src.slice(open, i + 1);
}
function liftFn(name) {
  const start = src.indexOf(`function ${name}`);
  if (start < 0) throw new Error(`dashboard.jsx no longer defines ${name}()`);
  let depth = 0, i = src.indexOf("{", start);
  for (; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") { depth--; if (depth === 0) break; }
  }
  return src.slice(start, i + 1);
}

const RING_RESERVED_COLORS = eval(`(${liftConst("RING_RESERVED_COLORS")})`);
const TIMER_SCENE_COLORS = eval(`(${liftConst("TIMER_SCENE_COLORS")})`);
const clash = eval(`(${liftFn("_timerColorClash").replace("function _timerColorClash", "function")})`);

let failed = 0;
const check = (name, cond) => { if (!cond) { failed++; console.error(`FAIL: ${name}`); } };

check("mute red warns", clash("#b40000") === "the mute ring");
check("a dark mute red still warns", clash("#400000") === "the mute ring");
check("link orange warns", clash("#ff2800") === "the no-controller pulse");
check("volume cyan warns", clash("#00c8c8") === "the volume arc");
check("pure cyan warns", clash("#00ffff") === "the volume arc");
check("alarm amber warns", clash("#ffaa00") === "the ringing timer");
check("identify violet warns", clash("#9646ff") === "the Identify pulse");
check("black warns", clash("#000000") === "an unlit ring");
check("upper-case hex is read", clash("#B40000") === "the mute ring");

for (const [scene, hex] of Object.entries(TIMER_SCENE_COLORS)) {
  check(`${scene}'s default countdown colour does not warn`, clash(hex) === null);
}
for (const ok of ["#00b400", "#ffffff", "#3050ff", "#ff60c0"]) {
  check(`${ok} does not warn`, clash(ok) === null);
}
for (const junk of ["", null, undefined, "red", "#12345", "#gggggg"]) {
  check(`${junk} is not a colour and does not warn`, clash(junk) === null);
}
check("every reserved colour is named", RING_RESERVED_COLORS.every(r => r.name && r.rgb.length === 3));

if (failed) {
  console.error(`timer_color_clash: ${failed} failed`);
  process.exit(1);
}
console.log("timer_color_clash: all ok");
