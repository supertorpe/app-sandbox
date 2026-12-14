package imageprofile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"app-sandbox/internal/state"
)

func tempStore(t *testing.T) (*Store, state.Paths) {
	t.Helper()
	paths := state.FromBaseDir(t.TempDir())
	return NewStore(paths), paths
}

func TestValidateName(t *testing.T) {
	valid := []string{"a", "0", "my-image_1.2", "AbC", "a.b.c", "x-y_z.9"}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", name, err)
		}
	}
	invalid := []string{"", "-", "-lead", "_lead", ".hidden", "..", ".", "a..b",
		"foo/bar", "foo\\bar", "foo bar", "tab\tname", "ünicode"}
	for _, name := range invalid {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q) = nil, want error", name)
		}
	}
}

func TestStoreRoundTrips(t *testing.T) {
	store, paths := tempStore(t)
	p := &Profile{
		Name:       "test-profile",
		Dockerfile: "FROM ubuntu:24.04\nRUN apt-get update\n",
	}

	if err := store.Save(p); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := store.Load("test-profile")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if loaded.Name != p.Name {
		t.Errorf("Name = %q, want %q", loaded.Name, p.Name)
	}
	if loaded.Dockerfile != p.Dockerfile {
		t.Errorf("Dockerfile = %q, want %q", loaded.Dockerfile, p.Dockerfile)
	}

	// Verify on-disk layout
	// <images-dir>/<name>/Dockerfile
	// <images-dir>/<name>/meta.json
	imagesDir := paths.ImagesDir()
	profileDir := filepath.Join(imagesDir, "test-profile")

	dfPath := filepath.Join(profileDir, "Dockerfile")
	if data, err := os.ReadFile(dfPath); err != nil {
		t.Errorf("reading Dockerfile: %v", err)
	} else if string(data) != p.Dockerfile {
		t.Errorf("on-disk Dockerfile = %q, want %q", string(data), p.Dockerfile)
	}

	metaPath := filepath.Join(profileDir, "meta.json")
	if _, err := os.Stat(metaPath); err != nil {
		t.Errorf("meta.json should exist: %v", err)
	}

	// Verify permissions (should be 0644 as per spec)
	for _, path := range []string{dfPath, metaPath} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0o644 {
			t.Errorf("%s perm = %#o, want 0o644", filepath.Base(path), perm)
		}
	}
}

func TestListSortedAndIgnoresInvalid(t *testing.T) {
	store, paths := tempStore(t)

	// missing dir => empty, no error
	names, err := store.List()
	if err != nil {
		t.Fatalf("List on missing dir: %v", err)
	}
	if len(names) != 0 {
		t.Errorf("List on missing dir = %v, want empty", names)
	}

	profiles := []Profile{
		{Name: "c", Dockerfile: "FROM c"},
		{Name: "a", Dockerfile: "FROM a"},
		{Name: "b", Dockerfile: "FROM b"},
	}
	for _, p := range profiles {
		p := p
		if err := store.Save(&p); err != nil {
			t.Fatalf("Save %s: %v", p.Name, err)
		}
	}

	// Invalid entries that must be ignored: bad name dir, file (not dir),
	// and a valid-named dir without a Dockerfile.
	if err := os.MkdirAll(filepath.Join(paths.ImagesDir(), "_bad"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(paths.ImagesDir(), "not-a-dir"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(paths.ImagesDir(), "nodockerfile"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	names, err = store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []string{"a", "b", "c"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("List = %v, want %v", names, want)
	}
}

func TestRemoveMissingErrorsAndRemoveDeletes(t *testing.T) {
	store, _ := tempStore(t)

	err := store.Remove("missing")
	if err == nil {
		t.Error("Remove missing should error")
	}

	p := &Profile{Name: "to-remove", Dockerfile: "FROM x"}
	if err := store.Save(p); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if err := store.Remove("to-remove"); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if _, err := store.Load("to-remove"); err == nil {
		t.Error("Load after Remove should error")
	}

	names, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(names) != 0 {
		t.Errorf("List = %v, want empty", names)
	}
}

func TestSaveRejectsInvalidName(t *testing.T) {
	store, _ := tempStore(t)
	p := &Profile{Name: "../evil", Dockerfile: "FROM x"}
	if err := store.Save(p); err == nil {
		t.Error("Save with invalid name should error")
	}
}

func TestLoadRejectsInvalidName(t *testing.T) {
	store, _ := tempStore(t)
	if _, err := store.Load("../evil"); err == nil {
		t.Error("Load with invalid name should error")
	}
}

func TestLoadMissingErrors(t *testing.T) {
	store, _ := tempStore(t)
	_, err := store.Load("nope")
	if err == nil {
		t.Fatal("Load missing should error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Errorf("error = %q, want not found", err.Error())
	}
}

func TestAtomicWriteLeavesNoTempFiles(t *testing.T) {
	store, paths := tempStore(t)
	p := &Profile{Name: "atomic-test", Dockerfile: "FROM x"}
	if err := store.Save(p); err != nil {
		t.Fatalf("Save: %v", err)
	}

	profileDir := filepath.Join(paths.ImagesDir(), "atomic-test")
	entries, err := os.ReadDir(profileDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}

	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("found temp file: %s", e.Name())
		}
	}
}
