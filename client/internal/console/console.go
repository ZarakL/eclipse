// Package console captures every byte written to os.Stdout/os.Stderr by any
// Go code in this binary, keeps the last N lines in an in-memory ring buffer,
// fans them out to the original console + an optional on-disk session log,
// and once Attach() is called with a Wails context also streams them live
// into the frontend via the "console:lines" event.
//
// Call order:
//   1. console.Init() at the very top of main() — pipe replacement, ring buffer.
//   2. console.EnableDiskMirror(dataDir) from app.startup once dataDir is known.
//   3. console.Attach(ctx) from app.startup once the Wails context is available.
//
// Anything printed before Attach is still captured by the ring buffer and
// replayed to the frontend via GetRecentLogs() on first mount.
package console

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Line is one captured output line. Fields are JSON-tagged so the Wails
// event payload matches the React ConsolePane's expected shape.
type Line struct {
	Seq    uint64 `json:"seq"`
	TimeMs int64  `json:"timeMs"`
	Stream string `json:"stream"` // "stdout" | "stderr"
	Level  string `json:"level"`  // "info" | "warn" | "error"
	Text   string `json:"text"`
}

const (
	bufferCap    = 5000                   // ring-buffer line cap
	batchTick    = 16 * time.Millisecond  // ~60fps max event rate
	batchMaxSize = 256                    // flush early if pending exceeds this
)

var (
	state struct {
		mu sync.Mutex

		initialized bool

		// Ring buffer.
		ring  []Line
		rpos  int
		rlen  int
		rseq  uint64

		// Writers that tee output. stdoutW/stderrW each wrap one of:
		//   originalStdout/Stderr, diskLog (if enabled), captureWriter.
		origStdout *os.File
		origStderr *os.File
		diskFile   *os.File

		// Pending lines waiting to be flushed as a Wails event.
		pending []Line

		// Context for event emission. Set by Attach().
		emitCtx    context.Context
		emitActive atomic.Bool
	}
)

// Init must be called at the very top of main(), before any code that caches
// os.Stdout or os.Stderr. Idempotent.
func Init() error {
	state.mu.Lock()
	defer state.mu.Unlock()

	if state.initialized {
		return nil
	}
	state.ring = make([]Line, bufferCap)

	// Save originals so we can keep writing to the real console too
	// (matters for `wails dev` and any detached terminal).
	state.origStdout = os.Stdout
	state.origStderr = os.Stderr

	if err := pipeStream("stdout", &state.origStdout); err != nil {
		return fmt.Errorf("stdout capture: %w", err)
	}
	if err := pipeStream("stderr", &state.origStderr); err != nil {
		return fmt.Errorf("stderr capture: %w", err)
	}

	// Platform-specific: on Windows, also redirect the Win32 stderr handle
	// so Go runtime panic dumps (written via the low-level handle, bypassing
	// os.Stderr) flow through our pipe.
	platformHook()

	state.initialized = true
	return nil
}

// pipeStream replaces the given standard stream with a pipe writer; reads from
// the pipe reader and fans the output out to the original file + the ring
// buffer (+ disk file when enabled).
func pipeStream(stream string, orig **os.File) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	switch stream {
	case "stdout":
		os.Stdout = w
	case "stderr":
		os.Stderr = w
	}
	go func() {
		sc := bufio.NewScanner(r)
		// Default Scanner buffer is 64KB — bump to 1MB so long lines
		// (JWT dumps, payload bodies, goroutine panic traces) don't
		// get silently dropped.
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			text := sc.Text()
			// Mirror to original console so dev-mode PowerShell keeps showing it.
			if *orig != nil {
				fmt.Fprintln(*orig, text)
			}
			appendLine(stream, text)
		}
	}()
	return nil
}

// appendLine writes one line into the ring buffer and queues it for emission.
func appendLine(stream, text string) {
	state.mu.Lock()

	seq := state.rseq + 1
	state.rseq = seq

	line := Line{
		Seq:    seq,
		TimeMs: time.Now().UnixMilli(),
		Stream: stream,
		Level:  detectLevel(text),
		Text:   text,
	}

	// Ring insert.
	state.ring[state.rpos] = line
	state.rpos = (state.rpos + 1) % bufferCap
	if state.rlen < bufferCap {
		state.rlen++
	}

	// Disk mirror.
	if state.diskFile != nil {
		fmt.Fprintln(state.diskFile, text)
	}

	// Queue for frontend.
	state.pending = append(state.pending, line)
	shouldFlush := len(state.pending) >= batchMaxSize

	state.mu.Unlock()

	if shouldFlush && state.emitActive.Load() {
		flushPending()
	}
}

// detectLevel classifies a line by content so the strip can show colored icons
// without every emit site having to tag severity.
func detectLevel(text string) string {
	if text == "" {
		return "info"
	}
	// Fast path on symbols we use in the Go code.
	switch {
	case strings.Contains(text, "❌"),
		strings.Contains(text, "💥"),
		strings.Contains(text, "panic:"),
		strings.Contains(text, "fatal error:"):
		return "error"
	case strings.Contains(text, "⚠️"),
		strings.Contains(text, "⚠"):
		return "warn"
	}
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "panic"),
		strings.Contains(lower, "fatal"),
		strings.Contains(lower, " error"),
		strings.Contains(lower, "error:"),
		strings.Contains(lower, "failed"):
		return "error"
	case strings.Contains(lower, "warn"):
		return "warn"
	}
	return "info"
}

// EnableDiskMirror starts teeing every captured line into a session log file
// under dataDir/logs/console/. Safe to call once; no-op on second call.
// Errors are swallowed (disk mirror is best-effort — in-memory capture keeps
// working regardless).
func EnableDiskMirror(dataDir string) {
	if dataDir == "" {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()

	if state.diskFile != nil {
		return
	}
	// Keep the legacy path so existing operator workflows (grep, tail) and
	// anything that packages up diagnostics don't need to learn a new dir.
	dir := filepath.Join(dataDir, "logs", "errors")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	stamp := time.Now().Format("20060102_150405")
	path := filepath.Join(dir, fmt.Sprintf("session_%s.log", stamp))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "Eclipse console session — opened %s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(f, "=======================================================\n\n")
	state.diskFile = f
}

// Attach wires the live-emit loop to the Wails context. Called from
// app.startup once the context is available.
func Attach(ctx context.Context) {
	if ctx == nil {
		return
	}
	state.mu.Lock()
	state.emitCtx = ctx
	state.mu.Unlock()
	state.emitActive.Store(true)

	go emitLoop(ctx)
}

func emitLoop(ctx context.Context) {
	t := time.NewTicker(batchTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			flushPending()
			state.emitActive.Store(false)
			return
		case <-t.C:
			flushPending()
		}
	}
}

// flushPending sends the current pending slice as one "console:lines" event.
// Takes a snapshot under the lock, then emits outside the lock.
func flushPending() {
	state.mu.Lock()
	if len(state.pending) == 0 {
		state.mu.Unlock()
		return
	}
	batch := state.pending
	state.pending = nil
	ctx := state.emitCtx
	state.mu.Unlock()

	if ctx == nil {
		return
	}
	wailsruntime.EventsEmit(ctx, "console:lines", batch)
}

// GetRecent returns up to `limit` of the most recently captured lines in
// chronological order. limit <= 0 returns everything in the buffer.
func GetRecent(limit int) []Line {
	state.mu.Lock()
	defer state.mu.Unlock()

	n := state.rlen
	if n == 0 {
		return []Line{}
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]Line, 0, limit)
	// Oldest entry is at (rpos - rlen) mod cap.
	start := (state.rpos - n + bufferCap) % bufferCap
	// Skip forward if caller asked for fewer than we have.
	if limit < n {
		start = (state.rpos - limit + bufferCap) % bufferCap
	}
	for i := 0; i < limit; i++ {
		out = append(out, state.ring[(start+i)%bufferCap])
	}
	return out
}

// Close flushes and closes the disk mirror. Called from app.shutdown.
func Close() {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.diskFile != nil {
		_ = state.diskFile.Sync()
		_ = state.diskFile.Close()
		state.diskFile = nil
	}
}

