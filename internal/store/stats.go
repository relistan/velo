package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"
)

// FolderStats is one folder's cache coverage. Total and Unread are the server's
// STATUS counts from the last sync; Cached is what the cache holds.
type FolderStats struct {
	ID       int64
	Name     string
	Role     *string
	Cached   int
	Total    int
	Unread   int
	Complete bool
}

// CacheStats summarises one user's cache.
type CacheStats struct {
	Folders       []FolderStats
	Conversations int
	Contacts      int
	// MailBytes is the server-reported size of the cached messages.
	MailBytes       int64
	Bodies          int
	BodyBytes       int64
	Attachments     int
	AttachmentBytes int64
	// DiskBytes is what cache.db and its WAL occupy.
	DiskBytes int64
	// Oldest and Newest are zero when the cache holds no dated message.
	Oldest time.Time
	Newest time.Time
}

// Stats reads the cache's counters. It is read-only.
func (c *Cache) Stats(ctx context.Context) (CacheStats, error) {
	var (
		out            CacheStats
		oldest, newest sql.NullInt64
	)

	folders, err := c.folderStats(ctx)
	if err != nil {
		return CacheStats{}, err
	}

	out.Folders = folders

	err = c.db.QueryRowContext(ctx, `
		SELECT
			(SELECT count(DISTINCT thread_id) FROM messages),
			(SELECT count(*) FROM addresses),
			(SELECT COALESCE(sum(size), 0) FROM messages),
			(SELECT count(*) FROM bodies WHERE text IS NOT NULL OR mime IS NOT NULL),
			(SELECT COALESCE(sum(COALESCE(length(CAST(text AS BLOB)), 0) + COALESCE(length(mime), 0)), 0) FROM bodies),
			(SELECT count(*) FROM parts WHERE inline = 0),
			(SELECT COALESCE(sum(size), 0) FROM parts WHERE inline = 0),
			(SELECT min(NULLIF(internal_date, 0)) FROM messages),
			(SELECT max(NULLIF(internal_date, 0)) FROM messages)`).
		Scan(&out.Conversations, &out.Contacts, &out.MailBytes, &out.Bodies, &out.BodyBytes,
			&out.Attachments, &out.AttachmentBytes, &oldest, &newest)
	if err != nil {
		return CacheStats{}, fmt.Errorf("store: cache stats: %w", err)
	}

	if oldest.Valid {
		out.Oldest = time.Unix(oldest.Int64, 0).UTC()
	}

	if newest.Valid {
		out.Newest = time.Unix(newest.Int64, 0).UTC()
	}

	path := c.paths.CacheDB(c.hash)

	for _, p := range []string{path, path + "-wal"} {
		info, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return CacheStats{}, fmt.Errorf("store: cache stats: %w", err)
		}

		out.DiskBytes += info.Size()
	}

	return out, nil
}

func (c *Cache) folderStats(ctx context.Context) ([]FolderStats, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT f.id, f.name, f.role, f.total, f.unread, f.oldest_synced_uid,
		       (SELECT count(*) FROM messages m WHERE m.folder_id = f.id)
		FROM folders f ORDER BY f.id`)
	if err != nil {
		return nil, fmt.Errorf("store: folder stats: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []FolderStats

	for rows.Next() {
		var (
			f      FolderStats
			role   sql.NullString
			cursor uint32
		)

		if err := rows.Scan(&f.ID, &f.Name, &role, &f.Total, &f.Unread, &cursor, &f.Cached); err != nil {
			return nil, fmt.Errorf("store: folder stats: %w", err)
		}

		if role.Valid {
			f.Role = &role.String
		}

		// The worker stores zeros when STATUS fails, so a zero total over cached
		// mail is unknown: count what is held and trust only the cursor.
		known := f.Total > 0 || f.Cached == 0
		if !known {
			f.Total = f.Cached
		}

		// A cursor of 1 is a finished backfill; an empty folder never writes one.
		f.Complete = cursor == 1 || (known && f.Cached >= f.Total)

		out = append(out, f)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: folder stats: %w", err)
	}

	return out, nil
}
