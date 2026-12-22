// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package stalwart is the provider's client for the management API of a
// Stalwart mail server: JMAP over HTTP with the urn:stalwart:jmap
// capability, authenticated with an API key. Every setting is an object
// x:<Type>, read with /get and changed with /set.
package stalwart

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/devantler-tech/provider-stalwart/internal/version"
)

const (
	// DefaultTimeout bounds every HTTP request.
	DefaultTimeout = 30 * time.Second

	// capability is the JMAP capability of Stalwart's management objects.
	capability = "urn:stalwart:jmap"

	// maxResponse bounds a response body. Settings are small; a larger
	// answer is refused rather than read.
	maxResponse = 1 << 20
	// maxProblem bounds how much of a refused request's body is read for
	// its problem type.
	maxProblem = 4 << 10
)

// userAgent identifies the provider in the server's logs.
func userAgent() string { return "provider-stalwart/" + version.Version }

// Settings are the provider-wide settings of every client. They come from
// the provider's command line, never from a Kubernetes object that a user
// can write, because they decide where the provider sends its API keys.
type Settings struct {
	// ServerURL is the base URL of the server's management API, such as
	// https://mail.example.com. The provider posts to <ServerURL>/jmap.
	ServerURL string
	// AllowHTTP accepts an http ServerURL, which sends the API key
	// unencrypted. Only for a network path that is encrypted below HTTP,
	// such as a cluster network that encrypts the traffic between pods.
	AllowHTTP bool
	// HTTPClient sends every request. It must not follow redirects.
	HTTPClient *http.Client
}

// errRedirect refuses every redirect: following one would resend the API
// key to wherever a response points.
var errRedirect = errors.New("refusing to follow a redirect from the Stalwart management API")

// inFlight lets one request at a time reach the server. The provider talks
// to one server, set on its command line.
var inFlight = make(chan struct{}, 1)

// errNoKey is a Secret key without an API key.
var errNoKey = errors.New("the API key is empty")

// NewHTTPClient returns an HTTP client that times out after DefaultTimeout,
// never follows redirects and ignores the proxy environment variables, so the
// server URL alone decides where a request, and the API key in it, goes.
func NewHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return &http.Client{
		Transport: t,
		Timeout:   DefaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errRedirect
		},
	}
}

// complete fills in the defaults of unset settings and checks the URL.
func (s Settings) complete() (Settings, error) {
	s.ServerURL = strings.TrimRight(s.ServerURL, "/")
	if s.HTTPClient == nil {
		s.HTTPClient = NewHTTPClient()
	}
	// A ? or # always starts a query or fragment, even an empty one, which
	// RawQuery and Fragment do not show, and /jmap would land in it.
	u, err := url.Parse(s.ServerURL)
	if s.ServerURL == "" || err != nil || u.Host == "" || u.User != nil || strings.ContainsAny(s.ServerURL, "?#") {
		return s, errors.New("the Stalwart server URL must be an absolute URL without credentials, query or fragment")
	}
	return s, checkScheme(u.Scheme, s.AllowHTTP)
}

// checkScheme accepts https, and http only when allowHTTP is set: http sends
// the API key unencrypted.
func checkScheme(scheme string, allowHTTP bool) error {
	switch {
	case scheme == "https", scheme == "http" && allowHTTP:
		return nil
	case scheme == "http":
		return errors.New("the Stalwart server URL uses http, which sends the API key unencrypted: use https, or allow http only where the network path is encrypted")
	default:
		return errors.New("the Stalwart server URL must use https")
	}
}

// CheckSettings reports whether the settings are usable, so that the
// provider can refuse to start with a bad server URL.
func CheckSettings(s Settings) error {
	_, err := s.complete()
	return err
}

// A Client calls the management API with one API key. A controller builds
// one per reconcile.
type Client struct {
	http     *http.Client
	endpoint string
	key      string
}

// New returns a client that authenticates with key.
func New(s Settings, key string) (*Client, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errNoKey
	}
	s, err := s.complete()
	if err != nil {
		return nil, err
	}
	return &Client{http: s.HTTPClient, endpoint: s.ServerURL + "/jmap", key: key}, nil
}

// A MethodError is a JMAP method-level error, such as unknownMethod or
// invalidArguments. It keeps only the error type: the server's description
// can quote the values it was sent.
type MethodError struct {
	Type string
}

func (e *MethodError) Error() string {
	return fmt.Sprintf("the Stalwart management API refused the call: %s", e.Type)
}

// methodError turns the arguments of a JMAP error response into a
// MethodError that keeps only its type.
func methodError(raw json.RawMessage) error {
	var e struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Type == "" {
		e.Type = "unknown"
	}
	return &MethodError{Type: e.Type}
}

// A SetError is the server's refusal of one object in a /set call, such as
// validationFailed or forbidden. It keeps only the error type and, for
// validation, the names of the properties the server named.
type SetError struct {
	Type       string
	Properties []string
}

func (e *SetError) Error() string {
	if len(e.Properties) == 0 {
		return fmt.Sprintf("the Stalwart management API refused the change: %s", e.Type)
	}
	return fmt.Sprintf("the Stalwart management API refused the change: %s (%s)", e.Type, strings.Join(e.Properties, ", "))
}

// An AnswerError is a complete answer from the server that the client cannot
// use: one it cannot decode, an answer to another call, a refusal with no
// type, or one that neither confirms nor refuses the change. The server has
// finished the call, so it may have stored the change.
type AnswerError struct {
	Reason string
}

func (e *AnswerError) Error() string { return e.Reason }

// call sends one JMAP method call and decodes its arguments into out. Errors
// never hold the URL, the key or the response body.
func (c *Client) call(ctx context.Context, method string, args, out any) error {
	b, err := c.post(ctx, method, args)
	if err != nil {
		return err
	}
	if err := decode(b, method, out); err != nil {
		var m *MethodError
		if errors.As(err, &m) {
			return err
		}
		return &AnswerError{Reason: err.Error()}
	}
	return nil
}

// post sends one JMAP method call, tagged "c", and returns the answer's body.
func (c *Client) post(ctx context.Context, method string, args any) ([]byte, error) {
	body, err := json.Marshal(map[string]any{
		"using":       []string{"urn:ietf:params:jmap:core", capability},
		"methodCalls": []any{[]any{method, args, "c"}},
	})
	if err != nil {
		return nil, fmt.Errorf("cannot encode the %s call: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("cannot build the request to the Stalwart management API")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent())
	// One request at a time. The server refuses an account's requests above
	// a small number in flight, and every resource shares one server and
	// often one API key, so the controller's parallel reconciles must not
	// become parallel requests. A caller whose context ends while it waits
	// returns at once, so one slow request cannot use up another's deadline.
	select {
	case inFlight <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-inFlight }()
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, errRedirect) {
			return nil, errRedirect
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("the request to the Stalwart management API failed")
	}
	defer func() { _ = resp.Body.Close() }()
	return read(resp)
}

// read returns the body of an answer. An answer the server finished but the
// client cannot use is an AnswerError; an answer cut off on the way, or a
// gateway's 502, 503 or 504, which say the server never answered it, so the call
// may still be running there, is a plain error.
func read(resp *http.Response) ([]byte, error) {
	if resp.StatusCode != http.StatusOK {
		head, err := io.ReadAll(io.LimitReader(resp.Body, maxProblem))
		if err == nil {
			_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponse))
		}
		reason := fmt.Sprintf("the Stalwart management API answered HTTP %d", resp.StatusCode) + problem(head)
		gateway := resp.StatusCode >= http.StatusBadGateway && resp.StatusCode <= http.StatusGatewayTimeout
		if err != nil || gateway {
			return nil, errors.New(reason)
		}
		return nil, &AnswerError{Reason: reason}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, errors.New("the Stalwart management API sent an unreadable answer")
	}
	if len(b) > maxResponse {
		return nil, &AnswerError{Reason: "the Stalwart management API sent an oversized answer"}
	}
	return b, nil
}

// problem names what a refused request's problem document says went wrong,
// as " (<type>)" or " (<type>, limit <limit>)", or nothing when the body is
// not such a document. Only the type and the name of the limit are quoted,
// and only when they are plain identifiers: the title and detail are the
// server's free text and may repeat part of the request.
func problem(body []byte) string {
	var p struct {
		Type  string `json:"type"`
		Limit string `json:"limit"`
	}
	if json.Unmarshal(body, &p) != nil || !identifier(p.Type) {
		return ""
	}
	if identifier(p.Limit) {
		return " (" + p.Type + ", limit " + p.Limit + ")"
	}
	return " (" + p.Type + ")"
}

// identifier reports whether s is a short name or URN: letters, digits and
// the punctuation a problem type uses, nothing that could carry a secret's
// worth of free text or break a log line.
func identifier(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(":._-", r):
		default:
			return false
		}
	}
	return true
}

// decode checks that b is the one answer to the call of method and decodes
// its arguments into out.
func decode(b []byte, method string, out any) error {
	var response struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	if json.Unmarshal(b, &response) != nil || len(response.MethodResponses) != 1 || len(response.MethodResponses[0]) != 3 {
		return errors.New("the Stalwart management API sent an answer that is not one JMAP method response")
	}
	var name, tag string
	r := response.MethodResponses[0]
	if json.Unmarshal(r[0], &name) != nil || json.Unmarshal(r[2], &tag) != nil || tag != "c" {
		return errors.New("the Stalwart management API sent an answer to another call")
	}
	if name == "error" {
		return methodError(r[1])
	}
	if name != method {
		return errors.New("the Stalwart management API sent an answer to another method")
	}
	if err := json.Unmarshal(r[1], out); err != nil {
		return fmt.Errorf("cannot decode the answer to %s", method)
	}
	return nil
}

// setError turns the server's refusal of one object into a SetError. A
// refusal it cannot read, or one with no type, is an AnswerError instead: only
// a SetError tells the controller that the server stored nothing.
func setError(raw json.RawMessage) error {
	var e struct {
		Type       string   `json:"type"`
		Properties []string `json:"properties"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Type == "" {
		return &AnswerError{Reason: "the Stalwart management API sent a refusal it did not describe"}
	}
	return &SetError{Type: e.Type, Properties: e.Properties}
}
