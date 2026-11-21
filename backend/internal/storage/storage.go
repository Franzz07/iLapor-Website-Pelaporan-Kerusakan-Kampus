package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrKeyAlreadyExists is returned when attempting to Put a storage key that already exists on disk.
var ErrKeyAlreadyExists = errors.New("storage key already exists")

// Storage abstracts binary attachment persistence so API and Worker share access
// via a mounted volume without storing large files as PostgreSQL bytea.
type Storage interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	CheckHealth(ctx context.Context) error
	BaseDir() string
}

// LocalStorage stores files on a local/mounted filesystem directory (uploads_data volume).
type LocalStorage struct {
	baseDir string
}

// NewLocalStorage validates and prepares the base directory for photo storage.
func NewLocalStorage(baseDir string) (*LocalStorage, error) {
	cleaned := filepath.Clean(strings.TrimSpace(baseDir))
	if cleaned == "" || cleaned == "." {
		return nil, errors.New("storage baseDir must not be empty")
	}
	if err := os.MkdirAll(cleaned, 0o750); err != nil {
		return nil, fmt.Errorf("prepare upload directory %s: %w", cleaned, err)
	}
	return &LocalStorage{baseDir: cleaned}, nil
}

// BaseDir returns the cleaned base directory path.
func (s *LocalStorage) BaseDir() string {
	return s.baseDir
}

// Put writes the stream to key inside baseDir safely, preventing path traversal and file overwrite.
func (s *LocalStorage) Put(ctx context.Context, key string, r io.Reader) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("storage put context: %w", err)
	}
	target, err := s.resolveSafePath(key)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(target); statErr == nil {
		return fmt.Errorf("%w: %s", ErrKeyAlreadyExists, key)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return fmt.Errorf("mkdir parent for %s: %w", key, err)
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(target), ".upload-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	if _, err := io.Copy(tmpFile, r); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write upload data: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp upload: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o640); err != nil {
		return fmt.Errorf("chmod upload: %w", err)
	}

	// Exclusive create / link to guarantee we never overwrite an existing file
	if linkErr := os.Link(tmpPath, target); linkErr != nil {
		if errors.Is(linkErr, os.ErrExist) {
			return fmt.Errorf("%w: %s", ErrKeyAlreadyExists, key)
		}
		// Fallback for filesystems that do not support hard links (e.g., some network/DrvFs mounts)
		if _, statErr := os.Stat(target); statErr == nil {
			return fmt.Errorf("%w: %s", ErrKeyAlreadyExists, key)
		}
		if renErr := os.Rename(tmpPath, target); renErr != nil {
			return fmt.Errorf("commit upload %s: %w", key, renErr)
		}
	}
	return nil
}

// Open opens an existing object for reading while preventing path traversal.
func (s *LocalStorage) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("storage open context: %w", err)
	}
	target, err := s.resolveSafePath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, fmt.Errorf("open storage key %s: %w", key, err)
	}
	return f, nil
}

// Delete removes the file at key inside baseDir if it exists, preventing path traversal.
func (s *LocalStorage) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("storage delete context: %w", err)
	}
	target, err := s.resolveSafePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete storage key %s: %w", key, err)
	}
	return nil
}

// CheckHealth verifies that the shared storage directory exists and is writable.
func (s *LocalStorage) CheckHealth(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("storage health context: %w", err)
	}
	info, err := os.Stat(s.baseDir)
	if err != nil {
		return fmt.Errorf("stat storage dir: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("storage path %s is not a directory", s.baseDir)
	}
	probe, err := os.CreateTemp(s.baseDir, ".healthcheck-*")
	if err != nil {
		return fmt.Errorf("storage directory not writable: %w", err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	if err := os.Remove(probeName); err != nil {
		return fmt.Errorf("cleanup storage probe: %w", err)
	}
	return nil
}

func (s *LocalStorage) resolveSafePath(key string) (string, error) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) {
		return "", errors.New("invalid empty storage key")
	}
	cleanedKey := filepath.Clean(trimmed)
	if filepath.IsAbs(cleanedKey) || strings.HasPrefix(cleanedKey, "..") {
		return "", fmt.Errorf("path traversal rejected for key %q", key)
	}
	full := filepath.Join(s.baseDir, cleanedKey)
	rel, err := filepath.Rel(s.baseDir, full)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", fmt.Errorf("invalid storage key path %q", key)
	}
	return full, nil
}
