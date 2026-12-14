'use client';
import { useEffect, useRef, useState } from 'react';
import { api } from '@/lib/api';

type Step = 'login' | 'mfa_verify' | 'mfa_enroll' | 'codes' | 'done';

function nextURL() {
  const n = new URLSearchParams(location.search).get('next') || '/topology/';
  return n.startsWith('/') && !n.startsWith('//') ? n : '/topology/';
}

const Cube = ({ size = 18, stroke = '#0A0C10', width = 2.4, inner = false }: { size?: number; stroke?: string; width?: number; inner?: boolean }) => (
  <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke={stroke} strokeWidth={width} strokeLinejoin="round">
    <path d="M12 3l8 4.5v9L12 21l-8-4.5v-9z" />{inner && <path d="M12 12l8-4.5M12 12v9M12 12L4 7.5" />}
  </svg>
);

const Spinner = ({ dark = true }: { dark?: boolean }) => <span className="lg-spinner" style={{ borderColor: dark ? '#0A0C10' : '#5B8CFF', borderTopColor: 'transparent' }} />;

/* ---------------- left: animated hero ---------------- */

const TERM = [
  { t: '$ git push origin main', c: '#C9D1E0' },
  { t: 'jenkins › orders-api/main #483 started', c: '#9DB8FF' },
  { t: '✓ unit test · docker build · push registry', c: '#3DD68C' },
  { t: 'helm upgrade orders-api --wait', c: '#C9D1E0' },
  { t: 'rollout: 2/4 new pods ready…', c: '#F5B547' },
  { t: '✓ v2.14.4 live on k3s-prod', c: '#3DD68C' },
];
const FEATS = [['topo', 'Topology'], ['exec', 'Exec'], ['logs', 'Live logs'], ['pipe', 'Pipelines']] as const;

function Orbit({ size, offset, border, cls, dots }: { size: number; offset: number; border: string; cls: string; dots: [number, string, number][] }) {
  return (
    <div className={cls} style={{ position: 'absolute', left: offset, top: offset, width: size, height: size, border, borderRadius: '50%', boxSizing: 'border-box' }}>
      {dots.map(([deg, color, d], i) => (
        <span key={i} style={{ position: 'absolute', inset: 0, transform: `rotate(${deg}deg)` }}>
          <span style={{ position: 'absolute', top: -d / 2, left: '50%', marginLeft: -d / 2, width: d, height: d, borderRadius: '50%', background: color, boxShadow: `0 0 14px ${color}` }} />
        </span>
      ))}
    </div>
  );
}

function FeatIcon({ k }: { k: string }) {
  const p = { 'aria-hidden': true, width: 18, height: 18, viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', strokeWidth: 2, strokeLinecap: 'round' as const };
  if (k === 'topo') return <svg {...p}><circle cx="5" cy="12" r="2" /><circle cx="19" cy="5" r="2" /><circle cx="19" cy="19" r="2" /><path d="M7 12h4l6-6M11 12l6 6" /></svg>;
  if (k === 'exec') return <svg {...p}><path d="M4 17l6-5-6-5M12 19h8" /></svg>;
  if (k === 'logs') return <svg {...p}><path d="M4 6h16M4 12h10M4 18h13" /></svg>;
  return <svg {...p}><circle cx="6" cy="6" r="2" /><circle cx="18" cy="18" r="2" /><path d="M6 8v4a4 4 0 004 4h6" /></svg>;
}

function FeatDemo({ k }: { k: string }) {
  if (k === 'topo') return (
    <span className="lg-demo row-c">
      <span className="lg-node" style={{ background: '#F5B547', boxShadow: '0 0 10px rgba(245,181,71,.6)' }} /><span className="lg-flowx" />
      <span className="lg-node" style={{ background: '#4FD1C5', boxShadow: '0 0 10px rgba(79,209,197,.6)' }} /><span className="lg-flowx" />
      <span className="lg-node" style={{ width: 18, height: 18, flexBasis: 18, borderRadius: 5, background: '#5B8CFF', boxShadow: '0 0 12px rgba(91,140,255,.7)' }} /><span className="lg-flowx" />
      <span style={{ display: 'flex', flexDirection: 'column', gap: 5 }}>
        {[0, .4, .8].map(d => <span key={d} className="lg-lit" style={{ width: 10, height: 10, borderRadius: '50%', animationDelay: `${d}s` }} />)}
      </span>
    </span>
  );
  if (k === 'exec') return (
    <span className="lg-demo mono" style={{ display: 'flex', flexDirection: 'column', justifyContent: 'center', gap: 7, fontSize: 11 }}>
      <span style={{ display: 'flex', gap: 6, whiteSpace: 'nowrap', overflow: 'hidden' }}><span style={{ color: '#3DD68C' }}>$</span><span className="lg-type" style={{ color: '#C9D1E0' }}>curl localhost/healthz</span></span>
      <span className="lg-type" style={{ color: '#8B93A7', animationDelay: '1s' }}>{'{"status":"ok"}'}</span>
      <span style={{ display: 'flex', gap: 6 }}><span style={{ color: '#3DD68C' }}>$</span><span className="lg-caret">▍</span></span>
    </span>
  );
  if (k === 'logs') {
    const bars: [string, string][] = [['80%', '#3DD68C'], ['55%', '#3A4458'], ['70%', '#F5B547'], ['45%', '#3A4458'], ['85%', '#3DD68C'], ['60%', '#FF6B6B']];
    return (
      <span className="lg-demo" style={{ overflow: 'hidden' }}>
        <span className="lg-scrollup" style={{ display: 'flex', flexDirection: 'column', gap: 7 }}>
          {[...bars, ...bars].map(([w, c], i) => <span key={i} style={{ display: 'block', height: 4, borderRadius: 2, width: w, background: c }} />)}
        </span>
      </span>
    );
  }
  return (
    <span className="lg-demo row-c">
      {[0, .5, 1, 1.5, 2].map((d, i) => (
        <span key={d} style={{ display: 'contents' }}>
          <span className="lg-lit" style={{ flex: `0 0 ${i === 4 ? 18 : 14}px`, height: i === 4 ? 18 : 14, borderRadius: '50%', animationDelay: `${d}s` }} />
          {i < 4 && <span style={{ flex: 1, height: 2, background: '#232C3F' }} />}
        </span>
      ))}
    </span>
  );
}

function Hero() {
  const [k, setK] = useState(0);
  useEffect(() => {
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) { setK(6); return; }
    const t = setInterval(() => setK(v => (v + 1) % 120), 1100);
    return () => clearInterval(t);
  }, []);
  const tick = k % 10;
  const feat = Math.floor(k / 3) % 4;
  const rolling = tick === 5;
  return (
    <section className="lg-hero" aria-hidden="true">
      <div className="lg-floor" />
      <div className="lg-fade" />

      <div className="lg-brand"><span className="lg-logo"><Cube /></span><span>Dev Console</span></div>

      <div className="lg-stage">
        <div className="lg-glow" />
        <div className="lg-orbits">
          <div className="lg-tilt">
            <Orbit size={440} offset={0} cls="lg-orb3" border="1px solid rgba(139,147,167,0.22)" dots={[[0, '#5B8CFF', 12], [90, '#3DD68C', 10], [180, '#F5B547', 10], [270, '#3DD68C', 10]]} />
            <Orbit size={320} offset={60} cls="lg-orb2" border="1px dashed rgba(167,139,250,0.45)" dots={[[30, '#A78BFA', 12], [150, '#A78BFA', 9], [270, '#4FD1C5', 10]]} />
            <Orbit size={200} offset={120} cls="lg-orb1" border="1px solid rgba(91,140,255,0.5)" dots={[[0, '#3DD68C', 12], [180, '#3DD68C', 12]]} />
          </div>
          <div className="lg-core">
            <span className="lg-ripple" /><span className="lg-ripple" style={{ animationDelay: '-1.4s' }} />
            <span className="lg-cube"><Cube size={34} stroke="#9DB8FF" width={1.8} inner /></span>
          </div>
        </div>
        <div className="lg-chip lg-chip-pods lg-float1">
          <span style={{ width: 8, height: 8, borderRadius: '50%', background: rolling ? '#F5B547' : '#3DD68C', transition: 'background .3s' }} />
          {rolling ? '2/4 pods rolling out' : '4/4 pods ready'}
        </div>
        <div className="lg-chip lg-chip-p99 lg-float2"><span style={{ color: '#8B93A7' }}>p99</span> 84ms</div>
      </div>

      <div className="lg-term">
        <div className="lg-term-head"><Spinner dark={false} />deploy · orders-api/main<span className="mono" style={{ marginLeft: 'auto', color: '#8B93A7' }}>#483</span></div>
        <div className="lg-term-body mono">
          {TERM.slice(0, Math.min(tick, TERM.length)).map(l => <div key={l.t} className="lg-rise" style={{ color: l.c }}>{l.t}</div>)}
          <span className="lg-caret">▍</span>
        </div>
      </div>

      <div className="lg-feats">
        {FEATS.map(([key, label], i) => {
          const on = i === feat;
          return (
            <button key={key} type="button" tabIndex={-1} onClick={() => setK(i * 3)} className={`lg-feat${on ? ' on' : ''}`}>
              <span className="lg-feat-title"><FeatIcon k={key} />{on && <span className="lg-rise">{label}</span>}</span>
              {on && <span className="lg-rise" style={{ flex: 1, minHeight: 0, display: 'block', position: 'relative' }}><FeatDemo k={key} /></span>}
              {on && <span className="lg-fill" />}
            </button>
          );
        })}
      </div>
    </section>
  );
}

/* ---------------- right: forms ---------------- */

function OTPBoxes({ value, onChange, onDone, error }: { value: string; onChange: (v: string) => void; onDone: (v: string) => void; error: boolean }) {
  const ref = useRef<HTMLInputElement>(null);
  const [focus, setFocus] = useState(true);
  useEffect(() => { ref.current?.focus(); }, []);
  return (
    <label className={`lg-otp${error ? ' lg-shake' : ''}`}>
      <span className="sr-only">Authentication code</span>
      <div className="lg-otp-grid">
        {Array.from({ length: 6 }).map((_, i) => {
          const active = focus && i === Math.min(value.length, 5);
          return <div key={i} className={`lg-otp-box${error ? ' err' : active ? ' active' : value[i] ? ' filled' : ''}`}>{value[i] || ''}</div>;
        })}
      </div>
      <input ref={ref} value={value} inputMode="numeric" autoComplete="one-time-code" maxLength={6} aria-label="6-digit code"
        onFocus={() => setFocus(true)} onBlur={() => setFocus(false)}
        onChange={e => { const v = e.target.value.replace(/\D/g, '').slice(0, 6); onChange(v); if (v.length === 6) onDone(v); }} />
    </label>
  );
}

/** Ring that empties in sync with the real 30-second TOTP window. */
function TotpRing() {
  const [delay] = useState(() => -((Date.now() / 1000) % 30));
  return (
    <svg aria-hidden="true" width="18" height="18" viewBox="0 0 32 32">
      <circle cx="16" cy="16" r="14" fill="none" stroke="#1E2430" strokeWidth="3" />
      <circle className="lg-ring" style={{ animationDelay: `${delay}s` }} cx="16" cy="16" r="14" fill="none" stroke="#5B8CFF" strokeWidth="3" strokeLinecap="round" transform="rotate(-90 16 16)" />
    </svg>
  );
}

const ShieldIcon = () => (
  <div className="lg-badge"><svg aria-hidden="true" width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#9DB8FF" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"><path d="M12 3l7 3v6c0 4.5-3 7.5-7 9-4-1.5-7-4.5-7-9V6z" /><path d="M9 12l2 2 4-4" /></svg></div>
);

function maskEmail(e: string) {
  const [u, d] = e.split('@');
  return d ? `${u.slice(0, 1)}***@${d}` : '';
}

export default function Login() {
  const [step, setStep] = useState<Step>('login');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  const [backup, setBackup] = useState(false);
  const [trust, setTrust] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [shake, setShake] = useState(0);
  const [enroll, setEnroll] = useState<{ secret: string; qr: string } | null>(null);
  const [codes, setCodes] = useState<string[]>([]);

  useEffect(() => {
    api<{ state: string }>('/auth/state').then(s => {
      if (s.state === 'ok') location.replace(nextURL());
      else setStep(s.state as Step);
    }).catch(() => {});
  }, []);

  useEffect(() => {
    if (step === 'mfa_enroll' && !enroll) api<{ secret: string; qr: string }>('/auth/mfa/enroll').then(setEnroll).catch(e => setErr(e.message));
  }, [step, enroll]);

  const fail = (m: string) => { setErr(m); setShake(s => s + 1); };

  const finish = () => { setStep('done'); setTimeout(() => location.replace(nextURL()), 1100); };

  const submitLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true); setErr('');
    try {
      const r = await api<{ state: string }>('/auth/login', { method: 'POST', body: { email, password } });
      setPassword('');
      if (r.state === 'ok') finish();
      else { setCode(''); setStep(r.state as Step); }
    } catch (e: any) { fail(e.message); } finally { setBusy(false); }
  };

  const verify = async (c?: string) => {
    const v = (c ?? code).replace(/\s/g, '');
    if (!backup && v.length < 6) { fail('Enter all 6 digits to continue.'); return; }
    if (!v) return;
    setBusy(true); setErr('');
    try {
      const path = step === 'mfa_enroll' ? '/auth/mfa/enroll' : backup ? '/auth/mfa/backup' : '/auth/mfa/verify';
      const r = await api<{ state: string; backup_codes?: string[] }>(path, { method: 'POST', body: { code: v, trust_device: trust } });
      if (r.backup_codes) { setCodes(r.backup_codes); setStep('codes'); }
      else finish();
    } catch (e: any) {
      if (e.message === 'not authenticated') { setStep('login'); setErr('Session expired, please sign in again.'); }
      else fail(e.message);
      setCode('');
    } finally { setBusy(false); }
  };

  const back = () => { setStep('login'); setErr(''); setCode(''); setBackup(false); };
  const mfa = step === 'mfa_verify' || step === 'mfa_enroll';

  return (
    <div className="lg-wrap">
      <Hero />
      <main className="lg-main">
        <div className="lg-col">
          <div className="lg-brand-mobile"><span className="lg-logo"><Cube /></span><span>Dev Console</span></div>

          {step === 'login' && (
            <form key="login" onSubmit={submitLogin} className="lg-rise lg-stack" style={{ gap: 16 }}>
              <div>
                <h1 className="lg-h1">Sign in</h1>
                <p className="lg-sub">Use your company account to reach the console.</p>
              </div>
              <label className="lg-field">Work email
                <input className="lg-input" type="email" autoComplete="username" placeholder="name@company.com" required autoFocus value={email} onChange={e => setEmail(e.target.value)} />
              </label>
              <label className="lg-field"><span style={{ display: 'flex', justifyContent: 'space-between' }}>Password<span className="lg-hint" title="Ask a platform admin to reset your password or 2FA">Forgot password?</span></span>
                <input className="lg-input" type="password" autoComplete="current-password" placeholder="••••••••••" required value={password} onChange={e => setPassword(e.target.value)} />
              </label>
              {err && <div key={shake} className="lg-err lg-shake" role="alert">{err}</div>}
              <button className="lg-btn" disabled={busy}>{busy && <Spinner />}{busy ? 'Signing in…' : 'Continue'}</button>
              <p className="lg-note">Two-factor authentication is required for every account.</p>
            </form>
          )}

          {mfa && (
            <div key={step + String(backup)} className="lg-rise lg-stack" style={{ gap: 18 }}>
              <button type="button" className="lg-back" onClick={back}>
                <svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M15 6l-6 6 6 6" /></svg>Back
              </button>
              <ShieldIcon />
              <div>
                <h1 className="lg-h1">{step === 'mfa_enroll' ? 'Set up two-factor authentication' : 'Two-factor verification'}</h1>
                <p className="lg-sub" style={{ lineHeight: 1.5 }}>
                  {step === 'mfa_enroll' ? 'Scan the QR code with Google Authenticator, Authy or 1Password, then enter the 6-digit code.'
                    : backup ? 'Enter one of your one-time backup codes.'
                    : <>Enter the 6-digit code from your authenticator app{email && <> for <span style={{ color: '#E6E9EF' }}>{maskEmail(email)}</span></>}.</>}
                </p>
              </div>

              {step === 'mfa_enroll' && (enroll
                ? <div className="lg-enroll lg-rise">
                    <img src={enroll.qr} alt="TOTP QR code" width={148} height={148} />
                    <div style={{ minWidth: 0 }}><div className="lg-note" style={{ textAlign: 'left' }}>Can’t scan? Enter this key:</div><div className="mono" style={{ wordBreak: 'break-all', marginTop: 6, fontSize: 12 }}>{enroll.secret}</div></div>
                  </div>
                : <div className="lg-note" style={{ textAlign: 'left', display: 'flex', gap: 8, alignItems: 'center' }}><Spinner dark={false} />Generating secret…</div>)}

              {backup && step === 'mfa_verify'
                ? <input key={shake} className={`lg-input mono${err ? ' lg-shake' : ''}`} aria-label="Backup code" placeholder="xxxx-xxxx" autoFocus value={code}
                    onChange={e => setCode(e.target.value)} onKeyDown={e => e.key === 'Enter' && verify()} />
                : <OTPBoxes key={shake} value={code} onChange={v => { setCode(v); setErr(''); }} onDone={v => verify(v)} error={!!err} />}
              {err && <div className="lg-err" role="alert" style={{ marginTop: -8 }}>{err}</div>}

              {!backup && <div className="lg-note" style={{ display: 'flex', alignItems: 'center', gap: 10, textAlign: 'left' }}><TotpRing />Codes refresh every 30 seconds</div>}
              <label className="lg-check"><input type="checkbox" checked={trust} onChange={e => setTrust(e.target.checked)} />Trust this device for 30 days</label>
              <button className="lg-btn" disabled={busy} onClick={() => verify()}>{busy && <Spinner />}{busy ? 'Verifying…' : 'Verify'}</button>

              {step === 'mfa_verify' && (
                <div className="lg-alt">
                  <button type="button" className="lg-alt-btn" onClick={() => { setBackup(!backup); setCode(''); setErr(''); }}>
                    {backup
                      ? <><svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="#9DB8FF" strokeWidth="2" strokeLinecap="round"><rect x="6" y="3" width="12" height="18" rx="2" /><path d="M11 18h2" /></svg>Use authenticator app</>
                      : <><svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><rect x="4" y="5" width="16" height="14" rx="2" /><path d="M8 10h8M8 14h5" /></svg>Use a backup code</>}
                  </button>
                </div>
              )}
            </div>
          )}

          {step === 'codes' && (
            <div key="codes" className="lg-rise lg-stack" style={{ gap: 16 }}>
              <ShieldIcon />
              <div><h1 className="lg-h1">Save your backup codes</h1>
                <p className="lg-sub" style={{ lineHeight: 1.5 }}>Each code works once. They are shown only now — store them in your password manager.</p></div>
              <div className="lg-codes">{codes.map((c, i) => <span key={c} className="lg-rise" style={{ animationDelay: `${i * 40}ms` }}>{c}</span>)}</div>
              <div style={{ display: 'flex', gap: 8 }}>
                <button type="button" className="lg-alt-btn" style={{ flex: 1, justifyContent: 'center' }} onClick={() => navigator.clipboard?.writeText(codes.join('\n'))}>Copy</button>
                <button type="button" className="lg-alt-btn" style={{ flex: 1, justifyContent: 'center' }} onClick={() => {
                  const a = document.createElement('a');
                  a.href = URL.createObjectURL(new Blob([codes.join('\n') + '\n'], { type: 'text/plain' }));
                  a.download = 'devconsole-backup-codes.txt'; a.click();
                }}>Download</button>
              </div>
              <button className="lg-btn" onClick={finish}>I saved them, continue</button>
            </div>
          )}

          {step === 'done' && (
            <div key="done" className="lg-rise lg-stack" style={{ alignItems: 'center', gap: 16, textAlign: 'center' }}>
              <div className="lg-pop lg-ok"><svg aria-hidden="true" width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="#3DD68C" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round"><path d="M5 12l5 5 9-10" /></svg></div>
              <div><h1 className="lg-h1">You’re in</h1><p className="lg-sub">Opening the console…</p></div>
              <a href={nextURL()} className="lg-btn" style={{ width: '100%' }}>Open console</a>
            </div>
          )}

          <p className="lg-note" style={{ marginTop: 28 }}>Access is logged and reviewed for audit.</p>
        </div>
      </main>
    </div>
  );
}
