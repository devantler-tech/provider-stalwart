// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package stalwart_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
)

const (
	// cors is the property of Http that the tests change.
	cors = "usePermissiveCors"
	// responses is the key of the method responses in an answer.
	responses = "methodResponses"
)

func client(t *testing.T, url, key string) *stalwart.Client {
	t.Helper()
	c, err := stalwart.New(stalwart.Settings{ServerURL: url, AllowHTTP: true}, key)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func updateHTTP(t *testing.T, handler http.HandlerFunc) error {
	t.Helper()
	srv := httptest.NewServer(handler)
	defer srv.Close()
	return client(t, srv.URL, stalwarttest.Key).UpdateSingleton(
		context.Background(), "Http", map[string]any{cors: true},
	)
}

func TestCheckSettings(t *testing.T) {
	withUserInfo := url.URL{Scheme: "https", Host: "mail.example.com", User: url.UserPassword("user", "pass")}
	for _, tc := range []struct {
		url       string
		allowHTTP bool
		ok        bool
	}{
		{url: "https://mail.example.com/", ok: true},
		{url: "https://mail.example.com", allowHTTP: true, ok: true},
		{url: "http://stalwart.mail.svc:8080", allowHTTP: true, ok: true},
		{url: "http://stalwart.mail.svc:8080"},
		{url: ""},
		{url: "stalwart:8080", allowHTTP: true},
		{url: "ftp://stalwart", allowHTTP: true},
		{url: withUserInfo.String()},
		{url: "https://mail.example.com?next=other"},
		{url: "https://mail.example.com#fragment"},
		// Empty delimiters leave RawQuery and Fragment empty, but would put
		// /jmap in the query or fragment instead of the path.
		{url: "https://mail.example.com?"},
		{url: "https://mail.example.com#"},
		{url: "https://mail.example.com/?"},
		{url: "https://mail.example.com#/"},
	} {
		err := stalwart.CheckSettings(stalwart.Settings{ServerURL: tc.url, AllowHTTP: tc.allowHTTP})
		if (err == nil) != tc.ok {
			t.Errorf("CheckSettings(%q, allow http %t) = %v, want ok %t", tc.url, tc.allowHTTP, err, tc.ok)
		}
	}
}

func TestNewRefusesAnEmptyKey(t *testing.T) {
	if _, err := stalwart.New(stalwart.Settings{ServerURL: "https://mail.example.com"}, " \n"); err == nil {
		t.Fatal("New accepted an empty API key")
	}
}

func TestGetAndUpdateSingleton(t *testing.T) {
	s := stalwarttest.New()
	defer s.Close()
	c := client(t, s.URL, stalwarttest.Key)
	ctx := context.Background()

	got, err := c.GetSingleton(ctx, "Http")
	if err != nil {
		t.Fatalf("GetSingleton: %v", err)
	}
	if _, ok := got["id"]; ok {
		t.Error("GetSingleton kept the id")
	}
	if string(got[cors]) != "false" {
		t.Errorf("usePermissiveCors = %s, want false", got[cors])
	}

	if err := c.UpdateSingleton(ctx, "Http", map[string]any{cors: true}); err != nil {
		t.Fatalf("UpdateSingleton: %v", err)
	}
	if s.Singletons["Http"][cors] != true {
		t.Error("UpdateSingleton did not change the property")
	}
	if err := c.ReloadSettings(ctx); err != nil || s.Reloads != 1 {
		t.Fatalf("ReloadSettings: %v, reloads %d", err, s.Reloads)
	}
}

func TestErrorsNeverQuoteTheServer(t *testing.T) {
	s := stalwarttest.New()
	defer s.Close()
	s.Refuse = []string{cors}
	ctx := context.Background()

	err := client(t, s.URL, stalwarttest.Key).UpdateSingleton(ctx, "Http", map[string]any{cors: true})
	var se *stalwart.SetError
	if !errors.As(err, &se) || se.Type != "validationFailed" || len(se.Properties) != 1 {
		t.Fatalf("UpdateSingleton error = %v, want a validationFailed SetError", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("the error quotes the server's description: %v", err)
	}

	_, err = client(t, s.URL, stalwarttest.Key).GetSingleton(ctx, "Missing")
	var me *stalwart.MethodError
	if !errors.As(err, &me) || me.Type != "unknownMethod" || strings.Contains(err.Error(), "Missing") {
		t.Fatalf("GetSingleton error = %v, want an unknownMethod MethodError without the description", err)
	}

	_, err = client(t, s.URL, "wrong-key").GetSingleton(ctx, "Http")
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "wrong-key") || strings.Contains(err.Error(), s.URL) {
		t.Fatalf("GetSingleton with a wrong key = %v, want HTTP 401 without the key or URL", err)
	}
}

func TestObjectTypesCannotNameAnotherMethod(t *testing.T) {
	s := stalwarttest.New()
	defer s.Close()
	c := client(t, s.URL, stalwarttest.Key)
	for _, object := range []string{"", "Http/set", "http", "Action/set\"", strings.Repeat("A", 65)} {
		if _, err := c.GetSingleton(context.Background(), object); err == nil {
			t.Errorf("GetSingleton(%q) succeeded", object)
		}
	}
	if len(s.Calls) != 0 {
		t.Errorf("refused object types still reached the server: %v", s.Calls)
	}
}

func TestRedirectsAreRefused(t *testing.T) {
	var hit bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/jmap", http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	if _, err := client(t, redirect.URL, stalwarttest.Key).GetSingleton(context.Background(), "Http"); err == nil || hit {
		t.Fatalf("followed a redirect: err %v, hit %v", err, hit)
	}
}

func TestAnswersToOtherCallsAreRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{responses: []any{
			// A valid answer in every way but its method.
			[]any{"x:Other/get", map[string]any{"list": []any{map[string]any{"id": "singleton"}}}, "c"},
		}})
	}))
	defer srv.Close()
	if _, err := client(t, srv.URL, stalwarttest.Key).GetSingleton(context.Background(), "Http"); err == nil {
		t.Fatal("accepted an answer to another method")
	}
}

func TestNewRefusesHTTPUnlessAllowed(t *testing.T) {
	s := stalwarttest.New()
	defer s.Close()
	if _, err := stalwart.New(stalwart.Settings{ServerURL: s.URL}, stalwarttest.Key); err == nil {
		t.Fatal("New accepted an http server URL without AllowHTTP")
	}
	if len(s.Calls) != 0 {
		t.Errorf("a refused client reached the server: %v", s.Calls)
	}
}

// TestTheHTTPClientIgnoresProxies: a proxy named by HTTP_PROXY would receive
// the API key of every plain-http request, so the client uses none.
func TestTheHTTPClientIgnoresProxies(t *testing.T) {
	tr, ok := stalwart.NewHTTPClient().Transport.(*http.Transport)
	if !ok {
		t.Fatal("the client has no *http.Transport, so the default one reads the proxy environment")
	}
	if tr.Proxy != nil {
		t.Error("the client's transport uses a proxy")
	}
}

// TestRefusalWithoutTypeIsNotASetError: the controller takes a SetError as
// proof that the server stored nothing, so a refusal without a readable type
// must not become one.
func TestRefusalWithoutTypeIsNotASetError(t *testing.T) {
	for name, refusal := range map[string]any{
		"no type":  map[string]any{"description": "x"},
		"not JSON": "not an object",
	} {
		err := updateHTTP(t, func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{responses: []any{
				[]any{"x:Http/set", map[string]any{"notUpdated": map[string]any{"singleton": refusal}}, "c"},
			}})
		})
		var set *stalwart.SetError
		if err == nil || errors.As(err, &set) {
			t.Errorf("%s: UpdateSingleton error = %v, want a plain error", name, err)
		}
	}
}

// TestAnHTTPErrorTheServerFinishedIsAnAnswer: the controller reloads at once
// after an AnswerError, so a status the server itself sent is one, while a
// gateway's 502, 503 or 504, after which the call may still run, is not.
func TestAnHTTPErrorTheServerFinishedIsAnAnswer(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusInternalServerError: true,
		http.StatusUnauthorized:        true,
		http.StatusBadGateway:          false,
		http.StatusServiceUnavailable:  false,
		http.StatusGatewayTimeout:      false,
	} {
		err := updateHTTP(t, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "x", status)
		})
		var answer *stalwart.AnswerError
		if err == nil || errors.As(err, &answer) != want {
			t.Errorf("HTTP %d: UpdateSingleton error = %v, want an AnswerError: %t", status, err, want)
		}
	}
}

// TestAnAnswerThatBothConfirmsAndRefusesIsNotARefusal: a SetError lets the
// controller drop the reload, so an answer that also confirms the update,
// which may have stored it, must not become one.
func TestAnAnswerThatBothConfirmsAndRefusesIsNotARefusal(t *testing.T) {
	err := updateHTTP(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{responses: []any{
			[]any{"x:Http/set", map[string]any{
				"updated":    map[string]any{"singleton": nil},
				"notUpdated": map[string]any{"singleton": map[string]any{"type": "invalidProperties"}},
			}, "c"},
		}})
	})
	var answer *stalwart.AnswerError
	if !errors.As(err, &answer) {
		t.Errorf("UpdateSingleton error = %v, want an AnswerError", err)
	}
}

// TestAnUpdateIsConfirmedOnlyByNullOrAnObject: a /set answers null, or the
// properties the server changed, for an updated object. Anything else is no
// confirmation.
func TestAnUpdateIsConfirmedOnlyByNullOrAnObject(t *testing.T) {
	for name, tc := range map[string]struct {
		ack  any
		want bool
	}{
		"null":      {nil, true},
		"an object": {map[string]any{"usePermissiveCors": true}, true},
		"false":     {false, false},
		"a string":  {"ok", false},
		"an array":  {[]any{}, false},
	} {
		err := updateHTTP(t, func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{responses: []any{
				[]any{"x:Http/set", map[string]any{"updated": map[string]any{stalwart.SingletonID: tc.ack}}, "c"},
			}})
		})
		var answer *stalwart.AnswerError
		if tc.want && err != nil || !tc.want && !errors.As(err, &answer) {
			t.Errorf("%s: UpdateSingleton error = %v, confirmed should be %t", name, err, tc.want)
		}
	}
}

// TestAReloadWithoutAnActionIDIsNotConfirmed: the controller clears the
// reload mark on success, so a created entry that names no action is not one.
func TestAReloadWithoutAnActionIDIsNotConfirmed(t *testing.T) {
	for name, created := range map[string]any{"null": nil, "no id": map[string]any{}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{responses: []any{
				[]any{"x:Action/set", map[string]any{"created": map[string]any{"reload": created}}, "c"},
			}})
		}))
		err := client(t, srv.URL, stalwarttest.Key).ReloadSettings(context.Background())
		srv.Close()
		var answer *stalwart.AnswerError
		if !errors.As(err, &answer) {
			t.Errorf("%s: ReloadSettings error = %v, want an AnswerError", name, err)
		}
	}
}

func TestARefusedRequestNamesItsProblemTypeAndNothingElse(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"limit":        {`{"type":"urn:ietf:params:jmap:error:limit","limit":"maxConcurrentRequests","detail":"secret text"}`, "HTTP 400 (urn:ietf:params:jmap:error:limit, limit maxConcurrentRequests)"},
		"type only":    {`{"type":"urn:ietf:params:jmap:error:notRequest","title":"secret text"}`, "HTTP 400 (urn:ietf:params:jmap:error:notRequest)"},
		"free text":    {`{"type":"secret text","limit":"x"}`, "HTTP 400"},
		"odd limit":    {`{"type":"about:blank","limit":"secret text"}`, "HTTP 400 (about:blank)"},
		"not a object": {`secret text`, "HTTP 400"},
		"empty":        {``, "HTTP 400"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(tc.body))
		}))
		_, err := client(t, srv.URL, stalwarttest.Key).GetSingleton(context.Background(), "Http")
		srv.Close()
		var ae *stalwart.AnswerError
		if !errors.As(err, &ae) || !strings.HasSuffix(err.Error(), "answered "+tc.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: error = %v, want an AnswerError ending in %q without the server's text", name, err, tc.want)
		}
	}
}

func TestRequestsReachTheServerOneAtATime(t *testing.T) {
	var now, most, served atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served.Add(1)
		n := now.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		now.Add(-1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Each caller has its own client, as each reconcile does.
			_, err := client(t, srv.URL, stalwarttest.Key).GetSingleton(context.Background(), "Http")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		var ae *stalwart.AnswerError
		if !errors.As(err, &ae) {
			t.Errorf("a caller's error = %v, want the server's refusal", err)
		}
	}
	if most.Load() != 1 || served.Load() != 8 {
		t.Errorf("the server saw %d requests at once and %d in all, want 1 and 8", most.Load(), served.Load())
	}
}

func TestACallerWaitingForItsTurnReturnsWhenItsContextEnds(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = client(t, srv.URL, stalwarttest.Key).GetSingleton(context.Background(), "Http")
	}()
	// Release the first request on every way out, so a failure does not
	// wait for the client's timeout.
	defer func() { close(release); <-done }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	waited := make(chan error, 1)
	go func() {
		_, err := client(t, srv.URL, stalwarttest.Key).GetSingleton(ctx, "Http")
		waited <- err
	}()
	// Far below the first request's timeout: a caller that could only
	// return once the slot is free would not answer in time.
	select {
	case err := <-waited:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the waiting caller's error = %v, want its deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the waiting caller did not return at its deadline while the first request was in flight")
	}
}
