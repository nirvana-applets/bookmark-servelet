# Bookmark servelets

This repository is a servelets directory. It holds one servelet, `bookmarks/`: a folder-based bookmark store that any applet can use. Servelet code for anything other than bookmarks belongs in the repository of the applet that needs it, not here.

The routes, record shapes, limits and schema are in [bookmarks/README.md](bookmarks/README.md). Check it with `npx let-servelet check bookmarks`. The build plan was [.specs/plan-bookmarks-servelet.md](.specs/plan-bookmarks-servelet.md).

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
