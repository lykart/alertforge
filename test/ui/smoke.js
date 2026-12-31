import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createServer as httpServer, request } from "node:http";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { chromium } from "playwright";

const listener = createServer().listen(0, "127.0.0.1");
await once(listener, "listening");
const address = `127.0.0.1:${listener.address().port}`;
const prefix = "/ops/alerts";
await new Promise(done => listener.close(done));
const root = await mkdtemp(join(tmpdir(), "alertforge-ui-"));
let server, browser, proxy;
try {
  await writeFile(join(root, "alertforge.yaml"), `apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {listen: "${address}", route_prefix: "${prefix}"}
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
  audit: {type: none}
  ui: {type: none}
  api: {type: none}
  ingest: {type: none, source_id: synthetic-source}
`);
  server = spawn(resolve("bin/alertforge"), ["serve"], { cwd: root });
  const [line] = await once(createInterface({ input: server.stderr }), "line");
  assert.equal(JSON.parse(line).msg, "listening", line);
  const base = `http://${address}${prefix}`;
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
  const credentials = {username: "reader", password: "synthetic"};
  const basic = `Basic ${Buffer.from(`${credentials.username}:${credentials.password}`).toString("base64")}`;
  const seen = [];
  let readerMethods = ["Bearer"];
  proxy = httpServer((req, res) => {
    const isBasic = req.headers.authorization === basic;
    const isBearer = req.headers.authorization === "Bearer synthetic-token";
    if (req.url.startsWith(`${prefix}/api/v1/overview`)) {
      seen.push([isBasic, isBearer, !!req.headers.cookie]);
    }
    if (!isBasic && !isBearer) {
      res.writeHead(401, {"WWW-Authenticate": 'Basic realm="console"'}).end();
      return;
    }
    if (req.url === `${prefix}/auth/session`) {
      res.writeHead(200, {"Content-Type": "application/json"}).end(JSON.stringify({readerMethods}));
      return;
    }
    const upstream = request(`http://${address}${req.url}`, {method: req.method}, response => {
      res.writeHead(response.statusCode, response.headers);
      response.pipe(res);
    });
    upstream.on("error", () => res.destroy());
    req.pipe(upstream);
  }).listen(0, "127.0.0.1");
  await once(proxy, "listening");
  const origin = `http://127.0.0.1:${proxy.address().port}${prefix}`;
  const proxied = await browser.newPage({httpCredentials: credentials, locale: "en-US"});
  await proxied.context().addCookies([{url: origin, name: "session", value: "synthetic"}]);
  async function checkAccess(action, expected) {
    const response = proxied.waitForResponse(r => r.url().startsWith(`${origin}/api/v1/overview`), {timeout: 8000});
    await action();
    assert.equal((await response).status(), 200);
    assert.deepEqual(seen.at(-1), expected);
  }
  await checkAccess(() => proxied.goto(`${origin}/`), [true, false, true]);
  const reader = proxied.getByRole("button", {name: "Reader access"});
  await reader.click();
  await proxied.getByLabel("Bearer token").fill("synthetic-token");
  assert.equal(await proxied.getByRole("button", {name: "Basic", exact: true}).count(), 0);
  await checkAccess(() => proxied.getByText("Apply credentials").click(), [false, true, false]);
  await reader.click();
  await checkAccess(() => proxied.getByText("Clear credentials").click(), [true, false, true]);
  readerMethods = ["Basic"];
  await proxied.reload();
  await reader.click();
  await proxied.getByLabel("Username").fill(credentials.username);
  await proxied.getByLabel("Password").fill(credentials.password);
  assert.equal(await proxied.getByRole("button", {name: "Bearer", exact: true}).count(), 0);
  await checkAccess(() => proxied.getByText("Apply credentials").click(), [true, false, false]);
  readerMethods = ["Basic", "Bearer"];
  await proxied.reload();
  await reader.click();
  await proxied.getByRole("button", {name: "Bearer", exact: true}).click();
  await proxied.getByLabel("Bearer token").waitFor();
  await proxied.close();
  const page = await browser.newPage({locale: "en-US", timezoneId: "America/New_York"});
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("response", response => {
    if (response.status() >= 400) errors.push(`${response.status()} ${response.url()}`);
  });
  const chooseTheme = async name => {
    await page.getByRole("combobox", {name: "Theme"}).click();
    await page.getByRole("option", {name, exact: true}).click();
  };
  await page.emulateMedia({colorScheme: "light"});
  await page.goto(`${base}/ui/overview`);
  await page.locator("html:not(.dark) nav").waitFor();
  assert.equal(await page.getByRole("button", {name: "Reader access"}).count(), 0);
  await page.emulateMedia({colorScheme: "dark"});
  await page.locator("html.dark").waitFor();
  await page.goto(`${base}/ui/overview?theme=dark`);
  await chooseTheme("Light");
  await page.waitForURL(/\/ui\/overview$/);
  await page.goto(`${base}/ui/overview?theme=dark`);
  await page.locator("html.dark").waitFor();
  assert.equal(await page.evaluate(() => localStorage.getItem("theme")), "light");
  await page.goto(`${base}/ui/events`);
  await page.locator("html:not(.dark) nav").waitFor();
  await chooseTheme("System");
  await page.locator("html.dark").waitFor();
  await page.emulateMedia({colorScheme: "light"});
  await page.locator("html:not(.dark)").waitFor();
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
  const calendar = page.getByRole("dialog", {name: "Open calendar"});
  const openCalendar = page.getByRole("button", {name: "Open calendar"}).first();
  await page.getByLabel("From (America/New_York)").fill("2024-03-01 09:15:30");
  await openCalendar.click();
  await calendar.getByRole("button", {name: "Previous month"}).click();
  await calendar.getByRole("button", {name: "2024-02-29"}).click();
  await calendar.getByRole("combobox", {name: "Seconds"}).click();
  await page.getByRole("option", {name: "42", exact: true}).click();
  await calendar.getByRole("button", {name: "Apply"}).click();
  assert.equal(await page.locator('[name="from"]').inputValue(), "2024-02-29T14:15:42.000Z");
  await openCalendar.click();
  await page.keyboard.press("Escape");
  await calendar.waitFor({state: "hidden"});
  await page.getByLabel("From (America/New_York)").fill("2026-03-08T02:30");
  await page.getByRole("alert").filter({hasText: "ambiguous"}).waitFor();
  await page.getByLabel("From (America/New_York)").fill("2026-11-01T01:30");
  assert.equal(await page.locator('[name="from"]').inputValue(), "");
  const from = new Date(Date.now() - 3600000);
  const localFrom = await page.evaluate(iso => {
    const date = new Date(iso);
    return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 19);
  }, from.toISOString());
  await page.getByLabel("From (America/New_York)").fill(localFrom);
  const originalFrom = await page.locator('[name="from"]').inputValue();
  assert.equal(originalFrom.slice(0, 19), from.toISOString().slice(0, 19));
  const zonePicker = page.getByRole("combobox", {name: "Time zone", exact: true});
  const zoneBox = await zonePicker.boundingBox();
  await choose("Time zone", "UTC");
  assert.deepEqual(await zonePicker.boundingBox(), zoneBox);
  assert.equal(await zonePicker.evaluate(el => el.matches(':focus-visible')), false);
  assert.equal(await page.locator('[name="from"]').inputValue(), originalFrom);
  await page.getByLabel("To (UTC)").fill(new Date(Date.now() + 60000).toISOString().slice(0, 19));
  await page.getByLabel(/Exact labels/).fill("alertname=SyntheticBurst\nseverity=critical");
  await page.getByRole("button", { name: "Run simulation" }).click();
  await page.getByText("Step 0 of 1").waitFor();
  await page.getByRole("button", { name: "Next step" }).click();
  await page.getByText("Step 1 of 1").waitFor();
  await page.getByRole("link", { name: "Compare rules on this window" }).click();
  await page.getByRole("heading", { name: "Rule comparison" }).waitFor();
  await page.getByRole("button", {name: "CEL rules", pressed: true}).waitFor();
  const editor = page.getByLabel("Candidate YAML", {exact: true});
  await editor.focus();
  await page.keyboard.insertText("# local draft\n");
  async function choose(label, option) {
    await page.getByRole("combobox", {name: label, exact: true}).click();
    await page.getByRole("option", {name: option, exact: true}).click();
  }
  const language = page.getByRole("combobox", {name: "Language", exact: true});
  const trigger = await language.boundingBox();
  await language.click();
  const menu = await page.getByRole("listbox", {name: "Language"}).boundingBox();
  assert.ok(menu.y >= trigger.y + trigger.height);
  await page.getByRole("option", {name: "Русский"}).click();
  await page.getByRole("heading", {name: "Сравнение правил", exact: true}).waitFor();
  assert.ok((await page.getByLabel("YAML нового набора", {exact: true}).textContent()).includes("# local draft"));
  await page.getByRole("combobox", {name: "Язык", exact: true}).click();
  await page.getByRole("option", {name: "Русский"}).waitFor();
  await page.keyboard.press("Home");
  await page.locator('[role="option"]:focus').filter({hasText: "English"}).waitFor();
  await page.keyboard.press("Enter");
  await page.locator('[role="combobox"][aria-label="Language"]:focus-visible').waitFor();
  await editor.focus();
  await page.keyboard.press("ControlOrMeta+z");
  assert.ok(!(await editor.textContent()).includes("# local draft"));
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
  const policiesURL = `${base}/api/v1/policies`;
  const click = name => page.getByRole("button", {name, exact: true}).click();
  const snapshot = page.waitForResponse(policiesURL);
  await click("Routing");
  const policies = await (await snapshot).json();
  const results = page.getByRole("region", {name: "Policy comparison results"});
  const candidateEditor = editor.filter({visible: true});
  async function comparePolicy(kind, candidate) {
    const baseline = policies[kind];
    assert.notEqual(candidate, baseline);
    const download = page.waitForEvent("download");
    await click("Download Candidate YAML");
    assert.equal(await readFile(await (await download).path(), "utf8"), baseline);
    const chooser = page.waitForEvent("filechooser");
    await click("Open Candidate YAML");
    await (await chooser).setFiles({name: "candidate.yaml", mimeType: "application/yaml", buffer: Buffer.from(candidate)});
    await page.getByRole("button", {name: "Reset candidate", disabled: false}).waitFor();
    const response = page.waitForResponse(`${base}/api/v1/${kind}/compare?*`);
    await click("Compare policies");
    const comparison = await response;
    assert.equal(comparison.status(), 200);
    assert.deepEqual(comparison.request().postDataJSON(), {baseline, candidate});
    const params = new URL(comparison.url()).searchParams;
    assert.deepEqual([...params.keys()].sort(), kind === "routing" ? ["from", "to"] : ["at"]);
    await results.locator("li").filter({hasText: kind === "routing" ? "backup" : "by-alert"}).first().waitFor();
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${kind} comparison`);
    return comparison.json();
  }
  await page.getByLabel("To (UTC)").filter({visible: true}).fill(new Date(Date.now() + 60000).toISOString().slice(0, 19));
  const routes = await comparePolicy("routing", policies.routing.replace("oncall", "backup"));
  assert.ok(routes.candidate.decisions.some(d => d.receiver === "backup"));
  await click("Correlation");
  const groups = await comparePolicy("correlation", policies.correlation.replace('status == "firing"', "false"));
  assert.equal(groups.baseline.groups.length, 21);
  assert.equal(groups.candidate.groups.length, 0);
  await click("CEL rules");
  await page.getByText("1 of 1 rows changed").waitFor();
  assert.equal(await page.getByLabel(/Exact labels/).inputValue(), "alertname=SyntheticBurst\nseverity=critical");
  await click("Routing");
  assert.match(await candidateEditor.textContent(), /backup/);
  await click("Reset candidate");
  await results.waitFor({state: "hidden"});
  assert.match(await candidateEditor.textContent(), /oncall/);
  await click("Compare policies");
  await results.getByText("No changes.", {exact: true}).waitFor();
  const delayedRoute = page.waitForEvent("filechooser");
  await click("Open Candidate YAML");
  await (await delayedRoute).setFiles({name: "delay.yaml", mimeType: "application/yaml",
    buffer: Buffer.from(policies.routing.replace("group_wait: 0s", "group_wait: 5s"))});
  await results.waitFor({state: "hidden"});
  await click("Compare policies");
  await results.getByText(/Time shift: \+5 s/).first().waitFor();
  assert.equal(await results.getByRole("heading", {name: /Receivers/}).count(), 0);
  await page.goto(`${base}/ui/overview`);
  await page.route(policiesURL, route => route.fulfill({json: {routing: "", correlation: ""}}), {times: 1});
  await page.goto(`${base}/ui/rules`);
  await page.getByRole("button", {name: "Routing", pressed: true}).waitFor();
  await page.getByText("No active policy. Showing an example.").waitFor();
  assert.match(await candidateEditor.textContent(), /RoutingPolicy/);
  await click("Correlation");
  assert.match(await candidateEditor.textContent(), /CorrelationPolicy/);
  async function openPolicy(name) {
    const response = page.waitForResponse(policiesURL);
    await page.getByRole("link", {name, exact: true}).click();
    const data = await (await response).json();
    const source = page.locator("details").filter({hasText: "View YAML"});
    await source.locator("summary").click();
    assert.equal(await source.locator("pre").textContent(), data[name.toLowerCase()]);
    assert.equal(await page.locator(".cm-editor").count(), 0);
    await source.locator("summary").click();
    return data;
  }
  const liveResponse = page.waitForResponse(r => r.url().endsWith("/api/v1/correlation"));
  const {correlation} = await openPolicy("Correlation");
  await page.getByText("instances = count_distinct(instance)").waitFor();
  const evaluation = await liveResponse;
  assert.equal(evaluation.request().postDataJSON().document, correlation);
  const live = await evaluation.json();
  assert.equal(live.groups.length, 21);
  await page.getByRole("button", { name: /by-alert/ }).first().click();
  await page.getByText(/Group ID:/).waitFor();
  const related = page.getByRole("link", {name: /Open incident ·/}).first();
  await related.waitFor({timeout: 22000});
  const relatedID = (await related.getAttribute("href")).split("/").at(-1);
  const relatedHistory = await (await fetch(`${base}/api/v1/incidents/${relatedID}`)).json();
  assert.equal(relatedHistory.data[0].incident.groupId, await page.getByText(/^Group ID:/).locator("code").textContent());
  await page.getByRole("button", { name: "Freeze for replay" }).click();
  const frozenResponse = page.waitForResponse(r => r.url().includes("/api/v1/correlation?at="));
  await click("Run correlation");
  assert.deepEqual(await (await frozenResponse).json(), live);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "correlation");
  await page.getByRole("link", {name: "Edit and compare"}).click();
  await page.getByRole("button", {name: "Correlation", pressed: true}).waitFor();
  await page.getByText("Source: active policy", {exact: true}).waitFor();
  assert.match(await candidateEditor.textContent(), /by-alert/);
  await page.getByRole("link", { name: "Incidents", exact: true }).click();
  await page.getByText("Native delivery: Test", {exact: true}).waitFor();
  await choose("Auto-refresh", "15s");
  await page.getByRole("button", {name: "Load more incidents"}).click({timeout: 20000});
  await page.getByRole("button", { name: /by-alert/ }).nth(20).click();
  await choose("Auto-refresh", "Off");
  await page.getByText(/Evidence \(1\)/).first().waitFor();
  await page.getByRole("link", {name: /timeline/}).first().waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "incidents");
  const incidentID = await page.getByText(/^Incident ID:/).locator("code").innerText();
  const incidentURL = `${base}/ui/incidents/${encodeURIComponent(incidentID)}`;
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"], {origin: new URL(base).origin});
  await page.getByRole("button", {name: "Copy link"}).click();
  await page.getByText("Link copied", {exact: true}).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), incidentURL);
  await page.getByRole("link", {name: "Open incident"}).click();
  await page.waitForURL(incidentURL);
  await page.reload();
  await page.getByText(incidentID, {exact: true}).waitFor();
  await page.getByRole("heading", {name: "Decision history"}).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "incident detail");
  await page.getByRole("link", {name: "Back to incidents"}).click();
  await page.waitForURL(`${base}/ui/incidents`);
  await page.getByRole("button", {name: "Load more incidents"}).waitFor();
  const {routing} = await openPolicy("Routing");
  await page.getByRole("heading", {name: "critical", exact: true}).waitFor();
  await page.getByText("duty-lead", {exact: true}).waitFor();
  await page.getByLabel("To (UTC)").fill(new Date(Date.now() + 60000).toISOString().slice(0, 19));
  const trace = page.waitForRequest(`${base}/api/v1/routing/trace?*`);
  await page.getByRole("button", { name: "Trace routes" }).click();
  assert.equal((await trace).postDataJSON().document, routing);
  await choose("Route", "critical");
  await page.getByRole("button", { name: /Planned notifications \(1\)/ }).click();
  await page.getByRole("button", { name: /open critical/ }).click();
  await page.getByRole("link", { name: /SyntheticBurst/ }).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "routing");
  await page.route(policiesURL, route => route.fulfill({json: {correlation, routing: ""}}), {times: 1});
  await click("Refresh policy");
  await page.getByText("No active policy on this instance.").waitFor();
  await page.getByRole("button", {name: /Planned notifications/}).waitFor({state: "detached"});
  assert.equal(await page.getByRole("button", {name: "Trace routes"}).count(), 0);
  await click("Refresh policy");
  await page.getByRole("link", {name: "Edit and compare"}).click();
  await page.getByRole("button", {name: "Routing", pressed: true}).waitFor();
  await page.getByText("Source: active policy", {exact: true}).waitFor();
  await page.getByRole("link", { name: "Notifications", exact: true }).click();
  await page.getByText("Native delivery: Test", {exact: true}).waitFor();
  const delivered = page.waitForResponse(r => r.url().includes("/api/v1/notifications?") && r.url().includes("status=delivered"));
  await choose("Status", "Delivered");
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
  await click("New silence");
  await choose("Operator 1", "=~");
  await choose("Operator 1", "=");
  await page.getByLabel("Value 1").fill("SyntheticBurst");
  await page.getByLabel("Comment", {exact: true}).fill("Synthetic maintenance");
  await click("Create silence");
  await page.getByText(/1 muted/).waitFor();
  await page.getByRole("link", { name: "Alerts", exact: true }).click();
  await choose("Suppression", "Muted");
  await page.locator("tbody tr").filter({hasText: "SyntheticBurst"}).waitFor();
  assert.equal(await page.locator("tbody tr").count(), 1);
  await choose("Status", "Firing");
  await choose("Suppression", "Not muted");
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
  await page.goto(`${base}/ui/system`);
  await page.getByText("Silence created", {exact: true}).waitFor();
  await page.getByText("Silence expired", {exact: true}).waitFor();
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
  await language.click();
  await page.getByRole("option", {name: "Русский"}).click();
  await page.getByText(/Сервис недоступен \(503\)/).waitFor();
  await page.route(policiesURL, route => route.fulfill({status: 503, body: "Unavailable"}));
  await page.goto(`${base}/ui/correlation`);
  await page.getByRole("alert").filter({hasText: "Не удалось загрузить действующую политику"}).waitFor();
  assert.equal(await page.locator(".cm-editor").count(), 0);
  await click("Обновить политику");
  await page.getByRole("alert").filter({hasText: "Сервис недоступен (503)"}).waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "policy controls");
  await page.goto(`${base}/ui/events`);
  await page.getByRole("heading", {name: "События", exact: true}).waitFor();
  assert.equal(await page.locator("html").getAttribute("lang"), "ru");
  await page.keyboard.press("Control+k");
  await page.getByRole("combobox", {name: "Поиск по разделам и алертам"}).fill("Сравнение");
  await page.getByRole("option", {name: "Сравнение правил", exact: true}).waitFor();
  await page.keyboard.press("Escape");
  const russian = await browser.newPage({locale: "ru-RU"});
  await russian.route(`${base}/api/v1/incidents/${encodeURIComponent(incidentID)}?*`, async route => {
    const history = await (await route.fetch()).json();
    history.data[0].incident.state = "resolved";
    await route.fulfill({json: history});
  });
  await russian.goto(incidentURL);
  await russian.getByText("Последний снимок, соответствующий правилу").waitFor();
  await russian.getByRole("button", {name: "Скопировать ссылку"}).waitFor();
  await russian.getByRole("link", {name: "К списку инцидентов"}).click();
  await russian.waitForURL(`${base}/ui/incidents`);
  await russian.goto(`${base}/ui/overview`);
  await russian.getByRole("link", {name: "Обзор", exact: true}).waitFor();
  await russian.getByRole("combobox", {name: "Язык", exact: true}).click();
  await russian.getByRole("option", {name: "English", exact: true}).click();
  await russian.reload();
  await russian.getByRole("heading", {name: "Overview", exact: true}).waitFor();
  await russian.close();
  console.log("Embedded UI: EN/RU, overview, search, alerts, deep link, timeline, replay, rules, import, diff, correlation, incidents, routing, events, sources and system OK");
} finally {
  proxy?.close();
  if (server?.exitCode === null && server.kill()) await once(server, "exit");
  await browser?.close();
  await rm(root, { recursive: true, force: true });
}
