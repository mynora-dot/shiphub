import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { createHash, createHmac, randomBytes } from 'node:crypto';
import { createServer } from 'node:http';
import { existsSync } from 'node:fs';
import { copyFile, mkdir, mkdtemp, readFile, readdir, rename, stat, writeFile } from 'node:fs/promises';
import { dirname, join, resolve } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { setTimeout as delay } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { gunzipSync } from 'node:zlib';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const executable = join(root, process.platform === 'win32' ? 'shiphub.exe' : 'shiphub');
const work = join(root, '.shiphub-work');
const withBrowser = process.argv.includes('--browser');
const admin = '/admin/api';
const appId = 'smoke-app';
const app = `${admin}/apps/${appId}`;
const publicApp = `/api/v1/apps/${appId}`;
const secret = () => randomBytes(24).toString('hex');
const key = secret();
const username = 'smoke-admin';
const password = secret();
const mcpToken = secret();
const webhookSecret = secret();
const backupPassphrase = secret();

async function waitFor(test, description, timeout = 10000) {
  const deadline = Date.now() + timeout;
  do {
    const result = await test();
    if (result) return result;
    await delay(75);
  } while (Date.now() < deadline);
  throw new Error(`Timed out waiting for ${description}`);
}

async function listen(server) {
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', resolve);
  });
  return server.address().port;
}

async function totpCode(secretText, previousWindow = false) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  const bytes = [];
  let bits = 0;
  let buffer = 0;
  for (const char of secretText) {
    const digit = alphabet.indexOf(char);
    assert(digit >= 0, 'Expected a Base32 enrollment secret');
    buffer = (buffer << 5) | digit;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      bytes.push((buffer >>> bits) & 255);
    }
  }
  const period = 30_000;
  const remaining = period - (Date.now() % period);
  if (previousWindow && remaining < 2500) await delay(remaining + 100);
  const step = Math.floor(Date.now() / period) - Number(previousWindow);
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(step));
  const digest = createHmac('sha1', Buffer.from(bytes)).update(counter).digest();
  const offset = digest.at(-1) & 15;
  return String((digest.readUInt32BE(offset) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}

function sessionCookie(response) {
  const header = response.headers.get('set-cookie');
  assert.match(header, /^shiphub_session=/);
  assert.match(header, /; HttpOnly/);
  assert.match(header, /; SameSite=Strict/);
  return header.split(';')[0];
}

async function stop(child) {
  if (!child.pid || child.exitCode !== null || child.signalCode !== null) return;
  const closed = new Promise((resolve) => child.once('close', resolve));
  child.kill();
  await closed;
}

function verifyArchive(stage, snapshot) {
  const encrypted = join(stage, 'data', 'backups', snapshot.file_name);
  const plain = join(stage, 'restored.tar.gz');
  const result = spawnSync(executable, ['decrypt-backup', encrypted, plain], {
    cwd: root, env: { ...process.env, BACKUP_PASSPHRASE: backupPassphrase }, windowsHide: true, encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stdout || result.stderr || String(result.error));
  return plain;
}

function tarContents(data) {
  const files = new Map();
  for (let offset = 0; offset + 512 <= data.length && data[offset] !== 0;) {
    const header = data.subarray(offset, offset + 512);
    const name = header.subarray(0, 100).toString().replace(/\0.*$/, '');
    const size = Number.parseInt(header.subarray(124, 136).toString().trim(), 8) || 0;
    files.set(name, data.subarray(offset + 512, offset + 512 + size));
    offset += 512 + Math.ceil(size / 512) * 512;
  }
  return files;
}

const stamp = '2026-01-01 00:00:00';
const fixtureDoc = 'ShipHub fixture document with smoke verification and FTS5.';
const releaseFile = Buffer.from('ShipHub synthetic release artifact.');
const sha256 = createHash('sha256').update(releaseFile).digest('hex');
const sha512 = createHash('sha512').update(releaseFile).digest('base64');
const objectKey = `releases/${appId}/windows/fixture.exe`;
const pinnedObject = `store/app_exclusive/${appId}/theme/fixture-theme/1.0.0/package.zip`;

async function seedFixture(stage) {
  for (const key of [objectKey, pinnedObject]) {
    const file = join(stage, 'data', 'cache', ...key.split('/'));
    await mkdir(dirname(file), { recursive: true });
    await writeFile(file, releaseFile);
  }
  const database = new DatabaseSync(join(stage, 'data', 'shiphub.db'));
  try {
    database.exec('PRAGMA busy_timeout=5000; BEGIN IMMEDIATE');
    const release = database.prepare(`INSERT INTO releases (app_id,github_release_id,tag_name,version,published_at)
      VALUES (?,11,'v2.3.0','2.3.0',?)`).run(appId, stamp).lastInsertRowid;
    const addAsset = database.prepare(`INSERT INTO release_assets (release_id,app_id,github_asset_id,file_name,platform,arch,
      file_format,size_bytes,sha256,sha512,signature,github_api_url,object_key,sync_status)
      VALUES (?,?,?,?,?,?,?,?,?,?,?,'',?,'synced')`);
    addAsset.run(release, appId, 100, 'fixture.exe', 'windows', 'x64', 'exe', releaseFile.length, sha256, sha512, 'test-signature', objectKey);
    addAsset.run(release, appId, 101, 'fixture.dmg', 'macos', 'universal', 'dmg', releaseFile.length, sha256, sha512, 'test-signature', '');
    const manifest = { schema_version: 1, id: 'fixture-theme', app_id: appId, scope: 'app_exclusive', category: 'theme',
      name: 'Fixture Theme', version: '1.0.0', description: 'Local smoke fixture', platforms: ['windows'], tags: ['smoke'],
      compatibility: { min_app_version: '1.0.0' }, preview: { icon: 'sparkles', swatches: ['#123456'] }, payload: {},
      artifact: { file: 'package.zip', size_bytes: releaseFile.length, sha256 } };
    database.prepare(`INSERT INTO store_assets (asset_id,app_id,scope,category,name,version,artifact_file,artifact_size_bytes,
      artifact_sha256,source_repo,source_path,source_branch,manifest_json,manifest_updated_at,object_key)
      VALUES (?,?,?,?,?,?,?,?,?,'fixture/assets','assets/smoke-app/theme/fixture-theme','main',?,?,?)`).run(
      manifest.id, appId, manifest.scope, manifest.category, manifest.name, manifest.version, manifest.artifact.file,
      releaseFile.length, sha256, JSON.stringify(manifest), stamp, pinnedObject);
    database.prepare(`INSERT INTO docs_files (project_id,repo,path,title,content,content_hash,commit_sha,line_count,size_bytes,updated_at)
      VALUES (?,'fixture/shiphub','docs/SMOKE.md','Fixture Document',?,?,?,1,?,?)`).run(
      appId, fixtureDoc, createHash('sha256').update(fixtureDoc).digest('hex'), 'fixture123', fixtureDoc.length, stamp);
    database.exec('COMMIT');
    return Number(release);
  } finally { database.close(); }
}

async function main() {
  assert(existsSync(executable), `Build ${executable} before running this test`);
  await mkdir(work, { recursive: true });
  const stage = await mkdtemp(join(work, 'smoke-'));
  const configPath = join(stage, 'apps.yaml');
  await copyFile(join(root, 'configs', 'apps.example.yaml'), configPath);
  const envFile = join(stage, '.env');
  await writeFile(envFile, '# Isolated smoke test. Credentials are supplied by the runner.\n');

  const portHolder = createServer();
  const port = await listen(portHolder);
  await new Promise((resolve) => portHolder.close(resolve));
  const origin = `http://127.0.0.1:${port}`;
  // The executable is real. Prevent sync jobs from reaching external repositories during this fixture run.
  const outbound = createServer((_, response) => response.writeHead(503).end());
  outbound.on('connect', (_, socket) => socket.end('HTTP/1.1 503 Fixture run is offline\r\nContent-Length: 0\r\n\r\n'));
  const proxy = `http://127.0.0.1:${await listen(outbound)}`;
  const child = spawn(executable, [], { cwd: root, windowsHide: true, env: {
    ...process.env, GIN_MODE: 'release', GITHUB_TOKEN: '', HTTPS_PROXY: proxy, HTTP_PROXY: proxy, NO_PROXY: '127.0.0.1',
    SHIPHUB_ENV_FILE: envFile, SHIPHUB_ADDR: `127.0.0.1:${port}`, SHIPHUB_PUBLIC_URL: origin,
    SHIPHUB_CONFIG_PATH: configPath, SHIPHUB_DATA_DIR: join(stage, 'data'), SHIPHUB_DEV: 'true', SHIPHUB_SYNC_INTERVAL: '1h',
    SHIPHUB_HMAC_SECRET: secret(), SHIPHUB_WEBHOOK_SECRET: webhookSecret, SHIPHUB_ADMIN_KEY: key, SHIPHUB_MCP_TOKEN: mcpToken,
    SHIPHUB_ADMIN_USER: username, SHIPHUB_ADMIN_PASSWORD: password,
    BACKUP_PASSPHRASE: backupPassphrase, SHIPHUB_BACKUP_PROVIDER: '', SHIPHUB_TRUSTED_PROXIES: '',
  }, stdio: ['ignore', 'pipe', 'pipe'] });
  let logs = '';
  let spawnError;
  child.on('error', (error) => { spawnError = error; });
  for (const stream of [child.stdout, child.stderr]) stream.on('data', (chunk) => { logs += chunk.toString(); });

  let cookie;
  const results = [];
  async function step(label, test) {
    await test();
    results.push(label);
    console.log(`PASS ${label}`);
  }
  async function http(method, path, status, options = {}) {
    const headers = new Headers(options.headers);
    if (options.auth) headers.set('Cookie', cookie);
    if (options.data !== undefined) headers.set('Content-Type', 'application/json');
    const response = await fetch(origin + path, { method, headers, redirect: 'manual',
      body: options.raw ?? (options.data === undefined ? undefined : JSON.stringify(options.data)), signal: AbortSignal.timeout(15000) });
    const body = await response.text();
    assert.equal(response.status, status, `${method} ${path}: ${body.slice(0, 300)}`);
    if (options.rawResponse || [204, 304].includes(status)) return { body, response };
    const envelope = JSON.parse(body);
    assert.equal(envelope.code === 0, status < 400, `${method} ${path} envelope`);
    assert(typeof envelope.message === 'string' && Object.hasOwn(envelope, 'data'));
    assert(envelope.request_id && envelope.request_id === response.headers.get('x-request-id'));
    return { data: envelope.data, response };
  }
  const read = (path, status = 200) => http('GET', path, status, { auth: true });
  const write = (method, path, data, status = 200) => http(method, path, status, { auth: true, data });

  try {
    await step('/healthz and embedded HTML, JS, CSS; dev CORS', async () => {
      await waitFor(async () => {
        if (spawnError) throw spawnError;
        if (child.exitCode !== null) throw new Error(`ShipHub exited (${child.exitCode})`);
        return fetch(`${origin}/healthz`, { signal: AbortSignal.timeout(600) }).then((res) => res.ok).catch(() => false);
      }, 'ShipHub startup');
      assert.equal((await http('GET', '/healthz', 200)).data.status, 'ok');
      const html = (await http('GET', '/admin/', 200, { rawResponse: true })).body;
      for (const [extension, mime] of [['js', /javascript/], ['css', /text\/css/]]) {
        const match = html.match(new RegExp(`["'](/admin/assets/[^"']+\\.${extension})["']`));
        assert(match, `embedded ${extension} not referenced`);
        const staticFile = await http('GET', match[1], 200, { rawResponse: true });
        assert.match(staticFile.response.headers.get('content-type'), mime);
        assert(staticFile.body.length > 500);
      }
      const preflight = await http('OPTIONS', `${admin}/apps`, 204, { headers: { Origin: 'http://127.0.0.1:5173', 'Access-Control-Request-Method': 'PUT' } });
      assert.equal(preflight.response.headers.get('access-control-allow-credentials'), 'true');
    });
    await step('Admin Key, HttpOnly cookie, auth/me and dashboard', async () => {
      await http('GET', `${admin}/auth/me`, 401);
      const login = await http('POST', `${admin}/auth/login`, 200, { data: { admin_key: key }, headers: { Origin: origin } });
      cookie = sessionCookie(login.response);
      assert.equal((await read(`${admin}/auth/me`)).data.auth_mode, 'admin_key');
      for (const headers of [{ 'X-Admin-Key': key }, { Authorization: `Bearer ${key}` }]) {
        assert.equal((await http('GET', `${admin}/auth/me`, 200, { headers })).data.auth_mode, 'admin_key');
      }
      assert.equal((await read(`${admin}/dashboard`)).data.app_count, 0);
    });
    await step('Account login with optional 2FA, TOTP challenge, recovery codes and disable', async () => {
      const path = `${admin}/auth`;
      const signIn = () => http('POST', `${path}/login`, 200, { data: { username, password } });
      const options = (session, data) => ({ headers: { Cookie: session }, data });
      const direct = await signIn();
      assert.equal(direct.data.username, username);
      assert.equal(direct.data.requires_2fa, false);
      assert.equal(direct.data.totp_enabled, false);
      const enrollmentSession = sessionCookie(direct.response);
      const { data: setup } = await http('POST', `${path}/2fa/setup`, 200, options(enrollmentSession));
      assert.match(setup.otpauth_uri, /^otpauth:\/\/totp\/ShipHub:smoke-admin\?/);
      assert.equal(new URL(setup.otpauth_uri).searchParams.get('secret'), setup.secret);
      assert.equal((await http('GET', `${path}/me`, 200, options(enrollmentSession))).data.totp_enabled, false);
      const enabled = await http('POST', `${path}/2fa/enable`, 200, options(enrollmentSession, { code: await totpCode(setup.secret, true) }));
      assert.equal(enabled.data.totp_enabled, true);
      assert.equal(new Set(enabled.data.recovery_codes).size, 8);
      await http('POST', `${path}/logout`, 200, options(enrollmentSession));

      const challenged = await signIn();
      assert.equal(challenged.data.authenticated, false);
      assert.equal(challenged.data.requires_2fa, true);
      assert(challenged.data.challenge_token);
      assert.equal(challenged.response.headers.get('set-cookie'), null);
      await http('GET', `${path}/me`, 401);
      const code = await totpCode(setup.secret);
      const proof = { challenge_token: challenged.data.challenge_token, code };
      const verified = await http('POST', `${path}/2fa/verify`, 200, { data: proof });
      const verifiedSession = sessionCookie(verified.response);
      await http('POST', `${path}/2fa/verify`, 401, { data: proof });
      assert.equal((await http('GET', `${path}/me`, 200, options(verifiedSession))).data.totp_enabled, true);
      await http('POST', `${path}/2fa/disable`, 200, options(verifiedSession, { password }));
      await http('POST', `${path}/logout`, 200, options(verifiedSession));
      const final = await signIn();
      const finalSession = sessionCookie(final.response);
      assert.equal(final.data.requires_2fa, false);
      assert.equal(final.data.totp_enabled, false);
      await http('POST', `${path}/logout`, 200, options(finalSession));
    });
    await step('Create, edit, append-free writeback and external atomic apps.yaml reload', async () => {
      const newApp = { id: appId, name: 'Smoke App', repo: 'fixture/shiphub', enabled: true, storage: 'local',
        platforms: ['windows', 'macos'], private: false, channels: ['stable', 'beta'], assets_repo: 'fixture/assets', assets_branch: 'main',
        modules: { updates: true, store: true, docs: true, remote_config: true, crash_report: true },
        updater_adapters: { tauri: true, electron: true, sparkle: true }, beta_mode: 'whitelist' };
      const before = await stat(configPath, { bigint: true });
      assert.equal((await write('POST', `${admin}/apps`, newApp, 201)).data.id, appId);
      const after = await stat(configPath, { bigint: true });
      if (before.ino && after.ino) assert.notEqual(before.ino, after.ino, 'writeback should replace the file');
      assert.equal((await write('PUT', app, { name: 'Smoke App Edited' })).data.name, 'Smoke App Edited');
      const yaml = await readFile(configPath, 'utf8');
      assert.match(yaml, /name: Smoke App Edited/);
      assert.equal((await read(`${admin}/system/config-yaml`)).data.yaml, yaml);
      assert(!(await readdir(stage)).some((name) => /^\.apps-.*\.tmp$/.test(name)));
      const external = join(stage, 'apps.yaml.next');
      await writeFile(external, yaml.replace('name: Smoke App Edited', 'name: Smoke App Reloaded'));
      await rename(external, configPath);
      await waitFor(async () => (await read(`${admin}/apps`)).data[0]?.name === 'Smoke App Reloaded', 'external YAML reload');
      assert.equal((await read(`${admin}/dashboard`)).data.app_count, 1);
    });
    await step('Storage policy, provider write, local probe, cache purge', async () => {
      await write('POST', `${admin}/storage/policy`, { auto_oss_threshold_mb: 24, local_cache_max_mb: 64 });
      await write('POST', `${admin}/storage/providers`, { id: 'fixture-s3', type: 's3', enabled: false,
        endpoint: 'https://localhost.invalid', region: 'us-east-1', bucket: 'fixture', secret_ref: 'FIXTURE_S3', sign_ttl: '1m' });
      const storage = (await read(`${admin}/storage`)).data;
      assert.equal(storage.storage_policy.auto_oss_threshold_mb, 24);
      assert.equal(storage.storage_providers['fixture-s3'].enabled, false);
      const probe = (await write('POST', `${admin}/storage/providers/local/test`)).data;
      assert.equal(probe.ok, true, probe.error);
      assert(probe.latency_ms >= 0);
      const object_key = 'cold/test-cache.bin';
      const file = join(stage, 'data', 'cache', ...object_key.split('/'));
      await mkdir(dirname(file), { recursive: true });
      await writeFile(file, 'smoke');
      assert((await read(`${admin}/storage`)).data.cache.files.some((item) => item.object_key === object_key));
      assert.equal((await write('POST', `${admin}/storage/local/purge`, { object_key })).data.removed, 1);
      assert(!existsSync(file));
    });
    await step('Remote Config PUT, public GET 200 and bodyless conditional GET 304', async () => {
      const value = { maintenance_mode: false, flags: { smoke: true } };
      const saved = await write('PUT', `${app}/config`, value);
      assert.deepEqual(saved.data.data, value);
      assert(saved.data.version >= 2);
      const first = await http('GET', `${publicApp}/config`, 200);
      assert.deepEqual(first.data, value);
      assert.equal(first.response.headers.get('etag'), saved.data.etag);
      const cached = await http('GET', `${publicApp}/config`, 304, { headers: { 'If-None-Match': saved.data.etag } });
      assert.equal(cached.body, '');
      assert.equal(cached.response.headers.get('etag'), saved.data.etag);
    });
    await step('Beta whitelist insert/delete and client crash upload/query', async () => {
      assert.deepEqual((await read(`${app}/whitelist`)).data, []);
      await write('POST', `${app}/whitelist`, { device_id: 'smoke device', note: 'e2e' });
      assert.equal((await read(`${app}/whitelist`)).data[0].device_id, 'smoke device');
      await write('DELETE', `${app}/whitelist?device_id=smoke%20device`);
      assert.deepEqual((await read(`${app}/whitelist`)).data, []);
      const crash = await http('POST', `${publicApp}/crashes`, 202, { data: { app_version: '1.0.0', platform: 'windows',
        os_version: 'Windows e2e', error_message: 'smoke exception', stack_trace: 'smoke stack' } });
      const report = (await read(`${admin}/crashes?app_id=${appId}`)).data.items.find((report) => report.id === crash.data.id);
      assert.equal(report.stack_trace, 'smoke stack');
      assert.equal(report.os_version, 'Windows e2e');
    });
    const release = await seedFixture(stage);
    await step('Releases, minimum version, signed file, Tauri 200/204, Electron YAML and Sparkle XML', async () => {
      assert.equal((await read(`${app}/releases`)).data[0].id, release);
      await write('PUT', `${app}/min-version`, { min_supported_version: { windows: '1.0.0' } });
      await write('PUT', `${app}/releases/${release}`, { force_update: true });
      const latest = await http('GET', `${publicApp}/updates/latest?platform=windows&arch=x64&current_version=0.1.0`, 200);
      assert.equal(latest.data.force_update, true);
      assert.equal(latest.data.latest_version, '2.3.0');
      const download = await http('GET', new URL(latest.data.asset.download_url).pathname, 200, { rawResponse: true });
      assert.equal(download.body, releaseFile.toString());
      const tauri = `${publicApp}/updates/tauri/windows/x64/`;
      assert.equal(JSON.parse((await http('GET', `${tauri}1.0.0`, 200, { rawResponse: true })).body).signature, 'test-signature');
      assert.equal((await http('GET', `${tauri}2.3.0`, 204)).body, '');
      assert.match((await http('GET', `${publicApp}/updates/electron/stable/latest.yml`, 200, { rawResponse: true })).body, /version: 2\.3\.0/);
      assert.match((await http('GET', `${publicApp}/updates/sparkle/appcast.xml`, 200, { rawResponse: true })).body, /<rss /);
    });
    await step('Store filter, index enqueue, FTS5 projects/search/content, MCP list_projects', async () => {
      const items = (await read(`${admin}/store/assets?category=theme&q=Fixture&app_version=1.0.0`)).data;
      assert.equal(items.total, 1);
      assert.equal(items.items[0].preview.icon, 'sparkles');
      assert.equal(items.items[0].artifact.sha256, sha256);
      const cache = (await read(`${admin}/storage`)).data.cache.files;
      assert.equal(cache.find(({ object_key }) => object_key === pinnedObject)?.protected, true);
      assert((await write('POST', `${admin}/sync/all`, { job_type: 'store_assets' }, 202)).data.job_ids.length > 0);
      const projects = (await read(`${admin}/docs/projects`)).data;
      assert.equal(projects.find((item) => item.project_id === appId).files[0].path, 'docs/SMOKE.md');
      const hits = (await read(`${admin}/docs/search?project_id=${appId}&q=verification`)).data;
      assert.match(hits[0].snippet, /<mark>verification<\/mark>/);
      const doc = (await read(`${admin}/docs/content?project_id=${appId}&path=docs%2FSMOKE.md`)).data;
      assert.equal(doc.content, fixtureDoc);
      const msg = await http('POST', '/mcp', 200, { rawResponse: true, data: { jsonrpc: '2.0', id: 1,
        method: 'tools/call', params: { name: 'list_projects', arguments: {} } },
        headers: { Authorization: `Bearer ${mcpToken}`, Accept: 'application/json, text/event-stream', Origin: origin } });
      const result = JSON.parse(msg.body).result;
      assert.equal(result.isError, false);
      assert(JSON.parse(result.content[0].text).some((item) => item.project_id === appId));
    });
    await step('Sync jobs and webhook audit receipt', async () => {
      const { job_ids } = (await write('POST', `${admin}/sync/${appId}`, { job_type: 'full' }, 202)).data;
      const jobs = (await read(`${admin}/sync/jobs?target_id=${appId}`)).data;
      assert(jobs.items.some((job) => job.id === job_ids[0]));
      const payload = JSON.stringify({ action: 'published', repository: { full_name: 'fixture/shiphub' }, release: { id: 11 } });
      const delivery = 'local-smoke-release';
      const signature = createHmac('sha256', webhookSecret).update(payload).digest('hex');
      await http('POST', '/api/v1/webhooks/github', 202, { raw: payload, headers: { 'Content-Type': 'application/json',
        'X-GitHub-Event': 'release', 'X-GitHub-Delivery': delivery, 'X-Hub-Signature-256': `sha256=${signature}` } });
      assert((await read(`${admin}/sync/jobs`)).data.webhooks.some((item) => item.delivery === delivery));
    });
    await step('Online encrypted SQLite backup and restored snapshot', async () => {
      const snapshot = (await write('POST', `${admin}/system/backup`, undefined, 201)).data;
      assert.equal(snapshot.target, 'local');
      assert.equal(snapshot.status, 'ok');
      const encrypted = await readFile(join(stage, 'data', 'backups', snapshot.file_name));
      assert.equal(encrypted.length, snapshot.size_bytes);
      assert(encrypted.subarray(0, 15).equals(Buffer.from('SHIPHUB-BACKUP\x01')));
      const archive = tarContents(gunzipSync(await readFile(verifyArchive(stage, snapshot))));
      assert.match(archive.get('apps.yaml')?.toString() ?? '', /Smoke App Reloaded/);
      const database = archive.get('shiphub.db');
      assert(database?.subarray(0, 16).equals(Buffer.from('SQLite format 3\0')));
      const restored = join(stage, 'restored.db');
      await writeFile(restored, database);
      const db = new DatabaseSync(restored, { readOnly: true });
      try {
        assert.equal(db.prepare('SELECT name FROM apps WHERE id=?').get(appId).name, 'Smoke App Reloaded');
        assert.equal(db.prepare('PRAGMA integrity_check').get().integrity_check, 'ok');
      } finally { db.close(); }
    });
    if (withBrowser) {
      const { smokeBrowser } = await import('./smoke-browser.mjs');
      await step('Chromium interactions across eight admin pages and account security', () =>
        smokeBrowser({ origin, key, username, password, totpCode, mcpToken, stage, appId, waitFor }));
    }
    await step('Application deletion and session revocation', async () => {
      await write('DELETE', app);
      assert(!(await read(`${admin}/apps`)).data.some((item) => item.id === appId));
      await write('POST', `${admin}/auth/logout`);
      await read(`${admin}/auth/me`, 401);
    });
    console.log(`${results.length}/${results.length} smoke groups passed. Logs and isolated data: ${stage}`);
  } finally {
    await stop(child);
    await new Promise((resolve) => outbound.close(resolve));
    await writeFile(join(stage, 'server.log'), logs);
  }
}

if (resolve(process.argv[1] ?? '') === fileURLToPath(import.meta.url)) await main();
