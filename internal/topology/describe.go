package topology

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/kubectl/pkg/describe"
	"sigs.k8s.io/yaml"

	"devconsole/internal/cluster"
)

type kindInfo struct {
	GVR  schema.GroupVersionResource
	Kind string
}

var kinds = map[string]kindInfo{
	"pod":                     {schema.GroupVersionResource{Version: "v1", Resource: "pods"}, "Pod"},
	"service":                 {schema.GroupVersionResource{Version: "v1", Resource: "services"}, "Service"},
	"configmap":               {schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}, "ConfigMap"},
	"secret":                  {schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, "Secret"},
	"deployment":              {schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, "Deployment"},
	"replicaset":              {schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, "ReplicaSet"},
	"statefulset":             {schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, "StatefulSet"},
	"horizontalpodautoscaler": {schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, "HorizontalPodAutoscaler"},
	"hpa":                     {schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, "HorizontalPodAutoscaler"},
	"ingress":                 {schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, "Ingress"},
}

func resolveKind(c *cluster.Conn, kind string) (kindInfo, error) {
	k := strings.ToLower(kind)
	if k == "ingressroute" {
		if c.IRGVR == nil {
			return kindInfo{}, fmt.Errorf("IngressRoute CRD not available on this cluster")
		}
		return kindInfo{*c.IRGVR, "IngressRoute"}, nil
	}
	ki, ok := kinds[k]
	if !ok {
		return kindInfo{}, fmt.Errorf("unsupported kind %q", kind)
	}
	return ki, nil
}

// Describe renders `kubectl describe` output using the user's impersonated config.
func Describe(ctx context.Context, c *cluster.Conn, cfg *rest.Config, ns, kind, name string) (string, error) {
	ki, err := resolveKind(c, kind)
	if err != nil {
		return "", err
	}
	gvk := ki.GVR.GroupVersion().WithKind(ki.Kind)
	var d describe.ResourceDescriber
	if dd, ok := describe.DescriberFor(gvk.GroupKind(), cfg); ok {
		d = dd
	} else {
		mapping := &meta.RESTMapping{Resource: ki.GVR, GroupVersionKind: gvk, Scope: meta.RESTScopeNamespace}
		gd, ok := describe.GenericDescriberFor(mapping, cfg)
		if !ok {
			return "", fmt.Errorf("no describer for %s", ki.Kind)
		}
		d = gd
	}
	return d.Describe(ns, name, describe.DescriberSettings{ShowEvents: false, ChunkSize: 500})
}

// YAML returns the object without managedFields; Secret values are always masked.
func YAML(ctx context.Context, c *cluster.Conn, dyn dynamic.Interface, ns, kind, name string) (string, *unstructured.Unstructured, error) {
	ki, err := resolveKind(c, kind)
	if err != nil {
		return "", nil, err
	}
	u, err := dyn.Resource(ki.GVR).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", nil, err
	}
	obj := u.DeepCopy()
	unstructured.RemoveNestedField(obj.Object, "metadata", "managedFields")
	if ki.Kind == "Secret" {
		MaskSecret(obj)
	}
	b, err := yaml.Marshal(obj.Object)
	return string(b), u, err
}

// MaskSecret replaces every value with its size and removes fields that may
// carry plaintext copies (stringData, last-applied-configuration).
func MaskSecret(obj *unstructured.Unstructured) {
	data, _, _ := unstructured.NestedMap(obj.Object, "data")
	masked := map[string]any{}
	for k, v := range data {
		s, _ := v.(string)
		masked[k] = fmt.Sprintf("•••••• (hidden, %d bytes)", len(s)*3/4)
	}
	if len(masked) > 0 {
		_ = unstructured.SetNestedMap(obj.Object, masked, "data")
	}
	unstructured.RemoveNestedField(obj.Object, "stringData")
	ann := obj.GetAnnotations()
	if ann != nil {
		delete(ann, "kubectl.kubernetes.io/last-applied-configuration")
		obj.SetAnnotations(ann)
	}
}

type Event struct {
	Type    string    `json:"type"`
	Reason  string    `json:"reason"`
	Message string    `json:"message"`
	Count   int32     `json:"count"`
	Last    time.Time `json:"last"`
	Source  string    `json:"source"`
}

// Events lists events.k8s.io/v1 events regarding the object.
func Events(ctx context.Context, cs kubernetes.Interface, ns, uid string) ([]Event, error) {
	list, err := cs.EventsV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: "regarding.uid=" + uid})
	if err != nil {
		return nil, err
	}
	out := []Event{}
	for _, e := range list.Items {
		last := e.EventTime.Time
		if e.Series != nil {
			last = e.Series.LastObservedTime.Time
		}
		if last.IsZero() {
			last = e.DeprecatedLastTimestamp.Time
		}
		if last.IsZero() {
			last = e.CreationTimestamp.Time
		}
		count := e.DeprecatedCount
		if e.Series != nil {
			count = e.Series.Count
		}
		if count == 0 {
			count = 1
		}
		out = append(out, Event{Type: e.Type, Reason: e.Reason, Message: e.Note, Count: count, Last: last, Source: e.ReportingController})
	}
	sortEvents(out)
	return out, nil
}

func sortEvents(ev []Event) {
	for i := 1; i < len(ev); i++ {
		for j := i; j > 0 && ev[j].Last.After(ev[j-1].Last); j-- {
			ev[j], ev[j-1] = ev[j-1], ev[j]
		}
	}
}
