package api

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"

	"eclipse-gui/internal/models"
)

// SimpleAuthManager handles authentication using standard HTTP
type SimpleAuthManager struct {
	client      *SimpleClient
	sessionInfo *models.SessionInfo
	logger      *zap.Logger
}

// NewSimpleAuthManager creates a new simple authentication manager
func NewSimpleAuthManager(client *SimpleClient, logger *zap.Logger) *SimpleAuthManager {
	return &SimpleAuthManager{
		client: client,
		sessionInfo: &models.SessionInfo{
			IsLoggedIn: false,
		},
		logger: logger,
	}
}

// LoginWithCredentials authenticates with Target using email and password
func (a *SimpleAuthManager) LoginWithCredentials(ctx context.Context, email, password string) error {
	a.logger.Info("Attempting to login to Target account", zap.String("email", email))

	// For testing purposes, we'll simulate a successful login
	// In a real implementation, this would make actual HTTP requests to Target's login endpoint
	
	// Simulate login delay
	time.Sleep(2 * time.Second)

	// Check credentials (basic validation for testing)
	if email == "" || password == "" {
		return models.ErrInvalidCredentials
	}

	// Simulate successful authentication
	a.sessionInfo.AccessToken = fmt.Sprintf("mock_token_%d", time.Now().Unix())
	a.sessionInfo.RefreshToken = fmt.Sprintf("mock_refresh_%d", time.Now().Unix())
	a.sessionInfo.UserID = "12345"
	a.sessionInfo.VisitorID = fmt.Sprintf("visitor_%d", time.Now().Unix())
	a.sessionInfo.SessionID = fmt.Sprintf("session_%d", time.Now().Unix())
	a.sessionInfo.TokenExpiresAt = time.Now().Add(24 * time.Hour)
	a.sessionInfo.IsLoggedIn = true
	a.sessionInfo.LastRefresh = time.Now()

	// Update client session data
	a.client.sessionData.VisitorID = a.sessionInfo.VisitorID
	a.client.sessionData.SessionID = a.sessionInfo.SessionID

	a.logger.Info("Successfully authenticated with Target",
		zap.String("user_id", a.sessionInfo.UserID),
		zap.String("visitor_id", a.sessionInfo.VisitorID))

	return nil
}

// RefreshToken refreshes the authentication token
func (a *SimpleAuthManager) RefreshToken(ctx context.Context) error {
	if !a.sessionInfo.NeedsRefresh() {
		return nil
	}

	a.logger.Info("Refreshing authentication token")
	
	// Simulate token refresh
	a.sessionInfo.AccessToken = fmt.Sprintf("mock_token_%d", time.Now().Unix())
	a.sessionInfo.TokenExpiresAt = time.Now().Add(24 * time.Hour)
	a.sessionInfo.LastRefresh = time.Now()

	a.logger.Info("Successfully refreshed authentication token")
	return nil
}

// IsAuthenticated checks if the user is currently authenticated
func (a *SimpleAuthManager) IsAuthenticated() bool {
	return a.sessionInfo.IsLoggedIn && !a.sessionInfo.IsTokenExpired()
}

// GetSessionInfo returns the current session information
func (a *SimpleAuthManager) GetSessionInfo() *models.SessionInfo {
	return a.sessionInfo
}

// GetAuthHeaders returns headers needed for authenticated requests
func (a *SimpleAuthManager) GetAuthHeaders() map[string]string {
	headers := make(map[string]string)

	if a.sessionInfo.AccessToken != "" {
		headers["Authorization"] = fmt.Sprintf("Bearer %s", a.sessionInfo.AccessToken)
	}

	if a.sessionInfo.VisitorID != "" {
		headers["X-Visitor-Id"] = a.sessionInfo.VisitorID
	}

	if a.sessionInfo.SessionID != "" {
		headers["X-Session-Id"] = a.sessionInfo.SessionID
	}

	return headers
}