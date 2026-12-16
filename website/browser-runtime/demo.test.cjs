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
    const make = page.getByLabel("Make", { exact: true });
    const model = page.getByLabel("Model", { exact: true });
    const family = page.getByLabel("ECU family", { exact: true });
    const sort = page.getByLabel("Sort by", { exact: true });
    const reverse = page.getByRole("button", { name: "Descending order" });
    const rootHashes = () => rows.locator("tr:not([data-parent])").evaluateAll(trs => trs.map(tr => tr.dataset.sha256));
    const initialOrder = await rootHashes();
    for (const field of ["name", "make", "model", "family"]) {
      await sort.selectOption(field);
      assert.deepEqual((await rootHashes()).sort(), [...initialOrder].sort());
    }
    await sort.selectOption("name");
    const ascending = await rootHashes();
    await reverse.click();
    assert.deepEqual(await rootHashes(), [...ascending].reverse());
    await sort.selectOption("");
    assert.deepEqual(await rootHashes(), initialOrder);
    await make.selectOption("Toyota");
    await model.selectOption("Tacoma");
    await family.selectOption("Denso D76F0219");
    await page.locator("#registry-search").fill("T-0022-20");
    assert.equal(await rows.locator("tr").count(), 2);
    assert.match(await rows.locator("tr[data-parent]").textContent(), /89663-04B33-/);
    await family.selectOption("Denso D76F0199");
    assert.equal(await rows.locator("tr[data-parent]").count(), 1);
    assert.match(await rows.locator("tr[data-parent]").textContent(), /Transmission BIN/);
    await page.locator("#registry-search").fill("c68f9ccd80165fa4");
    assert.equal(await rows.locator("tr[data-parent]").count(), 2);
    await family.selectOption("Denso D76F0219");
    assert.equal(await rows.locator("tr").count(), 0);
    await page.getByRole("button", { name: "Clear filters" }).click();
    await model.selectOption("Tacoma");
    await make.selectOption("Lexus");
    assert.equal(await model.inputValue(), "");
    assert.ok(!(await model.locator("option").allTextContents()).includes("Tacoma"));
    await model.selectOption("RX350");
    assert.equal(await rows.locator("tr").count(), 0);
    assert.match(await page.locator("#registry-empty-message").textContent(), /Lexus RX350/);
    const previousOption = await model.locator("option:checked").elementHandle();
    await page.getByRole("button", { name: "Refresh", exact: true }).click();
    await page.waitForFunction(el => !el.isConnected, previousOption);
    assert.equal(await model.inputValue(), "RX350");
    await page.getByRole("button", { name: "Clear filters" }).click();
    await page.locator("#registry-search").fill("c68f9ccd80165fa4");
    assert.equal(await rows.locator("tr[data-parent]").count(), 2);
    assert.ok((await rows.locator("tr[data-parent] th").allTextContents()).every(name => name.includes("89665-04101-")));
    assert.equal(await rows.locator("tr").count(), 4);
    assert.equal(await page.locator("#registry-directory").textContent(), "~/yotaflash/registry");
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
    assert.match(await savedRow.textContent(), /Toyota Tacoma · Denso D76F0219/);
    await savedRow.getByRole("button", { name: "write", exact: true }).click();
    await page.waitForFunction(() => location.hash === "#/rw");
    assert.ok((await page.locator("#wsha").textContent()).includes(digest));
    assert.equal(await page.locator("#wcvn").textContent(), "Unknown");
    assert.match(await page.locator("#wcal").textContent(), /ROM Adler-32/);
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
    await page.getByRole("heading", { name: "Map browser", exact: true }).waitFor({ timeout: 60000 });
    const plot = page.locator('section.plot[aria-label="Map plot"]');
    await plot.getByRole("button", { name: "Expand map plot" }).click();
    const fullscreen = plot.getByRole("button", { name: "Fullscreen chart" });
    await fullscreen.click();
    const exitFullscreen = plot.getByRole("button", { name: "Exit fullscreen" });
    await exitFullscreen.waitFor();
    assert.ok(await plot.evaluate(el => el.getRootNode().fullscreenElement === el));
    assert.ok(await plot.locator("canvas").evaluate(canvas => {
      const bounds = canvas.getBoundingClientRect();
      return bounds.width >= innerWidth * 0.9 && bounds.height >= innerHeight * 0.8;
    }), "The chart canvas should fill the fullscreen view");
    await exitFullscreen.click();
    await fullscreen.waitFor();
    assert.equal(await page.evaluate(() => document.fullscreenElement), null);
    await plot.getByRole("button", { name: "Back to table" }).click();
    await page.getByRole("gridcell").first().waitFor();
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
