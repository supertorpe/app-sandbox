// Package imageprofile stores named Dockerfile profiles on disk.
package imageprofile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"app-sandbox/internal/state"
)

// Profile is a named Dockerfile customization.
type Profile struct {
	Name       string `json:"name"`
	Dockerfile string `json:"dockerfile"`
}

// Store reads and writes image profiles under state.Paths.ImagesDir.
type Store struct {
	paths state.Paths
}

// NewStore builds a Store rooted at the given paths.
func NewStore(p state.Paths) *Store {
	return &Store{paths: p}
}

// Save validates the name and writes the profile directory containing
// Dockerfile and meta.json. Files are replaced atomically (temp+rename) inside
// a stable profile directory so an interruption never makes an existing profile
// disappear from List/Load.
func (s *Store) Save(p *Profile) error {
	if err := ValidateName(p.Name); err != nil {
		return err
	}
	imagesDir := s.paths.ImagesDir()
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return fmt.Errorf("creating images dir %s: %w", imagesDir, err)
	}

	profileDir := filepath.Join(imagesDir, p.Name)
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		return fmt.Errorf("creating profile dir %s: %w", profileDir, err)
	}

	writeFileAtomic := func(name string, data []byte, mode os.FileMode) error {
		tmp := filepath.Join(profileDir, "."+name+".tmp")
		if err := os.WriteFile(tmp, data, mode); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("writing %s: %w", name, err)
		}
		if err := os.Rename(tmp, filepath.Join(profileDir, name)); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("renaming %s: %w", name, err)
		}
		return nil
	}

	if err := writeFileAtomic("Dockerfile", []byte(p.Dockerfile), 0o644); err != nil {
		return err
	}

	meta := map[string]string{"name": p.Name}
	metaData, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("serializing meta: %w", err)
	}
	if err := writeFileAtomic("meta.json", metaData, 0o644); err != nil {
		return err
	}
	return nil
}

// Load reads the Dockerfile from the named profile directory.
func (s *Store) Load(name string) (*Profile, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	profileDir := filepath.Join(s.paths.ImagesDir(), name)
	dfPath := filepath.Join(profileDir, "Dockerfile")

	data, err := os.ReadFile(dfPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("image profile not found: %s", name)
		}
		return nil, fmt.Errorf("reading profile %s: %w", name, err)
	}

	return &Profile{
		Name:       name,
		Dockerfile: string(data),
	}, nil
}

// List returns the sorted names of valid image profiles (directories containing a Dockerfile).
func (s *Store) List() ([]string, error) {
	dir := s.paths.ImagesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("reading images dir: %w", err)
	}

	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if ValidateName(name) != nil {
			continue
		}
		// A profile must have at least a Dockerfile
		if _, err := os.Stat(filepath.Join(dir, name, "Dockerfile")); err == nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// Remove deletes the named profile directory.
func (s *Store) Remove(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	profileDir := filepath.Join(s.paths.ImagesDir(), name)
	if _, err := os.Stat(profileDir); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("image profile not found: %s", name)
		}
		return fmt.Errorf("stat profile %s: %w", name, err)
	}
	if err := os.RemoveAll(profileDir); err != nil {
		return fmt.Errorf("removing profile %s: %w", name, err)
	}
	return nil
}

// ValidateName enforces the image profile name grammar: ^[A-Za-z0-9][A-Za-z0-9._-]*$
func ValidateName(name string) error {
	invalid := func() error { return fmt.Errorf("invalid image profile name: %s", name) }
	if name == "" {
		return invalid()
	}
	runes := []rune(name)
	if !isASCIIAlnum(runes[0]) {
		return invalid()
	}
	for _, r := range runes[1:] {
		if !isASCIIAlnum(r) && r != '.' && r != '_' && r != '-' {
			return invalid()
		}
	}
	// Extra safety against common path traversal patterns
	if strings.Contains(name, "..") || strings.ContainsAny(name, "/\\") {
		return invalid()
	}
	return nil
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}
