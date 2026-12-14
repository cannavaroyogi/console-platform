// Package crypto implements envelope encryption (plan.md section 5):
// a per-record random DEK encrypts the data with AES-256-GCM, and the DEK is
// wrapped by a versioned KEK supplied by a KeyProvider.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
)

// KeyProvider supplies KEKs. FileKeyProvider is the MVP implementation; a KMS
// or vault-backed provider can implement the same interface later.
type KeyProvider interface {
	Current() (version string, key []byte, err error)
	Get(version string) ([]byte, error)
	Versions() []string
}

// FileKeyProvider reads a JSON file mounted from the K8s Secret devconsole-kek:
//
//	{"current":"v2","keys":{"v1":"<base64 32 bytes>","v2":"<base64 32 bytes>"}}
type FileKeyProvider struct {
	path    string
	mu      sync.RWMutex
	current string
	keys    map[string][]byte
}

type keyFile struct {
	Current string            `json:"current"`
	Keys    map[string]string `json:"keys"`
}

func NewFileKeyProvider(path string) (*FileKeyProvider, error) {
	p := &FileKeyProvider{path: path}
	if err := p.Reload(); err != nil {
		return nil, err
	}
	return p, nil
}

// Reload re-reads the key file (e.g. after the Secret was updated for rotation).
func (p *FileKeyProvider) Reload() error {
	b, err := os.ReadFile(p.path)
	if err != nil {
		return fmt.Errorf("read KEK file: %w", err)
	}
	return p.load(b)
}

func (p *FileKeyProvider) load(b []byte) error {
	var kf keyFile
	if err := json.Unmarshal(b, &kf); err != nil {
		return fmt.Errorf("parse KEK file: %w", err)
	}
	keys := map[string][]byte{}
	for v, s := range kf.Keys {
		k, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return fmt.Errorf("KEK %s: %w", v, err)
		}
		if len(k) != 32 {
			return fmt.Errorf("KEK %s must be 32 bytes, got %d", v, len(k))
		}
		keys[v] = k
	}
	if _, ok := keys[kf.Current]; !ok {
		return fmt.Errorf("KEK file: current version %q not present", kf.Current)
	}
	p.mu.Lock()
	p.current, p.keys = kf.Current, keys
	p.mu.Unlock()
	return nil
}

// NewStaticKeyProvider is used in tests.
func NewStaticKeyProvider(current string, keys map[string][]byte) *FileKeyProvider {
	return &FileKeyProvider{current: current, keys: keys}
}

func (p *FileKeyProvider) Current() (string, []byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.current, p.keys[p.current], nil
}

func (p *FileKeyProvider) Get(v string) ([]byte, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	k, ok := p.keys[v]
	if !ok {
		return nil, fmt.Errorf("unknown KEK version %q", v)
	}
	return k, nil
}

func (p *FileKeyProvider) Versions() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, 0, len(p.keys))
	for v := range p.keys {
		out = append(out, v)
	}
	return out
}

// Envelope is the stored form of an encrypted value.
type Envelope struct {
	KeyVersion   string `json:"v"`
	EncryptedDEK []byte `json:"dek"` // nonce(12) || GCM(KEK, DEK)
	Nonce        []byte `json:"n"`   // 12 bytes
	Ciphertext   []byte `json:"c"`
}

type Sealer struct{ kp KeyProvider }

func NewSealer(kp KeyProvider) *Sealer { return &Sealer{kp: kp} }

// AAD builds the additional authenticated data that binds a ciphertext to its row.
func AAD(table, column string, id int64) []byte {
	return []byte(fmt.Sprintf("%s:%s:%d", table, column, id))
}

// Seal encrypts plaintext and returns the serialized envelope and KEK version.
func (s *Sealer) Seal(plaintext, aad []byte) ([]byte, string, error) {
	ver, kek, err := s.kp.Current()
	if err != nil {
		return nil, "", err
	}
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		return nil, "", err
	}
	defer zero(dek)
	nonce, ct, err := gcmSeal(dek, plaintext, aad)
	if err != nil {
		return nil, "", err
	}
	wn, wct, err := gcmSeal(kek, dek, []byte("dek:"+ver))
	if err != nil {
		return nil, "", err
	}
	env := Envelope{KeyVersion: ver, EncryptedDEK: append(wn, wct...), Nonce: nonce, Ciphertext: ct}
	b, err := json.Marshal(env)
	return b, ver, err
}

// Open decrypts a serialized envelope.
func (s *Sealer) Open(blob, aad []byte) ([]byte, error) {
	var env Envelope
	if err := json.Unmarshal(blob, &env); err != nil {
		return nil, fmt.Errorf("decode envelope: %w", err)
	}
	dek, err := s.unwrap(env)
	if err != nil {
		return nil, err
	}
	defer zero(dek)
	return gcmOpen(dek, env.Nonce, env.Ciphertext, aad)
}

// Rewrap re-encrypts only the DEK with the current KEK (KEK rotation); the
// data ciphertext is untouched.
func (s *Sealer) Rewrap(blob []byte) ([]byte, string, bool, error) {
	var env Envelope
	if err := json.Unmarshal(blob, &env); err != nil {
		return nil, "", false, err
	}
	ver, kek, err := s.kp.Current()
	if err != nil {
		return nil, "", false, err
	}
	if env.KeyVersion == ver {
		return blob, ver, false, nil
	}
	dek, err := s.unwrap(env)
	if err != nil {
		return nil, "", false, err
	}
	defer zero(dek)
	wn, wct, err := gcmSeal(kek, dek, []byte("dek:"+ver))
	if err != nil {
		return nil, "", false, err
	}
	env.KeyVersion, env.EncryptedDEK = ver, append(wn, wct...)
	b, err := json.Marshal(env)
	return b, ver, true, err
}

func (s *Sealer) unwrap(env Envelope) ([]byte, error) {
	kek, err := s.kp.Get(env.KeyVersion)
	if err != nil {
		return nil, err
	}
	if len(env.EncryptedDEK) < 12 {
		return nil, errors.New("malformed wrapped DEK")
	}
	return gcmOpen(kek, env.EncryptedDEK[:12], env.EncryptedDEK[12:], []byte("dek:"+env.KeyVersion))
}

func gcmSeal(key, plaintext, aad []byte) (nonce, ct []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return nonce, g.Seal(nil, nonce, plaintext, aad), nil
}

func gcmOpen(key, nonce, ct, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	pt, err := g.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, errors.New("decryption failed (wrong key or AAD)")
	}
	return pt, nil
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// RandomBytes returns n cryptographically random bytes.
func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
