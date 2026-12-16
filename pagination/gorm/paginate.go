// Package gormpage applies pagination and sorting to GORM queries.
package gormpage

import (
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/TTWShell/zodiac-core/pagination"
)

// ErrUnsupportedQuery indicates raw SQL or a query that needs its own count.
var ErrUnsupportedQuery = errors.New("gormpage: unsupported query")

// Paginate counts and fetches rows using GORM Count and Find. Each joined row
// counts separately. Supply filters and a stable order. Existing limits and
// offsets are replaced. GORM evaluates pending scopes for each statement.
//
// For projections, groups, distinct results, preloads or locks, count
// and fetch in the repository using [pagination.Params.Offset] and
// [pagination.NewPage].
func Paginate[T any](query *gorm.DB, params pagination.Params) (pagination.Page[T], error) {
	page := pagination.NewPage[T](nil, 0, params)
	if err := params.Validate(); err != nil {
		return page, err
	}
	base, err := cloneQuery(query)
	if err != nil {
		return page, err
	}

	stmt := base.Statement
	if stmt.Distinct || len(stmt.Selects) > 0 || len(stmt.Preloads) > 0 {
		return page, fmt.Errorf("%w: pagination does not support Distinct, Select or Preload", ErrUnsupportedQuery)
	}
	for _, name := range []string{"SELECT", "GROUP BY", "FOR"} {
		if _, ok := stmt.Clauses[name]; ok {
			return page, fmt.Errorf("%w: %s requires a custom count", ErrUnsupportedQuery, name)
		}
	}
	if stmt.Model == nil {
		base = base.Model(new(T))
	}

	// Count and Find each start from the same unpaged filters.
	base = base.Limit(-1).Offset(-1).Session(&gorm.Session{})
	if err := base.Count(&page.Total).Error; err != nil {
		return page, err
	}
	offset, inRange, err := params.Offset(page.Total)
	if err != nil || !inRange {
		return page, err
	}

	err = base.Limit(params.Size).Offset(offset).Find(&page.Items).Error
	return page, err
}

func cloneQuery(query *gorm.DB) (*gorm.DB, error) {
	if query == nil {
		return nil, errors.New("gormpage: query is required")
	}
	if query.Error != nil {
		return nil, query.Error
	}
	// Materialize a pending NewDB reset before taking an independent session.
	base := query.Clauses().Session(&gorm.Session{Initialized: true})
	if base.Statement.SQL.Len() > 0 {
		return nil, fmt.Errorf("%w: raw SQL", ErrUnsupportedQuery)
	}
	return base, nil
}
