package store

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"velo/internal/testsupport"
)

// TestEnsureSecretCreatesOnce proves EnsureSecret generates a secret once and
// returns the same bytes on every later call.
func TestEnsureSecretCreatesOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	rand := testsupport.Random(t)

	first, err := v.EnsureSecret(ctx, "image_proxy", 32, rand)
	if err != nil {
		t.Fatalf("first EnsureSecret: %v", err)
	}

	if len(first) != 32 {
		t.Fatalf("secret length = %d, want 32", len(first))
	}

	second, err := v.EnsureSecret(ctx, "image_proxy", 32, rand)
	if err != nil {
		t.Fatalf("second EnsureSecret: %v", err)
	}

	if !bytes.Equal(first, second) {
		t.Errorf("secret changed between calls: %x then %x", first, second)
	}
}

// TestEnsureSecretRejectsBadInput proves empty names and non-positive sizes are
// refused.
func TestEnsureSecretRejectsBadInput(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	rand := testsupport.Random(t)

	if _, err := v.EnsureSecret(ctx, "", 32, rand); err == nil {
		t.Error("EnsureSecret accepted an empty name")
	}

	if _, err := v.EnsureSecret(ctx, "image_proxy", 0, rand); err == nil {
		t.Error("EnsureSecret accepted a zero size")
	}
}

// TestEnsureSecretConcurrent proves N concurrent callers observe exactly one
// value, raising no race or lock error.
func TestEnsureSecretConcurrent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	const callers = 16

	var (
		wg      sync.WaitGroup
		results = make([][]byte, callers)
		errs    = make([]error, callers)
	)

	for i := range callers {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			// Each caller uses its own deterministic source so the outcome is
			// reproducible; only the stored value must agree.
			src := bytes.NewReader(bytes.Repeat([]byte{byte(i + 1)}, 64))
			results[i], errs[i] = v.EnsureSecret(ctx, "image_proxy", 32, src)
		}(i)
	}

	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: %v", i, err)
		}

		if !bytes.Equal(results[i], results[0]) {
			t.Errorf("caller %d saw %x, caller 0 saw %x", i, results[i], results[0])
		}
	}
}

// TestEnsureSecretPersists proves a secret survives a close and reopen.
func TestEnsureSecretPersists(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	rand := testsupport.Random(t)

	first, err := Open(ctx, dir, nil)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}

	secret, err := first.EnsureSecret(ctx, "image_proxy", 32, rand)
	if err != nil {
		t.Fatalf("EnsureSecret: %v", err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	second, err := Open(ctx, dir, nil)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}

	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	again, err := second.EnsureSecret(ctx, "image_proxy", 32, rand)
	if err != nil {
		t.Fatalf("EnsureSecret after reopen: %v", err)
	}

	if !bytes.Equal(secret, again) {
		t.Errorf("secret changed across restarts: %x then %x", secret, again)
	}
}
