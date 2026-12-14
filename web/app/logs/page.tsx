'use client';
import { useEffect, useMemo, useRef, useState } from 'react';
import Shell, { useApp } from '@/components/Shell';
import { api, wsURL } from '@/lib/api';

type Line = { ts: string; pod: string; container: string; level: string; msg: string };
const MAX_LINES = 10000;
const RENDER = 2500;
const LEVELS = ['ERROR', 'WARN', 'INFO', 'DEBUG'];

function LogsInner() {
  const { cluster, ns, can } = useApp();
  const [pods, setPods] = useState<{ name: string; owner: string; containers: { name: string }[] }[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [container, setContainer] = useState('*');
  const [previous, setPrevious] = useState(false);
  const [since, setSince] = useState(900);
  const [flush, setFlush] = useState(1000);
  const [levels, setLevels] = useState<string[]>(LEVELS);
  const [text, setText] = useState('');
  const [paused, setPaused] = useState(false);
  const [lines, setLines] = useState<Line[]>([]);
  const [dropped, setDropped] = useState(0);
  const [state, setState] = useState('idle');
  const [errs, setErrs] = useState<string[]>([]);
  const [follow, setFollow] = useState(true);
  const pausedRef = useRef(false);
  const pending = useRef<Line[]>([]);
  const box = useRef<HTMLDivElement>(null);
  pausedRef.current = paused;

  useEffect(() => {
    if (!cluster || !ns) return;
    api(`/clusters/${cluster.id}/namespaces/${ns}/pods`).then(r => {
      setPods(r.pods);
      const want = new URLSearchParams(location.search).get('pod');
      const names = r.pods.map((p: any) => p.name);
      setSelected(want && names.includes(want) ? [want] : names.slice(0, 1));
    }).catch(e => setErrs([e.message]));
  }, [cluster, ns]);

  const containers = useMemo(() => Array.from(new Set(pods.filter(p => selected.includes(p.name)).flatMap(p => p.containers.map(c => c.name)))), [pods, selected]);
  const owners = useMemo(() => Array.from(new Set(pods.map(p => p.owner).filter(Boolean))), [pods]);

  useEffect(() => {
    if (!cluster || !ns || selected.length === 0 || !can('logs')) return;
    setLines([]); setDropped(0); setErrs([]); setState('connecting');
    const q = new URLSearchParams({ pods: selected.join(','), container, previous: String(previous), flush: String(flush) });
    if (since > 0) q.set('sinceSeconds', String(since)); else q.set('tailLines', '500');
    const ws = new WebSocket(wsURL(`/clusters/${cluster.id}/namespaces/${ns}/logs?${q}`));
    ws.onopen = () => setState(previous ? 'loading previous instance' : 'streaming');
    ws.onmessage = ev => {
      const b = JSON.parse(ev.data);
      if (b.type === 'status') {
        if (b.errors) setErrs(e => [...e, ...b.errors]);
        if (b.message) setState(b.message);
        return;
      }
      if (b.dropped) setDropped(d => d + b.dropped);
      if (pausedRef.current) { pending.current.push(...b.lines); return; }
      setLines(l => { const n = l.concat(b.lines); return n.length > MAX_LINES ? n.slice(n.length - MAX_LINES) : n; });
    };
    ws.onclose = ev => setState(s => s === 'stream ended' ? s : ev.code === 1000 ? 'closed' : 'disconnected');
    return () => ws.close();
  }, [cluster, ns, selected, container, previous, since, flush, can]);

  useEffect(() => {
    if (!paused && pending.current.length) {
      const p = pending.current; pending.current = [];
      setLines(l => l.concat(p).slice(-MAX_LINES));
    }
  }, [paused]);

  const shown = useMemo(() => {
    const t = text.toLowerCase();
    const f = lines.filter(l => levels.includes(l.level) && (!t || l.msg.toLowerCase().includes(t) || l.pod.includes(t)));
    return f.slice(-RENDER);
  }, [lines, levels, text]);

  useEffect(() => { if (follow && box.current) box.current.scrollTop = box.current.scrollHeight; }, [shown, follow]);

  const toggle = (arr: string[], v: string) => arr.includes(v) ? arr.filter(x => x !== v) : [...arr, v];
  const download = () => {
    const a = document.createElement('a');
    a.href = URL.createObjectURL(new Blob([lines.map(l => `${l.ts} ${l.pod}/${l.container} ${l.level} ${l.msg}`).join('\n')], { type: 'text/plain' }));
    a.download = `logs-${ns}-${Date.now()}.log`; a.click();
  };

  if (!can('logs')) return <div className="note">You do not have <b>logs</b> permission in namespace <b>{ns}</b>.</div>;

  return (
    <>
      <div className="row" style={{ justifyContent: 'space-between', alignItems: 'flex-end' }}>
        <div><div className="eyebrow">logs · {ns}</div><h1 className="title">Live logs</h1></div>
        <div className="row">
          <span className="badge"><span className={'dot ' + (state === 'streaming' ? 'ok' : state === 'connecting' ? 'warn' : 'none')} />{state}</span>
          {dropped > 0 && <span className="badge warn" title="Lines dropped because the browser could not keep up">{dropped} dropped</span>}
        </div>
      </div>
      <section className="panel">
        <div className="panel-b" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div className="row">
            <span className="small muted">Workload</span>
            {owners.map(o => <button key={o} className="btn sm" onClick={() => setSelected(pods.filter(p => p.owner === o).map(p => p.name))}>{o.split('/')[1]}</button>)}
            <button className="btn sm ghost" onClick={() => setSelected(pods.map(p => p.name))}>All pods</button>
          </div>
          <div className="row" style={{ maxHeight: 92, overflow: 'auto' }}>
            {pods.map(p => <label key={p.name} className="chk badge" style={{ cursor: 'pointer', borderColor: selected.includes(p.name) ? 'var(--accent)' : undefined }}>
              <input type="checkbox" checked={selected.includes(p.name)} onChange={() => setSelected(s => toggle(s, p.name))} /><span className="mono">{p.name}</span></label>)}
          </div>
          <div className="row">
            <label className="row small muted">Container
              <select className="input" style={{ height: 30 }} value={container} onChange={e => setContainer(e.target.value)}>
                <option value="*">All containers</option>{containers.map(c => <option key={c}>{c}</option>)}</select></label>
            <label className="row small muted">Since
              <select className="input" style={{ height: 30 }} value={since} onChange={e => setSince(Number(e.target.value))}>
                <option value={300}>5 min</option><option value={900}>15 min</option><option value={3600}>1 hour</option><option value={21600}>6 hours</option><option value={0}>Last 500 lines</option></select></label>
            <label className="chk small"><input type="checkbox" checked={previous} onChange={e => setPrevious(e.target.checked)} />Previous instance</label>
            <label className="row small muted">Refresh
              <div className="seg">{[1000, 2000, 5000].map(f => <button key={f} className={flush === f ? 'on' : ''} onClick={() => setFlush(f)}>{f / 1000}s</button>)}</div></label>
            <div className="spacer" />
            <div className="seg">{LEVELS.map(l => <button key={l} className={levels.includes(l) ? 'on' : ''} onClick={() => setLevels(x => toggle(x, l))}><span className={'lv-' + l}>{l}</span></button>)}</div>
            <input className="input" style={{ height: 30, width: 200 }} aria-label="Filter text" placeholder="Filter text" value={text} onChange={e => setText(e.target.value)} />
            <button className="btn sm" onClick={() => setPaused(!paused)}>{paused ? `Resume (${pending.current.length})` : 'Pause'}</button>
            <button className="btn sm" onClick={() => { setLines([]); setDropped(0); }}>Clear</button>
            <button className="btn sm" onClick={download}>Download</button>
          </div>
          {errs.map((e, i) => <div key={i} className="err">{e}</div>)}
        </div>
        <div ref={box} className="logbox" onScroll={e => { const el = e.currentTarget; setFollow(el.scrollHeight - el.scrollTop - el.clientHeight < 40); }}>
          {shown.length === 0 && <div className="muted" style={{ padding: 14 }}>Waiting for log lines…</div>}
          {shown.map((l, i) => <div key={i} className="logline">
            <span className="muted">{new Date(l.ts).toLocaleTimeString()}</span>
            <span className={'lv-' + l.level}>{l.level}</span>
            <span className="muted" title={`${l.pod}/${l.container}`} style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{l.pod.slice(-16)}/{l.container}</span>
            <span>{l.msg}</span>
          </div>)}
        </div>
        <div className="row small muted" style={{ padding: '8px 14px', borderTop: '1px solid var(--line)' }}>
          {lines.length} lines buffered · showing last {shown.length}{!follow && <button className="btn sm" style={{ marginLeft: 'auto' }} onClick={() => setFollow(true)}>Jump to latest</button>}
        </div>
      </section>
    </>
  );
}

export default function LogsPage() {
  return <Shell title="Live logs" section="Workloads"><LogsInner /></Shell>;
}
