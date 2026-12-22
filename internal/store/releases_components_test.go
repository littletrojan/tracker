package store

import (
	"os"
	"reflect"
	"testing"
)

// A release is assembled from several repos whose tags are INDEPENDENT: 3.3.0.1
// exists in both the agent and the sensor repo pointing at different commits.
// Release.Commit/Tag name only the product repo, so the component list is the
// only place that answers "which sensor build shipped here".
func TestComponentRoundTrip(t *testing.T) {
	cases := []struct {
		in   string
		want Component
	}{
		{"sensor=3.3.0.1@eacf226", Component{"sensor", "3.3.0.1", "eacf226"}},
		{"agent=3.3.0.1@9bc3e01", Component{"agent", "3.3.0.1", "9bc3e01"}},
		{"shipper", Component{Name: "shipper"}},
		{"logserver=@abc1234", Component{Name: "logserver", Commit: "abc1234"}},
		{"shipper=1.2.3", Component{Name: "shipper", Version: "1.2.3"}},
	}
	for _, tc := range cases {
		got := parseComponent(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parseComponent(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
		// String() emits the CANONICAL form, so an input with an empty part
		// ("logserver=@abc") normalises ("logserver@abc"). What must hold
		// is that re-parsing the canonical form is stable.
		canon := got.String()
		if again := parseComponent(canon); !reflect.DeepEqual(again, got) {
			t.Errorf("not stable: %q -> %+v -> %q -> %+v", tc.in, got, canon, again)
		}
	}
}

// An unparseable entry must survive as a bare name rather than vanish: losing a
// provenance record silently is worse than rendering it oddly.
func TestComponentNeverSilentlyDropped(t *testing.T) {
	if got := parseComponent("  weird thing  "); got.Name != "weird thing" {
		t.Fatalf("expected the text kept as a name, got %+v", got)
	}
	if got := parseComponent(""); got.Name != "" {
		t.Fatalf("empty should stay empty, got %+v", got)
	}
}

func TestReleaseComponentsPersist(t *testing.T) {
	s, root := newTestStore(t)
	mkReleaseDir(t, root)
	comps := []Component{
		{"sensor", "3.3.0.1", "eacf226"},
		{"agent", "3.3.0.1", "9bc3e01"},
	}
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "9.9.9.9", Status: "released", Date: "2026-10-01",
		Components: comps,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Releases("w")
	if err != nil {
		t.Fatal(err)
	}
	var found *Release
	for i := range got {
		if got[i].Version == "9.9.9.9" {
			found = &got[i]
		}
	}
	if found == nil {
		t.Fatal("release not found after write")
	}
	if !reflect.DeepEqual(found.Components, comps) {
		t.Fatalf("components did not survive the write/read cycle:\n got %+v\nwant %+v", found.Components, comps)
	}
}

func mkReleaseDir(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(root+"/.scratch/.releases", 0o755); err != nil {
		t.Fatal(err)
	}
	// Releases validate against the workspace's product lines.
	if err := os.WriteFile(root+"/.scratch/products.json",
		[]byte(`{"products":[{"id":"agent-3.x","label":"Linux Agent 3.x"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
}
