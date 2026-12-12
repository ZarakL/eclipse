// Package migrate implements export/import of all Eclipse app data.
//
// File format (.eclipse custom extension) — ASCII text envelope:
//
//   {timestamp_ms}***eclipse***{ciphertext_hex}***eclipse***{iv_hex}***eclipse***{salt_hex}***eclipse***{mode}***eclipse***{schema_version}
//
// Pipeline: JSON → gzip → AES-256-GCM → hex → envelope.
// Modes: "auto" (baked-in key, friction-free, matches Refract UX) or "pwd"
// (scrypt-derived from user password, safer for card/CVV data).
package migrate

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

// SchemaVersion of the envelope. Bump when the wire format or payload shape
// changes in a way that older Eclipse binaries can't safely import.
const SchemaVersion = 1

// MinSupportedSchemaVersion — the oldest schema this binary can still read.
const MinSupportedSchemaVersion = 1

const (
	modeAuto = "auto"
	modePwd  = "pwd"

	envelopeSep = "***eclipse***"
)

// autoKeySecret is the baked-in 32-byte key used for mode=auto exports.
// Shared across all Eclipse installs so exports are portable between machines.
// If you need higher security than "anyone with the file and the Eclipse
// binary can decrypt," use mode=pwd on export.
//
// Rotating this constant breaks the ability to import archives produced by
// older builds. If rotated, bump SchemaVersion and keep legacy keys in a map
// keyed by SchemaVersion for backwards compatibility.
var autoKeySecret = [32]byte{
	0x47, 0x2a, 0xc0, 0x19, 0x88, 0x3e, 0x56, 0xd1,
	0xab, 0x0f, 0x7c, 0x44, 0x92, 0xe6, 0x11, 0x55,
	0x2d, 0xf8, 0x63, 0xb2, 0x9a, 0x4d, 0x17, 0xe5,
	0x70, 0x81, 0x36, 0x5c, 0xc9, 0xae, 0x02, 0xff,
}

// Encoded is a fully serialized .eclipse file body as a string.
// Ready to write to disk or read back.
type Encoded string

// Encode wraps a raw JSON payload into the .eclipse envelope: compresses,
// encrypts with AES-GCM, hex-encodes, and builds the ASCII envelope.
// password may be empty — if so, mode=auto is used.
func Encode(payload []byte, password string) (Encoded, error) {
	// Compress first (encryption destroys compressibility).
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write(payload); err != nil {
		return "", fmt.Errorf("gzip write: %w", err)
	}
	if err := gz.Close(); err != nil {
		return "", fmt.Errorf("gzip close: %w", err)
	}

	// Derive key + salt based on mode.
	mode := modeAuto
	var key []byte
	salt := make([]byte, 16)
	if password != "" {
		mode = modePwd
		if _, err := io.ReadFull(rand.Reader, salt); err != nil {
			return "", fmt.Errorf("salt: %w", err)
		}
		var err error
		key, err = scrypt.Key([]byte(password), salt, 1<<15, 8, 1, 32)
		if err != nil {
			return "", fmt.Errorf("scrypt: %w", err)
		}
	} else {
		// salt stays all-zero for auto mode; key is the baked constant.
		k := autoKeySecret
		key = k[:]
	}

	// AES-256-GCM encrypt.
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("aes gcm: %w", err)
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return "", fmt.Errorf("iv: %w", err)
	}
	ciphertext := gcm.Seal(nil, iv, gzBuf.Bytes(), nil)

	parts := []string{
		strconv.FormatInt(time.Now().UnixMilli(), 10),
		hex.EncodeToString(ciphertext),
		hex.EncodeToString(iv),
		hex.EncodeToString(salt),
		mode,
		strconv.Itoa(SchemaVersion),
	}
	return Encoded(strings.Join(parts, envelopeSep)), nil
}

// EnvelopeHeader is the metadata visible before decryption, used by peek
// flows that want to show the user what they're about to import (schema
// version, mode, timestamp) before asking for a password.
type EnvelopeHeader struct {
	TimestampMillis int64
	Mode            string // "auto" or "pwd"
	SchemaVersion   int
}

// PeekEnvelope splits and returns the non-secret header fields without
// decrypting. Used to know whether the frontend must prompt for a password.
func PeekEnvelope(raw string) (*EnvelopeHeader, error) {
	parts := strings.Split(raw, envelopeSep)
	if len(parts) != 6 {
		return nil, fmt.Errorf("invalid envelope: expected 6 parts, got %d", len(parts))
	}
	ts, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid timestamp: %w", err)
	}
	sv, err := strconv.Atoi(parts[5])
	if err != nil {
		return nil, fmt.Errorf("invalid schema version: %w", err)
	}
	mode := parts[4]
	if mode != modeAuto && mode != modePwd {
		return nil, fmt.Errorf("unknown mode %q", mode)
	}
	return &EnvelopeHeader{
		TimestampMillis: ts,
		Mode:            mode,
		SchemaVersion:   sv,
	}, nil
}

// Decode reverses Encode: splits envelope, decrypts, decompresses.
// password must be supplied if header.Mode == "pwd"; ignored otherwise.
func Decode(raw string, password string) ([]byte, *EnvelopeHeader, error) {
	parts := strings.Split(raw, envelopeSep)
	if len(parts) != 6 {
		return nil, nil, fmt.Errorf("invalid envelope: expected 6 parts, got %d", len(parts))
	}
	ts, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid timestamp: %w", err)
	}
	ciphertext, err := hex.DecodeString(parts[1])
	if err != nil {
		return nil, nil, fmt.Errorf("invalid ciphertext hex: %w", err)
	}
	iv, err := hex.DecodeString(parts[2])
	if err != nil {
		return nil, nil, fmt.Errorf("invalid iv hex: %w", err)
	}
	salt, err := hex.DecodeString(parts[3])
	if err != nil {
		return nil, nil, fmt.Errorf("invalid salt hex: %w", err)
	}
	mode := parts[4]
	sv, err := strconv.Atoi(parts[5])
	if err != nil {
		return nil, nil, fmt.Errorf("invalid schema version: %w", err)
	}
	if sv < MinSupportedSchemaVersion {
		return nil, nil, fmt.Errorf("archive is too old (schema v%d); this Eclipse supports v%d+", sv, MinSupportedSchemaVersion)
	}
	if sv > SchemaVersion {
		return nil, nil, fmt.Errorf("archive is from a newer Eclipse (schema v%d); this Eclipse supports up to v%d — update to import", sv, SchemaVersion)
	}

	var key []byte
	switch mode {
	case modeAuto:
		k := autoKeySecret
		key = k[:]
	case modePwd:
		if password == "" {
			return nil, nil, fmt.Errorf("this archive is password-protected — provide the export password to import")
		}
		key, err = scrypt.Key([]byte(password), salt, 1<<15, 8, 1, 32)
		if err != nil {
			return nil, nil, fmt.Errorf("scrypt: %w", err)
		}
	default:
		return nil, nil, fmt.Errorf("unknown mode %q", mode)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("aes gcm: %w", err)
	}
	plainGz, err := gcm.Open(nil, iv, ciphertext, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("decrypt failed — wrong password or corrupted archive")
	}

	gzr, err := gzip.NewReader(bytes.NewReader(plainGz))
	if err != nil {
		return nil, nil, fmt.Errorf("gzip reader: %w", err)
	}
	defer gzr.Close()
	plain, err := io.ReadAll(gzr)
	if err != nil {
		return nil, nil, fmt.Errorf("gunzip: %w", err)
	}

	return plain, &EnvelopeHeader{
		TimestampMillis: ts,
		Mode:            mode,
		SchemaVersion:   sv,
	}, nil
}
