package api

import (
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"

	"velo/internal/store"
)

// This file serves POST /api/uploads (024, SPEC §12.1, §14.2). An attachment the
// user has not sent yet is uploaded once to the user's uploads/ directory and
// referenced by id in the compose state; the next full draft save embeds it. The
// upload cap is attachment_mb (§16: "request bodies 1 MiB except uploads"), so
// the route has its own protected wrapper that reads at that cap instead of the
// 1 MiB JSON cap, and refuses more than one file (plan-review notes 4, 8).

// defaultUploadMaxBytes is the fallback upload cap when cmd/velo injects none; it
// matches limits.attachment_mb's config default (25 MiB).
const defaultUploadMaxBytes = 25 << 20

// uploadEnvelopeSlack is how much room the request body has beyond the file cap,
// for the multipart boundaries, part headers and form fields. The per-file cap is
// enforced separately by the LimitReader below, so the usable attachment size is
// exactly attachment_mb rather than "attachment_mb minus envelope overhead" (024
// review note 1).
const uploadEnvelopeSlack = 64 << 10

// uploadMaxBytes returns the configured upload cap.
func (s *server) uploadMaxBytes() int64 {
	if s.deps.UploadMaxBytes > 0 {
		return s.deps.UploadMaxBytes
	}

	return defaultUploadMaxBytes
}

// uploadResponse is the POST /api/uploads answer.
type uploadResponse struct {
	UploadID string `json:"upload_id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Type     string `json:"type"`
}

// serveUploadRoute serves POST /api/uploads behind the §5.3 CSRF check and its
// own §16 cap, then authenticates (plan-review note 4). The JSON handlers read at
// 1 MiB; this one reads at attachment_mb.
func (s *server) serveUploadRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeMethodNotAllowed(w, r, http.MethodPost)

		return
	}

	s.serveUploadProtected(w, r, http.HandlerFunc(s.postUpload))
}

// serveUploadProtected is serveProtectedAPI with the upload cap. Auth runs before
// the body is read, so a signed-out upload is a 401 before any bytes are buffered
// — and the multipart read never spills to the system temp dir: the whole body is
// read into memory under the cap, then handed to the multipart parser.
func (s *server) serveUploadProtected(w http.ResponseWriter, r *http.Request, h http.Handler) {
	if !s.csrfOK(w, r) {
		return
	}

	r2, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	body, ok := s.readCappedAt(w, r2, s.uploadMaxBytes()+uploadEnvelopeSlack)
	if !ok {
		return
	}

	r2.Body = io.NopCloser(strings.NewReader(string(body)))

	h.ServeHTTP(w, r2)
}

// postUpload handles POST /api/uploads (SPEC §12.1): it reads one file part,
// mints an upload id from the injected random source, and stores the bytes with
// their metadata under the user's uploads/.
func (s *server) postUpload(w http.ResponseWriter, r *http.Request) {
	_, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	file, filename, contentType, ok := s.readUploadFile(w, r)
	if !ok {
		return
	}

	id, ok := s.mintUploadID(w, r)
	if !ok {
		return
	}

	if err := s.deps.Accounts.Paths().SaveUpload(user.Key.Hash(),
		store.Upload{ID: id, Name: filename, Type: contentType}, file); err != nil {
		s.writeInternal(w, r, err)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusCreated, uploadResponse{
		UploadID: id,
		Name:     filename,
		Size:     int64(len(file)),
		Type:     contentType,
	})
}

// readUploadFile reads exactly one file from the multipart body. A missing part,
// more than one file, or a read failure is a 400/413, never a partial store.
func (s *server) readUploadFile(w http.ResponseWriter, r *http.Request) ([]byte, string, string, bool) {
	reader, err := r.MultipartReader()
	if err != nil {
		s.writeInvalidRequest(w, "The upload couldn't be read.")

		return nil, "", "", false
	}

	var (
		data        []byte
		filename    string
		contentType string
		files       int
	)

	for {
		part, perr := reader.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}

		if perr != nil {
			s.writeInvalidRequest(w, "The upload couldn't be read.")

			return nil, "", "", false
		}

		if part.FileName() == "" {
			// A non-file form field is ignored (a future "name" hint, say).
			_ = part.Close()

			continue
		}

		files++
		if files > 1 {
			_ = part.Close()
			s.writeInvalidRequest(w, "Upload one file at a time.")

			return nil, "", "", false
		}

		body, rerr := io.ReadAll(io.LimitReader(part, s.uploadMaxBytes()+1))
		_ = part.Close()

		if rerr != nil {
			s.writeInvalidRequest(w, "The upload couldn't be read.")

			return nil, "", "", false
		}

		if int64(len(body)) > s.uploadMaxBytes() {
			writeFailure(w, s.apiLogger(), Failure{
				Status: http.StatusRequestEntityTooLarge, Code: "too_large",
				Message: "That file is too large to upload.",
			})

			return nil, "", "", false
		}

		data = body
		filename = part.FileName()
		contentType = part.Header.Get("Content-Type")
	}

	if data == nil {
		s.writeInvalidRequest(w, "Choose a file to upload.")

		return nil, "", "", false
	}

	if contentType == "" {
		contentType = http.DetectContentType(data)
	}

	return data, filename, contentType, true
}

// mintUploadID returns a fresh 32-hex upload id drawn from the injected random
// source (cmd/velo fills it; TESTING §3.4). A missing source is refused rather
// than reaching crypto/rand directly, which the lint forbids below cmd/velo.
func (s *server) mintUploadID(w http.ResponseWriter, r *http.Request) (string, bool) {
	buf := make([]byte, 16)

	if s.deps.Rand == nil {
		s.writeInternal(w, r, errors.New("api: no random source for upload id"))

		return "", false
	}

	if _, err := io.ReadFull(s.deps.Rand, buf); err != nil {
		s.writeInternal(w, r, err)

		return "", false
	}

	return hex.EncodeToString(buf), true
}

// readCappedAt reads the request body up to maxBytes. Over the cap is a 413
// too_large; a read failure is a 400. It mirrors readCapped with a per-route cap.
func (s *server) readCappedAt(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}

	limited := http.MaxBytesReader(w, r.Body, maxBytes)

	body, err := io.ReadAll(limited)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeFailure(w, s.apiLogger(), Failure{
				Status: http.StatusRequestEntityTooLarge, Code: "too_large",
				Message: "That file is too large to upload.",
			})

			return nil, false
		}

		s.writeInvalidRequest(w, "The request couldn't be read.")

		return nil, false
	}

	return body, true
}
