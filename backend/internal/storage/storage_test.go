package storage

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestLocalStorage(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	store, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}

	if err := store.CheckHealth(ctx); err != nil {
		t.Fatalf("CheckHealth: %v", err)
	}

	if err := store.Put(ctx, "before/test-photo.jpg", strings.NewReader("jpeg-bytes")); err != nil {
		t.Fatalf("Put valid key: %v", err)
	}

	// Attempting to overwrite the same key must fail with ErrKeyAlreadyExists
	if err := store.Put(ctx, "before/test-photo.jpg", strings.NewReader("overwrite-bytes")); !errors.Is(err, ErrKeyAlreadyExists) {
		t.Fatalf("expected ErrKeyAlreadyExists on duplicate key Put, got %v", err)
	}

	rc, err := store.Open(ctx, "before/test-photo.jpg")
	if err != nil {
		t.Fatalf("Open valid key: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(got) != "jpeg-bytes" {
		t.Fatalf("ReadAll = %q, err = %v", string(got), err)
	}

	// Delete removes the file and is idempotent on second call
	if err := store.Delete(ctx, "before/test-photo.jpg"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := store.Delete(ctx, "before/test-photo.jpg"); err != nil {
		t.Fatalf("idempotent second Delete: %v", err)
	}
	if _, err := store.Open(ctx, "before/test-photo.jpg"); err == nil {
		t.Fatal("expected error opening deleted key, got nil")
	}

	traversalKeys := []string{"../secret.txt", "/etc/passwd", "before/../../outside.txt", ""}
	for _, k := range traversalKeys {
		if err := store.Put(ctx, k, strings.NewReader("bad")); err == nil {
			t.Errorf("Put(%q) expected path traversal error, got nil", k)
		}
		if err := store.Delete(ctx, k); err == nil {
			t.Errorf("Delete(%q) expected path traversal error, got nil", k)
		}
	}
}
