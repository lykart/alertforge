import assert from "node:assert/strict";
import { chromium } from "playwright";

const base = `http://127.0.0.1:${process.env.GRAFANA_PORT || 3300}`;
const browser = await chromium.launch();
try {
  const page = await browser.newPage({ viewport: { width: 1600, height: 2400 } });
  const proxy = `${base}/api/datasources/proxy/uid/alertforge-am/api/v2`;
  for (const resource of ["status", "alerts", "alerts/groups", "receivers", "silences"]) {
    const response = await page.request.get(`${proxy}/${resource}`);
    assert.equal(response.status(), 200, `Alertmanager ${resource}`);
    const data = await response.json();
    if (resource === "status") assert.ok(data.versionInfo.version);
    else assert.ok(Array.isArray(data));
    if (resource === "alerts") assert.ok(data.some(row => row.labels.alertname === "AlertForgeDemo"));
  }
  const series = new Set();
  const tables = new Set();
  page.on("response", async response => {
    if (!response.url().includes("/api/ds/query")) return;
    const queries = response.request().postDataJSON().queries;
    const { results } = await response.json().catch(() => ({}));
    for (const { refId, expr, url } of queries) {
      if (results?.[refId]?.frames?.some(frame => frame.data.values[0]?.length)) {
        if (expr) series.add(expr);
        if (url) tables.add(url.split("?")[0]);
      }
    }
  });
  await page.goto(`${base}/d/alertforge-overview/alertforge-overview`);
  for (const value of ["Online", "AlertForgeDemo", "firing", "vmalert"]) {
    await page.getByText(value, { exact: true }).first().waitFor({ timeout: 65000 });
  }
  if (series.size !== 10 || tables.size !== 2) {
    await page.waitForEvent("requestfinished", {
      predicate: () => series.size === 10 && tables.size === 2,
      timeout: 65000,
    });
  }
  assert.equal(series.size, 10, "Expected data for all ten Prometheus panels");
  assert.equal(tables.size, 2, "Expected data for both Infinity tables");
  console.log("Grafana: ten Prometheus panels and both Infinity tables returned demo data");
} finally {
  await browser.close();
}
