package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"
)

func TestUCANIssueAttenuateAndVerify(t *testing.T) {
	_, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
	agentPub, agentPriv, _ := ed25519.GenerateKey(rand.Reader)

	rootTok, err := IssueRoot(rootPriv, IssuerID(agentPub), time.Hour, []Capability{
		{With: "ax://andy@abloz.com/docs/*", Can: CapWrite},
	})
	if err != nil {
		t.Fatalf("IssueRoot error: %v", err)
	}

	// Attenuate to read-only on a single file
	subTok, err := Attenuate(rootTok, agentPriv, "worker-1", 10*time.Minute, []Capability{
		{With: "ax://andy@abloz.com/docs/spec.md", Can: CapRead},
	})
	if err != nil {
		t.Fatalf("Attenuate error: %v", err)
	}

	claims, err := Verify(subTok, time.Now())
	if err != nil {
		t.Fatalf("Verify error: %v", err)
	}

	if err := Authorize(claims, "ax://andy@abloz.com/docs/spec.md", CapRead); err != nil {
		t.Fatalf("expected read authorized: %v", err)
	}
	if err := Authorize(claims, "ax://andy@abloz.com/docs/spec.md", CapWrite); err == nil {
		t.Fatalf("expected write denied on read-only token")
	}
	if err := Authorize(claims, "ax://andy@abloz.com/docs/other.md", CapRead); err == nil {
		t.Fatalf("expected other.md denied")
	}

	// Escalation must be rejected
	if _, err := Attenuate(rootTok, agentPriv, "worker-2", time.Hour, []Capability{
		{With: "ax://andy@abloz.com/.agents/*", Can: CapRead},
	}); err == nil {
		t.Fatalf("expected escalation to /.agents/* to be denied")
	}
}
