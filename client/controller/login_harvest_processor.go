package controller

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"eclipse-gui/internal/login"
)

// loginShapeFileData is the JSON schema written by login_harvest_worker.py.
type loginShapeFileData struct {
	ID           string            `json:"id"`
	ShapeHeaders map[string]string `json:"shapeHeaders"`
	UserAgent    string            `json:"userAgent"`
	Metadata     struct {
		CreatedAt int64  `json:"createdAt"`
		ExpiresAt int64  `json:"expiresAt"`
		WorkerID  int    `json:"workerID"`
		ProxyUsed string `json:"proxyUsed"` // IP only, for logging
		ProxyFull string `json:"proxyFull"` // full "ip:port" or "ip:port:user:pass"
	} `json:"metadata"`
}

// importLoginShapeFile reads a loginshape_h*.json file and adds the token to
// the global login shape pool. The file is deleted after a successful import.
func (gm *GUIManager) importLoginShapeFile(filePath string) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}

	var fd loginShapeFileData
	if err := json.Unmarshal(data, &fd); err != nil {
		return fmt.Errorf("parse: %w", err)
	}

	if len(fd.ShapeHeaders) == 0 {
		os.Remove(filePath)
		return fmt.Errorf("no shape headers in %s — discarded", fd.ID)
	}

	token := &login.LoginShapeToken{
		ShapeHeaders: fd.ShapeHeaders,
		UserAgent:    fd.UserAgent,
		CreatedAt:    time.UnixMilli(fd.Metadata.CreatedAt),
		ExpiresAt:    time.UnixMilli(fd.Metadata.ExpiresAt),
		WorkerID:     fd.Metadata.WorkerID,
		ProxyHost:    fd.Metadata.ProxyUsed,
		ProxyFull:    fd.Metadata.ProxyFull,
	}

	gm.loginShapeMu.Lock()
	pool := gm.loginShapePool
	gm.loginShapeMu.Unlock()

	if pool == nil {
		// Pool not initialised — harvester was stopped; discard silently.
		os.Remove(filePath)
		return nil
	}

	accepted := pool.Add(token)
	os.Remove(filePath)
	if !accepted {
		return fmt.Errorf("pool full or token expired — discarded %s", fd.ID)
	}

	fmt.Printf("[LoginShape] imported token %s (worker=%d, pool=%d)\n",
		fd.ID, fd.Metadata.WorkerID, pool.Len())
	return nil
}
