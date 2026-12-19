package store

import (
	"context"
	"fmt"
)

// Role names for special folders (SPEC §8.1). A user may override any role.
const (
	RoleInbox   = "inbox"
	RoleSent    = "sent"
	RoleDrafts  = "drafts"
	RoleTrash   = "trash"
	RoleJunk    = "junk"
	RoleArchive = "archive"
	RoleAll     = "all"
)

// FolderRoles returns a user's role overrides as role → folder name. An empty
// map means the user has stored no overrides (SPEC §8.1).
func (v *Velo) FolderRoles(ctx context.Context, userID int64) (map[string]string, error) {
	rows, err := v.db.QueryContext(ctx,
		`SELECT role, folder_name FROM folder_roles WHERE user_id = ? ORDER BY role`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list folder roles: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make(map[string]string)

	for rows.Next() {
		var role, folder string
		if err := rows.Scan(&role, &folder); err != nil {
			return nil, fmt.Errorf("store: scan folder role: %w", err)
		}

		out[role] = folder
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list folder roles: %w", err)
	}

	return out, nil
}

// SetFolderRole stores one role override for a user, replacing any existing
// mapping for that role.
func (v *Velo) SetFolderRole(ctx context.Context, userID int64, role, folderName string) error {
	if role == "" {
		return fmt.Errorf("store: set folder role: empty role")
	}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO folder_roles (user_id, role, folder_name)
		VALUES (?, ?, ?)
		ON CONFLICT(user_id, role) DO UPDATE SET folder_name = excluded.folder_name`,
		userID, role, folderName); err != nil {
		return fmt.Errorf("store: set folder role: %w", err)
	}

	return nil
}

// DeleteFolderRole removes a user's override for one role, returning it to the
// server's assignment.
func (v *Velo) DeleteFolderRole(ctx context.Context, userID int64, role string) error {
	if _, err := v.db.ExecContext(ctx,
		`DELETE FROM folder_roles WHERE user_id = ? AND role = ?`, userID, role); err != nil {
		return fmt.Errorf("store: delete folder role: %w", err)
	}

	return nil
}
