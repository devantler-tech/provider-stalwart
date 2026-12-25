// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package stalwarttest is an in-memory fake of the parts of a Stalwart
// server's management API that the provider uses, for tests.
package stalwarttest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
)

// Key is the API key the fake accepts.
const Key = "test-api-key"

// A Server is a fake management API. Its fields may be changed between
// requests, under Lock.
type Server struct {
	*httptest.Server
	sync.Mutex

	// Singletons holds each singleton object's properties by type.
	Singletons map[string]map[string]any
	// Keyed holds the objects of each keyed type by their ID.
	Keyed map[string]map[string]map[string]any
	// HideTotal makes a /query leave out the total, and so not say whether it
	// listed every object.
	HideTotal bool
	// Refuse makes a /set of these properties fail validation.
	Refuse []string
	// FailAfterSet, when set, makes a /set store its update and then answer
	// with a method error of this type, as Stalwart does when a step after its
	// write fails.
	FailAfterSet string
	// GarbleAfterSet makes a /set store its update and then answer with
	// arguments the client cannot decode.
	GarbleAfterSet bool
	// FailReload makes every ReloadSettings action fail.
	FailReload bool
	// Reloads counts the ReloadSettings actions.
	Reloads int
	// BeforeGetAnswer, when set, runs before the answer to each /get call is
	// sent, outside the lock, so a test can make two calls interleave.
	BeforeGetAnswer func()
	// Calls lists the JMAP methods called, in order.
	Calls []string
}

// NewServer returns a fake with one singleton, Http, that has a few properties.
// It does not listen: serve its Handler.
func NewServer() *Server {
	return &Server{Singletons: map[string]map[string]any{
		"Http": {"rateLimitAnonymous": map[string]any{"count": float64(100), "period": "1m"}, "usePermissiveCors": false},
	}}
}

// New starts a fake like NewServer.
func New() *Server {
	s := NewServer()
	s.Server = httptest.NewServer(s.Handler())
	return s
}

// Handler serves the fake API.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serve)
}

// errorName is the name of a JMAP method error response, and typeKey the
// property that names the type of an error.
const (
	errorName = "error"
	typeKey   = "type"
)

func methodError(t string) (string, any) {
	return errorName, map[string]any{typeKey: t}
}

// call is one decoded JMAP method call.
type call struct {
	method, tag string
	args        map[string]json.RawMessage
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/jmap" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+Key {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	c, ok := decodeCall(r)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.Lock()
	s.Calls = append(s.Calls, c.method)
	name, result := s.answer(c.method, c.args)
	b, err := json.Marshal(map[string]any{"methodResponses": []any{[]any{name, result, c.tag}}})
	hook := s.BeforeGetAnswer
	s.Unlock()
	if err != nil {
		http.Error(w, "cannot encode the answer", http.StatusInternalServerError)
		return
	}
	if hook != nil && strings.HasSuffix(c.method, "/get") {
		hook()
	}
	_, _ = w.Write(b)
}

// decodeCall decodes a request that holds exactly one method call and uses
// the Stalwart capability.
func decodeCall(r *http.Request) (call, bool) {
	var req struct {
		Using       []string            `json:"using"`
		MethodCalls [][]json.RawMessage `json:"methodCalls"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.MethodCalls) != 1 || len(req.MethodCalls[0]) != 3 ||
		!slices.Contains(req.Using, "urn:stalwart:jmap") {
		return call{}, false
	}
	var c call
	m := req.MethodCalls[0]
	if json.Unmarshal(m[0], &c.method) != nil || json.Unmarshal(m[2], &c.tag) != nil || json.Unmarshal(m[1], &c.args) != nil {
		return call{}, false
	}
	return c, true
}

func (s *Server) answer(method string, args map[string]json.RawMessage) (string, any) {
	object, verb, ok := strings.Cut(strings.TrimPrefix(method, "x:"), "/")
	if !ok || !strings.HasPrefix(method, "x:") {
		return methodError("unknownMethod")
	}
	if object == "Action" && verb == "set" {
		return method, s.action(args)
	}
	if objects, keyed := s.Keyed[object]; keyed {
		return s.keyed(method, verb, args, objects)
	}
	props, known := s.Singletons[object]
	if !known {
		return errorName, map[string]any{typeKey: "unknownMethod", "description": "no such object " + object}
	}
	switch verb {
	case "get":
		return get(method, args, props)
	case "set":
		return s.set(method, args, props)
	default:
		return methodError("unknownMethod")
	}
}

// keyed answers a call for a type that has several objects.
func (s *Server) keyed(method, verb string, args map[string]json.RawMessage, objects map[string]map[string]any) (string, any) {
	switch verb {
	case "query":
		ids := slices.Sorted(maps.Keys(objects))
		answer := map[string]any{"position": 0}
		if !s.HideTotal {
			answer["total"] = len(ids)
		}
		var limit int
		if json.Unmarshal(args["limit"], &limit) == nil && limit > 0 && limit < len(ids) {
			ids = ids[:limit]
		}
		answer["ids"] = ids
		return method, answer
	case "get":
		return getFrom(method, args, objects)
	case "set":
		var create map[string]map[string]any
		_ = json.Unmarshal(args["create"], &create)
		if len(create) == 0 {
			return s.setIn(method, args, objects)
		}
		return s.create(method, create, objects)
	default:
		return methodError("unknownMethod")
	}
}

func (s *Server) create(method string, create, objects map[string]map[string]any) (string, any) {
	created, notCreated := map[string]any{}, map[string]any{}
	for ref, props := range create {
		if refused := s.refused(props); len(refused) > 0 {
			notCreated[ref] = map[string]any{typeKey: "validationFailed", "properties": refused}
			continue
		}
		n := len(objects)
		for objects[fmt.Sprintf("n%d", n)] != nil {
			n++
		}
		id := fmt.Sprintf("n%d", n)
		objects[id] = props
		created[ref] = map[string]any{"id": id}
	}
	if s.FailAfterSet != "" && len(created) > 0 {
		return methodError(s.FailAfterSet)
	}
	return method, map[string]any{"created": created, "notCreated": notCreated}
}

func get(method string, args map[string]json.RawMessage, props map[string]any) (string, any) {
	return getFrom(method, args, map[string]map[string]any{"singleton": props})
}

func getFrom(method string, args map[string]json.RawMessage, objects map[string]map[string]any) (string, any) {
	var ids []string
	if json.Unmarshal(args["ids"], &ids) != nil {
		return methodError("invalidArguments")
	}
	list, missing := []any{}, []string{}
	for _, id := range ids {
		props, ok := objects[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		o := map[string]any{"id": id}
		for k, v := range props {
			o[k] = v
		}
		list = append(list, o)
	}
	return method, map[string]any{"list": list, "notFound": missing}
}

func (s *Server) set(method string, args map[string]json.RawMessage, props map[string]any) (string, any) {
	return s.setIn(method, args, map[string]map[string]any{"singleton": props})
}

// setIn replaces each property it is sent whole, as a JMAP patch does.
func (s *Server) setIn(method string, args map[string]json.RawMessage, objects map[string]map[string]any) (string, any) {
	var update map[string]map[string]any
	if json.Unmarshal(args["update"], &update) != nil {
		return methodError("invalidArguments")
	}
	updated, notUpdated := map[string]any{}, map[string]any{}
	for id, patch := range update {
		props, ok := objects[id]
		if !ok {
			notUpdated[id] = map[string]any{typeKey: "notFound"}
			continue
		}
		if refused := s.refused(patch); len(refused) > 0 {
			notUpdated[id] = map[string]any{typeKey: "validationFailed", "properties": refused, "description": "secret value echoed"}
			continue
		}
		for k, v := range patch {
			props[k] = v
		}
		updated[id] = nil
	}
	if s.FailAfterSet != "" && len(updated) > 0 {
		return methodError(s.FailAfterSet)
	}
	if s.GarbleAfterSet && len(updated) > 0 {
		return method, "garbled"
	}
	return method, map[string]any{"updated": updated, "notUpdated": notUpdated}
}

func (s *Server) refused(patch map[string]any) []string {
	var refused []string
	for k := range patch {
		if slices.Contains(s.Refuse, k) {
			refused = append(refused, k)
		}
	}
	return refused
}

func (s *Server) action(args map[string]json.RawMessage) any {
	var create map[string]map[string]any
	_ = json.Unmarshal(args["create"], &create)
	created, notCreated := map[string]any{}, map[string]any{}
	for id, a := range create {
		if s.FailReload {
			notCreated[id] = map[string]any{typeKey: "serverFail"}
			continue
		}
		if a["@type"] != "ReloadSettings" {
			notCreated[id] = map[string]any{typeKey: "invalidProperties"}
			continue
		}
		s.Reloads++
		created[id] = map[string]any{"id": "1", "warnings": map[string]any{}}
	}
	return map[string]any{"created": created, "notCreated": notCreated}
}
