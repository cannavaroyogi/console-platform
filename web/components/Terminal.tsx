'use client';
import { useEffect, useRef, useState } from 'react';
import '@xterm/xterm/css/xterm.css';
import { wsURL } from '@/lib/api';

export type TermSession = { key: string; clusterId: number; ns: string; pod: string; container: string; shell: string; containers: string[] };

// One xterm.js terminal bound to an exec WebSocket.
export default function Terminal({ s, active, onStatus }: { s: TermSession; active: boolean; onStatus: (key: string, st: string) => void }) {
  const el = useRef<HTMLDivElement>(null);
  const fitRef = useRef<any>(null);
  const [status, setStatus] = useState('connecting');

  useEffect(() => {
    let disposed = false;
    let term: any, ws: WebSocket | null = null, ro: ResizeObserver | null = null;
    (async () => {
      const [{ Terminal: XTerm }, { FitAddon }] = await Promise.all([import('@xterm/xterm'), import('@xterm/addon-fit')]);
      if (disposed || !el.current) return;
      term = new XTerm({
        cursorBlink: true, fontSize: 13, fontFamily: 'JetBrains Mono, ui-monospace, monospace', scrollback: 5000,
        theme: { background: '#07090D', foreground: '#C9D1E0', cursor: '#5B8CFF', selectionBackground: '#23304F' },
      });
      const fit = new FitAddon();
      fitRef.current = fit;
      term.loadAddon(fit);
      term.open(el.current);
      fit.fit();
      const q = new URLSearchParams({ container: s.container, shell: s.shell, cols: String(term.cols), rows: String(term.rows) });
      ws = new WebSocket(wsURL(`/clusters/${s.clusterId}/namespaces/${s.ns}/pods/${encodeURIComponent(s.pod)}/exec?${q}`));
      ws.binaryType = 'arraybuffer';
      const set = (st: string) => { setStatus(st); onStatus(s.key, st); };
      ws.onopen = () => set('connected');
      ws.onmessage = ev => {
        if (typeof ev.data === 'string') {
          const m = JSON.parse(ev.data);
          if (m.type === 'status') term.write(`\x1b[90m[devconsole] ${s.pod}/${s.container} · ${m.shell}\x1b[0m\r\n`);
          if (m.type === 'exit') { term.write(`\r\n\x1b[90m[session ended: ${m.reason}]\x1b[0m\r\n`); set('closed'); }
        } else term.write(new Uint8Array(ev.data));
      };
      ws.onclose = ev => {
        set('closed');
        if (ev.code !== 1000 && ev.reason) term.write(`\r\n\x1b[31m[${ev.reason}]\x1b[0m\r\n`);
        if (ev.code === 1006) term.write('\r\n\x1b[31m[connection lost or refused — check exec permission]\x1b[0m\r\n');
      };
      term.onData((d: string) => { if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'stdin', data: d })); });
      term.onResize(({ cols, rows }: { cols: number; rows: number }) => { if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'resize', cols, rows })); });
      ro = new ResizeObserver(() => { try { fit.fit(); } catch {} });
      ro.observe(el.current);
      term.focus();
    })();
    return () => { disposed = true; ro?.disconnect(); ws?.close(); term?.dispose(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [s.key]);

  useEffect(() => { if (active) setTimeout(() => { try { fitRef.current?.fit(); } catch {} }, 30); }, [active]);

  return <div className="term" style={{ display: active ? 'block' : 'none' }} data-status={status}><div ref={el} style={{ height: '100%' }} /></div>;
}
