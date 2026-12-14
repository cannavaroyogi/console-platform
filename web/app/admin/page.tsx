'use client';
import { Fragment, useCallback, useEffect, useState } from 'react';
import Shell, { Modal, useApp } from '@/components/Shell';
import { api, ago, bytes } from '@/lib/api';

const PERMS = ['view', 'logs', 'exec', 'restart', 'scale', 'deploy'];

function useList<T>(path: string) {
  const [items, setItems] = useState<T[]>([]);
  const [err, setErr] = useState('');
  const reload = useCallback(() => { api(path).then(r => { setItems(Array.isArray(r) ? r : r.items); setErr(''); }).catch(e => setErr(e.message)); }, [path]);
  useEffect(() => { reload(); }, [reload]);
  return { items, err, reload };
}

function Users() {
  const { me } = useApp();
  const { items, err, reload } = useList<any>('/admin/users');
  const [edit, setEdit] = useState<any>(null);
  const [msg, setMsg] = useState('');
  const save = async () => {
    setMsg('');
    try {
      if (edit.id) {
        await api(`/admin/users/${edit.id}`, { method: 'PUT', body: { name: edit.name, role: edit.role, is_active: edit.is_active } });
        if (edit.password) await api(`/admin/users/${edit.id}/password`, { method: 'POST', body: { password: edit.password } });
      } else await api('/admin/users', { method: 'POST', body: { email: edit.email, name: edit.name, role: edit.role, password: edit.password } });
      setEdit(null); reload();
    } catch (e: any) { setMsg(e.message); }
  };
  const act = async (fn: () => Promise<any>, ok: string) => { try { await fn(); setMsg(ok); reload(); } catch (e: any) { setMsg(e.message); } };
  return <>
    <div className="row"><div className="spacer" /><button className="btn primary" onClick={() => setEdit({ role: 'developer', is_active: true })}>Add user</button></div>
    {(err || msg) && <div className={err ? 'err' : 'note'}>{err || msg}</div>}
    <section className="panel scroll-x"><table className="tbl"><thead><tr><th>User</th><th>Role</th><th>2FA</th><th>Status</th><th>Created</th><th></th></tr></thead>
      <tbody>{items.map(u => <tr key={u.id}>
        <td><div>{u.name}</div><div className="small muted">{u.email}</div></td>
        <td><span className="badge">{u.role}</span></td>
        <td>{u.mfa_enabled ? <span className="badge ok">enabled</span> : <span className="badge warn">pending</span>}</td>
        <td>{u.is_active ? (u.locked_until && Date.parse(u.locked_until) > Date.now() ? <span className="badge warn">locked</span> : <span className="badge ok">active</span>) : <span className="badge">disabled</span>}</td>
        <td className="muted">{ago(u.created_at)}</td>
        <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
          <button className="btn sm" onClick={() => setEdit({ ...u, password: '' })}>Edit</button>{' '}
          <button className="btn sm" disabled={!u.mfa_enabled} onClick={() => confirm(`Reset 2FA for ${u.email}? They must enroll again.`) && act(() => api(`/admin/users/${u.id}/reset-mfa`, { method: 'POST' }), '2FA reset.')}>Reset 2FA</button>{' '}
          <button className="btn sm danger" disabled={u.id === me.user.id} onClick={() => confirm(`Delete ${u.email}?`) && act(() => api(`/admin/users/${u.id}`, { method: 'DELETE' }), 'User removed.')}>Delete</button>
        </td></tr>)}</tbody></table></section>
    {edit && <Modal title={edit.id ? 'Edit user' : 'Add user'} onClose={() => setEdit(null)}>
      {!edit.id && <div className="field"><label htmlFor="u-email">Email</label><input id="u-email" className="input" type="email" value={edit.email || ''} onChange={e => setEdit({ ...edit, email: e.target.value })} /></div>}
      <div className="field"><label htmlFor="u-name">Name</label><input id="u-name" className="input" value={edit.name || ''} onChange={e => setEdit({ ...edit, name: e.target.value })} /></div>
      <div className="grid2">
        <div className="field"><label htmlFor="u-role">Role</label><select id="u-role" className="input" value={edit.role} onChange={e => setEdit({ ...edit, role: e.target.value })}><option value="developer">developer</option><option value="admin">admin</option></select></div>
        {edit.id && <div className="field"><label>Status</label><label className="chk"><input type="checkbox" checked={edit.is_active} onChange={e => setEdit({ ...edit, is_active: e.target.checked })} />Active</label></div>}
      </div>
      <div className="field"><label htmlFor="u-pw">{edit.id ? 'New password (optional)' : 'Initial password'}</label><input id="u-pw" className="input" type="password" autoComplete="new-password" value={edit.password || ''} onChange={e => setEdit({ ...edit, password: e.target.value })} />
        <span className="small muted">Min 12 characters with upper, lower case and a digit. The user enrolls 2FA at first sign-in.</span></div>
      {msg && <div className="err">{msg}</div>}
      <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn" onClick={() => setEdit(null)}>Cancel</button><button className="btn primary" onClick={save}>Save</button></div>
    </Modal>}
  </>;
}

function Groups() {
  const { items, err, reload } = useList<any>('/admin/groups');
  const users = useList<any>('/admin/users').items;
  const [edit, setEdit] = useState<any>(null);
  const [msg, setMsg] = useState('');
  const save = async () => {
    try {
      if (edit.id) await api(`/admin/groups/${edit.id}`, { method: 'PUT', body: { name: edit.name, members: edit.members } });
      else await api('/admin/groups', { method: 'POST', body: { name: edit.name, members: edit.members } });
      setEdit(null); reload();
    } catch (e: any) { setMsg(e.message); }
  };
  return <>
    <div className="row"><div className="spacer" /><button className="btn primary" onClick={() => setEdit({ name: '', members: [] })}>Add group</button></div>
    {err && <div className="err">{err}</div>}
    <section className="panel scroll-x"><table className="tbl"><thead><tr><th>Group</th><th>Members</th><th></th></tr></thead>
      <tbody>{items.map(g => <tr key={g.id}><td>{g.name}</td><td className="small">{g.members.map((m: number) => users.find(u => u.id === m)?.email).filter(Boolean).join(', ') || <span className="muted">—</span>}</td>
        <td style={{ textAlign: 'right' }}><button className="btn sm" onClick={() => setEdit({ ...g })}>Edit</button>{' '}
          <button className="btn sm danger" onClick={async () => { if (confirm('Delete group ' + g.name + '?')) { await api(`/admin/groups/${g.id}`, { method: 'DELETE' }); reload(); } }}>Delete</button></td></tr>)}</tbody></table></section>
    {edit && <Modal title={edit.id ? 'Edit group' : 'Add group'} onClose={() => setEdit(null)}>
      <div className="field"><label htmlFor="g-name">Name</label><input id="g-name" className="input" value={edit.name} onChange={e => setEdit({ ...edit, name: e.target.value })} /></div>
      <div className="field"><label>Members</label><div style={{ maxHeight: 240, overflow: 'auto', display: 'flex', flexDirection: 'column', gap: 4 }}>
        {users.map(u => <label key={u.id} className="chk"><input type="checkbox" checked={edit.members.includes(u.id)} onChange={e => setEdit({ ...edit, members: e.target.checked ? [...edit.members, u.id] : edit.members.filter((x: number) => x !== u.id) })} />{u.name} <span className="muted small">{u.email}</span></label>)}
      </div></div>
      {msg && <div className="err">{msg}</div>}
      <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn" onClick={() => setEdit(null)}>Cancel</button><button className="btn primary" onClick={save}>Save</button></div>
    </Modal>}
  </>;
}

function Bindings({ cluster, onClose }: { cluster: any; onClose: () => void }) {
  const { items, err, reload } = useList<any>(`/admin/clusters/${cluster.id}/bindings`);
  const users = useList<any>('/admin/users').items;
  const groups = useList<any>('/admin/groups').items;
  const [nb, setNb] = useState<any>({ subject_type: 'user', subject_id: 0, namespaces: '', permissions: ['view', 'logs'] });
  const [msg, setMsg] = useState('');
  const add = async () => {
    setMsg('');
    try {
      await api(`/admin/clusters/${cluster.id}/bindings`, { method: 'POST', body: { subject_type: nb.subject_type, subject_id: Number(nb.subject_id),
        namespaces: nb.namespaces.split(/[,\s]+/).filter(Boolean), permissions: nb.permissions } });
      setNb({ ...nb, namespaces: '' }); reload();
    } catch (e: any) { setMsg(e.message); }
  };
  const subjects = nb.subject_type === 'user' ? users.map(u => ({ id: u.id, name: u.email })) : groups.map(g => ({ id: g.id, name: g.name }));
  return <Modal title={`Access · ${cluster.name}`} onClose={onClose}>
    {err && <div className="err">{err}</div>}
    <table className="tbl"><thead><tr><th>Subject</th><th>Namespaces</th><th>Permissions</th><th></th></tr></thead>
      <tbody>{items.map(b => <tr key={b.id}><td><span className="badge">{b.subject_type}</span> {b.subject_name}</td><td className="mono small">{b.namespaces.join(', ')}</td><td className="small">{b.permissions.join(', ')}</td>
        <td><button className="btn sm danger" onClick={async () => { await api(`/admin/clusters/${cluster.id}/bindings/${b.id}`, { method: 'DELETE' }); reload(); }}>Remove</button></td></tr>)}
        {items.length === 0 && <tr><td colSpan={4} className="muted">No bindings yet. Admins always have full access.</td></tr>}</tbody></table>
    <div style={{ borderTop: '1px solid var(--line)', paddingTop: 14, display: 'flex', flexDirection: 'column', gap: 10 }}>
      <b>Grant access</b>
      <div className="grid2">
        <select className="input" aria-label="Subject type" value={nb.subject_type} onChange={e => setNb({ ...nb, subject_type: e.target.value, subject_id: 0 })}><option value="user">User</option><option value="group">Group</option></select>
        <select className="input" aria-label="Subject" value={nb.subject_id} onChange={e => setNb({ ...nb, subject_id: e.target.value })}><option value={0}>Select…</option>{subjects.map(s => <option key={s.id} value={s.id}>{s.name}</option>)}</select>
      </div>
      <input className="input mono" aria-label="Namespaces" placeholder="namespaces, comma separated (or *)" value={nb.namespaces} onChange={e => setNb({ ...nb, namespaces: e.target.value })} />
      <div className="row">{PERMS.map(p => <label key={p} className="chk"><input type="checkbox" checked={nb.permissions.includes(p)} onChange={e => setNb({ ...nb, permissions: e.target.checked ? [...nb.permissions, p] : nb.permissions.filter((x: string) => x !== p) })} />{p}</label>)}</div>
      <div className="small muted">Kubernetes RBAC is the outer fence: the namespace also needs a RoleBinding for group <span className="mono">devconsole:developers</span> (see deploy/cluster-bootstrap).</div>
      {msg && <div className="err">{msg}</div>}
      <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn primary" disabled={!Number(nb.subject_id) || !nb.namespaces} onClick={add}>Grant</button></div>
    </div>
  </Modal>;
}

function ClusterForm({ initial, rotate, onClose, onSaved }: { initial?: any; rotate?: boolean; onClose: () => void; onSaved: () => void }) {
  const [f, setF] = useState<any>({ name: initial?.name || '', environment: initial?.environment || 'sandbox', color: initial?.color || '#5B8CFF', method: 'token', server: '', ca: '', token: '', kubeconfig: '', context: '' });
  const [ctxs, setCtxs] = useState<string[]>([]);
  const [msg, setMsg] = useState('');
  const [test, setTest] = useState<any>(null);
  const [busy, setBusy] = useState(false);
  const metaOnly = initial && !rotate;
  const inspect = async (kc: string) => {
    setF((x: any) => ({ ...x, kubeconfig: kc }));
    try { const r = await api('/admin/clusters/inspect', { method: 'POST', body: { kubeconfig: kc } }); setCtxs(r.contexts); setF((x: any) => ({ ...x, context: r.current || r.contexts[0] || '' })); setMsg(''); }
    catch (e: any) { setCtxs([]); if (kc.trim()) setMsg(e.message); }
  };
  const save = async () => {
    setBusy(true); setMsg(''); setTest(null);
    try {
      if (metaOnly) await api(`/admin/clusters/${initial.id}`, { method: 'PUT', body: { name: f.name, environment: f.environment, color: f.color } });
      else if (rotate) await api(`/admin/clusters/${initial.id}/rotate`, { method: 'POST', body: f });
      else await api('/admin/clusters', { method: 'POST', body: f });
      onSaved();
    } catch (e: any) { setMsg(e.message); setTest(e.body?.test); } finally { setBusy(false); }
  };
  return <Modal title={metaOnly ? 'Edit cluster' : rotate ? `Rotate credential · ${initial.name}` : 'Add cluster'} onClose={onClose}>
    {!rotate && <>
      <div className="field"><label htmlFor="c-name">Name</label><input id="c-name" className="input" value={f.name} onChange={e => setF({ ...f, name: e.target.value })} placeholder="k3s-prod-jkt" /></div>
      <div className="grid2">
        <div className="field"><label htmlFor="c-env">Environment</label><select id="c-env" className="input" value={f.environment} onChange={e => setF({ ...f, environment: e.target.value })}><option>sandbox</option><option>staging</option><option>production</option></select></div>
        <div className="field"><label htmlFor="c-color">Badge color</label><input id="c-color" className="input" type="color" value={f.color} onChange={e => setF({ ...f, color: e.target.value })} style={{ padding: 4 }} /></div>
      </div>
    </>}
    {!metaOnly && <>
      <div className="seg"><button className={f.method === 'token' ? 'on' : ''} onClick={() => setF({ ...f, method: 'token' })}>ServiceAccount token</button><button className={f.method === 'kubeconfig' ? 'on' : ''} onClick={() => setF({ ...f, method: 'kubeconfig' })}>Kubeconfig</button></div>
      {f.method === 'token' ? <>
        <div className="field"><label htmlFor="c-srv">API server URL</label><input id="c-srv" className="input mono" placeholder="https://10.0.0.1:6443" value={f.server} onChange={e => setF({ ...f, server: e.target.value })} /></div>
        <div className="field"><label htmlFor="c-ca">CA certificate (PEM)</label><textarea id="c-ca" className="input" rows={4} value={f.ca} onChange={e => setF({ ...f, ca: e.target.value })} /></div>
        <div className="field"><label htmlFor="c-tok">Token</label><textarea id="c-tok" className="input" rows={3} value={f.token} onChange={e => setF({ ...f, token: e.target.value })} /></div>
        <div className="small muted">Create it with <span className="mono">deploy/cluster-bootstrap/devconsole-rbac.yaml</span>, then copy the token and ca.crt of secret <span className="mono">devconsole-token</span>.</div>
      </> : <>
        <div className="field"><label htmlFor="c-kc">Kubeconfig (paste or upload)</label><textarea id="c-kc" className="input" rows={8} value={f.kubeconfig} onChange={e => inspect(e.target.value)} />
          <input type="file" aria-label="Upload kubeconfig" onChange={async e => { const file = e.target.files?.[0]; if (file) inspect(await file.text()); }} /></div>
        {ctxs.length > 0 && <div className="field"><label htmlFor="c-ctx">Context</label><select id="c-ctx" className="input" value={f.context} onChange={e => setF({ ...f, context: e.target.value })}>{ctxs.map(c => <option key={c}>{c}</option>)}</select></div>}
        <div className="small muted">Exec plugins, auth-providers and local file references are rejected. Only the selected context is stored, encrypted.</div>
      </>}
    </>}
    {msg && <div className="err">{msg}</div>}
    {test?.rules && <pre className="code" style={{ maxHeight: 160 }}>{test.rules.join('\n')}</pre>}
    <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={busy} onClick={save}>{busy ? 'Testing connection…' : metaOnly ? 'Save' : 'Test & save'}</button></div>
  </Modal>;
}

function Clusters() {
  const { items, err, reload } = useList<any>('/admin/clusters');
  const [form, setForm] = useState<any>(null);
  const [bind, setBind] = useState<any>(null);
  const [msg, setMsg] = useState('');
  const test = async (c: any) => {
    setMsg('Testing ' + c.name + '…');
    try { const r = await api(`/admin/clusters/${c.id}/test`, { method: 'POST' }); setMsg(r.ok ? `${c.name}: connected (${r.version}). Permissions:\n${(r.rules || []).join('\n')}` : `${c.name}: ${r.error}`); reload(); }
    catch (e: any) { setMsg(e.message); }
  };
  return <>
    <div className="row"><div className="spacer" /><button className="btn primary" onClick={() => setForm({})}>Add cluster</button></div>
    {err && <div className="err">{err}</div>}
    {msg && <pre className="note" style={{ margin: 0, whiteSpace: 'pre-wrap' }}>{msg}</pre>}
    <section className="panel scroll-x"><table className="tbl"><thead><tr><th>Cluster</th><th>Environment</th><th>API server</th><th>CA fingerprint</th><th>Status</th><th></th></tr></thead>
      <tbody>{items.map(c => <tr key={c.id}>
        <td><span className="row" style={{ gap: 8 }}><span className="dot" style={{ background: c.color }} />{c.name}</span></td>
        <td><span className={'badge ' + c.environment}>{c.environment}</span></td>
        <td className="mono small">{c.api_server}</td>
        <td className="mono small" title={c.ca_fingerprint}>{c.ca_fingerprint.slice(0, 23)}{c.ca_fingerprint.length > 23 ? '…' : ''}</td>
        <td><span className={'badge ' + (c.status === 'connected' ? 'ok' : 'fail')} title={c.status_message}>{c.status}</span><div className="small muted">{c.status_message.slice(0, 40)} · {ago(c.last_checked_at)}</div></td>
        <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
          <button className="btn sm" onClick={() => setBind(c)}>Access</button>{' '}
          <button className="btn sm" onClick={() => test(c)}>Test</button>{' '}
          <button className="btn sm" onClick={() => setForm({ initial: c })}>Edit</button>{' '}
          <button className="btn sm" onClick={() => setForm({ initial: c, rotate: true })}>Rotate credential</button>{' '}
          <button className="btn sm danger" onClick={async () => { if (confirm(`Remove cluster ${c.name}? Its bindings are deleted too.`)) { await api(`/admin/clusters/${c.id}`, { method: 'DELETE' }); reload(); } }}>Delete</button>
        </td></tr>)}
        {items.length === 0 && <tr><td colSpan={6} className="muted">No clusters registered.</td></tr>}</tbody></table></section>
    {form && <ClusterForm initial={form.initial} rotate={form.rotate} onClose={() => setForm(null)} onSaved={() => { setForm(null); reload(); }} />}
    {bind && <Bindings cluster={bind} onClose={() => setBind(null)} />}
  </>;
}

function Integrations() {
  const [data, setData] = useState<any>(null);
  const [edit, setEdit] = useState<any>(null);
  const [msg, setMsg] = useState('');
  const reload = () => api('/admin/integrations').then(setData).catch(e => setMsg(e.message));
  useEffect(() => { reload(); }, []);
  const save = async () => {
    try {
      if (edit.id) await api(`/admin/integrations/${edit.id}`, { method: 'PUT', body: { name: edit.name, base_url: edit.base_url, username: edit.username, token: edit.token || '' } });
      else await api('/admin/integrations', { method: 'POST', body: { name: edit.name, base_url: edit.base_url, username: edit.username, token: edit.token } });
      setEdit(null); setMsg(''); reload();
    } catch (e: any) { setMsg(e.message); }
  };
  return <>
    <div className="row"><span className="small muted">Active Jenkins source: <b className="mono">{data?.jenkins_source}</b>{data?.env_configured && ' · bootstrap credential from env/secret is available'}</span>
      <div className="spacer" /><button className="btn primary" onClick={() => setEdit({ name: 'jenkins', base_url: 'https://', username: 'svc-devconsole', token: '' })}>Add Jenkins</button></div>
    {msg && !edit && <div className="err">{msg}</div>}
    <section className="panel scroll-x"><table className="tbl"><thead><tr><th>Name</th><th>URL</th><th>User</th><th>Key version</th><th>Updated</th><th></th></tr></thead>
      <tbody>{(data?.items || []).map((i: any) => <tr key={i.id}><td>{i.name}</td><td className="mono small">{i.base_url}</td><td className="mono small">{i.username}</td><td>{i.key_version}</td><td className="muted">{ago(i.updated_at)}</td>
        <td style={{ textAlign: 'right' }}><button className="btn sm" onClick={() => setEdit({ ...i, token: '' })}>Edit</button>{' '}
          <button className="btn sm danger" onClick={async () => { if (confirm('Delete integration?')) { await api(`/admin/integrations/${i.id}`, { method: 'DELETE' }); reload(); } }}>Delete</button></td></tr>)}
        {data?.items?.length === 0 && <tr><td colSpan={6} className="muted">No integration stored. Token is stored encrypted (envelope AES-256-GCM).</td></tr>}</tbody></table></section>
    {edit && <Modal title={edit.id ? 'Edit Jenkins' : 'Add Jenkins'} onClose={() => setEdit(null)}>
      <div className="field"><label htmlFor="i-name">Name</label><input id="i-name" className="input" value={edit.name} onChange={e => setEdit({ ...edit, name: e.target.value })} /></div>
      <div className="field"><label htmlFor="i-url">Base URL (https)</label><input id="i-url" className="input mono" value={edit.base_url} onChange={e => setEdit({ ...edit, base_url: e.target.value })} /></div>
      <div className="field"><label htmlFor="i-user">Service account user</label><input id="i-user" className="input mono" value={edit.username} onChange={e => setEdit({ ...edit, username: e.target.value })} /></div>
      <div className="field"><label htmlFor="i-tok">API token {edit.id && <span className="muted small">(leave empty to keep)</span>}</label><input id="i-tok" className="input mono" type="password" autoComplete="off" value={edit.token} onChange={e => setEdit({ ...edit, token: e.target.value })} /></div>
      {msg && <div className="err">{msg}</div>}
      <div className="row" style={{ justifyContent: 'flex-end' }}><button className="btn" onClick={() => setEdit(null)}>Cancel</button><button className="btn primary" onClick={save}>Save</button></div>
    </Modal>}
  </>;
}

function Audit() {
  const [items, setItems] = useState<any[]>([]);
  const [action, setAction] = useState('');
  const [verify, setVerify] = useState<any>(null);
  const [open, setOpen] = useState<number>(0);
  const load = (before = 0) => api(`/admin/audit-logs?limit=100&action=${encodeURIComponent(action)}${before ? '&before=' + before : ''}`).then(r => setItems(x => before ? [...x, ...r] : r));
  useEffect(() => { load(); /* eslint-disable-next-line */ }, [action]);
  return <>
    <div className="row">
      <select className="input" aria-label="Action filter" value={action} onChange={e => setAction(e.target.value)}>
        <option value="">All actions</option>{['auth.', 'admin.', 'k8s.exec', 'k8s.logs', 'k8s.deployment', 'jenkins.', 'authz.'].map(a => <option key={a} value={a}>{a}*</option>)}</select>
      <div className="spacer" />
      {verify && <span className={'badge ' + (verify.intact ? 'ok' : 'fail')}>{verify.intact ? `Hash chain intact (${verify.checked} rows)` : `Chain broken at #${verify.broken_at}`}</span>}
      <button className="btn" onClick={() => api('/admin/audit-logs/verify').then(setVerify)}>Verify hash chain</button>
    </div>
    <section className="panel scroll-x"><table className="tbl"><thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Target</th><th>Namespace</th><th>Result</th><th>IP</th></tr></thead>
      <tbody>{items.map(e => <Fragment key={e.id}>
        <tr style={{ cursor: 'pointer' }} onClick={() => setOpen(open === e.id ? 0 : e.id)}>
          <td className="small muted" title={e.ts}>{new Date(e.ts).toLocaleString()}</td><td className="small">{e.actor_email || '—'}</td><td className="mono small">{e.action}</td>
          <td className="mono small" style={{ maxWidth: 260, overflow: 'hidden', textOverflow: 'ellipsis' }}>{e.target}</td><td className="small">{e.namespace}</td>
          <td><span className={'badge ' + (e.result === 'success' ? 'ok' : 'fail')}>{e.result}</span></td><td className="mono small muted">{e.ip}</td></tr>
        {open === e.id && <tr><td colSpan={7}><pre className="code">{JSON.stringify({ metadata: e.metadata, cluster_id: e.cluster_id, hash: e.hash, prev_hash: e.prev_hash }, null, 2)}</pre></td></tr>}
      </Fragment>)}</tbody></table></section>
    {items.length >= 100 && <button className="btn" onClick={() => load(items[items.length - 1].id)}>Load older</button>}
  </>;
}

function ExecSessions() {
  const { items, err } = useList<any>('/admin/exec-sessions');
  const [view, setView] = useState<{ id: number; text: string } | null>(null);
  const show = async (id: number) => { const t = await api(`/admin/exec-sessions/${id}/recording`, { raw: true }); setView({ id, text: t }); };
  const download = async (id: number) => {
    const t = await api(`/admin/exec-sessions/${id}/recording`, { raw: true });
    const a = document.createElement('a'); a.href = URL.createObjectURL(new Blob([t])); a.download = `exec-${id}.cast`; a.click();
  };
  const plain = (cast: string) => cast.split('\n').slice(1).filter(Boolean).map(l => { try { const e = JSON.parse(l); return e[1] === 'o' ? e[2] : ''; } catch { return ''; } }).join('')
    // eslint-disable-next-line no-control-regex
    .replace(/\x1b\[[0-9;?]*[a-zA-Z]/g, '').replace(/\r/g, '');
  return <>
    {err && <div className="err">{err}</div>}
    <section className="panel scroll-x"><table className="tbl"><thead><tr><th>Started</th><th>User</th><th>Target</th><th>Shell</th><th>Duration</th><th>End reason</th><th>Recording</th></tr></thead>
      <tbody>{items.map(s => <tr key={s.id}><td className="small muted">{new Date(s.started_at).toLocaleString()}</td><td className="small">{s.user_email}</td>
        <td className="mono small">{s.namespace}/{s.pod}/{s.container}</td><td className="mono small">{s.shell}</td>
        <td className="small">{s.ended_at ? Math.round((Date.parse(s.ended_at) - Date.parse(s.started_at)) / 1000) + 's' : <span className="badge warn">active</span>}</td>
        <td className="small muted">{s.end_reason}</td>
        <td style={{ whiteSpace: 'nowrap' }}>{s.recording_uri ? <><button className="btn sm" onClick={() => show(s.id)}>View</button> <button className="btn sm" onClick={() => download(s.id)}>.cast</button> <span className="small muted">{bytes(s.recording_bytes)}</span></> : '—'}</td></tr>)}
        {items.length === 0 && <tr><td colSpan={7} className="muted">No exec sessions yet.</td></tr>}</tbody></table></section>
    {view && <Modal title={`Recording #${view.id}`} onClose={() => setView(null)}><pre className="code" style={{ maxHeight: '60vh' }}>{plain(view.text)}</pre>
      <div className="small muted">Plain-text output. Download the .cast to replay it with asciinema.</div></Modal>}
  </>;
}

const TABS = [['users', 'Users'], ['groups', 'Groups'], ['clusters', 'Clusters & access'], ['integrations', 'Integrations'], ['audit', 'Audit log'], ['exec', 'Exec sessions']] as const;

function AdminInner() {
  const { me } = useApp();
  const [tab, setTab] = useState<string>('users');
  useEffect(() => { const t = new URLSearchParams(location.search).get('tab'); if (t) setTab(t); }, []);
  if (me.user.role !== 'admin') return <div className="err">Admins only.</div>;
  return <>
    <div><div className="eyebrow">administration</div><h1 className="title">Administration</h1></div>
    <div className="tabs" style={{ padding: 0 }}>{TABS.map(([k, l]) => <button key={k} className={tab === k ? 'on' : ''} onClick={() => { setTab(k); history.replaceState(null, '', '?tab=' + k); }}>{l}</button>)}</div>
    {tab === 'users' && <Users />}
    {tab === 'groups' && <Groups />}
    {tab === 'clusters' && <Clusters />}
    {tab === 'integrations' && <Integrations />}
    {tab === 'audit' && <Audit />}
    {tab === 'exec' && <ExecSessions />}
  </>;
}

export default function AdminPage() {
  return <Shell title="Administration" section="Admin" needsNs={false}><AdminInner /></Shell>;
}
