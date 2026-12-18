// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2023-Present the Maru Authors

package runner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/defenseunicorns/maru-runner/src/types"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	_ "k8s.io/client-go/plugin/pkg/client/auth" // Enable kubeconfig auth providers, as in kubectl.
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/util/jsonpath"
	"sigs.k8s.io/cli-utils/pkg/kstatus/status"
)

func waitForCluster(ctx context.Context, action types.ActionWaitCluster, env []string) error {
	kind := strings.ToLower(action.Kind)
	if kind == "" {
		return errors.New("cluster wait requires a resource kind")
	}
	if strings.TrimSpace(action.Identifier) == "" {
		return errors.New("cluster wait requires a resource name or label selector")
	}
	check, err := resourceCondition(action.Condition)
	if err != nil {
		return err
	}
	deleting := strings.EqualFold(action.Condition, "delete")
	loader := clientcmd.NewDefaultClientConfigLoadingRules()
	var execEnv []clientcmdapi.ExecEnvVar
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		if name == "KUBECONFIG" {
			loader.Precedence = filepath.SplitList(value)
			if len(loader.Precedence) == 0 {
				loader.Precedence = []string{clientcmd.RecommendedHomeFile}
			}
		}
		execEnv = append(execEnv, clientcmdapi.ExecEnvVar{Name: name, Value: value})
	}

	var discover *discovery.DiscoveryClient
	var client *dynamic.DynamicClient
	var resource dynamic.ResourceInterface
	namespace := action.Namespace
	var lastErr error
	err = wait.PollUntilContextCancel(ctx, waitInterval, true, func(ctx context.Context) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if discover == nil {
			cfg := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loader, nil)
			restConfig, err := cfg.ClientConfig()
			if clientcmd.IsEmptyConfig(err) {
				lastErr = err
				return false, nil // The kubeconfig may not have been created yet.
			}
			if err != nil {
				return false, err
			}
			if namespace == "" {
				namespace, _, err = cfg.Namespace()
				if err != nil {
					return false, err
				}
			}
			if restConfig.ExecProvider != nil {
				// Exec auth inherits the wait environment; explicit kubeconfig entries still win.
				restConfig.ExecProvider.Env = append(execEnv, restConfig.ExecProvider.Env...)
			}
			if restConfig.Proxy == nil {
				restConfig.Proxy = waitProxy(env)
			}
			if discover, err = discovery.NewDiscoveryClientForConfig(restConfig); err != nil {
				return false, err
			}
			if client, err = dynamic.NewForConfig(restConfig); err != nil {
				return false, err
			}
		}
		if resource == nil {
			groups, err := restmapper.GetAPIGroupResourcesWithContext(ctx, discover)
			if err != nil {
				lastErr = err
				return false, clusterProbeError(err)
			}
			if err := ctx.Err(); err != nil {
				return false, err
			}
			mapper := restmapper.NewDiscoveryRESTMapperWithContext(groups)
			mapping, err := resourceMapping(ctx, mapper, kind)
			if meta.IsNoMatchError(err) {
				mapping, err = resourceMapping(ctx, restmapper.NewShortcutExpanderWithContext(mapper, discover, nil), kind)
			}
			if meta.IsNoMatchError(err) {
				lastErr = err
				return false, nil // A CRD's API may not be registered yet.
			}
			if err != nil {
				return false, err
			}
			r := client.Resource(mapping.Resource)
			resource = r
			if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
				resource = r.Namespace(namespace)
			}
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		met, err := probeResource(ctx, resource, action.Identifier, deleting, check)
		lastErr = err
		if err != nil {
			return false, clusterProbeError(err)
		}
		return met, nil
	})
	if errors.Is(err, context.DeadlineExceeded) && lastErr != nil {
		return fmt.Errorf("%w (last Kubernetes error: %v)", err, lastErr)
	}
	return err
}

func probeResource(ctx context.Context, resource dynamic.ResourceInterface, identifier string, deleting bool, check func(*unstructured.Unstructured) (bool, error)) (bool, error) {
	if !strings.Contains(identifier, "=") {
		obj, err := resource.Get(ctx, identifier, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return deleting, nil
		}
		if err != nil {
			return false, err
		}
		return check(obj)
	}

	list, err := resource.List(ctx, metav1.ListOptions{LabelSelector: identifier})
	if err != nil {
		return false, err
	}
	if len(list.Items) == 0 {
		return deleting, nil
	}
	allMet := true
	for _, obj := range list.Items {
		met, err := check(&obj)
		if err != nil {
			return false, err
		}
		allMet = allMet && met
	}
	return allMet, nil
}

func clusterProbeError(err error) error {
	var networkErr net.Error
	if errors.As(err, &networkErr) || apierrors.IsServerTimeout(err) || apierrors.IsServiceUnavailable(err) ||
		apierrors.IsTimeout(err) || apierrors.IsTooManyRequests(err) || apierrors.IsInternalError(err) {
		return nil
	}
	return err
}

// resourceMapping combines Kubernetes' schema parsers and RESTMapper for kubectl-style names.
// The equivalent resolver in cli-runtime is private to resource.Builder.
func resourceMapping(ctx context.Context, mapper meta.RESTMapperWithContext, kind string) (*meta.RESTMapping, error) {
	gvr, gr := schema.ParseResourceArg(kind)
	if gvr != nil {
		if gvk, err := mapper.KindForWithContext(ctx, *gvr); err == nil {
			return mapper.RESTMappingWithContext(ctx, gvk.GroupKind(), gvk.Version)
		}
	}
	if gvk, err := mapper.KindForWithContext(ctx, gr.WithVersion("")); err == nil {
		return mapper.RESTMappingWithContext(ctx, gvk.GroupKind(), gvk.Version)
	}
	gvk, gk := schema.ParseKindArg(kind)
	if gvk != nil {
		if mapping, err := mapper.RESTMappingWithContext(ctx, gvk.GroupKind(), gvk.Version); err == nil {
			return mapping, nil
		}
	}
	return mapper.RESTMappingWithContext(ctx, gk)
}

func resourceCondition(condition string) (func(*unstructured.Unstructured) (bool, error), error) {
	switch strings.ToLower(condition) {
	case "":
		// Use the same resource readiness rules as Zarf without running a separate watcher.
		return func(obj *unstructured.Unstructured) (bool, error) {
			result, err := status.Compute(obj)
			if err != nil {
				return false, err
			}
			if result.Status == status.FailedStatus {
				return false, fmt.Errorf("%s %q failed: %s", obj.GetKind(), obj.GetName(), result.Message)
			}
			return result.Status == status.CurrentStatus, nil
		}, nil
	case "create", "exist", "exists":
		return func(*unstructured.Unstructured) (bool, error) { return true, nil }, nil
	case "delete":
		return func(*unstructured.Unstructured) (bool, error) { return false, nil }, nil
	}
	if strings.HasPrefix(strings.TrimLeft(condition, "'\""), "{") {
		end := strings.LastIndexByte(condition, '}')
		if end < 0 {
			return nil, fmt.Errorf("invalid JSONPath condition %q", condition)
		}
		expr := strings.TrimLeft(condition[:end+1], "'\"")
		value, ok := strings.CutPrefix(strings.TrimLeft(condition[end+1:], "'\""), "=")
		if !ok {
			return nil, fmt.Errorf("JSONPath condition %q requires an expected value", condition)
		}
		value = strings.Trim(value, "'\"")
		path := jsonpath.New("wait").AllowMissingKeys(true)
		if err := path.Parse(expr); err != nil {
			return nil, fmt.Errorf("invalid JSONPath condition: %w", err)
		}
		return func(obj *unstructured.Unstructured) (bool, error) {
			results, err := path.FindResults(obj.Object)
			if err != nil || len(results) == 0 || len(results[0]) == 0 {
				return false, err
			}
			if len(results) != 1 || len(results[0]) != 1 {
				return false, errors.New("JSONPath condition must match a single value")
			}
			result := results[0][0].Interface()
			switch result.(type) {
			case map[string]any, []any:
				return false, errors.New("JSONPath condition must match a scalar value")
			}
			return strings.TrimSpace(fmt.Sprint(result)) == strings.TrimSpace(value), nil
		}, nil
	}

	name, status, ok := strings.Cut(condition, "=")
	if !ok {
		status = "True"
	}
	return func(obj *unstructured.Unstructured) (bool, error) {
		conditions, _, err := unstructured.NestedSlice(obj.Object, "status", "conditions")
		if err != nil {
			return false, err
		}
		for _, item := range conditions {
			c, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ, _, _ := unstructured.NestedString(c, "type")
			if !strings.EqualFold(typ, name) {
				continue
			}
			observed, found, _ := unstructured.NestedInt64(c, "observedGeneration")
			if !found {
				observed, found, _ = unstructured.NestedInt64(obj.Object, "status", "observedGeneration")
			}
			if found && observed < obj.GetGeneration() {
				return false, nil
			}
			actual, _, _ := unstructured.NestedString(c, "status")
			return strings.EqualFold(actual, status), nil
		}
		return false, nil
	}, nil
}
