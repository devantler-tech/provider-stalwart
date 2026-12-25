// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Command fake-api serves the tests' fake Stalwart on port 8000, so that
// hack/first-use.sh can try the examples in a cluster without a mail server.
package main

import (
	"log"
	"net/http"
	"time"

	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
)

func main() {
	fake := stalwarttest.NewServer()
	// Differs from examples/setting.yaml, so that the provider has to change it.
	fake.Singletons["Http"]["usePermissiveCors"] = true
	// No listener yet, so that examples/setting-match.yaml creates one.
	fake.Keyed = map[string]map[string]map[string]any{"NetworkListener": {}}

	server := &http.Server{
		Addr:              ":8000",
		Handler:           fake.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Fatal(server.ListenAndServe())
}
