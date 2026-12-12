package lane

import "strings"

// isFailure says whether an entry of this kind records something that went wrong, for the
// brief's "last failure". The foreman adds its own kinds, which end in "_failed" or are one
// of the words below.
func isFailure(kind string) bool {
	switch kind {
	case KindFailure, "timeout", "choked", "killed":
		return true
	}
	return len(kind) > len("_failed") && strings.HasSuffix(kind, "_failed")
}
