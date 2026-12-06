// Exercise the built Pages site. Native Go tests cannot cover worker streams,
// scoped asset URLs, or the browser's delivery of a file download.
const { test } = require("node:test");
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const { once } = require("node:events");
const { createHash } = require("node:crypto");
const { readFile } = require("node:fs/promises");
const path = require("node:path");
const { chromium } = require("playwright-core");

test(
  "the desktop client reads its own virtual ECU and opens Tune",
  { timeout: 120000 },
  async (t) => {
    const server = spawn(
      "python3",
      [
        "-u",
        "-m",
        "http.server",
        "0",
        "--bind",
        "127.0.0.1",
        "--directory",
        path.resolve(__dirname, "../dist"),
      ],
      { stdio: ["ignore", "pipe", "ignore"] },
    );
    t.after(() => server.kill());
    const [line] = await once(server.stdout, "data");
    const port = /port (\d+)/.exec(line.toString())[1];
    const browser = await chromium.launch({ channel: "chrome" });
    t.after(() => browser.close());
    const context = await browser.newContext({
      acceptDownloads: true,
      viewport: { width: 1280, height: 900 },
    });
    const page = await context.newPage();
    await page.goto(`http://127.0.0.1:${port}/demo/`);
    await page.waitForFunction(
      () =>
        document.querySelector("#linktext").textContent === "Virtual ECU" &&
        !document.body.inert,
    );
    assert.equal(await page.locator("[data-nav]").count(), 5);
    assert.ok(await page.locator("#devnet").isDisabled());

    await page.locator("#read").click();
    await page.locator("#download").waitFor({ timeout: 60000 });
    const [download] = await Promise.all([
      page.waitForEvent("download"),
      page.locator("#download").click(),
    ]);
    const image = await readFile(await download.path());
    assert.equal(image.length, 2 << 20);
    const digest = createHash("sha256").update(image).digest("hex");
    assert.ok((await page.locator("#log").textContent()).includes(digest));

    await page.locator("#tovecu").click();
    await page.waitForFunction(() => location.hash === "#/vecu");
    const savedImages = () =>
      fetch(
        "/api/vecu/profiles?token=" +
          document.querySelector('meta[name="yf-token"]').content,
      )
        .then((r) => r.json())
        .then((r) => (r.stored || []).length);
    assert.equal(await page.evaluate(savedImages), 1);
    const other = await context.newPage();
    await other.goto(page.url());
    await other.waitForFunction(
      () =>
        document.querySelector("#linktext").textContent === "Virtual ECU" &&
        !document.body.inert,
    );
    assert.equal(await other.evaluate(savedImages), 0);
    await other.close();

    await page.locator('[data-nav="rw"]').click();
    await page.locator("#totune").click();
    await page.waitForFunction(() => location.hash === "#/tune");
    await page
      .getByRole("button", { name: "Send to Read & Write", exact: true })
      .waitFor();
  },
);
