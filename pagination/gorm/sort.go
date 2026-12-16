package gormpage

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/TTWShell/zodiac-core/pagination"
)

// ErrUnsupportedQuery indicates that ApplySort cannot replace the order in raw SQL.
var ErrUnsupportedQuery = errors.New("gormpage: unsupported query")

var columnName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*(\.[a-zA-Z_][a-zA-Z0-9_]*)?$`)

// ApplySort maps public sort fields to allowed columns such as "name" or
// "users.name". Missing defaults are appended as tie-breakers. The resulting
// order replaces an existing ORDER BY. With no fields or defaults the existing
// order is preserved. GORM runs pending scopes when the query executes.
func ApplySort(query *gorm.DB, raw []string, allowed map[string]string, defaultSort ...pagination.SortField) (*gorm.DB, error) {
	fields, err := pagination.ResolveSort(raw, allowed, defaultSort...)
	if err != nil {
		return nil, err
	}
	base, err := cloneQuery(query)
	if err != nil {
		return nil, err
	}
	if base.Statement.SQL.Len() > 0 {
		return nil, fmt.Errorf("%w: raw SQL", ErrUnsupportedQuery)
	}
	if len(fields) == 0 {
		return base, nil
	}

	columns := make([]clause.OrderByColumn, len(fields))
	for i, field := range fields {
		if !columnName.MatchString(field.Field) {
			return nil, fmt.Errorf("gormpage: invalid column identifier %q", field.Field)
		}
		col := clause.Column{Name: field.Field}
		if table, name, ok := strings.Cut(field.Field, "."); ok {
			col = clause.Column{Table: table, Name: name}
		}
		columns[i] = clause.OrderByColumn{
			Column:  col,
			Desc:    field.Direction == pagination.SortDesc,
			Reorder: i == 0,
		}
	}
	return base.Order(clause.OrderBy{Columns: columns}), nil
}
