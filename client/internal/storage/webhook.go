package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// WebhookConfig stores Discord webhook configuration
type WebhookConfig struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// WebhookStorage handles webhook configuration persistence
type WebhookStorage struct {
	configPath string
}

// NewWebhookStorage creates a new webhook storage manager
func NewWebhookStorage(baseDir string) (*WebhookStorage, error) {
	configDir := filepath.Join(baseDir, "config")

	// Create config directory if it doesn't exist
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %w", err)
	}

	return &WebhookStorage{
		configPath: filepath.Join(configDir, "webhook.json"),
	}, nil
}

// SaveWebhook saves webhook configuration to file
func (ws *WebhookStorage) SaveWebhook(url string, enabled bool) error {
	config := WebhookConfig{
		URL:     url,
		Enabled: enabled,
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal webhook config: %w", err)
	}

	if err := writeFileAtomic(ws.configPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write webhook config: %w", err)
	}

	return nil
}

// LoadWebhook loads webhook configuration from file
func (ws *WebhookStorage) LoadWebhook() (*WebhookConfig, error) {
	data, err := os.ReadFile(ws.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			// Return default config if file doesn't exist
			return &WebhookConfig{
				URL:     "",
				Enabled: false,
			}, nil
		}
		return nil, fmt.Errorf("failed to read webhook config: %w", err)
	}

	var config WebhookConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal webhook config: %w", err)
	}

	return &config, nil
}

// IsConfigured checks if webhook is configured and enabled
func (ws *WebhookStorage) IsConfigured() bool {
	config, err := ws.LoadWebhook()
	if err != nil {
		return false
	}
	return config.Enabled && config.URL != ""
}
