package store

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// This file is the draft-upload store (024, SPEC §12.1, §9.1). A compose
// attachment is uploaded once to the user's uploads/ directory and referenced by
// id in the compose state; a later full save embeds it in the server-side draft.
// Bytes and a small JSON metadata sidecar sit side by side, both named from the
// validated id, so an upload id can never form a path (P4). The clock is never
// read here: mtimes are the filesystem's, and the sweep's cutoff comes from the
// caller (TESTING §4.5).
//
// Save/sweep race: a save touches each upload it references *before* reading it
// (see the worker's resolveDraftUploads), so the sweep sees it as fresh; the
// window is only the stat-to-read pair, and its worst case is a failed save the
// SPA retries, never a lost draft. The deliberate trade is that an autosave that
// will omit its attachments still refreshes their mtime, so a draft the user
// never fully saves can keep its uploads alive while the window autosaves
// (024 review note 4; the honest reading of "no draft uses them").

// uploadMetaExt is the metadata sidecar's suffix: "<id>.json" beside "<id>".
const uploadMetaExt = ".json"

// Upload is one uploaded attachment: its id, the sender's filename, its content
// type and the byte length.
type Upload struct {
	ID   string
	Name string
	Type string
	Size int64
}

// ErrUploadNotFound reports an upload id with no bytes on disk.
var ErrUploadNotFound = errors.New("store: upload not found")

// ErrUploadID reports an id that is not the hex shape uploads mint.
var ErrUploadID = errors.New("store: invalid upload id")

// ParseUploadID validates an upload id: lowercase hex, at least 16 and at most
// 64 characters, even length. Anything else — including path-traversal and
// separator shapes — is refused before it can name a file.
func ParseUploadID(id string) (string, error) {
	if len(id) < 16 || len(id) > 64 || len(id)%2 != 0 {
		return "", fmt.Errorf("%w: got %d characters", ErrUploadID, len(id))
	}

	if strings.ToLower(id) != id {
		return "", fmt.Errorf("%w: must be lowercase hex", ErrUploadID)
	}

	if _, err := hex.DecodeString(id); err != nil {
		return "", fmt.Errorf("%w: not hexadecimal", ErrUploadID)
	}

	return id, nil
}

// UploadPath returns an upload's byte path. It refuses a bad id, so a caller
// that skips ParseUploadID still cannot escape uploads/.
func (p Paths) UploadPath(h UserHash, id string) (string, error) {
	valid, err := ParseUploadID(id)
	if err != nil {
		return "", err
	}

	return filepath.Join(p.UploadsDir(h), valid), nil
}

// SaveUpload writes an upload's bytes and its metadata sidecar. The id must
// already be validated hex; matched is refused otherwise. The bytes are written
// through a temporary file and renamed into place, so a save interrupted midway
// leaves no half-upload under the real name.
func (p Paths) SaveUpload(h UserHash, u Upload, data []byte) error {
	path, err := p.UploadPath(h, u.ID)
	if err != nil {
		return err
	}

	if err := p.EnsureUserDir(h); err != nil {
		return err
	}

	if err := writeFileAtomic(path, data); err != nil {
		return fmt.Errorf("store: write upload: %w", err)
	}

	meta := Upload{ID: u.ID, Name: u.Name, Type: u.Type, Size: int64(len(data))}

	encoded, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("store: encode upload metadata: %w", err)
	}

	if err := writeFileAtomic(path+uploadMetaExt, encoded); err != nil {
		return fmt.Errorf("store: write upload metadata: %w", err)
	}

	return nil
}

// LoadUpload reads an upload's metadata and bytes. A missing or unreadable
// upload is ErrUploadNotFound, never a bare filesystem error, so the API can map
// it to one code.
func (p Paths) LoadUpload(h UserHash, id string) (Upload, []byte, error) {
	path, err := p.UploadPath(h, id)
	if err != nil {
		return Upload{}, nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Upload{}, nil, ErrUploadNotFound
		}

		return Upload{}, nil, fmt.Errorf("store: read upload: %w", err)
	}

	u := Upload{ID: id, Size: int64(len(data))}

	if raw, merr := os.ReadFile(path + uploadMetaExt); merr == nil {
		var meta Upload
		if json.Unmarshal(raw, &meta) == nil {
			u.Name = meta.Name
			u.Type = meta.Type
		}
	}

	return u, data, nil
}

// DeleteUpload removes an upload and its sidecar. A missing upload is not an
// error, so a discard is idempotent.
func (p Paths) DeleteUpload(h UserHash, id string) error {
	path, err := p.UploadPath(h, id)
	if err != nil {
		return err
	}

	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: delete upload: %w", err)
	}

	if err := os.Remove(path + uploadMetaExt); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: delete upload metadata: %w", err)
	}

	return nil
}

// TouchUpload refreshes an upload's mtime to now, so a save that references it
// keeps it alive through the sweep (SPEC §12.1: only uploads no draft uses are
// deleted). A missing upload is not an error.
func (p Paths) TouchUpload(h UserHash, id string, now time.Time) error {
	path, err := p.UploadPath(h, id)
	if err != nil {
		return err
	}

	if err := os.Chtimes(path, now, now); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("store: touch upload: %w", err)
	}

	return nil
}

// SweepUploads removes uploads (and their sidecars) older than maxAge across
// every user's uploads/ directory, returning how many uploads it removed
// (SPEC §12.1: "Uploads not used by any draft are deleted after 24 hours"). The
// age comes from the file's own mtime, never a clock read here; a save touches
// the uploads it embeds, so an edited draft keeps its files. It is idempotent: a
// second run finds nothing to remove. The ticker that calls it is cmd/velo's, and
// ctx lets a shutdown stop a long sweep between users.
func SweepUploads(ctx context.Context, paths Paths, now time.Time, maxAge time.Duration) (int, error) {
	entries, err := os.ReadDir(paths.UsersDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}

		return 0, fmt.Errorf("store: read users dir: %w", err)
	}

	cutoff := now.Add(-maxAge)

	removed := 0

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return removed, err
		}

		if !entry.IsDir() {
			continue
		}

		hash, herr := ParseUserHash(entry.Name())
		if herr != nil {
			continue
		}

		n, serr := sweepUserUploads(paths.UploadsDir(hash), cutoff)
		if serr != nil {
			return removed, serr
		}

		removed += n
	}

	return removed, nil
}

// sweepUserUploads removes one uploads/ directory's stale files. A sidecar is
// swept with its bytes: the pair shares a base name, so one stat decides both.
func sweepUserUploads(dir string, cutoff time.Time) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}

		return 0, fmt.Errorf("store: read uploads dir: %w", err)
	}

	removed := 0

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		if strings.HasSuffix(name, uploadMetaExt) {
			continue
		}

		if _, idErr := ParseUploadID(name); idErr != nil {
			continue
		}

		info, ierr := entry.Info()
		if ierr != nil {
			continue
		}

		if !info.ModTime().Before(cutoff) {
			continue
		}

		path := filepath.Join(dir, name)

		if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return removed, fmt.Errorf("store: delete upload: %w", rerr)
		}

		if rerr := os.Remove(path + uploadMetaExt); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return removed, fmt.Errorf("store: delete upload metadata: %w", rerr)
		}

		removed++
	}

	return removed, nil
}

// writeFileAtomic writes data to path through a temporary file in the same
// directory, then renames it into place with mode 0600.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)

	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}

	tmpName := tmp.Name()

	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()

		return err
	}

	if err := tmp.Close(); err != nil {
		return err
	}

	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}

	return os.Rename(tmpName, path)
}
