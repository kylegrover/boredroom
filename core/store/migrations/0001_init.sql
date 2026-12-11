-- ===== Ledger: the only irreplaceable table =====
CREATE TABLE event (
  id          TEXT PRIMARY KEY,    -- ULID, sorts in the order events were recorded
  ts          INTEGER NOT NULL,    -- when it happened (unix ms)
  recorded_at INTEGER NOT NULL,    -- when the engine stored it (unix ms)
  v           INTEGER NOT NULL DEFAULT 1, -- payload schema version for this verb
  actor       TEXT NOT NULL,       -- me | agent:<name> | connector:<id> | pack:<id> | system
  verb        TEXT NOT NULL,       -- core verb, or x.<plugin>.<verb>
  card_id     TEXT, note_id TEXT, concept_id TEXT, session_id TEXT,
  correct     INTEGER, grade INTEGER, latency_ms INTEGER,
  response    TEXT,
  ref_id      TEXT,                -- for voided
  data        TEXT                 -- JSON payload
);
CREATE INDEX event_verb_ts ON event(verb, ts);
CREATE INDEX event_card ON event(card_id) WHERE card_id IS NOT NULL;
CREATE INDEX event_session ON event(session_id) WHERE session_id IS NOT NULL;
CREATE INDEX event_ref ON event(ref_id) WHERE ref_id IS NOT NULL;
CREATE TRIGGER event_no_update BEFORE UPDATE ON event
BEGIN SELECT RAISE(ABORT, 'the event ledger is append-only'); END;
CREATE TRIGGER event_no_delete BEFORE DELETE ON event
BEGIN SELECT RAISE(ABORT, 'the event ledger is append-only'); END;

-- ===== Catalog: rebuildable from packs and catalog events =====
CREATE TABLE concept (
  id           TEXT PRIMARY KEY,   -- dotted namespace: geo.country.kg
  title        TEXT NOT NULL,
  kind         TEXT NOT NULL DEFAULT 'fact', -- fact | rule | understanding (KLI)
  parent_id    TEXT,
  external_ids TEXT,               -- JSON: {"wikidata":"Q813"}
  owner        TEXT NOT NULL,      -- pack:<id> | me | agent:<name> | connector:<id>
  status       TEXT NOT NULL DEFAULT 'active', -- active | proposed | retired
  ext          TEXT
);
CREATE INDEX concept_parent ON concept(parent_id);

CREATE TABLE concept_edge (
  src TEXT NOT NULL, dst TEXT NOT NULL,
  type   TEXT NOT NULL,            -- prereq | encompasses | related
  weight REAL NOT NULL DEFAULT 1.0,
  owner  TEXT NOT NULL,
  PRIMARY KEY (src, dst, type)
);

CREATE TABLE source (
  id      TEXT PRIMARY KEY,        -- pack:world-flags | me | agent:digest
  type    TEXT NOT NULL,           -- pack | connector | generator | agent | me
  version TEXT,
  origin  TEXT,                    -- builtin | path:<dir> for packs
  cursor  TEXT,
  installed_at INTEGER NOT NULL
);

CREATE TABLE kind (
  id      TEXT PRIMARY KEY,        -- world-flags/country
  version INTEGER NOT NULL,
  source_id TEXT NOT NULL,
  spec    TEXT NOT NULL            -- JSON: fields + templates
);

CREATE TABLE note (
  id         TEXT PRIMARY KEY,     -- <source key>:<stable key>
  kind_id    TEXT NOT NULL REFERENCES kind(id),
  source_id  TEXT NOT NULL REFERENCES source(id),
  fields     TEXT NOT NULL,        -- JSON matching the kind's fields
  hash       TEXT NOT NULL,        -- of fields, to detect upstream edits
  difficulty REAL,                 -- logit prior for the note's cards
  status     TEXT NOT NULL DEFAULT 'active', -- active | retired
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  ext        TEXT
);
CREATE INDEX note_kind ON note(kind_id, status);

CREATE TABLE card (
  id         TEXT PRIMARY KEY,     -- <note id>#<template>
  note_id    TEXT NOT NULL REFERENCES note(id),
  template   TEXT NOT NULL,
  exercise   TEXT NOT NULL,
  schedule   TEXT NOT NULL,        -- srs | once | daily | never
  difficulty_prior REAL,           -- logit
  status     TEXT NOT NULL DEFAULT 'active' -- active | suspended | retired
);
CREATE INDEX card_note ON card(note_id);

CREATE TABLE card_concept (        -- the weighted Q-matrix
  card_id    TEXT NOT NULL REFERENCES card(id),
  concept_id TEXT NOT NULL,
  weight     REAL NOT NULL DEFAULT 1.0,
  PRIMARY KEY (card_id, concept_id)
);
CREATE INDEX card_concept_concept ON card_concept(concept_id);

-- ===== Access =====
CREATE TABLE api_token (
  id         TEXT PRIMARY KEY,
  actor      TEXT NOT NULL,        -- me | agent:<name> | script:<name>
  scopes     TEXT NOT NULL,        -- comma separated
  hash       TEXT NOT NULL UNIQUE, -- sha256 of the token; the token itself is never stored
  created_at INTEGER NOT NULL,
  revoked_at INTEGER
);

-- ===== Projection bookkeeping =====
CREATE TABLE model_state (
  model_id      TEXT PRIMARY KEY,
  version       INTEGER NOT NULL,
  params        TEXT,
  last_event_id TEXT
);
