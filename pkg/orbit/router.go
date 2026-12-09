package orbit

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/zeebo/blake3"
)

var (
	ErrNoEligiblePools = errors.New("orbit: no eligible pools match placement policy")
	ErrInsufficient    = errors.New("orbit: insufficient pools or fault domains for replicas")
)

type PlacementPolicy struct {
	Replicas       int
	CrossCloud     bool
	RequiredRoles  []string // e.g. ["index"], ["hot"], ["cold"]
	PreferredTier  string   // e.g. "zero-egress"
	ComplianceZone string
	AllowEphemeral bool
}

type LocationHint struct {
	URI             string             `json:"uri"`
	StarMapVersion  int                `json:"starmap_version"`
	PrimaryProvider string             `json:"primary_provider"`
	PrimaryRegion   string             `json:"primary_region"`
	Distribution    map[string]float64 `json:"distribution"` // e.g. {"aws:us-west-2": 0.85, "private-nas:ca-west": 0.15}
}

type Router interface {
	SelectPools(key string, sm *starmap.StarMap, policy PlacementPolicy) ([]starmap.Pool, error)
	Locate(uri string) (*LocationHint, error)
}

// LocatorFunc resolves a URI to its LocationHint using index metadata.
type LocatorFunc func(uri string) (*LocationHint, error)

// HRWRouter implements version-pinned Hierarchical Rendezvous Hashing (Orbit).
type HRWRouter struct {
	Locator LocatorFunc
}

func NewRouter(locator LocatorFunc) *HRWRouter {
	return &HRWRouter{Locator: locator}
}

// Score computes the HRW score: w_b / (-ln(h(k, b))).
func Score(key string, poolID string, weight int) float64 {
	if weight <= 0 {
		return 0
	}
	h := blake3.New()
	_, _ = h.Write([]byte(key))
	_, _ = h.Write([]byte{':'})
	_, _ = h.Write([]byte(poolID))
	sum := h.Sum(nil)
	u64 := binary.BigEndian.Uint64(sum[:8])
	// Map uint64 to (0, 1) to avoid ln(0) or ln(1)=0
	frac := (float64(u64) + 0.5) / math.Exp2(64)
	return float64(weight) / (-math.Log(frac))
}

func (r *HRWRouter) SelectPools(key string, sm *starmap.StarMap, policy PlacementPolicy) ([]starmap.Pool, error) {
	if sm == nil || len(sm.Pools) == 0 {
		return nil, ErrNoEligiblePools
	}
	replicas := policy.Replicas
	if replicas <= 0 {
		replicas = 1
	}

	candidates := filterPools(sm.Pools, policy, true)
	if len(candidates) == 0 && policy.PreferredTier != "" {
		// Fall back to pools without PreferredTier if none matched PreferredTier.
		candidates = filterPools(sm.Pools, policy, false)
	}
	if len(candidates) == 0 {
		return nil, ErrNoEligiblePools
	}

	type scoredPool struct {
		pool  starmap.Pool
		score float64
	}
	scored := make([]scoredPool, 0, len(candidates))
	for _, p := range candidates {
		scored = append(scored, scoredPool{
			pool:  p,
			score: Score(key, p.ID, p.Weight),
		})
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return scored[i].pool.ID < scored[j].pool.ID
		}
		return scored[i].score > scored[j].score
	})

	selected := make([]starmap.Pool, 0, replicas)
	seenProviders := make(map[string]bool)

	for _, sp := range scored {
		if policy.CrossCloud && seenProviders[sp.pool.Provider] {
			continue
		}
		selected = append(selected, sp.pool)
		seenProviders[sp.pool.Provider] = true
		if len(selected) == replicas {
			break
		}
	}

	if len(selected) < replicas {
		return nil, fmt.Errorf("%w: need %d (cross_cloud=%v), got %d", ErrInsufficient, replicas, policy.CrossCloud, len(selected))
	}

	return selected, nil
}

func (r *HRWRouter) Locate(uri string) (*LocationHint, error) {
	if r.Locator == nil {
		return nil, errors.New("orbit: locator not configured")
	}
	return r.Locator(uri)
}

func filterPools(pools []starmap.Pool, policy PlacementPolicy, matchPreferredTier bool) []starmap.Pool {
	var out []starmap.Pool
	for _, p := range pools {
		if p.Weight <= 0 {
			continue
		}
		if p.Ephemeral && !policy.AllowEphemeral {
			continue
		}
		if policy.ComplianceZone != "" && p.Compliance != policy.ComplianceZone {
			continue
		}
		if matchPreferredTier && policy.PreferredTier != "" && p.Tier != policy.PreferredTier {
			continue
		}
		hasAllRoles := true
		for _, req := range policy.RequiredRoles {
			if !p.HasRole(req) {
				hasAllRoles = false
				break
			}
		}
		if !hasAllRoles {
			continue
		}
		out = append(out, p)
	}
	return out
}

// ByteRange represents a logical byte interval [Start, End) of a file.
type ByteRange struct {
	Start int64
	End   int64
}

// SegmentPlacement records which pool IDs hold confirmed replicas of a logical byte range.
type SegmentPlacement struct {
	Start   int64
	End     int64
	PoolIDs []string
}

// ComputeLocationHint deduplicates confirmed logical byte coverage per provider:region.
func ComputeLocationHint(uri string, starMapVersion int, totalSize int64, segments []SegmentPlacement, sm *starmap.StarMap) *LocationHint {
	hint := &LocationHint{
		URI:            uri,
		StarMapVersion: starMapVersion,
		Distribution:   make(map[string]float64),
	}
	if totalSize <= 0 || sm == nil {
		return hint
	}

	byLoc := make(map[string][]ByteRange)
	for _, seg := range segments {
		if seg.End <= seg.Start {
			continue
		}
		for _, pid := range seg.PoolIDs {
			p, ok := sm.FindPool(pid)
			if !ok {
				continue
			}
			locKey := p.Provider + ":" + p.Region
			byLoc[locKey] = append(byLoc[locKey], ByteRange{Start: seg.Start, End: seg.End})
		}
	}

	var bestLoc string
	var bestRatio float64
	for loc, ranges := range byLoc {
		covered := mergedLength(ranges)
		ratio := float64(covered) / float64(totalSize)
		if ratio > 1.0 {
			ratio = 1.0
		}
		hint.Distribution[loc] = ratio
		if ratio > bestRatio || (ratio == bestRatio && (bestLoc == "" || loc < bestLoc)) {
			bestRatio = ratio
			bestLoc = loc
		}
	}

	if bestLoc != "" {
		for i := 0; i < len(bestLoc); i++ {
			if bestLoc[i] == ':' {
				hint.PrimaryProvider = bestLoc[:i]
				hint.PrimaryRegion = bestLoc[i+1:]
				break
			}
		}
	}

	return hint
}

func mergedLength(ranges []ByteRange) int64 {
	if len(ranges) == 0 {
		return 0
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].Start == ranges[j].Start {
			return ranges[i].End < ranges[j].End
		}
		return ranges[i].Start < ranges[j].Start
	})
	var total int64
	curStart, curEnd := ranges[0].Start, ranges[0].End
	for _, r := range ranges[1:] {
		if r.Start <= curEnd {
			if r.End > curEnd {
				curEnd = r.End
			}
		} else {
			total += curEnd - curStart
			curStart, curEnd = r.Start, r.End
		}
	}
	total += curEnd - curStart
	return total
}
