# Bookmark servelets

This repository is a servelets directory. It holds one servelet, `bookmarks/`: a folder-based bookmark store that any applet can use. Servelet code for anything other than bookmarks belongs in the repository of the applet that needs it, not here.

The routes, record shapes, limits and schema are in [bookmarks/README.md](bookmarks/README.md). Check it with `node "$MOKSHA_HOME/packages/cli/bin/moksha.mjs" servelet check bookmarks`. The build plan was [.specs/plan-bookmarks-servelet.md](.specs/plan-bookmarks-servelet.md).

## How an applet uses it

1. Check this repository out as the applet's servelets directory. The tools look in one directory only: the one `--servelets` or `HACKLET_SERVELETS_DIR` names, otherwise the nearest ancestor directory named `servelets/`. An applet that uses this servelet therefore has no `servelets/` directory of its own.
2. Point the applet's service config at it:

   ```json
   { "serviceId": "library", "runtime": "local", "servelet": "bookmarks" }
   ```

3. Pick one **namespace** id for the applet and send every request under `/v1/namespaces/<namespace>/`.
4. In CI, pass `servelets-repository: nirvana-applets/bookmark-servelet`, `servelets-ref: <full commit sha>` and `go-version: <exact version>` to the `applet-check` and `applet-release` workflows.

Applets on a phone that bundle this servelet share one database per servelet id, and applets that bundle the same build also share one running copy. The host admits an applet to that database only if it is already a member or its module is byte-identical (same sha256) to a member's; members may then update to newer builds. Any other applet that declares the id `bookmarks` gets a private database of its own. The host sends each request with the id of the applet that made it, which an applet cannot set, and the servelet records that applet as the **owner** of each namespace it creates. An applet sees and changes only its own namespaces: another applet's namespace answers `404 NAMESPACE_NOT_FOUND`, and `PUT` of its id answers `409 NAMESPACE_TAKEN`. A namespace created before owners were recorded belongs to nobody until the first applet that writes to it claims it. Clearing or removing an applet deletes only the namespaces it owns; the applet also leaves the members list, and the database itself goes when no member is left.

A newer build opens the same database, and its schema migrations bring the database up to date. An older build cannot open a database a newer one has migrated, so when one applet updates to a build with a new schema step, the applets still on an older build get `ServiceFailure` from it until they update too. Ship the same commit (`servelets-ref`) in every applet that uses it, and add schema steps only by appending, as `schema.go` says.

## Namespaces

A namespace is one library: its folders, its bookmarks and nothing else. Nothing crosses a namespace: a folder id, an item id and a folder name are unique only inside their namespace.

| Applet | Namespace id | Label |
| --- | --- | --- |
| X | `x:<handle in lower case>`, for example `x:hacklet` | `X (@Hacklet)` |
| Hacker News | `hn` | `Hacker News` |
| A later applet | Its own prefix, for example `reddit` or `reddit:<user>` | Its name |

To add an applet: choose a prefix nobody uses, add a row above, and call `PUT /v1/namespaces/<id>` once before the first request. A prefix another applet already owns answers `409 NAMESPACE_TAKEN`. No servelet change is needed, because the servelet never reads a snapshot.
