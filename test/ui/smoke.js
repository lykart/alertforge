import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { chromium } from "playwright";

const listener = createServer().listen(0, "127.0.0.1");
await once(listener, "listening");
const address = `127.0.0.1:${listener.address().port}`;
await new Promise(done => listener.close(done));
const root = await mkdtemp(join(tmpdir(), "alertforge-ui-"));
let server, browser;
try {
  await writeFile(join(root, "alertforge.yaml"), `apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {listen: "${address}"}
storage:
  state: {driver: sqlite, path: history.db}
auth:
  ui: {type: none}
  api: {type: none}
  ingest: {type: none, source_id: synthetic-source}
`);
  server = spawn(resolve("bin/alertforge"), ["serve"], { cwd: root });
  const [line] = await once(createInterface({ input: server.stderr }), "line");
  assert.equal(JSON.parse(line).msg, "listening", line);
  const base = `http://${address}`;
  const result = await fetch(`${base}/api/v2/alerts`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify([{ labels: { alertname: "SyntheticBurst", severity: "critical" } }]),
  });
  assert.equal(result.status, 204);
  const batch = await fetch(`${base}/api/v2/alerts`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(Array.from({ length: 20 }, (_, i) => ({ labels: { alertname: `Test${i}` } }))),
  });
  assert.equal(batch.status, 204);
  browser = await chromium.launch();
  const page = await browser.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("response", response => {
    if (response.status() >= 400) errors.push(`${response.status()} ${response.url()}`);
  });
  await page.goto(`${base}/ui/`);
  await page.waitForURL(/\/ui\/overview$/);
  await page.getByText("21 in 24h").waitFor();
  await page.getByRole("button", { name: "1h", exact: true }).click();
  await page.getByText("21 in 1h").waitFor();
  await page.keyboard.press("Control+k");
  await page.getByRole("combobox", { name: "Search sections and alerts" }).fill("SyntheticBurst");
  await page.getByRole("option").filter({ hasText: "SyntheticBurst" }).filter({ hasNotText: "Open filters" }).first().waitFor();
  await page.keyboard.press("Escape");
  await page.getByRole("link", { name: /Active alerts.*21/ }).click();
  await page.getByRole("button", { name: "Next" }).click();
  await page.getByRole("button", { name: "Previous" }).click();
  await page.getByRole("button", { name: /^Filters/ }).click();
  await page.getByLabel(/Exact labels/).fill("alertname=SyntheticBurst\nseverity=critical");
  await page.getByRole("button", { name: "Apply filters" }).click();
  await page.getByText("SyntheticBurst", { exact: true }).first().click();
  await page.waitForURL(/\/ui\/alerts\/[a-f0-9-]+/);
  await page.reload();
  await page.getByText(/opened/i).first().waitFor();
  await page.goto(`${base}/ui/replay`);
  await page.locator('[name="to"]').fill(new Date(Date.now() + 60000).toISOString().slice(0, 19));
  await page.getByLabel(/Exact labels/).fill("alertname=SyntheticBurst\nseverity=critical");
  await page.getByRole("button", { name: "Run simulation" }).click();
  await page.getByText("Step 0 of 1").waitFor();
  await page.getByRole("button", { name: "Next step" }).click();
  await page.getByText("Step 1 of 1").waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  for (const [route, text] of [["overview", /21 in 24h/], ["sources", /synthetic-source/], ["system", /sqlite/i], ["alerts", /Test\d+/]]) {
    await page.goto(`${base}/ui/${route}`);
    await page.getByText(text).first().waitFor();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), route);
  }
  assert.ok((await page.locator("tbody tr").first().boundingBox()).y < 400);
  assert.deepEqual(errors, []);
  await page.route("**/api/v1/alerts?*", route => route.fulfill({ status: 503, body: "Read unavailable" }));
  await page.reload();
  await page.getByText(/Service unavailable \(503\)/).waitFor();
  console.log("Embedded UI: overview, search, alerts, deep link, timeline, replay, sources and system OK");
} finally {
  if (server?.exitCode === null && server.kill()) await once(server, "exit");
  await browser?.close();
  await rm(root, { recursive: true, force: true });
}
