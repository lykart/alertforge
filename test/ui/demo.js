import assert from "node:assert/strict";
import { once } from "node:events";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { extname, resolve } from "node:path";
import { chromium } from "playwright";

const root = resolve("website/dist");
const types = {".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml"};
const unexpected = [];
const server = createServer(async (req, res) => {
  const { pathname } = new URL(req.url, "http://localhost");
  const file = resolve(root, pathname.slice("/alertforge/".length) + (pathname.endsWith("/") ? "index.html" : ""));
  try {
    if (!pathname.startsWith("/alertforge/") || !file.startsWith(root + "/") || req.method !== "GET") throw Error();
    const data = await readFile(file);
    res.writeHead(200, {"Content-Type": types[extname(file)] ?? "application/octet-stream"}).end(data);
  } catch {
    unexpected.push(req.url);
    res.writeHead(404).end();
  }
}).listen(0, "127.0.0.1");
await once(server, "listening");
const origin = `http://127.0.0.1:${server.address().port}`;
const browser = await chromium.launch();
try {
  const page = await browser.newPage({locale: "en-US", viewport: {width: 1440, height: 900}});
  page.setDefaultTimeout(12000);
  page.on("pageerror", error => unexpected.push(error.message));
  page.context().on("request", r => {
    if (!r.url().startsWith(origin + "/alertforge/") || /\/(api|auth)\//.test(r.url())) unexpected.push(r.url());
  });
  const link = name => page.getByRole("link", { name, exact: true }).click();
  const click = name => page.getByRole("button", { name, exact: true }).click();
  await page.goto(`${origin}/alertforge/`);
  await link("Try the demo");
  await page.getByText("HighRequestLatency").first().waitFor();
  await link("Alerts");
  await page.locator("tbody tr a").first().click();
  await page.waitForURL(/#\/alerts\/.+/);
  await link("Correlation");
  await page.getByRole("button", {name: /payments/}).first().click();
  await page.getByRole("link", {name: /Open incident ·/}).first().click();
  await page.getByText("Decision history").waitFor();
  await page.reload();
  await page.getByText("Decision history").waitFor();
  await link("Routing");
  await click("Trace routes");
  await page.getByRole("button", {name: /Planned notifications/}).waitFor();
  await link("Rule comparison");
  const results = page.getByRole("region", {name: "Policy comparison results"});
  for (const [mode, pattern, replacement] of [["Routing", "oncall", "night-shift"], ["Correlation", 'status == "firing"', "false"]]) {
    await click(mode);
    await page.getByText("Source: active policy", {exact: true}).filter({visible: true}).waitFor();
    const download = page.waitForEvent("download");
    await click("Download Candidate YAML");
    const yaml = await readFile(await (await download).path(), "utf8");
    assert.ok(yaml.includes(pattern));
    const chooser = page.waitForEvent("filechooser");
    await click("Open Candidate YAML");
    await (await chooser).setFiles({name: "candidate.yaml", mimeType: "application/yaml", buffer: Buffer.from(yaml.replace(pattern, replacement))});
    await page.getByRole("button", {name: "Reset candidate", disabled: false}).waitFor();
    await click("Compare policies");
    await results.locator("li").filter({hasText: mode === "Routing" ? replacement : "by-service"}).first().waitFor();
  }
  await link("Replay");
  await click("Run simulation");
  await click("Next step");
  await link("Compare rules on this window");
  await click("Compare rules");
  await page.getByText(/of [1-9]\d* rows changed/).waitFor();
  await click("Import Alertmanager");
  await page.getByLabel("Open Alertmanager file").setInputFiles(resolve("test/compat/alertmanager.yml"));
  await click("Preview routes");
  await click("Replace Candidate");
  await click("Validate Candidate");
  await page.getByText("Valid", {exact: true}).waitFor();
  await link("Notifications");
  await page.getByText("Never sent", {exact: true}).first().waitFor();
  await link("Silences");
  await click("New silence");
  await page.getByLabel("Value 1").fill("HighRequestLatency");
  await page.getByLabel("Comment", {exact: true}).fill("Demo maintenance");
  await click("Create silence");
  await page.getByText(/2 muted/).waitFor();
  await click("Edit");
  await page.getByRole("textbox", {name: "Comment"}).fill("Maintenance extended");
  await click("Save changes");
  await page.getByText(/Revision 2 by/).waitFor();
  await click("Expire");
  await click("Expire silence");
  await page.getByText(/Revision 3 by/).waitFor();
  await page.reload();
  await page.getByText("No silences yet.").waitFor();
  await page.setViewportSize({width: 375, height: 844});
  await page.goto(`${origin}/alertforge/ru/`);
  await link("Попробовать демо");
  await page.getByText("Демо · Синтетические данные").waitFor();
  await page.getByText("HighRequestLatency").first().waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  assert.deepEqual(unexpected, []);
  console.log("Static demo: navigation, deep links, WASM comparisons, replay, silences, reset, EN/RU and network isolation OK");
} finally {
  await browser.close();
  server.close();
}
