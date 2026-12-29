package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hexops/autogold/v2"
)

// TestCacheStatusGolden pins GET /api/cache.
func TestCacheStatusGolden(t *testing.T) {
	t.Parallel()

	h, _ := goldenInbox(t)

	rec := authedRequest(t, h, http.MethodGet, "/api/cache", "", nil)

	var body cacheStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if body.DiskBytes <= 0 {
		t.Errorf("diskBytes = %d, want > 0", body.DiskBytes)
	}

	// The file size follows SQLite's page layout, so the golden pins a fixed one.
	body.DiskBytes = 4096

	fixed, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	rec.Body.Reset()
	rec.Body.Write(fixed)

	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/cache", nil, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("cache_status"))
}

func TestCacheStatusAfterTheCacheIsCleared(t *testing.T) {
	t.Parallel()

	h, _ := goldenInbox(t)

	if rec := authedRequest(t, h, http.MethodDelete, "/api/cache", "", mutationHeaders()); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d", rec.Code)
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/cache", "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("GET without a cache = %d, want 503", rec.Code)
	}
}

func TestCacheStatusRefusesOtherMethodsAndStrangers(t *testing.T) {
	t.Parallel()

	h, _ := goldenInbox(t)

	if rec := authedRequest(t, h, http.MethodPost, "/api/cache", "", mutationHeaders()); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d, want 405", rec.Code)
	}

	if rec := do(t, h, http.MethodGet, "/api/cache", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("signed out GET = %d, want 401", rec.Code)
	}
}
