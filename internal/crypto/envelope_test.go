package crypto

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func testKP(cur string) *FileKeyProvider {
	return NewStaticKeyProvider(cur, map[string][]byte{
		"v1": bytes.Repeat([]byte{1}, 32),
		"v2": bytes.Repeat([]byte{2}, 32),
	})
}

func TestSealOpen(t *testing.T) {
	s := NewSealer(testKP("v1"))
	aad := AAD("clusters", "credential_enc", 7)
	blob, ver, err := s.Seal([]byte("kubeconfig-data"), aad)
	if err != nil || ver != "v1" {
		t.Fatalf("seal: %v %s", err, ver)
	}
	if bytes.Contains(blob, []byte("kubeconfig-data")) {
		t.Fatal("plaintext leaked into envelope")
	}
	pt, err := s.Open(blob, aad)
	if err != nil || string(pt) != "kubeconfig-data" {
		t.Fatalf("open: %v %q", err, pt)
	}
}

func TestAADPreventsSwap(t *testing.T) {
	s := NewSealer(testKP("v1"))
	blob, _, _ := s.Seal([]byte("secret"), AAD("clusters", "credential_enc", 1))
	if _, err := s.Open(blob, AAD("clusters", "credential_enc", 2)); err == nil {
		t.Fatal("expected failure when moving ciphertext to another record")
	}
}

func TestRewrap(t *testing.T) {
	kp := testKP("v1")
	s := NewSealer(kp)
	aad := AAD("t", "c", 1)
	blob, _, _ := s.Seal([]byte("hello"), aad)
	kp.current = "v2"
	nb, ver, changed, err := s.Rewrap(blob)
	if err != nil || !changed || ver != "v2" {
		t.Fatalf("rewrap: %v %v %s", err, changed, ver)
	}
	delete(kp.keys, "v1")
	pt, err := s.Open(nb, aad)
	if err != nil || string(pt) != "hello" {
		t.Fatalf("open after rewrap: %v", err)
	}
}

func TestFileKeyProvider(t *testing.T) {
	p := filepath.Join(t.TempDir(), "keys.json")
	os.WriteFile(p, []byte(`{"current":"v1","keys":{"v1":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="}}`), 0o600)
	kp, err := NewFileKeyProvider(p)
	if err != nil {
		t.Fatal(err)
	}
	if v, k, _ := kp.Current(); v != "v1" || len(k) != 32 {
		t.Fatal("bad key")
	}
	os.WriteFile(p, []byte(`{"current":"v9","keys":{}}`), 0o600)
	if err := kp.Reload(); err == nil {
		t.Fatal("expected error for missing current key")
	}
}
