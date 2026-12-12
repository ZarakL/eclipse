# Eclipse Server Deployment Guide

Go WebSocket server for Eclipse Target checkout bot - handles client connections, Whop license validation, and stock alert broadcasting.

## Table of Contents

- [Windows Server Deployment](#windows-server-deployment) (Recommended for Virginia)
- [Linux Server Deployment](#linux-server-deployment)

---

## Windows Server Deployment

### Prerequisites

- Windows Server 2016+ or Windows 10/11
- Administrator access
- Whop API key

### 1. Install Redis for Windows

```powershell
# Download Redis for Windows
# Visit: https://github.com/tporadowski/redis/releases
# Download and run: Redis-x64-X.X.XXX.msi

# Verify installation (in PowerShell)
redis-cli ping
# Should return: PONG
```

Redis will be installed as a Windows Service and start automatically on boot.

### 2. Install Go (if not installed)

```powershell
# Download Go installer
# Visit: https://go.dev/dl/
# Download and run: go1.21.X.windows-amd64.msi

# Verify (restart PowerShell after install)
go version
```

### 3. Deploy Server Code

```powershell
# Clone repository (if using git)
cd C:\
git clone https://github.com/ZarakL/target-bot-server.git eclipse-server
cd eclipse-server

# Or manually download and extract to: C:\eclipse-server\

# Download dependencies
go mod download

# Build Windows executable
go build -o eclipse-server.exe cmd/server/main.go
```

### 4. Configure Environment

Create `.env` file in `C:\eclipse-server\`:

```powershell
notepad .env
```

Add your configuration:
```
WHOP_API_KEY=YOUR_WHOP_API_KEY
PORT=8080
REDIS_ADDR=localhost:6379
REDIS_PASSWORD=
```

**CRITICAL:** Never commit `.env` to git!

### 5. Run Server (Choose One Method)

#### Option A: Manual Run (Testing)

```powershell
cd C:\eclipse-server
.\eclipse-server.exe
# Keep PowerShell window open
```

#### Option B: Windows Service (Recommended for Production)

1. **Install NSSM (Non-Sucking Service Manager)**
   - Download: https://nssm.cc/download
   - Extract `nssm.exe` to `C:\nssm\`

2. **Create Windows Service**

```powershell
# Create service
C:\nssm\nssm.exe install EclipseServer "C:\eclipse-server\eclipse-server.exe"

# Set working directory
C:\nssm\nssm.exe set EclipseServer AppDirectory "C:\eclipse-server"

# Set environment variables
C:\nssm\nssm.exe set EclipseServer AppEnvironmentExtra "WHOP_API_KEY=YOUR_WHOP_API_KEY"

# Set auto-start
C:\nssm\nssm.exe set EclipseServer Start SERVICE_AUTO_START

# Start service
net start EclipseServer

# Check status
sc query EclipseServer
```

#### Option C: Startup Batch Script (Simple)

Create `start-server.bat`:
```batch
@echo off
cd C:\eclipse-server
set WHOP_API_KEY=YOUR_WHOP_API_KEY
eclipse-server.exe
pause
```

Place in Startup folder:
```
C:\ProgramData\Microsoft\Windows\Start Menu\Programs\StartUp\
```

### 6. SSL Configuration (Optional - Windows)

#### Option A: Cloudflare (Easiest)

1. Point domain to server IP in Cloudflare DNS
2. Enable "Proxied" (orange cloud) - Cloudflare provides free SSL
3. Server runs on `ws://localhost:8080/ws`
4. Clients connect to `wss://eclipse.yourbot.com/ws`

#### Option B: IIS Reverse Proxy (Advanced)

1. Install IIS via Server Manager → Add Roles → Web Server (IIS)
2. Install URL Rewrite: https://www.iis.net/downloads/microsoft/url-rewrite
3. Install ARR: https://www.iis.net/downloads/microsoft/application-request-routing
4. Configure reverse proxy in IIS
5. Install SSL certificate (Let's Encrypt or commercial)

**Recommendation:** Use Cloudflare for simplest SSL setup.

### 7. Testing (Windows)

```powershell
# Health check
curl http://localhost:8080/health

# Version endpoint
curl http://localhost:8080/api/version

# From external machine (replace with your domain)
curl https://eclipse.yourbot.com/health
```

### 8. Python Monitor Integration (Optional)

If running Python monitor on Windows server:

```powershell
# Install Python Redis library
pip install redis
```

Add to your Python monitor:
```python
import redis
import json
from datetime import datetime

redis_client = redis.Redis(host='localhost', port=6379, decode_responses=True)

def send_stock_alert(tcins, product_names, quantities):
    alert = {
        "tcins": tcins,
        "productNames": product_names,
        "quantities": quantities,
        "timestamp": datetime.now().isoformat(),
        "is_multi_cart": len(tcins) > 1,
        "source": "monitor"
    }
    redis_client.publish("stock_alerts:broadcast", json.dumps(alert))
    print(f"✅ Published alert for {tcins}")
```

### Windows Troubleshooting

```powershell
# Check if Redis is running
Get-Service Redis

# Restart Redis
Restart-Service Redis

# Check if port 8080 is in use
netstat -ano | findstr :8080

# Check server status (if using NSSM)
C:\nssm\nssm.exe status EclipseServer

# View server logs (if using NSSM)
C:\nssm\nssm.exe tail EclipseServer

# Restart server
net stop EclipseServer
net start EclipseServer
```

### Windows Firewall

```powershell
# Allow port 8080 (if needed for external access)
New-NetFirewallRule -DisplayName "Eclipse Server" -Direction Inbound -LocalPort 8080 -Protocol TCP -Action Allow
```

### Quick Restart & Log Cleanup

To stop everything, clean logs, and restart:

```powershell
# 1. Stop the monitor
taskkill /f /im target_stock_monitor_serverside.exe

# 2. Delete log files
del C:\EclipseServer\monitor_*.log
del C:\EclipseServer\stock_alerts.log

# 3. Verify Redis is still running
Get-Service Redis
# If stopped: Start-Service Redis

# 4. Restart eclipse-server (if needed)
taskkill /f /im eclipse-server.exe
cd C:\EclipseServer
.\eclipse-server.exe

# 5. Start the monitor
cd C:\EclipseServer
.\target_stock_monitor_serverside.exe
```

Logs auto-recreate on startup. Redis runs as a Windows Service
and survives reboots — do **NOT** taskkill it.

---

## Linux Server Deployment

### Prerequisites

- Ubuntu/Debian VPS
- Go 1.21+ installed
- Redis server
- Whop API key

### 1. Install Dependencies

```bash
# Update system
sudo apt update && sudo apt upgrade -y

# Install Redis
sudo apt install -y redis-server

# Start and enable Redis
sudo systemctl start redis-server
sudo systemctl enable redis-server

# Verify Redis
redis-cli ping
# Should output: PONG

# Install Go (if not installed)
wget https://go.dev/dl/go1.21.0.linux-amd64.tar.gz
sudo tar -C /usr/local -xzf go1.21.0.linux-amd64.tar.gz
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
source ~/.bashrc
```

### 2. Deploy Server Code

```bash
# Create directory
mkdir -p /home/ubuntu/eclipse-server
cd /home/ubuntu/eclipse-server

# Clone repository
git clone https://github.com/ZarakL/target-bot-server.git .

# Download dependencies
go mod download

# Build server
go build -o eclipse-server cmd/server/main.go
```

### 3. Configure Environment

```bash
# Create .env file
nano .env
```

Add your Whop API key:
```
WHOP_API_KEY=YOUR_WHOP_API_KEY
PORT=8080
REDIS_ADDR=localhost:6379
REDIS_PASSWORD=
```

**CRITICAL:** Never commit .env to git!

### 4. Create Systemd Service

```bash
sudo nano /etc/systemd/system/eclipse-server.service
```

Add:
```ini
[Unit]
Description=Eclipse WebSocket Server
After=network.target redis-server.service

[Service]
Type=simple
User=ubuntu
WorkingDirectory=/home/ubuntu/eclipse-server
ExecStart=/home/ubuntu/eclipse-server/eclipse-server
Restart=always
RestartSec=10
EnvironmentFile=/home/ubuntu/eclipse-server/.env

[Install]
WantedBy=multi-user.target
```

### 5. Start Server

```bash
# Reload systemd
sudo systemctl daemon-reload

# Enable service
sudo systemctl enable eclipse-server

# Start service
sudo systemctl start eclipse-server

# Check status
sudo systemctl status eclipse-server

# View logs
sudo journalctl -u eclipse-server -f
```

### 6. SSL Configuration with Nginx (Linux)

```bash
# Install Nginx + Certbot
sudo apt install -y nginx certbot python3-certbot-nginx

# Configure Nginx
sudo nano /etc/nginx/sites-available/eclipse
```

Add:
```nginx
server {
    listen 80;
    server_name eclipse.yourbot.com;

    location /ws {
        proxy_pass http://localhost:8080;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
    }

    location /health {
        proxy_pass http://localhost:8080;
    }

    location /api {
        proxy_pass http://localhost:8080;
    }
}
```

Enable and get SSL:
```bash
# Enable site
sudo ln -s /etc/nginx/sites-available/eclipse /etc/nginx/sites-enabled/
sudo nginx -t
sudo systemctl reload nginx

# Get SSL certificate
sudo certbot --nginx -d eclipse.yourbot.com

# Verify
curl https://eclipse.yourbot.com/health
```

---

## Monitoring

### Health Check

```bash
# Local
curl http://localhost:8080/health

# External
curl https://eclipse.yourbot.com/health
```

Expected response:
```json
{
  "status": "ok",
  "version": "1.0.0",
  "clients": 0
}
```

### Redis Monitoring

```bash
redis-cli
> PING
PONG
> MONITOR
# Shows all Redis activity
```

### Manual Alert Test

```bash
redis-cli
PUBLISH stock_alerts:broadcast "{\"tcins\":[\"12345\"],\"productNames\":[\"Test\"],\"quantities\":[1],\"timestamp\":\"2026-01-23T12:00:00Z\"}"
```

---

## Updating the Server

### Windows

```powershell
# Stop server (if using NSSM)
net stop EclipseServer

# Update code
cd C:\eclipse-server
git pull  # or manually update files

# Rebuild
go build -o eclipse-server.exe cmd/server/main.go

# Restart
net start EclipseServer
```

### Linux

```bash
# Stop server
sudo systemctl stop eclipse-server

# Update code
cd /home/ubuntu/eclipse-server
git pull

# Rebuild
go build -o eclipse-server cmd/server/main.go

# Restart
sudo systemctl start eclipse-server
```

---

## Security Checklist

- [ ] Redis bound to localhost only
- [ ] .env file has restricted permissions (Windows: file properties, Linux: chmod 600)
- [ ] Whop API key never committed to git
- [ ] SSL/TLS enabled for WebSocket connections
- [ ] Firewall configured (only necessary ports open)
- [ ] Server running as non-admin user (Linux) or service (Windows)

---

## Performance Tuning

### Redis Configuration

**Windows:** `C:\Program Files\Redis\redis.windows.conf`
**Linux:** `/etc/redis/redis.conf`

Recommended settings:
```conf
# Bind to localhost only
bind 127.0.0.1

# Disable disk persistence (pub/sub is ephemeral)
save ""

# Max memory
maxmemory 1gb
maxmemory-policy noeviction
```

Restart after changes:
- **Windows:** `Restart-Service Redis`
- **Linux:** `sudo systemctl restart redis-server`

---

## Support

For issues or questions, please open an issue on GitHub.
