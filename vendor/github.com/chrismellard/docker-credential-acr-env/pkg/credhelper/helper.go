// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package credhelper provides the subset of the Azure ACR helper API imported by Cosign.
package credhelper

import (
	"errors"

	"github.com/docker/docker-credential-helpers/credentials"
)

type helper struct{}

// NewACRCredentialsHelper returns a helper that has no credentials.
func NewACRCredentialsHelper() credentials.Helper { return helper{} }

func (helper) Get(string) (string, string, error) {
	return "", "", credentials.NewErrCredentialsNotFound()
}

func (helper) Add(*credentials.Credentials) error { return errors.ErrUnsupported }
func (helper) Delete(string) error                { return errors.ErrUnsupported }
func (helper) List() (map[string]string, error)   { return nil, errors.ErrUnsupported }
