// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package credhelper provides the subset of the Alibaba ACR helper API imported by Cosign.
package credhelper

import (
	"io"

	"github.com/docker/docker-credential-helpers/credentials"
)

// ACRHelper does not perform cloud credential discovery.
type ACRHelper struct{}

// NewACRHelper returns a helper that has no credentials.
func NewACRHelper() *ACRHelper { return &ACRHelper{} }

// WithLoggerOut returns the helper unchanged because it does not perform credential lookups.
func (h *ACRHelper) WithLoggerOut(io.Writer) *ACRHelper { return h }

// Get reports that no credentials are available.
func (*ACRHelper) Get(string) (string, string, error) {
	return "", "", credentials.NewErrCredentialsNotFound()
}
