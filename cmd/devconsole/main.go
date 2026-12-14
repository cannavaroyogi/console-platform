// Command devconsole runs the Dev Console API + UI server.
//
//	devconsole                    run the server
//	devconsole migrate            apply DB migrations and exit
//	devconsole create-admin <email> [name]   create an admin (password from ADMIN_PASSWORD or stdin)
//	devconsole register-cluster <name> <server> [environment]
//	                              register a cluster; stdin = {"ca":"<PEM>","token":"<SA token>"}
//	devconsole gen-kek [version]  print a new KEK file (JSON) to stdout
//	devconsole rewrap             rewrap all DEKs with the current KEK
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"devconsole/internal/audit"
	"devconsole/internal/auth"
	"devconsole/internal/cluster"
	"devconsole/internal/config"
	"devconsole/internal/crypto"
	"devconsole/internal/httpapi"
	"devconsole/internal/kv"
	"devconsole/internal/rbac"
	"devconsole/internal/store"
	"devconsole/internal/webui"
)

var version = "dev"

func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if cmd == "gen-kek" {
		ver := "v1"
		if len(os.Args) > 2 {
			ver = os.Args[2]
		}
		b, _ := json.Marshal(map[string]any{"current": ver, "keys": map[string]string{ver: base64.StdEncoding.EncodeToString(crypto.RandomBytes(32))}})
		fmt.Println(string(b))
		return
	}
	if err := run(cmd); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l, ReplaceAttr: redactAttr}))
}

// redactAttr keeps secrets out of application logs.
func redactAttr(_ []string, a slog.Attr) slog.Attr {
	switch a.Key {
	case "token", "password", "kubeconfig", "authorization", "secret":
		return slog.String(a.Key, "[REDACTED]")
	}
	return a
}

func run(cmd string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("connecting to database", "target", cfg.DBTarget())
	st, err := store.Open(ctx, cfg.DSN(), cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if cmd == "migrate" {
		log.Info("migrations applied")
		return nil
	}

	if cmd == "list-clusters" {
		cs, err := st.ListClusters(ctx)
		if err != nil {
			return err
		}
		for _, c := range cs {
			fmt.Printf("%s %d %s %s %s\n", c.Name, c.ID, c.Environment, c.APIServer, c.Status)
		}
		return nil
	}

	if cmd == "create-admin" {
		email, name, pw := os.Getenv("ADMIN_EMAIL"), os.Getenv("ADMIN_NAME"), os.Getenv("ADMIN_PASSWORD")
		if len(os.Args) > 2 {
			email = os.Args[2]
		}
		if len(os.Args) > 3 {
			name = os.Args[3]
		}
		if pw == "" {
			b, _ := io.ReadAll(io.LimitReader(os.Stdin, 1024))
			pw = strings.TrimSpace(string(b))
		}
		if email == "" || pw == "" {
			return errors.New("usage: devconsole create-admin <email> [name]  (password via ADMIN_PASSWORD or stdin)")
		}
		if name == "" {
			name = email
		}
		if err := auth.ValidatePasswordPolicy(pw); err != nil {
			return err
		}
		h, _ := auth.HashPassword(pw)
		u, err := st.CreateUser(ctx, email, name, h, "admin")
		if err != nil {
			return err
		}
		audit.New(st, log).Record(ctx, audit.Entry{Action: "admin.user.create", Target: u.Email, ActorEmail: "cli", Metadata: map[string]any{"role": "admin", "via": "cli"}})
		fmt.Printf("admin %s created (id %d). 2FA enrollment is required at first login.\n", u.Email, u.ID)
		return nil
	}

	kp, err := crypto.NewFileKeyProvider(cfg.KEKFile)
	if err != nil {
		return err
	}
	sealer := crypto.NewSealer(kp)
	if cur, _, err := kp.Current(); err == nil {
		_ = st.RegisterKeyVersion(ctx, cur)
	}

	if cmd == "register-cluster" {
		if len(os.Args) < 4 {
			return errors.New("usage: devconsole register-cluster <name> <server> [environment]  (stdin: {\"ca\":..., \"token\":...})")
		}
		var in struct{ CA, Token string }
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&in); err != nil {
			return fmt.Errorf("stdin: %w", err)
		}
		env := "sandbox"
		if len(os.Args) > 4 {
			env = os.Args[4]
		}
		cred := &cluster.Credential{Type: "token", Server: os.Args[3], CA: in.CA, Token: in.Token}
		res, rc := cluster.Test(ctx, cred)
		if !res.OK {
			return fmt.Errorf("connection test failed: %s", res.Error)
		}
		plain, _ := cred.Marshal()
		id, err := st.CreateCluster(ctx, &store.Cluster{Name: os.Args[2], Environment: env, Color: "#5B8CFF", APIServer: rc.Host, CAFingerprint: res.Fingerprint}, 0,
			func(id int64) ([]byte, string, error) {
				return sealer.Seal(plain, crypto.AAD("clusters", "credential_enc", id))
			})
		if err != nil {
			return err
		}
		_ = st.SetClusterStatus(ctx, id, "connected", res.Version)
		audit.New(st, log).Record(ctx, audit.Entry{Action: "admin.cluster.create", Target: os.Args[2], ClusterID: &id, ActorEmail: "cli", Metadata: map[string]any{"api_server": rc.Host, "via": "cli"}})
		fmt.Printf("cluster %s registered (id %d, %s)\n", os.Args[2], id, res.Version)
		return nil
	}

	if cmd == "rewrap" {
		n, err := httpapi.Rewrap(ctx, st, sealer, kp)
		if err != nil {
			return err
		}
		fmt.Printf("rewrapped %d record(s)\n", n)
		return nil
	}
	if cmd != "" {
		return fmt.Errorf("unknown command %q", cmd)
	}

	sessionKey, err := config.ReadFileOptional(cfg.SessionKeyFile)
	if err != nil {
		return err
	}
	if sessionKey == "" {
		log.Warn("SESSION_KEY_FILE missing: using a random key (CSRF tokens will not work across replicas)")
		sessionKey = string(crypto.RandomBytes(32))
	}

	var kvs kv.KV = kv.NewMemory()
	if cfg.RedisURL != "" {
		r, err := kv.NewRedis(cfg.RedisURL)
		if err != nil {
			return fmt.Errorf("redis: %w", err)
		}
		kvs = r
	}
	log.Info("kv backend", "backend", kvs.Name(), "version", version)

	authSvc := auth.NewService(st, sealer, kvs, auth.Options{Idle: cfg.SessionIdle, Absolute: cfg.SessionAbsolute,
		TrustedTTL: cfg.TrustedDeviceTTL, Issuer: cfg.TOTPIssuer, SessionKey: []byte(sessionKey)})
	clusters := cluster.NewManager(st, sealer, log)
	ui, err := fs.Sub(webui.FS, "dist")
	if err != nil {
		return err
	}
	srv := &httpapi.Server{Cfg: cfg, Log: log, St: st, Sealer: sealer, KP: kp, KV: kvs, Auth: authSvc,
		RBAC: rbac.NewResolver(st), Clusters: clusters, Audit: audit.New(st, log), UI: ui}

	_ = st.CloseDanglingExecSessions(ctx, cfg.ExecMaxDuration+10*time.Minute)
	go clusters.HealthLoop(ctx, 2*time.Minute)
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = st.PurgeExpired(ctx)
			}
		}
	}()

	httpSrv := &http.Server{Addr: cfg.ListenAddr, Handler: srv.Router(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.Handler())
	metricsSrv := &http.Server{Addr: cfg.MetricsAddr, Handler: metricsMux, ReadHeaderTimeout: 5 * time.Second}

	go func() { _ = metricsSrv.ListenAndServe() }()
	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.ListenAddr, "metrics", cfg.MetricsAddr)
		errCh <- httpSrv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = metricsSrv.Shutdown(sctx)
	return httpSrv.Shutdown(sctx)
}
