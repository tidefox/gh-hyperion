package lane

import (
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// isFailure says whether an entry of this kind records something that went wrong, for the
// brief's "last failure". The foreman adds its own kinds, which end in "_failed" or are one
// of the words below. An auto-merge arming failure is reported to the operator in
// `hyp brief --me`, never handed to the lane to fix.
func isFailure(kind string) bool {
	switch kind {
	case lanerec.KindAutoMergeFailed:
		return false
	case KindFailure, "timeout", "choked", "killed":
		return true
	}
	return len(kind) > len("_failed") && strings.HasSuffix(kind, "_failed")
}
