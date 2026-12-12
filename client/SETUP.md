# Eclipse GUI - Quick Setup Guide

## Step-by-Step Installation

### 1. Install Prerequisites

**Install Go** (if not installed):
- Download from: https://golang.org/dl/
- Version required: 1.21 or higher
- Verify: `go version`

**Install Node.js** (if not installed):
- Download from: https://nodejs.org/
- Version required: 18 or higher
- Verify: `node --version` and `npm --version`

**Install Wails CLI**:
```bash
go install github.com/wailsapp/wails/v2/cmd/wails@latest
```

Verify Wails is installed:
```bash
wails doctor
```

### 2. Setup Project

Navigate to the project directory:
```bash
cd eclipse-gui
```

Install Go dependencies:
```bash
go mod tidy
```

Install Node.js dependencies:
```bash
npm install
```

### 3. Run Development Mode

Start the development server:
```bash
wails dev
```

This will:
- Start the Vite dev server
- Launch the Wails app in development mode
- Enable hot reload for frontend changes
- Show console logs in terminal

### 4. Build for Production

When ready to build the final executable:

```bash
wails build
```

The executable will be in:
- Windows: `build/bin/eclipse.exe`
- macOS: `build/bin/Eclipse.app`
- Linux: `build/bin/eclipse`

### 5. Build Options

**Build with additional flags**:
```bash
# Clean build
wails build -clean

# Build with upx compression (smaller file size)
wails build -upx

# Skip frontend build (if frontend already built)
wails build -s
```

## Troubleshooting

### Issue: "wails: command not found"

Make sure `$GOPATH/bin` is in your PATH:
```bash
# Linux/macOS
export PATH=$PATH:$(go env GOPATH)/bin

# Windows (PowerShell)
$env:PATH += ";$(go env GOPATH)\bin"
```

### Issue: Frontend build fails

Try clearing the cache and reinstalling:
```bash
rm -rf node_modules
rm package-lock.json
npm install
```

### Issue: Go module errors

Update dependencies:
```bash
go mod tidy
go mod download
```

## Development Tips

### Frontend Development

The frontend is in `frontend/src/`:
- Edit React components
- Changes will hot-reload automatically
- Use Chrome DevTools (right-click → Inspect)

### Backend Development

The backend is in Go files:
- `main.go` - Entry point
- `app.go` - Your backend logic
- After changes, restart `wails dev`

### Calling Backend from Frontend

Example:
```javascript
import { GetTasks, StartTask } from '../wailsjs/go/main/App'

// Call backend
const tasks = await GetTasks()
await StartTask(taskId)
```

The `wailsjs` folder is auto-generated when you run `wails dev`.

## Next Steps

1. Review the code structure in `frontend/src/`
2. Replace example data with real data in `app.go`
3. Implement your automation logic
4. Test thoroughly in dev mode
5. Build and distribute the final executable

## Resources

- Wails Docs: https://wails.io/docs/introduction
- React Docs: https://react.dev/
- Tailwind CSS: https://tailwindcss.com/docs
- Recharts: https://recharts.org/

## Support

For issues with Eclipse GUI, contact the developer.
For Wails issues, check: https://wails.io/docs/guides/troubleshooting
