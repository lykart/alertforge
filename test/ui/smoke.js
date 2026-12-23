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
incidents:
  policy_file: ${JSON.stringify(resolve("examples/rules/correlation.yaml"))}
notifications:
  mode: test
  suppression_file: ${JSON.stringify(resolve("examples/rules/suppression.yaml"))}
  policy_file: ${JSON.stringify(resolve("frontend/src/routing-example.yaml"))}
auth:
  silences: {type: none}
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
  const event = {id: "batch-001", type: "reject", occurredAt: new Date().toISOString(), weight: 570, labels: {region: "east"}};
  const receipt = await fetch(`${base}/api/v1/events`, {
    method: "POST", headers: {"Content-Type": "application/json"},
    body: JSON.stringify({events: [event, event]}),
  });
  assert.deepEqual(await receipt.json(), {accepted: 1, duplicates: 1});
  browser = await chromium.launch();
  const page = await browser.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("response", response => {
    if (response.status() >= 400) errors.push(`${response.status()} ${response.url()}`);
  });
  await page.goto(`${base}/ui/events`);
  await page.locator('ul[aria-label="Daily activity"] li').filter({hasText: "570"}).waitFor();
  await page.locator('ol[aria-label="Events"] summary').click();
  await page.getByText("east", {exact: true}).first().waitFor();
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
  await page.getByRole("link", { name: "Compare rules on this window" }).click();
  await page.getByRole("heading", { name: "Rules" }).waitFor();
  assert.equal(await page.getByLabel(/Exact labels/).inputValue(), "alertname=SyntheticBurst\nseverity=critical");
  await page.getByRole("button", { name: "Validate Candidate" }).click();
  await page.getByText("Valid", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Compare rules" }).click();
  await page.getByText("0 of 1 rows changed").waitFor();
  await page.getByRole("checkbox", { name: "Only changed" }).uncheck();
  await page.getByText("SyntheticBurst", { exact: true }).waitFor();
  await page.getByRole("button", { name: "Import Alertmanager" }).click();
  await page.getByLabel("Open Alertmanager file").setInputFiles(resolve("test/compat/alertmanager.yml"));
  await page.getByRole("button", { name: "Preview routes" }).click();
  await page.getByRole("button", { name: "Replace Candidate" }).click();
  await page.getByRole("button", { name: "Compare rules" }).click();
  await page.getByText("1 of 1 rows changed").waitFor();
  await page.getByText("Added (2)").waitFor();
  await page.getByText("Removed (1)").waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "rules");
  await page.getByRole("link", { name: "Correlation", exact: true }).click();
  const correlate = page.getByRole("button", { name: "Run correlation" });
  const liveResponse = page.waitForResponse(r => r.url().endsWith("/api/v1/correlation"));
  await correlate.click();
  const live = await (await liveResponse).json();
  assert.equal(live.groups.length, 21);
  await page.getByRole("button", { name: /by-alert/ }).first().click();
  await page.getByText(/Group ID:/).waitFor();
  await page.getByRole("button", { name: "Freeze for replay" }).click();
  const frozenResponse = page.waitForResponse(r => r.url().includes("/api/v1/correlation?at="));
  await correlate.click();
  assert.deepEqual(await (await frozenResponse).json(), live);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "correlation");
  await page.getByRole("link", { name: "Incidents", exact: true }).click();
  await page.getByLabel("Auto-refresh", {exact:true}).selectOption("15");
  await page.getByRole("button", { name: /by-alert/ }).first().click({timeout: 20000});
  await page.getByLabel("Auto-refresh", {exact:true}).selectOption("0");
  await page.getByText(/Evidence \(1\)/).first().waitFor();
  await page.getByRole("link", {name: /timeline/}).first().waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "incidents");
  await page.getByRole("link", { name: "Routing", exact: true }).click();
  await page.getByLabel("To (UTC)").fill(new Date(Date.now() + 60000).toISOString().slice(0, 19));
  await page.getByRole("button", { name: "Trace routes" }).click();
  await page.getByRole("combobox", { name: "Route", exact: true }).selectOption("critical");
  await page.getByRole("button", { name: /Planned notifications \(1\)/ }).click();
  await page.getByRole("button", { name: /open critical/ }).click();
  await page.getByRole("link", { name: /SyntheticBurst/ }).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "routing");
  await page.getByRole("link", { name: "Notifications", exact: true }).click();
  const delivered = page.waitForResponse(r => r.url().includes("/api/v1/notifications?") && r.url().includes("status=delivered"));
  await page.getByRole("combobox", { name: "Status" }).selectOption("delivered");
  const jobs = await (await delivered).json();
  if (jobs.next && !jobs.data.some(job => job.receiver === "oncall")) {
    await page.getByRole("button", { name: "Load more notifications" }).click();
  }
  await page.getByRole("button", { name: /oncall.*delivered/i }).first().click();
  await page.getByText("Attempt history", {exact: true}).waitFor();
  await page.getByText("SyntheticBurst", {exact: true}).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "notifications");
  await page.getByRole("link", { name: "Silences", exact: true }).click();
  await page.getByText("critical-over-warning").waitFor();
  const click = name => page.getByRole("button", { name, exact: true }).click();
  await click("New silence");
  await page.getByLabel("Value 1").fill("SyntheticBurst");
  await page.getByLabel("Comment", {exact: true}).fill("Synthetic maintenance");
  await click("Create silence");
  await page.getByText(/1 muted/).waitFor();
  await page.getByRole("link", { name: "Alerts", exact: true }).click();
  await page.getByLabel("Suppression", {exact: true}).selectOption("true");
  await page.locator("tbody tr").filter({hasText: "SyntheticBurst"}).waitFor();
  assert.equal(await page.locator("tbody tr").count(), 1);
  await page.getByLabel("Status", {exact: true}).selectOption("firing");
  await page.getByLabel("Suppression", {exact: true}).selectOption("false");
  await page.locator("tbody tr").filter({hasText: "Test"}).first().waitFor();
  assert.equal(await page.locator("tbody tr").filter({hasText: "SyntheticBurst"}).count(), 0);
  await page.getByRole("link", { name: "Silences", exact: true }).click();
  await click("Edit");
  await page.getByRole("textbox", { name: "Comment" }).fill("Maintenance extended");
  await click("Save changes");
  await page.getByText(/Revision 2 by/).waitFor();
  await click("Expire");
  await click("Expire silence");
  await page.getByText(/Revision 3 by/).waitFor();
  await click("History");
  await page.getByText(/Revision 1 by/).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "silences");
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
  console.log("Embedded UI: overview, search, alerts, deep link, timeline, replay, rules, import, diff, correlation, incidents, routing, sources and system OK");
} finally {
  if (server?.exitCode === null && server.kill()) await once(server, "exit");
  await browser?.close();
  await rm(root, { recursive: true, force: true });
}
