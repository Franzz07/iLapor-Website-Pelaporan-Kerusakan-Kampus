package attachment

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"path/filepath"
	"strings"
	"unicode"

	"ilapor/backend/internal/storage"
)

const magicSniffBytes = 512

// DetectImageMimeType inspects the leading magic bytes of data and returns the verified MIME type
// and safe file extension (.jpg, .png, .webp). It never consults filenames or HTTP headers.
func DetectImageMimeType(header []byte) (mimeType string, ext string, err error) {
	if len(header) == 0 {
		return "", "", ErrEmptyFile
	}
	// JPEG: FF D8 FF
	if len(header) >= 3 && header[0] == 0xFF && header[1] == 0xD8 && header[2] == 0xFF {
		return MimeJPEG, ".jpg", nil
	}
	// PNG: 89 50 4E 47 0D 0A 1A 0A
	if len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return MimePNG, ".png", nil
	}
	// WebP: "RIFF" + 4-byte size + "WEBP"
	if len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")) {
		return MimeWebP, ".webp", nil
	}
	return "", "", ErrUnsupportedFileType
}

// SanitizeOriginalFilename strips any directory traversal components and control characters
// from a client-supplied filename before storing it purely as display metadata.
func SanitizeOriginalFilename(raw string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	base := filepath.Base(normalized)
	base = strings.ReplaceAll(base, "..", "")

	var b strings.Builder
	for _, r := range base {
		if unicode.IsControl(r) || r == '/' || r == '\\' || r == 0 {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" || cleaned == "." {
		return "upload"
	}
	if len(cleaned) > 200 {
		cleaned = cleaned[:200]
	}
	return cleaned
}

// NewRandomStorageKey generates a random UUIDv4-based storage key under kind ("before/" or "after/")
// using only the verified magic-byte extension. User filenames are never used in storage keys.
func NewRandomStorageKey(kind string, ext string) (string, error) {
	prefix := "before"
	if kind == KindAfter {
		prefix = "after"
	}
	var uuidBytes [16]byte
	if _, err := rand.Read(uuidBytes[:]); err != nil {
		return "", fmt.Errorf("generate random storage uuid: %w", err)
	}
	// Set UUID v4 variant bits
	uuidBytes[6] = (uuidBytes[6] & 0x0f) | 0x40
	uuidBytes[8] = (uuidBytes[8] & 0x3f) | 0x80

	uuidStr := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		uuidBytes[0:4],
		uuidBytes[4:6],
		uuidBytes[6:8],
		uuidBytes[8:10],
		uuidBytes[10:16],
	)
	return prefix + "/" + uuidStr + ext, nil
}

// VerifiedUpload holds the validated result of streaming an upload to Storage.
type VerifiedUpload struct {
	StorageKey string
	MimeType   string
	Ext        string
	SizeBytes  int
	SHA256     []byte
}

// StreamValidateAndStore sniffs the first 512 bytes for magic-byte validation, then streams
// the remaining bytes through a size-limited SHA-256 reader directly into store.Put without
// buffering the entire file in RAM.
func StreamValidateAndStore(
	ctx context.Context,
	store storage.Storage,
	kind string,
	r io.Reader,
	maxBytes int64,
	declaredSize int64,
) (VerifiedUpload, error) {
	if maxBytes <= 0 {
		maxBytes = 5 * 1024 * 1024
	}
	if declaredSize > maxBytes {
		return VerifiedUpload{}, ErrFileTooLarge
	}

	header := make([]byte, magicSniffBytes)
	n, err := io.ReadFull(r, header)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return VerifiedUpload{}, fmt.Errorf("read file header: %w", err)
	}
	if n == 0 {
		return VerifiedUpload{}, ErrEmptyFile
	}
	header = header[:n]

	mimeType, ext, err := DetectImageMimeType(header)
	if err != nil {
		return VerifiedUpload{}, err
	}

	storageKey, err := NewRandomStorageKey(kind, ext)
	if err != nil {
		return VerifiedUpload{}, err
	}

	combined := io.MultiReader(bytes.NewReader(header), r)
	streamReader := &countingHashReader{
		r:        io.LimitReader(combined, maxBytes+1),
		maxBytes: maxBytes,
		hasher:   sha256.New(),
	}

	if putErr := store.Put(ctx, storageKey, streamReader); putErr != nil {
		_ = store.Delete(context.Background(), storageKey)
		if errors.Is(putErr, ErrFileTooLarge) || streamReader.exceeded {
			return VerifiedUpload{}, ErrFileTooLarge
		}
		return VerifiedUpload{}, fmt.Errorf("%w: %v", ErrStorageFailure, putErr)
	}

	if streamReader.exceeded || streamReader.totalBytes > maxBytes {
		_ = store.Delete(context.Background(), storageKey)
		return VerifiedUpload{}, ErrFileTooLarge
	}
	if streamReader.totalBytes == 0 {
		_ = store.Delete(context.Background(), storageKey)
		return VerifiedUpload{}, ErrEmptyFile
	}
	if declaredSize > 0 && streamReader.totalBytes != declaredSize {
		_ = store.Delete(context.Background(), storageKey)
		return VerifiedUpload{}, ErrMetadataMismatch
	}

	return VerifiedUpload{
		StorageKey: storageKey,
		MimeType:   mimeType,
		Ext:        ext,
		SizeBytes:  int(streamReader.totalBytes),
		SHA256:     streamReader.hasher.Sum(nil),
	}, nil
}

type countingHashReader struct {
	r          io.Reader
	maxBytes   int64
	totalBytes int64
	exceeded   bool
	hasher     hash.Hash
}

func (c *countingHashReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.totalBytes += int64(n)
		if c.totalBytes > c.maxBytes {
			c.exceeded = true
			return 0, ErrFileTooLarge
		}
		_, _ = c.hasher.Write(p[:n])
	}
	return n, err
}

// SafeDownloadFilename produces a sanitized Content-Disposition filename from the attachment ID and verified MIME type.
func SafeDownloadFilename(attachmentID, mimeType string) string {
	ext := ".jpg"
	switch mimeType {
	case MimePNG:
		ext = ".png"
	case MimeWebP:
		ext = ".webp"
	}
	safeID := SanitizeOriginalFilename(attachmentID)
	return "attachment-" + safeID + ext
}
