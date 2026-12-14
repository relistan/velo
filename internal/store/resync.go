package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// This file is step 3 of the §9.3 sync pass (022): the cache side of an
// already-known message's flag/keyword resync and of an expunge. Both writes are
// scoped to explicit message rows, so they never disturb the folder a pass is
// staging for re-ingest. The expunge path mirrors DropFolderMessages and
// DeleteFolder (dropFolderRows), reconciling thread counts and address counters
// from the surviving rows rather than silently deleting (P1).

// dropIDChunk bounds an IN (…) batch. SQLite's default bound-variable limit is
// 999, so a chunk of 500 leaves headroom while still letting a large expunge
// (another client emptying a folder) complete in one transaction.
const dropIDChunk = 500

// MessageFlags is one message's fetched flag state for a step-3 resync: the row
// to update, the merged system+keyword flag set the wrapper fetched, and the
// message's MODSEQ (so the next CHANGEDSINCE is incremental, not cumulative).
type MessageFlags struct {
	ID     int64
	Flags  []string
	ModSeq uint64
}

// ApplyMessageFlags replaces each row's flags, keywords and MODSEQ in one
// transaction. The merged flag list is split into system (\-prefixed) and
// keyword columns exactly as SetRowFlags does. Missing rows are skipped; an
// empty update list is a no-op (no transaction).
func (c *Cache) ApplyMessageFlags(ctx context.Context, updates []MessageFlags) error {
	if len(updates) == 0 {
		return nil
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin apply flags: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	st, err := c.txStmt(ctx, tx, sqlApplyMessageFlags)
	if err != nil {
		return fmt.Errorf("store: apply flags: %w", err)
	}

	for _, u := range updates {
		var system, keyword []string

		for _, f := range u.Flags {
			if strings.HasPrefix(f, `\`) {
				system = append(system, f)
			} else {
				keyword = append(keyword, f)
			}
		}

		encodedSystem, err := json.Marshal(system)
		if err != nil {
			return fmt.Errorf("store: encode flags: %w", err)
		}

		encodedKeywords, err := json.Marshal(keyword)
		if err != nil {
			return fmt.Errorf("store: encode keywords: %w", err)
		}

		if _, err := st.ExecContext(ctx,
			string(encodedSystem), string(encodedKeywords), u.ModSeq, u.ID); err != nil {
			return fmt.Errorf("store: apply flags to %d: %w", u.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit apply flags: %w", err)
	}

	return nil
}

// DropMessages removes an explicit set of message rows (an expunge found by
// resync) and reconciles the thread counts and address counters the removed
// copies had earned, exactly as DropFolderMessages does for a whole folder. A
// bare DeleteMessages is wrong here: it would leave thread counts and address
// counters stale (P1).
//
// The id set is chunked so a large expunge cannot exceed SQLite's bound-variable
// limit, but all chunks run in one transaction: the dropped-address
// contributions and thread ids are gathered *before* any delete, then the rows
// are deleted, the affected threads recomputed, and the address counters
// reconciled once. Missing ids are harmless.
func (c *Cache) DropMessages(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin drop messages: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	dropped, err := c.droppedAddressContributionByIDs(ctx, tx, ids)
	if err != nil {
		return err
	}

	// Record each dropped Message-ID's address direction *before* the rows vanish,
	// so the post-delete direction (from the surviving copies) can be diffed.
	before := make(map[string]direction, len(dropped))

	for _, item := range dropped {
		recv, sent, err := c.addressDirection(ctx, tx, item.MessageID)
		if err != nil {
			return err
		}

		before[item.MessageID] = direction{recv: recv, sent: sent}
	}

	threadIDs, err := c.droppedThreadIDsByIDs(ctx, tx, ids)
	if err != nil {
		return err
	}

	for _, chunk := range chunkIDs(ids) {
		query, args := inQueryArgs(sqlDeleteMessagesByIDs, chunk)

		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("store: drop messages: %w", err)
		}
	}

	for _, id := range threadIDs {
		if err := c.recomputeThread(ctx, tx, id); err != nil {
			return err
		}
	}

	if err := c.reconcileAddresses(ctx, tx, dropped, before); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit drop messages: %w", err)
	}

	return nil
}

// droppedAddressContributionByIDs lists the distinct non-empty Message-IDs the
// given rows carry, with their From/To/Cc address lists, before they are deleted.
// It is droppedAddressContribution for an explicit id set, in chunks.
func (c *Cache) droppedAddressContributionByIDs(ctx context.Context, tx *sql.Tx, ids []int64) ([]droppedAddress, error) {
	seen := make(map[string]struct{})

	var out []droppedAddress

	for _, chunk := range chunkIDs(ids) {
		query, args := inQueryArgs(sqlDroppedAddressesByIDs, chunk)

		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("store: list dropped addresses: %w", err)
		}

		for rows.Next() {
			var (
				id       string
				fromName string
				fromAddr string
				toJSON   sql.NullString
				ccJSON   sql.NullString
				to, cc   []Address
			)

			if err := rows.Scan(&id, &fromName, &fromAddr, &toJSON, &ccJSON); err != nil {
				_ = rows.Close()

				return nil, fmt.Errorf("store: scan dropped address: %w", err)
			}

			if _, dup := seen[id]; dup {
				continue
			}

			seen[id] = struct{}{}

			to, err = unmarshalAddresses(toJSON)
			if err != nil {
				_ = rows.Close()

				return nil, err
			}

			cc, err = unmarshalAddresses(ccJSON)
			if err != nil {
				_ = rows.Close()

				return nil, err
			}

			item := droppedAddress{MessageID: id, To: to, Cc: cc}
			if fromAddr != "" {
				item.From = []Address{{Name: fromName, Addr: fromAddr}}
			}

			out = append(out, item)
		}

		err = rows.Err()
		_ = rows.Close()

		if err != nil {
			return nil, fmt.Errorf("store: dropped addresses rows: %w", err)
		}
	}

	return out, nil
}

// droppedThreadIDsByIDs lists the distinct thread ids the given rows point at,
// so their counts can be recomputed after the rows are removed.
func (c *Cache) droppedThreadIDsByIDs(ctx context.Context, tx *sql.Tx, ids []int64) ([]int64, error) {
	seen := make(map[int64]struct{})

	var out []int64

	for _, chunk := range chunkIDs(ids) {
		query, args := inQueryArgs(sqlDroppedThreadsByIDs, chunk)

		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("store: list dropped threads: %w", err)
		}

		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()

				return nil, fmt.Errorf("store: scan dropped thread: %w", err)
			}

			if _, dup := seen[id]; dup {
				continue
			}

			seen[id] = struct{}{}

			out = append(out, id)
		}

		err = rows.Err()
		_ = rows.Close()

		if err != nil {
			return nil, fmt.Errorf("store: dropped threads rows: %w", err)
		}
	}

	return out, nil
}

// chunkIDs splits ids into batches of at most dropIDChunk.
func chunkIDs(ids []int64) [][]int64 {
	var out [][]int64

	for len(ids) > dropIDChunk {
		out = append(out, ids[:dropIDChunk])
		ids = ids[dropIDChunk:]
	}

	if len(ids) > 0 {
		out = append(out, ids)
	}

	return out
}

// inQueryArgs expands an SQL template's single %s placeholder into an IN (?,…)
// list for ids and returns the statement text and its positional arguments.
func inQueryArgs(template string, ids []int64) (string, []any) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))

	for i, id := range ids {
		args[i] = id
	}

	return fmt.Sprintf(template, placeholders), args
}

// The step-3 resync statements. The id-set ones carry one %s to be expanded into
// an IN (…) batch per call: expunges are rare and the id count varies, so they
// are executed directly rather than through the prepared-statement cache, which
// would otherwise hold a statement per distinct id count forever (cache.go).
const (
	sqlApplyMessageFlags = `UPDATE messages SET flags = ?, keywords = ?, modseq = ? WHERE id = ?`

	sqlDroppedAddressesByIDs = `
		SELECT message_id, from_name, from_addr, to_json, cc_json
		FROM messages WHERE id IN (%s) AND message_id <> ''`

	sqlDroppedThreadsByIDs = `SELECT DISTINCT thread_id FROM messages WHERE id IN (%s) AND thread_id IS NOT NULL`

	sqlDeleteMessagesByIDs = `DELETE FROM messages WHERE id IN (%s)`
)
