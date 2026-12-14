// Package topology builds the IngressRoute/Ingress → Service → Deployment →
// ReplicaSet → Pod graph (plus HPA, ConfigMap, Secret) from informer caches.
package topology

import (
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"

	"devconsole/internal/cluster"
)

const (
	AnnoJenkinsJob = "devconsole/jenkins-job"
	AnnoBuild      = "devconsole/build"
)

type Node struct {
	ID       string         `json:"id"`
	Kind     string         `json:"kind"`
	Name     string         `json:"name"`
	Status   string         `json:"status"` // ok | warn | fail | none
	Subtitle string         `json:"subtitle"`
	Info     string         `json:"info"`
	Meta     map[string]any `json:"meta,omitempty"`
}

type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type Graph struct {
	Namespace string    `json:"namespace"`
	Nodes     []Node    `json:"nodes"`
	Edges     []Edge    `json:"edges"`
	UpdatedAt time.Time `json:"updated_at"`
}

func id(kind, name string) string { return strings.ToLower(kind) + "/" + name }

// PodStatus summarizes a pod like the mockup: ok, warn (restarts / not ready) or fail.
func PodStatus(p *corev1.Pod) (status, reason string, restarts int32, ready, total int) {
	total = len(p.Spec.Containers)
	for _, cs := range p.Status.ContainerStatuses {
		restarts += cs.RestartCount
		if cs.Ready {
			ready++
		}
		if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "ContainerCreating" {
			reason = w.Reason
		}
		if t := cs.State.Terminated; t != nil && reason == "" {
			reason = t.Reason
		}
	}
	switch {
	case p.DeletionTimestamp != nil:
		return "warn", "Terminating", restarts, ready, total
	case p.Status.Phase == corev1.PodFailed:
		if reason == "" {
			reason = string(p.Status.Reason)
		}
		return "fail", orStr(reason, "Failed"), restarts, ready, total
	case p.Status.Phase == corev1.PodSucceeded:
		return "none", "Completed", restarts, ready, total
	case reason == "CrashLoopBackOff" || reason == "ImagePullBackOff" || reason == "ErrImagePull" || reason == "CreateContainerConfigError" || reason == "OOMKilled":
		return "fail", reason, restarts, ready, total
	case p.Status.Phase == corev1.PodPending:
		return "warn", orStr(reason, "Pending"), restarts, ready, total
	case ready < total:
		return "warn", orStr(reason, "NotReady"), restarts, ready, total
	case restarts > 0:
		return "warn", fmt.Sprintf("%d restart%s", restarts, plural(restarts)), restarts, ready, total
	}
	return "ok", "Running", restarts, ready, total
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func plural(n int32) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func shortImage(img string) string {
	if i := strings.LastIndex(img, "/"); i >= 0 {
		img = img[i+1:]
	}
	return img
}

func imageTag(img string) string {
	if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") {
		return img[i+1:]
	}
	return "latest"
}

// Build constructs the graph for one namespace from the connection's informer caches.
func Build(c *cluster.Conn, ns string) (*Graph, error) {
	f := c.Factory
	sel := labels.Everything()
	pods, err := f.Core().V1().Pods().Lister().Pods(ns).List(sel)
	if err != nil {
		return nil, err
	}
	svcs, _ := f.Core().V1().Services().Lister().Services(ns).List(sel)
	deps, _ := f.Apps().V1().Deployments().Lister().Deployments(ns).List(sel)
	rss, _ := f.Apps().V1().ReplicaSets().Lister().ReplicaSets(ns).List(sel)
	sts, _ := f.Apps().V1().StatefulSets().Lister().StatefulSets(ns).List(sel)
	hpas, _ := f.Autoscaling().V2().HorizontalPodAutoscalers().Lister().HorizontalPodAutoscalers(ns).List(sel)
	ings, _ := f.Networking().V1().Ingresses().Lister().Ingresses(ns).List(sel)

	g := &Graph{Namespace: ns, UpdatedAt: time.Now()}
	nodes := map[string]*Node{}
	add := func(n Node) *Node {
		if ex, ok := nodes[n.ID]; ok {
			return ex
		}
		nn := n
		nodes[n.ID] = &nn
		return &nn
	}
	edges := map[Edge]bool{}
	link := func(a, b string) {
		if a != b {
			edges[Edge{a, b}] = true
		}
	}

	rsByName := map[string]*appsv1.ReplicaSet{}
	for _, rs := range rss {
		rsByName[rs.Name] = rs
	}
	// owner of each pod: "deployment/x", "statefulset/x", "replicaset/x" or "".
	podOwner := map[string]string{}
	podRS := map[string]string{}
	for _, p := range pods {
		for _, o := range p.OwnerReferences {
			if o.Controller == nil || !*o.Controller {
				continue
			}
			switch o.Kind {
			case "ReplicaSet":
				podRS[p.Name] = o.Name
				podOwner[p.Name] = id("replicaset", o.Name)
				if rs := rsByName[o.Name]; rs != nil {
					for _, ro := range rs.OwnerReferences {
						if ro.Kind == "Deployment" {
							podOwner[p.Name] = id("deployment", ro.Name)
						}
					}
				}
			case "StatefulSet":
				podOwner[p.Name] = id("statefulset", o.Name)
			default:
				podOwner[p.Name] = id(o.Kind, o.Name)
			}
		}
	}

	// Pods
	for _, p := range pods {
		st, reason, restarts, ready, total := PodStatus(p)
		add(Node{ID: id("pod", p.Name), Kind: "Pod", Name: p.Name, Status: st,
			Subtitle: p.Spec.NodeName, Info: reason,
			Meta: map[string]any{"ready": ready, "total": total, "restarts": restarts, "phase": string(p.Status.Phase),
				"ip": p.Status.PodIP, "node": p.Spec.NodeName, "containers": containerNames(p.Spec.Containers),
				"owner": podOwner[p.Name], "created": p.CreationTimestamp.Time}})
	}

	refs := func(owner string, spec corev1.PodSpec) {
		cms, secs := map[string]bool{}, map[string]bool{}
		for _, ctr := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
			for _, ef := range ctr.EnvFrom {
				if ef.ConfigMapRef != nil {
					cms[ef.ConfigMapRef.Name] = true
				}
				if ef.SecretRef != nil {
					secs[ef.SecretRef.Name] = true
				}
			}
			for _, e := range ctr.Env {
				if e.ValueFrom == nil {
					continue
				}
				if r := e.ValueFrom.ConfigMapKeyRef; r != nil {
					cms[r.Name] = true
				}
				if r := e.ValueFrom.SecretKeyRef; r != nil {
					secs[r.Name] = true
				}
			}
		}
		for _, v := range spec.Volumes {
			if v.ConfigMap != nil {
				cms[v.ConfigMap.Name] = true
			}
			if v.Secret != nil {
				secs[v.Secret.SecretName] = true
			}
			if v.Projected != nil {
				for _, s := range v.Projected.Sources {
					if s.ConfigMap != nil {
						cms[s.ConfigMap.Name] = true
					}
					if s.Secret != nil {
						secs[s.Secret.Name] = true
					}
				}
			}
		}
		for n := range cms {
			if strings.HasPrefix(n, "kube-root-ca") {
				continue
			}
			add(Node{ID: id("configmap", n), Kind: "ConfigMap", Name: n, Status: "none", Subtitle: "cm/" + n})
			link(owner, id("configmap", n))
		}
		for n := range secs {
			add(Node{ID: id("secret", n), Kind: "Secret", Name: n, Status: "none", Subtitle: "secret/" + n})
			link(owner, id("secret", n))
		}
	}

	// Deployments + active ReplicaSets
	for _, d := range deps {
		desired := int32(1)
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		st := "ok"
		switch {
		case d.Status.AvailableReplicas < desired:
			st = "warn"
		case d.Status.UpdatedReplicas < desired:
			st = "warn"
		}
		for _, cnd := range d.Status.Conditions {
			if cnd.Type == appsv1.DeploymentProgressing && cnd.Reason == "ProgressDeadlineExceeded" {
				st = "fail"
			}
		}
		var images []string
		for _, ctr := range d.Spec.Template.Spec.Containers {
			images = append(images, ctr.Image)
		}
		var curRS string
		for _, rs := range rss {
			if !ownedBy(rs.OwnerReferences, "Deployment", d.Name) {
				continue
			}
			if rs.Annotations["deployment.kubernetes.io/revision"] == d.Annotations["deployment.kubernetes.io/revision"] {
				curRS = rs.Name
			}
		}
		sub := ""
		if curRS != "" {
			sub = "rs " + strings.TrimPrefix(curRS, d.Name+"-")
		}
		if len(images) > 0 {
			sub += " · " + imageTag(images[0])
		}
		add(Node{ID: id("deployment", d.Name), Kind: "Deployment", Name: d.Name, Status: st,
			Subtitle: strings.TrimPrefix(sub, " · "),
			Info:     fmt.Sprintf("%d/%d ready", d.Status.ReadyReplicas, desired),
			Meta: map[string]any{"desired": desired, "ready": d.Status.ReadyReplicas, "updated": d.Status.UpdatedReplicas,
				"available": d.Status.AvailableReplicas, "images": images, "jenkins_job": d.Annotations[AnnoJenkinsJob],
				"build": d.Annotations[AnnoBuild], "revision": d.Annotations["deployment.kubernetes.io/revision"], "current_rs": curRS}})
		refs(id("deployment", d.Name), d.Spec.Template.Spec)
		for _, rs := range rss {
			if !ownedBy(rs.OwnerReferences, "Deployment", d.Name) {
				continue
			}
			if rs.Status.Replicas == 0 && rs.Name != curRS {
				continue // old, scaled-down ReplicaSets clutter the graph
			}
			want := int32(0)
			if rs.Spec.Replicas != nil {
				want = *rs.Spec.Replicas
			}
			rst := "ok"
			if rs.Status.ReadyReplicas < want {
				rst = "warn"
			}
			add(Node{ID: id("replicaset", rs.Name), Kind: "ReplicaSet", Name: rs.Name, Status: rst,
				Subtitle: shortImage(firstImage(rs.Spec.Template.Spec.Containers)),
				Info:     fmt.Sprintf("%d/%d ready", rs.Status.ReadyReplicas, want),
				Meta:     map[string]any{"current": rs.Name == curRS}})
			link(id("deployment", d.Name), id("replicaset", rs.Name))
		}
	}
	for _, s := range sts {
		desired := int32(1)
		if s.Spec.Replicas != nil {
			desired = *s.Spec.Replicas
		}
		st := "ok"
		if s.Status.ReadyReplicas < desired {
			st = "warn"
		}
		add(Node{ID: id("statefulset", s.Name), Kind: "StatefulSet", Name: s.Name, Status: st,
			Subtitle: imageTag(firstImage(s.Spec.Template.Spec.Containers)),
			Info:     fmt.Sprintf("%d/%d ready", s.Status.ReadyReplicas, desired),
			Meta:     map[string]any{"desired": desired, "ready": s.Status.ReadyReplicas}})
		refs(id("statefulset", s.Name), s.Spec.Template.Spec)
	}
	// Workload → Pod edges
	for _, p := range pods {
		if rs := podRS[p.Name]; rs != "" && nodes[id("replicaset", rs)] != nil {
			link(id("replicaset", rs), id("pod", p.Name))
		} else if o := podOwner[p.Name]; o != "" && nodes[o] != nil {
			link(o, id("pod", p.Name))
		}
	}

	// Services
	for _, s := range svcs {
		var ports []string
		for _, p := range s.Spec.Ports {
			ports = append(ports, fmt.Sprintf("%d", p.Port))
		}
		n := add(Node{ID: id("service", s.Name), Kind: "Service", Name: s.Name, Status: "ok",
			Subtitle: fmt.Sprintf("%s :%s", s.Spec.Type, strings.Join(ports, ",")),
			Meta:     map[string]any{"type": string(s.Spec.Type), "cluster_ip": s.Spec.ClusterIP, "selector": s.Spec.Selector}})
		if len(s.Spec.Selector) == 0 {
			n.Info = "no selector"
			n.Status = "none"
			continue
		}
		selector := labels.SelectorFromSet(s.Spec.Selector)
		endpoints := 0
		targets := map[string]bool{}
		for _, p := range pods {
			if !selector.Matches(labels.Set(p.Labels)) {
				continue
			}
			if isReady(p) {
				endpoints++
			}
			if o := podOwner[p.Name]; o != "" && (strings.HasPrefix(o, "deployment/") || strings.HasPrefix(o, "statefulset/")) {
				targets[o] = true
			} else {
				targets[id("pod", p.Name)] = true
			}
		}
		for _, d := range deps {
			if selector.Matches(labels.Set(d.Spec.Template.Labels)) {
				targets[id("deployment", d.Name)] = true
			}
		}
		for t := range targets {
			if nodes[t] != nil {
				link(n.ID, t)
			}
		}
		n.Info = fmt.Sprintf("%d endpoint%s", endpoints, plural(int32(endpoints)))
		if endpoints == 0 {
			n.Status = "warn"
		}
	}

	// HPA
	for _, h := range hpas {
		tgt := id(h.Spec.ScaleTargetRef.Kind, h.Spec.ScaleTargetRef.Name)
		metric := ""
		for _, m := range h.Spec.Metrics {
			if m.Resource != nil && m.Resource.Target.AverageUtilization != nil {
				metric = fmt.Sprintf("%s %d%%", m.Resource.Name, *m.Resource.Target.AverageUtilization)
			}
		}
		min := int32(1)
		if h.Spec.MinReplicas != nil {
			min = *h.Spec.MinReplicas
		}
		add(Node{ID: id("hpa", h.Name), Kind: "HorizontalPodAutoscaler", Name: h.Name, Status: "none",
			Subtitle: strings.TrimSpace(fmt.Sprintf("hpa · %d–%d · %s", min, h.Spec.MaxReplicas, metric)),
			Info:     fmt.Sprintf("current %d", h.Status.CurrentReplicas)})
		if nodes[tgt] != nil {
			link(tgt, id("hpa", h.Name))
		}
	}

	// Ingress
	for _, in := range ings {
		var hosts []string
		backends := map[string]bool{}
		for _, r := range in.Spec.Rules {
			if r.Host != "" {
				hosts = append(hosts, r.Host)
			}
			if r.HTTP != nil {
				for _, p := range r.HTTP.Paths {
					if p.Backend.Service != nil {
						backends[p.Backend.Service.Name] = true
					}
				}
			}
		}
		if in.Spec.DefaultBackend != nil && in.Spec.DefaultBackend.Service != nil {
			backends[in.Spec.DefaultBackend.Service.Name] = true
		}
		n := add(Node{ID: id("ingress", in.Name), Kind: "Ingress", Name: in.Name, Status: "ok",
			Subtitle: strings.Join(hosts, ", "), Info: tlsInfo(len(in.Spec.TLS) > 0, "Ingress")})
		for b := range backends {
			if nodes[id("service", b)] != nil {
				link(n.ID, id("service", b))
			}
		}
	}

	// Traefik IngressRoute
	if c.IRGVR != nil {
		objs, err := c.DynFact.ForResource(*c.IRGVR).Lister().ByNamespace(ns).List(sel)
		if err == nil {
			for _, o := range objs {
				u, ok := o.(*unstructured.Unstructured)
				if !ok {
					continue
				}
				routes, _, _ := unstructured.NestedSlice(u.Object, "spec", "routes")
				_, hasTLS, _ := unstructured.NestedFieldNoCopy(u.Object, "spec", "tls")
				var matches []string
				backends := map[string]bool{}
				for _, r := range routes {
					rm, _ := r.(map[string]any)
					if m, _ := rm["match"].(string); m != "" {
						matches = append(matches, m)
					}
					svcsList, _ := rm["services"].([]any)
					for _, s := range svcsList {
						sm, _ := s.(map[string]any)
						kind, _ := sm["kind"].(string)
						name, _ := sm["name"].(string)
						if (kind == "" || kind == "Service") && name != "" {
							backends[name] = true
						}
					}
				}
				n := add(Node{ID: id("ingressroute", u.GetName()), Kind: "IngressRoute", Name: u.GetName(), Status: "ok",
					Subtitle: hostsFromMatch(matches), Info: tlsInfo(hasTLS, "Traefik")})
				for b := range backends {
					if nodes[id("service", b)] != nil {
						link(n.ID, id("service", b))
					}
				}
			}
		}
	}

	for _, n := range nodes {
		g.Nodes = append(g.Nodes, *n)
	}
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].ID < g.Nodes[j].ID })
	for e := range edges {
		if nodes[e.From] != nil && nodes[e.To] != nil {
			g.Edges = append(g.Edges, e)
		}
	}
	sort.Slice(g.Edges, func(i, j int) bool {
		if g.Edges[i].From != g.Edges[j].From {
			return g.Edges[i].From < g.Edges[j].From
		}
		return g.Edges[i].To < g.Edges[j].To
	})
	return g, nil
}

func tlsInfo(tls bool, what string) string {
	if tls {
		return what + " · TLS"
	}
	return what
}

// hostsFromMatch extracts Host(`a`) / PathPrefix(`/b`) into "a/b".
func hostsFromMatch(ms []string) string {
	var out []string
	for _, m := range ms {
		host, path := between(m, "Host(`", "`)"), between(m, "PathPrefix(`", "`)")
		s := host + path
		if s == "" {
			s = m
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	j := strings.Index(s, b)
	if j < 0 {
		return ""
	}
	return s[:j]
}

type metav1OwnerRef = metav1.OwnerReference

func ownedBy(refs []metav1OwnerRef, kind, name string) bool {
	for _, o := range refs {
		if o.Kind == kind && o.Name == name {
			return true
		}
	}
	return false
}

func firstImage(cs []corev1.Container) string {
	if len(cs) == 0 {
		return ""
	}
	return cs[0].Image
}

func containerNames(cs []corev1.Container) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Name
	}
	return out
}

func isReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
