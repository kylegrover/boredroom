package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// A revision identifies the parsed import, including the images, not the
// author's version string. Keep the v2 hash independent of actor and stats.
func (d ProposedData) revision() (string, error) {
	return fingerprint(struct {
		Manifest *catalog.Manifest
		Batch    *catalog.NoteBatch
		Assets   map[string]string `json:",omitempty"`
	}{d.Manifest, d.Batch, d.Assets})
}

// recordedRevision recomputes a pack event's hash from its stored JSON. It
// doesn't go through today's Go types, so adding a field to them can't make
// an untouched old revision look damaged.
func recordedRevision(data json.RawMessage) (string, error) {
	var d struct{ Manifest, Batch, Assets json.RawMessage }
	if err := json.Unmarshal(data, &d); err != nil {
		return "", err
	}
	return fingerprint(struct {
		Manifest, Batch json.RawMessage
		Assets          json.RawMessage `json:",omitempty"`
	}{d.Manifest, d.Batch, d.Assets})
}

// InstallOptions guard a pack import.
type InstallOptions struct {
	// AllowRetire lets an import retire notes the new revision no longer
	// has. Without it an import that would retire any note is refused, so a
	// broken build can't quietly take a subject out of play.
	AllowRetire bool
}

// ErrWouldRetire means an import would retire notes and wasn't allowed to.
var ErrWouldRetire = errors.New("import would retire notes")

// InstallPack imports a folder as a complete revision, refusing to retire
// anything. Changed notes keep their IDs.
func (e *Engine) InstallPack(dir, actor string) (*catalog.Pack, catalog.Stats, error) {
	return e.InstallPackWith(dir, actor, InstallOptions{})
}

// InstallPackWith imports a folder as a complete revision. Notes missing
// from this revision are retired only when o.AllowRetire is set.
func (e *Engine) InstallPackWith(dir, actor string, o InstallOptions) (*catalog.Pack, catalog.Stats, error) {
	var st catalog.Stats
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, st, err
	}
	defer root.Close()
	f := root.FS()
	p, err := catalog.LoadPack(f, app.Version)
	if err != nil {
		return nil, st, err
	}
	d := ProposedData{Kind: "pack", Manifest: &p.Manifest, Batch: &p.Batch, Assets: make(map[string]string)}
	err = e.Runner.Write(func(tx *model.Tx) error {
		if err := importAssets(tx, f, d.Assets); err != nil {
			return err
		}
		if d.Assets[outlinePlaces] != "" && d.Assets[outlineWorld] == "" {
			return fmt.Errorf("%s requires %s", outlinePlaces, outlineWorld)
		}
		var err error
		d.Hash, err = d.revision()
		if err != nil {
			return err
		}
		ev := &ledger.Event{Actor: actor, Verb: ledger.Proposed, V: 2, TS: e.Now().UnixMilli()}
		had, err := outlineIDs(tx, `SELECT c.id FROM card c JOIN note n ON n.id=c.note_id WHERE n.source_id=? AND c.status<>'retired'`, "pack:"+p.Manifest.ID)
		if err != nil {
			return err
		}
		st, err = e.applyRevision(tx, d, d.Hash, ev.TS)
		if err != nil {
			return err
		}
		if st.Retired > 0 && !o.AllowRetire {
			return fmt.Errorf("%w: pack %s would retire %d of its notes; check the folder, then rerun with --allow-retire if that's intended", ErrWouldRetire, p.Manifest.ID, st.Retired)
		}
		if !o.AllowRetire {
			gone, err := outlineIDs(tx, `SELECT c.id FROM card c JOIN note n ON n.id=c.note_id WHERE n.source_id=? AND c.status='retired' ORDER BY c.id`, "pack:"+p.Manifest.ID)
			if err != nil {
				return err
			}
			gone = slices.DeleteFunc(gone, func(id string) bool { return !slices.Contains(had, id) })
			if len(gone) > 0 {
				return fmt.Errorf("%w: pack %s would retire %d cards, starting with %s, because a template or a required field is gone; rerun with --allow-retire if that's intended", ErrWouldRetire, p.Manifest.ID, len(gone), gone[0])
			}
		}
		d.Stats = &st
		ev.SetData(d)
		return tx.Emit(ev)
	})
	e.Cat.Invalidate()
	return p, st, err
}

var imagePath = regexp.MustCompile(`^assets/[A-Za-z0-9._/-]+\.(svg|png|jpe?g|webp)$`)

func validImage(name string) bool {
	return fs.ValidPath(name) && imagePath.MatchString(name) && !strings.Contains(name, "..")
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// The optional outline index is revision-pinned but never served as an image.
func importAssets(x ledger.Execer, f fs.FS, assets map[string]string) error {
	return fs.WalkDir(f, "assets", func(name string, entry fs.DirEntry, err error) error {
		if name == "assets" && entry == nil && errors.Is(err, fs.ErrNotExist) {
			return nil // no assets directory
		}
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("pack asset %q is a symlink", name)
		}
		if entry.IsDir() || (name != outlinePlaces && !validImage(name)) {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("pack asset %q is not a regular file", name)
		}
		file, err := f.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		maxSize := int64(32 << 20)
		if name == outlinePlaces {
			maxSize = 1 << 20
		}
		b, err := io.ReadAll(io.LimitReader(file, maxSize+1))
		if err != nil {
			return err
		}
		if int64(len(b)) > maxSize {
			return fmt.Errorf("pack asset %q exceeds %d MiB", name, maxSize>>20)
		}
		if name == outlinePlaces {
			if _, err := parsePlaces(b); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		assets[name] = digest(b)
		_, err = x.Exec(`INSERT INTO pack_blob(sha256, data) VALUES (?, ?) ON CONFLICT(sha256) DO NOTHING`, assets[name], b)
		return err
	})
}

// Both import and replay verify the revision against the actual stored bytes.
// hash is what the content hashes to; d.Hash is what the event claims.
// Never consult a folder for a v2 event, even when a blob is missing.
func (e *Engine) applyRevision(x ledger.Execer, d ProposedData, hash string, at int64) (catalog.Stats, error) {
	var st catalog.Stats
	if d.Manifest == nil || d.Batch == nil || d.Manifest.ID == "" || d.Manifest.Version == "" {
		return st, errors.New("incomplete pack revision")
	}
	id := d.Manifest.ID
	if hash != d.Hash {
		return st, fmt.Errorf("pack %q %s: revision checksum mismatch", id, d.Manifest.Version)
	}
	for name, sum := range d.Assets {
		if name != outlinePlaces && !validImage(name) {
			return st, fmt.Errorf("invalid pack asset path %q", name)
		}
		kind := "image"
		if name == outlinePlaces {
			kind = "place index"
		}
		var b []byte
		if err := x.QueryRow(`SELECT data FROM pack_blob WHERE sha256=?`, sum).Scan(&b); err != nil {
			return st, fmt.Errorf("pack %q %s %q (%s): %w", id, kind, name, sum, err)
		}
		if digest(b) != sum {
			return st, fmt.Errorf("pack %q %s %q: checksum mismatch", id, kind, name)
		}
		if _, err := x.Exec(`INSERT INTO pack_asset(pack, revision, path, sha256) VALUES (?,?,?,?)
			ON CONFLICT(pack, revision, path) DO NOTHING`, id, hash, name, sum); err != nil {
			return st, err
		}
	}
	src := "pack:" + id
	if err := e.Cat.EnsureSource(x, src, "pack", d.Manifest.Version, "path", at); err != nil {
		return st, err
	}
	if _, err := x.Exec(`UPDATE source SET cursor=? WHERE id=?`, hash, src); err != nil {
		return st, err
	}
	st, err := e.Cat.Apply(x, src, *d.Batch, true, at)
	if err != nil {
		return st, err
	}
	if err := e.validateImages(x, d); err != nil {
		return st, err
	}
	_, err = x.Exec(`UPDATE note SET pack_revision=? WHERE source_id=? AND status='active'`, hash, src)
	return st, err
}

func (e *Engine) validateImages(x ledger.Execer, d ProposedData) error {
	for _, note := range d.Batch.Notes {
		kind, err := e.Cat.Kind(x, note.Kind)
		if err != nil {
			return err
		}
		for field, v := range note.Fields {
			if kind.Fields[field].Type != "image" {
				continue
			}
			name, relative := catalog.PackImagePath(catalog.FieldString(v))
			if relative && (!validImage(name) || d.Assets[name] == "") {
				return fmt.Errorf("pack %q: missing or unsupported image %q", d.Manifest.ID, name)
			}
		}
	}
	return nil
}

// PackImage reads only the specified revision, never a mutable folder.
func (e *Engine) PackImage(id, revision, name string) ([]byte, error) {
	if id == "" || catalog.Slug(id) != id || revision == "" || !validImage(name) {
		return nil, fs.ErrNotExist
	}
	return packAsset(e.DB, id, revision, name)
}

func packAsset(x ledger.Execer, id, revision, name string) ([]byte, error) {
	var b []byte
	err := x.QueryRow(`SELECT b.data FROM pack_asset a JOIN pack_blob b ON b.sha256=a.sha256
		WHERE a.pack=? AND a.revision=? AND a.path=?`, id, revision, name).Scan(&b)
	return b, err
}
