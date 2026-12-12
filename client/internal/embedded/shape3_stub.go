//go:build !embed_shape3

package embedded

// Shape3WorkerExe is nil in dev builds.
// findShape3Worker falls back to the raw Python script via wails dev.
var Shape3WorkerExe []byte
