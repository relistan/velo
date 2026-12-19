package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

// SweepCaches deletes the cache of every user idle for longer than idleFor
// (SPEC §9.5). Last use is the meta.last_used marker OpenCache and Touch write;
// the sweep probes it read-only, so checking never refreshes it. A cache is
// removed only when it has a readable marker older than the cutoff and inUse
// reports false. Only cache.db and its WAL sidecars are deleted — never
// uploads/ (draft attachments are not cache) and never velo.db.
//
// A directory whose name is not a user hash is skipped, and so is a cache whose
// marker cannot be read: idleness cannot be proven, and the next open rebuilds
// it anyway. It returns the hashes it removed. The ticker that calls this is the
// worker's (011); now comes from the caller, so the mechanism is testable
// without a clock.
func SweepCaches(
	ctx context.Context,
	paths Paths,
	now time.Time,
	idleFor time.Duration,
	inUse func(UserHash) bool,
) ([]UserHash, error) {
	entries, err := os.ReadDir(paths.UsersDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}

		return nil, fmt.Errorf("store: read users dir: %w", err)
	}

	cutoff := now.Add(-idleFor)

	var removed []UserHash

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		hash, err := ParseUserHash(entry.Name())
		if err != nil {
			continue
		}

		if inUse != nil && inUse(hash) {
			continue
		}

		lastUsed, err := cacheLastUsed(ctx, paths.CacheDB(hash))
		if err != nil || !lastUsed.Before(cutoff) {
			// Unreadable or too fresh: leave it.
			continue
		}

		if err := paths.removeCacheFiles(hash); err != nil {
			return removed, err
		}

		removed = append(removed, hash)
	}

	return removed, nil
}

// cacheLastUsed reads a cache's last_used marker through a read-only handle, so
// the probe never writes and never refreshes it. A missing or unreadable marker
// yields an error, so the sweep skips the cache rather than guessing.
func cacheLastUsed(ctx context.Context, path string) (time.Time, error) {
	if _, err := os.Stat(path); err != nil {
		return time.Time{}, fmt.Errorf("store: stat cache: %w", err)
	}

	db, err := sql.Open("sqlite", cacheReadOnlyDSN(path))
	if err != nil {
		return time.Time{}, fmt.Errorf("store: open cache read-only: %w", err)
	}

	defer func() { _ = db.Close() }()

	var value string

	if err := db.QueryRowContext(ctx,
		`SELECT value FROM meta WHERE key = 'last_used'`).Scan(&value); err != nil {
		return time.Time{}, fmt.Errorf("store: read cache last_used: %w", err)
	}

	secs, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: parse cache last_used: %w", err)
	}

	return time.Unix(secs, 0).UTC(), nil
}

// removeUserDir deletes a user's whole directory (cache and uploads). It is a
// no-op when the directory is already gone.
func removeUserDir(paths Paths, h UserHash) error {
	if err := os.RemoveAll(paths.UserDir(h)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: remove user dir: %w", err)
	}

	return nil
}
