# Backend Integration Guide for Eclipse

This guide is for the Go developer who will integrate their automation logic with the Eclipse GUI.

## Overview

The Eclipse GUI is built with Wails, which allows seamless communication between:
- **Frontend**: React (JavaScript)
- **Backend**: Go

## How It Works

1. You write Go functions in `app.go`
2. Wails automatically exposes them to the frontend
3. Frontend calls them like regular JavaScript functions
4. Results are returned asynchronously

## Quick Start Example

### Step 1: Define a Go Method

In `app.go`:
```go
package main

type Task struct {
    ID     int    `json:"id"`
    Name   string `json:"name"`
    Status string `json:"status"`
}

func (a *App) GetAllTasks() []Task {
    // Your logic to fetch tasks
    return []Task{
        {ID: 1, Name: "Nike Dunk", Status: "running"},
        {ID: 2, Name: "PS5", Status: "idle"},
    }
}

func (a *App) StartTask(taskID int) error {
    // Your logic to start a task
    log.Printf("Starting task %d", taskID)
    // ... your automation code here
    return nil
}
```

### Step 2: Call from Frontend

In your React component:
```javascript
import { GetAllTasks, StartTask } from '../wailsjs/go/main/App'

function TasksPage() {
    const [tasks, setTasks] = useState([])

    useEffect(() => {
        // Fetch tasks on component mount
        loadTasks()
    }, [])

    const loadTasks = async () => {
        const tasks = await GetAllTasks()
        setTasks(tasks)
    }

    const handleStart = async (taskId) => {
        await StartTask(taskId)
        // Reload tasks to get updated status
        loadTasks()
    }

    return (
        <div>
            {tasks.map(task => (
                <div key={task.id}>
                    {task.name} - {task.status}
                    <button onClick={() => handleStart(task.id)}>Start</button>
                </div>
            ))}
        </div>
    )
}
```

## Real-Time Updates with Events

For real-time updates (like task status changes), use Wails events:

### Backend (Go)

```go
import "github.com/wailsapp/wails/v2/pkg/runtime"

func (a *App) MonitorTask(taskID int) {
    // Your monitoring logic
    go func() {
        for {
            // Check task status
            status := checkTaskStatus(taskID)

            // Emit event to frontend
            runtime.EventsEmit(a.ctx, "task:status", map[string]interface{}{
                "taskId": taskID,
                "status": status,
            })

            time.Sleep(1 * time.Second)
        }
    }()
}
```

### Frontend (React)

```javascript
import { EventsOn, EventsOff } from '../wailsjs/runtime/runtime'

useEffect(() => {
    // Listen for task status updates
    const unsubscribe = EventsOn("task:status", (data) => {
        console.log(`Task ${data.taskId} is now ${data.status}`)
        // Update UI with new status
        updateTaskStatus(data.taskId, data.status)
    })

    // Cleanup on unmount
    return () => EventsOff("task:status")
}, [])
```

## Common Integration Patterns

### 1. CRUD Operations

```go
// Create
func (a *App) CreateTask(name string, config map[string]interface{}) (Task, error) {
    // Your creation logic
    task := Task{ID: generateID(), Name: name}
    // Save to database/memory
    return task, nil
}

// Read
func (a *App) GetTask(id int) (Task, error) {
    // Your fetch logic
    return fetchTaskByID(id)
}

// Update
func (a *App) UpdateTask(id int, updates map[string]interface{}) error {
    // Your update logic
    return updateTaskInDB(id, updates)
}

// Delete
func (a *App) DeleteTask(id int) error {
    // Your deletion logic
    return removeTaskFromDB(id)
}
```

### 2. File Operations

```go
import (
    "encoding/json"
    "io/ioutil"
    "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Import accounts from file
func (a *App) ImportAccounts() ([]Account, error) {
    // Open file dialog
    filePath, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
        Title: "Select Accounts File",
        Filters: []runtime.FileFilter{
            {DisplayName: "Text Files", Pattern: "*.txt;*.csv"},
        },
    })

    if err != nil {
        return nil, err
    }

    // Read file
    data, err := ioutil.ReadFile(filePath)
    if err != nil {
        return nil, err
    }

    // Parse accounts
    accounts := parseAccounts(data)
    return accounts, nil
}

// Export data
func (a *App) ExportData(data interface{}) error {
    // Save file dialog
    filePath, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
        Title: "Export Data",
        DefaultFilename: "export.json",
    })

    if err != nil {
        return err
    }

    // Convert to JSON
    jsonData, _ := json.MarshalIndent(data, "", "  ")

    // Write to file
    return ioutil.WriteFile(filePath, jsonData, 0644)
}
```

### 3. Configuration/Settings

```go
type Settings struct {
    AutoStart     bool   `json:"autoStart"`
    RetryAttempts int    `json:"retryAttempts"`
    TaskDelay     int    `json:"taskDelay"`
    WebhookURL    string `json:"webhookUrl"`
}

func (a *App) GetSettings() Settings {
    // Load from config file or database
    return loadSettings()
}

func (a *App) SaveSettings(settings Settings) error {
    // Save to config file or database
    return saveSettings(settings)
}
```

### 4. Proxy Management

```go
type Proxy struct {
    ID       int    `json:"id"`
    IP       string `json:"ip"`
    Port     string `json:"port"`
    Username string `json:"username"`
    Password string `json:"password"`
    Type     string `json:"type"` // "residential", "datacenter", etc.
    Status   string `json:"status"`
    Speed    string `json:"speed"`
}

func (a *App) TestProxy(proxyID int) (bool, error) {
    proxy := getProxyByID(proxyID)

    // Test the proxy
    isWorking := testProxyConnection(proxy)

    // Update status
    if isWorking {
        updateProxyStatus(proxyID, "active")
    } else {
        updateProxyStatus(proxyID, "inactive")
    }

    // Emit event for real-time UI update
    runtime.EventsEmit(a.ctx, "proxy:tested", map[string]interface{}{
        "proxyId": proxyID,
        "status":  isWorking,
    })

    return isWorking, nil
}
```

### 5. Harvester Management

```go
type Harvester struct {
    ID     int    `json:"id"`
    Name   string `json:"name"`
    Type   string `json:"type"` // "captcha", "checkout"
    Tokens int    `json:"tokens"`
    Status string `json:"status"`
    Rate   string `json:"rate"`
}

func (a *App) StartHarvester(harvesterID int) error {
    // Start harvesting in background
    go func() {
        for {
            // Harvest token
            token := harvestToken(harvesterID)

            // Emit token event
            runtime.EventsEmit(a.ctx, "token:harvested", map[string]interface{}{
                "harvesterId": harvesterID,
                "token":       token,
                "timestamp":   time.Now(),
            })

            time.Sleep(time.Second * 5)
        }
    }()

    return nil
}
```

## Error Handling

Always handle errors properly:

```go
func (a *App) RiskyOperation() error {
    if err := doSomething(); err != nil {
        // Log the error
        log.Printf("Error in RiskyOperation: %v", err)

        // Optionally show dialog to user
        runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
            Type:    runtime.ErrorDialog,
            Title:   "Error",
            Message: "Operation failed: " + err.Error(),
        })

        return err
    }
    return nil
}
```

## Logging

Use proper logging for debugging:

```go
import "log"

func (a *App) DoSomething() {
    log.Println("Starting operation...")
    // Your code
    log.Printf("Processed %d items", count)
    log.Println("Operation complete")
}
```

Logs will appear in the terminal when running `wails dev`.

## Database/Storage

You can use any Go database library:

```go
import (
    "database/sql"
    _ "github.com/mattn/go-sqlite3"
)

func (a *App) initDB() error {
    db, err := sql.Open("sqlite3", "./eclipse.db")
    if err != nil {
        return err
    }

    // Create tables
    _, err = db.Exec(`
        CREATE TABLE IF NOT EXISTS tasks (
            id INTEGER PRIMARY KEY,
            name TEXT,
            status TEXT
        )
    `)

    return err
}
```

## HTTP Requests

For making HTTP requests (e.g., to retailers):

```go
import (
    "net/http"
    "io/ioutil"
)

func (a *App) CheckStock(productURL string) (bool, error) {
    resp, err := http.Get(productURL)
    if err != nil {
        return false, err
    }
    defer resp.Body.Close()

    body, _ := ioutil.ReadAll(resp.Body)
    inStock := checkStockInHTML(body)

    return inStock, nil
}
```

## Testing Your Integration

1. Run in dev mode: `wails dev`
2. Open DevTools in the app (right-click → Inspect)
3. Check console for errors
4. Test each function from the UI
5. Check terminal for Go logs

## Performance Tips

1. **Use goroutines** for long-running tasks
2. **Emit events** for real-time updates instead of polling
3. **Cache data** when appropriate
4. **Use connection pools** for databases
5. **Implement rate limiting** for API calls

## Security

1. **Never** expose sensitive data in logs
2. **Encrypt** passwords and tokens in storage
3. **Validate** all input from frontend
4. **Use HTTPS** for all external requests
5. **Keep dependencies updated**

## Deployment

When building for production:

```bash
wails build
```

The executable will be self-contained with:
- Go binary
- React frontend (embedded)
- All assets

No separate installation needed for end users.

## Common Issues

**Issue**: Functions not appearing in frontend
- **Solution**: Restart `wails dev` after adding new Go functions

**Issue**: Data not updating in UI
- **Solution**: Use events instead of expecting automatic updates

**Issue**: CORS errors
- **Solution**: Not applicable - Wails doesn't use HTTP, so no CORS issues

## Next Steps

1. Review existing `app.go` example methods
2. Replace with your actual automation logic
3. Test each feature thoroughly
4. Add error handling
5. Implement real-time updates with events
6. Add logging for debugging
7. Test the production build

## Resources

- Wails Docs: https://wails.io/docs/reference/runtime/intro
- Go Documentation: https://go.dev/doc/
- Example Apps: https://wails.io/docs/community/showcase

## Questions?

If you need help integrating specific features, refer to:
- `FEATURES.md` - What each page does
- `README.md` - General project info
- Wails docs - Technical details
