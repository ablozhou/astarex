package orbit

import (
	"testing"

	"github.com/ablozhou/astarex/pkg/starmap"
)

func TestSelectPoolsDeterministicAndCrossCloud(t *testing.T) {
	sm := &starmap.StarMap{
		Domain:  "abloz.com",
		Version: 1,
		Pools: []starmap.Pool{
			{ID: "r2-1", Provider: "cloudflare-r2", Region: "wnam", Weight: 100, Tier: "zero-egress", Roles: []string{"index", "hot", "public"}},
			{ID: "r2-2", Provider: "cloudflare-r2", Region: "enam", Weight: 100, Tier: "zero-egress", Roles: []string{"hot"}},
			{ID: "nas-1", Provider: "private-nas", Region: "home", Weight: 200, Tier: "private", Roles: []string{"hot", "cold"}},
			{ID: "s3-1", Provider: "aws-s3", Region: "us-west-2", Weight: 100, Tier: "standard", Roles: []string{"hot", "cold"}},
		},
	}

	r := NewRouter(nil)
	pools1, err := r.SelectPools("cid-abc", sm, PlacementPolicy{
		Replicas:      2,
		CrossCloud:    true,
		RequiredRoles: []string{"hot"},
	})
	if err != nil {
		t.Fatalf("SelectPools error: %v", err)
	}
	if len(pools1) != 2 {
		t.Fatalf("expected 2 pools, got %d", len(pools1))
	}
	if pools1[0].Provider == pools1[1].Provider {
		t.Fatalf("expected distinct providers with CrossCloud=true, got %s and %s", pools1[0].Provider, pools1[1].Provider)
	}

	// Same inputs must yield identical order
	pools2, err := r.SelectPools("cid-abc", sm, PlacementPolicy{
		Replicas:      2,
		CrossCloud:    true,
		RequiredRoles: []string{"hot"},
	})
	if err != nil {
		t.Fatalf("SelectPools 2nd call error: %v", err)
	}
	if pools1[0].ID != pools2[0].ID || pools1[1].ID != pools2[1].ID {
		t.Fatalf("non-deterministic selection: %v vs %v", pools1, pools2)
	}
}

func TestComputeLocationHintDeduplicatesReplicas(t *testing.T) {
	sm := &starmap.StarMap{
		Domain:  "abloz.com",
		Version: 2,
		Pools: []starmap.Pool{
			{ID: "aws-1", Provider: "aws", Region: "us-west-2"},
			{ID: "nas-1", Provider: "private-nas", Region: "ca-west"},
		},
	}

	// Both regions have 100% of a 1000-byte file
	hint := ComputeLocationHint("ax://andy@abloz.com/data.bin", 2, 1000, []SegmentPlacement{
		{Start: 0, End: 500, PoolIDs: []string{"aws-1", "nas-1"}},
		{Start: 500, End: 1000, PoolIDs: []string{"aws-1", "nas-1"}},
	}, sm)

	if hint.Distribution["aws:us-west-2"] != 1.0 {
		t.Fatalf("expected aws:us-west-2 = 1.0, got %v", hint.Distribution["aws:us-west-2"])
	}
	if hint.Distribution["private-nas:ca-west"] != 1.0 {
		t.Fatalf("expected private-nas:ca-west = 1.0, got %v", hint.Distribution["private-nas:ca-west"])
	}
}
