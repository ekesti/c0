//go:build cgo && unix

package rt

// Ensure the cgo runtime (runtime.iscgo, _cgo_init, crosscall2) is initialized
// when building with CGO_ENABLED=1 (including android and ios), even if the
// calling package does not import "C" or purego directly.
import _ "runtime/cgo"
