# Eclipse Server Startup Script
# Loads .env file and starts the server

Write-Host "🚀 Eclipse Server Startup Script" -ForegroundColor Cyan
Write-Host ""

# Check if .env file exists
if (-not (Test-Path ".env")) {
    Write-Host "❌ .env file not found!" -ForegroundColor Red
    Write-Host "Please create a .env file with WHOP_API_KEY" -ForegroundColor Yellow
    exit 1
}

# Load .env file
Write-Host "📄 Loading .env file..." -ForegroundColor Green
Get-Content .env | ForEach-Object {
    if ($_ -match '^([^#][^=]+)=(.*)$') {
        $key = $matches[1].Trim()
        $value = $matches[2].Trim()
        [Environment]::SetEnvironmentVariable($key, $value, "Process")
        Write-Host "   ✓ Loaded $key" -ForegroundColor Gray
    }
}

Write-Host ""
Write-Host "▶️  Starting Eclipse Server..." -ForegroundColor Green
Write-Host ""

# Start the server
.\eclipse-server.exe
