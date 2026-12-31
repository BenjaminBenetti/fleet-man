// Drive the production Fleet renderer over Chrome DevTools Protocol.
// Usage: node walkthrough.mjs /path/to/chrome gui/dist/renderer /path/to/proof
import assert from "node:assert/strict";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { walkthrough } from "../renderer-browser.mjs";

await walkthrough(new URL("./browser-fixture.js", import.meta.url), async ({ proof, errors, until, send, evaluate, exists, cursor, shown, click, snap }) => {
  const mark = "[aria-label='Waiting for user']";
  const row = ".instance-row " + mark, graph = ".react-flow__node[data-id='review']";
  await shown(".instance-row");
  assert.equal(await exists(row), false);
  await evaluate("fixture.ask(); fixture.publish()");
  await shown(row);
  assert.equal(await evaluate("fixture.desktop.length"), 1);
  assert.equal(await evaluate("document.querySelector('.bell-count').textContent"), "1");
  const color = await evaluate("getComputedStyle(document.querySelector(" + JSON.stringify(row) + ")).color");
  const themeBlue = await evaluate(`(() => {
    const probe = document.createElement("span");
    probe.style.color = "var(--c-blue)";
    document.body.append(probe);
    const value = getComputedStyle(probe).color;
    probe.remove();
    return value;
  })()`);
  assert.equal(color, themeBlue);
  await click(".bell button");
  await shown(".activity-row " + mark);
  assert.equal(await cursor(".activity-row.has-unread .grow"), "pointer");
  await snap("01-instance-run");
  await click(".activity-row.has-unread");
  await shown(".run-row " + mark);
  await shown(".run-head " + mark);
  await shown(graph + " " + mark);
  assert.equal(await exists(".react-flow__node[data-id='verify'] " + mark), false);
  assert.equal(await exists(".react-flow__node[data-id='prepare'] " + mark), false);
  await shown(".run-notes");
  // Controls inside selectable text keep the hand over their labels and icons.
  assert.equal(await cursor(".visit .btn > span"), "pointer");
  assert.equal(await cursor(".visit .btn > svg"), "pointer");
  assert.equal(await cursor(".run-note .wrap-text"), "text");
  await snap("02-asking-stage");
  await click(graph + " button");
  await until(() => evaluate("fixture.attaches.length === 1"), "graph action opened exact terminal");
  const compareTarget = async (n, source = "claude") => {
    const { target, request } = await evaluate("fixture.episodes[" + JSON.stringify(source) + "]");
    const attach = await evaluate("fixture.attaches[" + n + "]");
    for (const [key, value] of Object.entries({ ...target, ...request })) assert.equal(attach[key], value, key);
  };
  await compareTarget(0);
  await evaluate("fixture.desktop[0].onclick()");
  await until(() => evaluate("fixture.attaches.length === 2"), "notification opened exact terminal");
  await compareTarget(1);
  await evaluate("fixture.answer(); fixture.desktop[0].onclick()");
  await until(async () => await exists(".run-notes") && !await exists(row) && !await exists(".run-head " + mark) && !await exists(graph + " " + mark) && !await exists(".run-row " + mark), "live marks cleared");
  await until(() => evaluate("document.querySelector('.run-head')?.getBoundingClientRect().width > 0"), "expired notification returned to visible run detail");
  assert.equal(await evaluate("fixture.resolves.length"), 3);
  assert.equal(await evaluate("fixture.attaches.length"), 2);
  assert.equal(await evaluate("document.querySelectorAll('.run-note').length"), 1);
  assert.equal(await evaluate("fixture.desktop.length"), 1);
  assert.equal(await exists(".bell-count"), false);
  assert.equal(await evaluate("document.querySelector('.run-head').innerText.includes('running')"), true);
  await snap("03-answered");

  // A second, test-only source sends the same raw episode id from another
  // pane. A late click on the first episode must stay on the run.
  const peer = ".react-flow__node[data-id='verify']";
  await evaluate("fixture.ask('fixture'); fixture.publish()");
  await shown(row);
  await shown(".run-row " + mark);
  await shown(".run-head " + mark);
  await shown(peer + " " + mark);
  assert.equal(await exists(graph + " " + mark), false);
  assert.equal(await evaluate("fixture.desktop.length"), 2);
  assert.equal(await evaluate("fixture.desktop[1].options.body"), "Waiting for user input");
  assert.equal(await evaluate("document.querySelector('.instance-row').innerText.includes('Claude')"), false);
  await snap("04-fixture-source");
  await evaluate("fixture.desktop[0].onclick()");
  await until(() => evaluate("fixture.resolves.length === 4"), "rechecking the original episode");
  assert.equal(await evaluate("fixture.attaches.length"), 2);
  await click(peer + " button");
  await until(() => evaluate("fixture.attaches.length === 3"), "second source graph action");
  await compareTarget(2, "fixture");
  await evaluate("fixture.desktop[1].onclick()");
  await until(() => evaluate("fixture.attaches.length === 4"), "second source notification");
  await compareTarget(3, "fixture");
  await evaluate("fixture.answer(); fixture.desktop[1].onclick()");
  await until(async () => await exists(".run-notes") && !await exists(row) && !await exists(peer + " " + mark) && !await exists(".run-row " + mark) && !await exists(".run-head " + mark), "second source cleared");
  assert.equal(await evaluate("fixture.attaches.length"), 4);
  assert.equal(await evaluate("document.querySelectorAll('.run-note').length"), 2);
  const result = await evaluate("({target:fixture.attaches[0], fixtureTarget:fixture.attaches[2], resolves:fixture.resolves, desktop:fixture.desktop.map(n => ({ title:n.title, ...n.options })), seen:fixture.prefs.seenNotifications})");
  assert.notEqual(result.desktop[0].tag, result.desktop[1].tag);
  for (const n of result.desktop) assert.ok(result.seen?.includes(n.tag));
  // Chromium can defer a ResizeObserver delivery for one frame as Dockview
  // switches tabs. Keep those messages with the evidence. The assertions
  // above wait for the visible run and its settled state after the switch.
  const browserMessages = await evaluate("fixture.problems");
  assert.deepEqual(browserMessages.filter(s => s.trim() !== "ResizeObserver loop completed with undelivered notifications."), []);
  assert.deepEqual(errors, []);
  await writeFile(join(proof,"renderer-checks.json"), JSON.stringify({ chrome: (await send("Browser.getVersion")).product, color, browserMessages, checks: ["instance, run list and detail marked", "only asking graph stage marked", "one alert and unread entry", "graph and desktop open exact second-round session and pane", "answer clears live state, keeps history, expired click opens run", "test-only source: neutral label, distinct read and terminal targets for identical raw episode ids"], ...result }, null, 2) + "\n");
});
