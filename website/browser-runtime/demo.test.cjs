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
    assert.equal(await page.locator('[data-nav="registry"]').count(), 1);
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

    await page.getByRole("link", { name: "Saved to Registry" }).click();
    const rows = page.locator("#registry-rows");
    await rows.getByRole("link", { name: "Export BIN" }).waitFor();
    const pkg = rows.getByRole("button", { name: "T-0022-20 - 04B33.cuw" });
    assert.equal(await pkg.getAttribute("aria-expanded"), "false");
    assert.equal(await pkg.locator("xpath=ancestor::tr").locator(".registry-state").textContent(), "Missing");
    await pkg.click();
    assert.equal(await rows.locator("tr[data-parent]").count(), 2);
    await pkg.click();
    assert.equal(await rows.locator("tr[data-parent]").count(), 0);
    await page.locator("#registry-search").fill("c68f9ccd80165fa4");
    assert.equal(await rows.locator("tr[data-parent]").count(), 2);
    assert.ok((await rows.locator("tr[data-parent] th").allTextContents()).every(name => name.includes("89665-04101-")));
    assert.equal(await rows.locator("tr").count(), 4);
    assert.equal(await page.locator("#registry-directory").textContent(), "~/git/yotaflash/registry");
    await page.locator("#registry-search").fill("T-0022-20");
    assert.match(await rows.textContent(), /579c898a/);
    await page.locator("#registry-search").fill(digest);
    const [archived] = await Promise.all([
      page.waitForEvent("download"), page.getByRole("link", { name: "Export BIN" }).click(),
    ]);
    assert.deepEqual(await readFile(await archived.path()), image);
    assert.equal(archived.suggestedFilename(), download.suggestedFilename());
    const savedRow = rows.locator("tr").filter({ has: page.locator('[data-source="virtual"]') });
    assert.equal(await savedRow.locator(".registry-state").textContent(), "Present");
    await savedRow.getByRole("button", { name: "write", exact: true }).click();
    await page.waitForFunction(() => location.hash === "#/rw");
    assert.ok((await page.locator("#wsha").textContent()).includes(digest));
    await page.locator('[data-nav="registry"]').click();
    await savedRow.getByRole("button", { name: "tune", exact: true }).click();
    await page.waitForFunction(() => location.hash === "#/tune");
    await page.locator('[data-nav="rw"]').click();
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
    await page.getByRole("button", { name: "Save BIN", exact: true }).click();
    await page.getByRole("button", { name: "Save to Registry", exact: true }).click();
    await page.getByText(/Saved to Registry · /).waitFor();
    await page.locator('[data-nav="registry"]').click();
    await page.locator("#registry-search").fill("Saved tune");
    const tuneRow = page.locator("#registry-rows tr").filter({ has: page.locator('[data-source="tune"]') });
    const tuneLink = tuneRow.locator('[data-source="tune"] a');
    await tuneLink.waitFor();
    const [tuneDownload] = await Promise.all([page.waitForEvent("download"), tuneLink.click()]);
    const tune = await readFile(await tuneDownload.path());
    assert.equal(tune.length, image.length);
    assert.equal(await tuneRow.locator(".registry-full-sha").textContent(), createHash("sha256").update(tune).digest("hex"));
  },
);
