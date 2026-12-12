//go:build embed_shape3

package embedded

import _ "embed"

// Shape3WorkerExe holds the shape3_worker.exe binary bundled at CI build time.
// CI copies shape3_harvester/dist/shape3_worker.exe here before running wails build.
//
//go:embed shape3_worker.exe
var Shape3WorkerExe []byte
