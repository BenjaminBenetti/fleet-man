// What runs in a tmux session of the popout-clipboard check: it shows a line
// to select and records every byte typed or pasted into it, as hex lines.
// Usage: node recorder.mjs NAME LOG
import { appendFileSync, writeFileSync } from "node:fs";

const [name, log] = process.argv.slice(2);
if (!name || !log) throw Error("Expected a name and a log file");
writeFileSync(log, "");
let inputs = 0;
let last = "";
const draw = () =>
  process.stdout.write(
    `\x1b[2J\x1b[H${name} ready, inputs: ${inputs}\r\n` +
      `${name}-scrollback lorem ipsum dolor\r\n` +
      `pick COPYME-${name}-7f3a9c here\r\n` +
      `last: ${last}\r\n`,
  );
draw();
process.stdin.setRawMode(true);
process.stdin.on("data", (b) => {
  appendFileSync(log, b.toString("hex") + "\n");
  inputs++;
  last = JSON.stringify(b.toString("latin1")).slice(0, 60);
  draw();
});
