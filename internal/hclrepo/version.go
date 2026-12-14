package hclrepo

import (
	"fmt"
	"strconv"
	"strings"
)

// versionParts is a parsed semantic version. Missing parts are zero.
type versionParts struct {
	major, minor, patch int
	count               int
}

// OpenTofuSatisfiable reports whether the OpenTofu version satisfies the
// required_version constraint. Constraint syntax the parser does not know
// returns true together with an explanatory error, so an unparsed constraint
// never fails a check.
func OpenTofuSatisfiable(constraint, version string) (bool, error) {
	trimmed := strings.TrimSpace(constraint)
	if trimmed == "" {
		return true, nil
	}
	current, err := parseVersion(version)
	if err != nil {
		return true, fmt.Errorf("parse OpenTofu version %q: %w", version, err)
	}
	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		ok, err := satisfiesPart(part, current)
		if err != nil {
			return true, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func satisfiesPart(part string, current versionParts) (bool, error) {
	operator, operand := splitOperator(part)
	if operator == "" {
		return true, fmt.Errorf("unsupported version constraint %q", part)
	}
	target, err := parseVersion(operand)
	if err != nil {
		return true, fmt.Errorf("unsupported version constraint %q: %w", part, err)
	}
	switch operator {
	case ">=":
		return compare(current, target) >= 0, nil
	case "<=":
		return compare(current, target) <= 0, nil
	case ">":
		return compare(current, target) > 0, nil
	case "<":
		return compare(current, target) < 0, nil
	case "=":
		return compare(current, target) == 0, nil
	case "~>":
		return pessimistic(current, target)
	default:
		return true, fmt.Errorf("unsupported version constraint %q", part)
	}
}

// pessimistic implements the ~> operator: the leftmost specified segment is
// pinned and the rest may grow.
func pessimistic(current, target versionParts) (bool, error) {
	if compare(current, target) < 0 {
		return false, nil
	}
	if target.count >= 3 {
		upper := versionParts{major: target.major, minor: target.minor + 1, patch: 0, count: 3}
		return compare(current, upper) < 0, nil
	}
	upper := versionParts{major: target.major + 1, minor: 0, patch: 0, count: 3}
	return compare(current, upper) < 0, nil
}

func splitOperator(part string) (string, string) {
	for _, operator := range []string{">=", "<=", "~>", ">", "<", "="} {
		if rest, ok := strings.CutPrefix(part, operator); ok {
			return operator, strings.TrimSpace(rest)
		}
	}
	return "", part
}

func parseVersion(text string) (versionParts, error) {
	fields := strings.Split(strings.TrimSpace(text), ".")
	if len(fields) == 0 || len(fields) > 3 {
		return versionParts{}, fmt.Errorf("invalid version %q", text)
	}
	parts := versionParts{count: len(fields)}
	for i, field := range fields {
		number, err := strconv.Atoi(field)
		if err != nil {
			return versionParts{}, fmt.Errorf("invalid version %q", text)
		}
		switch i {
		case 0:
			parts.major = number
		case 1:
			parts.minor = number
		case 2:
			parts.patch = number
		}
	}
	return parts, nil
}

func compare(left, right versionParts) int {
	for _, pair := range [][2]int{
		{left.major, right.major},
		{left.minor, right.minor},
		{left.patch, right.patch},
	} {
		if pair[0] != pair[1] {
			if pair[0] < pair[1] {
				return -1
			}
			return 1
		}
	}
	return 0
}
