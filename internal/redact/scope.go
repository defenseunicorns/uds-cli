// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package redact

import (
	"context"
	"maps"
	"slices"
	"sync"
)

type scopeKey struct{}

// Scope tracks sensitive values discovered during one operation.
// Parallel hooks can register new values through nested bundle operations.
type Scope struct {
	mu      sync.RWMutex
	values  map[string]struct{}
	byFirst map[byte][]string
	rules   []textRule
}

func WithScope(ctx context.Context) (context.Context, *Scope) {
	s := Text(nil)
	return context.WithValue(ctx, scopeKey{}, s), s
}

func FromContext(ctx context.Context) *Scope {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(scopeKey{}).(*Scope)
	return s
}

func (s *Scope) Add(secrets ...string) {
	if s == nil || len(secrets) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	values := make([]string, 0, len(secrets)*len(s.rules))
	for _, value := range secrets {
		if _, seen := s.values[value]; value == "" || seen {
			continue
		}
		s.values[value] = struct{}{}
		values = append(values, value)
		for _, rule := range s.rules {
			values = rule(values, value)
		}
	}
	for _, secret := range values {
		s.byFirst[secret[0]] = append(s.byFirst[secret[0]], secret)
	}
}

func (s *Scope) Values() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Collect(maps.Keys(s.values))
}

func (s *Scope) replacer() textReplacer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.values) == 0 {
		return nil
	}
	return s
}
