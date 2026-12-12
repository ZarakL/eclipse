# Eclipse Serverside Backend Documentation

**Version:** 1.0.0
**Last Updated:** 2026-01-25
**Production URL:** https://eclipse.monkeyluvr.com
**WebSocket Endpoint:** wss://eclipse.monkeyluvr.com/ws

---

## Table of Contents

1. [Overview & Architecture](#overview--architecture)
2. [Server Implementation](#server-implementation)
3. [Authentication & Security](#authentication--security)
4. [Connection Protocol](#connection-protocol)
5. [Message Formats](#message-formats)
6. [Redis Integration](#redis-integration)
7. [Deployment Guide](#deployment-guide)
8. [Client Integration](#client-integration)
9. [Monitoring & Health](#monitoring--health)
10. [Testing & Development](#testing--development)
11. [API Reference](#api-reference)
12. [Troubleshooting](#troubleshooting)

---

## Overview & Architecture

The Eclipse serverside backend is a WebSocket-based real-time monitoring system built in Go. It provides:

- Real-time stock alert broadcasting via WebSocket
- Whop API license validation with hardware binding
- Single-session enforcement per license
- Redis pub/sub bridge for alert distribution
- Auto-update notification system
- Health monitoring and client tracking

### System Architecture

```
┌─────────────────────┐
│  Eclipse GUI Client │
│   (Desktop App)     │
└──────────┬──────────┘
           │ WSS (TLS)
           ↓
┌─────────────────────┐
│  Cloudflare Tunnel  │
│   (SSL Termination) │
└──────────┬──────────┘
           │ WS
           ↓
┌─────────────────────┐
│  WebSocket Server   │
│    (Port 8080)      │
└─────┬───┬───┬───────┘
      │   │   │
      │   │   └──────→ ┌─────────────┐
      │   │            │  Whop API   │
      │   │            │  (License)  │
      │   │            └─────────────┘
      │   │
      │   └──────→ ┌─────────────┐
      │            │   Redis     │
      │            │ (Pub/Sub)   │
      │            └─────────────┘
      │
      └──────→ ┌─────────────────────┐
               │  Connected Clients  │
               │    (Broadcast)      │
               └─────────────────────┘
```

### Technology Stack

| Component | Technology | Version |
|-----------|-----------|---------|
| Language | Go | 1.21+ |
| WebSocket | gorilla/websocket | v1.5.0+ |
| Redis Client | go-redis/redis | v8.11+ |
| HTTP Server | net/http (stdlib) | - |
| Hardware ID | denisbrodbeck/machineid | v1.0.1 |
| Deployment | Windows Service / systemd | - |

### Component Relationships

```
main.go
├── Hub (internal/hub/hub.go)
│   ├── Client Management
│   ├── License Enforcement
│   └── Broadcast Channel
│
├── Handler (internal/hub/handler.go)
│   ├── WebSocket Upgrade
│   ├── Authentication Flow
│   └── Client Registration
│
├── WhopAuthManager (internal/auth/whop.go)
│   ├── CheckLicense (Read-Only)
│   ├── BindLicense (Write)
│   └── Hardware ID Generation
│
└── RedisSubscriber (internal/redis/subscriber.go)
    ├── Channel Subscription
    └── Message Forwarding
```

### Directory Structure

```
eclipse-server/
├── cmd/
│   └── server/
│       └── main.go              # Server entry point
├── internal/
│   ├── hub/
│   │   ├── hub.go              # WebSocket hub (client mgmt)
│   │   ├── client.go           # Client handlers (read/write pumps)
│   │   └── handler.go          # WebSocket upgrade & auth
│   ├── auth/
│   │   └── whop.go             # Whop API integration
│   └── redis/
│       └── subscriber.go       # Redis pub/sub bridge
├── .env                         # Environment configuration
├── .env.example                 # Example configuration
├── go.mod                       # Go module dependencies
└── go.sum                       # Dependency checksums
```

---

## Server Implementation

### Entry Point: main.go

The server initializes all components and starts the HTTP server with WebSocket support.

**Location:** `cmd/server/main.go`

#### Key Constants

```go
const ServerVersion = "1.0.0"
var CurrentGUIVersion = "2.0.0" // Updated when releasing new GUI
```

#### Initialization Sequence

1. **Load Environment Variables**
   ```go
   whopAPIKey := os.Getenv("WHOP_API_KEY")     // Required
   port := os.Getenv("PORT")                   // Default: 8080
   redisAddr := os.Getenv("REDIS_ADDR")        // Default: localhost:6379
   redisPassword := os.Getenv("REDIS_PASSWORD") // Optional
   ```

2. **Start WebSocket Hub**
   ```go
   h := hub.NewHub()
   go h.Run()
   ```

3. **Initialize Whop Authentication**
   ```go
   authMgr := auth.NewWhopAuthManager(whopAPIKey)
   ```

4. **Start Redis Subscriber**
   ```go
   redisSub := redis.NewSubscriber(redisAddr, redisPassword, h)
   go redisSub.Start(ctx)
   ```

5. **Setup HTTP Routes**
   - `/ws` - WebSocket endpoint
   - `/health` - Health check
   - `/api/version` - Version info for auto-updates
   - `/admin/broadcast-update` - Admin update broadcasts

#### HTTP Server Configuration

```go
server := &http.Server{
    Addr:         ":8080",
    Handler:      handler,
    ReadTimeout:  15 * time.Second,
    WriteTimeout: 15 * time.Second,
    IdleTimeout:  60 * time.Second,
}
```

#### Graceful Shutdown

The server handles SIGINT/SIGTERM signals for graceful shutdown:

```go
quit := make(chan os.Signal, 1)
signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
<-quit

// Cancel Redis context
cancelRedis()

// Graceful shutdown with 5 second timeout
shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
server.Shutdown(shutdownCtx)
```

### Hub Component: hub.go

The Hub manages all WebSocket client connections and enforces business rules.

**Location:** `internal/hub/hub.go`

#### Hub Structure

```go
type Hub struct {
    Clients        map[*Client]bool       // All connected clients
    activeLicenses map[string]*Client     // Track active licenses
    Broadcast      chan []byte            // Broadcast channel
    Register       chan *Client           // Client registration
    Unregister     chan *Client           // Client disconnection
    mu             sync.RWMutex           // Thread-safe access
}
```

#### Key Features

**1. Single-Session Enforcement**

The Hub ensures only one active connection per license key:

```go
// Check if license is already active
if _, exists := h.activeLicenses[client.LicenseKey]; exists {
    // Reject new connection
    errorMsg := map[string]interface{}{
        "type": "auth_response",
        "data": map[string]interface{}{
            "valid":   false,
            "message": "License already in use on another session.",
            "status":  "already_connected",
        },
    }
    client.Conn.WriteJSON(errorMsg)
    client.Conn.Close()
    return
}
```

**2. Client Registration**

When a client successfully authenticates:

```go
h.Clients[client] = true
h.activeLicenses[client.LicenseKey] = client
```

**3. Broadcasting**

Messages are broadcast to all connected clients:

```go
case message := <-h.Broadcast:
    h.mu.RLock()
    for client := range h.Clients {
        select {
        case client.Send <- message:
        default:
            close(client.Send)
            delete(h.Clients, client)
        }
    }
    h.mu.RUnlock()
```

### Client Component: client.go

Each connected WebSocket client has read and write pumps for bidirectional communication.

**Location:** `internal/hub/client.go`

#### Client Structure

```go
type Client struct {
    Hub        *Hub
    Conn       *websocket.Conn
    Send       chan []byte           // Buffered channel (256 messages)
    LicenseKey string
    MemberID   string
    HardwareID string
}
```

#### Heartbeat Configuration

```go
const (
    writeWait  = 10 * time.Second   // Time allowed to write a message
    pongWait   = 60 * time.Second   // Time allowed to read pong message
    pingPeriod = 54 * time.Second   // Send pings to peer (< pongWait)
)
```

#### Read Pump

Reads messages from the WebSocket connection:

```go
func (c *Client) ReadPump() {
    defer func() {
        c.Hub.Unregister <- c
        c.Conn.Close()
    }()

    c.Conn.SetReadDeadline(time.Now().Add(pongWait))
    c.Conn.SetPongHandler(func(string) error {
        c.Conn.SetReadDeadline(time.Now().Add(pongWait))
        return nil
    })

    for {
        _, message, err := c.Conn.ReadMessage()
        if err != nil {
            if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway) {
                log.Printf("WebSocket error: %v", err)
            }
            break
        }
        // Process message
    }
}
```

#### Write Pump

Sends messages to the WebSocket connection and handles heartbeat pings:

```go
func (c *Client) WritePump() {
    ticker := time.NewTicker(pingPeriod)
    defer func() {
        ticker.Stop()
        c.Conn.Close()
    }()

    for {
        select {
        case message, ok := <-c.Send:
            c.Conn.SetWriteDeadline(time.Now().Add(writeWait))
            if !ok {
                c.Conn.WriteMessage(websocket.CloseMessage, []byte{})
                return
            }
            if err := c.Conn.WriteMessage(websocket.TextMessage, message); err != nil {
                return
            }

        case <-ticker.C:
            c.Conn.SetWriteDeadline(time.Now().Add(writeWait))
            if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
                return
            }
        }
    }
}
```

### Handler Component: handler.go

Handles WebSocket upgrades and authentication flow.

**Location:** `internal/hub/handler.go`

#### WebSocket Upgrade

```go
var upgrader = websocket.Upgrader{
    CheckOrigin: func(r *http.Request) bool { return true },
    ReadBufferSize:  1024,
    WriteBufferSize: 1024,
}
```

#### Authentication Flow

See [Authentication & Security](#authentication--security) section for detailed flow.

---

## Authentication & Security

### Whop API Integration

The server uses Whop API for license validation and hardware binding.

**Location:** `internal/auth/whop.go`

#### Hardware ID Generation

Hardware ID is generated from CPU, BIOS, and platform information:

```go
func GetHardwareID() (string, error) {
    // Get machine ID (based on CPU + BIOS)
    machineID, err := machineid.ID()
    if err != nil {
        return "", fmt.Errorf("failed to get machine ID: %w", err)
    }

    // Add platform info for additional uniqueness
    platform := runtime.GOOS + "-" + runtime.GOARCH

    // Create MD5 hash
    hash := md5.Sum([]byte(machineID + platform))
    return fmt.Sprintf("%x", hash), nil
}
```

**Hardware ID Components:**
- CPU Serial Number
- BIOS Serial Number
- Operating System (GOOS)
- Architecture (GOARCH)

#### License Validation Flow

The authentication system uses a two-step approach:

1. **CheckLicense** (Read-Only) - GET request to check membership status
2. **BindLicense** (Write) - POST request to bind hardware ID

#### CheckLicense (Read-Only)

```go
func (w *WhopAuthManager) CheckLicense(licenseKey string, hardwareID string) (*LicenseStatus, error)
```

**Endpoint:** `GET https://api.whop.com/api/v2/memberships/{licenseKey}`

**Response Handling:**

```go
// Status 200 - Valid membership
if !membership.Valid {
    return &LicenseStatus{Valid: false, Status: "expired"}
}

// Check metadata
responseHWID, ok := membership.Metadata["hardware_id"].(string)

if !ok || responseHWID == "" {
    // Empty metadata = reset or first activation
    return &LicenseStatus{
        Valid:      false,
        Status:     "reset_required",
        StatusCode: 400,
        Message:    "License was reset. Please re-enter your license key.",
    }
}

if responseHWID != hardwareID {
    // Hardware ID mismatch
    return &LicenseStatus{
        Valid:      false,
        Status:     "metadata_mismatch",
        StatusCode: 400,
        Message:    "License already activated on another PC.",
    }
}

// Success
return &LicenseStatus{Valid: true, StatusCode: 200}
```

#### BindLicense (Write)

```go
func (w *WhopAuthManager) BindLicense(licenseKey string, hardwareID string) (*LicenseStatus, error)
```

**Endpoint:** `POST https://api.whop.com/api/v2/memberships/{licenseKey}/validate_license`

**Request Body:**

```json
{
  "metadata": {
    "hardware_id": "abc123..."
  }
}
```

**Response Handling:**

```go
// Status 201 - Successfully bound
if responseHWID != hardwareID {
    return &LicenseStatus{
        Valid:      false,
        Status:     "metadata_mismatch",
        StatusCode: 400,
    }
}

return &LicenseStatus{
    Valid:      true,
    Status:     membership.Status,
    StatusCode: 200,
    MemberID:   membership.ID,
}
```

### Reset Detection Mechanism

The server detects if a user has reset their license from Whop:

```go
// Extract is_saved_key flag from client
isSavedKey, _ := authMsg.Data["is_saved_key"].(bool)

// Check license metadata
if checkStatus.Status == "reset_required" {
    if isSavedKey {
        // RESET DETECTED: User had saved key, but metadata is empty
        log.Printf("⚠️  License reset detected")
        sendAuthResponse(conn, checkStatus) // Return 400
        conn.Close()
        return
    } else {
        // FIRST ACTIVATION: User just entered key, metadata is empty
        log.Printf("✨ First activation - binding license")
        bindStatus, err := authMgr.BindLicense(licenseKey, hardwareID)
        // ... handle bind result
    }
}
```

**Reset Detection Logic:**

| Condition | is_saved_key | Metadata Status | Action |
|-----------|--------------|-----------------|--------|
| First Activation | `false` | Empty | Bind hardware ID |
| Normal Login | `true` | Has hardware_id | Validate match |
| Reset Detected | `true` | Empty | Reject with 400 |
| Hardware Mismatch | Any | Different hardware_id | Reject with 400 |

### Single-Session Enforcement

Only one active WebSocket connection is allowed per license:

```go
// In Hub.Run() - Register case
if _, exists := h.activeLicenses[client.LicenseKey]; exists {
    // License already connected - reject
    errorMsg := map[string]interface{}{
        "type": "auth_response",
        "data": map[string]interface{}{
            "valid":   false,
            "message": "License already in use on another session.",
            "status":  "already_connected",
        },
    }
    client.Conn.WriteJSON(errorMsg)
    client.Conn.Close()
    return
}
```

**Security Benefits:**
- Prevents license sharing
- Enforces concurrent session limits
- Reduces server load per license

### Authentication Flow Diagram

```
┌─────────────────────────────────────────────────────────────┐
│                     Client Connects                         │
└──────────────────────┬──────────────────────────────────────┘
                       │
                       ↓
           ┌───────────────────────┐
           │  Send auth message    │
           │  {                    │
           │    type: "auth",      │
           │    license_key: "...", │
           │    data: {             │
           │      hardware_id: "...",│
           │      is_saved_key: bool│
           │    }                   │
           │  }                    │
           └───────────┬───────────┘
                       │
                       ↓
           ┌───────────────────────┐
           │  CheckLicense (GET)   │
           │  Read Whop metadata   │
           └───────────┬───────────┘
                       │
                       ↓
        ┌──────────────┴──────────────┐
        │   Is metadata empty?        │
        └──┬──────────────────────┬───┘
           │ YES                  │ NO
           ↓                      ↓
  ┌────────────────┐    ┌────────────────┐
  │ is_saved_key?  │    │ Compare HWID   │
  └───┬────────┬───┘    └────┬───────┬───┘
      │ TRUE   │ FALSE       │ MATCH │ MISMATCH
      ↓        ↓             ↓       ↓
  ┌─────┐  ┌───────┐    ┌──────┐  ┌─────────┐
  │RESET│  │ BIND  │    │ACCEPT│  │ REJECT  │
  │ 400 │  │ HWID  │    │ 200  │  │  400    │
  └─────┘  └───┬───┘    └──────┘  └─────────┘
               │
               ↓
          ┌────────┐
          │ ACCEPT │
          │  201   │
          └────────┘
```

---

## Connection Protocol

### WebSocket Handshake

**Client Request:**

```
GET /ws HTTP/1.1
Host: eclipse.monkeyluvr.com
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==
Sec-WebSocket-Version: 13
```

**Server Response:**

```
HTTP/1.1 101 Switching Protocols
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=
```

### Message Types

The server supports the following message types:

| Type | Direction | Purpose |
|------|-----------|---------|
| `auth` | Client → Server | Authenticate with license key |
| `auth_response` | Server → Client | Authentication result |
| `stock_alert` | Server → Client | Real-time stock notification |
| `update_notification` | Server → Client | GUI update available |
| Ping/Pong | Bidirectional | WebSocket heartbeat |

### Authentication Sequence

**Step 1: Client sends auth message (10s timeout)**

```json
{
  "type": "auth",
  "license_key": "mem_xxxxxxxxx",
  "data": {
    "hardware_id": "abc123def456...",
    "is_saved_key": true
  },
  "timestamp": "2026-01-25T10:30:00Z"
}
```

**Step 2: Server validates license**

```
CheckLicense(license_key, hardware_id)
  ↓
Metadata empty + is_saved_key=false → BindLicense()
Metadata empty + is_saved_key=true  → REJECT (reset)
Metadata matches hardware_id        → ACCEPT
Metadata mismatch                   → REJECT
```

**Step 3: Server responds**

**Success Response (200):**

```json
{
  "type": "auth_response",
  "data": {
    "valid": true,
    "status": "active",
    "status_code": 200,
    "message": "License valid",
    "member_id": "mem_xxxxxxxxx"
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

**Failure Response (400):**

```json
{
  "type": "auth_response",
  "data": {
    "valid": false,
    "status": "reset_required",
    "status_code": 400,
    "message": "License was reset. Please re-enter your license key.",
    "member_id": ""
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

**Step 4: Connection established**

After successful authentication:
- Client is registered in Hub
- Read/Write pumps start
- Heartbeat ping/pong begins (54s interval)
- Client starts receiving broadcasts

### Heartbeat Protocol

**Timing:**
- Server sends Ping every 54 seconds
- Client must respond with Pong within 60 seconds
- If no Pong received, connection is closed

**Implementation:**

```go
// Client.WritePump() sends Ping
case <-ticker.C:
    c.Conn.SetWriteDeadline(time.Now().Add(writeWait))
    if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
        return // Connection dead
    }

// Client.ReadPump() handles Pong
c.Conn.SetPongHandler(func(string) error {
    c.Conn.SetReadDeadline(time.Now().Add(pongWait))
    return nil
})
```

### Error Handling

**Connection Errors:**

| Error Condition | Server Action | Client Receives |
|----------------|---------------|-----------------|
| Invalid auth message | Close connection | Connection closed |
| Missing hardware_id | Close connection | Connection closed |
| License expired/invalid | Send auth_response + close | 403 error |
| Hardware mismatch | Send auth_response + close | 400 error |
| License already connected | Send error + close | "already_connected" |
| Heartbeat timeout | Close connection | Connection closed |

**Reconnection Logic:**

Clients should implement exponential backoff:

```
Initial delay: 1s
Max delay: 30s
Backoff factor: 2x

Attempt 1: 1s delay
Attempt 2: 2s delay
Attempt 3: 4s delay
Attempt 4: 8s delay
Attempt 5: 16s delay
Attempt 6+: 30s delay
```

---

## Message Formats

### Auth Message (Client → Server)

**Type:** `auth`

```json
{
  "type": "auth",
  "license_key": "mem_xxxxxxxxx",
  "data": {
    "hardware_id": "abc123def456789...",
    "is_saved_key": true
  },
  "timestamp": "2026-01-25T10:30:00Z"
}
```

**Fields:**
- `type` (string): Always "auth"
- `license_key` (string): Whop membership ID (starts with "mem_")
- `data.hardware_id` (string): MD5 hash of machine ID + platform
- `data.is_saved_key` (boolean): True if license was previously saved
- `timestamp` (string): ISO 8601 timestamp

### Auth Response Message (Server → Client)

**Type:** `auth_response`

**Success (200):**

```json
{
  "type": "auth_response",
  "data": {
    "valid": true,
    "status": "active",
    "status_code": 200,
    "message": "License valid",
    "member_id": "mem_xxxxxxxxx"
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

**Reset Detected (400):**

```json
{
  "type": "auth_response",
  "data": {
    "valid": false,
    "status": "reset_required",
    "status_code": 400,
    "message": "License was reset. Please re-enter your license key.",
    "member_id": ""
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

**Hardware Mismatch (400):**

```json
{
  "type": "auth_response",
  "data": {
    "valid": false,
    "status": "metadata_mismatch",
    "status_code": 400,
    "message": "License already activated on another PC. Reset from Whop account to move.",
    "member_id": ""
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

**License Expired (403):**

```json
{
  "type": "auth_response",
  "data": {
    "valid": false,
    "status": "expired",
    "status_code": 403,
    "message": "Subscription expired or cancelled",
    "member_id": ""
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

**Invalid License (404):**

```json
{
  "type": "auth_response",
  "data": {
    "valid": false,
    "status": "invalid",
    "status_code": 404,
    "message": "Invalid license key",
    "member_id": ""
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

**Already Connected:**

```json
{
  "type": "auth_response",
  "data": {
    "valid": false,
    "status": "already_connected",
    "message": "License already in use on another session. Disconnect the other session first."
  },
  "timestamp": "2026-01-25T10:30:01Z"
}
```

### Stock Alert Message (Server → Client)

**Type:** `stock_alert`

Forwarded from Redis pub/sub channel:

```json
{
  "type": "stock_alert",
  "data": {
    "product_name": "Example Product",
    "store": "target",
    "url": "https://example.com/product",
    "price": "$99.99",
    "stock_status": "in_stock",
    "alert_time": "2026-01-25T10:35:00Z"
  },
  "timestamp": "2026-01-25T10:35:00Z"
}
```

**Note:** The exact format depends on what the Python scraper publishes to Redis. The server forwards messages verbatim.

### Update Notification Message (Server → Client)

**Type:** `update_notification`

Sent when admin broadcasts a new GUI version:

```json
{
  "type": "update_notification",
  "data": {
    "version": "2.1.0",
    "required": false,
    "changelog": "Added new monitoring features, fixed bugs",
    "download_url_windows": "https://github.com/ZarakL/target-bot/releases/download/v2.1.0/eclipse-gui.exe",
    "download_url_macos": "https://github.com/ZarakL/target-bot/releases/download/v2.1.0/Eclipse.app.zip"
  },
  "timestamp": "2026-01-25T11:00:00Z"
}
```

**Fields:**
- `version` (string): New version number (semver)
- `required` (boolean): Whether update is mandatory
- `changelog` (string): Description of changes
- `download_url_windows` (string): Windows .exe download link
- `download_url_macos` (string): macOS .app.zip download link

---

## Redis Integration

### Redis Pub/Sub Bridge

The server subscribes to Redis channels and forwards messages to WebSocket clients.

**Location:** `internal/redis/subscriber.go`

#### Configuration

```go
client := redis.NewClient(&redis.Options{
    Addr:     "localhost:6379",     // Redis server address
    Password: "",                    // Optional password
    DB:       0,                     // Database number
})
```

#### Channel Subscription

**Channel:** `stock_alerts:broadcast`

```go
pubsub := s.client.Subscribe(ctx, "stock_alerts:broadcast")
defer pubsub.Close()

ch := pubsub.Channel()
for {
    select {
    case <-ctx.Done():
        return // Graceful shutdown

    case msg, ok := <-ch:
        if !ok {
            return // Channel closed
        }

        // Forward to WebSocket clients
        s.hub.Broadcast <- []byte(msg.Payload)
    }
}
```

#### Stock Alert Flow

```
Python Scraper
    ↓
[Detects Stock]
    ↓
PUBLISH to Redis channel "stock_alerts:broadcast"
    ↓
Redis Server
    ↓
Server subscribes to channel
    ↓
Receives JSON message
    ↓
hub.Broadcast <- message
    ↓
All connected WebSocket clients receive alert
```

#### Connection Management

The Redis subscriber handles:
- **Initial connection**: Ping test on startup
- **Graceful shutdown**: Context cancellation
- **Error handling**: Connection failures logged

**Startup:**

```go
if err := s.client.Ping(ctx).Err(); err != nil {
    log.Printf("❌ Failed to connect to Redis: %v", err)
    return
}
log.Println("✅ Connected to Redis")
```

**Shutdown:**

```go
// In main.go
ctx, cancelRedis := context.WithCancel(context.Background())
defer cancelRedis()

// Signal handler
<-quit
cancelRedis() // Stop Redis subscriber
```

#### Publishing Test Alerts

For testing, publish directly to Redis:

```bash
# Using redis-cli
redis-cli PUBLISH stock_alerts:broadcast '{"type":"stock_alert","data":{"product":"Test","store":"target"},"timestamp":"2026-01-25T10:00:00Z"}'
```

```python
# Using Python redis client
import redis
import json
from datetime import datetime

r = redis.Redis(host='localhost', port=6379)
alert = {
    "type": "stock_alert",
    "data": {
        "product_name": "Test Product",
        "store": "target",
        "url": "https://example.com",
        "price": "$99.99"
    },
    "timestamp": datetime.now().isoformat()
}
r.publish("stock_alerts:broadcast", json.dumps(alert))
```

---

## Deployment Guide

### Environment Configuration

#### .env File

Create a `.env` file in the project root:

```bash
# Whop API Key (required)
# Get from: https://whop.com/dashboard/settings/developer
WHOP_API_KEY=YOUR_WHOP_API_KEY

# Server port (optional, defaults to 8080)
PORT=8080

# Redis configuration (optional)
REDIS_ADDR=localhost:6379
REDIS_PASSWORD=

# Admin token for update broadcasts (required)
# Generate with: openssl rand -hex 32
ADMIN_TOKEN=generate_secure_random_token_here
```

#### Environment Variables

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `WHOP_API_KEY` | Yes | - | Whop API key for license validation |
| `PORT` | No | 8080 | HTTP server port |
| `REDIS_ADDR` | No | localhost:6379 | Redis server address |
| `REDIS_PASSWORD` | No | (empty) | Redis password if required |
| `ADMIN_TOKEN` | Yes | - | Token for admin endpoints |

### Building the Server

#### Prerequisites

- Go 1.21 or higher
- Git (for dependencies)

#### Build Commands

```bash
# Navigate to server directory
cd eclipse-server

# Download dependencies
go mod download

# Build for Windows
GOOS=windows GOARCH=amd64 go build -o eclipse-server.exe cmd/server/main.go

# Build for Linux
GOOS=linux GOARCH=amd64 go build -o eclipse-server cmd/server/main.go

# Build for macOS
GOOS=darwin GOARCH=amd64 go build -o eclipse-server-mac cmd/server/main.go
```

#### Build Flags

For production builds, use optimization flags:

```bash
go build -ldflags="-s -w" -o eclipse-server cmd/server/main.go
```

- `-s`: Strip symbol table
- `-w`: Strip DWARF debugging information
- Result: Smaller binary size

### Windows Deployment

#### Method 1: Windows Service (NSSM)

**Install NSSM:**

```powershell
# Download NSSM from: https://nssm.cc/download
# Or install via Chocolatey:
choco install nssm
```

**Create Service:**

```powershell
# Install service
nssm install EclipseServer "C:\path\to\eclipse-server.exe"

# Configure working directory
nssm set EclipseServer AppDirectory "C:\path\to\eclipse-server"

# Configure environment file
nssm set EclipseServer AppEnvironmentExtra :< "C:\path\to\.env"

# Set service to auto-start
nssm set EclipseServer Start SERVICE_AUTO_START

# Start service
nssm start EclipseServer
```

**Service Management:**

```powershell
# Check status
nssm status EclipseServer

# Stop service
nssm stop EclipseServer

# Restart service
nssm restart EclipseServer

# Remove service
nssm remove EclipseServer confirm
```

**View Logs:**

```powershell
# Configure stdout/stderr logging
nssm set EclipseServer AppStdout "C:\path\to\logs\eclipse-server.log"
nssm set EclipseServer AppStderr "C:\path\to\logs\eclipse-server-error.log"

# View logs
Get-Content "C:\path\to\logs\eclipse-server.log" -Wait
```

#### Method 2: PowerShell Startup Script

Create `start-eclipse-server.ps1`:

```powershell
# Set environment variables
$env:WHOP_API_KEY = "apik_your_key_here"
$env:PORT = "8080"
$env:REDIS_ADDR = "localhost:6379"
$env:ADMIN_TOKEN = "your_admin_token"

# Start server
cd "C:\path\to\eclipse-server"
.\eclipse-server.exe
```

**Add to Windows Startup:**

1. Open `shell:startup` in Run dialog
2. Create shortcut to PowerShell script
3. Set to run minimized

### Linux Deployment

#### systemd Service

Create `/etc/systemd/system/eclipse-server.service`:

```ini
[Unit]
Description=Eclipse WebSocket Server
After=network.target redis.service

[Service]
Type=simple
User=eclipse
Group=eclipse
WorkingDirectory=/opt/eclipse-server
EnvironmentFile=/opt/eclipse-server/.env
ExecStart=/opt/eclipse-server/eclipse-server
Restart=always
RestartSec=10
StandardOutput=journal
StandardError=journal

# Security hardening
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/eclipse-server/logs

[Install]
WantedBy=multi-user.target
```

**Service Management:**

```bash
# Reload systemd
sudo systemctl daemon-reload

# Enable service (start on boot)
sudo systemctl enable eclipse-server

# Start service
sudo systemctl start eclipse-server

# Check status
sudo systemctl status eclipse-server

# View logs
sudo journalctl -u eclipse-server -f

# Restart service
sudo systemctl restart eclipse-server

# Stop service
sudo systemctl stop eclipse-server
```

### SSL/TLS Configuration

#### Option 1: Cloudflare Tunnel (Recommended)

**Advantages:**
- Free SSL/TLS termination
- DDoS protection
- No port forwarding required
- Easy setup

**Setup:**

```bash
# Install cloudflared
# Windows: Download from https://github.com/cloudflare/cloudflared/releases
# Linux: wget https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64

# Authenticate
cloudflared tunnel login

# Create tunnel
cloudflared tunnel create eclipse-server

# Configure tunnel (config.yml)
tunnel: eclipse-server
credentials-file: /path/to/credentials.json

ingress:
  - hostname: eclipse.monkeyluvr.com
    service: http://localhost:8080
  - service: http_status:404

# Run tunnel
cloudflared tunnel run eclipse-server
```

**DNS Configuration:**

Add CNAME record in Cloudflare:
```
eclipse.monkeyluvr.com CNAME <tunnel-id>.cfargotunnel.com
```

#### Option 2: Nginx Reverse Proxy

**Install Nginx:**

```bash
sudo apt install nginx certbot python3-certbot-nginx
```

**Nginx Configuration** (`/etc/nginx/sites-available/eclipse-server`):

```nginx
upstream eclipse_server {
    server localhost:8080;
}

server {
    listen 80;
    server_name eclipse.monkeyluvr.com;

    # Redirect HTTP to HTTPS
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name eclipse.monkeyluvr.com;

    # SSL certificates (managed by Certbot)
    ssl_certificate /etc/letsencrypt/live/eclipse.monkeyluvr.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/eclipse.monkeyluvr.com/privkey.pem;

    # SSL configuration
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_ciphers HIGH:!aNULL:!MD5;
    ssl_prefer_server_ciphers on;

    # WebSocket endpoint
    location /ws {
        proxy_pass http://eclipse_server;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # Timeouts
        proxy_connect_timeout 60s;
        proxy_send_timeout 60s;
        proxy_read_timeout 60s;
    }

    # HTTP endpoints
    location / {
        proxy_pass http://eclipse_server;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

**Enable and Start:**

```bash
# Enable site
sudo ln -s /etc/nginx/sites-available/eclipse-server /etc/nginx/sites-enabled/

# Test configuration
sudo nginx -t

# Obtain SSL certificate
sudo certbot --nginx -d eclipse.monkeyluvr.com

# Restart Nginx
sudo systemctl restart nginx
```

#### Option 3: IIS Reverse Proxy (Windows)

**Install URL Rewrite and ARR:**

1. Install IIS URL Rewrite Module
2. Install Application Request Routing (ARR)
3. Enable ARR proxy

**IIS Configuration:**

```xml
<configuration>
  <system.webServer>
    <rewrite>
      <rules>
        <rule name="WebSocket" stopProcessing="true">
          <match url="ws" />
          <action type="Rewrite" url="http://localhost:8080/{R:0}" />
          <serverVariables>
            <set name="HTTP_SEC_WEBSOCKET_EXTENSIONS" value="" />
          </serverVariables>
        </rule>
        <rule name="HTTP to HTTPS" stopProcessing="true">
          <match url="(.*)" />
          <conditions>
            <add input="{HTTPS}" pattern="off" />
          </conditions>
          <action type="Redirect" url="https://{HTTP_HOST}/{R:1}" redirectType="Permanent" />
        </rule>
      </rules>
    </rewrite>
    <webSocket enabled="true" />
  </system.webServer>
</configuration>
```

### Firewall Configuration

#### Windows Firewall

```powershell
# Allow inbound on port 8080
New-NetFirewallRule -DisplayName "Eclipse Server" -Direction Inbound -LocalPort 8080 -Protocol TCP -Action Allow

# Remove rule
Remove-NetFirewallRule -DisplayName "Eclipse Server"
```

#### Linux (ufw)

```bash
# Allow port 8080
sudo ufw allow 8080/tcp

# Allow Nginx (if using reverse proxy)
sudo ufw allow 'Nginx Full'

# Check status
sudo ufw status
```

#### Linux (iptables)

```bash
# Allow port 8080
sudo iptables -A INPUT -p tcp --dport 8080 -j ACCEPT

# Save rules
sudo iptables-save | sudo tee /etc/iptables/rules.v4
```

### Production Deployment Checklist

- [ ] Environment variables configured in `.env`
- [ ] Whop API key obtained and tested
- [ ] Redis server running and accessible
- [ ] Admin token generated (32+ characters)
- [ ] Server binary compiled for target platform
- [ ] Service configured (NSSM/systemd)
- [ ] SSL/TLS configured (Cloudflare/Nginx/IIS)
- [ ] Firewall rules configured
- [ ] Health endpoint accessible: `/health`
- [ ] WebSocket endpoint accessible: `/ws`
- [ ] Version API endpoint accessible: `/api/version`
- [ ] Logs directory created with write permissions
- [ ] Graceful shutdown tested (SIGTERM/SIGINT)
- [ ] Auto-restart on failure configured
- [ ] Monitoring/alerting configured
- [ ] DNS records pointing to server
- [ ] Backup strategy in place

---

## Client Integration

### Client Connection Flow

```
1. Client starts → Connect to wss://eclipse.monkeyluvr.com/ws
2. WebSocket handshake (TLS via Cloudflare)
3. Send auth message within 10 seconds
4. Wait for auth_response
5. If valid → Start heartbeat, listen for alerts
6. If invalid → Display error, retry or prompt user
```

### Client Implementation Example (Go)

**Location:** `eclipse-gui/internal/server/client.go`

```go
type ServerClient struct {
    conn        *websocket.Conn
    licenseKey  string
    hardwareID  string
    alertChan   chan Alert
    updateChan  chan Update
    connected   bool
    mu          sync.RWMutex
}

func (c *ServerClient) Connect(url string) error {
    // Connect with 10s handshake timeout
    dialer := websocket.Dialer{
        HandshakeTimeout: 10 * time.Second,
    }

    conn, _, err := dialer.Dial(url, nil)
    if err != nil {
        return fmt.Errorf("connection failed: %w", err)
    }

    c.conn = conn

    // Send auth message
    authMsg := Message{
        Type:       "auth",
        LicenseKey: c.licenseKey,
        Data: map[string]interface{}{
            "hardware_id":  c.hardwareID,
            "is_saved_key": c.isSavedKey(),
        },
        Timestamp: time.Now(),
    }

    if err := conn.WriteJSON(authMsg); err != nil {
        conn.Close()
        return fmt.Errorf("failed to send auth: %w", err)
    }

    // Wait for auth response (10s timeout)
    conn.SetReadDeadline(time.Now().Add(10 * time.Second))

    var authResponse Message
    if err := conn.ReadJSON(&authResponse); err != nil {
        conn.Close()
        return fmt.Errorf("failed to read auth response: %w", err)
    }

    // Check if valid
    valid, _ := authResponse.Data["valid"].(bool)
    if !valid {
        message, _ := authResponse.Data["message"].(string)
        conn.Close()
        return fmt.Errorf("authentication failed: %s", message)
    }

    // Success - remove read deadline
    conn.SetReadDeadline(time.Time{})

    c.mu.Lock()
    c.connected = true
    c.mu.Unlock()

    // Start message handlers
    go c.readPump()
    go c.writePump()

    return nil
}

func (c *ServerClient) readPump() {
    defer func() {
        c.conn.Close()
        c.mu.Lock()
        c.connected = false
        c.mu.Unlock()
    }()

    for {
        var msg Message
        if err := c.conn.ReadJSON(&msg); err != nil {
            if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway) {
                log.Printf("WebSocket error: %v", err)
            }
            return
        }

        // Handle message types
        switch msg.Type {
        case "stock_alert":
            // Parse and send to alert channel
            alert := parseAlert(msg.Data)
            c.alertChan <- alert

        case "update_notification":
            // Parse and send to update channel
            update := parseUpdate(msg.Data)
            c.updateChan <- update
        }
    }
}

func (c *ServerClient) writePump() {
    ticker := time.NewTicker(54 * time.Second)
    defer ticker.Stop()

    for {
        select {
        case <-ticker.C:
            // Server sends pings, we respond with pongs
            // Gorilla WebSocket handles this automatically
        }
    }
}
```

### Alert Subscription

After authentication, clients automatically receive all broadcasts:

```go
// In client code
for alert := range client.AlertChannel() {
    // Display alert to user
    fmt.Printf("Stock Alert: %s - %s\n", alert.ProductName, alert.Store)
    showNotification(alert)
}
```

### Update Notifications

Handle update notifications:

```go
for update := range client.UpdateChannel() {
    if update.Version != currentVersion {
        // Prompt user to update
        showUpdateDialog(update)
    }
}
```

### Reconnection Logic

Implement exponential backoff for reconnections:

```go
func (c *ServerClient) ConnectWithRetry(url string, maxRetries int) error {
    backoff := time.Second
    maxBackoff := 30 * time.Second

    for i := 0; i < maxRetries; i++ {
        if i > 0 {
            log.Printf("Retry attempt %d after %v", i, backoff)
            time.Sleep(backoff)
            backoff *= 2
            if backoff > maxBackoff {
                backoff = maxBackoff
            }
        }

        if err := c.Connect(url); err == nil {
            log.Println("Connected successfully")
            return nil
        } else {
            log.Printf("Connection failed: %v", err)
        }
    }

    return fmt.Errorf("failed to connect after %d attempts", maxRetries)
}
```

### Error Handling

**Authentication Errors:**

| Status Code | Status | Client Action |
|------------|--------|---------------|
| 200 | valid | Proceed normally |
| 400 | reset_required | Prompt user to re-enter key |
| 400 | metadata_mismatch | Show "activated on another PC" error |
| 403 | expired | Show "subscription expired" error |
| 404 | invalid | Show "invalid license key" error |
| - | already_connected | Show "already connected" error, offer to disconnect |

**Connection Errors:**

```go
switch {
case errors.Is(err, websocket.ErrBadHandshake):
    // Server unreachable or misconfigured
    return "Unable to connect to server. Please check your internet connection."

case errors.Is(err, context.DeadlineExceeded):
    // Timeout
    return "Connection timeout. Please try again."

default:
    // Generic error
    return "Connection failed. Please try again later."
}
```

### Client State Management

Track connection state for UI:

```go
type ConnectionState int

const (
    Disconnected ConnectionState = iota
    Connecting
    Authenticating
    Connected
    Reconnecting
)

func (c *ServerClient) GetState() ConnectionState {
    c.mu.RLock()
    defer c.mu.RUnlock()
    return c.state
}

// Update UI based on state
switch client.GetState() {
case Disconnected:
    statusLabel.SetText("Disconnected")
case Connecting:
    statusLabel.SetText("Connecting...")
case Authenticating:
    statusLabel.SetText("Authenticating...")
case Connected:
    statusLabel.SetText("Connected")
case Reconnecting:
    statusLabel.SetText("Reconnecting...")
}
```

---

## Monitoring & Health

### Health Check Endpoint

**Endpoint:** `GET /health`

**Response:**

```json
{
  "status": "ok",
  "version": "1.0.0",
  "clients": 42
}
```

**Usage:**

```bash
# Check server health
curl https://eclipse.monkeyluvr.com/health

# With monitoring tools
curl -f https://eclipse.monkeyluvr.com/health || alert "Server down"
```

**Monitoring Integration:**

```bash
# UptimeRobot HTTP monitoring
# Check every 5 minutes
# Alert if status != 200

# Pingdom
# Monitor /health endpoint
# Alert if response time > 5s or status != 200

# Custom monitoring script
while true; do
  if ! curl -sf https://eclipse.monkeyluvr.com/health > /dev/null; then
    echo "$(date): Server health check failed" >> health.log
    # Send alert (email, Slack, etc.)
  fi
  sleep 300 # 5 minutes
done
```

### Logging System

**Log Levels:**

- `🚀` Server startup/shutdown
- `✅` Success operations
- `❌` Errors and failures
- `⚠️` Warnings
- `📋` Information
- `🔍` Debug/verbose
- `📢` Broadcasts

**Example Log Output:**

```
2026-01-25 10:30:00 🚀 Eclipse WebSocket Server v1.0.0
2026-01-25 10:30:00 ✅ Whop API key loaded
2026-01-25 10:30:00 ✅ WebSocket hub started
2026-01-25 10:30:00 ✅ Whop authentication initialized
2026-01-25 10:30:00 ✅ Redis subscriber started (addr: localhost:6379)
2026-01-25 10:30:00 📡 Subscribed to Redis channel: stock_alerts:broadcast
2026-01-25 10:30:00 🚀 Server listening on :8080
2026-01-25 10:30:15 🔍 Checking license for hardware_id=abc123..., is_saved_key=true
2026-01-25 10:30:16 📋 CheckLicense result: status=active, code=200, valid=true
2026-01-25 10:30:16 ✅ License validated: mem_xxxxxxxxx
2026-01-25 10:30:16 ✅ Client connected (License: mem_xxxxx..., HWID: abc123..., Total: 1)
2026-01-25 10:35:00 📢 Received alert from Redis: {"type":"stock_alert","data":...}
2026-01-25 10:40:00 ❌ Client disconnected (License: mem_xxxxx..., Total: 0)
```

**Log Rotation:**

```bash
# Using logrotate (Linux)
# /etc/logrotate.d/eclipse-server
/var/log/eclipse-server/*.log {
    daily
    rotate 7
    compress
    delaycompress
    missingok
    notifempty
    create 0644 eclipse eclipse
}
```

**Windows Event Log:**

```powershell
# Configure NSSM to log to file
nssm set EclipseServer AppStdout "C:\logs\eclipse-server.log"
nssm set EclipseServer AppStderr "C:\logs\eclipse-server-error.log"
nssm set EclipseServer AppStdoutCreationDisposition 4 # Append
nssm set EclipseServer AppStderrCreationDisposition 4 # Append
```

### Version Management

**Server Version:** Defined in `main.go`

```go
const ServerVersion = "1.0.0"
```

**GUI Version:** Defined in `main.go`

```go
var CurrentGUIVersion = "2.0.0"
```

**Update Process:**

1. Release new GUI version on GitHub
2. Update `CurrentGUIVersion` in `main.go`
3. Rebuild and deploy server
4. Call `/admin/broadcast-update` to notify clients
5. Clients download and install update

### Auto-Update Broadcasting

**Endpoint:** `POST /admin/broadcast-update`

**Headers:**

```
X-Admin-Token: your_admin_token_here
Content-Type: application/json
```

**Request Body:**

```json
{
  "version": "2.1.0",
  "required": false,
  "changelog": "Added new features, fixed bugs"
}
```

**Response:**

```json
{
  "status": "broadcasted",
  "version": "2.1.0",
  "clients": 42
}
```

**Usage Example:**

```bash
curl -X POST https://eclipse.monkeyluvr.com/admin/broadcast-update \
  -H "X-Admin-Token: your_admin_token" \
  -H "Content-Type: application/json" \
  -d '{
    "version": "2.1.0",
    "required": false,
    "changelog": "Added new monitoring features, fixed connection bugs"
  }'
```

**Automated Update Script:**

```bash
#!/bin/bash
# broadcast-update.sh

VERSION="$1"
REQUIRED="${2:-false}"
CHANGELOG="$3"
ADMIN_TOKEN="your_admin_token"

curl -X POST https://eclipse.monkeyluvr.com/admin/broadcast-update \
  -H "X-Admin-Token: $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{
    \"version\": \"$VERSION\",
    \"required\": $REQUIRED,
    \"changelog\": \"$CHANGELOG\"
  }"

# Usage:
# ./broadcast-update.sh "2.1.0" false "Bug fixes and improvements"
```

### Client Count Monitoring

Monitor connected clients via `/health` endpoint:

```bash
# Get current client count
curl -s https://eclipse.monkeyluvr.com/health | jq '.clients'

# Track over time
while true; do
  COUNT=$(curl -s https://eclipse.monkeyluvr.com/health | jq '.clients')
  echo "$(date): $COUNT clients connected" >> client-count.log
  sleep 60
done
```

**Grafana Dashboard:**

```json
{
  "dashboard": {
    "title": "Eclipse Server Metrics",
    "panels": [
      {
        "title": "Connected Clients",
        "targets": [
          {
            "expr": "eclipse_connected_clients"
          }
        ]
      }
    ]
  }
}
```

---

## Testing & Development

### Development Setup

#### Prerequisites

```bash
# Install Go
go version # Should be 1.21+

# Install Redis (for local testing)
# macOS
brew install redis
redis-server

# Windows (using Chocolatey)
choco install redis-64
redis-server

# Linux
sudo apt install redis-server
sudo systemctl start redis
```

#### Running Locally

```bash
# Clone repository
cd eclipse-server

# Copy environment template
cp .env.example .env

# Edit .env with your Whop API key
nano .env

# Install dependencies
go mod download

# Run server
go run cmd/server/main.go
```

**Expected Output:**

```
🚀 Eclipse WebSocket Server v1.0.0
✅ Whop API key loaded
✅ WebSocket hub started
✅ Whop authentication initialized
✅ Redis subscriber started (addr: localhost:6379)
✅ Connected to Redis
📡 Subscribed to Redis channel: stock_alerts:broadcast
🚀 Server listening on :8080
   WebSocket: ws://localhost:8080/ws
   Health: http://localhost:8080/health
   Version API: http://localhost:8080/api/version
```

### Test Utilities

#### WebSocket Test Client

Create `test-client.go`:

```go
package main

import (
    "encoding/json"
    "log"
    "time"
    "github.com/gorilla/websocket"
)

func main() {
    // Connect
    conn, _, err := websocket.DefaultDialer.Dial("ws://localhost:8080/ws", nil)
    if err != nil {
        log.Fatal("Dial error:", err)
    }
    defer conn.Close()

    // Send auth message
    authMsg := map[string]interface{}{
        "type":        "auth",
        "license_key": "mem_test_key",
        "data": map[string]interface{}{
            "hardware_id":  "test_hardware_id_123",
            "is_saved_key": false,
        },
        "timestamp": time.Now(),
    }

    if err := conn.WriteJSON(authMsg); err != nil {
        log.Fatal("Auth send error:", err)
    }

    // Read auth response
    var authResp map[string]interface{}
    if err := conn.ReadJSON(&authResp); err != nil {
        log.Fatal("Auth response error:", err)
    }

    log.Printf("Auth response: %+v", authResp)

    // Listen for messages
    for {
        var msg map[string]interface{}
        if err := conn.ReadJSON(&msg); err != nil {
            log.Println("Read error:", err)
            return
        }
        log.Printf("Received: %+v", msg)
    }
}
```

**Run test client:**

```bash
go run test-client.go
```

#### Redis Test Publisher

```bash
# Test stock alert broadcast
redis-cli PUBLISH stock_alerts:broadcast '{
  "type": "stock_alert",
  "data": {
    "product_name": "Test Product",
    "store": "target",
    "url": "https://example.com",
    "price": "$99.99"
  },
  "timestamp": "2026-01-25T10:00:00Z"
}'
```

```python
# Python test script
import redis
import json
from datetime import datetime

r = redis.Redis(host='localhost', port=6379)

alert = {
    "type": "stock_alert",
    "data": {
        "product_name": "Test Product",
        "store": "target",
        "url": "https://example.com/product",
        "price": "$99.99",
        "stock_status": "in_stock"
    },
    "timestamp": datetime.now().isoformat()
}

r.publish("stock_alerts:broadcast", json.dumps(alert))
print("Alert published!")
```

#### HTTP Endpoint Tests

```bash
# Health check
curl http://localhost:8080/health

# Version API
curl http://localhost:8080/api/version

# Broadcast update (requires admin token)
curl -X POST http://localhost:8080/admin/broadcast-update \
  -H "X-Admin-Token: test_token" \
  -H "Content-Type: application/json" \
  -d '{"version":"2.1.0","required":false,"changelog":"Test update"}'
```

### Development Workflow

1. **Make code changes**
   ```bash
   # Edit files in internal/ or cmd/
   nano internal/hub/hub.go
   ```

2. **Test locally**
   ```bash
   # Run server
   go run cmd/server/main.go

   # In another terminal, test with client
   go run test-client.go
   ```

3. **Build and test binary**
   ```bash
   go build -o eclipse-server cmd/server/main.go
   ./eclipse-server
   ```

4. **Run tests (if any)**
   ```bash
   go test ./...
   ```

5. **Deploy to production**
   ```bash
   # Build for production
   GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o eclipse-server cmd/server/main.go

   # Upload to server
   scp eclipse-server user@server:/opt/eclipse-server/

   # Restart service
   ssh user@server "sudo systemctl restart eclipse-server"
   ```

### Debugging Tips

**Enable Verbose Logging:**

Add debug logs in code:

```go
log.Printf("[DEBUG] Client state: %+v", client)
log.Printf("[DEBUG] Received message type: %s", msg.Type)
```

**WebSocket Inspector:**

Use browser DevTools or dedicated tools:

```javascript
// Browser console test
const ws = new WebSocket("ws://localhost:8080/ws");
ws.onopen = () => {
  console.log("Connected");
  ws.send(JSON.stringify({
    type: "auth",
    license_key: "mem_test",
    data: { hardware_id: "test123", is_saved_key: false },
    timestamp: new Date().toISOString()
  }));
};
ws.onmessage = (e) => console.log("Received:", e.data);
ws.onerror = (e) => console.error("Error:", e);
```

**Redis Monitor:**

Watch Redis pub/sub activity:

```bash
redis-cli
> MONITOR
```

**Network Tracing:**

```bash
# Linux
sudo tcpdump -i any port 8080 -A

# Windows (Wireshark)
# Filter: tcp.port == 8080
```

### Common Development Issues

**Issue: "bind: address already in use"**

```bash
# Find process using port 8080
lsof -i :8080          # macOS/Linux
netstat -ano | findstr :8080  # Windows

# Kill process
kill -9 <PID>          # macOS/Linux
taskkill /PID <PID> /F # Windows
```

**Issue: "failed to connect to Redis"**

```bash
# Check if Redis is running
redis-cli ping  # Should return PONG

# Start Redis
redis-server    # macOS/Linux
redis-server.exe # Windows
```

**Issue: "WHOP_API_KEY not set"**

```bash
# Check environment
echo $WHOP_API_KEY          # Linux/macOS
echo %WHOP_API_KEY%         # Windows

# Set temporarily
export WHOP_API_KEY=apik_... # Linux/macOS
set WHOP_API_KEY=apik_...    # Windows
```

---

## API Reference

### WebSocket Endpoint

#### Connect

**URL:** `wss://eclipse.monkeyluvr.com/ws`

**Protocol:** WebSocket (RFC 6455)

**Headers:**

```
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Key: <base64-key>
Sec-WebSocket-Version: 13
```

**Authentication:**

After connection, client must send auth message within 10 seconds:

```json
{
  "type": "auth",
  "license_key": "mem_xxxxxxxxx",
  "data": {
    "hardware_id": "abc123...",
    "is_saved_key": true
  },
  "timestamp": "2026-01-25T10:30:00Z"
}
```

**Timeout:** 10 seconds for authentication

**Heartbeat:** Server sends Ping every 54 seconds, client must Pong within 60 seconds

---

### HTTP Endpoints

#### GET /health

Health check endpoint for monitoring.

**Response:**

```json
{
  "status": "ok",
  "version": "1.0.0",
  "clients": 42
}
```

**Status Codes:**
- `200 OK` - Server healthy

**Example:**

```bash
curl https://eclipse.monkeyluvr.com/health
```

---

#### GET /api/version

Returns current GUI version information for auto-update checks.

**Response:**

```json
{
  "latest_version": "2.0.0",
  "download_url_windows": "https://github.com/ZarakL/target-bot/releases/download/v2.0.0/eclipse-gui.exe",
  "download_url_macos": "https://github.com/ZarakL/target-bot/releases/download/v2.0.0/Eclipse.app.zip",
  "required": false,
  "changelog": "Serverside monitoring, performance improvements"
}
```

**Status Codes:**
- `200 OK` - Version info returned

**Example:**

```bash
curl https://eclipse.monkeyluvr.com/api/version
```

---

#### POST /admin/broadcast-update

Broadcasts update notification to all connected clients. Requires admin authentication.

**Headers:**

```
X-Admin-Token: <admin-token>
Content-Type: application/json
```

**Request Body:**

```json
{
  "version": "2.1.0",
  "required": false,
  "changelog": "Bug fixes and improvements"
}
```

**Response:**

```json
{
  "status": "broadcasted",
  "version": "2.1.0",
  "clients": 42
}
```

**Status Codes:**
- `200 OK` - Update broadcasted successfully
- `400 Bad Request` - Invalid request body
- `403 Forbidden` - Missing or invalid admin token

**Example:**

```bash
curl -X POST https://eclipse.monkeyluvr.com/admin/broadcast-update \
  -H "X-Admin-Token: your_token_here" \
  -H "Content-Type: application/json" \
  -d '{
    "version": "2.1.0",
    "required": false,
    "changelog": "Added new features"
  }'
```

---

### Error Codes

#### WebSocket Errors

| Code | Status | Description | Client Action |
|------|--------|-------------|---------------|
| 200 | valid | License valid | Proceed |
| 400 | reset_required | License was reset | Prompt user to re-enter key |
| 400 | metadata_mismatch | HWID mismatch | Show "activated on another PC" |
| 403 | expired | Subscription expired | Show expiration message |
| 404 | invalid | Invalid license key | Show invalid key error |
| - | already_connected | Already connected | Show "in use" message |

#### HTTP Errors

| Code | Description |
|------|-------------|
| 200 | Success |
| 400 | Bad Request (malformed JSON) |
| 403 | Forbidden (unauthorized) |
| 404 | Not Found (invalid endpoint) |
| 500 | Internal Server Error |

---

## Troubleshooting

### Client Cannot Connect

**Symptom:** WebSocket connection fails immediately

**Possible Causes:**

1. **Server not running**
   ```bash
   # Check if server is running
   curl https://eclipse.monkeyluvr.com/health

   # Check service status
   systemctl status eclipse-server  # Linux
   nssm status EclipseServer        # Windows
   ```

2. **Firewall blocking**
   ```bash
   # Test port accessibility
   telnet eclipse.monkeyluvr.com 8080
   nc -zv eclipse.monkeyluvr.com 8080
   ```

3. **DNS issues**
   ```bash
   # Test DNS resolution
   nslookup eclipse.monkeyluvr.com
   ping eclipse.monkeyluvr.com
   ```

4. **SSL/TLS issues**
   ```bash
   # Test SSL certificate
   openssl s_client -connect eclipse.monkeyluvr.com:443
   ```

**Solution:**
- Verify server is running
- Check firewall rules
- Verify DNS records
- Check Cloudflare tunnel status

---

### Authentication Fails

**Symptom:** Client receives auth_response with `valid: false`

**Status: reset_required**

```json
{
  "valid": false,
  "status": "reset_required",
  "message": "License was reset. Please re-enter your license key."
}
```

**Cause:** User reset their license from Whop dashboard, but client still has old saved key

**Solution:**
- Client should prompt user to re-enter license key
- On re-entry with `is_saved_key: false`, server will bind hardware ID

---

**Status: metadata_mismatch**

```json
{
  "valid": false,
  "status": "metadata_mismatch",
  "message": "License already activated on another PC."
}
```

**Cause:** Hardware ID in Whop metadata doesn't match current PC

**Solution:**
- User must reset license from Whop dashboard
- Then re-enter license key in client

---

**Status: expired**

```json
{
  "valid": false,
  "status": "expired",
  "message": "Subscription expired or cancelled"
}
```

**Cause:** Whop subscription is no longer active

**Solution:**
- User must renew subscription

---

**Status: invalid**

```json
{
  "valid": false,
  "status": "invalid",
  "message": "Invalid license key"
}
```

**Cause:** License key doesn't exist in Whop

**Solution:**
- User entered wrong key
- Prompt user to re-enter

---

**Status: already_connected**

```json
{
  "valid": false,
  "status": "already_connected",
  "message": "License already in use on another session."
}
```

**Cause:** Another client is already connected with this license

**Solution:**
- Close other client first
- Or wait for other connection to timeout (60s)

---

### Connection Drops Frequently

**Symptom:** Client disconnects every 60 seconds

**Cause:** Heartbeat not working (Pong not received)

**Debug:**

```go
// In client code, ensure Pong handler is set
conn.SetPongHandler(func(string) error {
    log.Println("Received Pong from server")
    return nil
})
```

**Solution:**
- Verify client responds to Ping messages
- Check network stability
- Increase timeout if needed (not recommended)

---

### Stock Alerts Not Received

**Symptom:** Client connected but no alerts received

**Debug Steps:**

1. **Check Redis connection**
   ```bash
   redis-cli
   > PING
   PONG
   ```

2. **Test Redis pub/sub**
   ```bash
   # Terminal 1: Subscribe
   redis-cli
   > SUBSCRIBE stock_alerts:broadcast

   # Terminal 2: Publish test
   redis-cli PUBLISH stock_alerts:broadcast '{"type":"stock_alert","data":{"product":"Test"}}'
   ```

3. **Check server logs**
   ```bash
   # Should see "Received alert from Redis"
   tail -f /var/log/eclipse-server.log
   ```

4. **Verify Python scraper is publishing**
   ```python
   # In scraper code
   r.publish("stock_alerts:broadcast", json.dumps(alert))
   print(f"Published alert: {alert}")
   ```

**Solution:**
- Ensure Redis is running
- Verify Redis connection in server
- Check Python scraper is publishing to correct channel
- Verify channel name matches: `stock_alerts:broadcast`

---

### High Memory Usage

**Symptom:** Server memory usage increasing over time

**Possible Causes:**

1. **Too many clients**
   ```bash
   curl https://eclipse.monkeyluvr.com/health
   # Check "clients" count
   ```

2. **Message buffer not draining**
   ```go
   // Each client has 256-message buffer
   Send: make(chan []byte, 256)
   ```

**Solution:**
- Monitor client count
- Implement client limits if needed
- Check for slow clients not reading messages

---

### Update Notifications Not Received

**Symptom:** Clients don't receive update_notification

**Debug:**

1. **Verify broadcast was sent**
   ```bash
   curl -X POST https://eclipse.monkeyluvr.com/admin/broadcast-update \
     -H "X-Admin-Token: your_token" \
     -H "Content-Type: application/json" \
     -d '{"version":"2.1.0","required":false,"changelog":"Test"}'
   ```

2. **Check server logs**
   ```
   📢 Update notification broadcast: v2.1.0 to 42 clients
   ```

3. **Check client is listening**
   ```go
   case msg.Type == "update_notification":
     log.Println("Update notification received")
   ```

**Solution:**
- Verify admin token is correct
- Check client handles "update_notification" type
- Ensure client is connected when broadcast sent

---

### Server Won't Start

**Symptom:** Server exits immediately on startup

**Check Logs:**

```bash
# Linux
journalctl -u eclipse-server -n 50

# Windows
Get-Content C:\logs\eclipse-server-error.log -Tail 50
```

**Common Errors:**

1. **"WHOP_API_KEY environment variable not set"**
   ```bash
   # Verify .env file exists
   cat .env

   # Check environment
   printenv | grep WHOP_API_KEY
   ```

2. **"bind: address already in use"**
   ```bash
   # Find process using port
   lsof -i :8080

   # Change port in .env
   PORT=8081
   ```

3. **"Failed to connect to Redis"**
   ```bash
   # Check Redis is running
   redis-cli ping

   # Check Redis address in .env
   REDIS_ADDR=localhost:6379
   ```

**Solution:**
- Verify all environment variables are set
- Check port availability
- Ensure Redis is accessible

---

### Support

For additional help:

1. **Check server logs** for detailed error messages
2. **Review Whop dashboard** for license/subscription status
3. **Test with curl** to isolate client vs server issues
4. **Monitor /health** endpoint for server status
5. **Check Redis** with `redis-cli MONITOR` to see pub/sub activity

---

## Appendices

### A. Environment Variable Reference

| Variable | Type | Default | Description |
|----------|------|---------|-------------|
| WHOP_API_KEY | string | *required* | Whop API key from dashboard |
| PORT | int | 8080 | HTTP server port |
| REDIS_ADDR | string | localhost:6379 | Redis server address |
| REDIS_PASSWORD | string | (empty) | Redis password |
| ADMIN_TOKEN | string | *required* | Admin API authentication token |

---

### B. File Structure Reference

```
eclipse-server/
├── cmd/
│   └── server/
│       └── main.go                  # Entry point, HTTP server setup
├── internal/
│   ├── hub/
│   │   ├── hub.go                  # Hub (client management, broadcasting)
│   │   ├── client.go               # Client (read/write pumps, heartbeat)
│   │   └── handler.go              # Handler (WebSocket upgrade, auth flow)
│   ├── auth/
│   │   └── whop.go                 # Whop API integration
│   └── redis/
│       └── subscriber.go           # Redis pub/sub bridge
├── .env                             # Environment configuration
├── .env.example                     # Example environment file
├── go.mod                           # Go module definition
├── go.sum                           # Dependency checksums
├── SERVERSIDE_BACKEND.md            # This documentation
└── README.md                        # Quick start guide
```

---

### C. Port Reference

| Port | Protocol | Purpose |
|------|----------|---------|
| 8080 | HTTP/WS | WebSocket server (default) |
| 6379 | TCP | Redis server (default) |
| 443 | HTTPS/WSS | Cloudflare tunnel (production) |

---

### D. Whop API Reference

**Base URL:** `https://api.whop.com/api/v2`

**Authentication:** `Authorization: Bearer {WHOP_API_KEY}`

**Endpoints Used:**

1. **GET /memberships/{license_key}**
   - Read membership status and metadata
   - Returns: `{id, status, valid, metadata}`

2. **POST /memberships/{license_key}/validate_license**
   - Bind hardware ID to license
   - Body: `{metadata: {hardware_id: "..."}}`
   - Returns: `{id, status, valid, metadata}`

**Status Codes:**
- `200` - Valid membership
- `201` - License bound successfully
- `400` - Bad request
- `403` - Subscription expired/cancelled
- `404` - Invalid license key

---

### E. Redis Channel Reference

**Channel:** `stock_alerts:broadcast`

**Message Format:**

```json
{
  "type": "stock_alert",
  "data": {
    "product_name": "Product Name",
    "store": "target",
    "url": "https://...",
    "price": "$99.99",
    "stock_status": "in_stock",
    "alert_time": "2026-01-25T10:00:00Z"
  },
  "timestamp": "2026-01-25T10:00:00Z"
}
```

**Note:** Exact format depends on Python scraper implementation.

---

### F. Production Deployment Info

**Current Deployment:**

- **Server:** Windows Server (38.102.8.150)
- **Domain:** eclipse.monkeyluvr.com
- **SSL:** Cloudflare Tunnel
- **WebSocket URL:** wss://eclipse.monkeyluvr.com/ws
- **Health Check:** https://eclipse.monkeyluvr.com/health
- **Version API:** https://eclipse.monkeyluvr.com/api/version
- **Service:** Windows Service (NSSM)

---

## Changelog

### Version 1.0.0 (2026-01-25)

Initial release:
- WebSocket server with Hub/Client architecture
- Whop API license validation
- Hardware ID binding and reset detection
- Single-session enforcement
- Redis pub/sub bridge
- Health check endpoint
- Version API for auto-updates
- Admin broadcast endpoint
- Heartbeat mechanism (54s ping, 60s pong timeout)
- Graceful shutdown
- Comprehensive documentation

---

## License

Proprietary - Eclipse Monitoring System
© 2026 All Rights Reserved

---

**End of Documentation**

For questions or support, contact the development team.
