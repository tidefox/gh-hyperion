package lane

import (
	"crypto/rand"
	"fmt"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The lane record and the journal kinds live in lanerec, which the hooks import without
// the rest of lane.
type (
	Info   = lanerec.Info
	Launch = lanerec.Launch
)

const (
	Dir              = lanerec.Dir
	KindClaim        = lanerec.KindClaim
	KindClaimAborted = lanerec.KindClaimAborted
	KindVerifyFailed = lanerec.KindVerifyFailed
	KindVerifyPassed = lanerec.KindVerifyPassed
	KindFailure      = lanerec.KindFailure
	KindWake         = lanerec.KindWake
	KindReviewWake   = lanerec.KindReviewWake
	KindPush         = lanerec.KindPush
	KindClose        = lanerec.KindClose
	FileReviewReply  = lanerec.FileReviewReply
	FilePRSummary    = lanerec.FilePRSummary
	MaxVerifyTries   = lanerec.MaxVerifyTries
)

var (
	ErrNoLane   = lanerec.ErrNoLane
	RecordPath  = lanerec.RecordPath
	WriteRecord = lanerec.WriteRecord
	FindRecord  = lanerec.FindRecord
	FindState   = lanerec.FindState
	ReadState   = lanerec.ReadState
	Save        = lanerec.Save
)

// NewSession returns a random UUID (version 4), the session ID a harness is given.
func NewSession() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
