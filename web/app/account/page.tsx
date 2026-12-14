'use client';
import { useEffect, useState } from 'react';
import Shell, { useApp } from '@/components/Shell';
import { api, ago } from '@/lib/api';

function AccountInner() {
  const { me } = useApp();
  const [sessions, setSessions] = useState<any[]>([]);
  const [devices, setDevices] = useState<any[]>([]);
  const [pw, setPw] = useState({ current: '', new: '', confirm: '' });
  const [msg, setMsg] = useState('');
  const [codes, setCodes] = useState<string[]>([]);
  const reload = () => { api('/me/sessions').then(setSessions); api('/me/devices').then(setDevices); };
  useEffect(reload, []);
  const change = async () => {
    setMsg('');
    if (pw.new !== pw.confirm) { setMsg('Passwords do not match'); return; }
    try { await api('/me/password', { method: 'POST', body: { current: pw.current, new: pw.new } }); setPw({ current: '', new: '', confirm: '' }); setMsg('Password changed.'); }
    catch (e: any) { setMsg(e.message); }
  };
  return <>
    <div><div className="eyebrow">{me.user.email}</div><h1 className="title">Security</h1></div>
    {msg && <div className="note">{msg}</div>}
    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(360px, 1fr))', gap: 16 }}>
      <section className="panel"><div className="panel-h"><h2>Active sessions</h2></div>
        <table className="tbl"><tbody>{sessions.map(s => <tr key={s.id}><td><div>{s.device}{s.current && <span className="badge ok" style={{ marginLeft: 8 }}>this session</span>}</div><div className="small muted mono">{s.ip} · last seen {ago(s.last_seen_at)}</div></td>
          <td style={{ textAlign: 'right' }}>{!s.current && <button className="btn sm danger" onClick={async () => { await api(`/me/sessions/${s.id}`, { method: 'DELETE' }); reload(); }}>Revoke</button>}</td></tr>)}</tbody></table></section>
      <section className="panel"><div className="panel-h"><h2>Trusted devices</h2></div>
        <table className="tbl"><tbody>{devices.map(d => <tr key={d.id}><td><div>{d.label}</div><div className="small muted">trusted {ago(d.created_at)} · expires {new Date(d.expires_at).toLocaleDateString()}</div></td>
          <td style={{ textAlign: 'right' }}><button className="btn sm danger" onClick={async () => { await api(`/me/devices/${d.id}`, { method: 'DELETE' }); reload(); }}>Revoke</button></td></tr>)}
          {devices.length === 0 && <tr><td className="muted">No trusted devices. 2FA is asked at every sign-in.</td></tr>}</tbody></table></section>
      <section className="panel"><div className="panel-h"><h2>Change password</h2></div>
        <div className="panel-b" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <input className="input" type="password" aria-label="Current password" placeholder="Current password" autoComplete="current-password" value={pw.current} onChange={e => setPw({ ...pw, current: e.target.value })} />
          <input className="input" type="password" aria-label="New password" placeholder="New password (min 12, upper/lower/digit)" autoComplete="new-password" value={pw.new} onChange={e => setPw({ ...pw, new: e.target.value })} />
          <input className="input" type="password" aria-label="Confirm new password" placeholder="Confirm new password" autoComplete="new-password" value={pw.confirm} onChange={e => setPw({ ...pw, confirm: e.target.value })} />
          <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn primary" onClick={change}>Change password</button></div>
        </div></section>
      <section className="panel"><div className="panel-h"><h2>Backup codes</h2></div>
        <div className="panel-b" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <div className="small muted">Generating new codes invalidates all previous ones.</div>
          {codes.length > 0 && <div className="codes">{codes.map(c => <span key={c}>{c}</span>)}</div>}
          <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn" onClick={async () => { if (confirm('Replace all backup codes?')) { const r = await api('/me/backup-codes', { method: 'POST' }); setCodes(r.backup_codes); } }}>Generate new codes</button></div>
        </div></section>
    </div>
  </>;
}

export default function AccountPage() {
  return <Shell title="Security" section="Account" needsNs={false}><AccountInner /></Shell>;
}
