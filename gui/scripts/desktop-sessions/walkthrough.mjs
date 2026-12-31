// Usage: node walkthrough.mjs /path/to/chrome gui/dist/renderer /path/to/proof [linux|darwin|win32]
import assert from "node:assert/strict";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { walkthrough } from "../renderer-browser.mjs";

// The renderer uses the host platform, while noVNC checks navigator.platform.
const platform = process.argv[5] ?? "linux";
const browserPlatform = { linux: "Linux x86_64", darwin: "MacIntel", win32: "Win32" }[platform];
assert(browserPlatform, "Expected linux, darwin or win32");

await walkthrough(new URL("./browser-fixture.js", import.meta.url), async ({ proof, errors, until, send, evaluate, exists, cursor, shown, click, snap }) => {
  const wait = expr => until(() => evaluate(expr), expr);
  const key = async (key, code, modifiers) => {
    for (const type of ["keyDown", "keyUp"]) await send("Input.dispatchKeyEvent", { type, key, code, modifiers });
  };
  // Generate trusted key events, including physical modifier changes. A
  // paste may finish after all three keys have already been released.
  const shortcut = async (letter, shift) => {
    const modifier = (type, key, modifiers) => send("Input.dispatchKeyEvent", { type, key, code: key + "Left", location: 1, modifiers });
    const main = platform === "darwin" ? "Meta" : "Control";
    const mask = main === "Meta" ? 4 : 2;
    // noVNC handles Shift pressed after Command differently on macOS.
    if (shift === "first") await modifier("keyDown", "Shift", 8);
    await modifier("keyDown", main, shift === "first" ? mask | 8 : mask);
    if (shift === "last") await modifier("keyDown", "Shift", mask | 8);
    await key(shift ? letter.toUpperCase() : letter, "Key" + letter.toUpperCase(), shift ? mask | 8 : mask);
    if (shift === "last") await modifier("keyUp", "Shift", mask);
    await modifier("keyUp", main, shift === "first" ? 8 : 0);
    if (shift === "first") await modifier("keyUp", "Shift", 0);
  };
  const pointer = async (selector, index = 0, button = "left") => {
    await shown(selector);
    const point = await evaluate(`(() => {
      const r = document.querySelectorAll('${selector}')[${index}].getBoundingClientRect();
      return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
    })()`);
    for (const type of ["mousePressed", "mouseReleased"]) {
      await send("Input.dispatchMouseEvent", { type, ...point, button, clickCount: 1 });
    }
  };
  const canvas = n => `.desktop-screen[aria-label="Desktop xfce-${n}"] canvas`;
  // Both the server's last SetDesktopSize and the canvas backing store
  // must match the panel. A scaled copy of the old frame isn't sufficient.
  const fitted = n => wait(`(() => {
    const c = document.querySelector('${canvas(n)}');
    if (!c) return false;
    const panel = c.closest('.desktop-screen');
    const size = fixture.sizes.findLast(([id]) => id === ${n});
    return size && c.clientWidth > 0 && c.clientHeight > 0 && size[1] === c.width && size[2] === c.height &&
      panel.clientWidth === c.width && panel.clientHeight === c.height;
  })()`);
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
  await fitted(1);
  assert.equal(await evaluate("fixture.sizes.length"), 1, "The toolbar should reserve space before the first resize");
  // Dockview sizes can be fractional. Echoing the server's acknowledgement
  // must not cause noVNC to request the same integer size every 100 ms.
  await evaluate("document.querySelector('.desktop-screen').style.margin = '0 32.5px 16.5px 0'");
  await fitted(1);
  const settled = await evaluate("fixture.sizes.length");
  await delay(400);
  assert.equal(await evaluate("fixture.sizes.length"), settled, "Repeated resize requests for an unchanged panel");
  // A late acknowledgement can race with a tab being hidden. Don't send
  // 0 x 0 to the guest before the next ResizeObserver callback.
  await evaluate("fixture.screen(1).holdResize = true; document.querySelector('.desktop-screen').style.removeProperty('margin')");
  await wait("!!fixture.screen(1).ack");
  await delay(125); // Past noVNC's resize throttle.
  await evaluate("document.querySelector('.desktop-screen').style.display = 'none'; fixture.screen(1).ack()");
  assert(await evaluate("fixture.sizes.every(([, w, h]) => w >= 32 && h >= 32)"), "Invalid size for a hidden desktop");
  await evaluate("fixture.screen(1).holdResize = false; document.querySelector('.desktop-screen').style.removeProperty('display')");
  await fitted(1);
  // A remote cursor must still work, then disappear when the desktop
  // draws its own pointer. noVNC's fallback dot would leave a ghost here.
  await evaluate("fixture.screen(1).cursor(true)");
  assert.match(await cursor(canvas(1)), /^url\(/);
  await evaluate("fixture.screen(1).cursor(false)");
  assert.equal(await cursor(canvas(1)), "none", "Ghost cursor over the remote pointer");
  if (platform === "linux") {
    // Check both edges at the RFB endpoint. An automatically focused
    // canvas must not also act on the host's Super key.
    const superKey = async () => {
      for (const type of ["keyDown", "keyUp"]) {
        await send("Input.dispatchKeyEvent", { type, key: "Meta", code: "MetaLeft", location: 1, modifiers: type === "keyDown" ? 4 : 0 });
      }
    };
    await evaluate("document.querySelector('.desktop-screen canvas').focus()");
    await shown(".desktop-screen canvas:focus");
    await superKey();
    assert.deepEqual(await evaluate("fixture.superKeys"), []);
    await pointer(canvas(1));
    await shown('.desktop-tools button[aria-label^="Release keyboard"]');
    await superKey();
    assert.deepEqual(await evaluate("fixture.superKeys"), [[1, 0xffeb, 1], [1, 0xffeb, 0]]);
  }
  await evaluate("fixture.drop()");
  await wait("fixture.attaches.length === 2");
  await wait("!document.fullscreenElement");
  await screen(1);
  await shown(".desktop-screen canvas:focus");
  await evaluate("fixture.screen(1).copy('unsolicited')");
  // Ctrl+C in a shell can interrupt a process without changing the remote
  // clipboard. Don't export the previous application's selection in its place.
  await shortcut("c");
  await key("Enter", "Enter", 0);
  await wait("fixture.keys.at(-1)?.[1] === 'Enter'");
  assert.deepEqual(await evaluate("fixture.writes"), []);
  await evaluate("fixture.screen(1).selection = 'selected on X11'");
  await shortcut("c");
  await wait("fixture.local === 'selected on X11'");
  await evaluate("fixture.local = 'paste in X11'");
  await shortcut("v");
  await wait("fixture.pastes.length > 0");
  assert.deepEqual(await evaluate("fixture.pastes"), [[1, "paste in X11"]]);
  await evaluate("fixture.screen(1).selection = 'cut on X11'");
  // An immediate paste must wait for the cut to reach the host clipboard.
  await shortcut("x");
  await shortcut("v");
  await wait("fixture.pastes.length === 2");
  assert.equal(await evaluate("fixture.local"), "cut on X11");
  await key("g", "KeyG", 3); // Ctrl+Alt+G
  await shown(".desktop-tools button:focus");
  const reads = await evaluate("fixture.reads");
  await shortcut("v");
  assert.equal(await evaluate("fixture.reads"), reads, "An unfocused desktop read the clipboard");
  // The toolbar can still exchange text without typing into an application.
  await evaluate("fixture.local = 'manual send'");
  await pointer('.desktop-tools button[aria-label^="Send clipboard"]');
  await wait("fixture.screen(1).text === 'manual send'");
  await evaluate("fixture.screen(1).copy('manual copy')");
  await pointer('.desktop-tools button[aria-label^="Copy desktop"]');
  await wait("fixture.local === 'manual copy'");
  // Enter real browser fullscreen and pointer lock. Only the relative
  // channel should see these movements. Release while holding a button.
  await pointer('.desktop-tools button[aria-label="Full screen"]');
  await wait("document.fullscreenElement?.classList.contains('desktop-view')");
  await fitted(1);
  await pointer('.desktop-tools button[aria-label^="Capture mouse"]');
  await wait("document.pointerLockElement?.classList.contains('desktop-screen')");
  await shown('.desktop-tools button[aria-label^="Release mouse"]');
  const absolute = await evaluate("fixture.absolute.length");
  await evaluate(`(() => {
    const el = document.pointerLockElement;
    el.dispatchEvent(new MouseEvent("mousedown", { buttons: 1 }));
    el.dispatchEvent(new MouseEvent("mousemove", { movementX: -19, movementY: 7, buttons: 1 }));
  })()`);
  await key("g", "KeyG", 3);
  await wait("!document.pointerLockElement && fixture.relative.at(-1)?.[3] === 65535");
  assert.deepEqual(await evaluate("fixture.relative.slice(-4)"), [[1, 0, 0, 1], [1, -19, 7, 1], [1, 0, 0, 0], [1, 0, 0, 65535]]);
  assert.equal(await evaluate("fixture.absolute.length"), absolute, "Mouse capture also moved the absolute pointer");
  assert.equal(await cursor(canvas(1)), "default", "Invisible local cursor after release");
  await pointer('.desktop-tools button[aria-label="Exit full screen"]');
  await wait("!document.fullscreenElement");
  await fitted(1);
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
    await pointer(selector, index, "right");
    await shown(".menu-item");
    await evaluate(`[...document.querySelectorAll('.menu-item')].find(el => el.textContent.includes('${action}')).click()`);
  };
  await rowMenu('[data-row^="d:demo/workspace/"]', 1, "Open to the right");
  await wait("document.querySelectorAll('.desktop-screen canvas').length === 2");
  await wait(`(() => {
    const [a, b] = [...document.querySelectorAll('.desktop-screen')].map(el => el.clientWidth);
    return a > 300 && Math.abs(a - b) < 4;
  })()`);
  await fitted(1);
  await fitted(2);
  // Only the focused split may copy or paste. This time the helper owns
  // the clipboard and must supply fresh text after the remote shortcut.
  await pointer(canvas(2));
  await shown(canvas(2) + ":focus");
  await evaluate(`fixture.screen(1).copy("background");
    fixture.screen(2).helper = true;
    fixture.screen(2).text = "stale";
    fixture.screen(2).selection = "terminal selection λ"`);
  await shortcut("c", "last");
  await wait("fixture.local === 'terminal selection λ'");
  // Same text, new Wayland clipboard owner. There is no RFB announcement.
  await evaluate("fixture.local = 'overwritten locally'");
  await shortcut("c", "first");
  await wait("fixture.local === 'terminal selection λ'");
  await evaluate("fixture.local = 'terminal paste 漢字'");
  await shortcut("v", "first");
  await key("Enter", "Enter", 0);
  await wait("fixture.keys.some(([id, key]) => id === 2 && key === 'Enter')");
  // Even a requested copy must not overwrite the host clipboard after
  // the user switches desktops while the helper is still reading it.
  await evaluate("fixture.screen(2).selection = 'late copy'; fixture.screen(2).holdCopy = true");
  await shortcut("c", "first");
  await wait("!!fixture.screen(2).finishCopy");
  await pointer(canvas(1));
  await shown(canvas(1) + ":focus");
  assert.deepEqual(await evaluate("[...fixture.screen(2).modifiers]"), [], "Copy modifiers stuck on the inactive desktop");
  await evaluate("fixture.screen(2).finishCopy()");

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
  const result = await evaluate("fixture.diagnostics()");
  assert.equal(result.platform, platform);
  assert.equal(result.reads, 4);
  assert.deepEqual(result.pastes, [[1, "paste in X11"], [1, "cut on X11"], [2, "terminal paste 漢字"]]);
  assert.deepEqual(result.keys, [
    [1, "Ctrl+c"], [1, "Enter"], [1, "Ctrl+c"], [1, "Ctrl+v"], [1, "Ctrl+x"], [1, "Ctrl+v"],
    [2, "Ctrl+Shift+c"], [2, "Ctrl+Shift+c"], [2, "Ctrl+Shift+v"], [2, "Enter"], [2, "Ctrl+Shift+c"],
  ]);
  assert.deepEqual(result.writes, ["selected on X11", "cut on X11", "manual copy", "terminal selection λ", "terminal selection λ"]);
  assert.deepEqual(result.clipboard, [[1, "paste in X11"], [1, "cut on X11"], [1, "manual send"], [2, "terminal paste 漢字"]]);
  assert.deepEqual(result.patches, ["auto", "renderD128", ""].map(accelerator => ({ accelerator })));
  assert.equal(result.calls.filter(m => m === "CreateDesktop").length, 2);
  assert.equal(result.calls.some(m => ["StopDesktop", "tmux.ensure", "RebuildInstance"].includes(m)), false);
  assert.deepEqual(result.problems.filter(s => s.trim() !== "ResizeObserver loop completed with undelivered notifications."), []);
  assert.deepEqual(errors, []);
  await writeFile(join(proof, "renderer-checks.json"), JSON.stringify(result, null, 2) + "\n");
}, browserPlatform);
