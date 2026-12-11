# Bookmarks servelet

Servelet id `bookmarks`. A folder-based bookmark store for any applet: namespaces hold folders and bookmarks, and the servelet never reads the snapshot an applet saves. How an applet connects to it and the namespace table are in the [repository README](../README.md).

The host sends every request with the id of the applet that made it (`servelet.Caller`), and every applet that bundles this build shares the database. A namespace belongs to the applet that created it: the others get `404 NAMESPACE_NOT_FOUND` for it and do not see it in `GET /v1/namespaces`. A request with no caller, as from `hacklet servelet check` and `run`, owns nothing and sees only unowned namespaces besides.

Errors not listed in a route row: `400 INVALID_ID` for a malformed id in the path, `400 INVALID_QUERY` for a bad `revision`, `limit`, `after` or `q`, `500 INTERNAL` for a store failure.

## Rules for every route

- Bodies and answers are JSON. A success answer is the resource itself, with no envelope.
- An error answer is `{ "error": { "code": "...", "message": "..." } }`, written with `servelet.Fail`.
- Unknown JSON fields are refused with `400 INVALID_BODY` (`DisallowUnknownFields`).
- Statuses: `200` read or changed, `201` created, `204` deleted, `400` bad input, `404` missing, `409` conflict or limit, `500` failure. Never `401` or `403`.
- Every write to a namespace raises that namespace's `revision` by one, in the same transaction.
- Times are milliseconds since 1970 in fields that end in `AtMs`. The servelet sets them with `time.Now().UnixMilli()`.
- Ids come from the client. Creating the same id twice with the same values answers `200` with the stored record, so a retry is safe.

### Ids and limits

| Value | Rule |
| --- | --- |
| Namespace id | `^[a-z0-9][a-z0-9._:-]{0,63}$` |
| Folder id | `^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`; clients send a UUID |
| Item id | `^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`; the website's own id for the thing saved |
| Namespace label | 1 to 80 code points after trimming |
| Folder name | 1 to 80 code points after trimming and collapsing runs of white space to one space |
| Folder name key | The name in lower case (`strings.ToLower`); unique inside a namespace |
| Folder colour | `""` or one of `blue`, `green`, `yellow`, `orange`, `red`, `pink`, `purple`, `gray` |
| `url` | `https://` URL, at most 2 048 bytes |
| `snapshot` | A JSON object, at most 32 768 bytes when encoded. The servelet stores and returns it unread |
| `searchText` | At most 4 096 bytes. The client writes what search should match (text, author, title) |
| `note` | At most 280 code points |
| Namespaces | 64 per applet |
| Folders in a namespace | 200 |
| Folders on one bookmark | 20 |
| Bookmarks in a namespace | 50 000 |
| `q` | 1 to 100 code points |
| List `limit` | 1 to 100, default 30. A page also ends early at 192 KiB |
| Batch size | 1 to 100 item ids |

A limit that is reached answers `409` with `NAMESPACE_LIMIT`, `FOLDER_LIMIT`, `BOOKMARK_LIMIT` or `MEMBERSHIP_LIMIT`.

## Records

```ts
type Namespace = { id: string; label: string; revision: number; createdAtMs: number; updatedAtMs: number };

type Folder = {
  id: string; name: string; color: string;
  position: number;      // 0-based order in the folder list
  count: number;         // bookmarks in the folder
  revision: number; createdAtMs: number; updatedAtMs: number;
};

type Bookmark = {
  itemId: string; url: string;
  snapshot: Record<string, unknown>;   // the applet's own record of the thing saved
  note: string;                         // "" when there is none
  folderIds: string[];                  // in the order of Folder.position
  revision: number; savedAtMs: number; updatedAtMs: number;
};

type Library = { namespace: Namespace; folders: Folder[]; counts: { all: number; unfiled: number } };
type Page = { bookmarks: Bookmark[]; next: string | null };   // next is the `after` of the following page
```

## Routes

`{ns}` is a namespace id, `{folder}` a folder id and `{item}` an item id. Every route under `/v1/namespaces/{ns}/` except `PUT /v1/namespaces/{ns}` answers `404 NAMESPACE_NOT_FOUND` when the namespace does not exist or another applet owns it. A write to an unowned namespace makes it the caller's.

| Method and path | Body or query | Success | Errors |
| --- | --- | --- | --- |
| `GET /health` | | `200 { "ready": true }` | |
| `GET /v1/namespaces` | | `200 { "namespaces": Namespace[] }`, by id: the caller's and the unowned ones | |
| `PUT /v1/namespaces/{ns}` | `{ "label": string }` | `201 Namespace` when created, owned by the caller; `200 Namespace` when it exists (the label is updated when it differs, and an unowned namespace becomes the caller's) | `400 INVALID_ID`, `400 INVALID_BODY`, `409 NAMESPACE_TAKEN` (another applet owns it), `409 NAMESPACE_LIMIT` |
| `GET /v1/namespaces/{ns}` | | `200 Library`: everything a screen needs to draw the folder rail in one request | `404 NAMESPACE_NOT_FOUND` |
| `DELETE /v1/namespaces/{ns}` | `?revision=<n>` | `204`; the namespace, its folders, bookmarks and memberships are gone | `409 REVISION_CONFLICT` |
| `POST /v1/namespaces/{ns}/folders` | `{ "id", "name", "color"? }` | `201 Folder`, placed last; `200 Folder` when the id exists with the same name | `400 INVALID_NAME`, `409 FOLDER_NAME_TAKEN`, `409 FOLDER_ID_TAKEN` (same id, other name), `409 FOLDER_LIMIT` |
| `PUT /v1/namespaces/{ns}/folders/{folder}` | `{ "name", "color", "revision" }` | `200 Folder` | `404 FOLDER_NOT_FOUND`, `409 REVISION_CONFLICT`, `409 FOLDER_NAME_TAKEN`, `400 INVALID_NAME` |
| `DELETE /v1/namespaces/{ns}/folders/{folder}` | `?revision=<n>` | `204`. Its bookmarks stay and lose only this membership | `404 FOLDER_NOT_FOUND`, `409 REVISION_CONFLICT` |
| `POST /v1/namespaces/{ns}/folder-order` | `{ "folderIds": string[] }`, every folder id of the namespace exactly once | `200 { "folders": Folder[] }` with new positions | `400 INVALID_ORDER` |
| `GET /v1/namespaces/{ns}/bookmarks` | `?folder=<folder id>` or `?folder=unfiled` (omit for all), `?q=`, `?after=`, `?limit=` | `200 Page`, newest `savedAtMs` first, then `itemId` descending | `400 INVALID_QUERY`, `404 FOLDER_NOT_FOUND` |
| `GET /v1/namespaces/{ns}/bookmark-ids` | `?after=<item id>`, `?limit=` (1 to 2 000, default 2 000) | `200 { "itemIds": string[], "next": string or null }`, by item id ascending. The client keeps these in memory to draw the filled bookmark icon | |
| `GET /v1/namespaces/{ns}/bookmarks/{item}` | | `200 Bookmark` | `404 BOOKMARK_NOT_FOUND` |
| `PUT /v1/namespaces/{ns}/bookmarks/{item}` | `{ "url", "snapshot", "searchText", "note"?, "folderIds"?, "savedAtMs"?, "revision": number or null }` | See "Saving" below | `400 INVALID_BODY`, `400 SNAPSHOT_TOO_LARGE`, `404 FOLDER_NOT_FOUND`, `409 REVISION_CONFLICT`, `409 BOOKMARK_LIMIT`, `409 MEMBERSHIP_LIMIT` |
| `PUT /v1/namespaces/{ns}/bookmarks/{item}/folders` | `{ "folderIds": string[], "revision": number }` | `200 Bookmark`; the membership becomes exactly this set | `404 BOOKMARK_NOT_FOUND`, `404 FOLDER_NOT_FOUND`, `409 REVISION_CONFLICT`, `409 MEMBERSHIP_LIMIT` |
| `PUT /v1/namespaces/{ns}/bookmarks/{item}/note` | `{ "note": string, "revision": number }` | `200 Bookmark` | `404 BOOKMARK_NOT_FOUND`, `409 REVISION_CONFLICT`, `400 INVALID_NOTE` |
| `DELETE /v1/namespaces/{ns}/bookmarks/{item}` | `?revision=<n>` | `204` | `404 BOOKMARK_NOT_FOUND`, `409 REVISION_CONFLICT` |
| `POST /v1/namespaces/{ns}/bookmarks/batch` | `{ "itemIds": string[], "addFolderIds"?: string[], "removeFolderIds"?: string[], "remove"?: boolean }` | `200 { "changed": number }`. With `remove: true` the bookmarks are deleted and the folder fields must be absent. Unknown item ids are skipped. One transaction | `400 INVALID_BODY`, `404 FOLDER_NOT_FOUND`, `409 MEMBERSHIP_LIMIT` |

Any other method or path answers `404 NOT_FOUND`. The host also sends `ERASE` (applets cannot) when the user clears or removes an applet; the servelet then deletes every namespace that applet owns (`servelet.OnErase`).

### Saving

`PUT /v1/namespaces/{ns}/bookmarks/{item}` covers three cases through `revision`:

| `revision` | The bookmark | Result |
| --- | --- | --- |
| `null` | does not exist | Created. `201 Bookmark`. `savedAtMs` is the given one (used by Undo to restore the old position) or now. `folderIds` and `note` are applied when given |
| `null` | exists | Nothing changes. `200` with the stored bookmark. This makes a repeated save safe |
| a number | exists with that revision | `url`, `snapshot` and `searchText` are replaced; `note` and `folderIds` are replaced only when present; `savedAtMs` is kept. `200 Bookmark` |
| a number | exists with another revision | `409 REVISION_CONFLICT` |
| a number | does not exist | `404 BOOKMARK_NOT_FOUND` |

### Listing and search

- `after` is the `next` of the previous page: `<savedAtMs>:<itemId>`. Paging is by key (`(saved_at_ms, item_id) < (?, ?)`), never by offset.
- `q` is trimmed and lower-cased, and matches when it is contained in the `searchText`, the `note`, or the name of a folder the bookmark is in. `%`, `_` and `\` in `q` are escaped (`LIKE ? ESCAPE '\'`).
- `folder` and `q` combine.

### The batch route and revisions

`batch` carries no revisions on purpose: it serves a multi-selection, where the user means "do this to these now" and a library has one writer, the phone. It still raises the revision of each bookmark it changes and of the namespace.

## Schema

`PRAGMA foreign_keys = ON` runs in `init` before `servelet.Migrate`. Steps are append-only; a released step is never edited.

| Step | Change |
| --- | --- |
| 1 | Tables `namespaces`, `folders`, `bookmarks`, `memberships` and their indexes, as below |
| 2 | `namespaces.owner TEXT` (the owning applet id; NULL until an applet claims it) and index `namespaces_by_owner` |

```sql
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
```

`search_text` is stored lower-cased by Go (`strings.ToLower`, so non-ASCII letters match too) and cut to 4 096 bytes; `note` is stored as given and matched with SQLite's ASCII case-insensitive `LIKE`. A scan of one namespace is fast enough at the 50 000 row limit; add an FTS table in a later step only if a measured search is slower than 100 ms on a phone.

## Not in this servelet

- Website data, sign-in, network calls, files, background work. The applet reads the website and writes snapshots.
- Chats, AI settings, keys, detection results, export files. Those are the applet's.
- Sub-folders, sharing between people or between applets, sync between devices. The namespace revision is there so a later `changes since` route can be added without a schema rewrite.
