package gormpage_test

import (
	"context"
	"errors"
	"log"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"github.com/TTWShell/zodiac-core/pagination"
	gormpage "github.com/TTWShell/zodiac-core/pagination/gorm"
)

type pageUser struct {
	ID        int
	Name      string
	Team      string
	Active    bool
	DeletedAt gorm.DeletedAt
	Orders    []pageOrder `gorm:"foreignKey:UserID"`
}

type pageOrder struct {
	ID     int
	UserID int
}

func params(page, size int) pagination.Params {
	return pagination.Params{Page: page, SizeParams: pagination.SizeParams{Size: size}}
}

func recordSQL(tx *gorm.DB) (*gorm.DB, *strings.Builder) {
	buf := new(strings.Builder)
	recorder := logger.New(log.New(buf, "", 0), logger.Config{LogLevel: logger.Info})
	return tx.Session(&gorm.Session{Logger: recorder}), buf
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
	scoped := db.Model(&pageUser{}).Scopes(func(q *gorm.DB) *gorm.DB {
		q.AddError(prior)
		return q
	})
	if _, err := gormpage.Paginate[pageUser](scoped, valid); !errors.Is(err, prior) {
		t.Fatalf("got %v, want scope error", err)
	}
}

func TestPaginateCursorValidation(t *testing.T) {
	db := newDryRunDB(t)
	cursorOf := func(u pageUser) int64 { return int64(u.ID) }
	for _, size := range []int{-1, 0, math.MaxInt} {
		if _, err := gormpage.PaginateCursor(db, size, cursorOf); err == nil {
			t.Errorf("accepted size %d", size)
		}
	}
	if _, err := gormpage.PaginateCursor[pageUser, int64](db, 2, nil); err == nil {
		t.Fatal("accepted nil cursor function")
	}
	if _, err := gormpage.PaginateCursor(nil, 2, cursorOf); err == nil {
		t.Fatal("accepted nil query")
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
	if err := tx.Exec(`CREATE TEMP TABLE page_orders (user_id, id) ON COMMIT DROP AS
		VALUES (1, 101), (1, 102), (3, 103), (6, 104)`).Error; err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, query *gorm.DB, number int, total int64, ids ...int) {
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
		check(t, sorted, 1, 4, 4, 3)
		check(t, sorted, 2, 4, 7, 1)
		check(t, sorted, 3, 4)
		check(t, sorted, math.MaxInt, 4)
		check(t, base, 1, 4, 1, 3)

		var original []pageUser
		if err := base.Find(&original).Error; err != nil || len(original) != 1 || original[0].ID != 3 {
			t.Fatalf("original query changed: rows=%+v err=%v", original, err)
		}
	})

	t.Run("filter scope derives a subquery from the supplied session", func(t *testing.T) {
		query := tx.Model(&pageUser{}).Scopes(func(q *gorm.DB) *gorm.DB {
			ids := q.Session(&gorm.Session{}).Select("id").Where("active = ?", true).
				Limit(-1).Offset(-1)
			return q.Where("id IN (?)", ids)
		}).Order("id")
		check(t, query, 2, 5, 3, 4)
	})

	t.Run("count skips ordering", func(t *testing.T) {
		db, buf := recordSQL(tx)
		check(t, db.Order("page_users.name ASC NULLS LAST, id DESC"), 1, 6, 4, 3)
		if sql := buf.String(); strings.Count(sql, "ORDER BY") != 1 {
			t.Fatalf("expected ordering only on the page query, got %s", sql)
		}
	})

	t.Run("paginate joined rows", func(t *testing.T) {
		query := tx.Model(&pageUser{}).
			Joins("JOIN page_orders ON page_orders.user_id = page_users.id").
			Order("page_orders.id")
		check(t, query, 1, 3, 1, 1)
		check(t, query, 2, 3, 3)

		type orderRow struct {
			Name    string
			OrderID int
		}
		orders := query.Select("page_users.name, page_orders.id AS order_id")
		page, err := gormpage.Paginate[orderRow](orders, params(2, 2))
		if err != nil || page.Total != 3 || !slices.Equal(page.Items, []orderRow{{"Ada", 103}}) {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	})

	t.Run("count rows with a null projection", func(t *testing.T) {
		query := tx.Model(&pageUser{}).Select("deleted_at").Order("id")
		page, err := gormpage.Paginate[pageUser](query, params(3, 2))
		if err != nil || page.Total != 6 || len(page.Items) != 2 {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	})

	t.Run("distinct uses the destination fields", func(t *testing.T) {
		type userName struct{ Name string }
		query := tx.Model(&pageUser{}).Distinct().Order("name")
		page, err := gormpage.Paginate[userName](query, params(2, 2))
		if err != nil || page.Total != 4 || !slices.Equal(page.Items, []userName{{"Cam"}, {"Zoe"}}) {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	})

	t.Run("count groups after having", func(t *testing.T) {
		type group struct {
			Name string
			Qty  int
		}
		query := tx.Unscoped().Model(&pageUser{}).Select("name, count(*) AS qty").
			Group("name").Having("count(*) > ?", 1).Order("qty DESC")
		page, err := gormpage.Paginate[group](query, params(2, 1))
		if err != nil || page.Total != 2 || !slices.Equal(page.Items, []group{{"Bob", 2}}) {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	})

	t.Run("preload associations for the page", func(t *testing.T) {
		query := tx.Model(&pageUser{}).Preload("Orders").Order("id")
		page, err := gormpage.Paginate[pageUser](query, params(3, 1))
		want := []pageOrder{{ID: 103, UserID: 3}}
		if err != nil || page.Total != 6 || len(page.Items) != 1 || !slices.Equal(page.Items[0].Orders, want) {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	})

	t.Run("raw CTE preserves question marks before bound values", func(t *testing.T) {
		query := tx.Raw(`WITH visible AS (
			SELECT id FROM page_users WHERE ? AND team = ? AND deleted_at IS NULL
		) SELECT id FROM visible ORDER BY id DESC; `, gorm.Expr(`'{"?": true}'::jsonb ? '?'`), "A")
		check(t, query, 2, 5, 4, 3)
		check(t, query, 1, 5, 7, 5)
	})

	t.Run("only the fetch locks rows", func(t *testing.T) {
		db, buf := recordSQL(tx)
		check(t, db.Order("id").Clauses(clause.Locking{Strength: "UPDATE"}), 1, 6, 1, 2)
		sql := buf.String()
		if strings.Count(sql, "FOR UPDATE") != 1 || !strings.Contains(sql, "LIMIT 2 FOR UPDATE") {
			t.Fatalf("expected a lock only on the page query, got %s", sql)
		}
	})

	t.Run("cursor reads one extra row without count or offset", func(t *testing.T) {
		db, buf := recordSQL(tx)
		base := db.Where("team = ?", "A").Order("id DESC").Limit(1).Offset(1).Session(&gorm.Session{})
		cursorOf := func(u pageUser) int64 { return int64(u.ID) }
		first, err := gormpage.PaginateCursor(base, 2, cursorOf)
		if err != nil || first.Size != 2 || len(first.Items) != 2 || first.Items[0].ID != 7 ||
			!first.HasMore || first.NextCursor == nil || *first.NextCursor != 5 {
			t.Fatalf("first page=%+v err=%v", first, err)
		}
		sql := strings.ToUpper(buf.String())
		if strings.Count(sql, "SELECT") != 1 || !strings.Contains(sql, "LIMIT 3") ||
			strings.Contains(sql, "COUNT(") || strings.Contains(sql, "OFFSET") {
			t.Fatalf("unexpected cursor SQL: %s", sql)
		}
		last, err := gormpage.PaginateCursor(base.Where("id < ?", *first.NextCursor), 3, cursorOf)
		if err != nil || len(last.Items) != 3 || last.Items[0].ID != 4 || last.Items[2].ID != 1 ||
			last.HasMore || last.NextCursor != nil {
			t.Fatalf("last page=%+v err=%v", last, err)
		}
		empty, err := gormpage.PaginateCursor(base.Where("id < ?", 1), 2, cursorOf)
		if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.HasMore || empty.NextCursor != nil {
			t.Fatalf("empty page=%+v err=%v", empty, err)
		}
	})

	t.Run("compound cursor continues through tied names", func(t *testing.T) {
		type token string
		cursorOf := func(u pageUser) token { return token(u.Name + ":" + strconv.Itoa(u.ID)) }
		first, err := gormpage.PaginateCursor(tx.Order("name, id"), 2, cursorOf)
		if err != nil || first.NextCursor == nil || *first.NextCursor != "Ada:3" {
			t.Fatalf("first page=%+v err=%v", first, err)
		}
		name, id, _ := strings.Cut(string(*first.NextCursor), ":")
		query := tx.Raw(`SELECT id, name FROM page_users WHERE deleted_at IS NULL
			AND (name, id) > (?, ?) ORDER BY name, id`, name, id)
		next, err := gormpage.PaginateCursor(query, 2, cursorOf)
		if err != nil || len(next.Items) != 2 || next.Items[0].ID != 4 || next.Items[1].ID != 5 ||
			next.NextCursor == nil || *next.NextCursor != "Bob:5" {
			t.Fatalf("next page=%+v err=%v", next, err)
		}
	})

	t.Run("model inference and soft deletes", func(t *testing.T) {
		check(t, tx.Where("team = ?", "missing"), 1, 0)
		check(t, tx.Table("page_users").Order("id DESC"), 1, 6, 7, 5)
		check(t, tx.Unscoped().Order("id DESC"), 1, 7, 7, 6)
		check(t, tx.Where("team = ?", "B").Session(&gorm.Session{NewDB: true}), 4, 6)
	})

	t.Run("count error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		query := tx.Session(&gorm.Session{Context: ctx, PrepareStmt: true})
		if _, err := gormpage.Paginate[pageUser](query, params(1, 2)); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		if _, err := gormpage.PaginateCursor(query, 2, func(u pageUser) string { return u.Name }); !errors.Is(err, context.Canceled) {
			t.Fatalf("cursor got %v, want context.Canceled", err)
		}
	})

	t.Run("fetch error", func(t *testing.T) {
		page, err := gormpage.Paginate[pageUser](tx.Order("missing_column"), params(1, 2))
		if err == nil || page.Total != 6 {
			t.Fatalf("got total=%d err=%v, want successful count and failed fetch", page.Total, err)
		}
	})
}
