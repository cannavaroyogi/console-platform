package pods

import (
	"fmt"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/labels"

	"devconsole/internal/cluster"
	"devconsole/internal/topology"
)

type RSInfo struct {
	Name     string    `json:"name"`
	Hash     string    `json:"hash"`
	Images   []string  `json:"images"`
	Desired  int32     `json:"desired"`
	Ready    int32     `json:"ready"`
	Revision string    `json:"revision"`
	Created  time.Time `json:"created"`
	Current  bool      `json:"current"`
}

type RolloutPod struct {
	Name   string `json:"name"`
	RS     string `json:"rs"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Ready  bool   `json:"ready"`
}

// RolloutStatus mirrors `kubectl rollout status` logic (plan.md 7.6).
type RolloutStatus struct {
	State       string       `json:"state"` // rolling_out | completed | stuck
	Message     string       `json:"message"`
	Deployment  string       `json:"deployment"`
	Desired     int32        `json:"desired"`
	Updated     int32        `json:"updated"`
	Available   int32        `json:"available"`
	Ready       int32        `json:"ready"`
	Generation  int64        `json:"generation"`
	Observed    int64        `json:"observed_generation"`
	Build       string       `json:"build"`
	JenkinsJob  string       `json:"jenkins_job"`
	Images      []string     `json:"images"`
	ReplicaSets []RSInfo     `json:"replica_sets"`
	Pods        []RolloutPod `json:"pods"`
}

func Rollout(c *cluster.Conn, ns, name string) (*RolloutStatus, error) {
	d, err := c.Factory.Apps().V1().Deployments().Lister().Deployments(ns).Get(name)
	if err != nil {
		return nil, err
	}
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	st := &RolloutStatus{Deployment: name, Desired: desired, Updated: d.Status.UpdatedReplicas, Available: d.Status.AvailableReplicas,
		Ready: d.Status.ReadyReplicas, Generation: d.Generation, Observed: d.Status.ObservedGeneration,
		Build: d.Annotations[topology.AnnoBuild], JenkinsJob: d.Annotations[topology.AnnoJenkinsJob]}
	for _, ct := range d.Spec.Template.Spec.Containers {
		st.Images = append(st.Images, ct.Image)
	}
	rev := d.Annotations["deployment.kubernetes.io/revision"]
	rss, _ := c.Factory.Apps().V1().ReplicaSets().Lister().ReplicaSets(ns).List(labels.Everything())
	owned := map[string]bool{}
	for _, rs := range rss {
		if !ownedByDeploy(rs, name) {
			continue
		}
		owned[rs.Name] = true
		want := int32(0)
		if rs.Spec.Replicas != nil {
			want = *rs.Spec.Replicas
		}
		info := RSInfo{Name: rs.Name, Hash: rs.Labels["pod-template-hash"], Desired: want, Ready: rs.Status.ReadyReplicas,
			Revision: rs.Annotations["deployment.kubernetes.io/revision"], Created: rs.CreationTimestamp.Time}
		info.Current = info.Revision == rev
		for _, ct := range rs.Spec.Template.Spec.Containers {
			info.Images = append(info.Images, ct.Image)
		}
		if want > 0 || rs.Status.Replicas > 0 || info.Current {
			st.ReplicaSets = append(st.ReplicaSets, info)
		}
	}
	sort.Slice(st.ReplicaSets, func(i, j int) bool { return st.ReplicaSets[i].Created.After(st.ReplicaSets[j].Created) })

	pl, _ := c.Factory.Core().V1().Pods().Lister().Pods(ns).List(labels.Everything())
	stuckReason := ""
	for _, p := range pl {
		rs := ""
		for _, o := range p.OwnerReferences {
			if o.Kind == "ReplicaSet" && owned[o.Name] {
				rs = o.Name
			}
		}
		if rs == "" {
			continue
		}
		s, reason, _, ready, total := topology.PodStatus(p)
		st.Pods = append(st.Pods, RolloutPod{Name: p.Name, RS: rs, Status: s, Reason: reason, Ready: ready == total})
		if s == "fail" && stuckReason == "" {
			stuckReason = fmt.Sprintf("%s: %s", p.Name, reason)
		}
	}
	sort.Slice(st.Pods, func(i, j int) bool { return st.Pods[i].Name < st.Pods[j].Name })

	var progressing *appsv1.DeploymentCondition
	for i := range d.Status.Conditions {
		if d.Status.Conditions[i].Type == appsv1.DeploymentProgressing {
			progressing = &d.Status.Conditions[i]
		}
	}
	switch {
	case progressing != nil && progressing.Reason == "ProgressDeadlineExceeded":
		st.State, st.Message = "stuck", progressing.Message
		if stuckReason != "" {
			st.Message = stuckReason + " — " + st.Message
		}
	case d.Generation > d.Status.ObservedGeneration:
		st.State, st.Message = "rolling_out", "waiting for deployment spec update to be observed"
	case d.Status.UpdatedReplicas < desired:
		st.State, st.Message = "rolling_out", fmt.Sprintf("%d of %d new replicas have been updated", d.Status.UpdatedReplicas, desired)
	case d.Status.Replicas > d.Status.UpdatedReplicas:
		st.State, st.Message = "rolling_out", fmt.Sprintf("%d old replicas are pending termination", d.Status.Replicas-d.Status.UpdatedReplicas)
	case d.Status.AvailableReplicas < d.Status.UpdatedReplicas:
		st.State, st.Message = "rolling_out", fmt.Sprintf("%d of %d updated replicas are available", d.Status.AvailableReplicas, d.Status.UpdatedReplicas)
	default:
		st.State, st.Message = "completed", "successfully rolled out"
	}
	if st.State == "rolling_out" && stuckReason != "" {
		st.Message += " · " + stuckReason
	}
	return st, nil
}

func ownedByDeploy(rs *appsv1.ReplicaSet, name string) bool {
	for _, o := range rs.OwnerReferences {
		if o.Kind == "Deployment" && o.Name == name {
			return true
		}
	}
	return false
}
