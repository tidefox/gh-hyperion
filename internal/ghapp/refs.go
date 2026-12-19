package ghapp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

var (
	// ErrRefExists is GitHub refusing to create a reference that is already there (HTTP 422).
	// It is how a claim lock tells a second creator that someone else holds it.
	ErrRefExists = errors.New("reference already exists")
	// ErrRefNotFound is a reference, or a tag object, that is not there.
	ErrRefNotFound = errors.New("reference not found")
)

// Ref is a Git reference and the object it points at.
type Ref struct {
	Ref    string `json:"ref"` // "refs/hyperion/claims/PVTI_x"
	Object struct {
		SHA  string `json:"sha"`
		Type string `json:"type"` // "tag" for an annotated tag object, "commit"
	} `json:"object"`
}

// refPath is a full reference name ("refs/hyperion/claims/x") as the REST paths spell it
// after their own prefix: without "refs/", each segment escaped.
func refPath(ref string) string {
	segs := strings.Split(strings.TrimPrefix(ref, "refs/"), "/")
	for i, s := range segs {
		segs[i] = esc(s)
	}
	return strings.Join(segs, "/")
}

// CreateRef creates the full reference name ref (it must start with "refs/") at sha. It
// returns ErrRefExists when the name is taken: GitHub creates a name once, so of two
// concurrent creators exactly one succeeds. Any other failure is returned as it came.
func (c *Client) CreateRef(ctx context.Context, owner, repo, ref, sha string) error {
	err := c.do(ctx, http.MethodPost, "/repos/"+esc(owner)+"/"+esc(repo)+"/git/refs", map[string]string{"ref": ref, "sha": sha}, nil)
	var se *StatusError
	if errors.As(err, &se) && se.Code == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(se.Message), "already exists") {
		return ErrRefExists
	}
	return err
}

// GetRef reads the full reference name ref, or returns ErrRefNotFound.
func (c *Client) GetRef(ctx context.Context, owner, repo, ref string) (Ref, error) {
	var r Ref
	err := c.do(ctx, http.MethodGet, "/repos/"+esc(owner)+"/"+esc(repo)+"/git/ref/"+refPath(ref), nil, &r)
	if isNotFound(err) {
		return Ref{}, ErrRefNotFound
	}
	return r, err
}

// DeleteRef deletes the full reference name ref. A reference that is not there is
// ErrRefNotFound (GitHub says 404, or 422 "Reference does not exist"), which a caller that
// wants it gone may take as done.
func (c *Client) DeleteRef(ctx context.Context, owner, repo, ref string) error {
	err := c.do(ctx, http.MethodDelete, "/repos/"+esc(owner)+"/"+esc(repo)+"/git/refs/"+refPath(ref), nil, nil)
	var se *StatusError
	if errors.As(err, &se) && se.Code == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(se.Message), "does not exist") {
		return ErrRefNotFound
	}
	if isNotFound(err) {
		return ErrRefNotFound
	}
	return err
}

// MatchingRefs lists the references whose full name starts with prefix, given without
// "refs/" ("hyperion/claims/"). It reads one page of up to 100; none is an empty list.
func (c *Client) MatchingRefs(ctx context.Context, owner, repo, prefix string) ([]Ref, error) {
	var out []Ref
	err := c.do(ctx, http.MethodGet, "/repos/"+esc(owner)+"/"+esc(repo)+"/git/matching-refs/"+refPath("refs/"+prefix)+"?per_page=100", nil, &out)
	if isNotFound(err) {
		return nil, nil
	}
	return out, err
}

// Tag is an annotated tag object.
type Tag struct {
	SHA     string `json:"sha"`
	Tag     string `json:"tag"`
	Message string `json:"message"`
}

// CreateTag writes an annotated tag object named tag, with message, pointing at the commit
// objectSHA. It makes no reference: pair it with CreateRef.
func (c *Client) CreateTag(ctx context.Context, owner, repo, tag, message, objectSHA string) (Tag, error) {
	var t Tag
	err := c.do(ctx, http.MethodPost, "/repos/"+esc(owner)+"/"+esc(repo)+"/git/tags", map[string]string{
		"tag": tag, "message": message, "object": objectSHA, "type": "commit",
	}, &t)
	return t, err
}

// GetTag reads the annotated tag object sha, or returns ErrRefNotFound.
func (c *Client) GetTag(ctx context.Context, owner, repo, sha string) (Tag, error) {
	var t Tag
	err := c.do(ctx, http.MethodGet, "/repos/"+esc(owner)+"/"+esc(repo)+"/git/tags/"+url.PathEscape(sha), nil, &t)
	if isNotFound(err) {
		return Tag{}, ErrRefNotFound
	}
	return t, err
}

func isNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == http.StatusNotFound
}
