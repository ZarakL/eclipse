//go:build embed_shape3

package embedded

import _ "embed"

//go:embed login_harvest_worker.exe
var LoginWorkerExe []byte
