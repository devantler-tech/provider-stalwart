// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CheckExternalName returns an error, the format msg of want, when mg has an
// external name that is not want. Every kind's external name is the name its
// spec holds, which Create records, so an annotation that names something
// else must not be acted on.
func CheckExternalName(mg metav1.Object, want, msg string) error {
	if name := meta.GetExternalName(mg); name != "" && name != want {
		return errors.Errorf(msg, want)
	}
	return nil
}
