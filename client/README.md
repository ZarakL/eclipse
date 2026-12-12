# Eclipse - Modern Automation Tool GUI

A sleek, dark-themed desktop GUI built with **Wails** (Go + React) for automation tasks.

## Features

- **Dashboard**: Real-time stats, charts, and recent activity overview
- **Tasks**: Manage task groups with full control over task execution
- **Accounts**: Import, manage, and monitor checkout accounts
- **Proxies**: Organize proxies by type (Residential, Datacenter, ISP, Mobile)
- **Harvesters**: Manage captcha and token harvesters
- **Settings**: Comprehensive configuration options
- **Dark Theme**: Beautiful, modern dark UI with purple/indigo accents

## Tech Stack

- **Backend**: Go (Wails framework)
- **Frontend**: React + Vite
- **Styling**: Tailwind CSS
- **Charts**: Recharts
- **Icons**: Lucide React

## Prerequisites

- [Go](https://golang.org/dl/) (1.21 or higher)
- [Node.js](https://nodejs.org/) (18 or higher)
- [Wails CLI](https://wails.io/docs/gettingstarted/installation)

Install Wails:
```bash
go install github.com/wailsapp/wails/v2/cmd/wails@latest
```

## Setup

1. **Install dependencies**:
```bash
# Install Go dependencies
go mod tidy

# Install frontend dependencies
npm install
```

2. **Run in development mode**:
```bash
wails dev
```

3. **Build for production**:
```bash
wails build
```

The executable will be in the `build/bin` directory.

## Project Structure

```
eclipse-gui/
├── frontend/
│   └── src/
│       ├── components/     # Reusable UI components
│       │   ├── Sidebar.jsx
│       │   └── Header.jsx
│       ├── pages/          # Page components
│       │   ├── Dashboard.jsx
│       │   ├── Tasks.jsx
│       │   ├── Accounts.jsx
│       │   ├── Proxies.jsx
│       │   ├── Harvesters.jsx
│       │   └── SettingsPage.jsx
│       ├── App.jsx         # Main app component
│       ├── main.jsx        # React entry point
│       └── index.css       # Global styles
├── main.go                 # Wails entry point
├── app.go                  # Go backend logic
├── go.mod                  # Go dependencies
├── wails.json              # Wails configuration
├── package.json            # Node dependencies
└── README.md
```

## Integrating Your Backend

The GUI is ready for your backend developer to hook up their automation logic. Here's how:

### 1. Backend Functions (app.go)

Replace the example methods in `app.go` with your actual logic:

```go
// Example: Start a task
func (a *App) StartTask(taskId int) string {
    // Your automation logic here
    return "Task started successfully"
}

// Example: Get tasks
func (a *App) GetTasks() []Task {
    // Return actual tasks from your system
    return yourTaskList
}
```

### 2. Calling Backend from Frontend

In your React components, use Wails runtime:

```javascript
import { StartTask, GetTasks } from '../wailsjs/go/main/App'

// Call backend function
const handleStartTask = async (taskId) => {
    const result = await StartTask(taskId)
    console.log(result)
}

// Get data from backend
const fetchTasks = async () => {
    const tasks = await GetTasks()
    setTasks(tasks)
}
```

### 3. Event System

For real-time updates, use Wails events:

**Backend (app.go)**:
```go
import "github.com/wailsapp/wails/v2/pkg/runtime"

func (a *App) OnTaskComplete(taskId int) {
    runtime.EventsEmit(a.ctx, "task:complete", taskId)
}
```

**Frontend**:
```javascript
import { EventsOn } from '../wailsjs/runtime/runtime'

useEffect(() => {
    EventsOn("task:complete", (taskId) => {
        console.log(`Task ${taskId} completed`)
    })
}, [])
```

## Customization

### Colors

Edit `tailwind.config.js` to change the theme colors:

```javascript
colors: {
  'eclipse': {
    'accent': '#6366f1',  // Change accent color
    // ... other colors
  }
}
```

### Logo

Replace the logo in `Sidebar.jsx` with your own icon or image.

## Screenshots

The GUI includes:
- Modern dark theme with purple/indigo accents
- Responsive layout
- Smooth animations
- Professional data tables
- Interactive charts and graphs
- Status indicators and badges

## License

MIT License - Feel free to use this for your project!

## Support

For issues or questions about the GUI, create an issue in this repository.
For Wails documentation, visit: https://wails.io
