// Package client is a small HTTP client for the Orbit API (/api/v1). It
// never logs request or response bodies or header values, and errors carry
// only what the server's error body says (code, message, request id, field
// locations, filter positions, the current ETag and the retry delay), never
// submitted values.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Options configure a Client.
type Options struct {
	// URL is the server origin, e.g. https://orbit.example.com.
	URL                string
	Token              string
	CACertFile         string
	InsecureSkipVerify bool
	// Timeout bounds each request (default 30s).
	Timeout time.Duration
	// UserAgent identifies the provider version.
	UserAgent string
	// Log, when set, receives one debug line per request. Fields never
	// contain the token, header values, query values or bodies.
	Log func(ctx context.Context, msg string, fields map[string]any)
}

// Client calls the Orbit API.
type Client struct {
	base  *url.URL
	token string
	hc    *http.Client
	ua    string
	log   func(ctx context.Context, msg string, fields map[string]any)
}

// New validates options and builds a Client.
func New(o Options) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(o.URL, "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, errors.New("url must be an absolute http(s) URL such as https://orbit.example.com")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("url scheme must be http or https")
	}
	if u.Path != "" || u.RawQuery != "" || u.User != nil {
		return nil, errors.New("url must be the server origin without a path or credentials (the provider adds /api/v1)")
	}
	if o.Token == "" {
		return nil, errors.New("an API token is required")
	}
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: o.InsecureSkipVerify} //nolint:gosec // explicit operator opt-in
	if o.CACertFile != "" {
		pem, err := os.ReadFile(o.CACertFile)
		if err != nil {
			return nil, fmt.Errorf("read ca_cert_file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("ca_cert_file contains no PEM certificates")
		}
		tlsCfg.RootCAs = pool
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tlsCfg
	tr.Proxy = http.ProxyFromEnvironment
	ua := o.UserAgent
	if ua == "" {
		ua = "terraform-provider-orbit"
	}
	return &Client{base: u, token: o.Token, ua: ua, log: o.Log, hc: &http.Client{Timeout: o.Timeout, Transport: tr,
		// Never follow redirects: the token must only reach the configured origin.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// FieldError is one validation problem reported by the server.
type FieldError struct {
	Field    string `json:"field"`
	Location string `json:"location"`
	Message  string `json:"message"`
}

// Error is a non-2xx API response.
type Error struct {
	Status    int
	Code      string
	Message   string
	RequestID string
	Fields    []FieldError
	// Position is the UTF-16 offset of a filter or expression error (codes
	// invalid_filter, invalid_expression), or -1.
	Position int
	// Expressions lists Pulse rule expressions that do not compile (code
	// invalid_expression).
	Expressions []ExprIssue
	// CurrentETag is the object's ETag after a stale If-Match (412), or "".
	CurrentETag string
	// RetryAfterSeconds is how long to wait before trying again (429), or 0.
	RetryAfterSeconds int
}

func (e *Error) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (HTTP %d", e.Message, e.Status)
	if e.Code != "" {
		fmt.Fprintf(&b, ", %s", e.Code)
	}
	if e.Position >= 0 {
		fmt.Fprintf(&b, ", at position %d", e.Position)
	}
	if e.RequestID != "" {
		fmt.Fprintf(&b, ", request %s", e.RequestID)
	}
	b.WriteString(")")
	for _, f := range e.Fields {
		msg := f.Message
		if msg == "" {
			msg = e.Message
		}
		loc := f.Location
		if loc == "" {
			loc = f.Field
		}
		if loc == "" {
			fmt.Fprintf(&b, "\n  %s", msg)
			continue
		}
		fmt.Fprintf(&b, "\n  %s: %s", loc, msg)
	}
	return b.String()
}

// IsNotFound reports a 404.
func IsNotFound(err error) bool { return Status(err) == http.StatusNotFound }

// IsConflict reports a 409 (for example deleting a built-in view).
func IsConflict(err error) bool { return Status(err) == http.StatusConflict }

// IsPreconditionFailed reports a 412 (stale If-Match).
func IsPreconditionFailed(err error) bool { return Status(err) == http.StatusPreconditionFailed }

// Status returns the HTTP status of an API error, or 0.
func Status(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// errorBody covers both error formats Orbit answers with: its own envelope
// {"error":{"code","message","request_id","details":{...}}} and an RFC 9457
// problem document (application/problem+json), where the envelope's message
// is "detail", its field problems are "errors" and the other details are
// top-level extension members.
type errorBody struct {
	Error struct {
		Code, Message, RequestID string
		Details                  errorDetails
	}

	Title, Detail, Code, RequestID string
	Errors                         []problemError
	errorDetails
}

type problemError struct {
	FieldError
	// Detail and Pointer are the member names of RFC 9457's example.
	Detail  string `json:"detail"`
	Pointer string `json:"pointer"`
}

type errorDetails struct {
	Fields            []FieldError
	Position          *int
	Expressions       []ExprIssue
	CurrentETag       string
	RetryAfterSeconds int
}

type members map[string]json.RawMessage

// member returns the named member as a T, or the zero T when it is absent or
// of another type, so that one unexpected member never hides the others.
func member[T any](m members, name string) T {
	var v, zero T
	if json.Unmarshal(m[name], &v) != nil {
		return zero
	}
	return v
}

func decodeDetails(m members) errorDetails {
	return errorDetails{
		Fields:            member[[]FieldError](m, "fields"),
		Position:          member[*int](m, "position"),
		Expressions:       member[[]ExprIssue](m, "expressions"),
		CurrentETag:       member[string](m, "current_etag"),
		RetryAfterSeconds: member[int](m, "retry_after_seconds"),
	}
}

// decodeErrorBody reads each member on its own. A body that is not a JSON
// object yields the zero errorBody.
func decodeErrorBody(data []byte) errorBody {
	var b errorBody
	var top members
	if json.Unmarshal(data, &top) != nil {
		return b
	}
	env := member[members](top, "error")
	b.Error.Code = member[string](env, "code")
	b.Error.Message = member[string](env, "message")
	b.Error.RequestID = member[string](env, "request_id")
	b.Error.Details = decodeDetails(member[members](env, "details"))
	b.Title = member[string](top, "title")
	b.Detail = member[string](top, "detail")
	b.Code = member[string](top, "code")
	b.RequestID = member[string](top, "request_id")
	b.Errors = member[[]problemError](top, "errors")
	b.errorDetails = decodeDetails(top)
	return b
}

// problemFields converts the "errors" member of a problem document. A field
// named by its location ("body.name") is split into the envelope's field
// ("name") and location.
func (b *errorBody) problemFields() []FieldError {
	var out []FieldError
	for _, p := range b.Errors {
		f := p.FieldError
		if f.Field == "" {
			f.Field = strings.TrimPrefix(p.Pointer, "#/")
		}
		if f.Message == "" {
			f.Message = p.Detail
		}
		for _, prefix := range []string{"body.", "query.", "path.", "header."} {
			if name, ok := strings.CutPrefix(f.Field, prefix); ok && f.Location == "" {
				f.Field, f.Location = name, f.Field
			}
		}
		out = append(out, f)
	}
	return out
}

// apiError builds the Error of a non-2xx response from either error format.
// Without a message in either format it is the HTTP status text.
func (c *Client) apiError(status int, header http.Header, data []byte) *Error {
	e := &Error{Status: status, Message: http.StatusText(status), Position: -1}
	if e.Message == "" {
		e.Message = "unexpected response"
	}
	b := decodeErrorBody(data)
	envelope := func() errorDetails {
		e.Code, e.RequestID = b.Error.Code, b.Error.RequestID
		if b.Error.Message != "" {
			e.Message = b.Error.Message
		}
		return b.Error.Details
	}
	var d errorDetails
	switch {
	case b.Error.Message != "":
		d = envelope()
	case b.Code != "" || b.Detail != "" || b.Title != "":
		e.Code, e.RequestID, d = b.Code, b.RequestID, b.errorDetails
		d.Fields = b.problemFields()
		if b.Detail != "" {
			e.Message = b.Detail
		} else if b.Title != "" {
			e.Message = b.Title
		}
		// A problem document need not repeat what the headers say.
		if e.RequestID == "" {
			e.RequestID = header.Get("X-Request-Id")
		}
		if d.RetryAfterSeconds <= 0 {
			if n, err := strconv.Atoi(header.Get("Retry-After")); err == nil {
				d.RetryAfterSeconds = n
			}
		}
	case b.Error.Code != "":
		d = envelope()
	default:
		return e
	}
	e.Message = c.Redact(e.Message)
	// An entry that names no field, location or message and says nothing would
	// replace the message with an empty one.
	e.Fields = slices.DeleteFunc(d.Fields, func(f FieldError) bool { return f.Field == "" && f.Location == "" && f.Message == "" })
	if len(e.Fields) == 0 {
		e.Fields = nil
	}
	for i := range e.Fields {
		e.Fields[i].Message = c.Redact(e.Fields[i].Message)
	}
	e.Expressions = d.Expressions
	for i := range e.Expressions {
		e.Expressions[i].Message = c.Redact(e.Expressions[i].Message)
	}
	if d.Position != nil {
		e.Position = *d.Position
	}
	e.CurrentETag, e.RetryAfterSeconds = d.CurrentETag, max(d.RetryAfterSeconds, 0)
	return e
}

// ETag formats an If-Match value for a revision.
func ETag(rev int64) string { return `"r` + strconv.FormatInt(rev, 10) + `"` }

// Do sends a request to path (below /api/v1, may include a query string). in
// is JSON-encoded when non-nil; out is decoded when non-nil and the response
// has a body. ifMatch, when > 0, adds If-Match. Only GET requests are retried
// (on 429, 503 and transport errors).
func (c *Client) Do(ctx context.Context, method, path string, in, out any, ifMatch int64) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	attempts := 1
	if method == http.MethodGet {
		attempts = 4
	}
	var lastErr error
	for i := range attempts {
		if i > 0 {
			d := time.Duration(200*(1<<(i-1)))*time.Millisecond + time.Duration(rand.IntN(100))*time.Millisecond //nolint:gosec // retry jitter
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
		}
		retry, err := c.once(ctx, method, path, body, out, ifMatch)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retry {
			return err
		}
	}
	return lastErr
}

func (c *Client) once(ctx context.Context, method, path string, body []byte, out any, ifMatch int64) (bool, error) {
	u := c.base.String() + "/api/v1" + path
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return false, errors.New(c.Redact(err.Error()))
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.ua)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch > 0 {
		req.Header.Set("If-Match", ETag(ifMatch))
	}
	start := time.Now()
	resp, err := c.hc.Do(req)
	if err != nil {
		c.debug(ctx, req, 0, start, "")
		// Transport errors never include the token (it is a header), but the
		// URL may carry a filter; report the path only.
		return method == http.MethodGet, fmt.Errorf("%s %s: %s", method, logPath(path), c.Redact(unwrapURLError(err).Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	c.debug(ctx, req, resp.StatusCode, start, resp.Header.Get("X-Request-Id"))
	if err != nil {
		return method == http.MethodGet, err
	}
	if resp.StatusCode >= 300 {
		e := c.apiError(resp.StatusCode, resp.Header, data)
		retry := method == http.MethodGet && (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable)
		return retry, e
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return false, fmt.Errorf("decode %s %s response: %w", method, logPath(path), err)
		}
	}
	return false, nil
}

func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// secretRE matches Orbit token and webhook-secret shapes.
var secretRE = regexp.MustCompile(`(orb|whsec)_[A-Za-z0-9_\-]+`)

// Redact removes the provider token and anything shaped like an Orbit token
// or signing secret from s.
func (c *Client) Redact(s string) string {
	if c != nil && c.token != "" {
		s = strings.ReplaceAll(s, c.token, "[redacted]")
	}
	return secretRE.ReplaceAllStringFunc(s, func(m string) string {
		p, _, _ := strings.Cut(m, "_")
		return p + "_[redacted]"
	})
}

// logPath drops the query string (it can carry a filter expression).
func logPath(p string) string {
	path, _, _ := strings.Cut(p, "?")
	return path
}

// debug logs one request: method, path, query parameter names, status,
// latency, request id and header names. Header values, query values and
// bodies are never logged.
func (c *Client) debug(ctx context.Context, req *http.Request, status int, start time.Time, requestID string) {
	if c.log == nil {
		return
	}
	headers := make([]string, 0, len(req.Header))
	for k := range req.Header {
		headers = append(headers, k)
	}
	sort.Strings(headers)
	params := make([]string, 0)
	for k := range req.URL.Query() {
		params = append(params, k)
	}
	sort.Strings(params)
	c.log(ctx, "Orbit API request", map[string]any{
		"method": req.Method, "path": req.URL.Path, "query_params": strings.Join(params, ","), "status": status,
		"duration_ms": time.Since(start).Milliseconds(), "request_id": requestID, "header_names": strings.Join(headers, ","),
	})
}
