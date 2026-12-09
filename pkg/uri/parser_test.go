package uri

import "testing"

func TestParse(t *testing.T) {
	cfg := Config{
		DefaultDomain: "abloz.com",
		CurrentUser:   "andy",
	}

	tests := []struct {
		name     string
		raw      string
		wantUser string
		wantDom  string
		wantPort int
		wantPath string
		wantPub  bool
		wantStr  string
	}{
		{
			name:     "full federated",
			raw:      "ax://andy@abloz.com/docs/report.pdf",
			wantUser: "andy",
			wantDom:  "abloz.com",
			wantPath: "/docs/report.pdf",
			wantStr:  "ax://andy@abloz.com/docs/report.pdf",
		},
		{
			name:     "custom port localhost",
			raw:      "ax://andy@localhost:9000/test.txt",
			wantUser: "andy",
			wantDom:  "localhost",
			wantPort: 9000,
			wantPath: "/test.txt",
			wantStr:  "ax://andy@localhost:9000/test.txt",
		},
		{
			name:     "domain public space",
			raw:      "ax://abloz.com/public/dataset.parquet",
			wantUser: "",
			wantDom:  "abloz.com",
			wantPath: "/public/dataset.parquet",
			wantPub:  true,
			wantStr:  "ax://abloz.com/public/dataset.parquet",
		},
		{
			name:     "tilde specific user",
			raw:      "ax://~bob/docs/report.pdf",
			wantUser: "bob",
			wantDom:  "abloz.com",
			wantPath: "/docs/report.pdf",
			wantStr:  "ax://bob@abloz.com/docs/report.pdf",
		},
		{
			name:     "tilde current user",
			raw:      "ax://~/docs/report.pdf",
			wantUser: "andy",
			wantDom:  "abloz.com",
			wantPath: "/docs/report.pdf",
			wantStr:  "ax://andy@abloz.com/docs/report.pdf",
		},
		{
			name:     "triple slash default root",
			raw:      "ax:///shared/team-notes.md",
			wantUser: "",
			wantDom:  "abloz.com",
			wantPath: "/shared/team-notes.md",
			wantPub:  true,
			wantStr:  "ax://abloz.com/shared/team-notes.md",
		},
		{
			name:     "path normalization",
			raw:      "ax://~/docs/../.agents/memory.json",
			wantUser: "andy",
			wantDom:  "abloz.com",
			wantPath: "/.agents/memory.json",
			wantStr:  "ax://andy@abloz.com/.agents/memory.json",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.raw, cfg)
			if err != nil {
				t.Fatalf("Parse(%q) error = %v", tc.raw, err)
			}
			if got.User != tc.wantUser || got.Domain != tc.wantDom || got.Port != tc.wantPort || got.Path != tc.wantPath || got.IsPublic != tc.wantPub {
				t.Fatalf("Parse(%q) = %+v, want user=%q dom=%q port=%d path=%q pub=%v",
					tc.raw, got, tc.wantUser, tc.wantDom, tc.wantPort, tc.wantPath, tc.wantPub)
			}
			if got.String() != tc.wantStr {
				t.Fatalf("String() = %q, want %q", got.String(), tc.wantStr)
			}
		})
	}

	t.Run("triple slash local mode maps to current user", func(t *testing.T) {
		localCfg := Config{DefaultDomain: "local", CurrentUser: "andy"}
		got, err := Parse("ax:///docs/hello.txt", localCfg)
		if err != nil {
			t.Fatalf("Parse error: %v", err)
		}
		if got.User != "andy" || got.Domain != "local" || got.Path != "/docs/hello.txt" || got.IsPublic {
			t.Fatalf("unexpected result: %+v", got)
		}
	})
}
