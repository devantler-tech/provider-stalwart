// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package controllertest helps controller tests run against a fake Stalwart
// management API.
package controllertest

import (
	"testing"

	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
)

// Client starts a fake Stalwart management API and returns it with a client
// that uses its API key.
func Client(t *testing.T) (*stalwarttest.Server, *stalwart.Client) {
	t.Helper()
	srv := stalwarttest.New()
	t.Cleanup(srv.Close)
	c, err := stalwart.New(stalwart.Settings{ServerURL: srv.URL, AllowHTTP: true}, stalwarttest.Key)
	if err != nil {
		t.Fatalf("stalwart.New: %v", err)
	}
	return srv, c
}
