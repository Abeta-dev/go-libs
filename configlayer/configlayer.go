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

// ResolveInt evaluates layers against rule using rule.Policy and applies hard
// [Min, Max] clamping when bounds are configured.
func ResolveInt(rule IntRule, layers ...Layer[int]) Resolution[int] {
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
		if shouldAdoptInt(rule.Policy, val, candidate) {
			val = candidate
			winner = layer.Name
		}
	}

	clamped := false
	if rule.Min != 0 || rule.Max != 0 {
		val, clamped = clampInt(val, rule.Min, rule.Max)
	}
	return Resolution[int]{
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

func shouldAdoptInt(policy MergePolicy, current, candidate int) bool {
	switch policy {
	case PolicyMostRestrictiveMin:
		return candidate < current
	case PolicyMostRestrictiveMax:
		return candidate > current
	default:
		return true
	}
}

func clampInt(val, minVal, maxVal int) (int, bool) {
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
