package gormpage_test

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/TTWShell/zodiac-core/pagination"
	gormpage "github.com/TTWShell/zodiac-core/pagination/gorm"
)

type pageUser struct {
	ID        int
	Name      string
	Team      string
	Active    bool
	DeletedAt gorm.DeletedAt
}

func params(page, size int) pagination.Params {
	return pagination.Params{Page: page, SizeParams: pagination.SizeParams{Size: size}}
}

func TestPaginateValidation(t *testing.T) {
	db := newDryRunDB(t)
	valid := params(1, 10)
	if _, err := gormpage.Paginate[pageUser](nil, valid); err == nil {
		t.Fatal("accepted nil query")
	}
	if _, err := gormpage.Paginate[pageUser](db, params(0, 10)); err == nil {
		t.Fatal("accepted invalid page")
	}
	prior := errors.New("prior error")
	bad := db.Model(&pageUser{})
	bad.AddError(prior)
	if _, err := gormpage.Paginate[pageUser](bad, valid); !errors.Is(err, prior) {
		t.Fatalf("got %v, want prior error", err)
	}

	for name, query := range map[string]*gorm.DB{
		"raw":        db.Raw("SELECT * FROM page_users"),
		"projection": db.Select("name"),
		"expression": db.Select("coalesce(name, ?) AS name", "guest"),
		"distinct":   db.Distinct("name", "team"),
		"group":      db.Group("team"),
		"preload":    db.Preload("Orders"),
		"locking":    db.Clauses(clause.Locking{Strength: "UPDATE"}),
	} {
		if _, err := gormpage.Paginate[pageUser](query, valid); !errors.Is(err, gormpage.ErrUnsupportedQuery) {
			t.Errorf("%s: got %v, want ErrUnsupportedQuery", name, err)
		}
	}
}

func TestPaginatePostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ZODIAC_TEST_DB_URL"))
	if dsn == "" {
		t.Skip("set ZODIAC_TEST_DB_URL to run the PostgreSQL test")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.WithContext(t.Context()).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()

	if err := tx.Exec(`CREATE TEMP TABLE page_users (
		id integer PRIMARY KEY, name text, team text, active boolean, deleted_at timestamptz
	) ON COMMIT DROP`).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO page_users VALUES
		(1, 'Zoe', 'A', true, NULL), (2, 'Ada', 'B', true, NULL),
		(3, 'Ada', 'A', true, NULL), (4, 'Ada', 'A', true, NULL),
		(5, 'Bob', 'A', false, NULL), (6, 'Bob', 'A', true, now()),
		(7, 'Cam', 'A', true, NULL)`).Error; err != nil {
		t.Fatal(err)
	}

	check := func(query *gorm.DB, number int, total int64, ids ...int) {
		t.Helper()
		page, err := gormpage.Paginate[pageUser](query, params(number, 2))
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, user := range page.Items {
			got = append(got, user.ID)
		}
		if page.Page != number || page.Size != 2 || page.Total != total || page.Items == nil || !slices.Equal(got, ids) {
			t.Fatalf("page %d: got %+v, want total=%d ids=%v", number, page, total, ids)
		}
	}

	t.Run("filters and stable ordering across pages", func(t *testing.T) {
		active := func(q *gorm.DB) *gorm.DB { return q.Where("active = ?", true) }
		base := tx.Model(&pageUser{}).Where("team = ?", "A").Scopes(active).
			Order("id ASC").Limit(1).Offset(1)
		sorted, err := gormpage.ApplySort(base, []string{"name"}, map[string]string{"id": "id", "name": "name"},
			pagination.SortField{Field: "id", Direction: pagination.SortDesc})
		if err != nil {
			t.Fatal(err)
		}
		check(sorted, 1, 4, 4, 3)
		check(sorted, 2, 4, 7, 1)
		check(sorted, 3, 4)
		check(sorted, math.MaxInt, 4)
		check(base, 1, 4, 1, 3)

		var original []pageUser
		if err := base.Find(&original).Error; err != nil || len(original) != 1 || original[0].ID != 3 {
			t.Fatalf("original query changed: rows=%+v err=%v", original, err)
		}
	})

	t.Run("paginate joined rows", func(t *testing.T) {
		query := tx.Model(&pageUser{}).
			Joins(`JOIN (VALUES (1, 101), (1, 102), (3, 103), (6, 104)) AS orders(user_id, id)
				ON orders.user_id = page_users.id`).
			Order("orders.id")
		check(query, 1, 3, 1, 1)
		check(query, 2, 3, 3)
	})

	t.Run("model inference and soft deletes", func(t *testing.T) {
		check(tx.Where("team = ?", "missing"), 1, 0)
		check(tx.Table("page_users").Order("id DESC"), 1, 6, 7, 5)
		check(tx.Unscoped().Order("id DESC"), 1, 7, 7, 6)
		check(tx.Where("team = ?", "B").Session(&gorm.Session{NewDB: true}), 4, 6)
	})

	t.Run("count error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		query := tx.Session(&gorm.Session{Context: ctx, PrepareStmt: true})
		if _, err := gormpage.Paginate[pageUser](query, params(1, 2)); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	})

	t.Run("fetch error", func(t *testing.T) {
		page, err := gormpage.Paginate[pageUser](tx.Order("missing_column"), params(1, 2))
		if err == nil || page.Total != 6 {
			t.Fatalf("got total=%d err=%v, want successful count and failed fetch", page.Total, err)
		}
	})
}
