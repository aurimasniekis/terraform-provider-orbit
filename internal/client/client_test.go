package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const testToken = "orb_abcdefgh_s3cr3tvalue"

func newTestClient(t *testing.T, h http.HandlerFunc, opts ...func(*Options)) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	o := Options{URL: srv.URL, Token: testToken, UserAgent: "terraform-provider-orbit/test"}
	for _, f := range opts {
		f(&o)
	}
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewValidatesURL(t *testing.T) {
	tests := []struct {
		name, url, token string
		wantErr          string
	}{
		{name: "relative", url: "orbit.local", token: "t", wantErr: "absolute"},
		{name: "scheme", url: "ftp://orbit.local", token: "t", wantErr: "http or https"},
		{name: "path", url: "https://orbit.local/api/v1", token: "t", wantErr: "without a path"},
		{name: "credentials", url: "https://u:p@orbit.local", token: "t", wantErr: "without a path or credentials"},
		{name: "no token", url: "https://orbit.local", wantErr: "token is required"},
		{name: "ok", url: "https://orbit.local/", token: "t"},
		{name: "missing CA file", url: "https://orbit.local", token: "t", wantErr: "read ca_cert_file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := Options{URL: tt.url, Token: tt.token}
			if tt.name == "missing CA file" {
				o.CACertFile = t.TempDir() + "/none.pem"
			}
			_, err := New(o)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("want %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestDoSendsHeadersAndDecodesErrors(t *testing.T) {
	var got http.Header
	var gotPath string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		got, gotPath = r.Header.Clone(), r.URL.Path
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"name":"x"`) {
			t.Errorf("body %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"code":"validation_failed","message":"Invalid input","request_id":"req_1",
			"details":{"fields":[{"field":"name","location":"body.name","message":"already taken"}]}}}`)
	})
	err := c.Call(context.Background(), OpUpdateLabelKey, map[string]string{"name": "x"}, nil, 7, "urgency")
	if got.Get("Authorization") != "Bearer "+testToken || got.Get("If-Match") != `"r7"` || gotPath != "/api/v1/label-keys/urgency" {
		t.Fatalf("auth=%q if-match=%q path=%q", got.Get("Authorization"), got.Get("If-Match"), gotPath)
	}
	if ua := got.Get("User-Agent"); ua != "terraform-provider-orbit/test" {
		t.Fatalf("user agent %q", ua)
	}
	var e *Error
	if !errors.As(err, &e) || e.Status != 422 || e.Code != "validation_failed" || e.RequestID != "req_1" || len(e.Fields) != 1 || e.Position != -1 {
		t.Fatalf("error %#v", err)
	}
	if msg := err.Error(); strings.Contains(msg, testToken) || !strings.Contains(msg, "body.name: already taken") {
		t.Fatalf("message %q", msg)
	}
}

func TestFilterErrorPosition(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"code":"invalid_filter","message":"filter: unknown field nope","request_id":"req_2",
			"details":{"fields":[{"field":"filter","message":"unknown field nope"}],"position":4}}}`)
	})
	err := c.Call(context.Background(), OpCreateView, map[string]string{"filter": "a && nope"}, nil, 0)
	var e *Error
	if !errors.As(err, &e) || e.Code != "invalid_filter" || e.Position != 4 || !strings.Contains(e.Error(), "at position 4") {
		t.Fatalf("%#v", err)
	}
}

func TestOnlyGETIsRetried(t *testing.T) {
	tests := []struct {
		method string
		want   int32
	}{
		{method: http.MethodGet, want: 4},
		{method: http.MethodPost, want: 1},
		{method: http.MethodPut, want: 1},
		{method: http.MethodPatch, want: 1},
		{method: http.MethodDelete, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			var calls atomic.Int32
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			})
			if err := c.Do(context.Background(), tt.method, "/views", nil, nil, 0); Status(err) != http.StatusServiceUnavailable {
				t.Fatalf("err %v", err)
			}
			if got := calls.Load(); got != tt.want {
				t.Fatalf("calls %d, want %d", got, tt.want)
			}
		})
	}
}

func TestStatusHelpers(t *testing.T) {
	for status, check := range map[int]func(error) bool{404: IsNotFound, 409: IsConflict, 412: IsPreconditionFailed} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		err := c.Call(context.Background(), OpDeleteView, nil, nil, 1, "viw_1")
		if !check(err) {
			t.Errorf("%d: %v", status, err)
		}
	}
	if Status(errors.New("plain")) != 0 {
		t.Fatal("plain error has a status")
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
	}))
	t.Cleanup(other.Close)
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	})
	err := c.Do(context.Background(), http.MethodPost, "/views", nil, nil, 0)
	if Status(err) != http.StatusFound || leaked.Load() {
		t.Fatalf("redirect followed: err=%v leaked=%v", err, leaked.Load())
	}
}

func TestListPagedFollowsCursorUpToMax(t *testing.T) {
	var limits []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		limits = append(limits, r.URL.Query().Get("limit"))
		if r.URL.Query().Get("filter") != `status != "done"` {
			t.Errorf("filter %q", r.URL.Query().Get("filter"))
		}
		switch r.URL.Query().Get("cursor") {
		case "":
			_, _ = io.WriteString(w, `{"items":[{"id":"itm_1"},{"id":"itm_2"}],"next_cursor":"c2"}`)
		case "c2":
			_, _ = io.WriteString(w, `{"items":[{"id":"itm_3"}],"next_cursor":"c3"}`)
		default:
			t.Error("fetched past max")
		}
	})
	got, err := ListPaged[Item](context.Background(), c, OpListItems, url.Values{"filter": {`status != "done"`}}, 3)
	if err != nil || len(got) != 3 || got[2].ID != "itm_3" {
		t.Fatalf("%v %v", got, err)
	}
	if strings.Join(limits, ",") != "3,1" {
		t.Fatalf("limits %v", limits)
	}
}

func TestOperationURLEscapesArguments(t *testing.T) {
	if got := OpGetPerson.URL(nil, "@home bot/x"); got != "/people/@home%20bot%2Fx" {
		t.Fatal(got)
	}
	if got := OpListPeople.URL(url.Values{"kind": {"webhook"}}); got != "/people?kind=webhook" {
		t.Fatal(got)
	}
}

// TestSecretsNeverLeak checks that the debug log carries no token, header
// value, query value or body, and that server messages echoing a token or a
// signing secret are redacted.
func TestSecretsNeverLeak(t *testing.T) {
	var mu sync.Mutex
	var logged []string
	logf := func(_ context.Context, msg string, fields map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprint(msg, fields))
	}
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"bad","message":"token `+testToken+` and whsec_abcDEF123 and orb_zzzz_other rejected"}}`)
	}, func(o *Options) { o.Log = logf })
	err := c.Do(context.Background(), http.MethodPost, "/people?prefix=secret-query-value", map[string]string{"headers": "body-secret"}, nil, 0)
	if err == nil {
		t.Fatal("no error")
	}
	for _, s := range append([]string{err.Error()}, logged...) {
		for _, bad := range []string{testToken, "whsec_abc", "orb_zzzz", "secret-query-value", "body-secret"} {
			if strings.Contains(s, bad) {
				t.Errorf("%q leaked in %q", bad, s)
			}
		}
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "Authorization") || !strings.Contains(logged[0], "query_params:prefix") {
		t.Fatalf("log %v", logged)
	}
}

func TestTransportErrorDoesNotLeakQuery(t *testing.T) {
	c, err := New(Options{URL: "http://127.0.0.1:1", Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = c.Do(ctx, http.MethodPost, "/items?filter=private-text", nil, nil, 0)
	if err == nil || strings.Contains(err.Error(), "private-text") || strings.Contains(err.Error(), testToken) {
		t.Fatalf("%v", err)
	}
}
