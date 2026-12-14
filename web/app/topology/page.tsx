'use client';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import Link from 'next/link';
import { ReactFlow, Background, Controls, Handle, Position, type Node as RFNode, type Edge as RFEdge, type NodeProps, useReactFlow, ReactFlowProvider } from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import Shell, { useApp, Modal } from '@/components/Shell';
import { api, ago, bytes, wsURL } from '@/lib/api';

type GNode = { id: string; kind: string; name: string; status: string; subtitle: string; info: string; meta?: any };
type Graph = { namespace: string; nodes: GNode[]; edges: { from: string; to: string }[]; updated_at: string };

const KIND_COLOR: Record<string, string> = {
  IngressRoute: '#F5B547', Ingress: '#F5B547', Service: '#4FD1C5', Deployment: '#5B8CFF', StatefulSet: '#5B8CFF',
  ReplicaSet: '#7C9CFF', HorizontalPodAutoscaler: '#A78BFA', ConfigMap: '#AEB5C5', Secret: '#FF8A8A', Pod: '#3DD68C',
};
const COL: Record<string, number> = { IngressRoute: 0, Ingress: 0, Service: 1, Deployment: 2, StatefulSet: 2, ReplicaSet: 3, Pod: 4, HorizontalPodAutoscaler: 2, ConfigMap: 2, Secret: 2 };
const SMALL = new Set(['HorizontalPodAutoscaler', 'ConfigMap', 'Secret']);
const COLW = 250;

function CardNode({ data, selected }: NodeProps) {
  const n = data.n as GNode;
  const dim = data.dim as boolean;
  if (SMALL.has(n.kind)) {
    return <div className={'tnode small ' + (selected ? 'selected' : '')} style={{ opacity: dim ? .3 : 1 }}>
      <Handle type="target" position={Position.Left} style={{ visibility: 'hidden' }} />
      <div className="mono small" style={{ color: 'var(--soft)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{n.subtitle || n.name}</div>
    </div>;
  }
  const isPod = n.kind === 'Pod';
  return (
    <div className={`tnode ${n.status} ${selected ? 'selected' : ''}`} style={{ opacity: dim ? .3 : 1 }}>
      <Handle type="target" position={Position.Left} style={{ background: '#3A4458', border: 0 }} />
      {!isPod && <div className="kind" style={{ color: KIND_COLOR[n.kind] }}>{n.kind.toUpperCase()}</div>}
      <div className={isPod ? 'row' : ''} style={isPod ? { gap: 8, flexWrap: 'nowrap' } : {}}>
        {isPod && <span className={'dot ' + n.status} />}
        <div className={isPod ? 'mono small' : 'name'} style={isPod ? { overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1 } : {}} title={n.name}>{n.name}</div>
      </div>
      {n.subtitle && <div className="sub" title={n.subtitle}>{n.subtitle}</div>}
      {n.info && <div className="info">{n.kind !== 'Pod' && n.status !== 'none' && <span className={'dot ' + n.status} />}<span style={{ color: n.status === 'warn' ? 'var(--warn)' : n.status === 'fail' ? 'var(--fail)' : undefined }}>{n.info}</span></div>}
      {(n.kind === 'Deployment' || n.kind === 'StatefulSet') && n.meta && <div style={{ marginTop: 8, display: 'flex', gap: 3 }}>
        {Array.from({ length: Math.min(Number(n.meta.desired) || 0, 12) }).map((_, i) => <span key={i} style={{ flex: 1, height: 4, borderRadius: 2, background: i < n.meta.ready ? 'var(--ok)' : 'var(--line2)' }} />)}
      </div>}
      <Handle type="source" position={Position.Right} style={{ background: '#3A4458', border: 0 }} />
    </div>
  );
}
const nodeTypes = { card: CardNode };

function layout(g: Graph): Record<string, { x: number; y: number }> {
  const pos: Record<string, { x: number; y: number }> = {};
  const byId = Object.fromEntries(g.nodes.map(n => [n.id, n]));
  const out: Record<string, string[]> = {}, inn: Record<string, string[]> = {};
  g.edges.forEach(e => { (out[e.from] ||= []).push(e.to); (inn[e.to] ||= []).push(e.from); });
  let y = 0;
  const workloads = g.nodes.filter(n => n.kind === 'Deployment' || n.kind === 'StatefulSet');
  for (const w of workloads) {
    const top = y;
    pos[w.id] = { x: 2 * COLW, y };
    let wy = y + 104;
    for (const a of (out[w.id] || []).map(id => byId[id]).filter(n => n && SMALL.has(n.kind) && !pos[n.id])) { pos[a.id] = { x: 2 * COLW, y: wy }; wy += 42; }
    let ry = y, py = y;
    const rss = (out[w.id] || []).map(id => byId[id]).filter(n => n && n.kind === 'ReplicaSet');
    const podsOf = (id: string) => (out[id] || []).map(i => byId[i]).filter(n => n && n.kind === 'Pod');
    if (rss.length) {
      for (const rs of rss) {
        pos[rs.id] = { x: 3 * COLW, y: Math.max(ry, py) };
        ry = pos[rs.id].y + 96;
        py = pos[rs.id].y;
        for (const p of podsOf(rs.id)) { pos[p.id] = { x: 4 * COLW, y: py }; py += 74; }
        py = Math.max(py, ry);
      }
    } else {
      for (const p of podsOf(w.id)) { pos[p.id] = { x: 3 * COLW, y: py }; py += 74; }
    }
    y = Math.max(wy, ry, py, top + 130) + 40;
  }
  // services: aligned with their targets
  for (const s of g.nodes.filter(n => n.kind === 'Service')) {
    const ys = (out[s.id] || []).map(t => pos[t]?.y).filter(v => v !== undefined) as number[];
    if (ys.length) pos[s.id] = { x: COLW, y: Math.min(...ys) };
  }
  // avoid overlapping services
  const svcs = g.nodes.filter(n => n.kind === 'Service' && pos[n.id]).sort((a, b) => pos[a.id].y - pos[b.id].y);
  for (let i = 1; i < svcs.length; i++) if (pos[svcs[i].id].y < pos[svcs[i - 1].id].y + 100) pos[svcs[i].id].y = pos[svcs[i - 1].id].y + 100;
  for (const s of g.nodes.filter(n => n.kind === 'Service' && !pos[n.id])) { pos[s.id] = { x: COLW, y }; y += 110; }
  const ings = g.nodes.filter(n => n.kind === 'IngressRoute' || n.kind === 'Ingress');
  let iy = -Infinity;
  for (const i of ings) {
    const ys = (out[i.id] || []).map(t => pos[t]?.y).filter(v => v !== undefined) as number[];
    let want = ys.length ? Math.min(...ys) : y;
    if (want < iy + 110) want = iy + 110;
    pos[i.id] = { x: 0, y: want }; iy = want;
  }
  // leftovers (standalone pods, orphan configmaps…)
  for (const n of g.nodes) if (!pos[n.id]) { pos[n.id] = { x: (COL[n.kind] ?? 4) * COLW, y }; y += SMALL.has(n.kind) ? 42 : 80; }
  return pos;
}

function Describe({ node, onAction }: { node: GNode; onAction: (a: string) => void }) {
  const { cluster, ns, can } = useApp();
  const [tab, setTab] = useState<'describe' | 'yaml' | 'events'>('describe');
  const [text, setText] = useState('');
  const [events, setEvents] = useState<any[] | null>(null);
  const [err, setErr] = useState('');
  const base = `/clusters/${cluster!.id}/namespaces/${ns}/resources/${node.kind.toLowerCase()}/${encodeURIComponent(node.name)}`;
  useEffect(() => {
    setErr(''); setText(''); setEvents(null);
    if (tab === 'describe') api(base + '/describe').then(r => setText(r.text)).catch(e => setErr(e.message));
    if (tab === 'yaml') api(base + '/yaml').then(r => setText(r.yaml)).catch(e => setErr(e.message));
    if (tab === 'events') api(base + '/events').then(setEvents).catch(e => setErr(e.message));
  }, [base, tab]);
  const kindArg = node.kind === 'HorizontalPodAutoscaler' ? 'hpa' : node.kind.toLowerCase();
  const cmd = `kubectl describe ${kindArg} ${node.name} -n ${ns}`;
  return (
    <aside className="panel" style={{ flex: '1 1 360px', minWidth: 0, padding: 18, display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="row" style={{ alignItems: 'flex-start', flexWrap: 'nowrap' }}>
        <div style={{ flex: 1, minWidth: 0 }}>
          <div className="mono" style={{ fontSize: 10, letterSpacing: '.08em', color: KIND_COLOR[node.kind] }}>{node.kind.toUpperCase()}</div>
          <h2 className="mono" style={{ margin: '4px 0 0', fontSize: 15, fontWeight: 600, wordBreak: 'break-all' }}>{node.name}</h2>
        </div>
        <button className="btn sm" onClick={() => navigator.clipboard?.writeText(cmd)} aria-label="Copy kubectl command">Copy cmd</button>
      </div>
      <div className="seg" style={{ display: 'flex' }}>
        {(['describe', 'yaml', 'events'] as const).map(t => <button key={t} className={tab === t ? 'on' : ''} style={{ flex: 1 }} onClick={() => setTab(t)}>
          {t === 'describe' ? 'Describe' : t === 'yaml' ? 'YAML' : `Events${events ? ' ' + events.length : ''}`}</button>)}
      </div>
      <div style={{ height: 420, overflow: 'auto' }}>
        {err && <div className="err">{err}</div>}
        {!err && tab !== 'events' && <pre className="code" style={{ minHeight: '100%' }}>{text || 'Loading…'}</pre>}
        {!err && tab === 'events' && (events === null ? <div className="muted">Loading…</div> : events.length === 0 ? <div className="muted">No recent events.</div> :
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>{events.map((e, i) =>
            <div key={i} style={{ display: 'flex', gap: 10 }}>
              <span className={'dot ' + (e.type === 'Warning' ? 'warn' : 'ok')} style={{ marginTop: 5, width: 6, height: 6, flexBasis: 6 }} />
              <span style={{ flex: 1 }}><span style={{ display: 'block', fontWeight: 500 }}>{e.reason}{e.count > 1 ? ` ×${e.count}` : ''}</span><span style={{ display: 'block', marginTop: 2, color: 'var(--soft)' }}>{e.message}</span></span>
              <span className="muted">{ago(e.last).replace(' ago', '')}</span>
            </div>)}</div>)}
      </div>
      <div className="small muted mono" style={{ wordBreak: 'break-all' }}>$ {cmd}</div>
      <div className="row">
        {node.kind === 'Deployment' && <>
          <button className="btn" style={{ flex: 1, justifyContent: 'center' }} disabled={!can('restart')} onClick={() => onAction('restart')}>Restart rollout</button>
          <button className="btn" style={{ flex: 1, justifyContent: 'center' }} disabled={!can('scale')} onClick={() => onAction('scale')}>Scale</button>
        </>}
        {node.kind === 'Pod' && <>
          <Link className="btn" style={{ flex: 1, justifyContent: 'center' }} href={`/logs/?pod=${encodeURIComponent(node.name)}`}>Stream logs</Link>
          <Link className="btn" style={{ flex: 1, justifyContent: 'center' }} href={`/pods/?exec=${encodeURIComponent(node.name)}`}>Exec</Link>
        </>}
        {node.kind === 'Service' && <Link className="btn" style={{ flex: 1, justifyContent: 'center' }} href="/pods/">View pods</Link>}
      </div>
    </aside>
  );
}

function TopologyInner() {
  const { cluster, ns, can } = useApp();
  const [graph, setGraph] = useState<Graph | null>(null);
  const [sel, setSel] = useState<string>('');
  const [view, setView] = useState<'graph' | 'tree'>('graph');
  const [q, setQ] = useState('');
  const [err, setErr] = useState('');
  const [live, setLive] = useState(false);
  const [pods, setPods] = useState<any[]>([]);
  const [modal, setModal] = useState<'' | 'restart' | 'scale'>('');
  const [replicas, setReplicas] = useState(1);
  const [msg, setMsg] = useState('');
  const rf = useReactFlow();
  const fitted = useRef('');

  useEffect(() => {
    if (!cluster || !ns) return;
    setGraph(null); setSel(''); setErr('');
    let closed = false, ws: WebSocket | null = null, retry: any;
    const connect = () => {
      ws = new WebSocket(wsURL(`/clusters/${cluster.id}/namespaces/${ns}/topology/watch`));
      ws.onopen = () => setLive(true);
      ws.onmessage = ev => { const m = JSON.parse(ev.data); if (m.type === 'graph') setGraph(m.graph); };
      ws.onclose = () => { setLive(false); if (!closed) retry = setTimeout(connect, 3000); };
    };
    api<Graph>(`/clusters/${cluster.id}/namespaces/${ns}/topology`).then(setGraph).catch(e => setErr(e.message));
    connect();
    return () => { closed = true; clearTimeout(retry); ws?.close(); };
  }, [cluster, ns]);

  useEffect(() => {
    if (!cluster || !ns) return;
    const load = () => api(`/clusters/${cluster.id}/namespaces/${ns}/pods`).then(r => setPods(r.pods)).catch(() => {});
    load();
    const t = setInterval(load, 15000);
    return () => clearInterval(t);
  }, [cluster, ns]);

  const byId = useMemo(() => Object.fromEntries((graph?.nodes || []).map(n => [n.id, n])), [graph]);
  const selNode = byId[sel];
  const deployment = selNode?.kind === 'Deployment' ? selNode : graph?.nodes.find(n => n.kind === 'Deployment');

  const { nodes, edges } = useMemo(() => {
    if (!graph) return { nodes: [] as RFNode[], edges: [] as RFEdge[] };
    const pos = layout(graph);
    const ql = q.toLowerCase();
    return {
      nodes: graph.nodes.map(n => ({ id: n.id, type: 'card', position: pos[n.id], data: { n, dim: !!ql && !n.name.toLowerCase().includes(ql) }, selected: n.id === sel, draggable: true })),
      edges: graph.edges.map(e => ({ id: e.from + '>' + e.to, source: e.from, target: e.to, type: 'smoothstep',
        style: { stroke: SMALL.has(byId[e.to]?.kind) ? '#2A3242' : '#3A4458', strokeDasharray: SMALL.has(byId[e.to]?.kind) ? '4 4' : undefined } })),
    };
  }, [graph, sel, q, byId]);

  useEffect(() => {
    if (graph && fitted.current !== graph.namespace) { fitted.current = graph.namespace; setTimeout(() => rf.fitView({ padding: 0.15 }), 50); }
  }, [graph, rf]);

  const depPods = pods.filter(p => deployment && byId['deployment/' + deployment.name] && graph?.edges.some(e => e.to === 'pod/' + p.name && (e.from === 'deployment/' + deployment.name || graph.edges.some(x => x.from === 'deployment/' + deployment.name && x.to === e.from))));
  const cpu = depPods.reduce((a, p) => a + p.cpu_m, 0), cpuLim = depPods.reduce((a, p) => a + p.containers.reduce((b: number, c: any) => b + (c.cpu_lim_m || c.cpu_req_m), 0), 0);
  const mem = depPods.reduce((a, p) => a + p.mem_bytes, 0), memLim = depPods.reduce((a, p) => a + p.containers.reduce((b: number, c: any) => b + (c.mem_lim || c.mem_req), 0), 0);

  const doAction = useCallback(async () => {
    if (!deployment || !cluster) return;
    setMsg('');
    try {
      if (modal === 'restart') await api(`/clusters/${cluster.id}/namespaces/${ns}/deployments/${deployment.name}/restart`, { method: 'POST' });
      else await api(`/clusters/${cluster.id}/namespaces/${ns}/deployments/${deployment.name}/scale`, { method: 'POST', body: { replicas } });
      setModal(''); setMsg(modal === 'restart' ? 'Rollout restart triggered.' : `Scaled to ${replicas}.`);
    } catch (e: any) { setMsg(e.message); }
  }, [modal, deployment, cluster, ns, replicas]);

  const openAction = (a: string) => { setMsg(''); setReplicas(Number(deployment?.meta?.desired ?? 1)); setModal(a as any); };

  return (
    <>
      <div className="row" style={{ alignItems: 'flex-end', justifyContent: 'space-between' }}>
        <div>
          <div className="eyebrow">{deployment ? 'deployment' : 'namespace'} · {ns}</div>
          <h1 className="title">{deployment?.name || ns}</h1>
        </div>
        <div className="row">
          <input className="input" aria-label="Search resources" placeholder="Search resources" value={q} onChange={e => setQ(e.target.value)} style={{ width: 220 }} />
          {deployment && <>
            <button className="btn" disabled={!can('restart')} onClick={() => openAction('restart')}>Restart rollout</button>
            <button className="btn" disabled={!can('scale')} onClick={() => openAction('scale')}>Scale</button>
            {deployment.meta?.jenkins_job && <Link className="btn primary" href={`/jenkins/?svc=${encodeURIComponent(deployment.meta.jenkins_job)}`}>Deploy via Jenkins</Link>}
          </>}
        </div>
      </div>
      {msg && <div className="note">{msg}</div>}
      {deployment && <div className="stats">
        <div className="stat"><div className="k">Replicas</div><div className="v">{deployment.meta.ready} / {deployment.meta.desired} <span style={{ fontSize: 12, fontWeight: 500, color: deployment.status === 'ok' ? 'var(--ok)' : 'var(--warn)' }}>{deployment.status === 'ok' ? 'Ready' : 'Progressing'}</span></div></div>
        <div className="stat"><div className="k">CPU usage</div><div className="v">{cpuLim ? Math.round(cpu / cpuLim * 100) + '%' : cpu + 'm'}{cpuLim ? <span className="muted" style={{ fontSize: 13 }}> · {cpu}m</span> : null}</div><div className="bar"><div style={{ width: (cpuLim ? Math.min(100, cpu / cpuLim * 100) : 0) + '%' }} /></div></div>
        <div className="stat"><div className="k">Memory</div><div className="v">{bytes(mem)} {memLim ? <span className="muted" style={{ fontSize: 13 }}>/ {bytes(memLim)}</span> : null}</div><div className="bar"><div style={{ width: (memLim ? Math.min(100, mem / memLim * 100) : 0) + '%', background: 'var(--purple)' }} /></div></div>
        <div className="stat"><div className="k">Last deploy</div><div className="v" style={{ fontSize: 16 }}>{deployment.meta.build ? <span className="mono">{deployment.meta.build}</span> : <span className="muted">rev {deployment.meta.revision || '—'}</span>}</div></div>
      </div>}
      {err && <div className="err">{err}</div>}
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 16 }}>
        <section className="panel" style={{ flex: '999 1 640px', minWidth: 0, display: 'flex', flexDirection: 'column' }}>
          <div className="panel-h">
            <h2>Deployment topology</h2>
            <div className="spacer" />
            <div className="seg"><button className={view === 'graph' ? 'on' : ''} onClick={() => setView('graph')}>Graph</button><button className={view === 'tree' ? 'on' : ''} onClick={() => setView('tree')}>Tree</button></div>
            <button className="btn sm" aria-label="Fit to view" onClick={() => rf.fitView({ padding: 0.15 })}>Fit</button>
          </div>
          {view === 'graph' ? <div className="topo-wrap">
            {graph && graph.nodes.length === 0 ? <div className="muted" style={{ padding: 24 }}>No workloads in this namespace.</div> :
              <ReactFlow nodes={nodes} edges={edges} nodeTypes={nodeTypes} onNodeClick={(_, n) => setSel(n.id)} onPaneClick={() => setSel('')}
                minZoom={0.2} maxZoom={1.5} proOptions={{ hideAttribution: true }} nodesConnectable={false}>
                <Background color="#1C2230" gap={18} />
                <Controls showInteractive={false} />
              </ReactFlow>}
          </div> : <div style={{ height: 560, overflow: 'auto', padding: 12 }}>
            {(graph?.nodes || []).filter(n => !q || n.name.includes(q)).sort((a, b) => (COL[a.kind] ?? 9) - (COL[b.kind] ?? 9) || a.name.localeCompare(b.name)).map(n =>
              <button key={n.id} className={'list-item ' + (sel === n.id ? 'on' : '')} onClick={() => setSel(n.id)} style={{ paddingLeft: 12 + (COL[n.kind] ?? 0) * 18 }}>
                <span className={'dot ' + n.status} /><span className="mono small" style={{ color: KIND_COLOR[n.kind], width: 110 }}>{n.kind}</span>
                <span style={{ flex: 1 }}>{n.name}</span><span className="muted small">{n.info}</span>
              </button>)}
          </div>}
          <div className="row small muted" style={{ gap: 16, padding: '12px 18px', borderTop: '1px solid var(--line)' }}>
            <span className="row" style={{ gap: 6 }}><span className="dot ok" />Running</span>
            <span className="row" style={{ gap: 6 }}><span className="dot warn" />Warning</span>
            <span className="row" style={{ gap: 6 }}><span className="dot fail" />Failed</span>
            <span style={{ marginLeft: 'auto' }}>{live ? 'Live (watch)' : 'Reconnecting…'} · updated {graph ? ago(graph.updated_at) : '—'}</span>
          </div>
        </section>
        {selNode ? <Describe key={selNode.id} node={selNode} onAction={openAction} /> :
          <aside className="panel" style={{ flex: '1 1 360px', minWidth: 0, padding: 18 }}><div className="muted">Click any card to describe it.</div></aside>}
      </div>
      {modal && deployment && <Modal title={modal === 'restart' ? 'Restart rollout' : 'Scale deployment'} onClose={() => setModal('')}>
        {modal === 'restart' ? <div>Restart all pods of <b className="mono">{deployment.name}</b> in <b>{ns}</b> with a rolling update?</div> :
          <div className="field"><label htmlFor="rep">Replicas for <span className="mono">{deployment.name}</span> (current {deployment.meta.desired})</label>
            <input id="rep" className="input" type="number" min={0} max={100} value={replicas} onChange={e => setReplicas(Number(e.target.value))} /></div>}
        {cluster?.environment === 'production' && <div className="note">⚠ This is a <b>production</b> cluster. The action is audited.</div>}
        {msg && <div className="err">{msg}</div>}
        <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn" onClick={() => setModal('')}>Cancel</button><button className="btn primary" onClick={doAction}>{modal === 'restart' ? 'Restart' : 'Scale'}</button></div>
      </Modal>}
    </>
  );
}

export default function TopologyPage() {
  return <Shell title="Topology" section="Workloads"><ReactFlowProvider><TopologyInner /></ReactFlowProvider></Shell>;
}
