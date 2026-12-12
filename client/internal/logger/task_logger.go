package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type TaskLogger struct {
	taskID  string
	logFile *os.File
	mu      sync.Mutex
	logDir  string
}

// NewTaskLogger creates a logger for a specific task
func NewTaskLogger(taskID, eclipseGUIRoot string) (*TaskLogger, error) {
	// Logs directory: eclipse-gui/eclipse-gui/logs/tasks/
	logDir := filepath.Join(eclipseGUIRoot, "logs", "tasks")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, err
	}

	// Create daily log file for this task
	today := time.Now().Format("20060102")
	logPath := filepath.Join(logDir, fmt.Sprintf("task_%s_%s.log", taskID, today))

	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, err
	}

	return &TaskLogger{
		taskID:  taskID,
		logFile: file,
		logDir:  logDir,
	}, nil
}

// Log writes a timestamped message to the task log
func (tl *TaskLogger) Log(message string) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	logLine := fmt.Sprintf("[%s] %s\n", timestamp, message)

	// Write to file
	tl.logFile.WriteString(logLine)
	tl.logFile.Sync()
}

// LogEvent logs a structured event with emoji indicator
func (tl *TaskLogger) LogEvent(emoji, event, details string) {
	message := fmt.Sprintf("%s %s: %s", emoji, event, details)
	tl.Log(message)
}

// Close closes the log file
func (tl *TaskLogger) Close() {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	if tl.logFile != nil {
		tl.logFile.Close()
	}
}

// GetRecentLogs reads the last N lines from all log files for this task
func (tl *TaskLogger) GetRecentLogs(maxLines int) ([]string, error) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	// Pattern: task_[taskID]_*.log
	pattern := filepath.Join(tl.logDir, fmt.Sprintf("task_%s_*.log", tl.taskID))
	files, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}

	// Read all matching files (sorted by date)
	var allLines []string
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		lines := strings.Split(string(content), "\n")
		allLines = append(allLines, lines...)
	}

	// Return last N lines
	if len(allLines) > maxLines {
		return allLines[len(allLines)-maxLines:], nil
	}
	return allLines, nil
}
