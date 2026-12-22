package view

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// maxProof bounds the proof lines an item carries: the latest ones.
const maxProof = 5

// Usage is an item's tokens and cost, summed over every headless turn its stream records.
type Usage struct {
	Input      int     `json:"input"` // input tokens that were not cached
	CacheWrite int     `json:"cache_write"`
	CacheRead  int     `json:"cache_read"`
	Output     int     `json:"output"`
	CostUSD    float64 `json:"cost_usd,omitempty"` // the harness's own figure; zero when it gave none
}

// streamCache holds each stream file's sum as of its size and time, so that a Loader reads a
// stream again only when it has changed.
type streamCache map[string]streamSum

type streamSum struct {
	size  int64
	mod   time.Time
	usage *Usage
}

func (b builder) proof(v *View, it foreman.SnapshotItem) []string {
	entries, err := b.jr.Read(b.o.Project, it.ID)
	if err != nil {
		if it.Lane == "" && b.o.Events < 0 { // else the lane or the events report it
			b.problem(v, "journal of %s: %v", it.ID, err)
		}
		return nil
	}
	var lines []string
	for _, e := range foreman.Run(entries) {
		if s, _ := e.Fields["proof"].(string); s != "" && !slices.Contains(lines, s) {
			lines = append(lines, s)
		}
	}
	return lines[max(0, len(lines)-maxProof):]
}

func (b builder) usage(v *View, item string) *Usage {
	path, err := b.jr.File(b.o.Project, item, lane.StreamExt)
	if err != nil {
		b.problem(v, "stream of %s: %v", item, err)
		return nil
	}
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		if c, ok := b.streams[path]; ok && c.size == fi.Size() && c.mod.Equal(fi.ModTime()) {
			return c.usage
		}
		var u *Usage
		if u, err = readUsage(path); err == nil {
			if b.streams != nil {
				b.streams[path] = streamSum{size: fi.Size(), mod: fi.ModTime(), usage: u}
			}
			return u
		}
	}
	b.problem(v, "stream of %s: %v", item, err)
	return nil
}

// readUsage sums the usage of a stream file's result lines; nil if it has none. A line that
// does not parse is skipped: the runner keeps whatever claude printed, and the last line may
// be half written.
func readUsage(path string) (*Usage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var sum *Usage
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		// Most of a stream is partial messages: only a line that may be a result is parsed.
		if bytes.Contains(line, []byte(`"result"`)) {
			evs, perr := driver.Claude{}.ParseStream(bytes.NewReader(line))
			if perr == nil {
				for _, e := range evs {
					if e.Kind != driver.StreamUsage {
						continue
					}
					if sum == nil {
						sum = &Usage{}
					}
					if t := e.Usage; t != nil {
						sum.Input += t.Input
						sum.CacheWrite += t.CacheWrite
						sum.CacheRead += t.CacheRead
						sum.Output += t.Output
					}
					sum.CostUSD += e.CostUSD
				}
			}
		}
		if err == io.EOF {
			return sum, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
