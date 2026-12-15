// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package zarf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
)

func TestRedactStandardLogsConcurrent(t *testing.T) {
	for _, first := range []int{0, 1} {
		t.Run(fmt.Sprint(first), func(t *testing.T) {
			var output bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&output)
			t.Cleanup(func() { log.SetOutput(previous) })
			started, done := make(chan struct{}, 2), make(chan struct{}, 2)
			release := []chan struct{}{make(chan struct{}), make(chan struct{})}
			for i, stop := range release {
				go func() {
					defer func() { done <- struct{}{} }()
					defer redactStandardLogs([]string{"shared-secret", fmt.Sprintf("secret-%d", i)})()
					started <- struct{}{}
					<-stop
					log.Print("shared-secret secret-0 secret-1 ordinary")
				}()
			}
			// Both calls enter before either returns; backend execution remains parallel.
			<-started
			<-started
			writer := log.Writer()
			restore := redactStandardLogs([]string{"shared-secret", "shared-secret"})
			if writer != log.Writer() {
				t.Error("duplicate secrets replaced the installed filter")
			}
			restore()
			close(release[first])
			<-done
			log.Print("shared-secret secret-0 secret-1 ordinary")
			close(release[1-first])
			<-done
			assert.Equal(t, 3, strings.Count(output.String(), "*** *** *** ordinary"))
			assert.NotContains(t, output.String(), "secret")
			require.Same(t, &output, log.Writer())
			log.Print("restored")
			assert.Contains(t, output.String(), "restored")
		})
	}
}

func TestRedactStandardLogsRestoresAfterPanic(t *testing.T) {
	previous := log.Writer()
	require.Panics(t, func() {
		redactor := backendLogRedactor{secrets: []string{"secret"}}
		_ = redactor.Run(nil, api.Package{}, nil, func() error { panic("backend failed") })
	})
	assert.Equal(t, previous, log.Writer())
}

func TestSensitiveLogValues(t *testing.T) {
	cfg := &UDSBundleConfig{
		Variables: bundleinternal.Variables{
			"private": bundleinternal.Variables{
				"items": []any{"", "secret", "secret-long", true, float64(42), nil},
				"typed": [2]any{[]map[string]any{{"token": "typed-value"}}, []float64{87654321}},
			},
			"public": "visible",
		},
		SensitiveVariables: map[string]bool{"private": true, "public": false},
	}
	ctx, scope := redact.WithScope(t.Context())
	scope.Add("private-arch")
	redactor := newBackendLogRedactor(ctx, DeployPackageOptions{Config: cfg})
	require.ElementsMatch(t, []string{
		"private-arch", "secret", "secret-long", "true", "42", "typed-value", "87654321", "8.7654321e+07",
	}, redactor.secrets)

	pkg := api.Package{Variables: []api.InteractiveVariable{ //nolint:staticcheck // Test v1alpha1 variable overrides.
		{Variable: api.Variable{Name: "TOKEN", Sensitive: true}, Default: "unused"},
		{Variable: api.Variable{Name: "PASSWORD", Sensitive: true}},
	}}
	overrides := map[string]string{"token": "lower", "PASSWORD": "upper", "PassWord": "mixed"}
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	const message = "secret-long secret true 42 private-arch typed-value visible lower upper mixed unused"
	const want = "*** *** *** *** *** *** visible *** *** *** unused"
	err := redactor.Run(nil, pkg, overrides, func() error {
		log.Print(message)
		return errors.New(message)
	})
	require.ErrorIs(t, err, ErrDeployPackage)
	require.ErrorContains(t, err, want)
	assert.Contains(t, output.String(), want)
	redactStandardLogs(nil)()
	assert.Same(t, &output, log.Writer())
}

func TestUnknownSensitiveValues(t *testing.T) {
	token := api.Variable{Name: "TOKEN", Sensitive: true}
	actions := []api.Action{{SetVariables: []api.Variable{token}}}
	onDeploy := func(set api.ActionSet) []api.Component {
		return []api.Component{{Actions: api.ComponentActions{OnDeploy: set}}}
	}
	images := api.Component{Images: []api.Image{{Name: "example/image:v1"}}}
	registry := api.Component{StateAccess: []api.StateAccessKey{api.StateAccessRegistryCredentials}}
	assert.False(t, hasRuntimeSecrets(api.Package{Components: []api.Component{images}}))
	for name, pkg := range map[string]api.Package{
		"generated": {Components: onDeploy(api.ActionSet{Before: actions})},
		"overwritten": {
			Components: onDeploy(api.ActionSet{After: actions}), //nolint:staticcheck // Test v1alpha1 after actions.
			Variables:  []api.InteractiveVariable{{Variable: token, Default: "initial"}},
		},
		"success": {Components: onDeploy(api.ActionSet{OnSuccess: actions})},
		"failure": {Components: onDeploy(api.ActionSet{OnFailure: actions})},
		"file": {Variables: []api.InteractiveVariable{{
			Variable: api.Variable{Name: "TOKEN", Sensitive: true, Type: api.FileVariableType}, Default: "token.txt",
		}}},
		"legacy chart":            {Components: []api.Component{{Charts: []api.Chart{{}}}}},
		"legacy file after state": {Components: []api.Component{images, {Files: []api.File{{}}}}},
		"registry template":       {APIVersion: v1beta1.APIVersion, Components: []api.Component{images, registry}},
	} {
		t.Run(name, func(t *testing.T) {
			err := backendLogRedactor{}.Run(nil, pkg, nil, func() error {
				return fmt.Errorf("runtime-secret: %w: %w", context.Canceled, context.DeadlineExceeded)
			})
			require.ErrorIs(t, err, ErrDeployPackage)
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assertRedactedErrorTree(t, err, "runtime-secret")
		})
	}
}
