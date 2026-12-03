# Bookmark servelets

This repository is a servelets directory. It holds one servelet, `bookmarks/`: a folder-based bookmark store that any applet can use. Servelet code for anything other than bookmarks belongs in the repository of the applet that needs it, not here.

Status: **designed, not built.** This file is the contract. [.specs/plan-bookmarks-servelet.md](.specs/plan-bookmarks-servelet.md) holds the build steps. When the servelet is built, keep this file current with every change and move the route table and schema table into `bookmarks/README.md` as the servelet rules ask, leaving a link here.

## How an applet uses it

1. Check this repository out as the applet's servelets directory. The tools look in one directory only: the one `--servelets` or `LET_SERVELETS_DIR` names, otherwise the nearest ancestor directory named `servelets/`. An applet that uses this servelet therefore has no `servelets/` directory of its own.
2. Point the applet's service config at it:

   ```json
   { "serviceId": "library", "runtime": "local", "servelet": "bookmarks" }
   ```

3. Pick one **namespace** id for the applet and send every request under `/v1/namespaces/<namespace>/`.
4. In CI, pass `servelets-repository: nirvana-applets/bookmark-servelet`, `servelets-ref: <full commit sha>` and `go-version: <exact version>` to the `applet-check` and `applet-release` workflows.

A local servelet's database belongs to the applet that installed it (one file per applet and service id). Two applets on one phone therefore do not see each other's bookmarks today. The namespace is still part of every path, so that one codebase serves every applet, one applet can hold several libraries (X keeps one per signed-in account), and the same contract can later run as one remote service that holds every applet's data side by side.

## Namespaces

A namespace is one library: its folders, its bookmarks and nothing else. Nothing crosses a namespace: a folder id, an item id and a folder name are unique only inside their namespace.

| Applet | Namespace id | Label |
| --- | --- | --- |
| X | `x:<handle in lower case>`, for example `x:genesis` | `X (@Genesis)` |
| Hacker News | `hn` | `Hacker News` |
| A later applet | Its own prefix, for example `reddit` or `reddit:<user>` | Its name |

To add an applet: choose a prefix nobody uses, add a row above, and call `PUT /v1/namespaces/<id>` once before the first request. No servelet change is needed, because the servelet never reads a snapshot.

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
| Namespaces | 64 |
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

`{ns}` is a namespace id, `{folder}` a folder id and `{item}` an item id. Every route under `/v1/namespaces/{ns}/` except `PUT /v1/namespaces/{ns}` answers `404 NAMESPACE_NOT_FOUND` when the namespace does not exist.

| Method and path | Body or query | Success | Errors |
| --- | --- | --- | --- |
| `GET /health` | | `200 { "ready": true }` | |
| `GET /v1/namespaces` | | `200 { "namespaces": Namespace[] }`, by id | |
| `PUT /v1/namespaces/{ns}` | `{ "label": string }` | `201 Namespace` when created; `200 Namespace` when it exists (the label is updated when it differs) | `400 INVALID_ID`, `400 INVALID_BODY`, `409 NAMESPACE_LIMIT` |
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

Any other method or path answers `404 NOT_FOUND`.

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
- `q` is trimmed and lower-cased, and matches when it is contained in the lower-cased `searchText`, the lower-cased `note`, or the name of a folder the bookmark is in. `%`, `_` and `\` in `q` are escaped (`LIKE ? ESCAPE '\'`).
- `folder` and `q` combine.

### The batch route and revisions

`batch` carries no revisions on purpose: it serves a multi-selection, where the user means "do this to these now" and a library has one writer, the phone. It still raises the revision of each bookmark it changes and of the namespace.

## Schema

`PRAGMA foreign_keys = ON` runs in `init` before `servelet.Migrate`. Steps are append-only; a released step is never edited.

| Step | Change |
| --- | --- |
| 1 | Tables `namespaces`, `folders`, `bookmarks`, `memberships` and their indexes, as below |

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

`search_text` and `note` are stored as given; search lower-cases both sides (`lower(search_text) LIKE ?`). A scan of one namespace is fast enough at the 50 000 row limit; add an FTS table in a later step only if a measured search is slower than 100 ms on a phone.

## Not in this servelet

- Website data, sign-in, network calls, files, background work. The applet reads the website and writes snapshots.
- Chats, AI settings, keys, detection results, export files. Those are the applet's.
- Sub-folders, sharing between people, sync between devices. The namespace revision is there so a later `changes since` route can be added without a schema rewrite.
