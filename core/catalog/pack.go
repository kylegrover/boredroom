package catalog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Manifest declares a pack or plugin, as in manifest.yaml.
type Manifest struct {
	ID          string   `yaml:"id" json:"id"`
	Name        string   `yaml:"name" json:"name"`
	Version     string   `yaml:"version" json:"version"`
	Engine      string   `yaml:"engine" json:"engine"` // version range, e.g. ">=0.1 <0.2"
	Provides    []string `yaml:"provides" json:"provides"`
	Scopes      []string `yaml:"scopes,omitempty" json:"scopes,omitempty"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
	License     string   `yaml:"license,omitempty" json:"license,omitempty"`
	Attribution []string `yaml:"attribution,omitempty" json:"attribution,omitempty"`
}

// Pack is a loaded content pack: a folder of YAML and JSONL.
type Pack struct {
	Manifest Manifest
	Batch    NoteBatch
	FS       fs.FS // the pack folder, for assets
	Origin   string
}

// Packs maps pack ids to the folders that hold them. A pack is only a bulk
// import format: a folder of kinds, concepts and notes that is applied as
// one batch. The engine needs none; packs installed from a path are copied
// into the data folder so a rebuild can read them again. A registry may also
// hold packs compiled into a binary, though this one ships none.
type Packs struct {
	mu      sync.RWMutex
	builtin fs.FS // a folder whose subfolders are packs
	dataDir string
	extra   map[string]fs.FS
}

// NewPacks returns a registry over the built-in packs and the data folder's
// packs/ directory.
func NewPacks(builtin fs.FS, dataDir string) *Packs {
	return &Packs{builtin: builtin, dataDir: dataDir, extra: map[string]fs.FS{}}
}

// Builtin lists the ids of the packs built into the binary.
func (p *Packs) Builtin() []string {
	if p.builtin == nil {
		return nil
	}
	entries, _ := fs.ReadDir(p.builtin, ".")
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			if _, err := fs.Stat(p.builtin, e.Name()+"/manifest.yaml"); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

// FS returns the folder of an installed or built-in pack.
func (p *Packs) FS(id, origin string) (fs.FS, error) {
	p.mu.RLock()
	f, ok := p.extra[id]
	p.mu.RUnlock()
	if ok {
		return f, nil
	}
	if origin == "" || origin == "builtin" {
		if p.builtin != nil {
			if sub, err := fs.Sub(p.builtin, id); err == nil {
				if _, err := fs.Stat(sub, "manifest.yaml"); err == nil {
					return sub, nil
				}
			}
		}
	}
	if p.dataDir != "" {
		dir := filepath.Join(p.dataDir, "packs", id)
		if _, err := os.Stat(filepath.Join(dir, "manifest.yaml")); err == nil {
			return os.DirFS(dir), nil
		}
	}
	return nil, fmt.Errorf("pack %q not found", id)
}

// Register makes a folder available under a pack id (used by tests and by
// pack add before the copy is in place).
func (p *Packs) Register(id string, f fs.FS) {
	p.mu.Lock()
	p.extra[id] = f
	p.mu.Unlock()
}

// LoadPack reads a pack folder: manifest.yaml, kinds/*.yaml, concepts.jsonl,
// edges.jsonl and notes.jsonl. It checks the manifest's engine range.
func LoadPack(f fs.FS, engineVersion string) (*Pack, error) {
	b, err := fs.ReadFile(f, "manifest.yaml")
	if err != nil {
		return nil, fmt.Errorf("pack has no manifest.yaml: %w", err)
	}
	var m Manifest
	if err := yaml.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest.yaml: %w", err)
	}
	if m.ID == "" || Slug(m.ID) != m.ID {
		return nil, fmt.Errorf("manifest id %q must be lowercase letters, digits and hyphens", m.ID)
	}
	if _, err := parseVersion(m.Version); err != nil {
		return nil, fmt.Errorf("pack %s: version: %w", m.ID, err)
	}
	// A development build (a commit hash for a version) skips the check.
	if _, devBuild := parseVersion(engineVersion); m.Engine != "" && devBuild == nil {
		ok, err := InRange(engineVersion, m.Engine)
		if err != nil {
			return nil, fmt.Errorf("pack %s: engine range: %w", m.ID, err)
		}
		if !ok {
			return nil, fmt.Errorf("pack %s needs engine %s; this is %s", m.ID, m.Engine, engineVersion)
		}
	}
	p := &Pack{Manifest: m, FS: f}
	kinds, _ := fs.Glob(f, "kinds/*.yaml")
	sort.Strings(kinds)
	for _, name := range kinds {
		b, err := fs.ReadFile(f, name)
		if err != nil {
			return nil, err
		}
		var k KindSpec
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true)
		if err := dec.Decode(&k); err != nil {
			return nil, fmt.Errorf("pack %s: %s: %w", m.ID, name, err)
		}
		if err := k.Validate(); err != nil {
			return nil, fmt.Errorf("pack %s: %s: %w", m.ID, name, err)
		}
		p.Batch.Kinds = append(p.Batch.Kinds, k)
	}
	if err := readJSONL(f, "concepts.jsonl", &p.Batch.Concepts); err != nil {
		return nil, fmt.Errorf("pack %s: %w", m.ID, err)
	}
	if err := readJSONL(f, "edges.jsonl", &p.Batch.Edges); err != nil {
		return nil, fmt.Errorf("pack %s: %w", m.ID, err)
	}
	if err := readJSONL(f, "notes.jsonl", &p.Batch.Notes); err != nil {
		return nil, fmt.Errorf("pack %s: %w", m.ID, err)
	}
	return p, nil
}

func readJSONL[T any](f fs.FS, name string, out *[]T) error {
	file, err := f.Open(name)
	if err != nil {
		if os.IsNotExist(err) || strings.Contains(err.Error(), "not exist") {
			return nil
		}
		return err
	}
	defer file.Close()
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	line := 0
	for sc.Scan() {
		line++
		t := bytes.TrimSpace(sc.Bytes())
		if len(t) == 0 || t[0] == '#' {
			continue
		}
		var v T
		dec := json.NewDecoder(bytes.NewReader(t))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&v); err != nil {
			return fmt.Errorf("%s:%d: %w", name, line, err)
		}
		*out = append(*out, v)
	}
	return sc.Err()
}

// ---- version ranges ----

type semver [3]int

func parseVersion(s string) (semver, error) {
	var v semver
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 || parts[0] == "" {
		return v, fmt.Errorf("bad version %q", s)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, fmt.Errorf("bad version %q", s)
		}
		v[i] = n
	}
	return v, nil
}

func cmp(a, b semver) int {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// CompareVersions compares two semver strings (-1, 0, 1).
func CompareVersions(a, b string) int {
	va, _ := parseVersion(a)
	vb, _ := parseVersion(b)
	return cmp(va, vb)
}

// InRange reports whether version satisfies a space-separated list of
// constraints such as ">=0.1 <0.2".
func InRange(version, rng string) (bool, error) {
	v, err := parseVersion(version)
	if err != nil {
		return false, err
	}
	for _, c := range strings.Fields(rng) {
		op := strings.TrimRight(c, "0123456789.v")
		want, err := parseVersion(c[len(op):])
		if err != nil {
			return false, err
		}
		d := cmp(v, want)
		var ok bool
		switch op {
		case ">=":
			ok = d >= 0
		case ">":
			ok = d > 0
		case "<=":
			ok = d <= 0
		case "<":
			ok = d < 0
		case "=", "==", "":
			ok = d == 0
		default:
			return false, fmt.Errorf("unknown operator %q", op)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}
