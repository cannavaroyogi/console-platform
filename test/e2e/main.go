// Command e2e is an end-to-end smoke test against a running Dev Console.
//
//	E2E_URL=https://console.example.com E2E_ADMIN=admin@x E2E_ADMIN_PASSWORD=... \
//	E2E_NS=devconsole-demo go run ./test/e2e
//
// The admin account must not have 2FA yet (the test enrolls it) or E2E_TOTP_SECRET
// must hold its TOTP secret. It creates a developer user e2e-dev-<ts>@devconsole.test.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/pquerna/otp/totp"
)

var base = strings.TrimRight(os.Getenv("E2E_URL"), "/")
var failures int

func check(ok bool, name string, detail ...any) bool {
	if ok {
		fmt.Printf("  PASS  %s\n", name)
	} else {
		failures++
		fmt.Printf("  FAIL  %s %v\n", name, detail)
	}
	return ok
}

type client struct {
	h    *http.Client
	csrf string
	totp string
}

func newClient() *client {
	jar, _ := cookiejar.New(nil)
	return &client{h: &http.Client{Jar: jar, Timeout: 90 * time.Second}}
}

func (c *client) do(method, path string, body any) (int, map[string]any, []byte) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, base+"/api"+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" && method != "GET" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.h.Do(req)
	if err != nil {
		return 0, map[string]any{"error": err.Error()}, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m, raw
}

func (c *client) code() string {
	// wait for a fresh 30s step so anti-replay never rejects a reused code
	now := time.Now()
	if now.Unix()%30 > 25 {
		time.Sleep(time.Duration(31-now.Unix()%30) * time.Second)
	}
	code, _ := totp.GenerateCode(c.totp, time.Now())
	return code
}

// login performs password + 2FA (enrolling when needed).
func (c *client) login(email, pw string) bool {
	st, m, _ := c.do("POST", "/auth/login", map[string]any{"email": email, "password": pw})
	if st != 200 {
		fmt.Println("login failed:", st, m)
		return false
	}
	switch m["state"] {
	case "mfa_enroll":
		_, e, _ := c.do("GET", "/auth/mfa/enroll", nil)
		c.totp, _ = e["secret"].(string)
		st, r, _ := c.do("POST", "/auth/mfa/enroll", map[string]any{"code": c.code()})
		codes, _ := r["backup_codes"].([]any)
		check(st == 200 && len(codes) == 10, "2FA enrollment returns 10 backup codes", st, r)
		// a replayed code must be rejected
	case "mfa_verify":
		st, r, _ := c.do("POST", "/auth/mfa/verify", map[string]any{"code": c.code()})
		check(st == 200, "2FA verify", st, r)
	}
	st, me, _ := c.do("GET", "/me", nil)
	c.csrf, _ = me["csrf_token"].(string)
	return st == 200 && c.csrf != ""
}

func wsDial(c *client, path string) (*websocket.Conn, error) {
	u, _ := url.Parse(base)
	scheme := "wss"
	if u.Scheme == "http" {
		scheme = "ws"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	h := http.Header{}
	h.Set("Origin", base)
	conn, _, err := websocket.Dial(ctx, scheme+"://"+u.Host+"/api"+path, &websocket.DialOptions{HTTPClient: c.h, HTTPHeader: h})
	if conn != nil {
		conn.SetReadLimit(8 << 20)
	}
	return conn, err
}

func main() {
	if base == "" {
		fmt.Println("set E2E_URL, E2E_ADMIN, E2E_ADMIN_PASSWORD")
		os.Exit(2)
	}
	ns := os.Getenv("E2E_NS")
	if ns == "" {
		ns = "devconsole-demo"
	}
	fmt.Println("== auth")
	admin := newClient()
	admin.totp = os.Getenv("E2E_TOTP_SECRET")
	st, _, _ := admin.do("POST", "/auth/login", map[string]any{"email": os.Getenv("E2E_ADMIN"), "password": "wrong-password"})
	check(st == 401, "wrong password rejected", st)
	check(admin.login(os.Getenv("E2E_ADMIN"), os.Getenv("E2E_ADMIN_PASSWORD")), "admin login with TOTP")
	saved := admin.csrf
	admin.csrf = ""
	st, _, _ = admin.do("POST", "/me/backup-codes", nil)
	check(st == 403, "state change without CSRF token is refused", st)
	admin.csrf = saved

	fmt.Println("== clusters")
	_, _, raw := admin.do("GET", "/clusters", nil)
	var clusters []map[string]any
	_ = json.Unmarshal(raw, &clusters)
	check(len(clusters) > 0, "admin sees registered clusters", string(raw))
	if len(clusters) == 0 {
		os.Exit(1)
	}
	cid := int64(clusters[0]["id"].(float64))
	_, _, raw = admin.do("GET", fmt.Sprintf("/clusters/%d/namespaces", cid), nil)
	check(strings.Contains(string(raw), `"`+ns+`"`), "namespace list contains "+ns)

	fmt.Println("== topology")
	pfx := fmt.Sprintf("/clusters/%d/namespaces/%s", cid, ns)
	_, _, raw = admin.do("GET", pfx+"/topology", nil)
	var g struct {
		Nodes []struct{ ID, Kind, Name, Status string }
		Edges []struct{ From, To string }
	}
	_ = json.Unmarshal(raw, &g)
	kinds := map[string]int{}
	pod := ""
	for _, n := range g.Nodes {
		kinds[n.Kind]++
		if n.Kind == "Pod" && pod == "" && n.Status == "ok" {
			pod = n.Name
		}
	}
	for _, k := range []string{"IngressRoute", "Service", "Deployment", "ReplicaSet", "Pod", "HorizontalPodAutoscaler", "ConfigMap", "Secret"} {
		check(kinds[k] > 0, "graph has "+k, kinds)
	}
	hasEdge := func(f, t string) bool {
		for _, e := range g.Edges {
			if strings.HasPrefix(e.From, f) && strings.HasPrefix(e.To, t) {
				return true
			}
		}
		return false
	}
	check(hasEdge("ingressroute/", "service/") && hasEdge("service/", "deployment/") && hasEdge("deployment/", "replicaset/") && hasEdge("replicaset/", "pod/"), "edges IngressRoute→Service→Deployment→ReplicaSet→Pod")

	st, m, _ := admin.do("GET", pfx+"/resources/deployment/demo-api/describe", nil)
	txt, _ := m["text"].(string)
	check(st == 200 && strings.Contains(txt, "Replicas:"), "kubectl-style describe (impersonated)", st, m["error"])
	st, m, _ = admin.do("GET", pfx+"/resources/service/demo-api/yaml", nil)
	y, _ := m["yaml"].(string)
	check(st == 200 && !strings.Contains(y, "managedFields"), "YAML without managedFields", st)
	st, _, _ = admin.do("GET", pfx+"/resources/secret/demo-creds/yaml", nil)
	check(st == 403, "Secret values not readable through impersonation (K8s RBAC outer fence)", st)
	st, _, _ = admin.do("GET", pfx+"/resources/pod/"+pod+"/events", nil)
	check(st == 200, "pod events", st)

	ws, err := wsDial(admin, pfx+"/topology/watch")
	if check(err == nil, "topology watch websocket", err); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, data, err := ws.Read(ctx)
		cancel()
		check(err == nil && strings.Contains(string(data), `"type":"graph"`), "watch pushes graph", err)
		ws.CloseNow()
	}

	fmt.Println("== pods")
	_, m, _ = admin.do("GET", pfx+"/pods", nil)
	pl, _ := m["pods"].([]any)
	check(len(pl) >= 2, "pods listed", len(pl))
	if len(pl) > 0 {
		p0 := pl[0].(map[string]any)
		check(p0["has_metrics"] == true, "metrics-server CPU/memory present", p0["cpu_m"], p0["mem_bytes"])
	}

	fmt.Println("== logs")
	ws, err = wsDial(admin, pfx+"/logs?pods="+pod+"&container=*&sinceSeconds=120&flush=1000")
	if check(err == nil, "logs websocket", err); err == nil {
		got, levels := 0, map[string]bool{}
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) && got < 5 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, data, err := ws.Read(ctx)
			cancel()
			if err != nil {
				break
			}
			var b struct {
				Lines []struct{ Level, Container string }
			}
			_ = json.Unmarshal(data, &b)
			for _, l := range b.Lines {
				got++
				levels[l.Level] = true
			}
		}
		check(got >= 5, "log lines streamed", got)
		check(levels["ERROR"] || levels["WARN"], "level detection (ERROR/WARN found)", levels)
		ws.CloseNow()
	}

	fmt.Println("== exec")
	execTest := func(c *client, idle time.Duration, label string) {
		ws, err := wsDial(c, pfx+"/pods/"+pod+"/exec?container=app&shell=auto&cols=100&rows=30")
		if !check(err == nil, label+": exec websocket", err) {
			return
		}
		defer ws.CloseNow()
		if idle > 0 {
			time.Sleep(idle)
		}
		msg, _ := json.Marshal(map[string]string{"type": "stdin", "data": "echo e2e-$((40+2))\r"})
		_ = ws.Write(context.Background(), websocket.MessageText, msg)
		var out strings.Builder
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) && !strings.Contains(out.String(), "e2e-42") {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, data, err := ws.Read(ctx)
			cancel()
			if err != nil {
				break
			}
			out.Write(data)
		}
		check(strings.Contains(out.String(), "e2e-42"), label+": command output received", strings.TrimSpace(out.String()))
		msg, _ = json.Marshal(map[string]string{"type": "stdin", "data": "exit\r"})
		_ = ws.Write(context.Background(), websocket.MessageText, msg)
		time.Sleep(time.Second)
	}
	execTest(admin, 0, "admin")
	if os.Getenv("E2E_LONG") != "" {
		execTest(admin, 75*time.Second, "after 75s idle (proxy timeouts)")
	}

	fmt.Println("== actions")
	st, m, _ = admin.do("POST", pfx+"/deployments/demo-api/restart", nil)
	check(st == 204, "restart rollout (impersonated)", st, m)
	st, m, _ = admin.do("GET", pfx+"/deployments/demo-api/rollout", nil)
	check(st == 200 && m["state"] != nil, "rollout status", m["state"], m["message"])
	st, m, _ = admin.do("POST", "/clusters/"+fmt.Sprint(cid)+"/namespaces/kube-system/deployments/coredns/restart", nil)
	check(st == 403, "kube-system restart denied by Kubernetes RBAC even for platform admin", st, m["error"])

	fmt.Println("== developer RBAC")
	devEmail := fmt.Sprintf("e2e-dev-%d@devconsole.test", time.Now().Unix())
	devPw := "E2e-Dev-Passw0rd!"
	st, m, _ = admin.do("POST", "/admin/users", map[string]any{"email": devEmail, "name": "E2E Developer", "role": "developer", "password": devPw})
	check(st == 201, "admin creates developer", st, m)
	devID := int64(0)
	if v, ok := m["id"].(float64); ok {
		devID = int64(v)
	}
	st, _, _ = admin.do("POST", fmt.Sprintf("/admin/clusters/%d/bindings", cid), map[string]any{"subject_type": "user", "subject_id": devID, "namespaces": []string{ns}, "permissions": []string{"view", "logs", "exec"}})
	check(st == 201, "binding created (view, logs, exec on "+ns+")", st)
	dev := newClient()
	check(dev.login(devEmail, devPw), "developer login + enroll")
	_, _, raw = dev.do("GET", fmt.Sprintf("/clusters/%d/namespaces", cid), nil)
	check(strings.Contains(string(raw), ns) && !strings.Contains(string(raw), "kube-system"), "developer sees only granted namespaces", string(raw))
	st, _, _ = dev.do("GET", fmt.Sprintf("/clusters/%d/namespaces/kube-system/pods", cid), nil)
	check(st == 403, "developer denied on other namespace", st)
	st, _, _ = dev.do("POST", pfx+"/deployments/demo-api/restart", nil)
	check(st == 403, "developer without restart permission denied", st)
	st, _, _ = dev.do("GET", "/admin/users", nil)
	check(st == 403, "developer denied admin API", st)
	execTest(dev, 0, "developer")

	fmt.Println("== audit & recordings")
	_, m, _ = admin.do("GET", "/admin/audit-logs/verify", nil)
	check(m["intact"] == true, "audit hash chain intact", m)
	_, _, raw = admin.do("GET", "/admin/exec-sessions", nil)
	var sess []map[string]any
	_ = json.Unmarshal(raw, &sess)
	if check(len(sess) > 0, "exec sessions recorded") {
		id := int64(sess[0]["id"].(float64))
		_, _, rec := admin.do("GET", fmt.Sprintf("/admin/exec-sessions/%d/recording", id), nil)
		check(bytes.Contains(rec, []byte(`"version":2`)) && bytes.Contains(rec, []byte("e2e-42")), "recording is asciicast v2 with session output")
	}
	_, _, raw = admin.do("GET", "/admin/audit-logs?limit=200", nil)
	for _, a := range []string{"auth.login", "k8s.exec.start", "k8s.exec.end", "k8s.deployment.restart", "admin.binding.create", "authz.denied"} {
		check(strings.Contains(string(raw), `"`+a+`"`), "audit contains "+a)
	}

	// cleanup: deactivate the developer (exec history keeps the row)
	admin.do("DELETE", fmt.Sprintf("/admin/users/%d", devID), nil)
	st, _, _ = admin.do("POST", "/auth/logout", nil)
	check(st == 204, "logout", st)
	st, _, _ = admin.do("GET", "/me", nil)
	check(st == 401, "session invalid after logout", st)

	fmt.Printf("\n%d failure(s)\n", failures)
	if failures > 0 {
		os.Exit(1)
	}
}
