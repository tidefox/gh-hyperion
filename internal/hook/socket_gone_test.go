package hook

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A verify queued behind another, whose asker goes, is never started; the one that waits
// after it, as the Stop hook does, runs and has its verdict recorded.
func TestSocketStartsNoVerifyForAnAskerThatHasGone(t *testing.T) {
	jr, rec, _ := lane(t)
	started, release := make(chan string, 3), make(chan struct{})
	path, stop, err := Serve(context.Background(), Handlers{
		Verify: func(ctx context.Context, session string) Answer {
			return Verify(ctx, jr, rec, session, func(context.Context, string, string, time.Duration) (string, int, bool) {
				started <- session
				<-release
				return "", 0, false
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	ask := func(session string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := Ask(context.Background(), path, Request{Op: OpVerify, Session: session})
			done <- err
		}()
		return done
	}
	first := ask("first")
	<-started

	// An asker that closes its side and reads on sees the runner give up on it, while the
	// first verify still runs.
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := json.NewEncoder(conn).Encode(Request{Op: OpVerify, Session: "gone"}); err != nil {
		t.Fatal(err)
	}
	conn.(*net.UnixConn).CloseWrite()
	var r Reply
	if err := json.NewDecoder(conn).Decode(&r); err != nil || r.Error == "" {
		t.Fatalf("reply to the asker that went = %+v, %v", r, err)
	}

	stopHook := ask("stop")
	close(release)
	for _, done := range []<-chan error{first, stopHook} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if s := <-started; s != "stop" || len(started) != 0 {
		t.Errorf("after the first, %q and %d more ran", s, len(started))
	}
	es, _ := jr.Read(rec.Project, rec.Item)
	if len(es) != 2 || es[1].Kind != lanerec.KindVerifyPassed {
		t.Errorf("journal = %+v", es)
	}
}

func TestSocketStopsAVerifyWhoseAskerGoes(t *testing.T) {
	jr, rec, _ := lane(t)
	started, ended := make(chan struct{}), make(chan struct{})
	path, stop, err := Serve(context.Background(), Handlers{
		Verify: func(ctx context.Context, session string) Answer {
			defer close(ended)
			return Verify(ctx, jr, rec, session, func(ctx context.Context, _, _ string, _ time.Duration) (string, int, bool) {
				close(started)
				<-ctx.Done()
				return "", -1, true
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	go Ask(ctx, path, Request{Op: OpVerify})
	<-started
	leave()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the verify runs on")
	}
	if es, _ := jr.Read(rec.Project, rec.Item); len(es) != 0 {
		t.Errorf("journal = %+v", es)
	}
}

// sendAndGo sends q and closes its side of the connection, reading on, so a test sees what
// the runner made of an asker that has gone.
func sendAndGo(t *testing.T, path string, q Request) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := json.NewEncoder(conn).Encode(q); err != nil {
		t.Fatal(err)
	}
	conn.(*net.UnixConn).CloseWrite()
	return conn
}

// A report queued behind another, or a heartbeat, whose asker goes is not carried out.
func TestSocketCarriesOutNoReportOrHeartbeatForAnAskerThatHasGone(t *testing.T) {
	started, release := make(chan string, 3), make(chan struct{})
	beats := make(chan Input, 1)
	path, stop, err := Serve(context.Background(), Handlers{
		Heartbeat: func(in Input) error { beats <- in; return nil },
		Report: func(_ context.Context, reason string) (Reported, error) {
			started <- reason
			<-release
			return Reported{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	first := make(chan error, 1)
	go func() {
		_, err := Ask(context.Background(), path, Request{Op: OpReport, Reason: "first"})
		first <- err
	}()
	<-started
	report := sendAndGo(t, path, Request{Op: OpReport, Reason: "stray"})
	beat := sendAndGo(t, path, Request{Op: OpHeartbeat, Event: "PostToolUse"})
	var r Reply
	if err := json.NewDecoder(beat).Decode(&r); err != nil || r.Error == "" {
		t.Errorf("reply to the heartbeat = %+v, %v", r, err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	r = Reply{}
	if err := json.NewDecoder(report).Decode(&r); err != nil || r.Error == "" {
		t.Errorf("reply to the report = %+v, %v", r, err)
	}
	if len(started) != 0 || len(beats) != 0 {
		t.Errorf("%d more reports and %d heartbeats were carried out", len(started), len(beats))
	}
}

// A report that has started outlasts both its asker and the turn.
func TestSocketFinishesAReportItHasStarted(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	cut := make(chan error, 1)
	path, stop, err := Serve(context.Background(), Handlers{
		Report: func(ctx context.Context, _ string) (Reported, error) {
			close(started)
			select {
			case <-ctx.Done():
			case <-release:
			}
			cut <- ctx.Err()
			return Reported{}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	conn := sendWhole(t, path, Request{Op: OpReport, Reason: "stuck"})
	<-started
	conn.Close()
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Error("stop did not wait for the report")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if err := <-cut; err != nil {
		t.Errorf("the report was cut: %v", err)
	}
	<-stopped
}

// sendWhole sends q and stays, as Ask does.
func sendWhole(t *testing.T, path string, q Request) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := json.NewEncoder(conn).Encode(q); err != nil {
		t.Fatal(err)
	}
	return conn
}

// The limit on sending a request does not end a verify whose asker waits for it.
func TestSocketKeepsAVerifyThatOutlastsTheRequestLimit(t *testing.T) {
	old := socketWait
	socketWait = 100 * time.Millisecond
	t.Cleanup(func() { socketWait = old }) // runs after stop
	path, stop, err := Serve(context.Background(), Handlers{
		Verify: func(ctx context.Context, _ string) Answer {
			select {
			case <-ctx.Done():
				return Answer{Notice: "dropped"}
			case <-time.After(5 * socketWait):
				return Answer{Block: true, Reason: "fix it"}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	r, err := Ask(context.Background(), path, Request{Op: OpVerify})
	if err != nil || !r.Block {
		t.Errorf("reply = %+v, %v", r, err)
	}
}
