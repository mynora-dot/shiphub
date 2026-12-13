import { useState, type FormEvent } from 'react';
import { ApiError, apiClient, errorText } from '../api/client';
import type { AdminProfile } from '../types/shiphub';
import { ResourceNotice } from './ui';

export function LoginForm({ onLogin, onMock }: { onLogin: (session: AdminProfile) => void; onMock: () => void }) {
  const [method, setMethod] = useState<'password' | 'admin_key'>('password');
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [adminKey, setAdminKey] = useState('');
  const [challenge, setChallenge] = useState('');
  const [code, setCode] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const canSubmit = challenge ? code.trim() : method === 'password' ? username.trim() && password : adminKey.trim();

  function useMethod(next: typeof method) {
    setMethod(next);
    setChallenge('');
    setCode('');
    setPassword('');
    setAdminKey('');
    setError('');
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !canSubmit) return;
    setBusy(true);
    setError('');
    try {
      if (challenge) {
        await apiClient.verifyLogin(challenge, code.trim());
      } else {
        const result = await apiClient.login(method === 'password' ? { username: username.trim(), password } : { admin_key: adminKey });
        if (result.requires_2fa) {
          setPassword('');
          setChallenge(result.challenge_token);
          return;
        }
      }
      const session = await apiClient.me();
      if (!session.authenticated) throw new Error('后端未确认管理会话。');
      onLogin(session);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        const message = challenge ? '验证码错误或登录验证已过期。请重试，或返回重新登录。'
          : method === 'password' ? '账号或密码错误。' : 'Admin Key 无效。';
        setError(errorText(new ApiError(err.status, message, err.requestId)));
        if (challenge) setCode('');
      } else if (err instanceof ApiError && err.status === 429) {
        setError(errorText(new ApiError(err.status, '尝试次数过多，请稍后再试。', err.requestId)));
      } else {
        setError(errorText(err));
      }
    } finally {
      setBusy(false);
    }
  }

  return <>
    <form className="flex flex-col gap-3" onSubmit={(event) => void submit(event)} aria-busy={busy}>
      {challenge ? <>
        <h2 className="font-semibold text-sm">两步验证</h2>
        <label htmlFor="login-code" className="text-xs font-semibold">动态验证码或备用恢复码</label>
        <input key="challenge" id="login-code" name="otp" autoComplete="one-time-code" autoFocus required
          autoCapitalize="none" spellCheck={false} maxLength={64} placeholder="输入 6 位验证码或备用恢复码"
          className="sh-input font-mono min-h-11" value={code} onChange={(event) => setCode(event.target.value)} />
      </> : method === 'password' ? <>
        <label htmlFor="login-username" className="text-xs font-semibold">账号</label>
        <input key="username" id="login-username" name="username" autoComplete="username" autoFocus required
          autoCapitalize="none" spellCheck={false} className="sh-input min-h-11" value={username}
          onChange={(event) => setUsername(event.target.value)} />
        <label htmlFor="login-password" className="text-xs font-semibold">密码</label>
        <input id="login-password" name="password" type="password" autoComplete="current-password" required
          className="sh-input min-h-11" value={password} onChange={(event) => setPassword(event.target.value)} />
      </> : <>
        <label htmlFor="admin-key" className="text-xs font-semibold">Admin Key</label>
        <input key="admin-key" id="admin-key" name="admin-key" autoComplete="off" autoFocus type="password" required
          className="sh-input font-mono min-h-11" value={adminKey} onChange={(event) => setAdminKey(event.target.value)} />
      </>}
      <ResourceNotice error={error} />
      <button className="sh-btn sh-btn-primary min-h-11" disabled={busy || !canSubmit}>
        {challenge ? (busy ? '正在验证…' : '验证并登录') : (busy ? '正在登录…' : '登录')}
      </button>
    </form>
    <button className="sh-btn min-h-11" disabled={busy} onClick={() => useMethod(!challenge && method === 'password' ? 'admin_key' : 'password')}>
      {challenge ? '返回重新登录' : method === 'password' ? '使用 Admin Key 登录' : '使用账号密码登录'}
    </button>
    <button className="sh-btn min-h-11" disabled={busy} onClick={onMock}>进入 Mock 演示模式</button>
  </>;
}
