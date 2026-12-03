package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

const bookmarkColumns = `item_id, url, snapshot, note, revision, saved_at_ms, updated_at_ms`

func scanBookmark(row interface{ Scan(...any) error }) (Bookmark, error) {
	var b Bookmark
	var snapshot string
	err := row.Scan(&b.ItemID, &b.URL, &snapshot, &b.Note, &b.Revision, &b.SavedAtMs, &b.UpdatedAtMs)
	b.Snapshot = json.RawMessage(snapshot)
	b.FolderIDs = []string{}
	return b, err
}

// loadBookmark reads one bookmark with its folders, or answers BOOKMARK_NOT_FOUND.
func loadBookmark(tx *sql.Tx, ns, item string) (Bookmark, error) {
	b, err := scanBookmark(tx.QueryRow(`SELECT `+bookmarkColumns+` FROM bookmarks WHERE namespace_id = ? AND item_id = ?`, ns, item))
	if errors.Is(err, sql.ErrNoRows) {
		return b, missing("BOOKMARK_NOT_FOUND", "No bookmark "+item)
	}
	if err != nil {
		return b, err
	}
	list := []Bookmark{b}
	if err := fillFolders(tx, ns, list); err != nil {
		return b, err
	}
	return list[0], nil
}

// fillFolders sets folderIds for a set of bookmarks with one query, in folder order.
func fillFolders(tx *sql.Tx, ns string, list []Bookmark) error {
	if len(list) == 0 {
		return nil
	}
	index := map[string]int{}
	args := []any{ns}
	marks := make([]string, len(list))
	for i, b := range list {
		index[b.ItemID] = i
		args = append(args, b.ItemID)
		marks[i] = "?"
	}
	rows, err := tx.Query(`SELECT m.item_id, m.folder_id FROM memberships m
		JOIN folders f ON f.namespace_id = m.namespace_id AND f.id = m.folder_id
		WHERE m.namespace_id = ? AND m.item_id IN (`+strings.Join(marks, ",")+`)
		ORDER BY f.position`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item, folder string
		if err := rows.Scan(&item, &folder); err != nil {
			return err
		}
		i := index[item]
		list[i].FolderIDs = append(list[i].FolderIDs, folder)
	}
	return rows.Err()
}

// setMemberships makes a bookmark's folders exactly this set.
func setMemberships(tx *sql.Tx, ns, item string, folderIDs []string, at int64) error {
	if _, err := tx.Exec(`DELETE FROM memberships WHERE namespace_id = ? AND item_id = ?`, ns, item); err != nil {
		return err
	}
	for _, folder := range folderIDs {
		if _, err := tx.Exec(`INSERT INTO memberships (namespace_id, item_id, folder_id, added_at_ms) VALUES (?, ?, ?, ?)`, ns, item, folder, at); err != nil {
			return err
		}
	}
	return nil
}

func getBookmark(w http.ResponseWriter, r *http.Request) {
	item := r.PathValue("item")
	if err := checkID(item, "item"); err != nil {
		fail(w, err)
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		b, err := loadBookmark(tx, ns, item)
		return http.StatusOK, b, err
	})
}

// saveBookmark creates a bookmark (revision null) or refreshes it (revision given). See the README.
func saveBookmark(w http.ResponseWriter, r *http.Request) {
	item := r.PathValue("item")
	var input struct {
		URL        string          `json:"url"`
		Snapshot   json.RawMessage `json:"snapshot"`
		SearchText string          `json:"searchText"`
		Note       *string         `json:"note"`
		FolderIDs  *[]string       `json:"folderIds"`
		SavedAtMs  *int64          `json:"savedAtMs"`
		Revision   json.RawMessage `json:"revision"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	if err := checkID(item, "item"); err != nil {
		fail(w, err)
		return
	}
	var revision *int64
	switch raw := strings.TrimSpace(string(input.Revision)); raw {
	case "":
		fail(w, invalid("INVALID_BODY", "revision is required: null to create, a number to refresh"))
		return
	case "null":
	default:
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			fail(w, invalid("INVALID_BODY", "revision is null or a number"))
			return
		}
		revision = &value
	}
	if err := checkURL(input.URL); err != nil {
		fail(w, err)
		return
	}
	if err := checkSnapshot(input.Snapshot); err != nil {
		fail(w, err)
		return
	}
	if !utf8.ValidString(input.SearchText) {
		fail(w, invalid("INVALID_BODY", "searchText is not valid UTF-8"))
		return
	}
	if input.Note != nil {
		if err := checkNote(*input.Note); err != nil {
			fail(w, err)
			return
		}
	}
	if input.SavedAtMs != nil && *input.SavedAtMs < 0 {
		fail(w, invalid("INVALID_BODY", "savedAtMs is a time in milliseconds"))
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		if input.FolderIDs != nil {
			if err := checkFolderIDs(tx, ns, *input.FolderIDs); err != nil {
				return 0, nil, err
			}
		}
		existing, err := loadBookmark(tx, ns, item)
		var api *apiError
		exists := err == nil
		if err != nil && !(errors.As(err, &api) && api.code == "BOOKMARK_NOT_FOUND") {
			return 0, nil, err
		}
		at := now()
		switch {
		case revision == nil && exists:
			return http.StatusOK, existing, nil
		case revision == nil:
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM bookmarks WHERE namespace_id = ?`, ns).Scan(&count); err != nil {
				return 0, nil, err
			}
			if count >= maxBookmarks {
				return 0, nil, conflict("BOOKMARK_LIMIT", "A namespace has at most 50000 bookmarks")
			}
			saved := at
			if input.SavedAtMs != nil {
				saved = *input.SavedAtMs
			}
			note := ""
			if input.Note != nil {
				note = *input.Note
			}
			if _, err := tx.Exec(`INSERT INTO bookmarks (namespace_id, item_id, url, snapshot, search_text, note, revision, saved_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`, ns, item, input.URL, string(input.Snapshot), cutSearchText(input.SearchText), note, saved, at); err != nil {
				return 0, nil, err
			}
			if input.FolderIDs != nil {
				if err := setMemberships(tx, ns, item, *input.FolderIDs, at); err != nil {
					return 0, nil, err
				}
			}
			if err := touch(tx, ns, at); err != nil {
				return 0, nil, err
			}
			b, err := loadBookmark(tx, ns, item)
			return http.StatusCreated, b, err
		case !exists:
			return 0, nil, missing("BOOKMARK_NOT_FOUND", "No bookmark "+item)
		case existing.Revision != *revision:
			return 0, nil, revisionConflict
		}
		note := existing.Note
		if input.Note != nil {
			note = *input.Note
		}
		if _, err := tx.Exec(`UPDATE bookmarks SET url = ?, snapshot = ?, search_text = ?, note = ?, revision = revision + 1, updated_at_ms = ?
			WHERE namespace_id = ? AND item_id = ?`, input.URL, string(input.Snapshot), cutSearchText(input.SearchText), note, at, ns, item); err != nil {
			return 0, nil, err
		}
		if input.FolderIDs != nil {
			if err := setMemberships(tx, ns, item, *input.FolderIDs, at); err != nil {
				return 0, nil, err
			}
		}
		if err := touch(tx, ns, at); err != nil {
			return 0, nil, err
		}
		b, err := loadBookmark(tx, ns, item)
		return http.StatusOK, b, err
	})
}

// changeBookmark loads a bookmark, checks its revision, runs change and raises the revisions.
func changeBookmark(w http.ResponseWriter, r *http.Request, revision *int64, change func(tx *sql.Tx, ns, item string, at int64) error) {
	item := r.PathValue("item")
	if err := checkID(item, "item"); err != nil {
		fail(w, err)
		return
	}
	if revision == nil {
		fail(w, invalid("INVALID_BODY", "revision is required"))
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		existing, err := loadBookmark(tx, ns, item)
		if err != nil {
			return 0, nil, err
		}
		if existing.Revision != *revision {
			return 0, nil, revisionConflict
		}
		at := now()
		if err := change(tx, ns, item, at); err != nil {
			return 0, nil, err
		}
		if _, err := tx.Exec(`UPDATE bookmarks SET revision = revision + 1, updated_at_ms = ? WHERE namespace_id = ? AND item_id = ?`, at, ns, item); err != nil {
			return 0, nil, err
		}
		if err := touch(tx, ns, at); err != nil {
			return 0, nil, err
		}
		b, err := loadBookmark(tx, ns, item)
		return http.StatusOK, b, err
	})
}

func setBookmarkFolders(w http.ResponseWriter, r *http.Request) {
	var input struct {
		FolderIDs *[]string `json:"folderIds"`
		Revision  *int64    `json:"revision"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	if input.FolderIDs == nil {
		fail(w, invalid("INVALID_BODY", "folderIds is required"))
		return
	}
	changeBookmark(w, r, input.Revision, func(tx *sql.Tx, ns, item string, at int64) error {
		if err := checkFolderIDs(tx, ns, *input.FolderIDs); err != nil {
			return err
		}
		return setMemberships(tx, ns, item, *input.FolderIDs, at)
	})
}

func setBookmarkNote(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Note     *string `json:"note"`
		Revision *int64  `json:"revision"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	if input.Note == nil {
		fail(w, invalid("INVALID_BODY", "note is required"))
		return
	}
	if err := checkNote(*input.Note); err != nil {
		fail(w, err)
		return
	}
	changeBookmark(w, r, input.Revision, func(tx *sql.Tx, ns, item string, at int64) error {
		_, err := tx.Exec(`UPDATE bookmarks SET note = ? WHERE namespace_id = ? AND item_id = ?`, *input.Note, ns, item)
		return err
	})
}

func deleteBookmark(w http.ResponseWriter, r *http.Request) {
	item := r.PathValue("item")
	revision, err := queryRevision(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := checkID(item, "item"); err != nil {
		fail(w, err)
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		existing, err := loadBookmark(tx, ns, item)
		if err != nil {
			return 0, nil, err
		}
		if existing.Revision != revision {
			return 0, nil, revisionConflict
		}
		if _, err := tx.Exec(`DELETE FROM bookmarks WHERE namespace_id = ? AND item_id = ?`, ns, item); err != nil {
			return 0, nil, err
		}
		if err := touch(tx, ns, now()); err != nil {
			return 0, nil, err
		}
		return http.StatusNoContent, nil, nil
	})
}

// listBookmarks answers one page, newest first, filtered by folder and search text.
func listBookmarks(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, err := queryLimit(r, defaultPageLimit, maxPageLimit)
	if err != nil {
		fail(w, err)
		return
	}
	folder := query.Get("folder")
	if folder != "" && folder != "unfiled" {
		if err := checkID(folder, "folder"); err != nil {
			fail(w, err)
			return
		}
	}
	q := strings.TrimSpace(query.Get("q"))
	if query.Has("q") {
		if n := utf8.RuneCountInString(q); n < 1 || n > maxQueryRunes {
			fail(w, invalid("INVALID_QUERY", "q is 1 to 100 characters"))
			return
		}
	}
	var afterMs int64
	var afterItem string
	if after := query.Get("after"); after != "" {
		ms, item, ok := strings.Cut(after, ":")
		value, err := strconv.ParseInt(ms, 10, 64)
		if !ok || err != nil || checkID(item, "item") != nil {
			fail(w, invalid("INVALID_QUERY", "after is the next value of the previous page"))
			return
		}
		afterMs, afterItem = value, item
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		where := []string{"b.namespace_id = ?"}
		args := []any{ns}
		switch folder {
		case "":
		case "unfiled":
			where = append(where, `NOT EXISTS (SELECT 1 FROM memberships m WHERE m.namespace_id = b.namespace_id AND m.item_id = b.item_id)`)
		default:
			if _, err := loadFolder(tx, ns, folder); err != nil {
				return 0, nil, err
			}
			where = append(where, `EXISTS (SELECT 1 FROM memberships m WHERE m.namespace_id = b.namespace_id AND m.item_id = b.item_id AND m.folder_id = ?)`)
			args = append(args, folder)
		}
		if q != "" {
			pattern := likePattern(q)
			where = append(where, `(b.search_text LIKE ? ESCAPE '\' OR b.note LIKE ? ESCAPE '\' OR EXISTS (
				SELECT 1 FROM memberships m JOIN folders f ON f.namespace_id = m.namespace_id AND f.id = m.folder_id
				WHERE m.namespace_id = b.namespace_id AND m.item_id = b.item_id AND f.name_key LIKE ? ESCAPE '\'))`)
			args = append(args, pattern, pattern, pattern)
		}
		if afterItem != "" {
			where = append(where, `(b.saved_at_ms < ? OR (b.saved_at_ms = ? AND b.item_id < ?))`)
			args = append(args, afterMs, afterMs, afterItem)
		}
		args = append(args, limit+1)
		rows, err := tx.Query(`SELECT `+prefixed(bookmarkColumns, "b.")+` FROM bookmarks b WHERE `+strings.Join(where, " AND ")+`
			ORDER BY b.saved_at_ms DESC, b.item_id DESC LIMIT ?`, args...)
		if err != nil {
			return 0, nil, err
		}
		page := Page{Bookmarks: []Bookmark{}}
		size := 0
		more := false
		for rows.Next() {
			b, err := scanBookmark(rows)
			if err != nil {
				rows.Close()
				return 0, nil, err
			}
			cost := len(b.Snapshot) + len(b.URL) + len(b.Note) + 256
			for _, id := range b.FolderIDs {
				cost += len(id) + 3
			}
			if len(page.Bookmarks) == limit || (len(page.Bookmarks) > 0 && size+cost > maxPageBytes) {
				more = true
				break
			}
			size += cost
			page.Bookmarks = append(page.Bookmarks, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, nil, err
		}
		if more {
			last := page.Bookmarks[len(page.Bookmarks)-1]
			next := strconv.FormatInt(last.SavedAtMs, 10) + ":" + last.ItemID
			page.Next = &next
		}
		return http.StatusOK, page, fillFolders(tx, ns, page.Bookmarks)
	})
}

func prefixed(columns, prefix string) string {
	parts := strings.Split(columns, ", ")
	for i, part := range parts {
		parts[i] = prefix + part
	}
	return strings.Join(parts, ", ")
}

// listBookmarkIDs answers the saved item ids in id order, so a client can mark saved rows.
func listBookmarkIDs(w http.ResponseWriter, r *http.Request) {
	limit, err := queryLimit(r, defaultIDsPageLimit, defaultIDsPageLimit)
	if err != nil {
		fail(w, err)
		return
	}
	after := r.URL.Query().Get("after")
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		rows, err := tx.Query(`SELECT item_id FROM bookmarks WHERE namespace_id = ? AND item_id > ? ORDER BY item_id LIMIT ?`, ns, after, limit+1)
		if err != nil {
			return 0, nil, err
		}
		defer rows.Close()
		ids := []string{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return 0, nil, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return 0, nil, err
		}
		var next *string
		if len(ids) > limit {
			ids = ids[:limit]
			last := ids[limit-1]
			next = &last
		}
		return http.StatusOK, map[string]any{"itemIds": ids, "next": next}, nil
	})
}

// batchBookmarks changes the folders of, or removes, up to 100 bookmarks in one transaction.
func batchBookmarks(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ItemIDs         []string `json:"itemIds"`
		AddFolderIDs    []string `json:"addFolderIds"`
		RemoveFolderIDs []string `json:"removeFolderIds"`
		Remove          bool     `json:"remove"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	if len(input.ItemIDs) < 1 || len(input.ItemIDs) > maxBatch {
		fail(w, invalid("INVALID_BODY", "itemIds holds 1 to 100 ids"))
		return
	}
	folderChange := len(input.AddFolderIDs) > 0 || len(input.RemoveFolderIDs) > 0
	if input.Remove == folderChange {
		fail(w, invalid("INVALID_BODY", "Send remove, or folders to add or remove, not both"))
		return
	}
	for _, id := range input.ItemIDs {
		if err := checkID(id, "item"); err != nil {
			fail(w, err)
			return
		}
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		if err := checkFolderIDs(tx, ns, input.AddFolderIDs); err != nil {
			return 0, nil, err
		}
		if err := checkFolderIDs(tx, ns, input.RemoveFolderIDs); err != nil {
			return 0, nil, err
		}
		at := now()
		changed := 0
		for _, item := range input.ItemIDs {
			if input.Remove {
				result, err := tx.Exec(`DELETE FROM bookmarks WHERE namespace_id = ? AND item_id = ?`, ns, item)
				if err != nil {
					return 0, nil, err
				}
				if n, _ := result.RowsAffected(); n > 0 {
					changed++
				}
				continue
			}
			var one int
			err := tx.QueryRow(`SELECT 1 FROM bookmarks WHERE namespace_id = ? AND item_id = ?`, ns, item).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return 0, nil, err
			}
			touched := false
			for _, folder := range input.AddFolderIDs {
				result, err := tx.Exec(`INSERT OR IGNORE INTO memberships (namespace_id, item_id, folder_id, added_at_ms) VALUES (?, ?, ?, ?)`, ns, item, folder, at)
				if err != nil {
					return 0, nil, err
				}
				if n, _ := result.RowsAffected(); n > 0 {
					touched = true
				}
			}
			for _, folder := range input.RemoveFolderIDs {
				result, err := tx.Exec(`DELETE FROM memberships WHERE namespace_id = ? AND item_id = ? AND folder_id = ?`, ns, item, folder)
				if err != nil {
					return 0, nil, err
				}
				if n, _ := result.RowsAffected(); n > 0 {
					touched = true
				}
			}
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM memberships WHERE namespace_id = ? AND item_id = ?`, ns, item).Scan(&count); err != nil {
				return 0, nil, err
			}
			if count > maxFoldersPerItem {
				return 0, nil, conflict("MEMBERSHIP_LIMIT", "A bookmark is in at most 20 folders")
			}
			if touched {
				changed++
				if _, err := tx.Exec(`UPDATE bookmarks SET revision = revision + 1, updated_at_ms = ? WHERE namespace_id = ? AND item_id = ?`, at, ns, item); err != nil {
					return 0, nil, err
				}
			}
		}
		if changed > 0 {
			if err := touch(tx, ns, at); err != nil {
				return 0, nil, err
			}
		}
		return http.StatusOK, map[string]int{"changed": changed}, nil
	})
}
