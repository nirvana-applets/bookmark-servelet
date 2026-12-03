package main

// schemaV1 is migration step 1. Steps are append-only: never edit one that has shipped.
const schemaV1 = `
CREATE TABLE namespaces (
  id            TEXT PRIMARY KEY,
  label         TEXT NOT NULL,
  revision      INTEGER NOT NULL DEFAULT 1,
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL
) STRICT;

CREATE TABLE folders (
  namespace_id  TEXT NOT NULL REFERENCES namespaces(id) ON DELETE CASCADE,
  id            TEXT NOT NULL,
  name          TEXT NOT NULL,
  name_key      TEXT NOT NULL,
  color         TEXT NOT NULL DEFAULT '',
  position      INTEGER NOT NULL,
  revision      INTEGER NOT NULL DEFAULT 1,
  created_at_ms INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (namespace_id, id),
  UNIQUE (namespace_id, name_key)
) STRICT;
CREATE INDEX folders_by_position ON folders (namespace_id, position);

CREATE TABLE bookmarks (
  namespace_id  TEXT NOT NULL REFERENCES namespaces(id) ON DELETE CASCADE,
  item_id       TEXT NOT NULL,
  url           TEXT NOT NULL,
  snapshot      TEXT NOT NULL,
  search_text   TEXT NOT NULL DEFAULT '',
  note          TEXT NOT NULL DEFAULT '',
  revision      INTEGER NOT NULL DEFAULT 1,
  saved_at_ms   INTEGER NOT NULL,
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (namespace_id, item_id)
) STRICT;
CREATE INDEX bookmarks_by_saved ON bookmarks (namespace_id, saved_at_ms DESC, item_id DESC);

CREATE TABLE memberships (
  namespace_id  TEXT NOT NULL,
  item_id       TEXT NOT NULL,
  folder_id     TEXT NOT NULL,
  added_at_ms   INTEGER NOT NULL,
  PRIMARY KEY (namespace_id, item_id, folder_id),
  FOREIGN KEY (namespace_id, item_id)   REFERENCES bookmarks(namespace_id, item_id) ON DELETE CASCADE,
  FOREIGN KEY (namespace_id, folder_id) REFERENCES folders(namespace_id, id)        ON DELETE CASCADE
) STRICT;
CREATE INDEX memberships_by_folder ON memberships (namespace_id, folder_id, item_id);
`

// schemaV2 records the applet that owns each namespace: the caller the host names, since every
// applet that bundles this servelet shares its database. NULL is a namespace from before, which
// the first applet that writes to it claims.
const schemaV2 = `
ALTER TABLE namespaces ADD COLUMN owner TEXT;
CREATE INDEX namespaces_by_owner ON namespaces (owner);
`
