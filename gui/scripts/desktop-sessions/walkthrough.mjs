// Usage: node walkthrough.mjs /path/to/chrome gui/dist/renderer /path/to/proof
import assert from "node:assert/strict";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { walkthrough } from "../renderer-browser.mjs";

await walkthrough(new URL("./browser-fixture.js", import.meta.url), async ({ proof, errors, until, send, evaluate, exists, shown, click, snap }) => {
  const wait = expr => until(() => evaluate(expr), expr);
  const key = async (key, code, modifiers) => {
    for (const type of ["keyDown", "keyUp"]) await send("Input.dispatchKeyEvent", { type, key, code, modifiers });
  };
  const choose = async (selector, value) => {
    await shown(selector);
    await evaluate(`(() => {
      const el = document.querySelector('${selector}');
      el.value = '${value}';
      el.dispatchEvent(new Event('change', { bubbles: true }));
    })()`);
  };
  const screen = async index => {
    await shown(".desktop-tools");
    await wait(`document.querySelector('.desktop-screen canvas')?.getContext('2d').getImageData(0, 0, 1, 1).data[0] === ${index === 1 ? 29 : 99}`);
  };
  const start = async () => {
    await click('[data-row="n:demo/workspace"]');
    await shown(".session-dialog input:focus");
    assert.equal(await evaluate("document.querySelector('.session-dialog .segmented .is-on').textContent"), "Terminal");
    assert(await exists(".presets"));
    await key("t", "KeyT", 2); // Ctrl+T
    await shown(".session-dialog select");
    assert.equal(await exists(".presets"), false);
  };
  const create = async step => {
    await click(".session-dialog .btn-primary:enabled");
    await wait(`document.querySelector('.session-progress')?.innerText.includes('${step}')`);
    assert.equal(await evaluate("document.querySelector('.session-dialog').innerText.includes('Cancel')"), step === "Installing");
    if (step === "Installing") await snap("02-install");
    await evaluate("fixture.finish()");
    await wait("!document.querySelector('.session-dialog')");
  };

  await start();
  assert.equal(await evaluate("document.querySelector('.session-dialog select').value"), "kde");
  await choose(".session-dialog select", "gnome");
  await shown(".session-dialog .field-error");
  assert(await exists(".session-dialog .btn-primary:disabled"));
  assert.equal(await evaluate("document.querySelector('.session-dialog').innerText.includes('Fleet settings')"), false);
  await choose(".session-dialog select", "xfce");
  await snap("01-choose");
  await create("Installing");
  await screen(1);
  await evaluate("fixture.drop()");
  await wait("fixture.attaches.length === 2");
  await screen(1);
  await shown(".desktop-screen canvas:focus");
  await key("g", "KeyG", 3); // Ctrl+Alt+G
  await shown(".desktop-tools button:focus");
  await start();
  assert.equal(await evaluate("document.querySelector('.session-dialog select').value"), "xfce");
  await create("Starting");
  await screen(2);
  await snap("03-separate");

  // Closing the viewer leaves the desktop available for reattachment.
  const close = ".dv-active-group .dv-active-tab .tab-close";
  assert(await evaluate(`(() => {
    const el = document.querySelector('${close}');
    const r = el.getBoundingClientRect();
    return el.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
  })()`), "The desktop covers its dock tab");
  await click(close);
  await screen(1);
  await click('[data-row="d:demo/workspace/' + "2".padStart(32, "0") + '"]');
  await screen(2);
  assert.deepEqual(await evaluate("fixture.attaches"), [1, 1, 2, 1, 2].map(n => String(n).padStart(32, "0")));

  // Select the first desktop with the keyboard. The TUI's e shortcut
  // opens that desktop just like Enter, even if another tab was active.
  await evaluate("document.querySelector('.explorer').focus()");
  await key("ArrowUp", "ArrowUp", 0);
  await key("e", "KeyE", 0);
  await screen(1);

  // A real right click focuses the sidebar before the menu opens. A split
  // belongs next to the current desktop and should give both equal space.
  const rowMenu = async (selector, index, action) => {
    const point = await evaluate(`(() => {
      const r = document.querySelectorAll('${selector}')[${index}].getBoundingClientRect();
      return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
    })()`);
    for (const type of ["mousePressed", "mouseReleased"]) {
      await send("Input.dispatchMouseEvent", { type, ...point, button: "right", clickCount: 1 });
    }
    await shown(".menu-item");
    await evaluate(`[...document.querySelectorAll('.menu-item')].find(el => el.textContent.includes('${action}')).click()`);
  };
  await rowMenu('[data-row^="d:demo/workspace/"]', 1, "Open to the right");
  await wait("document.querySelectorAll('.desktop-screen canvas').length === 2");
  await wait(`(() => {
    const [a, b] = [...document.querySelectorAll('.desktop-screen')].map(el => el.clientWidth);
    return a > 300 && Math.abs(a - b) < 4;
  })()`);

  const toggle = '[role="switch"][aria-label="Attach an accelerator"]';
  const choice = 'select[aria-label="Accelerator"]';
  // Only a missing device should offer the shortcut. It opens the setting
  // without changing anything or rebuilding the instance.
  await start();
  await choose(".session-dialog select", "hyprland");
  await shown(".session-dialog .field-error");
  assert(await exists(".session-dialog .btn-primary:disabled"));
  await evaluate("[...document.querySelectorAll('.session-dialog button')].find(b => b.innerText === 'Fleet settings').click()");
  await wait("!document.querySelector('.session-dialog')");
  await shown(toggle + ":disabled");
  await wait("typeof fixture.finishProbe === 'function'");
  assert.equal(await evaluate("fixture.patches.length"), 0);
  await evaluate("fixture.finishProbe()");
  await click(toggle + ':enabled[aria-checked="false"]');
  await shown(choice + ":enabled");
  assert.deepEqual(await evaluate(`[...document.querySelector('${choice}').options].map(o => [o.value, o.label])`), [
    ["auto", "Auto"],
    ["renderD128", "AMD Radeon RX 9070 XT · 16 GiB"],
    ["renderD129", "AMD Radeon 610M · 2 GiB"],
  ]);
  await choose(choice, "renderD128");
  await wait("fixture.patches.length === 2");
  await evaluate(`document.querySelector('${choice}').scrollIntoView({ block: 'center' })`);
  await snap("04-accelerator");
  await click(toggle + ':enabled[aria-checked="true"]');
  await wait("fixture.patches.length === 3");
  await rowMenu('[data-row="i:demo/workspace"]', 0, "Rebuild");
  await wait("document.querySelector('[role=dialog] .prose')?.innerText.includes('ends all desktop sessions')");
  await key("Escape", "Escape", 0);
  await wait("!document.querySelector('[role=dialog]')");
  const result = await evaluate("({ calls: fixture.calls, attaches: fixture.attaches, patches: fixture.patches, problems: fixture.problems })");
  assert.deepEqual(result.patches, ["auto", "renderD128", ""].map(accelerator => ({ accelerator })));
  assert.equal(result.calls.filter(m => m === "CreateDesktop").length, 2);
  assert.equal(result.calls.some(m => ["StopDesktop", "tmux.ensure", "RebuildInstance"].includes(m)), false);
  assert.deepEqual(result.problems.filter(s => s.trim() !== "ResizeObserver loop completed with undelivered notifications."), []);
  assert.deepEqual(errors, []);
  await writeFile(join(proof, "renderer-checks.json"), JSON.stringify(result, null, 2) + "\n");
});
