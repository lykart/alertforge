import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { accessSync, constants, mkdtempSync, writeFileSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { setTimeout as sleep } from 'node:timers/promises';

const require = createRequire(import.meta.url);
const { chromium } = require(require.resolve('playwright', {
  paths: [import.meta.dirname, join(import.meta.dirname, '../ui')],
}));

const docker = (...args) => execFileSync('docker', args, { encoding: 'utf8' }).trim();
const endpoint = process.env.DOCKER_HOST || docker('context', 'inspect', '--format', '{{.Endpoints.docker.Host}}');
if (!endpoint.startsWith('unix://')) throw Error('Local Docker required');
const socket = createServer().listen(0, '127.0.0.1');
await once(socket, 'listening');
const port = socket.address().port;
socket.close();
const binary = fileURLToPath(new URL('../../bin/alertforge', import.meta.url));
accessSync(binary, constants.X_OK);
const root = mkdtempSync(join(tmpdir(), 'af-grafana-'));
let af, container, browser;

function cleanup() {
  if (af?.pid && af.exitCode === null) af.kill();
  try {
    if (container) docker('rm', '-fv', container);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
}
process.once('exit', cleanup);
process.once('SIGINT', () => process.exit(130));
process.once('SIGTERM', () => process.exit(143));

async function ready(base, path) {
  for (let i = 0; i < 120; i++) {
    if (af.exitCode !== null) throw Error('AlertForge stopped');
    const r = await fetch(base + path, { signal: AbortSignal.timeout(1000) }).catch(() => null);
    if (r?.ok) return r;
    await sleep(250);
  }
  throw Error(`Timeout: ${path}`);
}

try {
  writeFileSync(join(root, 'routes.yaml'), `apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
alertmanager_route:
  receiver: fallback
  group_by: [job]
  routes:
  - matchers: ['job="exercise"']
    receiver: sink
    labels: {channel: '{{ .GroupLabels.alertname | toLower }}'}
    group_by: [alertname]
    group_wait: 0s
    group_interval: 1s
`);
  writeFileSync(join(root, 'config.yaml'), `apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {listen: "127.0.0.1:${port}"}
storage:
  state: {driver: sqlite, path: state.db}
auth:
  default: {type: none}
  silences: {type: none}
notifications:
  mode: shadow
  policy_file: routes.yaml
`);
  writeFileSync(join(root, 'ds.yaml'), `apiVersion: 1
datasources:
  - name: Synthetic
    uid: synthetic-am
    type: alertmanager
    access: proxy
    url: http://host.docker.internal:${port}
    jsonData:
      implementation: prometheus
      handleGrafanaManagedAlerts: false
`);
  af = spawn(binary, ['serve', '--config', 'config.yaml'], { cwd: root, stdio: ['ignore', 'ignore', 'inherit'] });
  await once(af, 'spawn');
  const local = `http://127.0.0.1:${port}`;
  await ready(local, '/readyz');
  container = docker('run', '-d', '--rm', '-p', '127.0.0.1::3000',
    '-v', `${root}/ds.yaml:/etc/grafana/provisioning/datasources/test.yaml:ro`,
    '-e', 'GF_AUTH_ANONYMOUS_ENABLED=true', '-e', 'GF_AUTH_ANONYMOUS_ORG_ROLE=Admin',
    '-e', 'GF_ANALYTICS_REPORTING_ENABLED=false', '-e', 'GF_ANALYTICS_CHECK_FOR_UPDATES=false',
    '-e', 'GF_ANALYTICS_CHECK_FOR_PLUGIN_UPDATES=false', '-e', 'GF_PLUGINS_PREINSTALL_DISABLED=true',
    'grafana/grafana:13.4.1');
  const base = `http://${docker('port', container, '3000/tcp')}`;
  const health = await (await ready(base, '/api/health')).json();
  assert.equal(health.version, '13.4.1');
  console.log('Grafana', health.version);
  const labels = { alertname: 'SyntheticHighLoad', job: 'exercise' };
  const seed = await fetch(local + '/api/v2/alerts', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify([{ labels, endsAt: new Date(Date.now() + 3600000) }]),
  });
  if (!seed.ok) throw Error(`Seed: ${seed.status}`);
  browser = await chromium.launch({ handleSIGINT: false, handleSIGTERM: false });
  const page = await browser.newPage({ baseURL: base });
  await page.route('**/api/gnet/**', route => route.abort());
  page.setDefaultTimeout(8000);
  const am = '/api/alertmanager/synthetic-am/api/v2';
  const proxy = '/api/datasources/proxy/uid/synthetic-am/api/v2';
  page.on('response', r => {
    if (r.url().startsWith(base + am) || r.url().startsWith(base + '/api/datasources/proxy/'))
      console.log('UI', r.request().method(), r.url().slice(base.length), r.status());
  });
  async function check(name, fn) {
    try {
      const result = await fn();
      console.log('PASS', name);
      return result;
    } catch (error) {
      console.error('FAIL', name, error.message);
      process.exitCode = 1;
    }
  }
  async function api(path, method = 'GET', data) {
    const r = await page.request.fetch(path, { method, data });
    console.log(method, path, r.status());
    if (!r.ok()) throw Error(`${r.status()} ${(await r.text()).slice(0, 180)}`);
    if (method !== 'DELETE') return r.json();
  }
  const ds = await api('/api/datasources/uid/synthetic-am');
  assert.equal(ds.type, 'alertmanager');
  assert.equal(ds.jsonData.implementation, 'prometheus');
  assert.equal(ds.url, `http://host.docker.internal:${port}`);
  const matches = a => a.labels.alertname === labels.alertname && a.receivers.some(r => r.name === 'sink');
  await check('receivers', async () => assert.ok((await api(proxy + '/receivers')).some(r => r.name === 'sink')));
  for (const prefix of [proxy, am]) {
    await check('active alert', async () => {
      const alerts = await api(prefix + '/alerts');
      assert.ok(alerts.some(a => matches(a) && a.status.state === 'active' && a.fingerprint));
    });
    await check('group', async () => {
      const groups = await api(prefix + '/alerts/groups');
      assert.ok(groups.some(g => g.receiver.name === 'sink' && g.alerts.some(matches)));
      if (prefix === proxy) {
        assert.equal(groups.find(g => g.receiver.name === 'sink').routeLabels.channel, labels.alertname.toLowerCase());
      }
    });
    await check('status', async () => {
      const status = await api(prefix + '/status');
      if (prefix === proxy) {
        assert.ok(status.config.original.includes('sink'));
      } else {
        assert.equal(status.config.route.receiver, 'fallback');
        assert.equal(status.config.route.routes[0].receiver, 'sink');
        assert.deepEqual(status.config.route.routes[0].group_by, ['alertname']);
        assert.ok(status.config.receivers.some(r => r.name === 'sink'));
      }
    });
    await check('initial silences', async () => assert.deepEqual(await api(prefix + '/silences'), []));
  }
  const response = (path, method = 'GET') => page.waitForResponse(r =>
    new URL(r.url()).pathname === path && r.request().method() === method);
  const open = path => page.goto(`/alerting/${path}?alertmanager=Synthetic`, { waitUntil: 'domcontentloaded' });
  await check('datasource Test', async () => {
    await page.goto('/connections/datasources/edit/synthetic-am', { waitUntil: 'domcontentloaded' });
    const [r] = await Promise.all([response(proxy + '/status'), page.getByRole('button', { name: 'Test', exact: true }).click()]);
    if (!r.ok()) throw Error(`HTTP ${r.status()}`);
    await page.getByText('Health check passed.', { exact: false }).first().waitFor();
  });
  for (const [view, route, text] of [
    ['groups', '/alerts/groups', labels.alertname],
    ['notifications', '/status', 'sink'],
    ['silences', '/silences'],
  ]) {
    await check(view, async () => {
      const [r] = await Promise.all([response(am + route), open(view)]);
      if (!r.ok()) throw Error(`HTTP ${r.status()}`);
      if (text) await page.getByText(text, { exact: false }).first().waitFor();
    });
  }
  const id = await check('create silence in Grafana', async () => {
    await open('silence/new');
    await page.fill('#matcher-0-label', 'alertname');
    await check('affected alert preview', async () => {
      const [r] = await Promise.all([
        response(am + '/alerts'),
        page.fill('#matcher-0-value', labels.alertname).then(() => page.locator('#matcher-0-value').blur()),
      ]);
      assert.ok((await r.json()).some(matches));
    });
    await page.fill('#comment', 'Synthetic maintenance');
    await page.fill('[name=createdBy]', 'exercise');
    const [r] = await Promise.all([response(am + '/silences', 'POST'),
      page.getByRole('button', { name: 'Save silence' }).click()]);
    if (!r.ok()) throw Error(`${r.status()} ${await r.text()}`);
    const { silenceID } = await r.json();
    assert.ok(silenceID);
    return silenceID;
  });
  if (id) {
    const path = `/silence/${encodeURIComponent(id)}`;
    await check('silenced alert', async () => {
      const alerts = await api(am + '/alerts?silenced=true&active=false&inhibited=false');
      assert.ok(alerts.some(a => matches(a) && a.status.silencedBy.includes(id)));
    });
    await check('edit silence', async () => {
      const s = await api(am + path);
      assert.equal(s.status.state, 'active');
      const { matchers, startsAt, endsAt, createdBy } = s;
      const comment = 'Updated maintenance';
      const result = await api(am + '/silences', 'POST', { id, matchers, startsAt, endsAt, createdBy, comment });
      assert.equal(result.silenceID, id);
      assert.ok((await api(proxy + '/silences')).some(row => row.id === id && row.comment === comment));
    });
    await check('expire silence', async () => {
      await api(am + path, 'DELETE');
      assert.equal((await api(proxy + path)).status.state, 'expired');
      assert.ok((await api(am + '/alerts')).some(a => matches(a) && a.status.state === 'active'));
    });
  } else {
    console.log('SKIP edit and expiry: no silence ID');
    const missing = '/silence/00000000-0000-4000-8000-000000000001';
    for (const method of ['GET', 'DELETE']) {
      const r = await page.request.fetch(proxy + missing, { method });
      console.log('Missing ID probe:', method, missing, r.status(), (await r.text()).trim());
    }
  }
} finally {
  await browser?.close();
  if (af?.pid && af.exitCode === null && af.kill()) await once(af, 'exit');
  process.off('exit', cleanup);
  cleanup();
}
