package webserver

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type fsEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Kind  string `json:"kind"` // "dir" | "file"
	Size  int64  `json:"size"`
	Mtime string `json:"mtime,omitempty"`
}

type fsListResponse struct {
	Path    string    `json:"path"`
	Parent  *string   `json:"parent"`
	Entries []fsEntry `json:"entries"`
}

func registerFS(e *gin.Engine) {
	e.GET("/api/fs/list", func(c *gin.Context) {
		raw := c.Query("path")
		path, err := resolveFSListPath(raw)
		if err != nil {
			abortJSON(c, http.StatusBadRequest, "invalid_path", "invalid path")
			return
		}

		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				abortJSON(c, http.StatusNotFound, "path_not_found", "path not found")
				return
			}
			abortJSON(c, http.StatusBadRequest, "invalid_path", "cannot access path")
			return
		}
		if !info.IsDir() {
			abortJSON(c, http.StatusBadRequest, "not_a_directory", "path is not a directory")
			return
		}

		dirEntries, err := os.ReadDir(path)
		if err != nil {
			abortJSON(c, http.StatusInternalServerError, "fs_list_failed", "failed to list directory")
			return
		}

		entries := make([]fsEntry, 0, len(dirEntries))
		for _, de := range dirEntries {
			ent, ok := fsEntryFromDirEntry(path, de)
			if !ok {
				continue
			}
			entries = append(entries, ent)
		}

		sort.Slice(entries, func(i, j int) bool {
			if (entries[i].Kind == "dir") != (entries[j].Kind == "dir") {
				return entries[i].Kind == "dir"
			}
			li := strings.ToLower(entries[i].Name)
			lj := strings.ToLower(entries[j].Name)
			if li != lj {
				return li < lj
			}
			return entries[i].Name < entries[j].Name
		})

		c.JSON(http.StatusOK, fsListResponse{
			Path:    path,
			Parent:  parentOf(path),
			Entries: entries,
		})
	})
}

func resolveFSListPath(raw string) (string, error) {
	p := raw
	if p == "" {
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			p = home
		} else {
			p = "."
		}
	}
	p = filepath.Clean(p)
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return abs, nil
}

func parentOf(path string) *string {
	parent := filepath.Dir(path)
	if parent == path {
		return nil
	}
	return &parent
}

func fsEntryFromDirEntry(dir string, de os.DirEntry) (fsEntry, bool) {
	name := de.Name()
	full := filepath.Join(dir, name)
	info, err := de.Info()
	if err != nil {
		// best-effort: skip entries we can't stat
		return fsEntry{}, false
	}

	kind := "file"
	if info.IsDir() {
		kind = "dir"
	} else if de.Type()&os.ModeSymlink != 0 {
		// symlink -> stat target kind best-effort
		if targetInfo, err := os.Stat(full); err == nil && targetInfo.IsDir() {
			kind = "dir"
		}
	}

	mtime := ""
	if !info.ModTime().IsZero() {
		mtime = info.ModTime().UTC().Format(time.RFC3339)
	}

	return fsEntry{
		Name:  name,
		Path:  full,
		Kind:  kind,
		Size:  info.Size(),
		Mtime: mtime,
	}, true
}
