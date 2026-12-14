package rbac

import "testing"

func TestAccess(t *testing.T) {
	a := &Access{ns: map[string]map[Permission]bool{
		"payment":  {Logs: true, Exec: true},
		"merchant": {View: true},
	}}
	cases := []struct {
		ns   string
		p    Permission
		want bool
	}{
		{"payment", Exec, true},
		{"payment", View, true}, // implied
		{"payment", Scale, false},
		{"merchant", View, true},
		{"merchant", Logs, false},
		{"other", View, false},
	}
	for _, c := range cases {
		if got := a.Can(c.ns, c.p); got != c.want {
			t.Errorf("Can(%s,%s)=%v want %v", c.ns, c.p, got, c.want)
		}
	}
	var nilA *Access
	if nilA.Can("x", View) {
		t.Fatal("nil access must deny")
	}
	w := &Access{AllNamespaces: true, ns: map[string]map[Permission]bool{"*": {Logs: true}}}
	if !w.Can("anything", Logs) || !w.Can("anything", View) || w.Can("anything", Exec) {
		t.Fatal("wildcard")
	}
}
