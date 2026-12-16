package gormpage_test

import (
	"errors"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/TTWShell/zodiac-core/pagination"
	gormpage "github.com/TTWShell/zodiac-core/pagination/gorm"
)

type sortSample struct {
	ID   int64
	Name string
}

func newDryRunDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open("dbname=test"), &gorm.Config{
		DryRun:               true,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return db
}

func renderSQL(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var rows []sortSample
	result := db.Find(&rows)
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	return result.Statement.SQL.String()
}

func TestApplySortSQL(t *testing.T) {
	db := newDryRunDB(t)
	allowed := map[string]string{"id": "id", "name": "name", "created_at": "users.created_at"}
	defaults := []pagination.SortField{{Field: "id"}}

	for _, tc := range []struct {
		name     string
		raw      []string
		defaults []pagination.SortField
		want     string
	}{
		{"keep existing order", nil, nil, "name DESC"},
		{"default ascending", nil, defaults, `"id"`},
		{"requested order wins", []string{"id:desc"}, defaults, `"id" DESC`},
		{"leading minus shorthand", []string{"-name", "-created_at"}, defaults, `"name" DESC,"users"."created_at" DESC,"id"`},
		{"multiple fields with tie-breaker", []string{"name:asc", "created_at:desc"}, defaults, `"name","users"."created_at" DESC,"id"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := db.Table("users").Order("name DESC")
			sorted, err := gormpage.ApplySort(base, tc.raw, allowed, tc.defaults...)
			if err != nil {
				t.Fatal(err)
			}
			_, order, _ := strings.Cut(renderSQL(t, sorted), " ORDER BY ")
			if order != tc.want {
				t.Fatalf("ORDER BY %q, want %q", order, tc.want)
			}
			if sql := renderSQL(t, base); !strings.HasSuffix(sql, " ORDER BY name DESC") {
				t.Fatalf("original query changed: %s", sql)
			}
		})
	}
}

func TestApplySortDefersFilterScope(t *testing.T) {
	calls := 0
	base := newDryRunDB(t).Model(&sortSample{}).Scopes(func(q *gorm.DB) *gorm.DB {
		calls++
		return q.Where("name = ?", "Ada")
	})
	sorted, err := gormpage.ApplySort(base, []string{"id"}, map[string]string{"id": "id"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("ApplySort ran the filter scope")
	}
	sql := renderSQL(t, sorted)
	if calls != 1 || !strings.Contains(sql, `WHERE name = $1 ORDER BY "id"`) {
		t.Fatalf("Find ran the filter %d times, SQL = %s", calls, sql)
	}
}

func TestApplySortValidation(t *testing.T) {
	db := newDryRunDB(t)
	allowed := map[string]string{"id": "id", "name": "name"}

	if _, err := gormpage.ApplySort(nil, nil, allowed); err == nil {
		t.Fatal("accepted nil query")
	}
	prior := errors.New("prior error")
	bad := db.Model(&sortSample{})
	bad.AddError(prior)
	if _, err := gormpage.ApplySort(bad, nil, allowed); !errors.Is(err, prior) {
		t.Fatalf("got %v, want prior error", err)
	}
	if _, err := gormpage.ApplySort(db.Raw("SELECT * FROM sort_samples"), []string{"id"}, allowed); !errors.Is(err, gormpage.ErrUnsupportedQuery) {
		t.Fatalf("raw SQL: got %v, want ErrUnsupportedQuery", err)
	}

	if _, err := gormpage.ApplySort(db, []string{"password"}, allowed); !errors.Is(err, pagination.ErrInvalidSort) {
		t.Fatalf("unknown field: got %v, want ErrInvalidSort", err)
	}
	for _, column := range []string{"", "id; DROP TABLE users", "a.b.c", ".id", "users.", "1bad", "users.1bad"} {
		if _, err := gormpage.ApplySort(db, []string{"id"}, map[string]string{"id": column}); err == nil || errors.Is(err, pagination.ErrInvalidSort) {
			t.Fatalf("column %q: got %v, want configuration error", column, err)
		}
	}
}
