// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package controller registers every controller of provider-stalwart.
package controller

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/controller/config"
	"github.com/devantler-tech/provider-stalwart/internal/controller/setting"
)

// SetupGated adds every Stalwart controller to the manager. Managed
// resource controllers start once their CRD is established (safe-start).
func SetupGated(mgr ctrl.Manager, o controller.Options, s stalwart.Settings) error {
	if err := config.Setup(mgr, o); err != nil {
		return err
	}
	for _, setup := range []func(ctrl.Manager, controller.Options, stalwart.Settings) error{
		setting.SetupGated,
	} {
		if err := setup(mgr, o, s); err != nil {
			return err
		}
	}
	return nil
}
