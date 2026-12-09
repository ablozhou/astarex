package policy

import (
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/orbit"
	"gopkg.in/yaml.v3"
)

const (
	ClassVault     = "vault"
	ClassStandard  = "standard"
	ClassPublic    = "public"
	ClassEphemeral = "ephemeral"

	EncryptionE2E  = "e2e"
	EncryptionNone = "none"

	SyncPrimary = "primary"
	SyncQuorum  = "quorum"
)

// Rule defines storage behavior for a path prefix.
type Rule struct {
	Prefix         string `yaml:"prefix"`
	Class          string `yaml:"class"`          // vault | standard | public | ephemeral
	Encryption     string `yaml:"encryption"`     // e2e | none
	Replicas       int    `yaml:"replicas"`       // number of data replicas
	CrossCloud     bool   `yaml:"cross_cloud"`    // require distinct cloud providers
	PreferredTier  string `yaml:"preferred_tier"` // e.g. zero-egress
	ComplianceZone string `yaml:"compliance_zone,omitempty"`
	TTL            string `yaml:"ttl,omitempty"` // e.g. 24h, 7d
	SyncMode       string `yaml:"sync_mode,omitempty"`
	AllowEphemeral bool   `yaml:"allow_ephemeral,omitempty"`

	ttlDuration time.Duration
}

// Engine holds parsed policy rules sorted for longest-prefix matching.
type Engine struct {
	Rules []Rule `yaml:"rules"`
}

// DefaultEngine returns the standard Astarex policy configuration.
func DefaultEngine() *Engine {
	e := &Engine{
		Rules: []Rule{
			{
				Prefix:     "/.agents",
				Class:      ClassVault,
				Encryption: EncryptionE2E,
				Replicas:   2,
				CrossCloud: true,
				SyncMode:   SyncQuorum,
			},
			{
				Prefix:        "/public",
				Class:         ClassPublic,
				Encryption:    EncryptionNone,
				Replicas:      1,
				PreferredTier: "zero-egress",
				SyncMode:      SyncPrimary,
			},
			{
				Prefix:         "/tmp",
				Class:          ClassEphemeral,
				Encryption:     EncryptionE2E,
				Replicas:       1,
				AllowEphemeral: true,
				TTL:            "24h",
				SyncMode:       SyncPrimary,
			},
			{
				Prefix:     "/",
				Class:      ClassStandard,
				Encryption: EncryptionE2E,
				Replicas:   1,
				SyncMode:   SyncPrimary,
			},
		},
	}
	_ = e.normalize()
	return e
}

// LoadFile loads a policy.yaml file and normalizes its rules.
func LoadFile(filePath string) (*Engine, error) {
	b, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	return ParseYAML(b)
}

// ParseYAML parses YAML bytes into a policy Engine.
func ParseYAML(data []byte) (*Engine, error) {
	var e Engine
	if err := yaml.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	if err := e.normalize(); err != nil {
		return nil, err
	}
	return &e, nil
}

func (e *Engine) normalize() error {
	for i := range e.Rules {
		r := &e.Rules[i]
		if r.Prefix == "" {
			r.Prefix = "/"
		}
		r.Prefix = path.Clean("/" + strings.TrimPrefix(r.Prefix, "/"))

		switch r.Class {
		case ClassVault:
			r.Encryption = EncryptionE2E // vault enforces e2e
			if r.Replicas < 2 {
				r.Replicas = 2
			}
			r.CrossCloud = true
			if r.SyncMode == "" {
				r.SyncMode = SyncQuorum
			}
		case ClassPublic:
			r.Encryption = EncryptionNone
			if r.Replicas <= 0 {
				r.Replicas = 1
			}
			if r.SyncMode == "" {
				r.SyncMode = SyncPrimary
			}
		case ClassEphemeral:
			if r.Encryption == "" {
				r.Encryption = EncryptionE2E
			}
			r.Replicas = 1
			r.CrossCloud = false
			r.AllowEphemeral = true
			if r.SyncMode == "" {
				r.SyncMode = SyncPrimary
			}
		case ClassStandard, "":
			r.Class = ClassStandard
			if r.Encryption == "" {
				r.Encryption = EncryptionE2E
			}
			if r.Replicas <= 0 {
				r.Replicas = 1
			}
			if r.SyncMode == "" {
				r.SyncMode = SyncPrimary
			}
		default:
			return fmt.Errorf("policy: unknown class %q", r.Class)
		}

		if r.TTL != "" {
			d, err := parseDurationExtended(r.TTL)
			if err != nil {
				return fmt.Errorf("policy: invalid ttl %q for %s: %w", r.TTL, r.Prefix, err)
			}
			r.ttlDuration = d
		}
	}

	// Sort longest prefix first for deterministic longest-prefix matching.
	sort.SliceStable(e.Rules, func(i, j int) bool {
		return len(e.Rules[i].Prefix) > len(e.Rules[j].Prefix)
	})
	return nil
}

// Match returns the most specific policy Rule for the given normalized path.
func (e *Engine) Match(targetPath string) Rule {
	norm := path.Clean("/" + strings.TrimPrefix(targetPath, "/"))
	for _, r := range e.Rules {
		if r.Prefix == "/" || norm == r.Prefix || strings.HasPrefix(norm, r.Prefix+"/") {
			return r
		}
	}
	return Rule{
		Prefix:     "/",
		Class:      ClassStandard,
		Encryption: EncryptionE2E,
		Replicas:   1,
		SyncMode:   SyncPrimary,
	}
}

// PlacementPolicy converts a Rule into an Orbit PlacementPolicy for data writes.
func (r Rule) PlacementPolicy(roles ...string) orbit.PlacementPolicy {
	if len(roles) == 0 {
		if r.Class == ClassPublic {
			roles = []string{"public"}
		} else {
			roles = []string{"hot"}
		}
	}
	return orbit.PlacementPolicy{
		Replicas:       r.Replicas,
		CrossCloud:     r.CrossCloud,
		RequiredRoles:  roles,
		PreferredTier:  r.PreferredTier,
		ComplianceZone: r.ComplianceZone,
		AllowEphemeral: r.AllowEphemeral,
	}
}

// GroupKey returns a deterministic key for grouping Packs/index pages by compatible policy.
func (r Rule) GroupKey() string {
	return fmt.Sprintf("%s:%s:rep=%d:cc=%v:tier=%s:zone=%s",
		r.Class, r.Encryption, r.Replicas, r.CrossCloud, r.PreferredTier, r.ComplianceZone)
}

// TTLDuration returns the parsed TTL duration (0 if none).
func (r Rule) TTLDuration() time.Duration {
	return r.ttlDuration
}

// IsEncrypted reports whether E2E encryption is enabled for this rule.
func (r Rule) IsEncrypted() bool {
	return r.Encryption == EncryptionE2E
}

func parseDurationExtended(s string) (time.Duration, error) {
	if strings.HasSuffix(s, "d") {
		numStr := strings.TrimSuffix(s, "d")
		var days int
		if _, err := fmt.Sscanf(numStr, "%d", &days); err == nil && days > 0 {
			return time.Duration(days) * 24 * time.Hour, nil
		}
	}
	return time.ParseDuration(s)
}
