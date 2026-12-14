'use client';
import { useEffect, useRef, useState } from 'react';
import Shell, { Modal } from '@/components/Shell';
import { api, ago, dur, wsURL } from '@/lib/api';

type Build = { number: number; result: string | null; timestamp: number; duration: number; building: boolean };
type Job = { name: string; color: string; lastBuild?: Build | null; category: string; jobs?: Job[] };
type Param = { name: string; type: string; default: any; choices?: string[]; description: string };

function colorStatus(c?: string, b?: Build | null): { cls: string; label: string } {
  if (b?.building || c?.endsWith('_anime')) return { cls: 'warn', label: 'Running' };
  const r = b?.result || '';
  if (r === 'SUCCESS' || c === 'blue') return { cls: 'ok', label: 'Success' };
  if (r === 'FAILURE' || c === 'red') return { cls: 'fail', label: 'Failed' };
  if (r === 'ABORTED' || c === 'aborted') return { cls: 'none', label: 'Aborted' };
  if (r === 'UNSTABLE' || c === 'yellow') return { cls: 'warn', label: 'Unstable' };
  return { cls: 'none', label: b ? r || '—' : 'Not built' };
}

function Console({ svc, job, n }: { svc: string; job: string; n: number }) {
  const [text, setText] = useState('');
  const [done, setDone] = useState(false);
  const box = useRef<HTMLPreElement>(null);
  useEffect(() => {
    setText(''); setDone(false);
    const ws = new WebSocket(wsURL(`/jenkins/services/${encodeURIComponent(svc)}/jobs/${encodeURIComponent(job)}/builds/${n}/console`));
    ws.onmessage = ev => {
      const m = JSON.parse(ev.data);
      if (m.type === 'text') setText(t => (t + m.text).slice(-400000));
      if (m.type === 'end') setDone(true);
      if (m.type === 'error') setText(t => t + '\n[error] ' + m.error);
    };
    return () => ws.close();
  }, [svc, job, n]);
  useEffect(() => { if (box.current) box.current.scrollTop = box.current.scrollHeight; }, [text]);
  return <div>
    <div className="row small muted" style={{ marginBottom: 6 }}>Console output {done ? '· finished' : '· streaming'}</div>
    <pre ref={box} className="code" style={{ height: 360 }}>{text || 'Waiting for output…'}</pre>
  </div>;
}

function Rollout({ svc }: { svc: string }) {
  const [deps, setDeps] = useState<any[]>([]);
  const [sel, setSel] = useState(0);
  const [st, setSt] = useState<any>(null);
  const [err, setErr] = useState('');
  useEffect(() => { api(`/jenkins/services/${encodeURIComponent(svc)}/deployments`).then(d => { setDeps(d); setSel(0); }).catch(() => setDeps([])); }, [svc]);
  const d = deps[sel];
  useEffect(() => {
    if (!d) { setSt(null); return; }
    let stop = false;
    const load = () => api(`/clusters/${d.cluster_id}/namespaces/${d.namespace}/deployments/${d.name}/rollout`).then(r => { if (!stop) { setSt(r); setErr(''); } }).catch(e => setErr(e.message));
    load();
    const t = setInterval(load, 3000);
    return () => { stop = true; clearInterval(t); };
  }, [d]);
  const stateCls: Record<string, string> = { completed: 'ok', rolling_out: 'warn', stuck: 'fail' };
  return <section className="panel">
    <div className="panel-h"><h2>Rollout</h2><div className="spacer" />
      {deps.length > 1 && <select className="input" style={{ height: 28 }} value={sel} onChange={e => setSel(Number(e.target.value))}>{deps.map((x, i) => <option key={i} value={i}>{x.cluster_name}/{x.namespace}/{x.name}</option>)}</select>}
    </div>
    <div className="panel-b" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
      {!d && <div className="muted small">No Deployment is mapped to this service. Add the annotation <span className="mono">devconsole/jenkins-job: &quot;{svc}&quot;</span> to its Deployment.</div>}
      {err && <div className="err">{err}</div>}
      {d && st && <>
        <div className="row"><span className={'badge ' + stateCls[st.state]}><span className={'dot ' + stateCls[st.state]} />{st.state.replace('_', ' ')}</span>
          <span className="small muted">{d.cluster_name} · {d.namespace}/{d.name}</span></div>
        <div className="small">{st.message}</div>
        <div className="row small muted">updated {st.updated}/{st.desired} · available {st.available} · ready {st.ready}{st.build && <> · build <span className="mono">{st.build}</span></>}</div>
        {st.replica_sets.map((rs: any) => <div key={rs.name} className="row small" style={{ flexWrap: 'nowrap' }}>
          <span className={'badge ' + (rs.current ? 'ok' : '')}>{rs.current ? 'new' : 'old'}</span>
          <span className="mono" style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis' }} title={rs.images.join(', ')}>{rs.hash} · {rs.images[0]?.split('/').pop()}</span>
          <span>{rs.ready}/{rs.desired}</span></div>)}
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>{st.pods.map((p: any) => <div key={p.name} className="row small" style={{ flexWrap: 'nowrap' }}>
          <span className={'dot ' + p.status} /><span className="mono" style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis' }}>{p.name}</span><span className="muted">{p.reason}</span></div>)}</div>
      </>}
    </div>
  </section>;
}

function JenkinsInner() {
  const [status, setStatus] = useState<any>(null);
  const [services, setServices] = useState<Job[]>([]);
  const [svc, setSvc] = useState('');
  const [jobs, setJobs] = useState<Job[]>([]);
  const [cat, setCat] = useState('branch');
  const [job, setJob] = useState('');
  const [detail, setDetail] = useState<{ builds: Build[]; params: Param[] } | null>(null);
  const [build, setBuild] = useState(0);
  const [stages, setStages] = useState<any>(null);
  const [err, setErr] = useState('');
  const [msg, setMsg] = useState('');
  const [form, setForm] = useState<Record<string, string> | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api('/jenkins/status').then(s => {
      setStatus(s);
      if (!s.configured) return;
      api<Job[]>('/jenkins/services').then(list => {
        setServices(list);
        const want = new URLSearchParams(location.search).get('svc');
        setSvc(list.find(x => x.name === want)?.name || list[0]?.name || '');
      }).catch(e => setErr(e.message));
    }).catch(e => setErr(e.message));
  }, []);

  const loadJobs = () => svc && api<Job[]>(`/jenkins/services/${encodeURIComponent(svc)}/jobs`).then(j => { setJobs(j); setErr(''); }).catch(e => setErr(e.message));
  useEffect(() => { setJobs([]); setJob(''); loadJobs(); const t = setInterval(loadJobs, 15000); return () => clearInterval(t); /* eslint-disable-next-line */ }, [svc]);

  const loadDetail = () => svc && job && api(`/jenkins/services/${encodeURIComponent(svc)}/jobs/${encodeURIComponent(job)}`).then(d => { setDetail(d); setBuild(b => b || d.builds[0]?.number || 0); }).catch(e => setErr(e.message));
  useEffect(() => { setDetail(null); setBuild(0); loadDetail(); const t = setInterval(loadDetail, 8000); return () => clearInterval(t); /* eslint-disable-next-line */ }, [svc, job]);

  useEffect(() => {
    if (!build || !job) { setStages(null); return; }
    let stop = false;
    const load = () => api(`/jenkins/services/${encodeURIComponent(svc)}/jobs/${encodeURIComponent(job)}/builds/${build}/stages`).then(s => !stop && setStages(s)).catch(() => !stop && setStages(null));
    load();
    const t = setInterval(load, 3000);
    return () => { stop = true; clearInterval(t); };
  }, [svc, job, build]);

  const openBuild = () => {
    const f: Record<string, string> = {};
    (detail?.params || []).filter(p => p.name !== 'TRIGGERED_BY').forEach(p => { f[p.name] = p.default === undefined || p.default === null ? '' : String(p.default); });
    setForm(f);
  };
  const trigger = async () => {
    setBusy(true); setMsg('');
    try {
      const r = await api(`/jenkins/services/${encodeURIComponent(svc)}/jobs/${encodeURIComponent(job)}/build`, { method: 'POST', body: { params: form } });
      setForm(null);
      setMsg(r.build ? `Build #${r.build} started.` : 'Build queued.');
      if (r.build) setBuild(r.build);
      loadDetail();
    } catch (e: any) { setMsg(e.message); } finally { setBusy(false); }
  };
  const act = async (path: string, ok: string) => {
    setMsg('');
    try { await api(path, { method: 'POST' }); setMsg(ok); } catch (e: any) { setMsg(e.message); }
  };

  if (status && !status.configured) return <div className="note">Jenkins is not configured. An administrator can add it under <b>Administration → Integrations</b>, or set <span className="mono">JENKINS_URL</span>, <span className="mono">JENKINS_USER</span> and the API token secret on the deployment.</div>;

  const visible = jobs.filter(j => j.category === cat);
  const counts = { branch: jobs.filter(j => j.category === 'branch').length, pr: jobs.filter(j => j.category === 'pr').length, tag: jobs.filter(j => j.category === 'tag').length };
  const cur = detail?.builds.find(b => b.number === build);

  return (
    <>
      <div className="row" style={{ justifyContent: 'space-between', alignItems: 'flex-end' }}>
        <div><div className="eyebrow">multibranch · {status?.url?.replace(/^https?:\/\//, '')}</div><h1 className="title">{svc || 'Jenkins pipelines'}</h1></div>
        <div className="row">
          {status && <span className="badge"><span className={'dot ' + (status.connected ? 'ok' : 'fail')} />{status.connected ? `Jenkins ${status.version || ''}` : 'Jenkins unreachable'}</span>}
          {svc && <button className="btn" onClick={() => act(`/jenkins/services/${encodeURIComponent(svc)}/scan`, 'Repository scan triggered.')}>Scan repository</button>}
        </div>
      </div>
      {err && <div className="err">{err}</div>}
      {msg && <div className="note">{msg}</div>}
      <div style={{ display: 'flex', gap: 16, flexWrap: 'wrap', alignItems: 'flex-start' }}>
        <section className="panel" style={{ flex: '0 0 240px', padding: 8 }}>
          <div className="small muted" style={{ padding: '6px 10px' }}>Services</div>
          {services.map(s => { const st = colorStatus(s.color); return <button key={s.name} className={'list-item ' + (svc === s.name ? 'on' : '')} onClick={() => setSvc(s.name)}>
            <span className={'dot ' + st.cls} /><span style={{ flex: 1 }}>{s.name}</span><span className="small muted">{s.jobs?.length || 0}</span></button>; })}
          {services.length === 0 && <div className="small muted" style={{ padding: 10 }}>No Multibranch projects found.</div>}
        </section>
        <div style={{ flex: '999 1 600px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: 16 }}>
          <section className="panel">
            <div className="tabs">{(['branch', 'pr', 'tag'] as const).map(c => <button key={c} className={cat === c ? 'on' : ''} onClick={() => setCat(c)}>
              {c === 'branch' ? 'Branches' : c === 'pr' ? 'Pull requests' : 'Tags'} <span className="badge">{counts[c]}</span></button>)}</div>
            <div className="scroll-x"><table className="tbl">
              <thead><tr><th>Name</th><th>Status</th><th>Last build</th><th>Duration</th><th>When</th></tr></thead>
              <tbody>{visible.map(j => { const st = colorStatus(j.color, j.lastBuild); return <tr key={j.name} className={job === j.name ? 'sel' : ''} style={{ cursor: 'pointer' }} onClick={() => setJob(j.name)}>
                <td className="mono">{j.name}</td><td><span className={'badge ' + st.cls}><span className={'dot ' + st.cls} />{st.label}</span></td>
                <td>{j.lastBuild ? '#' + j.lastBuild.number : '—'}</td><td className="muted">{dur(j.lastBuild?.duration || 0)}</td><td className="muted">{ago(j.lastBuild?.timestamp)}</td></tr>; })}
                {visible.length === 0 && <tr><td colSpan={5} className="muted">Nothing here.</td></tr>}</tbody>
            </table></div>
          </section>
          {job && <section className="panel">
            <div className="panel-h">
              <h2 className="mono">{job}</h2>
              <select className="input" style={{ height: 28 }} aria-label="Build" value={build} onChange={e => setBuild(Number(e.target.value))}>
                {detail?.builds.map(b => <option key={b.number} value={b.number}>#{b.number} · {b.building ? 'running' : (b.result || '').toLowerCase()} · {ago(b.timestamp)}</option>)}
              </select>
              <div className="spacer" />
              {cur?.building && <button className="btn danger" onClick={() => act(`/jenkins/services/${encodeURIComponent(svc)}/jobs/${encodeURIComponent(job)}/builds/${build}/abort`, `Abort requested for #${build}.`)}>Abort</button>}
              <button className="btn primary" onClick={openBuild} disabled={!detail}>Build with parameters</button>
            </div>
            <div className="panel-b" style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
              {stages ? <div>
                <div className="row small muted" style={{ marginBottom: 8 }}>Stage view · #{build} · {stages.status}{stages.waiting_input && <span className="badge warn">Waiting for approval in Jenkins</span>}</div>
                <div className="stage">{stages.stages.map((s: any) => <div key={s.id} className={'s ' + s.status}>
                  <div style={{ fontWeight: 500 }}>{s.name}</div><div className="small muted">{s.status.replace(/_/g, ' ').toLowerCase()} · {dur(s.durationMillis)}</div></div>)}
                  {stages.stages.length === 0 && <div className="small muted">No stages reported (is the Pipeline Stage View plugin installed?).</div>}</div>
              </div> : build ? <div className="small muted">Loading stages…</div> : <div className="small muted">No builds yet.</div>}
              {build > 0 && <Console svc={svc} job={job} n={build} />}
            </div>
          </section>}
        </div>
        {svc && <div style={{ flex: '1 1 300px', minWidth: 0 }}><Rollout svc={svc} /></div>}
      </div>
      {form && <Modal title={`Build ${svc} / ${job}`} onClose={() => setForm(null)}>
        {(detail?.params || []).filter(p => p.name !== 'TRIGGERED_BY').map(p => <div key={p.name} className="field">
          <label htmlFor={'p-' + p.name}>{p.name} <span className="muted small">{p.description}</span></label>
          {p.choices?.length ? <select id={'p-' + p.name} className="input" value={form[p.name]} onChange={e => setForm({ ...form, [p.name]: e.target.value })}>{p.choices.map(c => <option key={c}>{c}</option>)}</select>
            : p.type.includes('Boolean') ? <label className="chk"><input id={'p-' + p.name} type="checkbox" checked={form[p.name] === 'true'} onChange={e => setForm({ ...form, [p.name]: String(e.target.checked) })} />{p.name}</label>
              : <input id={'p-' + p.name} className="input" value={form[p.name]} onChange={e => setForm({ ...form, [p.name]: e.target.value })} />}
        </div>)}
        {(detail?.params || []).length === 0 && <div className="muted">This job has no parameters.</div>}
        <div className="small muted">TRIGGERED_BY is added automatically with your email; the trigger is recorded in the audit log.</div>
        <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn" onClick={() => setForm(null)}>Cancel</button><button className="btn primary" disabled={busy} onClick={trigger}>{busy ? 'Starting…' : 'Build'}</button></div>
      </Modal>}
    </>
  );
}

export default function JenkinsPage() {
  return <Shell title="Jenkins pipelines" section="CI/CD" needsNs={false}><JenkinsInner /></Shell>;
}
