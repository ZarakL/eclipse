package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type BotLogger struct {
	logFile *os.File
	mu      sync.Mutex
}

// NewBotLogger creates a logger for general bot operations
func NewBotLogger(eclipseGUIRoot string) (*BotLogger, error) {
	logDir := filepath.Join(eclipseGUIRoot, "logs", "bot")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, err
	}

	// Daily log file
	today := time.Now().Format("20060102")
	logPath := filepath.Join(logDir, fmt.Sprintf("bot_operations_%s.log", today))

	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, err
	}

	return &BotLogger{
		logFile: file,
	}, nil
}

func (bl *BotLogger) Log(message string) {
	bl.mu.Lock()
	defer bl.mu.Unlock()

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	logLine := fmt.Sprintf("[%s] %s\n", timestamp, message)
	bl.logFile.WriteString(logLine)
	bl.logFile.Sync()
}

func (bl *BotLogger) Close() {
	bl.mu.Lock()
	defer bl.mu.Unlock()
	if bl.logFile != nil {
		bl.logFile.Close()
	}
}
