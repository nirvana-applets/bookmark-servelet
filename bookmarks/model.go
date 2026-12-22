package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nirvanacp/moksha/sdk/servelet/go"
)

// Namespace is one library: its folders and bookmarks.
type Namespace struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Revision    int64  `json:"revision"`
	CreatedAtMs int64  `json:"createdAtMs"`
	UpdatedAtMs int64  `json:"updatedAtMs"`
}

// Folder is a named group of bookmarks inside a namespace.
type Folder struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Position    int64  `json:"position"`
	Count       int64  `json:"count"`
	Revision    int64  `json:"revision"`
	CreatedAtMs int64  `json:"createdAtMs"`
	UpdatedAtMs int64  `json:"updatedAtMs"`
}

// Bookmark is one saved item. Snapshot is the applet's own record and is never read here.
type Bookmark struct {
	ItemID      string          `json:"itemId"`
	URL         string          `json:"url"`
	Snapshot    json.RawMessage `json:"snapshot"`
	Note        string          `json:"note"`
	FolderIDs   []string        `json:"folderIds"`
	Revision    int64           `json:"revision"`
	SavedAtMs   int64           `json:"savedAtMs"`
	UpdatedAtMs int64           `json:"updatedAtMs"`
}

// Library is everything a screen needs to draw the folder rail.
type Library struct {
	Namespace Namespace `json:"namespace"`
	Folders   []Folder  `json:"folders"`
	Counts    Counts    `json:"counts"`
}

// Counts are the sizes of the two system views.
type Counts struct {
	All     int64 `json:"all"`
	Unfiled int64 `json:"unfiled"`
}

// Page is one page of bookmarks; Next is the `after` of the following page.
type Page struct {
	Bookmarks []Bookmark `json:"bookmarks"`
	Next      *string    `json:"next"`
}

const (
	maxNamespaces       = 64
	maxFolders          = 200
	maxFoldersPerItem   = 20
	maxBookmarks        = 50000
	maxSnapshotBytes    = 32768
	maxSearchTextBytes  = 4096
	maxURLBytes         = 2048
	maxNoteRunes        = 280
	maxNameRunes        = 80
	maxQueryRunes       = 100
	maxBatch            = 100
	maxPageBytes        = 192 * 1024
	defaultPageLimit    = 30
	maxPageLimit        = 100
	defaultIDsPageLimit = 2000
)

var (
	namespacePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`)
	idPattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
	colors           = map[string]bool{"": true, "blue": true, "green": true, "yellow": true, "orange": true, "red": true, "pink": true, "purple": true, "gray": true}
)

// apiError is an answer other than 500, written with servelet.Fail.
type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.code + ": " + e.message }

func invalid(code, message string) *apiError {
	return &apiError{http.StatusBadRequest, code, message}
}

func missing(code, message string) *apiError {
	return &apiError{http.StatusNotFound, code, message}
}

func conflict(code, message string) *apiError {
	return &apiError{http.StatusConflict, code, message}
}

var revisionConflict = conflict("REVISION_CONFLICT", "The record changed since it was read")

// fail writes an apiError as is, and any other error as 500 without its internal message.
func fail(w http.ResponseWriter, err error) {
	var api *apiError
	if errors.As(err, &api) {
		servelet.Fail(w, api.status, api.code, api.message)
		return
	}
	servelet.Logf("bookmarks: %v", err)
	servelet.Fail(w, http.StatusInternalServerError, "INTERNAL", "The bookmark store failed")
}

// decode reads one JSON object from the body, refusing unknown fields and trailing data.
func decode(r *http.Request, value any) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return invalid("INVALID_BODY", "Expected a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return invalid("INVALID_BODY", "Invalid body: "+err.Error())
	}
	if decoder.More() {
		return invalid("INVALID_BODY", "Unexpected data after the object")
	}
	return nil
}

func now() int64 { return time.Now().UnixMilli() }

// run answers one request inside one transaction. A 204 status writes no body.
func run(w http.ResponseWriter, work func(tx *sql.Tx) (int, any, error)) {
	tx, err := servelet.DB().Begin()
	if err != nil {
		fail(w, err)
		return
	}
	status, value, err := work(tx)
	if err != nil {
		_ = tx.Rollback()
		fail(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, err)
		return
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	servelet.JSON(w, status, value)
}

// withNamespace runs work for an existing namespace named by the path that the caller may use:
// one it owns, or one from before owners were recorded, which a write claims for the caller.
// Another applet's namespace answers as if it did not exist.
func withNamespace(w http.ResponseWriter, r *http.Request, work func(tx *sql.Tx, ns string) (int, any, error)) {
	ns := r.PathValue("ns")
	if err := checkNamespaceID(ns); err != nil {
		fail(w, err)
		return
	}
	caller := servelet.Caller(r)
	run(w, func(tx *sql.Tx) (int, any, error) {
		owner, err := namespaceOwner(tx, ns)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && owner.Valid && owner.String != caller) {
			return 0, nil, missing("NAMESPACE_NOT_FOUND", "No namespace "+ns)
		}
		if err != nil {
			return 0, nil, err
		}
		if !owner.Valid && r.Method != http.MethodGet {
			if err := claim(tx, ns, caller); err != nil {
				return 0, nil, err
			}
		}
		return work(tx, ns)
	})
}

// namespaceOwner reads the applet that owns the namespace; NULL when none does yet.
func namespaceOwner(tx *sql.Tx, ns string) (sql.NullString, error) {
	var owner sql.NullString
	err := tx.QueryRow(`SELECT owner FROM namespaces WHERE id = ?`, ns).Scan(&owner)
	return owner, err
}

// claim makes the caller the owner of a namespace that has none. A request without a caller,
// as from the computer-side runner, claims nothing.
func claim(tx *sql.Tx, ns, caller string) error {
	if caller == "" {
		return nil
	}
	_, err := tx.Exec(`UPDATE namespaces SET owner = ? WHERE id = ? AND owner IS NULL`, caller, ns)
	return err
}

// ownerValue is the owner column for a new namespace: the caller, or NULL without one.
func ownerValue(caller string) any {
	if caller == "" {
		return nil
	}
	return caller
}

// eraseOwner deletes every namespace of one applet and, through the foreign keys, everything in
// them. The host calls it when the user clears or removes that applet.
func eraseOwner(caller string) error {
	tx, err := servelet.DB().Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM namespaces WHERE owner = ?`, caller); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// touch raises the namespace revision; every write calls it once.
func touch(tx *sql.Tx, ns string, at int64) error {
	_, err := tx.Exec(`UPDATE namespaces SET revision = revision + 1, updated_at_ms = ? WHERE id = ?`, at, ns)
	return err
}

func checkNamespaceID(id string) error {
	if !namespacePattern.MatchString(id) {
		return invalid("INVALID_ID", "A namespace id is 1 to 64 of a-z, 0-9, '.', '_', ':' and '-', starting with a letter or digit")
	}
	return nil
}

func checkID(id, what string) error {
	if !idPattern.MatchString(id) {
		return invalid("INVALID_ID", "A "+what+" id is 1 to 64 of A-Z, a-z, 0-9, '.', '_', ':' and '-', starting with a letter or digit")
	}
	return nil
}

func cleanLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if n := utf8.RuneCountInString(label); n < 1 || n > maxNameRunes {
		return "", invalid("INVALID_LABEL", "A label is 1 to 80 characters")
	}
	return label, nil
}

// cleanFolderName collapses white space and returns the name and its unique key.
func cleanFolderName(name string) (string, string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if n := utf8.RuneCountInString(name); n < 1 || n > maxNameRunes {
		return "", "", invalid("INVALID_NAME", "A folder name is 1 to 80 characters")
	}
	return name, strings.ToLower(name), nil
}

func checkColor(color string) error {
	if !colors[color] {
		return invalid("INVALID_COLOR", "Unknown folder colour")
	}
	return nil
}

func checkURL(url string) error {
	if !strings.HasPrefix(url, "https://") || len(url) <= len("https://") || len(url) > maxURLBytes || strings.ContainsAny(url, " \t\r\n") {
		return invalid("INVALID_URL", "A url is an https:// address of at most 2048 bytes")
	}
	return nil
}

func checkSnapshot(snapshot json.RawMessage) error {
	trimmed := bytes.TrimSpace(snapshot)
	if len(trimmed) > maxSnapshotBytes {
		return invalid("SNAPSHOT_TOO_LARGE", "A snapshot is at most 32768 bytes")
	}
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return invalid("INVALID_BODY", "A snapshot is a JSON object")
	}
	return nil
}

func checkNote(note string) error {
	if !utf8.ValidString(note) || utf8.RuneCountInString(note) > maxNoteRunes {
		return invalid("INVALID_NOTE", "A note is at most 280 characters")
	}
	return nil
}

// checkFolderIDs validates a folder set: valid, unique, at most 20, and every folder exists.
func checkFolderIDs(tx *sql.Tx, ns string, ids []string) error {
	if len(ids) > maxFoldersPerItem {
		return conflict("MEMBERSHIP_LIMIT", "A bookmark is in at most 20 folders")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if err := checkID(id, "folder"); err != nil {
			return err
		}
		if seen[id] {
			return invalid("INVALID_BODY", "A folder id appears twice")
		}
		seen[id] = true
		var one int
		err := tx.QueryRow(`SELECT 1 FROM folders WHERE namespace_id = ? AND id = ?`, ns, id).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return missing("FOLDER_NOT_FOUND", "No folder "+id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// queryRevision reads the required `revision` query parameter.
func queryRevision(r *http.Request) (int64, error) {
	value, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil || value < 1 {
		return 0, invalid("INVALID_QUERY", "revision is required and is a positive number")
	}
	return value, nil
}

// queryLimit reads `limit`, with a default and a maximum.
func queryLimit(r *http.Request, fallback, max int) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > max {
		return 0, invalid("INVALID_QUERY", "limit is 1 to "+strconv.Itoa(max))
	}
	return value, nil
}

// likePattern turns text into a LIKE pattern that matches it anywhere, escaping %, _ and \.
func likePattern(text string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(text))
	return "%" + escaped + "%"
}

// cutSearchText lowers the search text and cuts it to 4096 bytes on a character boundary.
func cutSearchText(text string) string {
	text = strings.ToLower(text)
	if len(text) <= maxSearchTextBytes {
		return text
	}
	cut := maxSearchTextBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
