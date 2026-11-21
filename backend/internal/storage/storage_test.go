package storage

import (
	"context"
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

	rc, err := store.Open(ctx, "before/test-photo.jpg")
	if err != nil {
		t.Fatalf("Open valid key: %v", err)
	}
	defer rc.Close()

	got, err := io.ReadAll(rc)
	if err != nil || string(got) != "jpeg-bytes" {
		t.Fatalf("ReadAll = %q, err = %v", string(got), err)
	}

	traversalKeys := []string{"../secret.txt", "/etc/passwd", "before/../../outside.txt", ""}
	for _, k := range traversalKeys {
		if err := store.Put(ctx, k, strings.NewReader("bad")); err == nil {
			t.Errorf("Put(%q) expected path traversal error, got nil", k)
		}
	}
}
