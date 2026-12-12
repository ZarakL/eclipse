package controller

// =============================================================================
// SHAPE RESEARCH ONLY — DO NOT COMMIT TO GIT
// This file exports internal OTP browser functions for shape research tooling.
// Remove before any release build.
// =============================================================================

import (
	"context"

	"github.com/go-rod/rod"
)

// OTPSessionExport wraps otpBrowserSession for research access
type OTPSessionExport struct {
	inner *otpBrowserSession
}

// StartOTPBrowserSessionExport exposes startOTPBrowserSession for research tools.
func StartOTPBrowserSessionExport(email, browserPath, proxyAddr string, useRealFingerprints, useMinimalStealth, shinobiMode bool, exeDir string) (*OTPSessionExport, error) {
	session, err := startOTPBrowserSession(context.Background(), email, browserPath, proxyAddr, useRealFingerprints, useMinimalStealth, shinobiMode, exeDir)
	if err != nil {
		return nil, err
	}
	return &OTPSessionExport{inner: session}, nil
}

// GetBrowser returns the underlying rod browser
func (s *OTPSessionExport) GetBrowser() *rod.Browser { return s.inner.browser }

// GetPage returns the underlying rod page
func (s *OTPSessionExport) GetPage() *rod.Page { return s.inner.page }

// GetEmail returns the email used for this session
func (s *OTPSessionExport) GetEmail() string { return s.inner.email }

// Close closes the session
func (s *OTPSessionExport) Close() { s.inner.close() }

// EnterOTPAndComplete enters OTP code and completes login (EXACT same as Eclipse)
func (s *OTPSessionExport) EnterOTPAndComplete(code string) (accessToken, refreshToken, idToken, visitorID string, allCookies []map[string]interface{}, deviceFingerprint map[string]interface{}, err error) {
	return s.inner.enterOTPAndComplete(code)
}

// EnsureFingerprintsLoadedExport exposes the fingerprint loader
func EnsureFingerprintsLoadedExport(exeDir string) error {
	return ensureFingerprintsLoaded(exeDir)
}

// GetRandomRealFingerprintExport exposes the fingerprint getter
func GetRandomRealFingerprintExport(seed int) *RealFingerprint {
	return getRandomRealFingerprint(seed)
}
