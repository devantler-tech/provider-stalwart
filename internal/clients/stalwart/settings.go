// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package stalwart

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
)

// SingletonID is the ID of every singleton object, such as x:Http.
const SingletonID = "singleton"

// reloadID names the one action a reload creates.
const reloadID = "reload"

// createID names the one object a create request makes.
const createID = "new"

// objectPattern is what an object type may look like: x:<Type>/get must not
// become another method.
var objectPattern = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{0,63}$`)

// CheckObject reports whether object can name a management object type.
func CheckObject(object string) error {
	if !objectPattern.MatchString(object) {
		return fmt.Errorf("%q is not a Stalwart object type", object)
	}
	return nil
}

// GetSingleton reads the singleton object of type object, such as Http, and
// returns its properties as the server stores them, without its ID.
func (c *Client) GetSingleton(ctx context.Context, object string) (map[string]json.RawMessage, error) {
	if err := CheckObject(object); err != nil {
		return nil, err
	}
	var out struct {
		List     []map[string]json.RawMessage `json:"list"`
		NotFound []string                     `json:"notFound"`
	}
	if err := c.call(ctx, "x:"+object+"/get", map[string]any{"ids": []string{SingletonID}}, &out); err != nil {
		return nil, err
	}
	if len(out.NotFound) != 0 || len(out.List) != 1 {
		return nil, fmt.Errorf("the Stalwart management API has no singleton %s", object)
	}
	o := out.List[0]
	var id string
	if json.Unmarshal(o["id"], &id) != nil || id != SingletonID {
		return nil, fmt.Errorf("the Stalwart management API answered with another %s", object)
	}
	delete(o, "id")
	return o, nil
}

// acknowledges reports whether ack is what a /set answers for an updated
// object: null, or an object of the properties the server changed.
func acknowledges(ack json.RawMessage) bool {
	ack = bytes.TrimSpace(ack)
	return string(ack) == "null" || bytes.HasPrefix(ack, []byte("{"))
}

// maxObjects is how many objects of one type the client lists. A keyed type of
// server settings has a handful, so a type with more is refused rather than
// read in part: an object it left out would look missing.
const maxObjects = 100

// ListObjects returns every object of type object, such as NetworkListener,
// by its ID, with its properties as the server stores them.
func (c *Client) ListObjects(ctx context.Context, object string) (map[string]map[string]json.RawMessage, error) {
	if err := CheckObject(object); err != nil {
		return nil, err
	}
	var found struct {
		IDs   []string `json:"ids"`
		Total *int     `json:"total"`
	}
	query := map[string]any{"limit": maxObjects, "calculateTotal": true}
	if err := c.call(ctx, "x:"+object+"/query", query, &found); err != nil {
		return nil, err
	}
	if found.Total == nil || *found.Total != len(found.IDs) {
		return nil, fmt.Errorf("the Stalwart management API did not list every %s", object)
	}
	if len(found.IDs) == 0 {
		return map[string]map[string]json.RawMessage{}, nil
	}
	return c.getObjects(ctx, object, found.IDs)
}

// getObjects returns the objects of type object with these IDs, by ID.
func (c *Client) getObjects(ctx context.Context, object string, ids []string) (map[string]map[string]json.RawMessage, error) {
	var out struct {
		List []map[string]json.RawMessage `json:"list"`
	}
	if err := c.call(ctx, "x:"+object+"/get", map[string]any{"ids": ids}, &out); err != nil {
		return nil, err
	}
	objects := make(map[string]map[string]json.RawMessage, len(ids))
	for _, o := range out.List {
		var id string
		if json.Unmarshal(o["id"], &id) != nil || !slices.Contains(ids, id) {
			return nil, fmt.Errorf("the Stalwart management API answered with another %s", object)
		}
		delete(o, "id")
		objects[id] = o
	}
	// An object removed between the two calls is missing here too. The next
	// reconcile lists again.
	if len(objects) != len(ids) {
		return nil, fmt.Errorf("the Stalwart management API did not return every %s", object)
	}
	return objects, nil
}

// CreateObject creates an object of type object with the given properties.
func (c *Client) CreateObject(ctx context.Context, object string, properties map[string]any) error {
	if err := CheckObject(object); err != nil {
		return err
	}
	var out struct {
		Created    map[string]json.RawMessage `json:"created"`
		NotCreated map[string]json.RawMessage `json:"notCreated"`
	}
	args := map[string]any{"create": map[string]any{createID: properties}}
	if err := c.call(ctx, "x:"+object+"/set", args, &out); err != nil {
		return err
	}
	e, refused := out.NotCreated[createID]
	confirmed := hasID(out.Created[createID])
	switch {
	case refused && !confirmed:
		return setError(e)
	case confirmed && !refused:
		return nil
	}
	return &AnswerError{Reason: fmt.Sprintf("the Stalwart management API did not confirm the creation of %s", object)}
}

// hasID reports whether created, an entry of a /set answer, has an ID: an
// entry without one confirms nothing.
func hasID(created json.RawMessage) bool {
	var o struct {
		ID string `json:"id"`
	}
	return json.Unmarshal(created, &o) == nil && o.ID != ""
}

// UpdateObject sets the given properties of the object of type object with
// this ID, SingletonID for a singleton. Each value replaces the property's
// whole value.
func (c *Client) UpdateObject(ctx context.Context, object, id string, properties map[string]any) error {
	if err := CheckObject(object); err != nil {
		return err
	}
	if len(properties) == 0 {
		return nil
	}
	var out struct {
		Updated    map[string]json.RawMessage `json:"updated"`
		NotUpdated map[string]json.RawMessage `json:"notUpdated"`
	}
	args := map[string]any{"update": map[string]any{id: properties}}
	if err := c.call(ctx, "x:"+object+"/set", args, &out); err != nil {
		return err
	}
	e, refused := out.NotUpdated[id]
	ack, updated := out.Updated[id]
	switch {
	case refused && !updated:
		return setError(e)
	case updated && !refused && acknowledges(ack):
		return nil
	}
	// An answer that neither confirms nor refuses the update, does both, or
	// confirms it with something else than null or an object, says nothing,
	// and may follow a stored one.
	reason := fmt.Sprintf("the Stalwart management API did not confirm the update of %s", object)
	return &AnswerError{Reason: reason}
}

// ReloadSettings asks the server to apply its stored settings, as the
// ReloadSettings action does. A server keeps serving its old settings until
// they are reloaded.
func (c *Client) ReloadSettings(ctx context.Context) error {
	var out struct {
		Created    map[string]json.RawMessage `json:"created"`
		NotCreated map[string]json.RawMessage `json:"notCreated"`
	}
	args := map[string]any{"create": map[string]any{reloadID: map[string]any{"@type": "ReloadSettings"}}}
	if err := c.call(ctx, "x:Action/set", args, &out); err != nil {
		return err
	}
	if e, ok := out.NotCreated[reloadID]; ok {
		return setError(e)
	}
	if !hasID(out.Created[reloadID]) {
		return &AnswerError{Reason: "the Stalwart management API did not confirm the settings reload"}
	}
	return nil
}
