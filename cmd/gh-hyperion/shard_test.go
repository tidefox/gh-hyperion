package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// This package's tests change the environment, the working directory and package variables, so
// they cannot use t.Parallel. A run of the whole package is instead split over a few processes
// of the test binary, each running its own share of the tests one at a time.

const maxShards = 4

// shardableFlags are the test flags that mean the same when each shard gets them. Any other
// flag (-run, -list, -bench, a profile, coverage) keeps the run in this one process.
var shardableFlags = map[string]bool{
	"test.count": true, "test.cpu": true, "test.failfast": true, "test.paniconexit0": true,
	"test.parallel": true, "test.short": true, "test.shuffle": true, "test.testlogfile": true,
	"test.timeout": true, "test.v": true,
}

// runSharded runs the package's tests in shards and returns the exit code. It returns false
// when the caller should run them itself.
func runSharded() (code int, ran bool) {
	flag.Parse()
	n := min(runtime.NumCPU(), maxShards)
	whole := n > 1
	flag.Visit(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "test.") && !shardableFlags[f.Name] {
			whole = false
		}
	})
	if !whole {
		return 0, false
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1, true
	}
	list, err := exec.Command(exe, "-test.list=.").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "listing the tests:", err)
		return 1, true
	}
	// The shards would overwrite one another's test log. With none written, go test does
	// not cache the result.
	args := slices.DeleteFunc(slices.Clone(os.Args[1:]), func(a string) bool {
		return strings.HasPrefix(a, "-test.testlogfile")
	})
	return runShards(exe, args, strings.Fields(string(list)), n, os.Stdout), true
}

// splitTests deals the names out to at most n shards, so that neighbours, which tend to cost
// alike, land in different ones.
func splitTests(names []string, n int) [][]string {
	shards := make([][]string, min(n, len(names)))
	for i, name := range names {
		shards[i%len(shards)] = append(shards[i%len(shards)], name)
	}
	return shards
}

// runShards runs exe once per shard, all at once, and writes each shard's output whole, so
// that lines of different tests never mix.
func runShards(exe string, args, names []string, n int, out io.Writer) int {
	shards := splitTests(names, n)
	if len(shards) == 0 {
		fmt.Fprintln(out, "no tests listed\nFAIL")
		return 1
	}
	outputs := make([]bytes.Buffer, len(shards))
	errs := make([]error, len(shards))
	var wg sync.WaitGroup
	for i, shard := range shards {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// The last -test.run wins, and args has none anyway.
			cmd := exec.Command(exe, append(slices.Clone(args), "-test.run=^("+strings.Join(shard, "|")+")$")...)
			cmd.Stdout, cmd.Stderr = &outputs[i], &outputs[i]
			cmd.WaitDelay = 10 * time.Second // a process a test left behind holds the pipe
			errs[i] = cmd.Run()
		}()
	}
	wg.Wait()
	code := 0
	for i := range shards {
		io.WriteString(out, strings.TrimSuffix(outputs[i].String(), "PASS\n"))
		if errs[i] != nil {
			fmt.Fprintf(out, "shard %d of %d: %v\n", i+1, len(shards), errs[i])
			code = 1
		}
	}
	if code == 0 {
		fmt.Fprintln(out, "PASS")
	} else {
		fmt.Fprintln(out, "FAIL")
	}
	return code
}

func TestShardsRunEveryTestOnce(t *testing.T) {
	names := []string{"TestA", "TestB", "TestC", "TestD", "TestE", "TestF", "TestG"}
	for _, n := range []int{1, 3, 4, 20} {
		got := slices.Concat(splitTests(names, n)...)
		slices.Sort(got)
		if !slices.Equal(got, names) {
			t.Errorf("%d shards run %v, want each of %v once", n, got, names)
		}
	}
}

func TestOneFailingShardFailsTheRun(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "fake.test")
	script := "#!/bin/sh\ncase \"$*\" in *TestB*) echo '--- FAIL: TestB'; exit 1;; esac\necho PASS\n"
	if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code := runShards(exe, nil, []string{"TestA", "TestB", "TestC"}, 3, &out)
	if code != 1 || !strings.Contains(out.String(), "--- FAIL: TestB") || !strings.HasSuffix(out.String(), "FAIL\n") || strings.Contains(out.String(), "PASS") {
		t.Errorf("code %d, output:\n%s", code, &out)
	}
}
