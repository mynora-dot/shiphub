import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Copy, ShieldCheck, X } from 'lucide-react';
import { apiClient, errorText } from '../api/client';
import type { AdminProfile, TOTPSetup } from '../types/shiphub';
import { Pill, ResourceNotice } from './ui';

type Action = { kind: 'password' | 'disable' } | { kind: 'enable'; setup: TOTPSetup };

export function AccountSecurity({ profile, onChange }: {
  profile: AdminProfile;
  onChange: (profile: AdminProfile) => void;
}) {
  const [action, setAction] = useState<Action | null>(null);
  const [preparing, setPreparing] = useState(false);
  const [error, setError] = useState('');
  const [message, setMessage] = useState('');

  function open(next: Action) {
    setError('');
    setMessage('');
    setAction(next);
  }

  async function enroll() {
    setPreparing(true);
    setError('');
    setMessage('');
    try {
      open({ kind: 'enable', setup: await apiClient.setupTOTP() });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setPreparing(false);
    }
  }

  return <section className="sh-card flex flex-col gap-3" aria-labelledby="account-security-title">
    <h2 id="account-security-title" className="font-semibold text-sm flex items-center gap-2"><ShieldCheck size={16} />账号安全</h2>
    {profile.auth_mode === 'admin_key' ? (
      <p className="text-sm" style={{ color: 'var(--text-muted)' }}>当前使用 Admin Key 登录。使用账号密码登录后可修改密码和管理两步验证。</p>
    ) : <>
      <div className="flex flex-wrap gap-3 items-center text-sm">
        <span>当前账号 <strong className="break-all">{profile.username}</strong></span>
        <Pill tone={profile.totp_enabled ? 'green' : 'muted'}>{profile.totp_enabled ? '两步验证已开启' : '未开启 · 可选不强制'}</Pill>
      </div>
      <div className="flex gap-2 flex-wrap">
        <button className="sh-btn min-h-11" disabled={preparing} onClick={() => open({ kind: 'password' })}>修改密码</button>
        {profile.totp_enabled
          ? <button className="sh-btn sh-btn-danger min-h-11" onClick={() => open({ kind: 'disable' })}>关闭两步验证</button>
          : <button className="sh-btn min-h-11" disabled={preparing} onClick={() => void enroll()}>{preparing ? '正在生成二维码…' : '开启两步验证'}</button>}
      </div>
      <ResourceNotice error={error} />
      {message && <p role="status" className="text-sm">{message}</p>}
    </>}
    {action && <SecurityDialog action={action} profile={profile} onDismiss={() => setAction(null)} onChange={onChange}
      onDone={(message) => { setMessage(message); setAction(null); }} />}
  </section>;
}

function SecurityDialog({ action, profile, onChange, onDismiss, onDone }: {
  action: Action;
  profile: AdminProfile;
  onChange: (profile: AdminProfile) => void;
  onDismiss: () => void;
  onDone: (message: string) => void;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const copyRecoveryRef = useRef<HTMLButtonElement>(null);
  const [password, setPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [code, setCode] = useState('');
  const [recovery, setRecovery] = useState<string[]>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [copyStatus, setCopyStatus] = useState('');
  const label = action.kind === 'password' ? '修改密码' : action.kind === 'disable' ? '关闭两步验证' : '开启两步验证';

  useEffect(() => {
    const dialog = dialogRef.current;
    dialog?.showModal();
    return () => dialog?.close();
  }, []);
  useEffect(() => {
    if (recovery) copyRecoveryRef.current?.focus();
  }, [recovery]);

  async function copy(text: string, message: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopyStatus(message);
    } catch {
      setCopyStatus('无法访问剪贴板，请手动选中并复制。');
    }
  }

  function dismiss() {
    if (busy) return;
    if (recovery) onDone('两步验证已开启。');
    else onDismiss();
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    setError('');
    setCopyStatus('');
    if (action.kind === 'password' && (Array.from(newPassword).length < 8 || new TextEncoder().encode(newPassword).length > 72)) {
      setError('新密码至少 8 个字符，最多 72 字节。');
      return;
    }
    setBusy(true);
    try {
      if (action.kind === 'enable') {
        const result = await apiClient.enableTOTP(code);
        onChange({ ...profile, totp_enabled: result.totp_enabled });
        setCode('');
        setRecovery(result.recovery_codes);
      } else if (action.kind === 'disable') {
        onChange(await apiClient.disableTOTP(password));
        onDone('两步验证已关闭。');
      } else {
        onChange(await apiClient.changePassword(password, newPassword));
        onDone('密码已修改，其他账号会话已退出。');
      }
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  }

  return <dialog ref={dialogRef} aria-labelledby="security-dialog-title"
    onCancel={(event) => { event.preventDefault(); dismiss(); }}
    className="m-auto w-[calc(100%-2rem)] max-w-[440px] max-h-[90dvh] overflow-y-auto rounded-xl border p-5 shadow-2xl backdrop:bg-black/60"
    style={{ background: 'var(--bg-elevated)', borderColor: 'var(--border)', color: 'var(--text)' }}>
    <div className="flex justify-between items-center gap-3 mb-4">
      <h3 id="security-dialog-title" className="font-semibold text-base">{recovery ? '保存备用恢复码' : label}</h3>
      <button className="sh-btn min-h-11 min-w-11" aria-label="关闭" disabled={busy} onClick={dismiss}><X size={16} /></button>
    </div>
    {recovery ? <div className="flex flex-col gap-3">
      <p className="text-sm">请妥善保存这 8 个恢复码。每个码只能使用一次，关闭此窗口后将无法再次查看。</p>
      <ul className="grid grid-cols-1 min-[380px]:grid-cols-2 gap-2 font-mono text-xs select-text" aria-label="备用恢复码">
        {recovery.map((item) => <li className="sh-input break-all" key={item}>{item}</li>)}
      </ul>
      <button ref={copyRecoveryRef} className="sh-btn sh-btn-primary min-h-11" onClick={() => void copy(recovery.join('\n'), '已复制全部恢复码。')}>
        <Copy size={14} /> 复制全部恢复码
      </button>
      <button className="sh-btn min-h-11" onClick={dismiss}>完成</button>
    </div> : <form className="flex flex-col gap-3" onSubmit={(event) => void submit(event)} aria-busy={busy}>
      {action.kind === 'enable' ? <>
        <p className="text-sm">使用验证器扫描二维码，或手动添加密钥，再输入验证器显示的 6 位验证码。</p>
        <img className="block mx-auto rounded-lg w-48 h-48" width={192} height={192} alt="ShipHub 两步验证绑定二维码"
          src={`data:image/png;base64,${action.setup.qr_png_base64}`} />
        <label className="text-xs font-semibold" htmlFor="setup-secret">手动密钥</label>
        <input id="setup-secret" className="sh-input font-mono min-h-11" readOnly value={action.setup.secret} />
        <button className="sh-btn min-h-11" type="button" onClick={() => void copy(action.setup.secret, '已复制手动密钥。')}>
          <Copy size={14} /> 复制手动密钥
        </button>
        <label className="text-xs font-semibold" htmlFor="setup-code">6 位验证码</label>
        <input autoFocus id="setup-code" name="otp" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}"
          className="sh-input font-mono min-h-11" maxLength={6} required value={code} onChange={(event) => setCode(event.target.value)} />
      </> : <>
        <input name="username" autoComplete="username" hidden readOnly value={profile.username} />
        <label className="text-xs font-semibold" htmlFor="security-password">当前密码</label>
        <input autoFocus id="security-password" name="current-password" type="password" autoComplete="current-password" required
          className="sh-input min-h-11" value={password} onChange={(event) => setPassword(event.target.value)} />
        {action.kind === 'password' && <>
          <label className="text-xs font-semibold" htmlFor="new-password">新密码</label>
          <input id="new-password" name="new-password" type="password" autoComplete="new-password" required
            aria-describedby="new-password-hint" className="sh-input min-h-11" value={newPassword} onChange={(event) => setNewPassword(event.target.value)} />
          <p id="new-password-hint" className="text-xs" style={{ color: 'var(--text-muted)' }}>至少 8 个字符，最多 72 字节。</p>
        </>}
      </>}
      <ResourceNotice error={error} />
      <button className={`sh-btn min-h-11 ${action.kind === 'disable' ? 'sh-btn-danger' : 'sh-btn-primary'}`} disabled={busy}>
        {busy ? '正在提交…' : action.kind === 'enable' ? '确认绑定' : action.kind === 'disable' ? '确认关闭' : '保存密码'}
      </button>
    </form>}
    {copyStatus && <p role="status" className="mt-3 text-sm">{copyStatus}</p>}
  </dialog>;
}
