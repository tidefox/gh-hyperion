package hook

// A sandboxed lane cannot see the state directory, so its hooks and `hyp lane report` ask
// the lane's runner, which is outside and alone writes for the lane
// (docs/adr/0038-lanes-sandboxed-with-bubblewrap.md). One connection carries one request and
// one reply, each a JSON object.
//
// Everything the lane sends is its own to choose. So a request names no project and no item,
// which are the runner's, and carries no verdict: it can only ask for one.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// SocketEnv is set by a runner that serves a socket, to the socket's path.
const SocketEnv = "HYPERION_RUNNER_SOCKET"

// The requests a runner accepts.
const (
	OpHeartbeat = "heartbeat"
	OpReport    = "report"
	OpVerify    = "verify"
)

const (
	maxRequest = 64 << 10
	maxReply   = 1 << 20
)

// socketWait is how long there is to send a request, or to take a reply. Tests replace it.
var socketWait = 10 * time.Second

// Request is what a lane asks of its runner. A field the runner does not know refuses the
// whole request.
type Request struct {
	Op               string `json:"op"`
	Event            string `json:"event,omitempty"`   // heartbeat: PostToolUse or Notification
	Session          string `json:"session,omitempty"` // heartbeat, verify
	Tool             string `json:"tool,omitempty"`
	NotificationType string `json:"notification_type,omitempty"`
	Message          string `json:"message,omitempty"`
	Reason           string `json:"reason,omitempty"` // report
}

// Reply is the runner's answer. Error says that the request was refused or failed.
type Reply struct {
	Error string `json:"error,omitempty"`
	// verify: the Stop hook's answer.
	Block  bool   `json:"block,omitempty"`
	Reason string `json:"reason,omitempty"`
	Notice string `json:"notice,omitempty"`
	// report: what became of the item.
	Report *Reported `json:"report,omitempty"`
}

// Reported is what a report did.
type Reported struct {
	Item      string `json:"item"`
	Line      string `json:"line"`
	Moved     bool   `json:"moved"`
	Commented bool   `json:"commented"`
}

// Handlers is what a runner does for each request, for the one lane it runs.
type Handlers struct {
	Heartbeat func(Input) error
	Verify    func(ctx context.Context, session string) Answer
	Report    func(ctx context.Context, reason string) (Reported, error)
}

// Serve listens on a new socket, private to the user, until stop is called or ctx ends.
// Verifies run one at a time, and so do reports: both count what the journal holds. Nothing is
// started for an asker that has gone. A verify lasts no longer than its asker's connection; a
// report that has started is finished. stop cancels a running verify, waits for what is still
// running and removes the socket; it may be called twice.
func Serve(ctx context.Context, h Handlers) (path string, stop func(), err error) {
	// A directory of its own, near the root: a socket's path may be about 100 bytes long.
	dir, err := os.MkdirTemp("", "hyp-run-*")
	if err != nil {
		return "", nil, err
	}
	path = filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	if err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err != nil {
		if l != nil {
			l.Close()
		}
		os.RemoveAll(dir)
		return "", nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &server{h: h, verify: make(chan struct{}, 1)}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := l.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.serve(ctx, conn)
			}()
		}
	}()
	return path, sync.OnceFunc(func() {
		cancel()
		l.Close()
		wg.Wait()
		os.RemoveAll(dir)
	}), nil
}

type server struct {
	h      Handlers
	verify chan struct{} // holds one: the verify that runs; a wait for it can be given up
	report sync.Mutex
}

func (s *server) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(socketWait))
	// A runner that stops does not wait for a request that is not coming.
	unhook := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
	defer unhook()
	var q Request
	dec := json.NewDecoder(io.LimitReader(conn, maxRequest))
	dec.DisallowUnknownFields()
	var reply Reply
	if err := dec.Decode(&q); err != nil {
		reply.Error = "the request is refused: " + err.Error()
	} else if q.Op == OpVerify {
		asked, done := whileAsked(ctx, conn)
		defer done()
		reply = s.answer(asked, q, nil) // asked ends when the asker goes
	} else {
		reply = s.answer(ctx, q, func() bool { return gone(conn) })
	}
	conn.SetWriteDeadline(time.Now().Add(socketWait))
	json.NewEncoder(conn).Encode(reply)
}

// whileAsked is ctx, ended too when the asker goes: its connection closes or breaks. An
// asker sends one request and then only reads, so the end of what it sends is its going.
// The read ends at the latest when the caller closes conn.
func whileAsked(ctx context.Context, conn net.Conn) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	conn.SetReadDeadline(time.Time{}) // the wait is as long as the command takes
	go func() {
		io.Copy(io.Discard, conn)
		cancel()
	}()
	return ctx, cancel
}

// goneWait is how long gone waits to see an asker go. What has already happened is read at
// once, so the wait is only spent on an asker that is still there.
const goneWait = 20 * time.Millisecond

// gone says whether the asker's connection has ended, as whileAsked has it, for a request
// that is about to start and will not be given up after.
func gone(conn net.Conn) bool {
	conn.SetReadDeadline(time.Now().Add(goneWait))
	_, err := io.Copy(io.Discard, conn)
	return !errors.Is(err, os.ErrDeadlineExceeded)
}

const askerGone = "the asker has gone"

func (s *server) answer(ctx context.Context, q Request, gone func() bool) Reply {
	switch q.Op {
	case OpHeartbeat:
		// The Stop and verify beats are verify's to write: the runner judges a turn by them.
		if q.Event != "PostToolUse" && q.Event != "Notification" {
			return Reply{Error: fmt.Sprintf("a heartbeat of event %q is refused", q.Event)}
		}
		in := Input{Event: q.Event, SessionID: q.Session, ToolName: q.Tool, NotificationType: q.NotificationType, Message: q.Message}
		if gone() {
			return Reply{Error: askerGone}
		}
		if err := s.h.Heartbeat(in); err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{}
	case OpVerify:
		select {
		case s.verify <- struct{}{}:
			defer func() { <-s.verify }()
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			return Reply{Error: "the turn has ended, or the asker has gone"}
		}
		a := s.h.Verify(ctx, q.Session)
		return Reply{Block: a.Block, Reason: a.Reason, Notice: a.Notice}
	case OpReport:
		s.report.Lock()
		defer s.report.Unlock()
		if ctx.Err() != nil {
			return Reply{Error: "the turn has ended"}
		}
		if oneLine(q.Reason) == "" {
			return Reply{Error: "a report needs a reason"}
		}
		// Asked here, after the wait for the report before this one.
		if gone() {
			return Reply{Error: askerGone}
		}
		// Half a report would be a journaled reason and an item not moved, so from here
		// neither the turn's end nor the asker's cuts it. The handler sets its own limit.
		done, err := s.h.Report(context.WithoutCancel(ctx), q.Reason)
		reply := Reply{Report: &done}
		if err != nil {
			reply.Error = err.Error()
		}
		return reply
	}
	return Reply{Error: fmt.Sprintf("the runner does not take %q", q.Op)}
}

// Ask sends q to the runner's socket and returns its reply. A reply that holds an Error is
// returned with it as the error. A verify takes as long as the command does, so only ctx
// ends the wait.
func Ask(ctx context.Context, path string, q Request) (Reply, error) {
	// Cut what a lane's text can make long: the runner refuses a request that is too large.
	q.Message = clip(oneLine(q.Message), 200)
	q.Reason = clip(q.Reason, 1000)
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return Reply{}, fmt.Errorf("the lane's runner cannot be reached: %w", err)
	}
	defer conn.Close()
	unhook := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer unhook()
	if err := json.NewEncoder(conn).Encode(q); err != nil {
		return Reply{}, fmt.Errorf("the lane's runner cannot be asked: %w", err)
	}
	var r Reply
	if err := json.NewDecoder(io.LimitReader(conn, maxReply)).Decode(&r); err != nil {
		return Reply{}, fmt.Errorf("the lane's runner did not answer: %w", err)
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}
