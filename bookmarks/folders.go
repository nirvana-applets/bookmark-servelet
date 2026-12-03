package main

import (
	"database/sql"
	"errors"
	"net/http"
)

const folderColumns = `f.id, f.name, f.color, f.position,
	(SELECT COUNT(*) FROM memberships m WHERE m.namespace_id = f.namespace_id AND m.folder_id = f.id),
	f.revision, f.created_at_ms, f.updated_at_ms`

func scanFolder(row interface{ Scan(...any) error }) (Folder, error) {
	var f Folder
	err := row.Scan(&f.ID, &f.Name, &f.Color, &f.Position, &f.Count, &f.Revision, &f.CreatedAtMs, &f.UpdatedAtMs)
	return f, err
}

func loadFolders(tx *sql.Tx, ns string) ([]Folder, error) {
	rows, err := tx.Query(`SELECT `+folderColumns+` FROM folders f WHERE f.namespace_id = ? ORDER BY f.position`, ns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	folders := []Folder{}
	for rows.Next() {
		f, err := scanFolder(rows)
		if err != nil {
			return nil, err
		}
		folders = append(folders, f)
	}
	return folders, rows.Err()
}

// loadFolder reads one folder, or answers FOLDER_NOT_FOUND.
func loadFolder(tx *sql.Tx, ns, id string) (Folder, error) {
	f, err := scanFolder(tx.QueryRow(`SELECT `+folderColumns+` FROM folders f WHERE f.namespace_id = ? AND f.id = ?`, ns, id))
	if errors.Is(err, sql.ErrNoRows) {
		return f, missing("FOLDER_NOT_FOUND", "No folder "+id)
	}
	return f, err
}

// nameTaken reports whether another folder of the namespace has this name key.
func nameTaken(tx *sql.Tx, ns, key, except string) error {
	var id string
	err := tx.QueryRow(`SELECT id FROM folders WHERE namespace_id = ? AND name_key = ?`, ns, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && id == except) {
		return nil
	}
	if err != nil {
		return err
	}
	return conflict("FOLDER_NAME_TAKEN", "Another folder has this name")
}

func createFolder(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID    string  `json:"id"`
		Name  string  `json:"name"`
		Color *string `json:"color"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	if err := checkID(input.ID, "folder"); err != nil {
		fail(w, err)
		return
	}
	name, key, err := cleanFolderName(input.Name)
	if err != nil {
		fail(w, err)
		return
	}
	color := ""
	if input.Color != nil {
		color = *input.Color
	}
	if err := checkColor(color); err != nil {
		fail(w, err)
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		existing, err := loadFolder(tx, ns, input.ID)
		if err == nil {
			if existing.Name == name || existingKey(existing.Name) == key {
				return http.StatusOK, existing, nil
			}
			return 0, nil, conflict("FOLDER_ID_TAKEN", "This folder id has another name")
		}
		var api *apiError
		if !errors.As(err, &api) {
			return 0, nil, err
		}
		if err := nameTaken(tx, ns, key, ""); err != nil {
			return 0, nil, err
		}
		var count, next int64
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(MAX(position), -1) + 1 FROM folders WHERE namespace_id = ?`, ns).Scan(&count, &next); err != nil {
			return 0, nil, err
		}
		if count >= maxFolders {
			return 0, nil, conflict("FOLDER_LIMIT", "A namespace has at most 200 folders")
		}
		at := now()
		if _, err := tx.Exec(`INSERT INTO folders (namespace_id, id, name, name_key, color, position, revision, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`, ns, input.ID, name, key, color, next, at, at); err != nil {
			return 0, nil, err
		}
		if err := touch(tx, ns, at); err != nil {
			return 0, nil, err
		}
		return http.StatusCreated, Folder{ID: input.ID, Name: name, Color: color, Position: next, Revision: 1, CreatedAtMs: at, UpdatedAtMs: at}, nil
	})
}

func existingKey(name string) string {
	_, key, _ := cleanFolderName(name)
	return key
}

func updateFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("folder")
	var input struct {
		Name     string `json:"name"`
		Color    string `json:"color"`
		Revision *int64 `json:"revision"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	if input.Revision == nil {
		fail(w, invalid("INVALID_BODY", "revision is required"))
		return
	}
	if err := checkID(id, "folder"); err != nil {
		fail(w, err)
		return
	}
	name, key, err := cleanFolderName(input.Name)
	if err != nil {
		fail(w, err)
		return
	}
	if err := checkColor(input.Color); err != nil {
		fail(w, err)
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		f, err := loadFolder(tx, ns, id)
		if err != nil {
			return 0, nil, err
		}
		if f.Revision != *input.Revision {
			return 0, nil, revisionConflict
		}
		if err := nameTaken(tx, ns, key, id); err != nil {
			return 0, nil, err
		}
		at := now()
		if _, err := tx.Exec(`UPDATE folders SET name = ?, name_key = ?, color = ?, revision = revision + 1, updated_at_ms = ?
			WHERE namespace_id = ? AND id = ?`, name, key, input.Color, at, ns, id); err != nil {
			return 0, nil, err
		}
		if err := touch(tx, ns, at); err != nil {
			return 0, nil, err
		}
		f.Name, f.Color, f.Revision, f.UpdatedAtMs = name, input.Color, f.Revision+1, at
		return http.StatusOK, f, nil
	})
}

// deleteFolder removes a folder; its bookmarks stay and lose only this membership.
func deleteFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("folder")
	revision, err := queryRevision(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := checkID(id, "folder"); err != nil {
		fail(w, err)
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		f, err := loadFolder(tx, ns, id)
		if err != nil {
			return 0, nil, err
		}
		if f.Revision != revision {
			return 0, nil, revisionConflict
		}
		if _, err := tx.Exec(`DELETE FROM folders WHERE namespace_id = ? AND id = ?`, ns, id); err != nil {
			return 0, nil, err
		}
		if _, err := tx.Exec(`UPDATE folders SET position = position - 1 WHERE namespace_id = ? AND position > ?`, ns, f.Position); err != nil {
			return 0, nil, err
		}
		if err := touch(tx, ns, now()); err != nil {
			return 0, nil, err
		}
		return http.StatusNoContent, nil, nil
	})
}

// orderFolders sets every folder's position from a permutation of the namespace's folder ids.
func orderFolders(w http.ResponseWriter, r *http.Request) {
	var input struct {
		FolderIDs []string `json:"folderIds"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		current, err := loadFolders(tx, ns)
		if err != nil {
			return 0, nil, err
		}
		known := map[string]bool{}
		for _, f := range current {
			known[f.ID] = true
		}
		if len(input.FolderIDs) != len(current) {
			return 0, nil, invalid("INVALID_ORDER", "Send every folder id exactly once")
		}
		seen := map[string]bool{}
		for _, id := range input.FolderIDs {
			if !known[id] || seen[id] {
				return 0, nil, invalid("INVALID_ORDER", "Send every folder id exactly once")
			}
			seen[id] = true
		}
		at := now()
		for position, id := range input.FolderIDs {
			if _, err := tx.Exec(`UPDATE folders SET position = ?, updated_at_ms = ? WHERE namespace_id = ? AND id = ?`, position, at, ns, id); err != nil {
				return 0, nil, err
			}
		}
		if err := touch(tx, ns, at); err != nil {
			return 0, nil, err
		}
		folders, err := loadFolders(tx, ns)
		return http.StatusOK, map[string]any{"folders": folders}, err
	})
}
