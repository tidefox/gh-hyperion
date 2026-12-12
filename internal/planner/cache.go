package planner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

// entry is what the cache file holds: the answer to one queue, a checked proposal or the
// reason there was none.
type entry struct {
	Hash     string    `json:"hash"`
	Time     time.Time `json:"time"`
	Proposal *Proposal `json:"proposal,omitempty"` // with board item IDs, not the refs the model saw
	Failure  *Failure  `json:"failure,omitempty"`
}

// Hash names the queue as the planner sees it, so that one call is made per change of it.
// It covers what a person wrote or the planner reads (ID, kind, title, text without the
// hyperion block, labels, priority), the gates, the sizes on offer, the model and the prompt
// version. It leaves out each item's status, size and block, which the plan itself writes,
// and the order the board shows, so applying a plan does not change the hash; and it leaves
// out the context (running and finished items), which does not call for a new plan.
func Hash(in Input, model string) string {
	type item struct {
		ID, Kind, Title, Body, Priority string
		Labels                          []string
	}
	var items []item
	for _, it := range in.Queue() {
		labels := append([]string(nil), it.Labels...)
		sort.Strings(labels)
		items = append(items, item{it.ID, it.Kind, it.Title, strings.TrimSpace(lane.WithoutSpec(it.Body)), it.Priority, labels})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	gates := append([]string(nil), in.Gates...)
	sort.Strings(gates)
	b, _ := json.Marshal(map[string]any{"v": PromptVersion, "model": model, "gates": gates, "sizes": in.Sizes, "items": items})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// loadCache reads the cache file; a missing one is an empty entry.
func loadCache(path string) entry {
	b, err := os.ReadFile(path)
	if err != nil {
		return entry{}
	}
	var e entry
	if json.Unmarshal(b, &e) != nil {
		return entry{} // a damaged cache is a miss, never an error
	}
	return e
}

// saveCache replaces the cache file atomically; it is private to the user.
func saveCache(path string, e entry) error {
	b, err := json.MarshalIndent(e, "", " ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".planner-*")
	if err != nil {
		return fmt.Errorf("planner cache: %w", err)
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return fmt.Errorf("planner cache: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("planner cache: %w", err)
	}
	if err := os.Chmod(f.Name(), 0o600); err != nil {
		return fmt.Errorf("planner cache: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("planner cache: %w", err)
	}
	return nil
}
