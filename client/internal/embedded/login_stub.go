//go:build !embed_shape3

package embedded

// LoginWorkerExe is empty in dev builds; manager.go falls back to the Python script.
var LoginWorkerExe []byte
