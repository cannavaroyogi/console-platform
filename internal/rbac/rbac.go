// Package rbac evaluates cluster bindings: which clusters, namespaces and
// actions a user may use (plan.md section 4.3). Kubernetes RBAC (through
// impersonation) is the second, outer fence.
package rbac

import (
	"context"
	"slices"

	"devconsole/internal/store"
)

type Permission string

const (
	View    Permission = "view"
	Logs    Permission = "logs"
	Exec    Permission = "exec"
	Restart Permission = "restart"
	Scale   Permission = "scale"
	Deploy  Permission = "deploy"
)

var All = []Permission{View, Logs, Exec, Restart, Scale, Deploy}

func Valid(p string) bool { return slices.Contains(All, Permission(p)) }

// Access is the merged grant of one user on one cluster.
type Access struct {
	AllNamespaces bool
	// namespace -> permissions; key "*" holds permissions valid for every namespace.
	ns map[string]map[Permission]bool
}

func (a *Access) Namespaces() (all bool, list []string) {
	for n := range a.ns {
		if n != "*" {
			list = append(list, n)
		}
	}
	slices.Sort(list)
	return a.AllNamespaces, list
}

func (a *Access) Can(ns string, p Permission) bool {
	if a == nil {
		return false
	}
	if a.ns["*"][p] || a.ns[ns][p] {
		return true
	}
	// Every other permission implies view.
	if p == View {
		for _, m := range []map[Permission]bool{a.ns["*"], a.ns[ns]} {
			if len(m) > 0 {
				return true
			}
		}
	}
	return false
}

// CanAny reports whether the user has permission p in at least one namespace.
func (a *Access) CanAny(p Permission) bool {
	for n := range a.ns {
		if a.Can(n, p) {
			return true
		}
	}
	return false
}

// Permissions returns the permissions in namespace ns.
func (a *Access) Permissions(ns string) []string {
	var out []string
	for _, p := range All {
		if a.Can(ns, p) {
			out = append(out, string(p))
		}
	}
	return out
}

type Resolver struct{ st *store.Store }

func NewResolver(st *store.Store) *Resolver { return &Resolver{st: st} }

// ForUser returns cluster id -> Access for the user. Admins get full access
// to every registered cluster.
func (r *Resolver) ForUser(ctx context.Context, u *store.User) (map[int64]*Access, error) {
	out := map[int64]*Access{}
	if u.Role == "admin" {
		cs, err := r.st.ListClusters(ctx)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			a := &Access{AllNamespaces: true, ns: map[string]map[Permission]bool{"*": {}}}
			for _, p := range All {
				a.ns["*"][p] = true
			}
			out[c.ID] = a
		}
		return out, nil
	}
	bs, err := r.st.BindingsForUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for _, b := range bs {
		a := out[b.ClusterID]
		if a == nil {
			a = &Access{ns: map[string]map[Permission]bool{}}
			out[b.ClusterID] = a
		}
		for _, n := range b.Namespaces {
			if n == "*" {
				a.AllNamespaces = true
			}
			if a.ns[n] == nil {
				a.ns[n] = map[Permission]bool{}
			}
			for _, p := range b.Permissions {
				a.ns[n][Permission(p)] = true
			}
		}
	}
	return out, nil
}

func (r *Resolver) ForCluster(ctx context.Context, u *store.User, clusterID int64) (*Access, error) {
	m, err := r.ForUser(ctx, u)
	if err != nil {
		return nil, err
	}
	return m[clusterID], nil
}
