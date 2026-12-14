// Package exec bridges a browser WebSocket (xterm.js) to `kubectl exec`
// through client-go remotecommand, recording the session as asciicast v2.
package exec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

const maxRecording = 32 << 20 // 32 MiB of asciicast per session

type Options struct {
	Namespace, Pod, Container, Shell string
	IdleTimeout, MaxDuration         time.Duration
	BlockCommands                    []string // best-effort guard (production)
	Cols, Rows                       uint16
}

type Result struct {
	Shell     string
	Reason    string
	Recording []byte
}

// clientMsg is what the browser sends.
type clientMsg struct {
	Type string `json:"type"` // stdin | resize | ping
	Data string `json:"data,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
}

type recorder struct {
	mu        sync.Mutex
	start     time.Time
	buf       bytes.Buffer
	truncated bool
}

func (r *recorder) event(kind, data string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.truncated {
		return
	}
	line, _ := json.Marshal([]any{time.Since(r.start).Seconds(), kind, data})
	if r.buf.Len()+len(line) > maxRecording {
		r.truncated = true
		return
	}
	r.buf.Write(line)
	r.buf.WriteByte('\n')
}

type sizeQueue struct {
	ch chan remotecommand.TerminalSize
}

func (q *sizeQueue) Next() *remotecommand.TerminalSize {
	s, ok := <-q.ch
	if !ok {
		return nil
	}
	return &s
}

// stdinSwitch routes WebSocket input to the pipe of the current exec attempt.
// remotecommand keeps reading stdin in a goroutine even after a failed attempt
// (e.g. /bin/bash missing); each attempt therefore gets its own pipe. Input is
// queued until the shell has produced output (its prompt), so keystrokes sent
// while a missing shell is being tried are delivered to the shell that works.
type stdinSwitch struct {
	mu      sync.Mutex
	w       *io.PipeWriter
	ready   bool
	pending [][]byte
	gen     int
}

func (s *stdinSwitch) next() *io.PipeReader {
	r, w := io.Pipe()
	s.mu.Lock()
	if s.w != nil {
		s.w.CloseWithError(io.EOF)
	}
	s.w, s.ready = w, false
	s.gen++
	gen := s.gen
	s.mu.Unlock()
	// Shells that print nothing until input arrive are released after a grace period.
	time.AfterFunc(1500*time.Millisecond, func() { s.markReady(gen) })
	return r
}

func (s *stdinSwitch) markReady(gen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready || gen != s.gen || s.w == nil {
		return
	}
	s.ready = true
	for _, b := range s.pending {
		if _, err := s.w.Write(b); err != nil {
			break
		}
	}
	s.pending = nil
}

func (s *stdinSwitch) write(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready || s.w == nil {
		s.pending = append(s.pending, b)
		return nil
	}
	_, err := s.w.Write(b)
	return err
}

func (s *stdinSwitch) close() {
	s.mu.Lock()
	if s.w != nil {
		s.w.CloseWithError(io.EOF)
	}
	s.mu.Unlock()
}

type wsWriter struct {
	onOut func()
	ctx   context.Context
	conn  *websocket.Conn
	rec   *recorder
	last  *activity
	sent  *bool
	mu    sync.Mutex
}

func (w *wsWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rec.event("o", string(b))
	w.last.touch()
	if !*w.sent && w.onOut != nil {
		go w.onOut()
	}
	*w.sent = true
	ctx, cancel := context.WithTimeout(w.ctx, 10*time.Second)
	defer cancel()
	if err := w.conn.Write(ctx, websocket.MessageBinary, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

type activity struct {
	mu sync.Mutex
	t  time.Time
}

func (a *activity) touch() { a.mu.Lock(); a.t = time.Now(); a.mu.Unlock() }
func (a *activity) since() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Since(a.t)
}

func sendJSON(ctx context.Context, c *websocket.Conn, v any) {
	b, _ := json.Marshal(v)
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = c.Write(wctx, websocket.MessageText, b)
}

func shellCandidates(s string) []string {
	switch s {
	case "", "auto":
		return []string{"/bin/bash", "/bin/sh", "sh"}
	case "/bin/bash", "/bin/sh", "sh", "bash", "/bin/ash", "/bin/zsh":
		return []string{s}
	}
	return []string{"/bin/sh"}
}

func isMissingShell(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "executable file not found") || strings.Contains(s, "no such file or directory") ||
		strings.Contains(s, "exit code 126") || strings.Contains(s, "exit code 127")
}

// Run serves one exec session until the shell exits, the browser disconnects,
// or a timeout fires.
func Run(ctx context.Context, conn *websocket.Conn, cfg *rest.Config, cs kubernetes.Interface, o Options) Result {
	ctx, cancel := context.WithTimeout(ctx, o.MaxDuration)
	defer cancel()

	if o.Cols == 0 {
		o.Cols, o.Rows = 120, 32
	}
	rec := &recorder{start: time.Now()}
	act := &activity{t: time.Now()}
	sizes := &sizeQueue{ch: make(chan remotecommand.TerminalSize, 4)}
	sizes.ch <- remotecommand.TerminalSize{Width: o.Cols, Height: o.Rows}
	stdin := &stdinSwitch{}
	defer stdin.close()
	firstIn := stdin.next() // input typed before the first shell starts is kept

	reason := ""
	var reasonMu sync.Mutex
	setReason := func(r string) {
		reasonMu.Lock()
		if reason == "" {
			reason = r
		}
		reasonMu.Unlock()
	}

	// Browser → stdin / resize
	go func() {
		defer cancel()
		var line []rune
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				setReason("client disconnected")
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var m clientMsg
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.Type {
			case "stdin":
				act.touch()
				in := m.Data
				if len(o.BlockCommands) > 0 {
					in, line = guard(in, line, o.BlockCommands, func(cmd string) {
						msg := fmt.Sprintf("\r\n\x1b[33m[devconsole] command blocked in production: %q\x1b[0m\r\n", cmd)
						_ = conn.Write(ctx, websocket.MessageBinary, []byte(msg))
						rec.event("o", msg)
					})
				}
				if in == "" {
					continue
				}
				rec.event("i", in)
				if err := stdin.write([]byte(in)); err != nil && ctx.Err() != nil {
					return
				}
			case "resize":
				if m.Cols > 0 && m.Rows > 0 {
					rec.event("r", fmt.Sprintf("%dx%d", m.Cols, m.Rows))
					select {
					case sizes.ch <- remotecommand.TerminalSize{Width: m.Cols, Height: m.Rows}:
					default:
					}
				}
			}
		}
	}()

	// Idle watchdog
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					setReason("max session duration reached")
				}
				return
			case <-t.C:
				if act.since() > o.IdleTimeout {
					setReason("idle timeout")
					cancel()
					return
				}
			}
		}
	}()

	used := ""
	var lastErr error
	for i, sh := range shellCandidates(o.Shell) {
		used = sh
		in := firstIn
		if i > 0 {
			in = stdin.next()
		}
		sent := false
		stdin.mu.Lock()
		gen := stdin.gen
		stdin.mu.Unlock()
		w := &wsWriter{ctx: ctx, conn: conn, rec: rec, last: act, sent: &sent, onOut: func() { stdin.markReady(gen) }}
		req := cs.CoreV1().RESTClient().Post().Resource("pods").Namespace(o.Namespace).Name(o.Pod).SubResource("exec").
			VersionedParams(&corev1.PodExecOptions{Container: o.Container, Command: []string{sh}, Stdin: true, Stdout: true, Stderr: false, TTY: true}, scheme.ParameterCodec)
		wsExec, err := remotecommand.NewWebSocketExecutor(cfg, "GET", req.URL().String())
		if err != nil {
			lastErr = err
			break
		}
		spdyExec, err := remotecommand.NewSPDYExecutor(cfg, "POST", req.URL())
		if err != nil {
			lastErr = err
			break
		}
		ex, err := remotecommand.NewFallbackExecutor(wsExec, spdyExec, func(err error) bool {
			return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
		})
		if err != nil {
			lastErr = err
			break
		}
		sendJSON(ctx, conn, map[string]any{"type": "status", "shell": sh})
		started := time.Now()
		lastErr = ex.StreamWithContext(ctx, remotecommand.StreamOptions{
			Stdin: in, Stdout: w, Tty: true, TerminalSizeQueue: sizes,
		})
		if isMissingShell(lastErr) && time.Since(started) < 5*time.Second && ctx.Err() == nil {
			continue // try the next shell
		}
		break
	}
	if lastErr != nil && ctx.Err() == nil {
		setReason("error: " + lastErr.Error())
	}
	setReason("shell exited")
	reasonMu.Lock()
	r := reason
	reasonMu.Unlock()
	sendJSON(context.Background(), conn, map[string]any{"type": "exit", "reason": r})

	hdr, _ := json.Marshal(map[string]any{"version": 2, "width": o.Cols, "height": o.Rows, "timestamp": rec.start.Unix(),
		"title": fmt.Sprintf("%s/%s/%s", o.Namespace, o.Pod, o.Container), "env": map[string]string{"SHELL": used, "TERM": "xterm-256color"}})
	rec.mu.Lock()
	out := append(append(hdr, '\n'), rec.buf.Bytes()...)
	if rec.truncated {
		r += " (recording truncated)"
	}
	rec.mu.Unlock()
	return Result{Shell: used, Reason: r, Recording: out}
}

// guard tracks the current input line and swallows Enter when the line
// contains a blocked command (sending Ctrl-C instead). Best effort only.
func guard(in string, line []rune, blocked []string, onBlock func(string)) (string, []rune) {
	var out strings.Builder
	for _, r := range in {
		switch r {
		case '\r', '\n':
			cmd := string(line)
			line = line[:0]
			hit := false
			for _, b := range blocked {
				if b = strings.TrimSpace(b); b != "" && strings.Contains(cmd, b) {
					hit = true
					break
				}
			}
			if hit {
				out.WriteRune('\x03')
				onBlock(cmd)
				continue
			}
			out.WriteRune(r)
		case 0x7f, '\b':
			if len(line) > 0 {
				line = line[:len(line)-1]
			}
			out.WriteRune(r)
		case 0x03, 0x15:
			line = line[:0]
			out.WriteRune(r)
		default:
			if r >= 0x20 {
				line = append(line, r)
			}
			out.WriteRune(r)
		}
	}
	return out.String(), line
}
