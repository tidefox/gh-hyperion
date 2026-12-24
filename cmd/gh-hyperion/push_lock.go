package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// A lane's push lock is held by hyp push for as long as it runs, commands.pre_pr included, and
// by hyp rebase, commands.verify included. It is what tells hyp tick one of them is running,
// also one started by a foreman that has since been restarted, or by a person.
const pushLockExt = ".push.lock"

// pushLockWait is how long a push tries for the lock before it takes it that another push
// holds it: hyp tick takes it for an instant to look.
const (
	pushLockWait = 2 * time.Second
	pushLockPoll = 50 * time.Millisecond
)

// lockLanePush takes the push lock of the lane dir is the worktree of, and returns what
// releases it. Outside a lane there is nothing to hold.
func lockLanePush(dir string) (func(), error) {
	project, item := laneRecord(dir)
	if item == "" {
		return func() {}, nil
	}
	jr, err := journal.New("")
	if err != nil {
		return nil, err
	}
	path, err := jr.File(project, item, pushLockExt)
	if err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(pushLockWait); ; time.Sleep(pushLockPoll) {
		release, ok, err := lane.TryLock(path)
		if err != nil {
			return nil, fmt.Errorf("the lane's push lock: %w", err)
		}
		if ok {
			return release, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("another push of this lane is running, or a rebase (lock " + path + "): nothing was pushed")
		}
	}
}

// lanePushRunning says whether a hyp push of the lane holds its push lock.
func lanePushRunning(jr *journal.Journal, project, item string) (bool, error) {
	path, err := jr.File(project, item, pushLockExt)
	if err != nil {
		return false, err
	}
	release, ok, err := lane.TryLock(path)
	if err != nil {
		return false, fmt.Errorf("the lane's push lock: %w", err)
	}
	if !ok {
		return true, nil
	}
	release()
	return false, nil
}
