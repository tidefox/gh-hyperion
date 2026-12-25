package hook

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

type served struct {
	beats    []Input
	verifies []string
	reports  []string
}

func serveFake(t *testing.T) (*served, string, func()) {
	t.Helper()
	s := &served{}
	path, stop, err := Serve(context.Background(), Handlers{
		Heartbeat: func(in Input) error { s.beats = append(s.beats, in); return nil },
		Verify: func(_ context.Context, session string) Answer {
			s.verifies = append(s.verifies, session)
			return Answer{Block: true, Reason: "fix it"}
		},
		Report: func(_ context.Context, reason string) (Reported, error) {
			s.reports = append(s.reports, reason)
			return Reported{Item: "PVTI_1", Moved: true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return s, path, stop
}

func TestSocketTakesAHeartbeatAReportAndRunVerify(t *testing.T) {
	s, path, stop := serveFake(t)
	ctx := context.Background()
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("socket = %v, %v", st, err)
	}
	if _, err := Ask(ctx, path, Request{Op: OpHeartbeat, Event: "PostToolUse", Tool: "Bash", Session: "s1"}); err != nil {
		t.Fatal(err)
	}
	r, err := Ask(ctx, path, Request{Op: OpVerify, Session: "s1"})
	if err != nil || !r.Block || r.Reason != "fix it" {
		t.Fatalf("verify = %+v, %v", r, err)
	}
	r, err = Ask(ctx, path, Request{Op: OpReport, Reason: "stuck"})
	if err != nil || r.Report == nil || !r.Report.Moved {
		t.Fatalf("report = %+v, %v", r, err)
	}
	if len(s.beats) != 1 || s.beats[0].ToolName != "Bash" || len(s.verifies) != 1 || len(s.reports) != 1 {
		t.Errorf("served %+v", s)
	}
	stop()
	stop()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the socket is left behind: %v", err)
	}
}

// Whatever else a lane writes to the socket is refused and nothing is called: a project, an
// item, a verdict, another op, or a beat that only verify may write.
func TestSocketRefusesEverythingElse(t *testing.T) {
	s, path, _ := serveFake(t)
	for _, body := range []string{
		`{"op":"verify","project":"acme-widgets"}`,
		`{"op":"verify","item":"PVTI_other"}`,
		`{"op":"verify","state":"pass"}`,
		`{"op":"verify","exit":0}`,
		`{"op":"report","reason":"x","verdict":"pass"}`,
		`{"op":"report","reason":"  "}`,
		`{"op":"append","reason":"x"}`,
		`{"op":"heartbeat","event":"Stop"}`,
		`{"op":"heartbeat","event":"verify_start"}`,
		`{"op":"heartbeat","event":"PostToolUse","failed":true}`,
		`{"op":"verify","session":"` + strings.Repeat("x", maxRequest) + `"}`,
		`not json`,
	} {
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		// The runner may stop reading a request that is too large.
		conn.Write([]byte(body))
		conn.(*net.UnixConn).CloseWrite()
		var r Reply
		if err := json.NewDecoder(conn).Decode(&r); err == nil && r.Error == "" {
			t.Errorf("%.80s: accepted: %+v", body, r)
		}
		conn.Close()
	}
	if len(s.beats)+len(s.verifies)+len(s.reports) != 0 {
		t.Errorf("served %+v", s)
	}
}

func TestSocketStopCancelsAVerifyAndWaitsForIt(t *testing.T) {
	jr, rec, _ := lane(t)
	started := make(chan struct{})
	path, stop, err := Serve(context.Background(), Handlers{
		Verify: func(ctx context.Context, session string) Answer {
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
	asked := make(chan Reply)
	go func() {
		r, _ := Ask(context.Background(), path, Request{Op: OpVerify})
		asked <- r
	}()
	<-started
	stop()
	if r := <-asked; r.Block {
		t.Errorf("reply = %+v", r)
	}
	// A verify that was cut off is no verdict and no try.
	if es, _ := jr.Read(rec.Project, rec.Item); len(es) != 0 {
		t.Errorf("journal = %+v", es)
	}
}

func TestAskWithNoRunnerFails(t *testing.T) {
	if _, err := Ask(context.Background(), t.TempDir()+"/none", Request{Op: OpVerify}); err == nil {
		t.Error("no error")
	}
}
