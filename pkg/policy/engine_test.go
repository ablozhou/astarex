package policy

import "testing"

func TestAgentsVaultPrefix(t *testing.T) {
	example, err := LoadFile("../../examples/default_policy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, engine := range map[string]*Engine{
		"default":  DefaultEngine(),
		"metadata": MetadataEngine(),
		"example":  example,
	} {
		for _, p := range []string{"/agents", "/agents/team/memory.json"} {
			r := engine.Match(p)
			if r.Class != ClassVault || r.Replicas != 2 || !r.CrossCloud || r.SyncMode != SyncQuorum {
				t.Errorf("%s: expected vault for %s, got %+v", name, p, r)
			}
		}
		for _, p := range []string{"/.agents/item", "/agents2/item", "/team/agents/item"} {
			if r := engine.Match(p); r.Class != ClassStandard {
				t.Errorf("%s: unexpected policy for %s: %+v", name, p, r)
			}
		}
	}
}

func TestInvalidPolicies(t *testing.T) {
	for _, v := range []string{"encryption: typo", "sync_mode: invalid", "ttl: -1s", "ttl: 0s", "ttl: 2bad", "ttl: 99999999d", "typo: any", "class: public, encryption: e2e"} {
		if _, err := ParseYAML([]byte("rules: [{prefix: /, " + v + "}]")); err == nil {
			t.Error(v)
		}
	}
	if _, err := LoadFile("../../examples/default_policy.yaml"); err != nil {
		t.Fatal(err)
	}
}

func TestOptInEncryption(t *testing.T) {
	e, err := ParseYAML([]byte("encrypt_files: [/docs/item]\nencrypt_directories: [/private, /agents/secret]\n"))
	if err != nil {
		t.Fatal(err)
	}
	for path, expected := range map[string]bool{"/docs/item": true, "/docs/item/child": false, "/private/x": true, "/private2/x": false, "/agents/secret/x": true, "/agents/file": false, "/public/file": false, "/tmp/item": false} {
		if e.Match(path).IsEncrypted() != expected {
			t.Fatal(path)
		}
	}
	if e.Match("/agents/secret/x").Replicas != 2 || e.Match("/agents/file").Replicas != 2 {
		t.Fatal("placement changed")
	}
}
