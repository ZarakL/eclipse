package redis

import (
	"context"
	"log"

	"github.com/go-redis/redis/v8"
	"eclipse-server/internal/hub"
)

type Subscriber struct {
	hub    *hub.Hub
	client *redis.Client
}

// NewSubscriber creates a new Redis subscriber with configurable address and password
func NewSubscriber(addr, password string, h *hub.Hub) *Subscriber {
	client := redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       0,
	})

	return &Subscriber{
		hub:    h,
		client: client,
	}
}

// Start subscribes to Redis channel and forwards messages to WebSocket hub
// Accepts context for graceful shutdown
func (s *Subscriber) Start(ctx context.Context) {
	// Test connection
	if err := s.client.Ping(ctx).Err(); err != nil {
		log.Printf("❌ Failed to connect to Redis: %v", err)
		return
	}

	log.Println("✅ Connected to Redis")

	pubsub := s.client.Subscribe(ctx, "stock_alerts:broadcast")
	defer pubsub.Close()

	log.Println("📡 Subscribed to Redis channel: stock_alerts:broadcast")

	// Wait for messages
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			log.Println("🛑 Redis subscriber shutting down...")
			return

		case msg, ok := <-ch:
			if !ok {
				log.Println("❌ Redis channel closed")
				return
			}

			log.Printf("📢 Received alert from Redis: %s", truncateLog(msg.Payload, 100))

			// Broadcast to ALL connected WebSocket clients
			s.hub.Broadcast <- []byte(msg.Payload)
		}
	}
}

// truncateLog truncates log messages for readability
func truncateLog(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
