package labels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	defaultAPI     = "https://api.github.com"
	apiVersion     = "2026-03-10"
	maxLabelPages  = 10
	maxResponseLen = 4 << 20
)

// Store reads and mutates repository labels on GitHub.
type Store interface {
	ListLabels(ctx context.Context, owner, repo string) ([]Label, error)
	CreateLabel(ctx context.Context, owner, repo string, l Label) error
	UpdateLabel(ctx context.Context, owner, repo, currentName string, l Label) error
	DeleteLabel(ctx context.Context, owner, repo, name string) error
}

// RESTClient calls GitHub's repository labels REST API with a bearer token.
// Its String method never exposes the token.
type RESTClient struct {
	api    string
	token  string
	client *http.Client
}

// NewRESTClient returns a Store talking to apiBase (default https://api.github.com).
func NewRESTClient(apiBase, token string, client *http.Client) *RESTClient {
	if apiBase == "" {
		apiBase = defaultAPI
	}
	if client == nil {
		client = http.DefaultClient
	}
	return &RESTClient{
		api:    strings.TrimRight(apiBase, "/"),
		token:  token,
		client: client,
	}
}

func (c *RESTClient) String() string { return "labels.RESTClient{token: redacted}" }

// ListLabels lists every label in owner/repo across all pages (up to 1000).
func (c *RESTClient) ListLabels(ctx context.Context, owner, repo string) ([]Label, error) {
	var all []Label
	for page := 1; page <= maxLabelPages; page++ {
		path := fmt.Sprintf("/repos/%s/%s/labels?per_page=100&page=%d",
			url.PathEscape(owner), url.PathEscape(repo), page)
		var got []Label
		if err := c.do(ctx, http.MethodGet, path, nil, &got); err != nil {
			return nil, err
		}
		for i := range got {
			got[i].Color = strings.ToLower(strings.TrimPrefix(got[i].Color, "#"))
		}
		all = append(all, got...)
		if len(got) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s/%s has more than %d labels", owner, repo, maxLabelPages*100)
}

// CreateLabel creates one repository label.
func (c *RESTClient) CreateLabel(ctx context.Context, owner, repo string, l Label) error {
	path := fmt.Sprintf("/repos/%s/%s/labels", url.PathEscape(owner), url.PathEscape(repo))
	body := map[string]string{
		"name":        l.Name,
		"color":       strings.ToLower(strings.TrimPrefix(l.Color, "#")),
		"description": l.Description,
	}
	return c.do(ctx, http.MethodPost, path, body, nil)
}

// UpdateLabel updates or renames an existing repository label.
func (c *RESTClient) UpdateLabel(ctx context.Context, owner, repo, currentName string, l Label) error {
	path := fmt.Sprintf("/repos/%s/%s/labels/%s",
		url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(currentName))
	body := map[string]string{
		"color":       strings.ToLower(strings.TrimPrefix(l.Color, "#")),
		"description": l.Description,
	}
	if currentName != l.Name {
		body["new_name"] = l.Name
	}
	return c.do(ctx, http.MethodPatch, path, body, nil)
}

// DeleteLabel deletes a repository label (detaching it from every issue).
func (c *RESTClient) DeleteLabel(ctx context.Context, owner, repo, name string) error {
	path := fmt.Sprintf("/repos/%s/%s/labels/%s",
		url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(name))
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

func (c *RESTClient) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.api+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, strings.SplitN(path, "?", 2)[0], err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseLen))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %s: %s", method, strings.SplitN(path, "?", 2)[0], resp.Status, apiError(data))
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

func apiError(data []byte) string {
	var e struct {
		Message string `json:"message"`
		Errors  []struct {
			Field   string `json:"field"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(data, &e)
	msg := e.Message
	for _, d := range e.Errors {
		switch {
		case d.Message != "":
			msg += "; " + d.Message
		case d.Field != "":
			msg += "; " + d.Field + " " + d.Code
		}
	}
	return msg
}
