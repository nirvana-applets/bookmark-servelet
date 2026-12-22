package main

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/nirvanacp/moksha/sdk/servelet/go"
)

func scanNamespace(row interface{ Scan(...any) error }) (Namespace, error) {
	var n Namespace
	err := row.Scan(&n.ID, &n.Label, &n.Revision, &n.CreatedAtMs, &n.UpdatedAtMs)
	return n, err
}

const namespaceColumns = `id, label, revision, created_at_ms, updated_at_ms`

// listNamespaces lists the caller's namespaces and those no applet owns yet.
func listNamespaces(w http.ResponseWriter, r *http.Request) {
	caller := servelet.Caller(r)
	run(w, func(tx *sql.Tx) (int, any, error) {
		rows, err := tx.Query(`SELECT `+namespaceColumns+` FROM namespaces WHERE owner IS NULL OR owner = ? ORDER BY id`, caller)
		if err != nil {
			return 0, nil, err
		}
		defer rows.Close()
		namespaces := []Namespace{}
		for rows.Next() {
			n, err := scanNamespace(rows)
			if err != nil {
				return 0, nil, err
			}
			namespaces = append(namespaces, n)
		}
		return http.StatusOK, map[string]any{"namespaces": namespaces}, rows.Err()
	})
}

// putNamespace creates a namespace for the caller, or returns the caller's existing one with its
// label brought up to date. A namespace no applet owns yet becomes the caller's; one another
// applet owns is refused.
func putNamespace(w http.ResponseWriter, r *http.Request) {
	caller := servelet.Caller(r)
	ns := r.PathValue("ns")
	if err := checkNamespaceID(ns); err != nil {
		fail(w, err)
		return
	}
	var input struct {
		Label string `json:"label"`
	}
	if err := decode(r, &input); err != nil {
		fail(w, err)
		return
	}
	label, err := cleanLabel(input.Label)
	if err != nil {
		fail(w, err)
		return
	}
	run(w, func(tx *sql.Tx) (int, any, error) {
		at := now()
		owner, err := namespaceOwner(tx, ns)
		if err == nil && owner.Valid && owner.String != caller {
			return 0, nil, conflict("NAMESPACE_TAKEN", "Another applet uses namespace "+ns)
		}
		existing, err := scanNamespace(tx.QueryRow(`SELECT `+namespaceColumns+` FROM namespaces WHERE id = ?`, ns))
		if err == nil {
			if !owner.Valid {
				if err := claim(tx, ns, caller); err != nil {
					return 0, nil, err
				}
			}
			if existing.Label != label {
				if _, err := tx.Exec(`UPDATE namespaces SET label = ?, revision = revision + 1, updated_at_ms = ? WHERE id = ?`, label, at, ns); err != nil {
					return 0, nil, err
				}
				existing.Label, existing.Revision, existing.UpdatedAtMs = label, existing.Revision+1, at
			}
			return http.StatusOK, existing, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, nil, err
		}
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM namespaces WHERE COALESCE(owner, '') = ?`, caller).Scan(&count); err != nil {
			return 0, nil, err
		}
		if count >= maxNamespaces {
			return 0, nil, conflict("NAMESPACE_LIMIT", "This applet has 64 namespaces already")
		}
		if _, err := tx.Exec(`INSERT INTO namespaces (id, label, revision, created_at_ms, updated_at_ms, owner) VALUES (?, ?, 1, ?, ?, ?)`, ns, label, at, at, ownerValue(caller)); err != nil {
			return 0, nil, err
		}
		return http.StatusCreated, Namespace{ID: ns, Label: label, Revision: 1, CreatedAtMs: at, UpdatedAtMs: at}, nil
	})
}

func getLibrary(w http.ResponseWriter, r *http.Request) {
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		library, err := loadLibrary(tx, ns)
		return http.StatusOK, library, err
	})
}

// loadLibrary reads the namespace, its folders with counts and the two system counts.
func loadLibrary(tx *sql.Tx, ns string) (Library, error) {
	var library Library
	n, err := scanNamespace(tx.QueryRow(`SELECT `+namespaceColumns+` FROM namespaces WHERE id = ?`, ns))
	if err != nil {
		return library, err
	}
	library.Namespace = n
	library.Folders, err = loadFolders(tx, ns)
	if err != nil {
		return library, err
	}
	err = tx.QueryRow(`SELECT
		(SELECT COUNT(*) FROM bookmarks WHERE namespace_id = ?1),
		(SELECT COUNT(*) FROM bookmarks b WHERE b.namespace_id = ?1 AND NOT EXISTS (
			SELECT 1 FROM memberships m WHERE m.namespace_id = b.namespace_id AND m.item_id = b.item_id))`, ns).
		Scan(&library.Counts.All, &library.Counts.Unfiled)
	return library, err
}

// deleteNamespace removes a namespace and, through the foreign keys, everything in it.
func deleteNamespace(w http.ResponseWriter, r *http.Request) {
	revision, err := queryRevision(r)
	if err != nil {
		fail(w, err)
		return
	}
	withNamespace(w, r, func(tx *sql.Tx, ns string) (int, any, error) {
		var current int64
		if err := tx.QueryRow(`SELECT revision FROM namespaces WHERE id = ?`, ns).Scan(&current); err != nil {
			return 0, nil, err
		}
		if current != revision {
			return 0, nil, revisionConflict
		}
		if _, err := tx.Exec(`DELETE FROM namespaces WHERE id = ?`, ns); err != nil {
			return 0, nil, err
		}
		return http.StatusNoContent, nil, nil
	})
}
