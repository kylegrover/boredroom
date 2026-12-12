package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"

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

func (e *Engine) syncPack(p *catalog.Pack, origin, actor string) (catalog.Stats, error) {
	var st catalog.Stats
	d := ProposedData{Kind: "pack", Pack: p.Manifest.ID, Version: p.Manifest.Version, Origin: origin,
		Manifest: &p.Manifest, Batch: &p.Batch, Assets: make(map[string]string)}
	err := e.Runner.Write(func(tx *model.Tx) error {
		if err := importImages(tx, p.FS, d.Assets); err != nil {
			return err
		}
		var err error
		d.Hash, err = d.revision()
		if err != nil {
			return err
		}
		st, err = e.applyRevision(tx, d)
		if err != nil {
			return err
		}
		d.Stats = &st
		ev := &ledger.Event{Actor: actor, Verb: ledger.Proposed, V: 2}
		ev.SetData(d)
		return tx.Emit(ev)
	})
	e.Cat.Invalidate()
	return st, err
}

var imagePath = regexp.MustCompile(`^assets/[A-Za-z0-9._/-]+\.(svg|png|jpe?g|webp)$`)

func validImage(name string) bool {
	return fs.ValidPath(name) && imagePath.MatchString(name) && !strings.Contains(name, "..")
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Read one image at a time. Only import files that the image route serves.
func importImages(x ledger.Execer, f fs.FS, assets map[string]string) error {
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
		if entry.IsDir() || !validImage(name) {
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
		const maxSize = 32 << 20
		b, err := io.ReadAll(io.LimitReader(file, maxSize+1))
		if err != nil {
			return err
		}
		if len(b) > maxSize {
			return fmt.Errorf("pack image %q exceeds 32 MiB", name)
		}
		assets[name] = digest(b)
		_, err = x.Exec(`INSERT INTO pack_blob(sha256, data) VALUES (?, ?) ON CONFLICT(sha256) DO NOTHING`, assets[name], b)
		return err
	})
}

// Both import and replay verify the revision against the actual stored bytes.
// Never consult a folder for a v2 event, even when a blob is missing.
func (e *Engine) applyRevision(x ledger.Execer, d ProposedData) (catalog.Stats, error) {
	var st catalog.Stats
	if d.Manifest == nil || d.Batch == nil || d.Pack == "" || d.Manifest.ID != d.Pack || d.Manifest.Version != d.Version {
		return st, fmt.Errorf("incomplete pack revision for %q", d.Pack)
	}
	hash, err := d.revision()
	if err != nil || hash != d.Hash {
		return st, fmt.Errorf("pack %q %s: revision checksum mismatch", d.Pack, d.Version)
	}
	for name, sum := range d.Assets {
		if !validImage(name) {
			return st, fmt.Errorf("invalid pack image path %q", name)
		}
		var b []byte
		if err := x.QueryRow(`SELECT data FROM pack_blob WHERE sha256=?`, sum).Scan(&b); err != nil {
			return st, fmt.Errorf("pack %q image %q (%s): %w", d.Pack, name, sum, err)
		}
		if digest(b) != sum {
			return st, fmt.Errorf("pack %q image %q: checksum mismatch", d.Pack, name)
		}
		if _, err := x.Exec(`INSERT INTO pack_asset(pack, revision, path, sha256) VALUES (?,?,?,?)
			ON CONFLICT(pack, revision, path) DO NOTHING`, d.Pack, hash, name, sum); err != nil {
			return st, err
		}
	}
	p := &catalog.Pack{Manifest: *d.Manifest, Batch: *d.Batch}
	st, err = e.applyPack(x, p, d.Origin, hash)
	if err != nil {
		return st, err
	}
	if err := e.validateImages(x, d); err != nil {
		return st, err
	}
	_, err = x.Exec(`UPDATE note SET pack_revision=? WHERE source_id=? AND status='active'`, hash, "pack:"+d.Pack)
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
			if relative && d.Assets[name] == "" {
				return fmt.Errorf("pack %q: missing or unsupported image %q", d.Pack, name)
			}
		}
	}
	return nil
}

// PackImage resolves a pinned URL or the unversioned alias for today's image.
// Only legacy imports use the original folder.
func (e *Engine) PackImage(id, revision, name string) ([]byte, error) {
	if id == "" || catalog.Slug(id) != id || !validImage(name) {
		return nil, fs.ErrNotExist
	}
	if revision == "" {
		var origin string
		if err := e.DB.QueryRow(`SELECT coalesce(origin,''), coalesce(cursor,'') FROM source WHERE id=?`, "pack:"+id).Scan(&origin, &revision); err != nil {
			return nil, err
		}
		if len(revision) != sha256.Size*2 { // v1: truncated file checksum or no checksum
			f, err := e.Cat.Packs.FS(id, origin)
			if err != nil {
				return nil, err
			}
			return fs.ReadFile(f, name)
		}
	}
	var b []byte
	err := e.DB.QueryRow(`SELECT b.data FROM pack_asset a JOIN pack_blob b ON b.sha256=a.sha256
		WHERE a.pack=? AND a.revision=? AND a.path=?`, id, revision, name).Scan(&b)
	return b, err
}
