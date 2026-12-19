package ghapp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateRefMapsAnExistingNameToErrRefExists(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if r.Method != http.MethodPost || r.URL.Path != "/repos/acme/widgets/git/refs" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		io.WriteString(w, `{"message":"Reference already exists"}`)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "tok", nil)
	err := c.CreateRef(context.Background(), "acme", "widgets", "refs/hyperion/claims/PVTI_a", "abc")
	if !errors.Is(err, ErrRefExists) {
		t.Fatalf("err = %v, want ErrRefExists", err)
	}
	if !strings.Contains(gotBody, `"ref":"refs/hyperion/claims/PVTI_a"`) || !strings.Contains(gotBody, `"sha":"abc"`) {
		t.Errorf("body = %s", gotBody)
	}
}

func TestCreateRefOtherFailuresAreNotAHeldLock(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusUnprocessableEntity, `{"message":"Object does not exist"}`},
		{http.StatusForbidden, `{"message":"Resource not accessible by integration"}`},
		{http.StatusInternalServerError, `{"message":"boom"}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		}))
		err := NewClient(srv.URL, "tok", nil).CreateRef(context.Background(), "acme", "widgets", "refs/hyperion/claims/x", "abc")
		srv.Close()
		if err == nil || errors.Is(err, ErrRefExists) {
			t.Errorf("status %d: err = %v, want a plain failure", tc.status, err)
		}
		var se *StatusError
		if !errors.As(err, &se) || se.Code != tc.status {
			t.Errorf("status %d: err = %v, want a StatusError", tc.status, err)
		}
	}
}

func TestGetAndDeleteRefSpellTheRefWithoutRefsAndMapMissing(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.Method {
		case http.MethodGet:
			io.WriteString(w, `{"ref":"refs/hyperion/claims/x","object":{"sha":"t1","type":"tag"}}`)
		default:
			w.WriteHeader(http.StatusUnprocessableEntity)
			io.WriteString(w, `{"message":"Reference does not exist"}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "tok", nil)
	r, err := c.GetRef(context.Background(), "acme", "widgets", "refs/hyperion/claims/x")
	if err != nil || r.Object.SHA != "t1" || r.Object.Type != "tag" {
		t.Fatalf("GetRef = %+v, %v", r, err)
	}
	if err := c.DeleteRef(context.Background(), "acme", "widgets", "refs/hyperion/claims/x"); !errors.Is(err, ErrRefNotFound) {
		t.Fatalf("DeleteRef = %v, want ErrRefNotFound", err)
	}
	want := []string{"GET /repos/acme/widgets/git/ref/hyperion/claims/x", "DELETE /repos/acme/widgets/git/refs/hyperion/claims/x"}
	if strings.Join(paths, "|") != strings.Join(want, "|") {
		t.Errorf("paths = %v, want %v", paths, want)
	}
}

func TestMissingRefAndTagAreErrRefNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"message":"Not Found"}`)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "tok", nil)
	if _, err := c.GetRef(context.Background(), "a", "b", "refs/hyperion/claims/x"); !errors.Is(err, ErrRefNotFound) {
		t.Errorf("GetRef = %v", err)
	}
	if err := c.DeleteRef(context.Background(), "a", "b", "refs/hyperion/claims/x"); !errors.Is(err, ErrRefNotFound) {
		t.Errorf("DeleteRef = %v", err)
	}
	if _, err := c.GetTag(context.Background(), "a", "b", "deadbeef"); !errors.Is(err, ErrRefNotFound) {
		t.Errorf("GetTag = %v", err)
	}
	if got, err := c.MatchingRefs(context.Background(), "a", "b", "hyperion/claims/"); err != nil || len(got) != 0 {
		t.Errorf("MatchingRefs = %v, %v", got, err)
	}
}

func TestCreateTagAndMatchingRefsRoundTrip(t *testing.T) {
	var gotTag string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widgets/git/tags":
			b, _ := io.ReadAll(r.Body)
			gotTag = string(b)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"sha":"t1","tag":"claim","message":"m"}`)
		case r.URL.Path == "/repos/acme/widgets/git/matching-refs/hyperion/claims/":
			io.WriteString(w, `[{"ref":"refs/hyperion/claims/a","object":{"sha":"t1","type":"tag"}}]`)
		case r.URL.Path == "/repos/acme/widgets/git/tags/t1":
			io.WriteString(w, `{"sha":"t1","tag":"claim","message":"hello"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "tok", nil)
	tag, err := c.CreateTag(context.Background(), "acme", "widgets", "claim", "m", "c0ffee")
	if err != nil || tag.SHA != "t1" {
		t.Fatalf("CreateTag = %+v, %v", tag, err)
	}
	for _, want := range []string{`"object":"c0ffee"`, `"type":"commit"`, `"message":"m"`} {
		if !strings.Contains(gotTag, want) {
			t.Errorf("tag body lacks %s: %s", want, gotTag)
		}
	}
	refs, err := c.MatchingRefs(context.Background(), "acme", "widgets", "hyperion/claims/")
	if err != nil || len(refs) != 1 || refs[0].Ref != "refs/hyperion/claims/a" {
		t.Fatalf("MatchingRefs = %+v, %v", refs, err)
	}
	if got, err := c.GetTag(context.Background(), "acme", "widgets", "t1"); err != nil || got.Message != "hello" {
		t.Errorf("GetTag = %+v, %v", got, err)
	}
}
