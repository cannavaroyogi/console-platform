// Package cluster manages registered clusters: credentials, rest.Config cache,
// impersonation and shared informers.
package cluster

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Credential is the plaintext that gets envelope-encrypted into clusters.credential_enc.
type Credential struct {
	Type       string `json:"type"` // "token" | "kubeconfig"
	Server     string `json:"server,omitempty"`
	CA         string `json:"ca,omitempty"` // PEM
	Token      string `json:"token,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
	// Insecure is only honoured for kubeconfigs that say so explicitly; the UI warns.
}

func (c *Credential) Marshal() ([]byte, error) { return json.Marshal(c) }

func ParseCredential(b []byte) (*Credential, error) {
	var c Credential
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// KubeconfigContexts lists context names, so the admin can pick one.
func KubeconfigContexts(kubeconfig string) ([]string, string, error) {
	cfg, err := clientcmd.Load([]byte(kubeconfig))
	if err != nil {
		return nil, "", fmt.Errorf("invalid kubeconfig: %w", err)
	}
	var out []string
	for n := range cfg.Contexts {
		out = append(out, n)
	}
	return out, cfg.CurrentContext, nil
}

// RestConfig validates the credential and builds a rest.Config. Kubeconfigs that
// would run local commands (exec plugin, auth-provider) or read local files are rejected.
func (c *Credential) RestConfig() (*rest.Config, error) {
	switch c.Type {
	case "token":
		if c.Server == "" || c.Token == "" {
			return nil, errors.New("server and token are required")
		}
		u, err := url.Parse(c.Server)
		if err != nil || u.Scheme != "https" {
			return nil, errors.New("server must be an https:// URL")
		}
		if c.CA == "" {
			return nil, errors.New("CA certificate is required")
		}
		if _, err := parseCA([]byte(c.CA)); err != nil {
			return nil, err
		}
		return &rest.Config{
			Host:            c.Server,
			BearerToken:     strings.TrimSpace(c.Token),
			TLSClientConfig: rest.TLSClientConfig{CAData: []byte(c.CA)},
		}, nil
	case "kubeconfig":
		raw, err := clientcmd.Load([]byte(c.Kubeconfig))
		if err != nil {
			return nil, fmt.Errorf("invalid kubeconfig: %w", err)
		}
		ctxName := c.Context
		if ctxName == "" {
			ctxName = raw.CurrentContext
		}
		kctx, ok := raw.Contexts[ctxName]
		if !ok {
			return nil, fmt.Errorf("context %q not found in kubeconfig", ctxName)
		}
		ai := raw.AuthInfos[kctx.AuthInfo]
		cl := raw.Clusters[kctx.Cluster]
		if ai == nil || cl == nil {
			return nil, errors.New("context references missing user or cluster")
		}
		if err := checkAuthInfo(ai); err != nil {
			return nil, err
		}
		if cl.CertificateAuthority != "" {
			return nil, errors.New("certificate-authority file paths are not allowed; embed certificate-authority-data")
		}
		// Keep only the selected context so nothing else lingers in memory.
		min := clientcmdapi.NewConfig()
		min.Clusters["c"] = cl
		min.AuthInfos["u"] = ai
		min.Contexts["x"] = &clientcmdapi.Context{Cluster: "c", AuthInfo: "u", Namespace: kctx.Namespace}
		min.CurrentContext = "x"
		cfg, err := clientcmd.NewDefaultClientConfig(*min, &clientcmd.ConfigOverrides{}).ClientConfig()
		if err != nil {
			return nil, err
		}
		return cfg, nil
	}
	return nil, fmt.Errorf("unknown credential type %q", c.Type)
}

func checkAuthInfo(ai *clientcmdapi.AuthInfo) error {
	switch {
	case ai.Exec != nil:
		return errors.New("kubeconfig uses an exec credential plugin; use a ServiceAccount token instead")
	case ai.AuthProvider != nil:
		return errors.New("kubeconfig uses an auth-provider; use a ServiceAccount token instead")
	case ai.TokenFile != "", ai.ClientCertificate != "", ai.ClientKey != "":
		return errors.New("kubeconfig references local files; embed the data (token, client-certificate-data, client-key-data)")
	case ai.Username != "" || ai.Password != "":
		return errors.New("basic auth is not supported")
	case ai.Impersonate != "" || len(ai.ImpersonateGroups) > 0:
		return errors.New("kubeconfig must not set impersonation")
	}
	if ai.Token == "" && len(ai.ClientCertificateData) == 0 {
		return errors.New("kubeconfig user has no token or client certificate")
	}
	return nil
}

func parseCA(b []byte) (*x509.Certificate, error) {
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, errors.New("CA certificate is not valid PEM")
	}
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("CA certificate: %w", err)
	}
	return cert, nil
}

// CAFingerprint returns the SHA-256 fingerprint of the first CA cert, for display.
func CAFingerprint(cfg *rest.Config) string {
	if len(cfg.CAData) == 0 {
		if cfg.Insecure {
			return "insecure (no CA verification)"
		}
		return "system roots"
	}
	cert, err := parseCA(cfg.CAData)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}
