import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { randomBytes, randomUUID, X509Certificate, createHash } from "node:crypto";
import { once } from "node:events";
import { chmod, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { request } from "node:http";
import { createServer } from "node:https";
import { createServer as listener } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";

const image = "quay.io/keycloak/keycloak:26.4.7";
const root = await mkdtemp(join(tmpdir(), "alertforge-oidc-"));
const kc = `af-keycloak-${randomUUID()}`;
const af = `${kc}-app`;
const docker = (...args) => execFileSync("docker", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
const random = () => randomBytes(32).toString("hex");
const clientSecret = random(), serviceToken = random();
const accounts = ["viewer", "operator", "reviewer", "outsider"].map(username => ({
  username, id: randomUUID(), enabled: true, groups: [`/${username}`],
  firstName: "Synthetic", lastName: username, email: `${username}@example.test`, emailVerified: true,
  credentials: [{ type: "password", value: random(), temporary: false }],
}));
const file = name => join(root, name);
const mount = name => ["-v", `${file(name)}:/test/${name}:ro`];
let proxy, browser, upstream, step = "setup";

async function ready(client, name, url) {
  for (let i = 0; i < 180; i++) {
    if (i % 5 === 0 && docker("inspect", "-f", "{{.State.Running}}", name) !== "true") {
      const log = execFileSync("docker", ["logs", name], { stdio: ["ignore", "pipe", "ignore"] }).toString();
      console.error("Container stopped:", log.match(/ERROR: [a-zA-Z ]+/g)?.slice(-3));
      throw new Error("container stopped");
    }
    try {
      const response = await client.get(url, { timeout: 1500 });
      if (response.ok()) return;
    } catch { /* The container is still starting. */ }
    await delay(500);
  }
  throw new Error("readiness timeout");
}

try {
  execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
    "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost,IP:127.0.0.1",
    "-keyout", file("key.pem"), "-out", file("cert.pem")], { stdio: "ignore" });
  await chmod(file("key.pem"), 0o644);
  const cert = await readFile(file("cert.pem"));
  const pin = createHash("sha256").update(new X509Certificate(cert).publicKey.export({ type: "spki", format: "der" })).digest("base64");
  proxy = createServer({ cert, key: await readFile(file("key.pem")) }, (req, res) => {
    const target = request({ host: "127.0.0.1", port: upstream, path: req.url, method: req.method,
      headers: req.headers }, response => {
      res.writeHead(response.statusCode, response.headers);
      response.pipe(res);
    });
    target.on("error", () => res.writeHead(502).end());
    req.pipe(target);
  }).listen(0, "127.0.0.1");
  await once(proxy, "listening");
  const base = `https://127.0.0.1:${proxy.address().port}/monitor`;
  const socket = listener().listen(0, "127.0.0.1");
  await once(socket, "listening");
  const port = socket.address().port;
  await new Promise(resolve => socket.close(resolve));
  const origin = `https://localhost:${port}`;
  const issuer = `${origin}/realms/synthetic`;
  const callback = `${base}/auth/callback`;
  const realm = {
    realm: "synthetic", enabled: true, accessTokenLifespan: 30,
    users: accounts, groups: accounts.map(a => ({ name: a.username })),
    clientScopes: [{ name: "groups", protocol: "openid-connect", protocolMappers: [{
      name: "groups", protocol: "openid-connect", protocolMapper: "oidc-group-membership-mapper",
      config: { "full.path": "false", "claim.name": "groups", "id.token.claim": "true" },
    }] }],
    clients: [{ clientId: "alertforge", enabled: true, protocol: "openid-connect",
      publicClient: false, secret: clientSecret, standardFlowEnabled: true,
      attributes: { "pkce.code.challenge.method": "S256" },
      redirectUris: [callback], optionalClientScopes: ["groups"] }],
  };
  await writeFile(file("realm.json"), JSON.stringify(realm));
  await writeFile(file("client"), clientSecret);
  await writeFile(file("sender"), serviceToken);
  await writeFile(file("config.yaml"), `apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {listen: "0.0.0.0:9093", route_prefix: /monitor}
storage:
  state: {driver: sqlite, path: /data/state.db}
oidc:
  issuer: ${issuer}
  client_id: alertforge
  client_secret_file: /test/client
  redirect_url: ${callback}
  session_ttl: 1m
roles:
  - {name: readers, groups: [viewer, operator, reviewer]}
  - {name: operators, groups: [operator]}
  - {name: reviewers, subjects: ["oidc:${accounts[2].id}"]}
auth:
  ui: {type: oidc, roles: [readers]}
  api: {type: oidc, roles: [readers]}
  audit: {type: oidc, roles: [reviewers]}
  silences: {type: oidc, roles: [operators]}
  probes: {type: none}
  ingest: {type: bearer, sources: [{id: synthetic, token_file: /test/sender}]}
`);
  step = "Keycloak discovery";
  docker("run", "-d", "--name", kc, "-p", `127.0.0.1:${port}:${port}`, "-p", "127.0.0.1::9093",
    ...mount("cert.pem"), ...mount("key.pem"), "-v", `${file("realm.json")}:/opt/keycloak/data/import/synthetic-realm.json:ro`,
    image, "start-dev", "--import-realm", `--hostname=${origin}`, `--https-port=${port}`,
    "--https-certificate-file=/test/cert.pem", "--https-certificate-key-file=/test/key.pem");
  upstream = Number(docker("port", kc, "9093/tcp").split(":").at(-1));
  browser = await chromium.launch({ args: [`--ignore-certificate-errors-spki-list=${pin}`] });
  const health = await browser.newContext({ ignoreHTTPSErrors: true });
  await ready(health.request, kc, `${issuer}/.well-known/openid-configuration`);
  step = "AlertForge discovery";
  docker("run", "-d", "--name", af, "--network", `container:${kc}`, "-e", "SSL_CERT_FILE=/test/cert.pem",
    ...mount("cert.pem"), ...mount("config.yaml"), ...mount("client"), ...mount("sender"),
    "alertforge:oidc-test", "serve", "--config", "/test/config.yaml");
  await ready(health.request, af, `${base}/readyz`);
  const alerts = `${base}/api/v2/alerts`, audit = `${base}/api/v1/audit`, silences = `${base}/api/v1/silences`;
  const data = [{ labels: { alertname: "SyntheticLoad" } }];
  const headers = { Authorization: `Bearer ${serviceToken}` };
  step = "anonymous and service policies";
  assert.equal((await health.request.get(alerts)).status(), 401);
  assert.equal((await health.request.post(alerts, { data, headers })).status(), 204);
  assert.equal((await health.request.get(alerts, { headers })).status(), 401);

  async function login(account) {
    step = `${account.username} redirect`;
    const context = await browser.newContext({ locale: "en-US" });
    const page = await context.newPage();
    page.setDefaultTimeout(10000);
    await page.goto(`${base}/ui/`);
    const url = new URL(page.url());
    assert.ok(url.origin === origin && url.searchParams.get("code_challenge_method") === "S256");
    assert.ok(["state", "nonce", "code_challenge"].every(key => url.searchParams.get(key)));
    await page.locator("#username").fill(account.username);
    await page.locator("#password").fill(account.credentials[0].value);
    step = `${account.username} callback`;
    const response = page.waitForResponse(r => r.request().isNavigationRequest() &&
      (r.url() === `${base}/ui/overview` || r.status() >= 400 || (r.url().startsWith(origin) && r.status() === 200)));
    await page.locator("#kc-login").click();
    const result = await response;
    step += ` (${new URL(result.url()).pathname}, HTTP ${result.status()})`;
    assert.ok(result.url() === `${base}/ui/overview`);
    assert.equal(result.status(), account.username === "outsider" ? 403 : 200);
    const cookies = await context.cookies(base);
    const session = cookies.find(c => c.name === "__Host-alertforge-session");
    assert.ok(session?.secure && session.httpOnly && session.sameSite === "Lax" && session.path === "/");
    assert.ok(!cookies.some(c => c.name === "__Host-alertforge-login"));
    return { page, context, session };
  }

  const write = { "X-AlertForge-Write": "1" };
  const silence = { matchers: [{ name: "alertname", op: "=", value: "SyntheticLoad" }],
    startsAt: new Date().toISOString(), endsAt: new Date(Date.now() + 3600000).toISOString(), comment: "synthetic" };
  async function api(page, url, status, body, headers = {}) {
    const result = await page.evaluate(async ({ url, body, headers }) => {
      const response = await fetch(url, { method: body ? "POST" : "GET",
        headers: { "Content-Type": "application/json", ...headers }, body: JSON.stringify(body) });
      return { status: response.status, text: await response.text() };
    }, { url, body, headers });
    assert.equal(result.status, status);
    return status === 200 ? JSON.parse(result.text) : null;
  }
  const viewer = await login(accounts[0]);
  step = "viewer permissions";
  assert.equal((await api(viewer.page, alerts, 200)).length, 1);
  await api(viewer.page, alerts, 401, data);
  await api(viewer.page, silences, 403, silence, write);
  await api(viewer.page, audit, 403);
  const operator = await login(accounts[1]);
  step = "operator writes";
  await api(operator.page, audit, 403);
  await api(operator.page, silences, 403, silence);
  const created = await api(operator.page, silences, 200, silence, write);
  await api(operator.page, `${silences}/${created.id}/expire`, 200, { revision: 1 }, write);
  const reviewer = await login(accounts[2]);
  step = "subject role and audit";
  const records = (await api(reviewer.page, audit, 200)).data;
  assert.equal(records.length, 2);
  assert.ok(records.every(row => row.actor === accounts[1].id && row.resource === created.id));
  const events = (await api(reviewer.page, `${audit}/events`, 200)).data;
  for (const [index, resource] of [[0, "silence.write"], [0, "audit.read"], [1, "audit.read"]]) {
    assert.ok(events.some(row => row.actor === `oidc:${accounts[index].id}` &&
      row.action === "access.denied" && row.resource === resource && row.revision === 0));
  }
  await api(reviewer.page, silences, 403, silence, write);
  const outsider = await login(accounts[3]);
  await api(outsider.page, alerts, 403);
  step = "local logout";
  await api(operator.page, `${base}/auth/logout`, 403, {});
  await operator.page.getByRole("button", { name: "Sign out", exact: true }).click();
  await operator.page.getByRole("link", { name: "Sign in with OIDC" }).waitFor();
  await api(operator.page, alerts, 401);
  console.log("PASS Keycloak: PKCE login, group and subject roles, audit, isolated ingestion, logout");
  step = "session expiry";
  const remaining = viewer.session.expires * 1000 - Date.now();
  assert.ok(remaining > 0 && remaining <= 31000);
  await delay(remaining + 1500);
  await api(viewer.page, alerts, 401);
  step = "restart";
  const fresh = await login(accounts[2]);
  docker("restart", af);
  await ready(health.request, af, `${base}/readyz`);
  await api(fresh.page, audit, 401);
  const again = await login(accounts[2]);
  assert.equal((await api(again.page, audit, 200)).data.length, 2);
  const persisted = (await api(again.page, `${audit}/events`, 200)).data;
  assert.ok(persisted.some(row => row.action === "access.denied" && row.actor === `oidc:${accounts[2].id}`));
  console.log("PASS Keycloak: token expiry, restart invalidation and persistent audit");
} catch (error) {
  console.error(`FAIL ${step}: ${error.name}${error.code === "ERR_ASSERTION" ? ` (line ${error.stack.match(/keycloak\.js:(\d+)/)?.[1]})` : ""}`);
  process.exitCode = 1;
} finally {
  await browser?.close();
  proxy?.close();
  for (const name of [af, kc]) {
    try { docker("rm", "-f", name); } catch { /* Container not created. */ }
  }
  await rm(root, { recursive: true, force: true });
}
