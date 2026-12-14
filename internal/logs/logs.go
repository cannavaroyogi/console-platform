// Package logs merges `kubectl logs -f` streams of several pods/containers
// into one timestamp-ordered stream with level detection and backpressure.
package logs

import (
	"bufio"
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

type Line struct {
	TS        time.Time `json:"ts"`
	Pod       string    `json:"pod"`
	Container string    `json:"container"`
	Level     string    `json:"level"`
	Msg       string    `json:"msg"`
}

type Target struct{ Pod, Container string }

type Options struct {
	Namespace    string
	Targets      []Target
	Previous     bool
	Follow       bool
	SinceSeconds int64
	TailLines    int64
	Flush        time.Duration
	MaxBuffer    int
}

type Batch struct {
	Type    string   `json:"type"` // "lines" | "status"
	Lines   []Line   `json:"lines,omitempty"`
	Dropped int64    `json:"dropped,omitempty"`
	Message string   `json:"message,omitempty"`
	Errors  []string `json:"errors,omitempty"`
}

var levelRe = regexp.MustCompile(`(?i)\b(TRACE|DEBUG|INFO|WARN(?:ING)?|ERROR|ERR|FATAL|PANIC|CRIT(?:ICAL)?)\b`)

// DetectLevel looks for a JSON "level"/"severity" field, then a word match.
func DetectLevel(msg string) string {
	t := strings.TrimSpace(msg)
	if strings.HasPrefix(t, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(t), &m) == nil {
			for _, k := range []string{"level", "severity", "lvl", "log.level"} {
				if v, ok := m[k].(string); ok {
					return normLevel(v)
				}
			}
		}
	}
	head := msg
	if len(head) > 160 {
		head = head[:160]
	}
	if m := levelRe.FindString(head); m != "" {
		return normLevel(m)
	}
	return "INFO"
}

func normLevel(l string) string {
	switch strings.ToUpper(l) {
	case "WARN", "WARNING":
		return "WARN"
	case "ERROR", "ERR", "FATAL", "PANIC", "CRIT", "CRITICAL":
		return "ERROR"
	case "DEBUG", "TRACE":
		return "DEBUG"
	}
	return "INFO"
}

// Stream opens one log stream per target and calls emit with merged batches.
func Stream(ctx context.Context, cs kubernetes.Interface, o Options, emit func(Batch) error) error {
	if o.Flush <= 0 {
		o.Flush = time.Second
	}
	if o.MaxBuffer <= 0 {
		o.MaxBuffer = 5000
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	var buf []Line
	var dropped int64
	var errs []string
	var wg sync.WaitGroup

	for _, t := range o.Targets {
		wg.Add(1)
		go func(t Target) {
			defer wg.Done()
			opts := &corev1.PodLogOptions{Container: t.Container, Follow: o.Follow, Previous: o.Previous, Timestamps: true}
			if o.SinceSeconds > 0 {
				opts.SinceSeconds = &o.SinceSeconds
			}
			if o.TailLines > 0 {
				opts.TailLines = &o.TailLines
			}
			rc, err := cs.CoreV1().Pods(o.Namespace).GetLogs(t.Pod, opts).Stream(ctx)
			if err != nil {
				mu.Lock()
				errs = append(errs, t.Pod+"/"+t.Container+": "+err.Error())
				mu.Unlock()
				return
			}
			defer rc.Close()
			sc := bufio.NewScanner(rc)
			sc.Buffer(make([]byte, 64*1024), 1024*1024)
			for sc.Scan() {
				raw := sc.Text()
				ts := time.Now()
				msg := raw
				if i := strings.IndexByte(raw, ' '); i > 0 {
					if pt, err := time.Parse(time.RFC3339Nano, raw[:i]); err == nil {
						ts, msg = pt, raw[i+1:]
					}
				}
				l := Line{TS: ts, Pod: t.Pod, Container: t.Container, Level: DetectLevel(msg), Msg: msg}
				mu.Lock()
				if len(buf) >= o.MaxBuffer {
					dropped++
				} else {
					buf = append(buf, l)
				}
				mu.Unlock()
			}
		}(t)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	flush := func() error {
		mu.Lock()
		lines, d, e := buf, dropped, errs
		buf, dropped, errs = nil, 0, nil
		mu.Unlock()
		if len(e) > 0 {
			if err := emit(Batch{Type: "status", Errors: e}); err != nil {
				return err
			}
		}
		if len(lines) == 0 && d == 0 {
			return nil
		}
		sort.SliceStable(lines, func(i, j int) bool { return lines[i].TS.Before(lines[j].TS) })
		return emit(Batch{Type: "lines", Lines: lines, Dropped: d})
	}

	t := time.NewTicker(o.Flush)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			if err := flush(); err != nil {
				return err
			}
			return emit(Batch{Type: "status", Message: "stream ended"})
		case <-t.C:
			if err := flush(); err != nil {
				return err
			}
		}
	}
}
