# Eclipse Server

Go WebSocket server for Eclipse Target checkout bot - handles client connections, Whop license validation, and stock alert broadcasting.

## Features

- **Whop License Validation** - Hardware ID binding via Whop API
- **WebSocket Server** - Real-time client connections
- **Redis Pub/Sub Bridge** - Broadcasts stock alerts from Python monitor to all clients
- **Health Check API** - Monitor server status
- **Version API** - Auto-update system support

## Quick Start

### Prerequisites

- Go 1.21+
- Redis server
- Whop API key

### Installation

```bash
# Clone repository
git clone https://github.com/ZarakL/target-bot-server.git
cd target-bot-server

# Install dependencies
go mod download

# Create .env file
cp .env.example .env
# Edit .env and add your Whop API key

# Build
go build -o eclipse-server cmd/server/main.go

# Run
./eclipse-server
```

Server starts on `http://localhost:8080`

## Endpoints

- `ws://localhost:8080/ws` - WebSocket connection for clients
- `http://localhost:8080/health` - Health check
- `http://localhost:8080/api/version` - Version info for auto-updates

## Deployment

See [DEPLOYMENT.md](DEPLOYMENT.md) for complete deployment guide with:
- Ubuntu/Debian setup
- Redis installation
- Systemd service configuration
- SSL/TLS with Nginx
- Monitoring and troubleshooting

## Environment Variables

- `WHOP_API_KEY` - Your Whop API key (required)
- `PORT` - Server port (default: 8080)

## Architecture

```
┌─────────── SERVER ───────────────┐
│                                   │
│  Python Monitor                  │
│         ↓                         │
│  Redis (localhost:6379)          │
│         ↓                         │
│  Go WebSocket Server (:8080)     │
│         ↓                         │
│  Validates licenses via Whop     │
│  Broadcasts alerts to clients    │
└───────────────────────────────────┘
                 │
                 ↓ WebSocket (wss://)
         ┌───────────────┐
         │ Eclipse Client │
         └───────────────┘
```

## License Validation

Uses Whop API with hardware ID binding:

1. Client sends license key + hardware ID
2. Server validates with Whop API
3. First activation: binds key to hardware ID (201)
4. Subsequent: validates hardware ID matches (200)
5. Mismatch: rejects (400)

## Development

```bash
# Run in development mode
go run cmd/server/main.go

# Run tests
go test ./...

# Build for production
go build -ldflags="-s -w" -o eclipse-server cmd/server/main.go
```

## Monitoring

```bash
# Check server status
curl http://localhost:8080/health

# View logs
journalctl -u eclipse-server -f

# Monitor Redis
redis-cli MONITOR
```

## Security

- Whop API key stored in `.env` (never committed)
- Redis bound to localhost only
- Hardware ID binding prevents key sharing
- SSL/TLS for WebSocket connections in production

## Support

For issues or questions, please open an issue on GitHub.
