package cluster

import (
	"strings"
	"testing"
)

const kcExec = `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster: {server: https://1.2.3.4:6443, insecure-skip-tls-verify: true}
users:
- name: u
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1, command: /bin/evil}
contexts:
- name: x
  context: {cluster: c, user: u}
current-context: x
`

const kcToken = `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster: {server: https://1.2.3.4:6443, insecure-skip-tls-verify: true}
users:
- name: u
  user: {token: abc}
contexts:
- name: x
  context: {cluster: c, user: u}
current-context: x
`

func TestRejectExecPlugin(t *testing.T) {
	_, err := (&Credential{Type: "kubeconfig", Kubeconfig: kcExec}).RestConfig()
	if err == nil || !strings.Contains(err.Error(), "exec") {
		t.Fatalf("expected exec rejection, got %v", err)
	}
}

func TestKubeconfigToken(t *testing.T) {
	cfg, err := (&Credential{Type: "kubeconfig", Kubeconfig: kcToken}).RestConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "https://1.2.3.4:6443" || cfg.BearerToken != "abc" {
		t.Fatalf("%+v", cfg)
	}
}

func TestTokenRequiresHTTPSAndCA(t *testing.T) {
	if _, err := (&Credential{Type: "token", Server: "http://x", Token: "t", CA: "x"}).RestConfig(); err == nil {
		t.Fatal("http accepted")
	}
	if _, err := (&Credential{Type: "token", Server: "https://x", Token: "t"}).RestConfig(); err == nil {
		t.Fatal("missing CA accepted")
	}
}

func TestImpersonationUser(t *testing.T) {
	if got := ImpersonationUser("Jane.Doe@Example.com"); got != "devconsole:jane.doe@example.com" {
		t.Fatal(got)
	}
}
