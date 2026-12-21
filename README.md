# Bookmark servelets

This repository is a servelets directory. It holds one servelet, `bookmarks/`: a folder-based bookmark store that any applet can use. Servelet code for anything other than bookmarks belongs in the repository of the applet that needs it, not here.

The routes, record shapes, limits and schema are in [bookmarks/README.md](bookmarks/README.md). Check it with `node "$MOKSHA_HOME/packages/cli/bin/moksha.mjs" servelet check bookmarks`. The build plan was [.specs/plan-bookmarks-servelet.md](.specs/plan-bookmarks-servelet.md).

## How an applet uses it

1. Pin a clean checkout of this repository in the consuming build. Set MOKSHA_HOME to the matching local platform checkout. Run the check above from this repository.
2. Declare the services capability and a service ID such as `library` in moksha.json. Package the checked bookmarks/dist/servelet.wasm as `moksha-services/library.wasm` in the Android assets. Write its SHA-256 digest to `moksha-services/library.wasm.sha256` as 64 lowercase hexadecimal characters without a newline. Verify both packaged files.
3. Pick a namespace for the library and send requests under `/v1/namespaces/<namespace>/` using the service's `request` operation.

Each native installation owns a local SQLite database for the applet and service ID. Standalone and Lite have separate bookmarks, even when both bundle the same code. The optional Runtime does not synchronize these stores. Clearing an app's data or uninstalling it removes its local library.

The host supplies the caller ID. Inside a database, a namespace owned by another caller returns `404 NAMESPACE_NOT_FOUND` on reads and `409 NAMESPACE_TAKEN` on creation. Append migrations in schema.go. Check existing data before shipping an upgrade because older code may reject the migrated schema.

## Namespaces

A namespace is one library: its folders, its bookmarks and nothing else. Nothing crosses a namespace: a folder id, an item id and a folder name are unique only inside their namespace.

| Applet | Namespace id | Label |
| --- | --- | --- |
| X | `x:<handle in lower case>`, for example `x:hacklet` | `X (@Hacklet)` |
| Hacker News | `hn` | `Hacker News` |
| A later applet | Its own prefix, for example `reddit` or `reddit:<user>` | Its name |

To add an applet: choose a prefix nobody uses, add a row above, and call `PUT /v1/namespaces/<id>` once before the first request. A prefix another applet already owns answers `409 NAMESPACE_TAKEN`. No servelet change is needed, because the servelet never reads a snapshot.
