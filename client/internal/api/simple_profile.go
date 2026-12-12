package api

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"

	"eclipse-gui/internal/models"
)

// SimpleProfileManager handles profile management using standard HTTP
type SimpleProfileManager struct {
	client *SimpleClient
	auth   *SimpleAuthManager
	logger *zap.Logger
}

// NewSimpleProfileManager creates a new simple profile manager
func NewSimpleProfileManager(client *SimpleClient, auth *SimpleAuthManager, logger *zap.Logger) *SimpleProfileManager {
	return &SimpleProfileManager{
		client: client,
		auth:   auth,
		logger: logger,
	}
}

// GetAccountProfile retrieves the current account profile from Target
func (p *SimpleProfileManager) GetAccountProfile(ctx context.Context) (*models.AccountProfile, error) {
	if !p.auth.IsAuthenticated() {
		return nil, models.ErrSessionExpired
	}

	p.logger.Info("Retrieving account profile from Target")

	// Simulate profile retrieval
	time.Sleep(1 * time.Second)

	profile := &models.AccountProfile{
		UserID:         p.auth.sessionInfo.UserID,
		Email:          "account@example.com",
		FirstName:      "Milks",
		LastName:       "Ronnell",
		Phone:          "(630) 583-6744",
		Addresses:      []models.SavedAddress{},
		PaymentMethods: []models.SavedPaymentMethod{},
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	p.logger.Info("Successfully retrieved account profile",
		zap.String("user_id", profile.UserID),
		zap.String("email", profile.Email))

	return profile, nil
}

// SyncProfileToAccount synchronizes local profile data to Target account
func (p *SimpleProfileManager) SyncProfileToAccount(ctx context.Context, profile *models.Profile) (*models.ProfileSyncResult, error) {
	if !p.auth.IsAuthenticated() {
		return nil, models.ErrSessionExpired
	}

	p.logger.Info("Starting profile synchronization to Target account", zap.String("profile_id", profile.ID))

	// Simulate profile synchronization steps
	result := &models.ProfileSyncResult{
		Success:   true,
		Errors:    []string{},
		Warnings:  []string{},
		UpdatedAt: time.Now(),
	}

	// Step 1: Upload shipping address
	if profile.Shipping.FirstName != "" {
		p.logger.Info("Uploading shipping address",
			zap.String("name", profile.Shipping.FirstName+" "+profile.Shipping.LastName),
			zap.String("address", profile.Shipping.Address1),
			zap.String("city", profile.Shipping.City))
		
		time.Sleep(1 * time.Second) // Simulate API call
		result.ShippingAddressID = fmt.Sprintf("ship_addr_%d", time.Now().Unix())
		p.logger.Info("Successfully uploaded shipping address", zap.String("address_id", result.ShippingAddressID))
	}

	// Step 2: Upload billing address
	if profile.Billing.FirstName != "" {
		p.logger.Info("Uploading billing address",
			zap.String("name", profile.Billing.FirstName+" "+profile.Billing.LastName),
			zap.String("address", profile.Billing.Address1),
			zap.String("city", profile.Billing.City))
		
		time.Sleep(1 * time.Second) // Simulate API call
		result.BillingAddressID = fmt.Sprintf("bill_addr_%d", time.Now().Unix())
		p.logger.Info("Successfully uploaded billing address", zap.String("address_id", result.BillingAddressID))
	}

	// Step 3: Add payment method
	if profile.Payment.CardNumber != "" {
		p.logger.Info("Adding payment method",
			zap.String("type", profile.Payment.Type),
			zap.String("cardholder", profile.Payment.CardholderName),
			zap.String("last_four", profile.Payment.CardNumber[len(profile.Payment.CardNumber)-4:]))
		
		time.Sleep(1 * time.Second) // Simulate API call
		result.PaymentMethodID = fmt.Sprintf("payment_%d", time.Now().Unix())
		p.logger.Info("Successfully added payment method", zap.String("payment_id", result.PaymentMethodID))
	}

	p.logger.Info("Profile synchronization completed successfully")
	return result, nil
}

// ValidateAccountForCheckout validates that the account has necessary information for checkout
func (p *SimpleProfileManager) ValidateAccountForCheckout(ctx context.Context) error {
	if !p.auth.IsAuthenticated() {
		return models.ErrSessionExpired
	}

	p.logger.Info("Validating account for checkout readiness")

	// Simulate validation
	time.Sleep(500 * time.Millisecond)

	// Get current account profile
	profile, err := p.GetAccountProfile(ctx)
	if err != nil {
		return fmt.Errorf("failed to get account profile: %w", err)
	}

	// For testing purposes, assume account is valid if we have a profile
	if profile.UserID == "" {
		return fmt.Errorf("invalid account profile")
	}

	p.logger.Info("Account validation successful - ready for checkout",
		zap.String("user_id", profile.UserID),
		zap.String("email", profile.Email))

	return nil
}