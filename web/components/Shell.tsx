'use client';
import { createContext, useCallback, useContext, useEffect, useState, ReactNode } from 'react';
import { usePathname, useRouter } from 'next/navigation';
import Link from 'next/link';
import { api, setCSRF } from '@/lib/api';

export type Cluster = { id: number; name: string; environment: string; color: string; status: string; status_message: string };
export type Namespace = { name: string; permissions: string[] };
export type Me = {
  user: { id: number; email: string; name: string; role: string; mfa_enabled: boolean };
  csrf_token: string; session_expires_at: string; idle_timeout_seconds: number;
  jenkins: { configured: boolean; url?: string; source: string };
};

type Ctx = {
  me: Me; clusters: Cluster[]; cluster?: Cluster; namespaces: Namespace[]; ns: string;
  setCluster: (id: number) => void; setNs: (ns: string) => void; can: (p: string) => boolean;
};
const AppCtx = createContext<Ctx | null>(null);
export function useApp() { return useContext(AppCtx)!; }

const Icon = {
  topo: <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><circle cx="5" cy="12" r="2"/><circle cx="19" cy="5" r="2"/><circle cx="19" cy="19" r="2"/><path d="M7 12h4l6-6M11 12l6 6"/></svg>,
  pods: <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinejoin="round"><path d="M12 3l8 4.5v9L12 21l-8-4.5v-9z"/><path d="M12 12l8-4.5M12 12v9M12 12L4 7.5"/></svg>,
  logs: <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M4 6h16M4 12h10M4 18h13"/></svg>,
  jenkins: <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><circle cx="6" cy="6" r="2"/><circle cx="18" cy="18" r="2"/><path d="M6 8v4a4 4 0 004 4h6"/></svg>,
  admin: <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M12 3l7 3v5c0 5-3.5 8.5-7 10-3.5-1.5-7-5-7-10V6z"/></svg>,
  user: <svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><circle cx="12" cy="8" r="4"/><path d="M4 21c1.5-4 4.5-6 8-6s6.5 2 8 6"/></svg>,
};

export function Logo() {
  return <div className="brand-logo"><svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="#0A0C10" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round"><path d="M12 3l8 4.5v9L12 21l-8-4.5v-9z"/></svg></div>;
}

const NAV = [
  { h: 'Workloads' },
  { href: '/topology/', label: 'Topology', icon: Icon.topo },
  { href: '/pods/', label: 'Pods & Exec', icon: Icon.pods },
  { href: '/logs/', label: 'Live logs', icon: Icon.logs },
  { h: 'CI/CD' },
  { href: '/jenkins/', label: 'Jenkins pipelines', icon: Icon.jenkins },
  { h: 'Account' },
  { href: '/account/', label: 'Security', icon: Icon.user },
];

export default function Shell({ title, section, children, needsNs = true }: { title: string; section: string; children: ReactNode; needsNs?: boolean }) {
  const [me, setMe] = useState<Me | null>(null);
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [clusterId, setClusterId] = useState<number>(0);
  const [namespaces, setNamespaces] = useState<Namespace[]>([]);
  const [ns, setNsState] = useState('');
  const [err, setErr] = useState('');
  const path = usePathname();
  const router = useRouter();

  useEffect(() => {
    (async () => {
      try {
        const m = await api<Me>('/me');
        setCSRF(m.csrf_token);
        setMe(m);
        const cs = await api<Cluster[]>('/clusters');
        setClusters(cs);
        const q = new URLSearchParams(location.search);
        const want = Number(q.get('cluster') || localStorage.getItem('dc.cluster') || 0);
        setClusterId(cs.find(c => c.id === want)?.id || cs[0]?.id || 0);
      } catch (e: any) { if (e.status !== 401) setErr(e.message); }
    })();
  }, []);

  useEffect(() => {
    if (!clusterId) return;
    localStorage.setItem('dc.cluster', String(clusterId));
    setNamespaces([]);
    api<Namespace[]>(`/clusters/${clusterId}/namespaces`).then(list => {
      setNamespaces(list);
      const q = new URLSearchParams(location.search);
      const want = q.get('ns') || localStorage.getItem('dc.ns.' + clusterId) || '';
      setNsState(list.find(n => n.name === want)?.name || list.find(n => n.name === 'default')?.name || list[0]?.name || '');
    }).catch(e => setErr(e.message));
  }, [clusterId]);

  const setNs = useCallback((n: string) => {
    setNsState(n);
    if (clusterId) localStorage.setItem('dc.ns.' + clusterId, n);
  }, [clusterId]);

  const logout = async () => {
    try { await api('/auth/logout', { method: 'POST' }); } catch {}
    router.replace('/login/');
  };

  if (!me) {
    return <div className="auth-wrap">{err ? <div className="err">{err}</div> : <span className="muted">Loading…</span>}</div>;
  }
  const cluster = clusters.find(c => c.id === clusterId);
  const perms = namespaces.find(n => n.name === ns)?.permissions || [];
  const ctx: Ctx = { me, clusters, cluster, namespaces, ns, setCluster: setClusterId, setNs, can: p => perms.includes(p) };
  const initials = (me.user.name || me.user.email).split(/[\s@.]+/).filter(Boolean).slice(0, 2).map(s => s[0]!.toUpperCase()).join('');

  return (
    <AppCtx.Provider value={ctx}>
      <div className="app">
        <aside className="side">
          <div className="brand"><Logo /><div><div style={{ fontWeight: 600, fontSize: 14 }}>Dev Console</div><div className="small muted">Developer Platform</div></div></div>
          <label style={{ display: 'flex', alignItems: 'center', gap: 10, padding: '8px 12px', background: 'var(--input)', border: '1px solid var(--line2)', borderRadius: 10 }}>
            <span className={'dot ' + (cluster?.status === 'connected' ? 'ok' : cluster ? 'warn' : 'none')} />
            <span style={{ flex: 1, minWidth: 0 }}>
              <span className="small muted" style={{ display: 'block' }}>Cluster</span>
              <select aria-label="Cluster" value={clusterId} onChange={e => setClusterId(Number(e.target.value))}
                style={{ width: '100%', background: 'transparent', border: 0, outline: 'none', fontWeight: 500, padding: 0 }}>
                {clusters.length === 0 && <option value={0}>No cluster assigned</option>}
                {clusters.map(c => <option key={c.id} value={c.id} style={{ background: '#121620' }}>{c.name}</option>)}
              </select>
            </span>
          </label>
          {cluster && <div className="row" style={{ marginTop: -12, padding: '0 6px' }}><span className={'badge ' + cluster.environment}>{cluster.environment}</span></div>}
          <nav className="nav" aria-label="Main">
            {NAV.map((n, i) => n.h ? <div key={i} className="nav-h">{n.h}</div> :
              <Link key={n.href} href={n.href!} className={path?.startsWith(n.href!.replace(/\/$/, '')) ? 'active' : ''}>{n.icon}{n.label}</Link>)}
            {me.user.role === 'admin' && <>
              <div className="nav-h">Admin</div>
              <Link href="/admin/" className={path?.startsWith('/admin') ? 'active' : ''}>{Icon.admin}Administration</Link>
            </>}
          </nav>
          <div style={{ marginTop: 'auto', padding: 12, border: '1px solid var(--line)', borderRadius: 10, display: 'flex', flexDirection: 'column', gap: 4 }}>
            <div className="row" style={{ gap: 8, fontSize: 12, fontWeight: 500 }}>
              <span className={'dot ' + (me.jenkins.configured ? 'ok' : 'none')} />{me.jenkins.configured ? 'Jenkins configured' : 'Jenkins not configured'}
            </div>
            {me.jenkins.url && <div className="small muted mono" style={{ wordBreak: 'break-all' }}>{me.jenkins.url.replace(/^https?:\/\//, '')}</div>}
          </div>
        </aside>
        <main className="main">
          <header className="topbar">
            <div className="crumb">{section} <span style={{ padding: '0 6px' }}>/</span><b>{title}</b></div>
            <div className="spacer" />
            {needsNs && cluster && (
              <label className="btn" style={{ paddingRight: 6 }}>
                <span className="muted">Namespace</span>
                <select aria-label="Namespace" value={ns} onChange={e => setNs(e.target.value)} style={{ background: 'transparent', border: 0, outline: 'none' }}>
                  {namespaces.map(n => <option key={n.name} value={n.name} style={{ background: '#121620' }}>{n.name}</option>)}
                </select>
              </label>
            )}
            <details style={{ position: 'relative' }}>
              <summary aria-label="Account" style={{ listStyle: 'none', width: 34, height: 34, borderRadius: '50%', background: '#23304F', color: '#C7D6FF', fontSize: 12, fontWeight: 600, display: 'flex', alignItems: 'center', justifyContent: 'center', cursor: 'pointer' }}>{initials}</summary>
              <div className="panel" style={{ position: 'absolute', right: 0, top: 42, zIndex: 20, minWidth: 220, padding: 8, display: 'flex', flexDirection: 'column', gap: 2 }}>
                <div style={{ padding: '6px 10px' }}><div style={{ fontWeight: 500 }}>{me.user.name}</div><div className="small muted">{me.user.email} · {me.user.role}</div></div>
                <Link className="list-item" href="/account/">Security &amp; sessions</Link>
                <button className="list-item" onClick={logout}>Sign out</button>
              </div>
            </details>
          </header>
          <div className="content">
            {err && <div className="err">{err}</div>}
            {needsNs && clusters.length === 0 ? <div className="note">No cluster has been assigned to you yet. Ask an administrator to grant access.</div> : children}
          </div>
        </main>
      </div>
    </AppCtx.Provider>
  );
}

export function Modal({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  useEffect(() => {
    const h = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose(); };
    window.addEventListener('keydown', h);
    return () => window.removeEventListener('keydown', h);
  }, [onClose]);
  return (
    <div className="modal-bg" onMouseDown={e => { if (e.target === e.currentTarget) onClose(); }}>
      <div className="modal" role="dialog" aria-modal="true" aria-label={title}>
        <div className="panel-h"><h2>{title}</h2><div className="spacer" /><button className="btn sm ghost" onClick={onClose} aria-label="Close">✕</button></div>
        <div className="panel-b">{children}</div>
      </div>
    </div>
  );
}
