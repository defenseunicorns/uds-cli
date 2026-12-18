// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2023-Present the Maru Authors

package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/defenseunicorns/maru-runner/src/message"
	"github.com/defenseunicorns/maru-runner/src/types"
	"golang.org/x/net/http/httpproxy"
	"k8s.io/apimachinery/pkg/util/wait"
)

const waitInterval = time.Second

func describeWait(action types.ActionWait) (string, error) {
	switch {
	case action.Cluster != nil && action.Network == nil:
		c := action.Cluster
		target := c.Kind
		if c.Identifier != "" {
			target += " " + c.Identifier
		}
		if c.Namespace != "" {
			target += " in namespace " + c.Namespace
		}
		condition := c.Condition
		if condition == "" {
			condition = "ready"
		}
		return "cluster " + target + ": " + condition, nil
	case action.Network != nil && action.Cluster == nil:
		n := action.Network
		return fmt.Sprintf("network %s %s", strings.ToLower(n.Protocol), n.Address), nil
	default:
		return "", errors.New("wait action requires exactly one of cluster or network")
	}
}

func runWait(action types.ActionWait, description string, maxTotalSeconds *int, env []string) error {
	seconds := 300
	if maxTotalSeconds != nil {
		seconds = *maxTotalSeconds
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	spinner := message.NewProgressSpinner("Waiting for %q (timeout: %ds)", description, seconds)

	err := ctx.Err()
	if err == nil {
		if action.Cluster != nil {
			err = waitForCluster(ctx, *action.Cluster, env)
		} else {
			err = waitForNetwork(ctx, *action.Network, env)
		}
	}
	// Kubeconfig exec plugins run synchronously inside client-go and can return after the deadline.
	if deadlineErr := ctx.Err(); deadlineErr != nil && !errors.Is(err, deadlineErr) {
		err = errors.Join(deadlineErr, err)
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("wait for %q timed out after %d seconds: %w", description, seconds, err)
		} else {
			err = fmt.Errorf("wait for %q: %w", description, err)
		}
		spinner.Failf("Wait for %q failed", description)
		return err
	}
	spinner.Successf("Wait for %q succeeded", description)
	return nil
}

func waitForNetwork(ctx context.Context, action types.ActionWaitNetwork, env []string) error {
	protocol := strings.ToLower(action.Protocol)
	switch protocol {
	case "tcp":
		if _, port, err := net.SplitHostPort(action.Address); err != nil || port == "" {
			return errors.New("TCP wait requires a host:port address")
		}
		dialer := net.Dialer{Timeout: waitInterval}
		return wait.PollUntilContextCancel(ctx, waitInterval, true, func(ctx context.Context) (bool, error) {
			conn, err := dialer.DialContext(ctx, "tcp", action.Address)
			if err != nil {
				return false, nil // The endpoint may not be listening yet.
			}
			return true, conn.Close()
		})
	case "http", "https":
		code := action.Code
		if code == 0 {
			code = http.StatusOK
		}
		if code < 100 || code > 599 {
			return fmt.Errorf("invalid HTTP status code %d", code)
		}
		address := action.Address
		if !strings.Contains(address, "://") {
			address = protocol + "://" + address
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return err
		}
		if req.URL.Scheme != protocol || req.URL.Hostname() == "" {
			return fmt.Errorf("expected a %s address", protocol)
		}
		client := &http.Client{Timeout: waitInterval}
		if proxy := waitProxy(env); proxy != nil {
			base, ok := http.DefaultTransport.(*http.Transport)
			if !ok {
				return errors.New("cannot apply wait proxy settings to a custom HTTP transport")
			}
			transport := base.Clone()
			transport.Proxy = proxy
			client.Transport = transport
			defer transport.CloseIdleConnections()
		}
		return wait.PollUntilContextCancel(ctx, waitInterval, true, func(context.Context) (bool, error) {
			resp, err := client.Do(req)
			if err != nil {
				return false, nil // The endpoint may not be serving yet.
			}
			return resp.StatusCode == code, resp.Body.Close()
		})
	default:
		return fmt.Errorf("unsupported wait protocol %q", action.Protocol)
	}
}

// waitProxy returns a per-wait proxy resolver only when the task supplies an override.
func waitProxy(env []string) func(*http.Request) (*url.URL, error) {
	overrides := map[string]string{}
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch name {
		case "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD":
			overrides[name] = value
		}
	}
	if len(overrides) == 0 {
		return nil
	}
	getenv := func(name string) string {
		if value, ok := overrides[name]; ok {
			return value
		}
		return os.Getenv(name)
	}
	// Match Go's lookup in the effective environment: prefer the uppercase spelling when non-empty.
	config := httpproxy.Config{
		HTTPProxy:  cmp.Or(getenv("HTTP_PROXY"), getenv("http_proxy")),
		HTTPSProxy: cmp.Or(getenv("HTTPS_PROXY"), getenv("https_proxy")),
		NoProxy:    cmp.Or(getenv("NO_PROXY"), getenv("no_proxy")),
		CGI:        getenv("REQUEST_METHOD") != "",
	}
	proxy := config.ProxyFunc()
	return func(req *http.Request) (*url.URL, error) { return proxy(req.URL) }
}
