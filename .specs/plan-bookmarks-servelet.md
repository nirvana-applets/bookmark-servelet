# Plan: the shared bookmarks servelet

Problem ID: shared-bookmarks-and-ai
Problem: One folder-based bookmark store for every applet, and an X applet built around it
Spirit animal: 🦫 Beaver

The contract is [../README.md](../README.md). This file is the order of work. The applets that use the servelet have their own plans: X in `xlet/.specs/plan-shared-bookmarks-and-ai.md` and Hacker News in `hacker-news/.specs/plan-shared-bookmarks.md`. Build this servelet first; both applet plans start from it.

## Before you start

- Read, in this order: `runtime/AGENTS.md`, `let/factory/servelets/AGENTS.md`, then the guides `principles.md`, `data.md`, `go.md`, `contract.md` and `verification.md` in `let/factory/servelets/guides/`. Where this plan and a guide disagree about a tool or a library call, the guide is right; where they disagree about a route or a table, this plan and the README are right.
- This repository is cloned at `applets/servelets` in the workspace, so that the applets beside it find it as their nearest ancestor `servelets/` directory. It was empty when cloned; the branch is `feat/shared-bookmarks-and-ai` and its first commit holds these two documents. Commit locally. Never push.
- Do not write test files. `checks.json` is the servelet's check and is required.
- Do not change the Let packages or the Go library. If a call this plan names does not exist, stop and report it.

## Decided

| Question | Decision |
| --- | --- |
| Servelet id and directory | `bookmarks`, in `bookmarks/` at the repository root |
| Service id the applets use | `library` (not `bookmarks`: each applet already has a database under the service id `bookmarks` with its own migrations applied, and the new servelet needs an empty one) |
| Old data | Not imported. The user chose to start fresh |
| Framework | Go standard library router, `--framework default` |
| Answer shape | The resource itself; errors through `servelet.Fail` |
| Search | `LIKE` over lower-cased text. No FTS until a measurement asks for it |

## Steps

Each step ends with the command to run and what it must print. Run commands from `applets/servelets` unless a step says otherwise.

1. **Create the servelet.**
   - Run `npx --prefix ../xlet let-servelet create bookmarks --id bookmarks --name "Bookmarks"`. If `let-servelet` is not found through `xlet`'s `node_modules`, run it from `let/packages/servelet-tools` as that package's README says.
   - Result: `bookmarks/servelet.json` (`"id": "bookmarks"`, `"healthPath": "/health"`), `go.mod`, `main.go`, `.gitignore` with `dist/`.
   - Check: `npx --prefix ../xlet let-servelet check bookmarks` builds and the health request passes.
   - Commit: `feat/(bookmarks): create the servelet`.

2. **Schema.** In `bookmarks/schema.go`, one constant `schemaV1` with the SQL of the README's schema section, verbatim. In `main.go`'s `init`: open `servelet.DB()`, run `PRAGMA foreign_keys = ON`, then `servelet.Migrate(schemaV1)`, then `servelet.Serve(mux)`. `main` stays empty.
   - Check: `let-servelet check bookmarks` still passes.

3. **Model and validation**, `bookmarks/model.go`.
   - The Go structs for `Namespace`, `Folder`, `Bookmark`, `Library`, `Page` with the JSON field names of the README. `snapshot` is `json.RawMessage`. `folderIds` encodes as `[]`, never `null`.
   - One `apiError{status int, code, message string}` type and a `fail(w, err)` helper that calls `servelet.Fail` for an `apiError` and answers `500 INTERNAL` for anything else, without the internal message.
   - Validators, each returning an `apiError`: `namespaceID`, `folderID`, `itemID` (the three regular expressions, compiled once), `label`, `folderName` (returns the cleaned name and its key), `color`, `httpsURL`, `snapshot` (must decode to a JSON object, at most 32 768 bytes), `searchText`, `note`, `query`, `limit`.
   - `decode(r, &v)`: reads the body through `json.Decoder` with `DisallowUnknownFields`, refuses trailing data, answers `400 INVALID_BODY`.
   - A nullable revision: `Revision *int64` in the save body, so `null` and a number differ. A missing `revision` field in a body that requires one is `400 INVALID_BODY`.

4. **Namespaces**, `bookmarks/namespaces.go`: `GET /v1/namespaces`, `PUT /v1/namespaces/{ns}`, `GET /v1/namespaces/{ns}`, `DELETE /v1/namespaces/{ns}`.
   - Register routes on an `http.ServeMux` with method patterns (`mux.HandleFunc("GET /v1/namespaces/{ns}", ...)`), and read `r.PathValue("ns")`. Add a final `mux.HandleFunc("/", ...)` that answers `404 NOT_FOUND`.
   - A helper `withNamespace(w, r, func(tx *sql.Tx, ns string) error)`: validates the id, begins a transaction, answers `404 NAMESPACE_NOT_FOUND` when the row is missing, runs the function, commits. Every later route uses it.
   - A helper `touch(tx, ns, now)`: `UPDATE namespaces SET revision = revision + 1, updated_at_ms = ? WHERE id = ?`. Every write calls it once.
   - `GET /v1/namespaces/{ns}` runs three queries in one transaction: the namespace; the folders with `count` (`LEFT JOIN memberships ... GROUP BY`), ordered by `position`; and the two counts (`all` = rows in `bookmarks`; `unfiled` = bookmarks with no row in `memberships`).
   - Check: add to `checks.json` (format: `let/factory/servelets/guides/verification.md`) a `PUT` that answers 201, the same `PUT` again answering 200, a bad id answering 400, `GET` of a missing namespace answering 404, and a `GET` of the created one answering 200.

5. **Folders**, `bookmarks/folders.go`: create, rename and recolour, delete, order.
   - Create: position is `COALESCE(MAX(position), -1) + 1`. Same id and same name key answers 200 with the stored folder. Same id and another name is `409 FOLDER_ID_TAKEN`. The unique index failure on `name_key` maps to `409 FOLDER_NAME_TAKEN`; check for the name first, so the error does not depend on the driver's message.
   - Update and delete: compare `revision` inside the transaction; a mismatch is `409 REVISION_CONFLICT`. Update raises the folder's revision. Delete then renumbers the positions of the folders after it.
   - Order: the body must be a permutation of the namespace's folder ids, else `400 INVALID_ORDER`. Write `position = index` for each.
   - Check: add checks for 201, the 200 repeat, `FOLDER_NAME_TAKEN` with another case of the same name, a stale revision answering 409, delete answering 204, and an order with a missing id answering 400.

6. **Bookmarks**, `bookmarks/bookmarks.go`: save, get, list, ids, folders, note, delete.
   - Save follows the README's "Saving" table exactly. Verify every `folderIds` entry exists in this namespace (else `404 FOLDER_NOT_FOUND`) before writing. Setting folders deletes the bookmark's memberships and inserts the new set.
   - A helper `loadBookmarks(tx, ns, rows)` fills `folderIds` for a set of bookmarks with one extra query (`WHERE item_id IN (...)` joined to `folders` for the order), not one query per bookmark.
   - List: build the `WHERE` from the namespace, the optional folder (`EXISTS` on `memberships`, or `NOT EXISTS` for `unfiled`), the optional `q` and the optional cursor. Fetch `limit + 1` rows to know whether there is a next page. Stop early and set `next` when the encoded page would pass 192 KiB.
   - Ids: `SELECT item_id ... WHERE item_id > ? ORDER BY item_id LIMIT ?`.
   - Check: add checks for 201 on first save, 200 on the repeat with `revision: null`, a refresh with the right revision, 409 with a stale one, a snapshot that is not an object answering 400, list with `folder=unfiled`, list with `q`, a bad `after` answering 400, note longer than 280 answering 400, and delete answering 204 then 404.

7. **Batch**, in `bookmarks/bookmarks.go`: `POST .../bookmarks/batch` as the README says, in one transaction. `remove: true` together with a folder field is `400 INVALID_BODY`. Count a bookmark as changed only when a row was inserted or deleted for it.
   - Check: add checks for add, remove from folder, remove, and the invalid combination.

8. **Size and speed.**
   - `let-servelet check bookmarks` prints the module size; it should be near 6 MB with the standard router. If it is far above, look for an import that pulled in `net/http` clients or `reflect`-heavy packages.
   - Add a temporary loop to `checks.json` only if the tool supports one; otherwise measure on the emulator through the applet (the X plan's verification step): list the first page of a namespace holding 2 000 bookmarks and read the request time from the applet's debug log. Target: under 100 ms.

9. **Records.** Move the route table, record shapes and schema table from the repository README into `bookmarks/README.md`, leave the repository README with "How an applet uses it", "Namespaces" and a link, and make sure both match the code.
   - Commit: `feat/(bookmarks): folders, bookmarks and namespaces`. Record the commit's full sha (`git rev-parse HEAD`); the applet plans put it in their CI workflows once the repository is pushed.

## Done when

- `let-servelet check bookmarks` passes with every route in `checks.json` covered for its success and for each error code the README lists.
- A second namespace created in the checks never shows the first one's folders or bookmarks.
- Deleting a folder leaves its bookmarks in place; they appear under `folder=unfiled` when it was their only folder.
- The README route table matches the code.

## Open for the developer

1. **The repository is private and empty.** The applets' CI checks out `servelets-repository` from another repository. A private repository needs either public visibility or a token the reusable `nirvanacp/let` workflows accept; the workflow inputs read so far show no token input. Until that is settled, the applets build and verify locally and their workflow lines stay commented with a note.
2. **Default branch.** The first commit here is on `feat/shared-bookmarks-and-ai`. The other repositories use `develop`; create it from this branch when you push.
