package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// probePanes reports the Rex pane state (alive, exited, missing) for each requested lane
// item ID, or nil when Rex is unavailable or a listing fails. Tests replace it.
var probePanes = detectRexPanes

const rexProbeTimeout = 5 * time.Second

// turnState is a headless lane's pane state, from its turn lock: such a lane needs no pane,
// and Rex is not asked about it.
func turnState(running bool) string {
	if running {
		return foreman.PaneAlive
	}
	return foreman.PaneExited
}

type rexRunner func(ctx context.Context, args ...string) ([]byte, error)

func execRex(ctx context.Context, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, rexProbeTimeout)
	defer cancel()
	return exec.CommandContext(cctx, "rex", args...).Output()
}

// detectRexPanes queries Rex for the panes of items using the same label convention
// ("hyp:<item>") and listing rules as rex/foreman.lua: any listing failure returns nil so
// a pane is never reported missing by mistake.
func detectRexPanes(ctx context.Context, items []string) map[string]string {
	return detectRexPanesWith(ctx, items, execRex)
}

func detectRexPanesWith(ctx context.Context, items []string, run rexRunner) map[string]string {
	if len(items) == 0 {
		return nil
	}
	blocks, err := laneBlocks(ctx, run)
	if err != nil {
		return nil
	}
	out := make(map[string]string, len(items))
	for _, item := range items {
		blockID, ok := blocks[item]
		if !ok {
			out[item] = foreman.PaneMissing
			continue
		}
		praw, err := run(ctx, "block", "call", "-b", blockID, "process")
		if err != nil {
			out[item] = foreman.PaneMissing
			continue
		}
		var pv struct {
			Child json.RawMessage `json:"child"`
		}
		if err := json.Unmarshal(praw, &pv); err != nil {
			out[item] = foreman.PaneMissing
			continue
		}
		child := strings.TrimSpace(string(pv.Child))
		if child != "" && child != "null" && child != "false" {
			out[item] = foreman.PaneAlive
		} else {
			out[item] = foreman.PaneExited
		}
	}
	return out
}

// laneBlocks lists the Rex blocks that carry a lane's label ("hyp:<item>"), as item -> block
// id, over every session. A failed listing is an error, never an empty answer.
func laneBlocks(ctx context.Context, run rexRunner) (map[string]string, error) {
	raw, err := run(ctx, "session", "ls", "--json")
	if err != nil {
		return nil, err
	}
	var sv struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &sv); err != nil {
		return nil, err
	}
	blocks := make(map[string]string)
	for _, s := range sv.Sessions {
		if s.SessionID == "" {
			continue
		}
		braw, err := run(ctx, "block", "ls", "-s", s.SessionID, "--json")
		if err != nil {
			return nil, err
		}
		var bv struct {
			Blocks []struct {
				BlockID string `json:"block_id"`
				Label   string `json:"label"`
			} `json:"blocks"`
		}
		if err := json.Unmarshal(braw, &bv); err != nil {
			return nil, err
		}
		for _, b := range bv.Blocks {
			if item, ok := strings.CutPrefix(b.Label, "hyp:"); ok && item != "" && b.BlockID != "" {
				blocks[item] = b.BlockID
			}
		}
	}
	return blocks, nil
}
