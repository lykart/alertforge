import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { request } from "node:https";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { chromium } from "playwright";

const listener = createServer().listen(0, "127.0.0.1");
await once(listener, "listening");
const address = `127.0.0.1:${listener.address().port}`;
await new Promise(done => listener.close(done));
const origin = `https://${address}`;
const base = `${origin}/monitor`;
const allowed = "https://console.example";
const root = await mkdtemp(join(tmpdir(), "alertforge-web-"));
const file = name => join(root, name);
let server, browser;

function openssl(...args) {
  execFileSync("openssl", args, { cwd: root, stdio: "pipe" });
}

try {
  openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
    "-subj", "/CN=Web Test CA", "-addext", "basicConstraints=critical,CA:TRUE",
    "-keyout", "ca.key", "-out", "ca.pem");
  for (const name of ["server", "client"]) {
    openssl("req", "-new", "-newkey", "rsa:2048", "-nodes", "-subj", `/CN=${name}`,
      "-keyout", `${name}.key`, "-out", `${name}.csr`);
    await writeFile(file(`${name}.ext`), `extendedKeyUsage=${name}Auth\n` +
      (name === "server" ? "subjectAltName=IP:127.0.0.1\n" : ""));
    openssl("x509", "-req", "-in", `${name}.csr`, "-CA", "ca.pem", "-CAkey", "ca.key",
      "-CAcreateserial", "-days", "1", "-extfile", `${name}.ext`, "-out", `${name}.pem`);
  }
  await writeFile(file("alertforge.yaml"), `apiVersion: alertforge.io/v1alpha1
kind: Configuration
server:
  listen: "${address}"
  route_prefix: /monitor
  cors_origin: 'https://console\\.example'
  tls:
    cert_file: server.pem
    key_file: server.key
    client_ca_file: ca.pem
storage:
  state: {driver: sqlite, path: history.db}
auth:
  ui: {type: none}
  api: {type: none}
  silences: {type: none}
  ingest: {type: none, source_id: synthetic-source}
`);
  server = spawn(resolve("bin/alertforge"), ["serve"], { cwd: root });
  await once(server, "spawn");
  const logs = createInterface({ input: server.stderr });
  const [line] = await Promise.race([
    once(logs, "line", { signal: AbortSignal.timeout(10000) }),
    once(server, "exit").then(([code]) => { throw new Error(`Server exited: ${code}`); }),
  ]);
  assert.equal(JSON.parse(line).msg, "listening", line);

  const ca = await readFile(file("ca.pem"));
  const client = { cert: await readFile(file("client.pem")), key: await readFile(file("client.key")) };
  function send(url, options = {}) {
    return new Promise((resolve, reject) => {
      const req = request(url, { ca, ...client, agent: false, signal: AbortSignal.timeout(8000), ...options }, res => {
        let body = "";
        res.setEncoding("utf8");
        res.on("data", chunk => { body += chunk; });
        res.on("error", reject);
        res.on("end", () => resolve({ status: res.statusCode, headers: res.headers, body }));
      });
      req.on("error", reject);
      req.end();
    });
  }

  const alerts = `${base}/api/v2/alerts`;
  const result = await send(alerts, { headers: { Origin: allowed } });
  assert.equal(result.status, 200);
  assert.deepEqual(JSON.parse(result.body), []);
  assert.equal(result.headers["access-control-allow-origin"], allowed);
  await assert.rejects(send(alerts, { cert: undefined, key: undefined }),
    /certificate required|bad certificate|handshake failure|ECONNRESET|socket hang up/i);
  for (const path of ["/-/healthy", "/-/ready"]) {
    for (const method of ["GET", "HEAD"]) {
      assert.equal((await send(base + path, { method })).status, 200, path);
    }
  }
  for (const path of ["/auth/session", "/api/v1/alerts", "/api/v2/status"]) {
    const response = await send(base + path);
    assert.equal(response.status, 200, path);
    JSON.parse(response.body);
  }
  for (const path of ["/ui/overview", "/api/v2/alerts", "/monitor/api/v1/missing"]) {
    assert.equal((await send(origin + path)).status, 404, path);
  }

  function preflight(from) {
    return send(alerts, {
      method: "OPTIONS",
      headers: { Origin: from, "Access-Control-Request-Method": "GET" },
    });
  }
  const accepted = await preflight(allowed);
  assert.ok([200, 204].includes(accepted.status), `Preflight: ${accepted.status}`);
  assert.equal(accepted.headers["access-control-allow-origin"], allowed);
  assert.match(accepted.headers["access-control-allow-methods"] ?? "", /(?:^|,)\s*GET\s*(?:,|$)/);
  const denied = await preflight("https://denied.example");
  assert.ok(denied.status < 500, `Denied preflight: ${denied.status}`);
  assert.equal(denied.headers["access-control-allow-origin"], undefined);

  browser = await chromium.launch();
  const page = await browser.newPage({
    locale: "en-US", timezoneId: "UTC", ignoreHTTPSErrors: true,
    clientCertificates: [{ origin, ...client }],
  });
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("response", response => {
    if (response.status() >= 400 || !response.url().startsWith(`${base}/`)) {
      errors.push(`${response.status()} ${response.url()}`);
    }
  });
  await page.goto(`${base}/`);
  await page.waitForURL(`${base}/ui/overview`);
  await page.reload();
  await page.getByRole("button", { name: "1h", exact: true }).waitFor();
  await page.getByRole("link", { name: /Active alerts/ }).click();
  await page.waitForURL(/\/monitor\/ui\/alerts(?:\?|$)/);
  await page.reload();
  await page.getByRole("button", { name: /^Filters/ }).waitFor();
  await page.goto(`${base}/ui/replay`);
  await page.getByRole("button", { name: "Run simulation" }).waitFor();
  assert.deepEqual(errors, []);
  console.log("HTTPS, mTLS, route prefix and CORS passed");
} finally {
  await browser?.close();
  if (server?.pid && server.exitCode === null && server.signalCode === null) {
    server.kill("SIGTERM");
    await once(server, "exit");
  }
  await rm(root, { recursive: true, force: true });
}
