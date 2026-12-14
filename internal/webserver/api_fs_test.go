package webserver

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestFSListReturnsEntries(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "Subdir")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "B.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	e, _ := newEngine(t, &fakeAdapter{})
	w := do(e, apiReq(http.MethodGet, "/api/fs/list?path="+root, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}

	var got struct {
		Path    string  `json:"path"`
		Parent  *string `json:"parent"`
		Entries []struct {
			Name  string `json:"name"`
			Path  string `json:"path"`
			Kind  string `json:"kind"`
			Size  int64  `json:"size"`
			Mtime string `json:"mtime"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}

	wantPath, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	if got.Path != wantPath {
		t.Fatalf("path = %q, want %q", got.Path, wantPath)
	}
	if got.Parent == nil {
		t.Fatalf("parent = nil, want non-nil")
	}
	wantParent := filepath.Dir(wantPath)
	if *got.Parent != wantParent {
		t.Fatalf("parent = %q, want %q", *got.Parent, wantParent)
	}

	// dirs-first, then case-insensitive name: adir, Subdir, a.txt, B.txt
	wantNames := []string{"adir", "Subdir", "a.txt", "B.txt"}
	if len(got.Entries) != len(wantNames) {
		t.Fatalf("entries len = %d, want %d (%+v)", len(got.Entries), len(wantNames), got.Entries)
	}
	for i, wantName := range wantNames {
		ent := got.Entries[i]
		if ent.Name != wantName {
			t.Fatalf("entries[%d].name = %q, want %q (all: %+v)", i, ent.Name, wantName, got.Entries)
		}
		wantKind := "file"
		if wantName == "adir" || wantName == "Subdir" {
			wantKind = "dir"
		}
		if ent.Kind != wantKind {
			t.Fatalf("entries[%d].kind = %q, want %q", i, ent.Kind, wantKind)
		}
		if ent.Path != filepath.Join(wantPath, wantName) {
			t.Fatalf("entries[%d].path = %q, want %q", i, ent.Path, filepath.Join(wantPath, wantName))
		}
		if ent.Mtime == "" {
			t.Fatalf("entries[%d].mtime is empty", i)
		}
	}

	// spot check size for a known file
	var bSize int64
	for _, ent := range got.Entries {
		if ent.Name == "B.txt" {
			bSize = ent.Size
		}
	}
	if bSize != 5 {
		t.Fatalf("B.txt size = %d, want 5", bSize)
	}
}

func TestFSListMissingPath(t *testing.T) {
	e, _ := newEngine(t, &fakeAdapter{})
	missing := filepath.Join(t.TempDir(), "nope")
	w := do(e, apiReq(http.MethodGet, "/api/fs/list?path="+missing, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "path_not_found" {
		t.Fatalf("code = %q, want path_not_found", got)
	}
}

func TestFSListNotDirectory(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	e, _ := newEngine(t, &fakeAdapter{})
	w := do(e, apiReq(http.MethodGet, "/api/fs/list?path="+file, nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (%q)", w.Code, w.Body.String())
	}
	if got := decodeEnvelope(t, w).Code; got != "not_a_directory" {
		t.Fatalf("code = %q, want not_a_directory", got)
	}
}

func TestFSListDefaultPath(t *testing.T) {
	// No path param: should default to home (or fallback) and return 200 with an absolute path.
	e, _ := newEngine(t, &fakeAdapter{})
	w := do(e, apiReq(http.MethodGet, "/api/fs/list", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%q)", w.Code, w.Body.String())
	}
	var got struct {
		Path   string `json:"path"`
		Parent any    `json:"parent"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	if got.Path == "" || !filepath.IsAbs(got.Path) {
		t.Fatalf("path = %q, want absolute non-empty", got.Path)
	}
	// default should resolve to home dir when available
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		wantHome, _ := filepath.Abs(filepath.Clean(home))
		if got.Path != wantHome {
			// fallback may have happened; only assert abs (already did). But prefer home.
			// On normal systems home exists.
			t.Fatalf("path = %q, want home %q", got.Path, wantHome)
		}
	}
}
