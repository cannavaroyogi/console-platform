package cluster

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	"devconsole/internal/crypto"
	"devconsole/internal/store"
)

// Impersonated groups (must match devconsole-rbac.yaml).
const ImpersonationGroup = "devconsole:developers"

func ImpersonationUser(email string) string {
	return "devconsole:" + strings.ToLower(email)
}

var IngressRouteGVRs = []schema.GroupVersionResource{
	{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"},
	{Group: "traefik.containo.us", Version: "v1alpha1", Resource: "ingressroutes"},
}

// Conn is a live connection to one cluster using the platform ServiceAccount.
type Conn struct {
	ID       int64
	Name     string
	Env      string
	Base     *rest.Config
	Client   kubernetes.Interface
	Dynamic  dynamic.Interface
	Metrics  metricsclient.Interface
	Factory  informers.SharedInformerFactory
	DynFact  dynamicinformer.DynamicSharedInformerFactory
	IRGVR    *schema.GroupVersionResource
	Hub      *Hub
	stop     chan struct{}
	syncOnce sync.Once
	syncErr  error
}

type Manager struct {
	st     *store.Store
	sealer *crypto.Sealer
	log    *slog.Logger
	mu     sync.Mutex
	conns  map[int64]*Conn
}

func NewManager(st *store.Store, sealer *crypto.Sealer, log *slog.Logger) *Manager {
	return &Manager{st: st, sealer: sealer, log: log, conns: map[int64]*Conn{}}
}

func (m *Manager) Credential(c *store.Cluster) (*Credential, error) {
	pt, err := m.sealer.Open(c.CredentialEnc, crypto.AAD("clusters", "credential_enc", c.ID))
	if err != nil {
		return nil, err
	}
	return ParseCredential(pt)
}

func tune(cfg *rest.Config) *rest.Config {
	cfg = rest.CopyConfig(cfg)
	cfg.QPS, cfg.Burst = 50, 100
	cfg.Timeout = 0 // streams (logs/exec/watch) must not time out
	cfg.UserAgent = "devconsole"
	return cfg
}

// Get returns (and caches) the connection for a cluster.
func (m *Manager) Get(ctx context.Context, id int64) (*Conn, error) {
	m.mu.Lock()
	if c, ok := m.conns[id]; ok {
		m.mu.Unlock()
		return c, nil
	}
	m.mu.Unlock()

	rec, err := m.st.GetCluster(ctx, id)
	if err != nil {
		return nil, err
	}
	cred, err := m.Credential(rec)
	if err != nil {
		return nil, fmt.Errorf("decrypt credential: %w", err)
	}
	base, err := cred.RestConfig()
	if err != nil {
		return nil, err
	}
	base = tune(base)
	cs, err := kubernetes.NewForConfig(base)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(base)
	if err != nil {
		return nil, err
	}
	mc, err := metricsclient.NewForConfig(base)
	if err != nil {
		return nil, err
	}
	c := &Conn{ID: id, Name: rec.Name, Env: rec.Environment, Base: base, Client: cs, Dynamic: dyn, Metrics: mc,
		Factory: informers.NewSharedInformerFactory(cs, 10*time.Minute),
		DynFact: dynamicinformer.NewDynamicSharedInformerFactory(dyn, 10*time.Minute),
		Hub:     NewHub(), stop: make(chan struct{})}

	m.mu.Lock()
	defer m.mu.Unlock()
	if ex, ok := m.conns[id]; ok {
		return ex, nil
	}
	m.conns[id] = c
	return c, nil
}

// EnsureInformers starts the shared informers once and waits for the initial sync.
func (c *Conn) EnsureInformers(ctx context.Context, log *slog.Logger) error {
	c.syncOnce.Do(func() {
		f := c.Factory
		notify := func(obj any) {
			if o, ok := obj.(metav1.Object); ok {
				c.Hub.Notify(o.GetNamespace())
			} else if t, ok := obj.(cache.DeletedFinalStateUnknown); ok {
				if o, ok := t.Obj.(metav1.Object); ok {
					c.Hub.Notify(o.GetNamespace())
				}
			}
		}
		h := cache.ResourceEventHandlerFuncs{AddFunc: notify, UpdateFunc: func(_, n any) { notify(n) }, DeleteFunc: notify}
		for _, inf := range []cache.SharedIndexInformer{
			f.Core().V1().Pods().Informer(),
			f.Core().V1().Services().Informer(),
			f.Apps().V1().Deployments().Informer(),
			f.Apps().V1().ReplicaSets().Informer(),
			f.Apps().V1().StatefulSets().Informer(),
			f.Autoscaling().V2().HorizontalPodAutoscalers().Informer(),
			f.Networking().V1().Ingresses().Informer(),
			f.Core().V1().Namespaces().Informer(),
		} {
			_, _ = inf.AddEventHandler(h)
		}
		// Traefik IngressRoute CRD (optional).
		for _, gvr := range IngressRouteGVRs {
			lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, err := c.Dynamic.Resource(gvr).List(lctx, metav1.ListOptions{Limit: 1})
			cancel()
			if err == nil {
				g := gvr
				c.IRGVR = &g
				_, _ = c.DynFact.ForResource(gvr).Informer().AddEventHandler(h)
				break
			}
		}
		f.Start(c.stop)
		c.DynFact.Start(c.stop)
		sctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		for t, ok := range f.WaitForCacheSync(sctx.Done()) {
			if !ok {
				c.syncErr = fmt.Errorf("informer %v did not sync", t)
			}
		}
		for t, ok := range c.DynFact.WaitForCacheSync(sctx.Done()) {
			if !ok {
				c.syncErr = fmt.Errorf("informer %v did not sync", t)
			}
		}
		if c.syncErr != nil {
			log.Error("informer sync failed", "cluster", c.Name, "err", c.syncErr)
		} else {
			log.Info("informers synced", "cluster", c.Name, "ingressroute", c.IRGVR != nil)
		}
	})
	return c.syncErr
}

// Invalidate drops a cached connection (credential changed or cluster deleted).
func (m *Manager) Invalidate(id int64) {
	m.mu.Lock()
	c, ok := m.conns[id]
	delete(m.conns, id)
	m.mu.Unlock()
	if ok {
		close(c.stop)
		c.Factory.Shutdown()
		c.DynFact.Shutdown()
	}
}

// As returns clients that impersonate the given user (plan.md 4.3): every
// action a user triggers is also checked by Kubernetes RBAC.
func (c *Conn) As(email string) (*rest.Config, kubernetes.Interface, dynamic.Interface, error) {
	cfg := rest.CopyConfig(c.Base)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: ImpersonationUser(email), Groups: []string{ImpersonationGroup}}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	return cfg, cs, dyn, nil
}

type TestResult struct {
	OK          bool     `json:"ok"`
	Version     string   `json:"version,omitempty"`
	Error       string   `json:"error,omitempty"`
	Fingerprint string   `json:"ca_fingerprint,omitempty"`
	Rules       []string `json:"rules,omitempty"`
	Incomplete  bool     `json:"rules_incomplete,omitempty"`
}

// Test checks connectivity (GET /version) and lists the credential's
// permissions with SelfSubjectRulesReview.
func Test(ctx context.Context, cred *Credential) (*TestResult, *rest.Config) {
	cfg, err := cred.RestConfig()
	if err != nil {
		return &TestResult{Error: err.Error()}, nil
	}
	cfg = tune(cfg)
	cfg.Timeout = 10 * time.Second
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return &TestResult{Error: err.Error()}, cfg
	}
	v, err := cs.Discovery().ServerVersion()
	if err != nil {
		return &TestResult{Error: err.Error(), Fingerprint: CAFingerprint(cfg)}, cfg
	}
	res := &TestResult{OK: true, Version: v.GitVersion, Fingerprint: CAFingerprint(cfg)}
	rr, err := cs.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authzv1.SelfSubjectRulesReview{
		Spec: authzv1.SelfSubjectRulesReviewSpec{Namespace: "default"},
	}, metav1.CreateOptions{})
	if err == nil {
		res.Incomplete = rr.Status.Incomplete
		for _, r := range rr.Status.ResourceRules {
			res.Rules = append(res.Rules, fmt.Sprintf("%s %s [%s]", strings.Join(r.Verbs, ","), strings.Join(r.Resources, ","), strings.Join(r.APIGroups, ",")))
		}
	}
	return res, cfg
}

// HealthLoop periodically tests registered clusters and records their status.
func (m *Manager) HealthLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		cs, err := m.st.ListClusters(ctx)
		if err == nil {
			for _, c := range cs {
				cred, err := m.Credential(&c)
				if err != nil {
					_ = m.st.SetClusterStatus(ctx, c.ID, "error", "cannot decrypt credential")
					continue
				}
				tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
				r, _ := Test(tctx, cred)
				cancel()
				if r.OK {
					_ = m.st.SetClusterStatus(ctx, c.ID, "connected", r.Version)
				} else {
					_ = m.st.SetClusterStatus(ctx, c.ID, "unreachable", r.Error)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---- change notification hub ----

// Hub fans informer change notifications out to topology watchers, per namespace.
type Hub struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[string]map[chan struct{}]struct{}{}} }

func (h *Hub) Subscribe(ns string) (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if h.subs[ns] == nil {
		h.subs[ns] = map[chan struct{}]struct{}{}
	}
	h.subs[ns][ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs[ns], ch)
		h.mu.Unlock()
	}
}

func (h *Hub) Notify(ns string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, key := range []string{ns, "*"} {
		for ch := range h.subs[key] {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}
