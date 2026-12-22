package conductor

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Conversation is all Hyperion keeps of one: the harness holds its text.
type Conversation struct {
	ID      string    `json:"id"` // the harness's session id
	Title   string    `json:"title"`
	Updated time.Time `json:"updated"`
}

const maxTitle = 60

func (c *Conductor) storePath() string { return filepath.Join(c.state, "conversations.json") }

// Conversations lists the project's conversations, the latest first.
func (c *Conductor) Conversations() ([]Conversation, error) {
	b, err := os.ReadFile(c.storePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []Conversation
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, fmt.Errorf("%s: %w", c.storePath(), err)
	}
	return all, nil
}

// keep puts conv at the head of the list. Only a turn calls it, under the turn's lock.
func (c *Conductor) keep(conv Conversation) error {
	all, err := c.Conversations()
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(o Conversation) bool { return o.ID == conv.ID })
	b, err := json.MarshalIndent(append([]Conversation{conv}, all...), "", "  ")
	if err != nil {
		return err
	}
	return lanerec.WriteFilePrivate(c.storePath(), append(b, '\n'))
}

// title is the first line of a conversation's first message, cut short.
func title(message string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(message), "\n")
	r := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, line))
	if len(r) > maxTitle {
		return string(r[:maxTitle-3]) + "..."
	}
	return string(r)
}

// newSession is a random UUID, the form --session-id takes.
func newSession() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
