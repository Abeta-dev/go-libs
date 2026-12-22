// SPDX-License-Identifier: MIT

package configlayer

import "slices"

// DefaultLayerName is reported as Resolution.WinningLayer when no non-nil layer
// overrides a rule's default value.
const DefaultLayerName = "default"

// MergePolicy defines how multiple non-nil configuration layers combine.
type MergePolicy int

const (
	// PolicyLastWins selects the value from the last non-nil layer in evaluation order.
	PolicyLastWins MergePolicy = iota
	// PolicyMostRestrictiveMin selects the minimum value across non-nil layers.
	PolicyMostRestrictiveMin
	// PolicyMostRestrictiveMax selects the maximum value across non-nil layers.
	PolicyMostRestrictiveMax
	// PolicyMostRestrictiveAND selects false if any non-nil layer specifies false.
	PolicyMostRestrictiveAND
	// PolicyMostRestrictiveOR selects true if any non-nil layer specifies true.
	PolicyMostRestrictiveOR
	// PolicyPositiveCap selects the tightest positive upper cap across non-nil
	// numeric layers. Zero (or non-positive) values represent unlimited / no cap:
	// a non-positive candidate never relaxes an active positive cap, a positive
	// candidate replaces an unlimited state, and when both values are positive the
	// strictly smaller cap wins (ties preserve earlier layer provenance). Resolved
	// values are guaranteed non-negative: any negative value (including from
	// negative rule defaults or negative clamping bounds) is clamped to zero
	// (Clamped = true). As with all numeric policies, rule.Default is used only
	// when every layer is nil; callers enforcing an immutable baseline cap should
	// pass it as the earliest Layer.
	PolicyPositiveCap
)

// String returns a human-readable identifier for p.
func (p MergePolicy) String() string {
	switch p {
	case PolicyLastWins:
		return "last_wins"
	case PolicyMostRestrictiveMin:
		return "most_restrictive_min"
	case PolicyMostRestrictiveMax:
		return "most_restrictive_max"
	case PolicyMostRestrictiveAND:
		return "most_restrictive_and"
	case PolicyMostRestrictiveOR:
		return "most_restrictive_or"
	case PolicyPositiveCap:
		return "positive_cap"
	default:
		return "unknown"
	}
}

// IntRule defines resolution defaults, clamping bounds, and merge semantics for
// an integer configuration key. When both Min and Max are zero, clamping is disabled.
type IntRule struct {
	Key     string
	Default int
	Min     int
	Max     int
	Policy  MergePolicy
}

// Int64Rule defines resolution defaults, clamping bounds, and merge semantics for
// a 64-bit integer configuration key. When both Min and Max are zero, clamping is disabled.
type Int64Rule struct {
	Key     string
	Default int64
	Min     int64
	Max     int64
	Policy  MergePolicy
}

// BoolRule defines resolution defaults and merge semantics for a boolean
// configuration key.
type BoolRule struct {
	Key     string
	Default bool
	Policy  MergePolicy
}

// StringRule defines resolution defaults, optional allowlist constraints, and
// merge semantics for a string configuration key. When Allowed is non-empty,
// layer values not present in Allowed are rejected (marking Clamped = true) and
// ordered policies (PolicyMostRestrictiveMin / PolicyMostRestrictiveMax) rank
// values by their index in Allowed.
type StringRule struct {
	Key     string
	Default string
	Allowed []string
	Policy  MergePolicy
}

// Layer represents a single named configuration source holding an optional typed value.
type Layer[T any] struct {
	Name  string
	Value *T
}

// Resolution captures the resolved configuration value, the layer that won,
// and whether clamping or allowlist enforcement adjusted or rejected a value.
type Resolution[T any] struct {
	Value        T
	WinningLayer string
	Clamped      bool
}

type signedInt interface {
	~int | ~int64
}

// ResolveInt evaluates layers against rule using rule.Policy and applies hard
// [Min, Max] clamping when bounds are configured. rule.Default is used only
// when no non-nil layer is supplied.
func ResolveInt(rule IntRule, layers ...Layer[int]) Resolution[int] {
	return resolveOrdered(rule.Default, rule.Min, rule.Max, rule.Policy, layers)
}

// ResolveInt64 evaluates layers against rule using rule.Policy and applies hard
// [Min, Max] clamping when bounds are configured. rule.Default is used only
// when no non-nil layer is supplied.
func ResolveInt64(rule Int64Rule, layers ...Layer[int64]) Resolution[int64] {
	return resolveOrdered(rule.Default, rule.Min, rule.Max, rule.Policy, layers)
}

func resolveOrdered[T signedInt](def, minVal, maxVal T, policy MergePolicy, layers []Layer[T]) Resolution[T] {
	val := def
	winner := DefaultLayerName
	hasValue := false

	for _, layer := range layers {
		if layer.Value == nil {
			continue
		}
		candidate := *layer.Value
		if !hasValue {
			val = candidate
			winner = layer.Name
			hasValue = true
			continue
		}
		if shouldAdoptOrdered(policy, val, candidate) {
			val = candidate
			winner = layer.Name
		}
	}

	clamped := false
	if minVal != 0 || maxVal != 0 {
		val, clamped = clampOrdered(val, minVal, maxVal)
	}
	if policy == PolicyPositiveCap && val < 0 {
		val = 0
		clamped = true
	}
	return Resolution[T]{
		Value:        val,
		WinningLayer: winner,
		Clamped:      clamped,
	}
}

// ResolveBool evaluates layers against rule using rule.Policy.
func ResolveBool(rule BoolRule, layers ...Layer[bool]) Resolution[bool] {
	val := rule.Default
	winner := DefaultLayerName
	hasValue := false

	for _, layer := range layers {
		if layer.Value == nil {
			continue
		}
		candidate := *layer.Value
		if !hasValue {
			val = candidate
			winner = layer.Name
			hasValue = true
			continue
		}
		if shouldAdoptBool(rule.Policy, val, candidate) {
			val = candidate
			winner = layer.Name
		}
	}

	return Resolution[bool]{
		Value:        val,
		WinningLayer: winner,
	}
}

// ResolveString evaluates layers against rule using rule.Policy and optional
// rule.Allowed enforcement.
func ResolveString(rule StringRule, layers ...Layer[string]) Resolution[string] {
	val := rule.Default
	winner := DefaultLayerName
	hasValue := false
	clamped := false

	for _, layer := range layers {
		if layer.Value == nil {
			continue
		}
		candidate := *layer.Value
		if len(rule.Allowed) > 0 && !slices.Contains(rule.Allowed, candidate) {
			clamped = true
			continue
		}
		if !hasValue {
			val = candidate
			winner = layer.Name
			hasValue = true
			continue
		}
		if shouldAdoptString(rule.Policy, rule.Allowed, val, candidate) {
			val = candidate
			winner = layer.Name
		}
	}

	if len(rule.Allowed) > 0 && !slices.Contains(rule.Allowed, val) {
		val = rule.Allowed[0]
		clamped = true
	}

	return Resolution[string]{
		Value:        val,
		WinningLayer: winner,
		Clamped:      clamped,
	}
}

func shouldAdoptOrdered[T signedInt](policy MergePolicy, current, candidate T) bool {
	switch policy {
	case PolicyMostRestrictiveMin:
		return candidate < current
	case PolicyMostRestrictiveMax:
		return candidate > current
	case PolicyPositiveCap:
		if candidate <= 0 {
			return false
		}
		if current <= 0 {
			return true
		}
		return candidate < current
	default:
		return true
	}
}

func clampOrdered[T signedInt](val, minVal, maxVal T) (T, bool) {
	clamped := false
	if maxVal >= minVal {
		if val < minVal {
			val = minVal
			clamped = true
		}
		if val > maxVal {
			val = maxVal
			clamped = true
		}
		return val, clamped
	}
	if val < minVal {
		return minVal, true
	}
	return val, false
}

func shouldAdoptBool(policy MergePolicy, current, candidate bool) bool {
	switch policy {
	case PolicyMostRestrictiveAND:
		return !candidate && current
	case PolicyMostRestrictiveOR:
		return candidate && !current
	default:
		return true
	}
}

func shouldAdoptString(policy MergePolicy, allowed []string, current, candidate string) bool {
	switch policy {
	case PolicyMostRestrictiveMin:
		if len(allowed) > 0 {
			return slices.Index(allowed, candidate) < slices.Index(allowed, current)
		}
		return candidate < current
	case PolicyMostRestrictiveMax:
		if len(allowed) > 0 {
			return slices.Index(allowed, candidate) > slices.Index(allowed, current)
		}
		return candidate > current
	default:
		return true
	}
}
