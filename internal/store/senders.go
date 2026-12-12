package store

import (
	"context"
	"fmt"
)

// ImageSenders returns the addresses a user always displays images from, in
// ascending order (SPEC §13.3). Addresses are stored as given; normalising
// them belongs to 016/031.
func (v *Velo) ImageSenders(ctx context.Context, userID int64) ([]string, error) {
	rows, err := v.db.QueryContext(ctx,
		`SELECT addr FROM image_senders WHERE user_id = ? ORDER BY addr`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list image senders: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []string

	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return nil, fmt.Errorf("store: scan image sender: %w", err)
		}

		out = append(out, addr)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list image senders: %w", err)
	}

	return out, nil
}

// AddImageSender records that a user always shows images from addr. Adding the
// same address twice is a no-op.
func (v *Velo) AddImageSender(ctx context.Context, userID int64, addr string) error {
	if addr == "" {
		return fmt.Errorf("store: add image sender: empty address")
	}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO image_senders (user_id, addr) VALUES (?, ?)
		ON CONFLICT(user_id, addr) DO NOTHING`, userID, addr); err != nil {
		return fmt.Errorf("store: add image sender: %w", err)
	}

	return nil
}

// RemoveImageSender forgets an address and is not an error when it is absent.
func (v *Velo) RemoveImageSender(ctx context.Context, userID int64, addr string) error {
	if _, err := v.db.ExecContext(ctx,
		`DELETE FROM image_senders WHERE user_id = ? AND addr = ?`, userID, addr); err != nil {
		return fmt.Errorf("store: remove image sender: %w", err)
	}

	return nil
}
