// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package ecr provides the subset of the ECR helper API imported by Cosign.
package ecr

import (
	"io"

	"github.com/docker/docker-credential-helpers/credentials"
)

// ECRHelper does not perform cloud credential discovery.
type ECRHelper struct{}

// Option configures an ECRHelper.
type Option func(*ECRHelper)

// WithLogger is a no-op because the helper does not perform credential lookups.
func WithLogger(io.Writer) Option { return func(*ECRHelper) {} }

// NewECRHelper returns a helper that has no credentials.
func NewECRHelper(opts ...Option) *ECRHelper {
	h := &ECRHelper{}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// Get reports that no credentials are available.
func (*ECRHelper) Get(string) (string, string, error) {
	return "", "", credentials.NewErrCredentialsNotFound()
}
