package attachment

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/bits"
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

// mp4Brands lists ISO base media brands accepted as MP4. QuickTime ("qt  ") and 3GPP brands are rejected.
var mp4Brands = map[string]bool{
	"isom": true, "iso2": true, "iso3": true, "iso4": true, "iso5": true, "iso6": true,
	"mp41": true, "mp42": true, "avc1": true, "M4V ": true, "dash": true,
}

// nonMP4MajorBrands rejects QuickTime (.mov) and ISO-BMFF still-image containers (HEIC/AVIF)
// even when they list an ISO base-media compatible brand.
var nonMP4MajorBrands = map[string]bool{
	"qt  ": true,
	"heic": true, "heix": true, "hevc": true, "hevx": true,
	"mif1": true, "msf1": true, "avif": true, "avis": true,
}

// detectMP4 checks for an ISO BMFF "ftyp" box at offset 4 whose major brand (or one of its
// compatible brands) is an MP4 brand. QuickTime and HEIC/AVIF major brands are rejected.
func detectMP4(header []byte) bool {
	if len(header) < 16 || !bytes.Equal(header[4:8], []byte("ftyp")) {
		return false
	}
	boxSize := int(binary.BigEndian.Uint32(header[0:4]))
	if boxSize < 16 || boxSize > 4096 {
		return false
	}
	major := string(header[8:12])
	if nonMP4MajorBrands[major] {
		return false
	}
	if mp4Brands[major] {
		return true
	}
	// Compatible brands start after major brand (4) + minor version (4).
	end := boxSize
	if end > len(header) {
		end = len(header)
	}
	for off := 16; off+4 <= end; off += 4 {
		if mp4Brands[string(header[off:off+4])] {
			return true
		}
	}
	return false
}

// readEBMLVint decodes an EBML variable-length integer and returns its value and encoded length.
func readEBMLVint(b []byte) (uint64, int, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	length := bits.LeadingZeros8(b[0]) + 1
	if length > 8 || len(b) < length {
		return 0, 0, false
	}
	val := uint64(b[0] & (0xFF >> length))
	for i := 1; i < length; i++ {
		val = val<<8 | uint64(b[i])
	}
	return val, length, true
}

// detectWebM checks for the EBML magic (1A 45 DF A3) and a DocType element inside the EBML
// header whose value is "webm". Generic Matroska ("matroska") files are rejected.
func detectWebM(header []byte) bool {
	if len(header) < 8 || !bytes.Equal(header[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return false
	}
	ebmlBodyLen, hdrVintBytes, ok := readEBMLVint(header[4:])
	if !ok || ebmlBodyLen == 0 {
		return false
	}
	pos := 4 + hdrVintBytes
	limit := len(header)
	if maxEnd := pos + int(ebmlBodyLen); ebmlBodyLen < uint64(limit) && maxEnd < limit {
		limit = maxEnd
	}
	if limit > 256 && 256 < len(header) {
		limit = 256
	}
	for i := pos; i+2 < limit; i++ {
		if header[i] != 0x42 || header[i+1] != 0x82 {
			continue
		}
		size, n, ok := readEBMLVint(header[i+2 : limit])
		if !ok || size == 0 || size > 16 {
			return false
		}
		start := i + 2 + n
		if start+int(size) > limit {
			return false
		}
		docType := strings.TrimRight(string(header[start:start+int(size)]), "\x00")
		return docType == "webm"
	}
	return false
}

// DetectMediaMimeType inspects leading magic bytes and returns the verified photo or video MIME type
// and safe extension (.jpg, .png, .webp, .mp4, .webm). Filenames and HTTP headers are never consulted.
func DetectMediaMimeType(header []byte) (mimeType string, ext string, err error) {
	if len(header) == 0 {
		return "", "", ErrEmptyFile
	}
	if m, e, imgErr := DetectImageMimeType(header); imgErr == nil {
		return m, e, nil
	}
	if detectMP4(header) {
		return MimeMP4, ".mp4", nil
	}
	if detectWebM(header) {
		return MimeWebM, ".webm", nil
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

// StreamValidateAndStore is the photo-only variant kept for existing callers: maxBytes is the image limit
// and any video is rejected as ErrUnsupportedFileType.
func StreamValidateAndStore(
	ctx context.Context,
	store storage.Storage,
	kind string,
	r io.Reader,
	maxBytes int64,
	declaredSize int64,
) (VerifiedUpload, error) {
	v, err := StreamValidateAndStoreMedia(ctx, store, kind, r, MediaPolicy{ImageMaxBytes: maxBytes}, declaredSize)
	if errors.Is(err, ErrVideoNotAllowed) {
		return VerifiedUpload{}, ErrUnsupportedFileType
	}
	return v, err
}

// StreamValidateAndStoreMedia sniffs the first 512 bytes for magic-byte validation, picks the size limit
// for the detected type (photo or video), then streams the remaining bytes through a size-limited SHA-256
// reader directly into store.Put without buffering the entire file in RAM. Any partial file is deleted.
func StreamValidateAndStoreMedia(
	ctx context.Context,
	store storage.Storage,
	kind string,
	r io.Reader,
	policy MediaPolicy,
	declaredSize int64,
) (VerifiedUpload, error) {
	policy = policy.normalized()
	if declaredSize > policy.LargestMaxBytes() {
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

	mimeType, ext, err := DetectMediaMimeType(header)
	if err != nil {
		return VerifiedUpload{}, err
	}

	maxBytes := policy.ImageMaxBytes
	tooLargeErr := ErrImageTooLarge
	if IsVideoMime(mimeType) {
		if !policy.AllowVideo {
			return VerifiedUpload{}, ErrVideoNotAllowed
		}
		maxBytes = policy.VideoMaxBytes
		tooLargeErr = ErrVideoTooLarge
	}
	if declaredSize > maxBytes {
		return VerifiedUpload{}, tooLargeErr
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
			return VerifiedUpload{}, tooLargeErr
		}
		return VerifiedUpload{}, fmt.Errorf("%w: %v", ErrStorageFailure, putErr)
	}

	if streamReader.exceeded || streamReader.totalBytes > maxBytes {
		_ = store.Delete(context.Background(), storageKey)
		return VerifiedUpload{}, tooLargeErr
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
	case MimeMP4:
		ext = ".mp4"
	case MimeWebM:
		ext = ".webm"
	}
	safeID := SanitizeOriginalFilename(attachmentID)
	return "attachment-" + safeID + ext
}
