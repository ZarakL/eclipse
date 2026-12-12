package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	// TokenExpiry is the default token expiration time (5 minutes)
	// Client will re-validate every 60 seconds, so 5 minutes provides buffer
	TokenExpiry = 5 * time.Minute
)

// TokenPayload contains the data embedded in the token
type TokenPayload struct {
	LicenseKey string `json:"license_key"`
	MemberID   string `json:"member_id"`
	HardwareID string `json:"hardware_id"`
	Exp        int64  `json:"exp"` // Unix timestamp when token expires
	Iat        int64  `json:"iat"` // Unix timestamp when token was issued
}

// TokenManager handles token generation and verification
type TokenManager struct {
	secret []byte
}

// NewTokenManager creates a new token manager with the given secret
func NewTokenManager(secret string) *TokenManager {
	return &TokenManager{
		secret: []byte(secret),
	}
}

// GenerateToken creates a signed token for the given license info
func (t *TokenManager) GenerateToken(licenseKey, memberID, hardwareID string) (string, int64, error) {
	now := time.Now()
	exp := now.Add(TokenExpiry)

	payload := TokenPayload{
		LicenseKey: licenseKey,
		MemberID:   memberID,
		HardwareID: hardwareID,
		Exp:        exp.Unix(),
		Iat:        now.Unix(),
	}

	// Marshal payload to JSON
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", 0, fmt.Errorf("failed to marshal payload: %w", err)
	}

	// Base64 encode the payload
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)

	// Create HMAC signature
	signature := t.sign(payloadB64)

	// Combine payload and signature
	token := payloadB64 + "." + signature

	return token, exp.Unix(), nil
}

// VerifyToken verifies the token signature and expiry, returning the payload if valid
func (t *TokenManager) VerifyToken(token string) (*TokenPayload, error) {
	// Split token into payload and signature
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid token format")
	}

	payloadB64 := parts[0]
	providedSig := parts[1]

	// Verify signature
	expectedSig := t.sign(payloadB64)
	if !hmac.Equal([]byte(providedSig), []byte(expectedSig)) {
		return nil, fmt.Errorf("invalid token signature")
	}

	// Decode payload
	payloadJSON, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, fmt.Errorf("failed to decode payload: %w", err)
	}

	// Unmarshal payload
	var payload TokenPayload
	if err := json.Unmarshal(payloadJSON, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal payload: %w", err)
	}

	// Check expiry
	if time.Now().Unix() > payload.Exp {
		return nil, fmt.Errorf("token expired")
	}

	return &payload, nil
}

// sign creates an HMAC-SHA256 signature for the given data
func (t *TokenManager) sign(data string) string {
	h := hmac.New(sha256.New, t.secret)
	h.Write([]byte(data))
	signature := h.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(signature)
}

// GetExpiryDuration returns how long tokens are valid for
func (t *TokenManager) GetExpiryDuration() time.Duration {
	return TokenExpiry
}
