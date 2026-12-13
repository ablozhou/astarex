package starmap

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zeebo/blake3"
)

var (
	ErrInvalidSignature = errors.New("starmap: invalid ed25519 signature")
	ErrMissingPublicKey = errors.New("starmap: missing public_key")
	ErrMissingSignature = errors.New("starmap: missing signature")
	ErrPoolNotFound     = errors.New("starmap: pool not found")
)

// Pool describes a physical storage pool in a StarMap topology.
type Pool struct {
	ID         string   `json:"id"`
	Provider   string   `json:"provider"`
	Region     string   `json:"region"`
	Endpoint   string   `json:"endpoint"`
	Adapter    string   `json:"adapter"` // "s3", "localfs", "rclone", "memory"
	Weight     int      `json:"weight"`
	Tier       string   `json:"tier"`  // e.g. "zero-egress", "private", "cold-archive"
	Roles      []string `json:"roles"` // e.g. ["index", "hot", "cold", "public"]
	Ephemeral  bool     `json:"ephemeral"`
	Compliance string   `json:"compliance,omitempty"`
}

// HasRole reports whether the pool has the given role.
func (p *Pool) HasRole(role string) bool {
	for _, r := range p.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// StarMap is an immutable, versioned, signed multi-cloud topology map.
type StarMap struct {
	Port      int    `json:"-"` // Discovery transport, not signed topology data.
	Domain    string `json:"domain"`
	Version   int    `json:"version"`
	UpdatedAt string `json:"updated_at"`
	PublicKey string `json:"public_key"`
	Pools     []Pool `json:"pools"`
	Signature string `json:"signature,omitempty"`
}

// FindPool looks up a pool by ID.
func (sm *StarMap) FindPool(id string) (*Pool, bool) {
	for i := range sm.Pools {
		if sm.Pools[i].ID == id {
			return &sm.Pools[i], true
		}
	}
	return nil, false
}

func (sm *StarMap) canonicalBytes() ([]byte, error) {
	cp := *sm
	cp.Signature = ""
	return json.Marshal(cp)
}

// Sign signs the StarMap using the domain's Ed25519 private key.
func (sm *StarMap) Sign(priv ed25519.PrivateKey) error {
	pub := priv.Public().(ed25519.PublicKey)
	sm.PublicKey = "ed25519:" + base64.StdEncoding.EncodeToString(pub)
	payload, err := sm.canonicalBytes()
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, payload)
	sm.Signature = "ed25519:" + hex.EncodeToString(sig)
	return nil
}

// Verify checks the Ed25519 signature of the StarMap.
func (sm *StarMap) Verify() error {
	if sm.PublicKey == "" {
		return ErrMissingPublicKey
	}
	if sm.Signature == "" {
		return ErrMissingSignature
	}
	pub, err := ParsePublicKey(sm.PublicKey)
	if err != nil {
		return err
	}
	sig, err := parseSignature(sm.Signature)
	if err != nil {
		return err
	}
	payload, err := sm.canonicalBytes()
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, payload, sig) {
		return ErrInvalidSignature
	}
	return nil
}

// AccountRecord is the domain-signed account bootstrap record stored at accounts/<user_hash>.json.
type AccountRecord struct {
	MetadataFormat  string   `json:"metadata_format,omitempty"`
	UserHash        string   `json:"user_hash"`
	HomePoolID      string   `json:"home_pool_id"`
	Epoch           int      `json:"epoch"`
	StarMapVersion  int      `json:"starmap_version"`
	RecoveryPoolIDs []string `json:"recovery_pool_ids,omitempty"`
	PublicKey       string   `json:"public_key,omitempty"`
	Signature       string   `json:"signature,omitempty"`
}

// ComputeUserHash returns the lowercase hex BLAKE3 hash of the canonical account name UTF-8 bytes.
func ComputeUserHash(canonicalAccount string) string {
	sum := blake3.Sum256([]byte(canonicalAccount))
	return hex.EncodeToString(sum[:])
}

func (a *AccountRecord) canonicalBytes() ([]byte, error) {
	cp := *a
	cp.Signature = ""
	return json.Marshal(cp)
}

// Sign signs the AccountRecord with the domain's Ed25519 private key.
func (a *AccountRecord) Sign(priv ed25519.PrivateKey) error {
	pub := priv.Public().(ed25519.PublicKey)
	a.PublicKey = "ed25519:" + base64.StdEncoding.EncodeToString(pub)
	payload, err := a.canonicalBytes()
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, payload)
	a.Signature = "ed25519:" + hex.EncodeToString(sig)
	return nil
}

// Verify checks the Ed25519 signature of the AccountRecord.
// If expectedPubKey is non-empty, it also verifies the signer matches expectedPubKey.
func (a *AccountRecord) Verify(expectedPubKey string) error {
	if a.PublicKey == "" {
		return ErrMissingPublicKey
	}
	if expectedPubKey != "" && a.PublicKey != expectedPubKey {
		return fmt.Errorf("%w: signer key mismatch", ErrInvalidSignature)
	}
	if a.Signature == "" {
		return ErrMissingSignature
	}
	pub, err := ParsePublicKey(a.PublicKey)
	if err != nil {
		return err
	}
	sig, err := parseSignature(a.Signature)
	if err != nil {
		return err
	}
	payload, err := a.canonicalBytes()
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, payload, sig) {
		return ErrInvalidSignature
	}
	return nil
}

// ParsePublicKey parses "ed25519:<base64>" into an ed25519.PublicKey.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	raw := strings.TrimPrefix(s, "ed25519:")
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("starmap: invalid public key base64: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("starmap: unexpected public key length %d", len(b))
	}
	return ed25519.PublicKey(b), nil
}

func parseSignature(s string) ([]byte, error) {
	raw := strings.TrimPrefix(s, "ed25519:")
	b, err := hex.DecodeString(raw)
	if err != nil {
		// Fallback to base64 if encoded as base64
		b64, err2 := base64.StdEncoding.DecodeString(raw)
		if err2 != nil {
			return nil, fmt.Errorf("starmap: invalid signature encoding: %w", err)
		}
		b = b64
	}
	if len(b) != ed25519.SignatureSize {
		return nil, fmt.Errorf("starmap: unexpected signature length %d", len(b))
	}
	return b, nil
}
