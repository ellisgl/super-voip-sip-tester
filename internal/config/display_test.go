package config

import "testing"

func TestDisplaySaved(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, NewMemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	if d := s.Display(); d != (Display{}) {
		t.Fatalf("default display = %+v, want zero (follow the system)", d)
	}
	want := Display{Theme: "light", Motion: "reduce", Scale: 150, NoShortcuts: true}
	if err := s.SetDisplay(want); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir, NewMemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.Display(); got != want {
		t.Fatalf("reopened display = %+v, want %+v", got, want)
	}
	for _, bad := range []Display{{Theme: "blue"}, {Motion: "slow"}, {Scale: 99}, {Scale: 201}} {
		if err := s.SetDisplay(bad); err == nil {
			t.Errorf("SetDisplay(%+v) accepted", bad)
		}
	}
	if got := s.Display(); got != want {
		t.Fatalf("a refused SetDisplay changed the settings: %+v", got)
	}
}
