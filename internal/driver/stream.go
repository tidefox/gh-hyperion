package driver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// A headless lane reads its harness's output as a stream of events. The kinds below are what a
// runner needs and nothing it should not act on: a turn's end carries no verdict. Claude Code's
// result event reads `subtype: success` even after the Stop hook let a lane end as failed
// (docs/lane-contract.md, "Headless turns"), so the verdict comes from the journal and never
// from the stream.

// StreamKind names one kind of StreamEvent.
type StreamKind string

const (
	StreamSession          StreamKind = "session"           // the harness started a session
	StreamText             StreamKind = "text"              // the model said something
	StreamToolCall         StreamKind = "tool_call"         // the model asked for a tool
	StreamToolResult       StreamKind = "tool_result"       // a tool's answer
	StreamUsage            StreamKind = "usage"             // the turn's tokens, and the session's tokens and cost
	StreamPermissionDenied StreamKind = "permission_denied" // a rule or the missing prompt refused a tool
	StreamTurnEnd          StreamKind = "turn_end"          // the harness has nothing more to say
	StreamLimit            StreamKind = "limit"             // the account's usage limit refused a request
	StreamQuota            StreamKind = "quota"             // how much of the account's quota windows is used
)

// QuotaWindow is one of the account's quota windows as a stream reported it.
type QuotaWindow struct {
	Used     float64 // 0 to 1
	ResetsAt time.Time
}

// TokenUsage is a turn's token counts.
type TokenUsage struct {
	Input      int // input tokens that were not cached
	CacheWrite int // tokens written to the prompt cache
	CacheRead  int // tokens read from the prompt cache
	Output     int // output tokens
}

// StreamEvent is one thing a harness's stream said. Only the fields of its Kind are set.
type StreamEvent struct {
	Kind    StreamKind
	Session string                 // StreamSession
	Model   string                 // StreamSession: the model that answers, as the harness names it
	ResetAt time.Time              // StreamLimit: when the limit lifts
	Text    string                 // StreamLimit: the limit's type; StreamText; StreamPermissionDenied: the harness's message; StreamToolResult: the content
	Tool    string                 // StreamToolCall, StreamPermissionDenied: the tool's name
	ToolID  string                 // StreamToolCall, StreamToolResult, StreamPermissionDenied: the call's id
	Input   json.RawMessage        // StreamToolCall: the tool's input, as the harness wrote it
	IsError bool                   // StreamToolResult: the tool reported an error
	Usage   *TokenUsage            // StreamUsage
	Quota   map[string]QuotaWindow // StreamQuota: by window name (five_hour, seven_day)
	// SessionTokens and CostUSD (StreamUsage) are the session's running totals, a resumed
	// session's earlier turns and every subagent included; Usage is this turn's main loop
	// alone. CostUSD is the CLI's own estimate.
	SessionTokens *TokenUsage
	CostUSD       float64
	Reason        string // StreamTurnEnd: why the model stopped, for the log; never a verdict
}

// StreamParser is a driver that reads its harness's headless output. A driver that reports the
// Headless capability implements it (the conformance suite checks).
type StreamParser interface {
	ParseStream(io.Reader) ([]StreamEvent, error)
}

// ParseStream reads a `claude -p --output-format stream-json` stream, one JSON object per line.
// Lines of a kind it does not know (hooks, thinking counts) are skipped; a line that
// is not JSON is an error that names the line.
func (Claude) ParseStream(r io.Reader) ([]StreamEvent, error) {
	var (
		evs    []StreamEvent
		denied = map[string]bool{} // tool_use ids a permission_denied event already reported
	)
	br := bufio.NewReaderSize(r, 64<<10)
	for n := 1; ; n++ {
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			got, perr := parseClaudeLine(line, denied)
			if perr != nil {
				return evs, fmt.Errorf("claude stream line %d: %w", n, perr)
			}
			evs = append(evs, got...)
		}
		if err == io.EOF {
			return evs, nil
		}
		if err != nil {
			return evs, fmt.Errorf("claude stream: %w", err)
		}
	}
}

// claudeHeader is what every stream line has; the rest is read by the kind it names.
type claudeHeader struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
}

// claudeMessage is an assistant or user line: its message is an object of content blocks.
type claudeMessage struct {
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// claudeBlock is one content block of an assistant or user message.
type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// claudeDenied is a permission_denied line; there `message` is a string.
type claudeDenied struct {
	Tool    string `json:"tool_name"`
	ID      string `json:"tool_use_id"`
	Message string `json:"message"`
}

// claudeResult is the result line. Its subtype and is_error are not read at all: see the top
// of this file.
type claudeResult struct {
	StopReason string   `json:"stop_reason"`
	Cost       *float64 `json:"total_cost_usd"`
	Usage      *struct {
		Input       int `json:"input_tokens"`
		CacheCreate int `json:"cache_creation_input_tokens"`
		CacheRead   int `json:"cache_read_input_tokens"`
		Output      int `json:"output_tokens"`
	} `json:"usage"`
	// Models is the session's totals by model.
	Models map[string]struct {
		Input       int `json:"inputTokens"`
		CacheCreate int `json:"cacheCreationInputTokens"`
		CacheRead   int `json:"cacheReadInputTokens"`
		Output      int `json:"outputTokens"`
	} `json:"modelUsage"`
	Denials []struct {
		Tool  string          `json:"tool_name"`
		ID    string          `json:"tool_use_id"`
		Input json.RawMessage `json:"tool_input"`
	} `json:"permission_denials"`
}

func parseClaudeLine(line []byte, denied map[string]bool) ([]StreamEvent, error) {
	var h claudeHeader
	if err := json.Unmarshal(line, &h); err != nil {
		return nil, err
	}
	switch {
	case h.Type == "system" && h.Subtype == "init":
		var init struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(line, &init) // a name that cannot be read is a name not known
		return []StreamEvent{{Kind: StreamSession, Session: h.SessionID, Model: init.Model}}, nil
	case h.Type == "system" && h.Subtype == "permission_denied":
		var d claudeDenied
		if err := json.Unmarshal(line, &d); err != nil {
			return nil, err
		}
		denied[d.ID] = true
		return []StreamEvent{{Kind: StreamPermissionDenied, Tool: d.Tool, ToolID: d.ID, Text: d.Message}}, nil
	case h.Type == "assistant" || h.Type == "user":
		return parseClaudeMessage(line, h.Type)
	case h.Type == "result":
		return parseClaudeResult(line, denied)
	case h.Type == "rate_limit_event":
		return parseClaudeRateLimit(line)
	}
	return nil, nil
}

// parseClaudeRateLimit yields a quota event for the windows in unifiedWindows, and a limit
// event for a rejected status with a reset time. The other statuses (allowed, allowed_warning)
// let the request through, and so does a rejected window while the account spends overage.
func parseClaudeRateLimit(line []byte) ([]StreamEvent, error) {
	var r struct {
		Info struct {
			Status   string          `json:"status"`
			ResetsAt int64           `json:"resetsAt"` // Unix seconds
			Type     string          `json:"rateLimitType"`
			Overage  bool            `json:"isUsingOverage"`
			Windows  json.RawMessage `json:"unifiedWindows"`
		} `json:"rate_limit_info"`
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, err
	}
	var evs []StreamEvent
	if q := claudeQuota(r.Info.Windows); len(q) > 0 {
		evs = append(evs, StreamEvent{Kind: StreamQuota, Quota: q})
	}
	if i := r.Info; i.Status == "rejected" && !i.Overage && i.ResetsAt > 0 {
		evs = append(evs, StreamEvent{Kind: StreamLimit, ResetAt: time.Unix(i.ResetsAt, 0).UTC(), Text: i.Type})
	}
	return evs, nil
}

// claudeQuota reads the five_hour and seven_day windows of unifiedWindows. A window that lacks
// a value or has one out of range makes the whole reading nil: half a reading is not a reading.
// It is decoded apart from the line, so that a bad one does not lose the limit the line names.
func claudeQuota(raw json.RawMessage) map[string]QuotaWindow {
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	out := map[string]QuotaWindow{}
	for _, name := range []string{"five_hour", "seven_day"} {
		b, ok := in[name]
		if !ok {
			continue
		}
		var w struct {
			Utilization *float64 `json:"utilization"` // 0 to 1
			ResetsAt    *int64   `json:"resetsAt"`    // Unix seconds
		}
		if json.Unmarshal(b, &w) != nil || w.Utilization == nil || w.ResetsAt == nil ||
			*w.Utilization < 0 || *w.Utilization > 1 || *w.ResetsAt <= 0 || *w.ResetsAt > 1<<40 {
			return nil
		}
		out[name] = QuotaWindow{Used: *w.Utilization, ResetsAt: time.Unix(*w.ResetsAt, 0).UTC()}
	}
	return out
}

func parseClaudeMessage(line []byte, typ string) ([]StreamEvent, error) {
	var m claudeMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, err
	}
	// A user message's content may be a plain string; only blocks carry events.
	var blocks []claudeBlock
	if err := json.Unmarshal(m.Message.Content, &blocks); err != nil {
		return nil, nil
	}
	var evs []StreamEvent
	for _, b := range blocks {
		switch {
		case typ == "assistant" && b.Type == "text" && b.Text != "":
			evs = append(evs, StreamEvent{Kind: StreamText, Text: b.Text})
		case typ == "assistant" && b.Type == "tool_use":
			evs = append(evs, StreamEvent{Kind: StreamToolCall, Tool: b.Name, ToolID: b.ID, Input: b.Input})
		case typ == "user" && b.Type == "tool_result":
			evs = append(evs, StreamEvent{Kind: StreamToolResult, ToolID: b.ToolUseID, Text: toolResultText(b.Content), IsError: b.IsError})
		}
	}
	return evs, nil
}

// toolResultText is a tool result's content, which is a string or a list of text blocks.
func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []claudeBlock
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out string
	for _, p := range parts {
		if p.Type == "text" {
			if out != "" {
				out += "\n"
			}
			out += p.Text
		}
	}
	return out
}

// parseClaudeResult turns the result line into the turn's usage and its end. A refusal the
// stream did not announce as a permission_denied event is reported from permission_denials, so
// each refusal comes out once.
func parseClaudeResult(line []byte, denied map[string]bool) ([]StreamEvent, error) {
	var r claudeResult
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, err
	}
	var evs []StreamEvent
	for _, d := range r.Denials {
		if d.ID != "" && denied[d.ID] {
			continue
		}
		denied[d.ID] = true
		evs = append(evs, StreamEvent{Kind: StreamPermissionDenied, Tool: d.Tool, ToolID: d.ID, Input: d.Input})
	}
	if r.Usage != nil || r.Cost != nil {
		u := StreamEvent{Kind: StreamUsage}
		if r.Usage != nil {
			u.Usage = &TokenUsage{Input: r.Usage.Input, CacheWrite: r.Usage.CacheCreate, CacheRead: r.Usage.CacheRead, Output: r.Usage.Output}
		}
		if r.Cost != nil {
			u.CostUSD = *r.Cost
		}
		if len(r.Models) > 0 {
			var total TokenUsage
			for _, m := range r.Models {
				total.Input += m.Input
				total.CacheWrite += m.CacheCreate
				total.CacheRead += m.CacheRead
				total.Output += m.Output
			}
			u.SessionTokens = &total
		}
		evs = append(evs, u)
	}
	return append(evs, StreamEvent{Kind: StreamTurnEnd, Reason: r.StopReason}), nil
}
