'use client';
import { useEffect, useState } from 'react';
import Link from 'next/link';
import dynamic from 'next/dynamic';
import Shell, { useApp } from '@/components/Shell';
import type { TermSession } from '@/components/Terminal';
import { api, age, bytes } from '@/lib/api';

const Terminal = dynamic(() => import('@/components/Terminal'), { ssr: false });

type Pod = { name: string; status: string; reason: string; ready: number; total: number; restarts: number; node: string; ip: string; owner: string;
  created: string; cpu_m: number; mem_bytes: number; has_metrics: boolean; containers: { name: string; image: string; last_terminated?: string }[] };

function PodsInner() {
  const { cluster, ns, can } = useApp();
  const [pods, setPods] = useState<Pod[]>([]);
  const [q, setQ] = useState('');
  const [err, setErr] = useState('');
  const [sessions, setSessions] = useState<TermSession[]>([]);
  const [active, setActive] = useState('');
  const [status, setStatus] = useState<Record<string, string>>({});

  useEffect(() => {
    if (!cluster || !ns) return;
    let stop = false;
    const load = () => api(`/clusters/${cluster.id}/namespaces/${ns}/pods`).then(r => { if (!stop) { setPods(r.pods); setErr(''); } }).catch(e => setErr(e.message));
    load();
    const t = setInterval(load, 10000);
    return () => { stop = true; clearInterval(t); };
  }, [cluster, ns]);

  const open = (p: Pod, container?: string, shell = 'auto') => {
    if (!cluster) return;
    const s: TermSession = { key: Math.random().toString(36).slice(2), clusterId: cluster.id, ns, pod: p.name,
      container: container || p.containers[0]?.name, shell, containers: p.containers.map(c => c.name) };
    setSessions(x => [...x, s]);
    setActive(s.key);
  };

  // deep link: /pods/?exec=<pod>
  useEffect(() => {
    const want = new URLSearchParams(location.search).get('exec');
    if (want && pods.length && can('exec') && !sessions.some(s => s.pod === want)) {
      const p = pods.find(p => p.name === want);
      if (p) open(p);
      history.replaceState(null, '', location.pathname);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pods]);

  const close = (k: string) => {
    setSessions(x => x.filter(s => s.key !== k));
    if (active === k) setActive(sessions.find(s => s.key !== k)?.key || '');
  };
  const cur = sessions.find(s => s.key === active);
  const filtered = pods.filter(p => !q || p.name.includes(q) || p.node.includes(q));

  return (
    <>
      <div className="row" style={{ justifyContent: 'space-between', alignItems: 'flex-end' }}>
        <div><div className="eyebrow">pods · {ns}</div><h1 className="title">Pods &amp; Exec</h1></div>
        <input className="input" aria-label="Filter pods" placeholder="Filter pods" value={q} onChange={e => setQ(e.target.value)} style={{ width: 240 }} />
      </div>
      {err && <div className="err">{err}</div>}
      <section className="panel">
        <div className="scroll-x">
          <table className="tbl">
            <thead><tr><th>Pod</th><th>Status</th><th>Ready</th><th>Restarts</th><th>CPU</th><th>Memory</th><th>Node</th><th>Age</th><th style={{ textAlign: 'right' }}>Actions</th></tr></thead>
            <tbody>
              {filtered.map(p => <tr key={p.name} className={cur?.pod === p.name ? 'sel' : ''}>
                <td><div className="mono" style={{ fontSize: 12 }}>{p.name}</div><div className="small muted">{p.owner}</div></td>
                <td><span className={'badge ' + p.status}><span className={'dot ' + p.status} />{p.reason}</span></td>
                <td>{p.ready}/{p.total}</td>
                <td style={{ color: p.restarts ? 'var(--warn)' : undefined }} title={p.containers.map(c => c.last_terminated).filter(Boolean).join(', ')}>{p.restarts}</td>
                <td className="mono">{p.has_metrics ? p.cpu_m + 'm' : '—'}</td>
                <td className="mono">{p.has_metrics ? bytes(p.mem_bytes) : '—'}</td>
                <td className="muted">{p.node}</td>
                <td className="muted">{age(p.created)}</td>
                <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
                  <Link className="btn sm" href={`/logs/?pod=${encodeURIComponent(p.name)}`} aria-disabled={!can('logs')} style={!can('logs') ? { pointerEvents: 'none', opacity: .5 } : {}}>Logs</Link>{' '}
                  <button className="btn sm" disabled={!can('exec') || p.status === 'none'} onClick={() => open(p)}>Exec</button>
                </td>
              </tr>)}
              {filtered.length === 0 && <tr><td colSpan={9} className="muted">No pods.</td></tr>}
            </tbody>
          </table>
        </div>
      </section>
      {!can('exec') && <div className="note">You do not have <b>exec</b> permission in this namespace.</div>}
      {sessions.length > 0 && <section className="panel">
        <div className="tabs" role="tablist">
          {sessions.map(s => <button key={s.key} role="tab" aria-selected={s.key === active} className={s.key === active ? 'on' : ''} onClick={() => setActive(s.key)}>
            <span className={'dot ' + (status[s.key] === 'connected' ? 'ok' : status[s.key] === 'closed' ? 'none' : 'warn')} />
            <span className="mono small">{s.pod.length > 28 ? '…' + s.pod.slice(-26) : s.pod}/{s.container}</span>
            <span role="button" aria-label="Close session" tabIndex={0} onClick={e => { e.stopPropagation(); close(s.key); }} onKeyDown={e => e.key === 'Enter' && close(s.key)} className="muted">✕</span>
          </button>)}
        </div>
        {cur && <div className="row" style={{ padding: '10px 14px', borderBottom: '1px solid var(--line)' }}>
          <label className="row small muted">Container
            <select className="input" style={{ height: 28 }} value={cur.container} onChange={e => { const p = pods.find(p => p.name === cur.pod); if (p) { close(cur.key); open(p, e.target.value, cur.shell); } }}>
              {cur.containers.map(c => <option key={c}>{c}</option>)}</select></label>
          <label className="row small muted">Shell
            <select className="input" style={{ height: 28 }} value={cur.shell} onChange={e => { const p = pods.find(p => p.name === cur.pod); if (p) { close(cur.key); open(p, cur.container, e.target.value); } }}>
              {['auto', '/bin/bash', '/bin/sh', '/bin/ash'].map(c => <option key={c}>{c}</option>)}</select></label>
          <div className="spacer" />
          <span className="small muted">Session is recorded · idle timeout 15 min{cluster?.environment === 'production' ? ' · production guard on' : ''}</span>
          <button className="btn sm" onClick={() => { const p = pods.find(p => p.name === cur.pod); if (p) { close(cur.key); open(p, cur.container, cur.shell); } }}>Reconnect</button>
        </div>}
        {sessions.map(s => <Terminal key={s.key} s={s} active={s.key === active} onStatus={(k, st) => setStatus(x => ({ ...x, [k]: st }))} />)}
      </section>}
    </>
  );
}

export default function PodsPage() {
  return <Shell title="Pods & Exec" section="Workloads"><PodsInner /></Shell>;
}
