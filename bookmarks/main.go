package main

import (
	"net/http"

	"github.com/nirvanacp/moksha/sdk/servelet/go"
)

func init() {
	// Foreign keys are off by default and the pragma does nothing inside a migration step.
	if _, err := servelet.DB().Exec("PRAGMA foreign_keys = ON"); err != nil {
		panic(err)
	}
	if err := servelet.Migrate(schemaV1, schemaV2); err != nil {
		panic(err)
	}
	servelet.OnErase(eraseOwner)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		servelet.JSON(w, http.StatusOK, map[string]bool{"ready": true})
	})
	mux.HandleFunc("GET /v1/namespaces", listNamespaces)
	mux.HandleFunc("PUT /v1/namespaces/{ns}", putNamespace)
	mux.HandleFunc("GET /v1/namespaces/{ns}", getLibrary)
	mux.HandleFunc("DELETE /v1/namespaces/{ns}", deleteNamespace)

	mux.HandleFunc("POST /v1/namespaces/{ns}/folders", createFolder)
	mux.HandleFunc("PUT /v1/namespaces/{ns}/folders/{folder}", updateFolder)
	mux.HandleFunc("DELETE /v1/namespaces/{ns}/folders/{folder}", deleteFolder)
	mux.HandleFunc("POST /v1/namespaces/{ns}/folder-order", orderFolders)

	mux.HandleFunc("GET /v1/namespaces/{ns}/bookmarks", listBookmarks)
	mux.HandleFunc("GET /v1/namespaces/{ns}/bookmark-ids", listBookmarkIDs)
	mux.HandleFunc("POST /v1/namespaces/{ns}/bookmarks/batch", batchBookmarks)
	mux.HandleFunc("GET /v1/namespaces/{ns}/bookmarks/{item}", getBookmark)
	mux.HandleFunc("PUT /v1/namespaces/{ns}/bookmarks/{item}", saveBookmark)
	mux.HandleFunc("PUT /v1/namespaces/{ns}/bookmarks/{item}/folders", setBookmarkFolders)
	mux.HandleFunc("PUT /v1/namespaces/{ns}/bookmarks/{item}/note", setBookmarkNote)
	mux.HandleFunc("DELETE /v1/namespaces/{ns}/bookmarks/{item}", deleteBookmark)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		servelet.Fail(w, http.StatusNotFound, "NOT_FOUND", "Unknown endpoint")
	})
	servelet.Serve(mux)
}

// main stays empty: the host calls the handler that init registered.
func main() {}
