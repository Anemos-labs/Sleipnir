package research

import "testing"

// Two processes (two sessions, or a session and `sleipnir research --build`) change one run: each change is made to the run as it is
// in the file, so neither puts back the other's older copy, and a source id is given once.
func TestTwoStoresChangeOneRunWithoutLosingEitherChange(t *testing.T) {
	root := t.TempDir()
	a := NewStore(root)
	r, err := a.Create("how do caches work in browsers", "quick", "", "")
	if err != nil {
		t.Fatal(err)
	}
	b := NewStore(root)
	if _, err := b.Open(r.Slug); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Update(r.Slug, func(r *Run) error {
		r.Sources = append(r.Sources, Source{ID: "S1", URL: "https://x.example/"})
		r.Findings = append(r.Findings, Finding{ID: "F1", Claim: "x", Sources: []string{"S1"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Update(r.Slug, func(r *Run) error {
		r.Sources = append(r.Sources, Source{ID: "S" + string(rune('1'+len(r.Sources))), URL: "https://y.example/"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	disk, err := Load(root, r.Slug)
	if err != nil {
		t.Fatal(err)
	}
	if len(disk.Findings) != 1 || len(disk.Sources) != 2 || disk.Sources[0].URL != "https://x.example/" || disk.Sources[1].ID != "S2" {
		t.Fatalf("on disk: sources %+v, findings %d", disk.Sources, len(disk.Findings))
	}
	if disk.Version != r.Version+2 {
		t.Errorf("version %d after two changes from %d", disk.Version, r.Version)
	}
}

// A search logs its query without changing what the pages are built from: a built, published run stays published. A change that
// changes nothing does not bump the version either.
func TestASearchDoesNotUnpublishARun(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	r, err := s.Create("which queue library for go services", "quick", ModeKickoff, "a service")
	if err != nil {
		t.Fatal(err)
	}
	if err := writePageFile(root, r.Slug, "context", []byte("use the thing\n")); err != nil {
		t.Fatal(err)
	}
	r, _ = s.Update(r.Slug, func(r *Run) error { r.Built = &BuildMark{Version: r.Version + 1}; return nil })
	if _, ok := Context(root, r); !ok {
		t.Fatal("the built run is not published")
	}
	r, _ = s.Log(r.Slug, func(r *Run) error { r.Queries = append(r.Queries, Query{Text: "x", In: "web"}); return nil })
	if _, ok := Context(root, r); !ok {
		t.Errorf("a search unpublished the run (version %d, built %d)", r.Version, r.Built.Version)
	}
	v := r.Version
	if r, _ = s.Update(r.Slug, func(*Run) error { return nil }); r.Version != v {
		t.Errorf("a change of nothing moved the version from %d to %d", v, r.Version)
	}
}
