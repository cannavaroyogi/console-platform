// Package pods lists pods with metrics and performs restart / scale.
package pods

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"devconsole/internal/cluster"
	"devconsole/internal/topology"
)

type Container struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	LastTerm string `json:"last_terminated,omitempty"`
	CPUm     int64  `json:"cpu_m"`
	MemBytes int64  `json:"mem_bytes"`
	CPUReqm  int64  `json:"cpu_req_m"`
	CPULimm  int64  `json:"cpu_lim_m"`
	MemLim   int64  `json:"mem_lim"`
	MemReq   int64  `json:"mem_req"`
}

type Pod struct {
	Name       string      `json:"name"`
	Namespace  string      `json:"namespace"`
	Status     string      `json:"status"`
	Reason     string      `json:"reason"`
	Phase      string      `json:"phase"`
	Ready      int         `json:"ready"`
	Total      int         `json:"total"`
	Restarts   int32       `json:"restarts"`
	Node       string      `json:"node"`
	IP         string      `json:"ip"`
	Owner      string      `json:"owner"`
	Created    time.Time   `json:"created"`
	CPUm       int64       `json:"cpu_m"`
	MemBytes   int64       `json:"mem_bytes"`
	HasMetrics bool        `json:"has_metrics"`
	Containers []Container `json:"containers"`
	Init       []string    `json:"init_containers"`
}

// metrics cache: polled at most every 15 s per cluster+namespace.
type metricsEntry struct {
	at   time.Time
	data map[string]map[string][2]int64 // pod -> container -> {cpu m, mem bytes}
}

var (
	mcMu  sync.Mutex
	mcMap = map[string]*metricsEntry{}
)

func podMetrics(ctx context.Context, c *cluster.Conn, ns string) map[string]map[string][2]int64 {
	key := fmt.Sprintf("%d/%s", c.ID, ns)
	mcMu.Lock()
	if e, ok := mcMap[key]; ok && time.Since(e.at) < 15*time.Second {
		mcMu.Unlock()
		return e.data
	}
	mcMu.Unlock()
	out := map[string]map[string][2]int64{}
	ml, err := c.Metrics.MetricsV1beta1().PodMetricses(ns).List(ctx, metav1.ListOptions{})
	if err == nil {
		for _, pm := range ml.Items {
			m := map[string][2]int64{}
			for _, cm := range pm.Containers {
				m[cm.Name] = [2]int64{cm.Usage.Cpu().MilliValue(), cm.Usage.Memory().Value()}
			}
			out[pm.Name] = m
		}
	}
	mcMu.Lock()
	mcMap[key] = &metricsEntry{at: time.Now(), data: out}
	mcMu.Unlock()
	return out
}

func q(r corev1.ResourceList, n corev1.ResourceName, milli bool) int64 {
	v, ok := r[n]
	if !ok {
		return 0
	}
	if milli {
		return v.MilliValue()
	}
	return v.Value()
}

// List returns the namespace's pods from the informer cache, enriched with metrics.
func List(ctx context.Context, c *cluster.Conn, ns string, selector labels.Selector) ([]Pod, error) {
	if selector == nil {
		selector = labels.Everything()
	}
	list, err := c.Factory.Core().V1().Pods().Lister().Pods(ns).List(selector)
	if err != nil {
		return nil, err
	}
	met := podMetrics(ctx, c, ns)
	out := make([]Pod, 0, len(list))
	for _, p := range list {
		st, reason, restarts, ready, total := topology.PodStatus(p)
		owner := ""
		for _, o := range p.OwnerReferences {
			if o.Controller != nil && *o.Controller {
				owner = o.Kind + "/" + o.Name
			}
		}
		po := Pod{Name: p.Name, Namespace: p.Namespace, Status: st, Reason: reason, Phase: string(p.Status.Phase),
			Ready: ready, Total: total, Restarts: restarts, Node: p.Spec.NodeName, IP: p.Status.PodIP,
			Owner: owner, Created: p.CreationTimestamp.Time}
		statuses := map[string]corev1.ContainerStatus{}
		for _, cs := range p.Status.ContainerStatuses {
			statuses[cs.Name] = cs
		}
		pm, has := met[p.Name]
		po.HasMetrics = has
		for _, ctr := range p.Spec.Containers {
			cs := statuses[ctr.Name]
			co := Container{Name: ctr.Name, Image: ctr.Image, Ready: cs.Ready, Restarts: cs.RestartCount,
				CPUReqm: q(ctr.Resources.Requests, corev1.ResourceCPU, true), CPULimm: q(ctr.Resources.Limits, corev1.ResourceCPU, true),
				MemReq: q(ctr.Resources.Requests, corev1.ResourceMemory, false), MemLim: q(ctr.Resources.Limits, corev1.ResourceMemory, false)}
			switch {
			case cs.State.Running != nil:
				co.State = "running"
			case cs.State.Waiting != nil:
				co.State, co.Reason = "waiting", cs.State.Waiting.Reason
			case cs.State.Terminated != nil:
				co.State, co.Reason = "terminated", cs.State.Terminated.Reason
			default:
				co.State = "unknown"
			}
			if t := cs.LastTerminationState.Terminated; t != nil {
				co.LastTerm = fmt.Sprintf("%s · exit %d", t.Reason, t.ExitCode)
			}
			if m, ok := pm[ctr.Name]; ok {
				co.CPUm, co.MemBytes = m[0], m[1]
				po.CPUm += m[0]
				po.MemBytes += m[1]
			}
			po.Containers = append(po.Containers, co)
		}
		for _, ic := range p.Spec.InitContainers {
			po.Init = append(po.Init, ic.Name)
		}
		out = append(out, po)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Restart performs `kubectl rollout restart` (patching the pod template annotation).
func Restart(ctx context.Context, cs kubernetes.Interface, ns, deploy string) error {
	patch := map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
		"annotations": map[string]string{"kubectl.kubernetes.io/restartedAt": time.Now().Format(time.RFC3339)}}}}}
	b, _ := json.Marshal(patch)
	_, err := cs.AppsV1().Deployments(ns).Patch(ctx, deploy, types.StrategicMergePatchType, b, metav1.PatchOptions{FieldManager: "devconsole"})
	return err
}

// Scale updates the deployment's scale subresource.
func Scale(ctx context.Context, cs kubernetes.Interface, ns, deploy string, replicas int32) (int32, error) {
	sc, err := cs.AppsV1().Deployments(ns).GetScale(ctx, deploy, metav1.GetOptions{})
	if err != nil {
		return 0, err
	}
	prev := sc.Spec.Replicas
	_, err = cs.AppsV1().Deployments(ns).UpdateScale(ctx, deploy, &autoscalingv1.Scale{
		ObjectMeta: metav1.ObjectMeta{Name: deploy, Namespace: ns, ResourceVersion: sc.ResourceVersion},
		Spec:       autoscalingv1.ScaleSpec{Replicas: replicas},
	}, metav1.UpdateOptions{FieldManager: "devconsole"})
	return prev, err
}
