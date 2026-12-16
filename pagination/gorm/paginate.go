// Package gormpage applies pagination and sorting to GORM queries.
package gormpage

import (
	"errors"
	"math"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/TTWShell/zodiac-core/pagination"
)

// Paginate counts the rows of the query and fetches one page. Supply filters
// and a stable order. Each joined row or group counts separately. GORM runs
// pending scopes for each statement, so use only repeatable filter scopes.
//
// Both pagination helpers replace GORM limits and offsets. For db.Raw, supply
// a single ordered, read-only SELECT without pagination or locking clauses.
// Paginate wraps raw SQL as-is when counting, keeping any ORDER BY in the
// subquery; for large raw result sets, prefer [PaginateCursor] or a separate
// count query with [pagination.Params.Offset].
func Paginate[T any](query *gorm.DB, params pagination.Params) (pagination.Page[T], error) {
	page := pagination.NewPage[T](nil, 0, params)
	if err := params.Validate(); err != nil {
		return page, err
	}
	base, err := pageQuery(query)
	if err != nil {
		return page, err
	}
	if err := countRows[T](base, &page.Total); err != nil {
		return page, err
	}
	offset, inRange, err := params.Offset(page.Total)
	if err != nil || !inRange {
		return page, err
	}
	err = findPage(base, params.Size, offset, &page.Items)
	return page, err
}

// PaginateCursor fetches up to size+1 rows without counting or skipping rows.
// Order the query by a unique key and apply the previous cursor's exclusive
// boundary before calling. cursorOf extracts the next cursor from the last
// returned item only when another row exists.
func PaginateCursor[T any, C pagination.Cursor](query *gorm.DB, size int, cursorOf func(T) C) (pagination.CursorPage[T, C], error) {
	empty := pagination.NewCursorPage[T, C](nil, size, nil)
	if size < 1 || size == math.MaxInt {
		return empty, errors.New("gormpage: invalid cursor page size")
	}
	if cursorOf == nil {
		return empty, errors.New("gormpage: cursor function is required")
	}
	base, err := pageQuery(query)
	if err != nil {
		return empty, err
	}
	var items []T
	if err := findPage(base, size+1, 0, &items); err != nil {
		return empty, err
	}
	var next *C
	if len(items) > size {
		items = items[:size:size]
		cursor := cursorOf(items[size-1])
		next = &cursor
	}
	return pagination.NewCursorPage(items, size, next), nil
}

func cloneQuery(query *gorm.DB) (*gorm.DB, error) {
	if query == nil {
		return nil, errors.New("gormpage: query is required")
	}
	if query.Error != nil {
		return nil, query.Error
	}
	// Materialize a pending NewDB reset before taking an independent session.
	return query.Clauses().Session(&gorm.Session{Initialized: true}), nil
}

func pageQuery(query *gorm.DB) (*gorm.DB, error) {
	base, err := cloneQuery(query)
	if err != nil {
		return nil, err
	}
	stmt := base.Statement
	delete(stmt.Clauses, "LIMIT") // GORM stores both LIMIT and OFFSET here.
	if sql := strings.TrimSpace(stmt.SQL.String()); strings.HasSuffix(sql, ";") {
		stmt.SQL.Reset()
		stmt.SQL.WriteString(strings.TrimSuffix(sql, ";"))
	}
	return base, nil
}

func countRows[T any](base *gorm.DB, total *int64) error {
	// Build the same projection as Find, including GORM's automatic DTO
	// selection. Counting a selected nullable column would skip its NULLs.
	inner := base.Session(&gorm.Session{DryRun: true, Initialized: true, Logger: logger.Discard})
	inner.Statement.Preloads = nil
	delete(inner.Statement.Clauses, "ORDER BY")
	delete(inner.Statement.Clauses, "FOR")
	inner = inner.Find(new([]T))
	if inner.Error != nil {
		return inner.Error
	}

	// The SQL already has dialect-specific placeholders. Passing it back to
	// Raw or Table as a template could rebind literal '?' and JSON operators.
	count := base.Session(&gorm.Session{NewDB: true, Initialized: true})
	count.Statement.SQL.WriteString("SELECT COUNT(*) FROM (\n")
	count.Statement.SQL.WriteString(inner.Statement.SQL.String())
	count.Statement.SQL.WriteString("\n) AS page_rows")
	count.Statement.Vars = inner.Statement.Vars
	return count.Find(total).Error
}

func findPage[T any](base *gorm.DB, limit, offset int, items *[]T) error {
	page := base.Limit(limit).Offset(offset)
	if stmt := page.Statement; stmt.SQL.Len() > 0 {
		// Raw SQL bypasses GORM's clause builder. Append only the new bound
		// pagination parameters, keeping the original SQL and bindings intact.
		stmt.SQL.WriteByte('\n')
		stmt.Build("LIMIT")
	}
	return page.Find(items).Error
}
