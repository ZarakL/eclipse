package storage

import (
	"context"
	"cookie-farmer-go/internal/config"
	"cookie-farmer-go/internal/fingerprint"
	"cookie-farmer-go/internal/sensor"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// RedisClient handles cookie storage in Redis
type RedisClient struct {
	client *redis.Client
	config *config.RedisConfig
	logger *zap.Logger
	ctx    context.Context
}

// CookieData represents a complete cookie entry with fingerprint and proxy
type CookieData struct {
	ID          string                  `json:"id"`
	Cookies     []*http.Cookie          `json:"cookies"`
	Fingerprint *fingerprint.Fingerprint `json:"fingerprint"`
	Proxy       *ProxyInfo              `json:"proxy"`
	SensorData  *sensor.SensorData      `json:"sensor_data"`
	Metadata    CookieMetadata          `json:"metadata"`
}

// ProxyInfo stores proxy information used during harvesting
type ProxyInfo struct {
	Host     string `json:"host"`
	Port     string `json:"port"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

// CookieMetadata stores additional cookie information
type CookieMetadata struct {
	QualityScore float64   `json:"quality_score"`
	CreatedAt    time.Time `json:"created_at"`
	LastUsed     time.Time `json:"last_used"`
	UsageCount   int       `json:"usage_count"`
	Source       string    `json:"source"`
}

// NewRedisClient creates a new Redis client
func NewRedisClient(cfg *config.RedisConfig, logger *zap.Logger) (*RedisClient, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		Password: cfg.Password,
		DB:       cfg.DB,
	})

	ctx := context.Background()

	// Test connection
	_, err := client.Ping(ctx).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to connect to Redis: %w", err)
	}

	logger.Info("Connected to Redis",
		zap.String("host", cfg.Host),
		zap.Int("port", cfg.Port),
		zap.Int("db", cfg.DB))

	return &RedisClient{
		client: client,
		config: cfg,
		logger: logger,
		ctx:    ctx,
	}, nil
}

// StoreCookie stores a cookie with its fingerprint and proxy
func (rc *RedisClient) StoreCookie(data *CookieData) error {
	// Generate ID if not provided
	if data.ID == "" {
		data.ID = uuid.New().String()
	}

	// Set creation time
	if data.Metadata.CreatedAt.IsZero() {
		data.Metadata.CreatedAt = time.Now()
	}

	// Serialize components
	cookiesJSON, err := json.Marshal(data.Cookies)
	if err != nil {
		return fmt.Errorf("failed to marshal cookies: %w", err)
	}

	fingerprintJSON, err := json.Marshal(data.Fingerprint)
	if err != nil {
		return fmt.Errorf("failed to marshal fingerprint: %w", err)
	}

	proxyJSON, err := json.Marshal(data.Proxy)
	if err != nil {
		return fmt.Errorf("failed to marshal proxy: %w", err)
	}

	sensorDataJSON, err := json.Marshal(data.SensorData)
	if err != nil {
		return fmt.Errorf("failed to marshal sensor data: %w", err)
	}

	// Store in Redis
	cookieKey := rc.config.CookiePrefix + data.ID
	metaKey := rc.config.CookiePrefix + data.ID + ":meta"

	pipe := rc.client.Pipeline()

	// Store cookie data hash with individual fields
	pipe.HSet(rc.ctx, cookieKey, map[string]interface{}{
		"id":          data.ID,
		"cookies":     string(cookiesJSON),
		"fingerprint": string(fingerprintJSON),
		"proxy":       string(proxyJSON),
		"shapeData":   string(sensorDataJSON), // SensorData contains Shape headers
	})
	pipe.Expire(rc.ctx, cookieKey, 7*24*time.Hour)

	// Store metadata hash (NO quality score)
	now := time.Now().UnixMilli()
	ttlMillis := int64(7 * 24 * 60 * 60 * 1000) // 7 days in milliseconds
	metadata := map[string]interface{}{
		"createdAt":      now,
		"expiresAt":      now + ttlMillis,
		"lastUsed":       int64(0),
		"usageCount":     int(0),
		"isActive":       true,
		"browserProfile": "chrome", // Default browser profile
		"cookieCount":    len(data.Cookies),
		"source":         "go-harvester",
		"version":        "1.0",
	}
	pipe.HSet(rc.ctx, metaKey, metadata)
	pipe.Expire(rc.ctx, metaKey, 7*24*time.Hour)

	// Quality index removed per user request

	_, err = pipe.Exec(rc.ctx)
	if err != nil {
		return fmt.Errorf("failed to store cookie: %w", err)
	}

	rc.logger.Info("Cookie stored successfully",
		zap.String("id", data.ID),
		zap.String("fingerprint_id", data.Fingerprint.ID))

	return nil
}

// GetBestCookie retrieves the highest quality cookie
func (rc *RedisClient) GetBestCookie(minQuality float64) (*CookieData, error) {
	// Get highest scoring cookie from sorted set
	result, err := rc.client.ZRevRangeByScoreWithScores(rc.ctx, rc.config.QualityIndex, &redis.ZRangeBy{
		Min:    fmt.Sprintf("%f", minQuality),
		Max:    "+inf",
		Offset: 0,
		Count:  1,
	}).Result()

	if err != nil {
		return nil, fmt.Errorf("failed to query quality index: %w", err)
	}

	if len(result) == 0 {
		return nil, fmt.Errorf("no cookies available with quality >= %f", minQuality)
	}

	cookieID := result[0].Member.(string)

	// Retrieve cookie data
	return rc.GetCookie(cookieID)
}

// GetCookie retrieves a cookie by ID
func (rc *RedisClient) GetCookie(id string) (*CookieData, error) {
	cookieKey := rc.config.CookiePrefix + id

	// Get cookie data
	jsonData, err := rc.client.HGet(rc.ctx, cookieKey, "data").Result()
	if err != nil {
		if err == redis.Nil {
			return nil, fmt.Errorf("cookie not found: %s", id)
		}
		return nil, fmt.Errorf("failed to get cookie: %w", err)
	}

	// Deserialize
	var data CookieData
	if err := json.Unmarshal([]byte(jsonData), &data); err != nil {
		return nil, fmt.Errorf("failed to unmarshal cookie data: %w", err)
	}

	return &data, nil
}

// MarkCookieUsed updates usage statistics for a cookie
func (rc *RedisClient) MarkCookieUsed(id string) error {
	cookieKey := rc.config.CookiePrefix + id

	// Increment usage count
	pipe := rc.client.Pipeline()
	pipe.HIncrBy(rc.ctx, cookieKey, "usage_count", 1)
	pipe.HSet(rc.ctx, cookieKey, "last_used", time.Now().Unix())

	_, err := pipe.Exec(rc.ctx)
	if err != nil {
		return fmt.Errorf("failed to mark cookie used: %w", err)
	}

	return nil
}

// GetPoolSize returns the number of cookies in the pool
func (rc *RedisClient) GetPoolSize() (int64, error) {
	count, err := rc.client.ZCard(rc.ctx, rc.config.QualityIndex).Result()
	if err != nil {
		return 0, fmt.Errorf("failed to get pool size: %w", err)
	}
	return count, nil
}

// CleanExpiredCookies removes expired cookies from the quality index
func (rc *RedisClient) CleanExpiredCookies() error {
	// Get all cookie IDs from quality index
	cookieIDs, err := rc.client.ZRange(rc.ctx, rc.config.QualityIndex, 0, -1).Result()
	if err != nil {
		return fmt.Errorf("failed to get cookie IDs: %w", err)
	}

	removed := 0
	for _, id := range cookieIDs {
		cookieKey := rc.config.CookiePrefix + id

		// Check if key exists
		exists, err := rc.client.Exists(rc.ctx, cookieKey).Result()
		if err != nil {
			continue
		}

		// If cookie data doesn't exist, remove from index
		if exists == 0 {
			rc.client.ZRem(rc.ctx, rc.config.QualityIndex, id)
			removed++
		}
	}

	if removed > 0 {
		rc.logger.Info("Cleaned expired cookies",
			zap.Int("removed", removed))
	}

	return nil
}

// calculateQualityScore calculates a quality score for the cookie
func (rc *RedisClient) calculateQualityScore(data *CookieData) float64 {
	score := 0.0

	// Base score for having cookies
	if len(data.Cookies) > 0 {
		score += 0.3
	}

	// Bonus for Shape-related cookies
	hasShapeCookie := false
	for _, cookie := range data.Cookies {
		if cookie.Name == "_abck" || cookie.Name == "bm_sz" {
			hasShapeCookie = true
			break
		}
	}
	if hasShapeCookie {
		score += 0.2
	}

	// Sensor data quality
	if data.SensorData != nil {
		score += data.SensorData.Quality * 0.3
	}

	// Bonus for having fingerprint
	if data.Fingerprint != nil {
		score += 0.2
	}

	// Cap at 1.0
	if score > 1.0 {
		score = 1.0
	}

	return score
}

// Close closes the Redis connection
func (rc *RedisClient) Close() error {
	return rc.client.Close()
}
