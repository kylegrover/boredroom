-- Like the event ledger, these bytes are authoritative, not a projection.
-- An image is stored once even across pack revisions and retirements.
CREATE TABLE pack_blob (
  sha256 TEXT PRIMARY KEY,
  data   BLOB NOT NULL
);
CREATE TRIGGER pack_blob_no_update BEFORE UPDATE ON pack_blob
BEGIN SELECT RAISE(ABORT, 'pack blobs are immutable'); END;
CREATE TRIGGER pack_blob_no_delete BEFORE DELETE ON pack_blob
BEGIN SELECT RAISE(ABORT, 'pack blobs are immutable'); END;

-- Rebuilt from pack proposals. Keep the last revision of pruned notes,
-- and resolve previously published image URLs even after an upgrade.
ALTER TABLE note ADD COLUMN pack_revision TEXT NOT NULL DEFAULT '';
CREATE TABLE pack_asset (
  pack     TEXT NOT NULL,
  revision TEXT NOT NULL,
  path     TEXT NOT NULL,
  sha256   TEXT NOT NULL REFERENCES pack_blob(sha256),
  PRIMARY KEY (pack, revision, path)
);
