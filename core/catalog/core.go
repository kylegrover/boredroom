package catalog

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"

	"gopkg.in/yaml.v3"

	"github.com/kylegrover/boredroom/core/ledger"
)

// CoreSource owns the kinds built into the engine. Content itself is never
// built in: it comes from you, an agent or the API at runtime, or from an
// imported pack.
const CoreSource = "core"

//go:embed corekinds/*.yaml
var coreKindFiles embed.FS

// CoreKinds returns the kinds every instance has: a question and answer, a
// term to type, a fact and a link. They are the shapes quick add and simple
// agents use; anyone can define more kinds at runtime.
func CoreKinds() ([]KindSpec, error) {
	names, _ := fs.Glob(coreKindFiles, "corekinds/*.yaml")
	sort.Strings(names)
	var out []KindSpec
	for _, name := range names {
		b, err := coreKindFiles.ReadFile(name)
		if err != nil {
			return nil, err
		}
		var k KindSpec
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true)
		if err := dec.Decode(&k); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := k.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, k)
	}
	return out, nil
}

// EnsureCore writes the core kinds and the root concept for your own notes.
// It is safe to call on every start.
func (c *Catalog) EnsureCore(x ledger.Execer) error {
	ks, err := CoreKinds()
	if err != nil {
		return err
	}
	// The built-in source has no installation event.
	if err := c.EnsureSource(x, CoreSource, "core", "", "", 0); err != nil {
		return err
	}
	for _, k := range ks {
		spec, _ := json.Marshal(k)
		if _, err := x.Exec(`INSERT INTO kind(id, version, source_id, spec) VALUES (?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET version=excluded.version, spec=excluded.spec, source_id=excluded.source_id`,
			k.ID, k.Version, CoreSource, string(spec)); err != nil {
			return err
		}
	}
	for _, cn := range []Concept{{ID: "me", Title: "Mine"}, {ID: "me.notes", Title: "My notes", ParentID: "me"}} {
		if err := c.upsertConcept(x, cn, CoreSource, false); err != nil {
			return err
		}
	}
	c.Invalidate()
	return nil
}
