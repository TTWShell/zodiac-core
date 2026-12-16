package pagination

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidSort indicates that a sort query parameter is malformed,
// contains duplicate fields, uses an unknown direction, or references
// a field outside the caller's whitelist.
var ErrInvalidSort = errors.New("pagination: invalid sort parameter")

// SortDirection is ascending or descending sort order.
type SortDirection string

const (
	SortAsc  SortDirection = "asc"
	SortDesc SortDirection = "desc"
)

// SortParams supplies repeated sort expressions such as
// sort=name:asc&sort=created_at:desc.
type SortParams struct {
	Sort []string `query:"sort,explode"`
}

// SortField represents a sort field and direction.
type SortField struct {
	Field     string
	Direction SortDirection
}

// ParseSort parses sort expressions of the form "field", "-field", "field:asc",
// or "field:desc" (direction is case-insensitive). Omitting the direction
// defaults to [SortAsc], and a leading "-" denotes [SortDesc]. Mixing "-" with
// a ":direction" suffix, duplicate fields, and malformed entries return an
// error wrapping [ErrInvalidSort].
func ParseSort(raw []string) ([]SortField, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	fields := make([]SortField, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		if item == "" || strings.TrimSpace(item) != item {
			return nil, fmt.Errorf("%w: invalid expression %q", ErrInvalidSort, item)
		}
		field, dirRaw, hasColon := strings.Cut(item, ":")
		field, hasMinus := strings.CutPrefix(field, "-")
		if hasMinus && hasColon {
			return nil, fmt.Errorf("%w: invalid expression %q", ErrInvalidSort, item)
		}
		if field == "" || strings.TrimSpace(field) != field || strings.HasPrefix(field, "-") {
			return nil, fmt.Errorf("%w: invalid field in %q", ErrInvalidSort, item)
		}
		if hasColon && strings.Contains(dirRaw, ":") {
			return nil, fmt.Errorf("%w: invalid expression %q", ErrInvalidSort, item)
		}
		dir := SortAsc
		if hasMinus {
			dir = SortDesc
		} else if hasColon {
			switch strings.ToLower(dirRaw) {
			case string(SortAsc):
				dir = SortAsc
			case string(SortDesc):
				dir = SortDesc
			default:
				return nil, fmt.Errorf("%w: invalid direction %q", ErrInvalidSort, dirRaw)
			}
		}
		if _, dup := seen[field]; dup {
			return nil, fmt.Errorf("%w: duplicate field %q", ErrInvalidSort, field)
		}
		seen[field] = struct{}{}
		fields = append(fields, SortField{Field: field, Direction: dir})
	}
	return fields, nil
}

// ResolveSort maps public sort fields to names in allowed. It appends missing
// defaults in order, using ascending order for defaults without a direction.
// Only client input errors wrap ErrInvalidSort.
func ResolveSort(raw []string, allowed map[string]string, defaults ...SortField) ([]SortField, error) {
	fields, err := ParseSort(raw)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(fields)+len(defaults))
	for i, f := range fields {
		name, ok := allowed[f.Field]
		if !ok {
			return nil, fmt.Errorf("%w: unsupported field %q", ErrInvalidSort, f.Field)
		}
		seen[f.Field] = true
		fields[i].Field = name
	}
	for _, f := range defaults {
		name, ok := allowed[f.Field]
		if f.Field == "" || !ok {
			return nil, fmt.Errorf("pagination: invalid default sort field %q", f.Field)
		}
		if f.Direction == "" {
			f.Direction = SortAsc
		}
		if f.Direction != SortAsc && f.Direction != SortDesc {
			return nil, fmt.Errorf("pagination: invalid default sort direction %q", f.Direction)
		}
		if !seen[f.Field] {
			fields = append(fields, SortField{Field: name, Direction: f.Direction})
			seen[f.Field] = true
		}
	}
	return fields, nil
}
