package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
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

func TestBothErrorFormats(t *testing.T) {
	secret := "orb_abcdef123456"
	full := Error{Status: 422, Code: "invalid_expression", Message: "bad [redacted]", RequestID: "req_3", Position: 4,
		Fields:      []FieldError{{Field: "name", Location: "body.name", Message: "taken [redacted]"}},
		Expressions: []ExprIssue{{Field: "when", Position: 4, Line: 1, Column: 5, Message: "unknown orb_[redacted]"}},
		CurrentETag: `"r9"`, RetryAfterSeconds: 30}
	fill := strings.NewReplacer("TOKEN", testToken, "SECRET", secret).Replace
	const expr = `"expressions":[{"field":"when","position":4,"line":1,"column":5,"message":"unknown SECRET"}]`
	const rest = `"position":4,"current_etag":"\"r9\"","retry_after_seconds":30,` + expr

	tests := []struct {
		name    string
		status  int
		headers map[string]string
		body    string
		want    Error
	}{
		{name: "envelope", status: 422, want: full,
			body: `{"error":{"code":"invalid_expression","message":"bad TOKEN","request_id":"req_3",
				"details":{"fields":[{"field":"name","location":"body.name","message":"taken TOKEN"}],` + rest + `}}}`},
		{name: "problem", status: 422, want: full,
			headers: map[string]string{"Content-Type": "application/problem+json", "X-Request-Id": "other", "Retry-After": "99"},
			body: `{"type":"about:blank","title":"Unprocessable Entity","status":422,"detail":"bad TOKEN",
				"code":"invalid_expression","request_id":"req_3","errors":[{"field":"body.name","message":"taken TOKEN"}],` + rest + `}`},
		{name: "problem with request id and delay in headers only", status: 429,
			headers: map[string]string{"X-Request-Id": "req_4", "Retry-After": "7"},
			body:    `{"title":"Too Many Requests","status":429,"code":"rate_limited"}`,
			want:    Error{Status: 429, Code: "rate_limited", Message: "Too Many Requests", RequestID: "req_4", RetryAfterSeconds: 7, Position: -1}},
		{name: "problem with RFC 9457 error entries", status: 422,
			body: `{"detail":"invalid","errors":[{"detail":"must be positive","pointer":"#/age"}]}`,
			want: Error{Status: 422, Message: "invalid", Position: -1, Fields: []FieldError{{Field: "age", Message: "must be positive"}}}},
		{name: "neither format", status: 502, body: `<html>bad gateway</html>`,
			want: Error{Status: 502, Message: "Bad Gateway", Position: -1}},
		{name: "unrelated JSON", status: 404, body: `{"ok":false}`,
			want: Error{Status: 404, Message: "Not Found", Position: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tt.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, fill(tt.body))
			})
			err := c.Do(context.Background(), http.MethodPost, "/views", nil, nil, 0)
			var e *Error
			if !errors.As(err, &e) || !reflect.DeepEqual(*e, tt.want) {
				t.Fatalf("got %#v\nwant %#v", err, tt.want)
			}
		})
	}
}

// errorFrom returns the Error of one response.
func errorFrom(t *testing.T, status int, headers map[string]string, body string) Error {
	t.Helper()
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
	err := c.Do(context.Background(), http.MethodPost, "/views", nil, nil, 0)
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("got %#v, want an *Error", err)
	}
	return *e
}

// bodyWith builds a complete error body in one of the two formats and sets
// one member of it: at the top level, or below a dotted path.
func bodyWith(t *testing.T, problem bool, path, value string) string {
	t.Helper()
	const common = `"position":4,"current_etag":"\"r9\"","retry_after_seconds":30,
		"expressions":[{"field":"when","position":4,"line":1,"column":5,"message":"unknown"}]`
	body := `{"error":{"code":"invalid_filter","message":"bad","request_id":"req_1",
		"details":{"fields":[{"field":"name","location":"body.name","message":"taken"}],` + common + `}}}`
	if problem {
		body = `{"title":"Invalid","status":422,"detail":"bad","code":"invalid_filter","request_id":"req_1",
			"errors":[{"field":"body.name","message":"taken"}],` + common + `}`
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if path != "" {
		m, names := doc, strings.Split(path, ".")
		for _, name := range names[:len(names)-1] {
			m = m[name].(map[string]any)
		}
		m[names[len(names)-1]] = json.RawMessage(value)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func fullError() Error {
	return Error{Status: 422, Code: "invalid_filter", Message: "bad", RequestID: "req_1", Position: 4,
		Fields:      []FieldError{{Field: "name", Location: "body.name", Message: "taken"}},
		Expressions: []ExprIssue{{Field: "when", Position: 4, Line: 1, Column: 5, Message: "unknown"}},
		CurrentETag: `"r9"`, RetryAfterSeconds: 30}
}

func TestErrorMembersOfTheWrongType(t *testing.T) {
	noFields := func(e *Error) { e.Fields = nil }
	noPosition := func(e *Error) { e.Position = -1 }
	noDelay := func(e *Error) { e.RetryAfterSeconds = 0 }
	noRequestID := func(e *Error) { e.RequestID = "" }
	noCode := func(e *Error) { e.Code = "" }
	noExpressions := func(e *Error) { e.Expressions = nil }
	noDetails := func(e *Error) {
		*e = Error{Status: e.Status, Code: e.Code, Message: e.Message, RequestID: e.RequestID, Position: -1}
	}

	// envelope and problem are the member's path in each format.
	tests := []struct {
		envelope, problem, value string
		lose                     func(*Error)
	}{
		{"error.details.fields", "errors", `"x"`, noFields},
		{"error.details.fields", "errors", `{"field":"name"}`, noFields},
		{"error.details.fields", "errors", `["x"]`, noFields},
		{"error.details.position", "position", `"4"`, noPosition},
		{"error.details.position", "position", `4.5`, noPosition},
		{"error.details.retry_after_seconds", "retry_after_seconds", `1.5`, noDelay},
		{"error.details.retry_after_seconds", "retry_after_seconds", `"30"`, noDelay},
		{"error.request_id", "request_id", `7`, noRequestID},
		{"error.code", "code", `7`, noCode},
		{"title", "title", `7`, nil},
		{"errors", "fields", `{}`, nil},
		{"error.details.expressions", "expressions", `{}`, noExpressions},
		{"error.details.fields", "errors", `{}`, noFields},
		{"error.details.error", "error", `"x"`, nil},
		{"error.details.current_etag", "current_etag", `9`, func(e *Error) { e.CurrentETag = "" }},
		{"error.details", "detail", `7`, nil},
	}
	for _, tt := range tests {
		for _, problem := range []bool{false, true} {
			name, path := "envelope", tt.envelope
			if problem {
				name, path = "problem", tt.problem
			}
			t.Run(name+" "+path+"="+tt.value, func(t *testing.T) {
				want := fullError()
				switch {
				case path == "error.details":
					noDetails(&want)
				case path == "detail":
					want.Message = "Invalid" // the title
				case tt.lose != nil:
					tt.lose(&want)
				}
				if got := errorFrom(t, 422, nil, bodyWith(t, problem, path, tt.value)); !reflect.DeepEqual(got, want) {
					t.Fatalf("got %#v\nwant %#v", got, want)
				}
			})
		}
	}

	t.Run("envelope message of the wrong type keeps the code", func(t *testing.T) {
		want := fullError()
		want.Message = "Unprocessable Entity"
		if got := errorFrom(t, 422, nil, bodyWith(t, false, "error.message", `7`)); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v\nwant %#v", got, want)
		}
	})
}

func TestEmptyFieldErrorsAreDropped(t *testing.T) {
	tests := []struct {
		entries string
		want    []FieldError
	}{
		{entries: `[{}]`},
		{entries: `[null]`},
		{entries: `[{"name":"age","reason":"bad"}]`},
		{entries: `[{},{"message":"too short"},null]`, want: []FieldError{{Message: "too short"}}},
		{entries: `[{"field":"age"},{}]`, want: []FieldError{{Field: "age"}}},
		{entries: `[{"location":"body.filter"}]`, want: []FieldError{{Location: "body.filter"}}},
		{entries: `[{},{"location":"body.filter"},null]`, want: []FieldError{{Location: "body.filter"}}},
	}
	for _, tt := range tests {
		for _, problem := range []bool{false, true} {
			name, path := "envelope", "error.details.fields"
			if problem {
				name, path = "problem", "errors"
			}
			t.Run(name+" "+tt.entries, func(t *testing.T) {
				want := fullError()
				want.Fields = tt.want
				got := errorFrom(t, 422, nil, bodyWith(t, problem, path, tt.entries))
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("got %#v\nwant %#v", got, want)
				}
				if tt.want == nil && !strings.HasPrefix(got.Error(), "bad (HTTP 422") {
					t.Fatalf("message not shown: %q", got.Error())
				}
			})
		}
	}
}

func TestRetryAfter(t *testing.T) {
	const envelope = `{"error":{"code":"rate_limited","message":"slow down","details":{"retry_after_seconds":BODY}}}`
	const problem = `{"detail":"slow down","code":"rate_limited","retry_after_seconds":BODY}`
	tests := []struct {
		header, body string
		// The envelope states the delay in its body only.
		wantEnvelope, wantProblem int
	}{
		{header: "7", body: "null", wantProblem: 7},
		{header: "-5", body: "null"},
		{header: "0", body: "null"},
		{header: "99999999999999999999", body: "null"},
		{header: "1.5", body: "null"},
		{header: "soon", body: "null"},
		{header: "-5", body: "-5"},
		{header: "7", body: "-5", wantProblem: 7},
		{header: "7", body: "30", wantEnvelope: 30, wantProblem: 30},
	}
	for _, tt := range tests {
		for name, f := range map[string]struct {
			body string
			want int
		}{"envelope": {envelope, tt.wantEnvelope}, "problem": {problem, tt.wantProblem}} {
			t.Run(name+" header "+tt.header+" body "+tt.body, func(t *testing.T) {
				got := errorFrom(t, 429, map[string]string{"Retry-After": tt.header}, strings.Replace(f.body, "BODY", tt.body, 1))
				if got.RetryAfterSeconds != f.want {
					t.Fatalf("RetryAfterSeconds = %d, want %d", got.RetryAfterSeconds, f.want)
				}
			})
		}
	}
}

func TestNonStandardStatus(t *testing.T) {
	for name, tt := range map[string]struct{ body, code string }{
		"HTML":                     {body: `<html>error</html>`},
		"empty":                    {},
		"envelope without message": {body: `{"error":{"code":"internal"}}`, code: "internal"},
		"problem without message":  {body: `{"code":"internal"}`, code: "internal"},
	} {
		t.Run(name, func(t *testing.T) {
			want := Error{Status: 520, Code: tt.code, Message: "unexpected response", Position: -1}
			if got := errorFrom(t, 520, nil, tt.body); !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v\nwant %#v", got, want)
			}
		})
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

// TestFieldErrorText covers a field error with and without a name or a
// message, in both error formats: the name is left out when there is none,
// and the general message stands in for a missing field message.
func TestFieldErrorText(t *testing.T) {
	const head = "bad (HTTP 422, invalid_filter, request req_1)"
	envelope := func(entries string) string {
		return `{"error":{"code":"invalid_filter","message":"bad","request_id":"req_1","details":{"fields":[` + entries + `]}}}`
	}
	problem := func(entries string) string {
		return `{"title":"Unprocessable Entity","status":422,"detail":"bad","code":"invalid_filter","request_id":"req_1","errors":[` + entries + `]}`
	}
	formats := []struct {
		name, key string
		body      func(string) string
	}{
		{"envelope", "message", envelope},
		{"problem", "detail", problem},
	}
	tests := []struct {
		name, want string
		entry      func(key string) string
	}{
		{"named", head + "\n  body.filter: unknown field",
			func(key string) string {
				return `{"field":"filter","location":"body.filter","` + key + `":"unknown field"}`
			}},
		{"named without message", head + "\n  body.filter: bad",
			func(string) string { return `{"field":"filter","location":"body.filter"}` }},
		{"without name", head + "\n  unknown field",
			func(key string) string { return `{"` + key + `":"unknown field"}` }},
	}
	for _, f := range formats {
		for _, tt := range tests {
			t.Run(f.name+" "+tt.name, func(t *testing.T) {
				e := errorFrom(t, 422, nil, f.body(tt.entry(f.key)))
				if got := e.Error(); got != tt.want {
					t.Fatalf("got %q\nwant %q", got, tt.want)
				}
			})
		}
	}
}
