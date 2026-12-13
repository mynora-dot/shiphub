import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { readFile, writeFile } from 'node:fs/promises';
import { join } from 'node:path';

function chromiumPath() {
  const paths = [
    process.env.SHIPHUB_SMOKE_BROWSER,
    'C:/Program Files/Google/Chrome/Application/chrome.exe',
    'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
    '/usr/bin/chromium', '/usr/bin/google-chrome',
  ];
  const path = paths.find((candidate) => candidate && existsSync(candidate));
  assert(path, 'Set SHIPHUB_SMOKE_BROWSER to the Chrome or Edge executable');
  return path;
}

async function connect(url, onEvent) {
  const socket = new WebSocket(url);
  const pending = new Map();
  let sequence = 0;
  socket.addEventListener('message', ({ data }) => {
    const message = JSON.parse(data);
    if (!message.id) return onEvent(message.method, message.params);
    const request = pending.get(message.id);
    if (!request) return;
    pending.delete(message.id);
    clearTimeout(request.timer);
    if (message.error) request.reject(new Error(message.error.message));
    else request.resolve(message.result);
  });
  await new Promise((resolve, reject) => {
    socket.addEventListener('open', resolve, { once: true });
    socket.addEventListener('error', reject, { once: true });
  });
  return {
    send(method, params = {}) {
      return new Promise((resolve, reject) => {
        const id = ++sequence;
        const timer = setTimeout(() => { pending.delete(id); reject(new Error(`DevTools ${method} timed out`)); }, 12000);
        pending.set(id, { resolve, reject, timer });
        socket.send(JSON.stringify({ id, method, params }));
      });
    },
    close() { socket.close(); },
  };
}

export async function smokeBrowser({ origin, key, username, password, totpCode, mcpToken, stage, appId, waitFor }) {
  const profile = join(stage, 'chromium');
  const chrome = spawn(chromiumPath(), [
    '--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`, '--window-size=1400,900',
    '--no-first-run', '--disable-background-networking', '--disable-default-apps', '--disable-extensions',
    '--disable-component-update', '--disable-sync', '--proxy-server=http://127.0.0.1:1', 'about:blank',
  ], { windowsHide: true, stdio: ['ignore', 'ignore', 'pipe'] });
  let driver;
  let spawnError;
  let chromiumLog = '';
  chrome.on('error', (error) => { spawnError = error; });
  chrome.stderr.on('data', (data) => { chromiumLog += data.toString(); });
  const requests = new Map();
  const network = [];
  const errors = [];
  const console = [];

  try {
    const debug = await waitFor(async () => {
      if (spawnError) throw spawnError;
      if (chrome.exitCode !== null) throw new Error(`Chromium exited (${chrome.exitCode}) ${chromiumLog.slice(-500)}`);
      const file = await readFile(join(profile, 'DevToolsActivePort'), 'utf8').catch(() => '');
      if (!file) return undefined;
      const [port] = file.split(/\r?\n/);
      const tabs = await fetch(`http://127.0.0.1:${port}/json/list`).then((res) => res.json()).catch(() => []);
      return tabs.find((tab) => tab.type === 'page')?.webSocketDebuggerUrl;
    }, 'Chromium debugging port');
    driver = await connect(debug, (method, params) => {
      if (method === 'Fetch.requestPaused') {
        void driver.send('Fetch.fulfillRequest', { requestId: params.requestId, responseCode: 503 }).catch((error) => errors.push(String(error)));
      } else if (method === 'Runtime.exceptionThrown') {
        const detail = params.exceptionDetails;
        errors.push(detail.exception?.description || detail.text);
      } else if (method === 'Runtime.consoleAPICalled' && ['error', 'warning', 'assert'].includes(params.type)) {
        errors.push(params.args.map((arg) => arg.value ?? arg.description).join(' '));
      } else if (method === 'Network.requestWillBeSent' && params.request.url.startsWith(`${origin}/`)) {
        requests.set(params.requestId, { method: params.request.method, path: params.request.url.slice(origin.length),
          etag: params.request.headers['If-None-Match'] ?? params.request.headers['if-none-match'] });
      } else if (method === 'Network.responseReceived' && params.response.url.startsWith(`${origin}/`)) {
        const entry = requests.get(params.requestId);
        if (entry) network.push({ ...entry, status: params.response.status });
      } else if (method === 'Log.entryAdded' && ['error', 'warning'].includes(params.entry.level)) {
        const { url, text } = params.entry;
        if (url === `${origin}/admin/api/auth/me` && text.includes('401')) return;
        console.push({ url, text });
      }
    });
    await Promise.all(['Page.enable', 'Runtime.enable', 'Network.enable', 'Log.enable'].map((name) => driver.send(name)));
    await driver.send('Network.setCacheDisabled', { cacheDisabled: true });

    async function evaluate(fn, args) {
      const result = await driver.send('Runtime.evaluate', {
        expression: `(${fn})(${JSON.stringify(args ?? null)})`, returnByValue: true, awaitPromise: true,
      });
      if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text);
      return result.result.value;
    }
    const expectText = (text, selector = 'main') => waitFor(() => evaluate(({ text, selector }) =>
      !!document.querySelector(selector)?.innerText.includes(text), { text, selector }), `${selector} text ${text}`);
    const expectGone = (text, selector = 'main') => waitFor(() => evaluate(({ text, selector }) =>
      !document.querySelector(selector)?.innerText.includes(text), { text, selector }), `${selector} to clear ${text}`);
    const dialog = '[role="dialog"]';
    const accountDialog = 'dialog[open]';

    async function click(label, scope = 'body', contains = false) {
      await waitFor(() => evaluate(({ label, scope, contains }) => {
        const candidates = document.querySelector(scope)?.querySelectorAll('button');
        const button = Array.from(candidates || []).find((element) => {
          const name = element.getAttribute('aria-label') ?? element.innerText.trim();
          return element.getClientRects().length && !element.disabled && (contains ? name.includes(label) : name === label);
        });
        if (!button) return false;
        button.click();
        return true;
      }, { label, scope, contains }), `button ${label} within ${scope}`);
    }
    async function control(label, value, scope = 'body') {
      await waitFor(() => evaluate(({ label, value, scope }) => {
        const root = document.querySelector(scope);
        const candidates = Array.from(root?.querySelectorAll('input, select, textarea') || []);
        const field = candidates.find((element) => {
          const name = element.getAttribute('aria-label') ?? Array.from(element.labels || []).flatMap((item) =>
            Array.from(item.childNodes).filter((node) => node !== element).map((node) => node.textContent?.trim() ?? '')
          ).filter(Boolean).join(' ').trim();
          return name === label && !element.disabled && element.getClientRects().length;
        });
        if (!field) return false;
        if (field.type === 'checkbox') {
          if (field.checked !== value) field.click();
          return true;
        }
        if (field instanceof HTMLSelectElement && !Array.from(field.options).some((option) => option.value === value)) return false;
        Object.getOwnPropertyDescriptor(Object.getPrototypeOf(field), 'value').set.call(field, value);
        field.dispatchEvent(new Event('input', { bubbles: true }));
        field.dispatchEvent(new Event('change', { bubbles: true }));
        return true;
      }, { label, value, scope }), `field ${label} within ${scope}`);
    }
    const expectClosed = () => waitFor(() => evaluate((dialog) => !document.querySelector(dialog), dialog), 'drawer to close');
    const close = () => click('关闭', dialog);
    const nav = (label) => click(label, 'aside');
    const request = (method, path, status, since = 0) => waitFor(() => network.slice(since).find((entry) =>
      entry.method === method && entry.path.startsWith(path) && entry.status === status), `${method} ${path} → ${status}`);

    await driver.send('Page.navigate', { url: `${origin}/admin/` });
    await expectText('使用 Admin Key 登录');
    await click('使用 Admin Key 登录', 'main');
    await control('Admin Key', key);
    await request('GET', '/admin/api/auth/me', 401);
    await click('登录', 'main');
    await expectText('托管应用');
    await request('POST', '/admin/api/auth/login', 200);
    await request('GET', '/admin/api/auth/me', 200);
    assert.equal(await evaluate(() => document.cookie.includes('shiphub_session')), false);
    const beforeReload = network.length;
    await driver.send('Page.reload');
    await request('GET', '/admin/api/auth/me', 200, beforeReload);
    await expectText('托管应用');
    await click('真实 API', 'header');
    await expectText('1,284');
    await click('Mock 演示模式', 'header');
    await expectText('托管应用');
    await expectGone('1,284');

    await nav('应用与更新中心');
    await expectText('Smoke App Reloaded');
    await click('新增托管应用', 'main');
    await control('app_id', 'ui-smoke-app', dialog);
    await control('显示名称', 'UI Smoke New', dialog);
    await control('主代码仓库 (owner/repo)', 'fixture/ui', dialog);
    await click('创建并热重载 apps.yaml', dialog);
    await request('POST', '/admin/api/apps', 201);
    await expectClosed();
    await expectText('UI Smoke New');
    await control('搜索应用', 'ui-smoke-app', 'main');
    await expectGone('Smoke App Reloaded');
    await click('编辑', 'main');
    await control('显示名称', 'UI Smoke Edited', dialog);
    await click('保存变更并热重载', dialog);
    await expectClosed();
    await expectText('UI Smoke Edited');
    await control('搜索应用', 'fixture/shiphub', 'main');
    await expectText('Smoke App Reloaded');
    await expectGone('UI Smoke Edited');
    await click('版本与策略', 'main');
    await expectText('v2.3.0', dialog);
    await control('windows', '1.1.0', dialog);
    await click('保存最低版本', dialog);
    await request('PUT', `/admin/api/apps/${appId}/min-version`, 200);
    await control('强制更新', false, dialog);
    await request('PUT', `/admin/api/apps/${appId}/releases/`, 200);
    await close();
    await click('文件名解析测试', 'main');
    await expectText('installable_binary', dialog);
    await close();
    await click('更新联调', 'header');
    for (const [format, matcher] of [['standard', '"has_update"'], ['tauri', '"signature"'], ['electron', 'version: 2.3.0'], ['sparkle', '<rss']]) {
      await control('协议适配器', format, dialog);
      await click('发送更新请求', dialog);
      await expectText(matcher, `${dialog} pre`);
    }
    await close();

    await nav('通用资源商店');
    await expectText('Fixture Theme');
    await control('名称或标签', 'Fixture', 'main');
    await click('筛选', 'main');
    await request('GET', '/admin/api/store/assets?q=Fixture', 200);
    await click('Fixture Theme', 'main', true);
    await expectText('"compatibility"', dialog);
    await expectText('"artifact"', dialog);
    await close();
    await click('重建索引', 'main');
    await request('POST', '/admin/api/sync/all', 202);
    await click('GitOps 发布指南', 'main');
    await expectText('manifest.json', dialog);
    await close();

    await nav('多驱动 OSS 与缓存');
    await expectText('本地存储');
    await control('大包阈值 (MB)', '26', 'main');
    await click('保存存储策略', 'main');
    await request('POST', '/admin/api/storage/policy', 200);
    await click('探针测速', 'main');
    await request('POST', '/admin/api/storage/providers/local/test', 200);
    await expectText('local 探针通过', 'body');
    await click('编辑', 'main');
    await control('签名 TTL', '29m', dialog);
    await click('保存并热重载', dialog);
    await request('POST', '/admin/api/storage/providers', 200);
    await expectClosed();
    await click('清理冷缓存', 'main');
    await request('POST', '/admin/api/storage/local/purge', 200);

    await nav('远程配置 (ETag)');
    await expectText('ETag:');
    await control('远程配置 JSON', '{"smoke":"browser"}', 'main');
    await click('保存并发布新 ETag', 'main');
    await request('PUT', `/admin/api/apps/${appId}/config`, 200);
    await expectText('填入当前 ETag');
    await click('填入当前 ETag', 'main');
    await click('发送请求', 'main');
    await expectText('HTTP 304', 'main pre');
    const conditional = await request('GET', `/api/v1/apps/${appId}/config`, 304);
    assert(conditional.etag, 'If-None-Match was sent from Chromium');

    await nav('灰度白名单与崩溃');
    await control('设备 ID', 'ui-device', 'main');
    await control('备注', 'Browser smoke', 'main');
    await click('添加', 'main');
    await request('POST', `/admin/api/apps/${appId}/whitelist`, 200);
    await expectText('ui-device');
    await click('移除', 'main');
    await request('DELETE', `/admin/api/apps/${appId}/whitelist?device_id=ui-device`, 200);
    await expectGone('ui-device');
    await click('模拟上报崩溃', 'main');
    await request('POST', `/api/v1/apps/${appId}/crashes`, 202);
    await expectText('ShipHub UI test crash');
    await click('堆栈', 'main');
    await expectText('DiagnosticReport', dialog);
    await close();

    await nav('AI 文档与 MCP');
    await expectText('ShipHub fixture document');
    await control('全文检索关键词', 'verification', 'main');
    await click('搜索', 'main');
    await request('GET', '/admin/api/docs/search?q=verification', 200);
    await expectText('verification', 'main mark');
    await click('文档仓库源', 'main');
    await expectText('fixture/shiphub', dialog);
    await close();
    await click('AI 工具配置', 'main');
    await expectText('<SHIPHUB_MCP_TOKEN>', dialog);
    await close();
    await click('MCP 联调沙盒', 'main');
    await control('Bearer Token', mcpToken, dialog);
    await click('调用 MCP 工具', dialog);
    await request('POST', '/mcp', 200);
    await expectText('"isError": false', `${dialog} pre`);
    await close();

    await nav('配置、Webhook 与备份');
    await expectText('UI Smoke Edited');
    await expectText('fixture/shiphub');
    await click('刷新校验结果', 'main');
    await click('同步文档', 'main');
    await click('立即备份', 'main');
    await request('POST', '/admin/api/system/backup', 201);
    await expectText('备份完成', 'body');
    const screenshot = await driver.send('Page.captureScreenshot', { format: 'png' });
    await writeFile(join(stage, 'browser-system.png'), Buffer.from(screenshot.data, 'base64'));

    await nav('应用与更新中心');
    await control('搜索应用', 'ui-smoke-app', 'main');
    await click('编辑', 'main');
    await click('删除应用', dialog);
    await click('确认删除', dialog);
    await request('DELETE', '/admin/api/apps/ui-smoke-app', 200);
    await expectClosed();
    await expectText('没有匹配的应用');
    await click('退出登录', 'header');
    await request('POST', '/admin/api/auth/logout', 200);
    await expectText('使用 Admin Key 登录');

    async function accountLogin(pass) {
      const since = network.length;
      await control('账号', username, 'main');
      await control('密码', pass, 'main');
      await click('登录', 'main');
      await request('POST', '/admin/api/auth/login', 200, since);
    }
    async function accountLogout() {
      const since = network.length;
      await click('退出登录', 'header');
      await request('POST', '/admin/api/auth/logout', 200, since);
      await expectText('使用 Admin Key 登录');
    }
    async function verifyAccount(code) {
      await expectText('动态验证码或备用恢复码');
      const { cookies } = await driver.send('Network.getCookies', { urls: [`${origin}/admin/api/auth/me`] });
      assert(!cookies.some(({ name }) => name === 'shiphub_session'), 'Password challenge unexpectedly issued a cookie');
      const since = network.length;
      await control('动态验证码或备用恢复码', code, 'main');
      await click('验证并登录', 'main');
      await request('POST', '/admin/api/auth/2fa/verify', 200, since);
      await expectText('托管应用');
    }
    await accountLogin(password);
    await expectText('托管应用');
    await nav('配置、Webhook 与备份');
    await expectText(username);
    await expectText('未开启 · 可选不强制');

    const updatedPassword = `${password}-updated`;
    await click('修改密码', 'main');
    await control('当前密码', password, accountDialog);
    await control('新密码', updatedPassword, accountDialog);
    await click('保存密码', accountDialog);
    await request('POST', '/admin/api/auth/password', 200);
    await expectText('密码已修改');

    await click('开启两步验证', 'main');
    await request('POST', '/admin/api/auth/2fa/setup', 200);
    const secretText = await waitFor(() => evaluate(() => {
      const qr = document.querySelector('dialog[open] img');
      return qr?.src.startsWith('data:image/png;base64,') && qr.naturalWidth === 256
        ? document.querySelector('#setup-secret')?.value : '';
    }), 'local QR code and manual key');
    assert.match(secretText, /^[A-Z2-7]{32}$/);
    await evaluate(() => {
      Object.defineProperty(navigator.clipboard, 'writeText', { configurable: true, value: async (text) => { window.shiphubClipboard = text; } });
    });
    await click('复制手动密钥', accountDialog);
    await expectText('已复制手动密钥', accountDialog);
    assert.equal(await evaluate(() => window.shiphubClipboard), secretText);
    await control('6 位验证码', await totpCode(secretText, true), accountDialog);
    await click('确认绑定', accountDialog);
    await request('POST', '/admin/api/auth/2fa/enable', 200);
    await expectText('保存备用恢复码', accountDialog);
    const recoveryCodes = await evaluate(() => [...document.querySelectorAll('dialog[open] ul[aria-label="备用恢复码"] li')].map((item) => item.textContent));
    assert.equal(new Set(recoveryCodes).size, 8);
    await click('复制全部恢复码', accountDialog);
    await expectText('已复制全部恢复码', accountDialog);
    assert.equal(await evaluate(() => window.shiphubClipboard), recoveryCodes.join('\n'));
    await evaluate(() => { delete navigator.clipboard.writeText; delete window.shiphubClipboard; });
    await click('完成', accountDialog);
    await expectText('两步验证已开启');
    await accountLogout();

    await accountLogin(updatedPassword);
    await verifyAccount(await totpCode(secretText));
    await accountLogout();
    await accountLogin(updatedPassword);
    await verifyAccount(recoveryCodes[0]);

    await nav('配置、Webhook 与备份');
    await click('关闭两步验证', 'main');
    await control('当前密码', updatedPassword, accountDialog);
    await click('确认关闭', accountDialog);
    await request('POST', '/admin/api/auth/2fa/disable', 200);
    await expectText('未开启 · 可选不强制');
    await click('修改密码', 'main');
    await control('当前密码', updatedPassword, accountDialog);
    await control('新密码', password, accountDialog);
    await click('保存密码', accountDialog);
    await expectText('密码已修改');
    await accountLogout();
    await accountLogin(password);
    await expectText('托管应用');
    await accountLogout();

    const failed = network.filter(({ path, status }) => status >= 400 && !(status === 401 && path === '/admin/api/auth/me'));
    assert.deepEqual(failed, [], 'Unexpected network failures');
    assert.deepEqual(errors, [], 'Console warnings, errors or uncaught exceptions');
    assert.deepEqual(console, [], 'Browser log warnings/errors');
    const healthyRun = { pageChecks: 8, accountSecurity: true, errors: [...errors], console: [...console], requests: [...network] };
    const beforeOffline = network.length;
    await driver.send('Fetch.enable', { patterns: [{ urlPattern: `${origin}/healthz` }] });
    await driver.send('Page.reload');
    await request('GET', '/healthz', 503, beforeOffline);
    await expectText('已进入 Mock 演示模式');
    await expectText('1,284');
    await driver.send('Fetch.disable');
    assert.deepEqual(errors, [], 'The offline fallback must not throw');
    await writeFile(join(stage, 'browser-results.json'), JSON.stringify({ ...healthyRun, offlineFallback: true }, null, 2));
  } catch (err) {
    const details = { errors, console, network, chromiumLog };
    if (driver) {
      const screenshot = await driver.send('Page.captureScreenshot', { format: 'png' }).catch(() => null);
      if (screenshot) await writeFile(join(stage, 'browser-failure.png'), Buffer.from(screenshot.data, 'base64'));
    }
    await writeFile(join(stage, 'browser-failure.json'), JSON.stringify(details, null, 2));
    throw err;
  } finally {
    if (driver) {
      await driver.send('Browser.close').catch(() => {});
      driver.close();
    }
    if (chrome.pid && chrome.exitCode === null && chrome.signalCode === null) chrome.kill();
  }
}
