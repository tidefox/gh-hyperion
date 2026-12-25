package main

import (
	"context"
	"fmt"
	"io"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// passedOver is why the foreman's claim would pass over each Ready item, for the snapshot: the
// claim's own judgement (lane.PassedOver) from the claim's own inputs. It leaves out what only
// a claim under way can tell: the quota and the claim lock another host may hold. What cannot
// be read is warned about and judged without.
func passedOver(ctx context.Context, e *laneEnv, items []board.Item, stderr io.Writer) map[string]lane.Skip {
	warn := func(format string, args ...any) {
		fmt.Fprintln(stderr, "status: warning:", oneLine(fmt.Sprintf(format, args...), 300))
	}
	local, err := openLaneRecords(e.jr, e.a.Project.Name)
	if err != nil {
		warn("the lane records cannot be read, so Ready items are judged without them: %v", err)
	}
	changed, warnings := lane.RunningChanges(ctx, items, local, e.a.Project.Base)
	for _, w := range warnings {
		warn("%s", w)
	}
	return lane.PassedOver(lane.PickInput{
		Items:                items,
		Local:                local,
		Changed:              changed,
		Gates:                e.a.Gates.Human,
		AllowAuthor:          heldAuthor(ctx, e, warn),
		RequireReadyContract: true,
	})
}

// heldAuthor is the claim's author check. The App's login takes a call to GitHub, so it is
// asked for only once an author is not trusted without it. When it cannot be told who is
// trusted, no item is said to wait on its author.
func heldAuthor(ctx context.Context, e *laneEnv, warn func(string, ...any)) func(board.Item) string {
	rem, err := claimRepo(ctx, lane.Repo{Dir: e.root}, e.a.Project.Base, "")
	if err != nil {
		warn("cannot tell which authors are trusted: %v", err)
		return nil
	}
	withoutApp := authorTrust(rem.Owner, "", e.a.Claim.TrustedAuthors)
	var withApp func(board.Item) string
	var failed bool
	return func(it board.Item) string {
		if withoutApp(it) == "" || failed {
			return ""
		}
		if withApp == nil {
			slug, err := claimAppSlug(ctx, rem.Owner, rem.Repo)
			if err != nil {
				failed = true
				warn("cannot tell which authors are trusted: %v", err)
				return ""
			}
			withApp = authorTrust(rem.Owner, slug, e.a.Claim.TrustedAuthors)
		}
		return withApp(it)
	}
}
