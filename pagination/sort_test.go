package pagination_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/TTWShell/zodiac-core/pagination"
)

func TestParseSort(t *testing.T) {
	t.Run("empty input returns nil", func(t *testing.T) {
		got, err := pagination.ParseSort(nil)
		if err != nil || got != nil {
			t.Fatalf("got %v, %v; want nil, nil", got, err)
		}
	})

	t.Run("valid expressions", func(t *testing.T) {
		got, err := pagination.ParseSort([]string{"name:asc", "created_at:DESC", "id", "-position"})
		if err != nil {
			t.Fatal(err)
		}
		want := []pagination.SortField{
			{Field: "name", Direction: pagination.SortAsc},
			{Field: "created_at", Direction: pagination.SortDesc},
			{Field: "id", Direction: pagination.SortAsc},
			{Field: "position", Direction: pagination.SortDesc},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	for _, tc := range []struct {
		name string
		raw  []string
	}{
		{"empty item", []string{""}},
		{"whitespace item", []string{" name:asc"}},
		{"missing field", []string{":asc"}},
		{"whitespace field", []string{"name :asc"}},
		{"missing direction after colon", []string{"name:"}},
		{"unknown direction", []string{"name:up"}},
		{"extra colon", []string{"name:asc:extra"}},
		{"bare minus", []string{"-"}},
		{"double minus", []string{"--position"}},
		{"space after minus", []string{"- position"}},
		{"minus with asc suffix", []string{"-position:asc"}},
		{"minus with desc suffix", []string{"-position:desc"}},
		{"duplicate field", []string{"name:asc", "name:desc"}},
		{"duplicate across syntaxes", []string{"-position", "position:desc"}},
		{"duplicate bare and minus", []string{"position", "-position"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pagination.ParseSort(tc.raw); !errors.Is(err, pagination.ErrInvalidSort) {
				t.Fatalf("raw=%v: got %v, want ErrInvalidSort", tc.raw, err)
			}
		})
	}
}

func TestResolveSort(t *testing.T) {
	allowed := map[string]string{"name": "users.name", "id": "users.id"}
	defaults := []pagination.SortField{{Field: "name"}, {Field: "id"}}
	got, err := pagination.ResolveSort([]string{"name:desc"}, allowed, defaults...)
	want := []pagination.SortField{
		{Field: "users.name", Direction: pagination.SortDesc},
		{Field: "users.id", Direction: pagination.SortAsc},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
	for _, raw := range [][]string{{"unknown"}, {"id:invalid"}} {
		if _, err := pagination.ResolveSort(raw, allowed); !errors.Is(err, pagination.ErrInvalidSort) {
			t.Errorf("raw=%v: got %v, want ErrInvalidSort", raw, err)
		}
	}
	for _, field := range []pagination.SortField{{}, {Field: "unknown"}, {Field: "name", Direction: "sideways"}} {
		if _, err := pagination.ResolveSort(nil, allowed, field); err == nil || errors.Is(err, pagination.ErrInvalidSort) {
			t.Errorf("default %+v: got %v, want configuration error", field, err)
		}
	}
}

func TestSortParamsWithHuma(t *testing.T) {
	type listInput struct {
		pagination.Params
		pagination.SortParams
	}
	type listOutput struct {
		Body struct {
			Page int      `json:"page"`
			Size int      `json:"size"`
			Sort []string `json:"sort"`
		}
	}

	_, api := humatest.New(t)
	huma.Register(api, huma.Operation{
		OperationID: "list-items",
		Method:      http.MethodGet,
		Path:        "/items",
	}, func(_ context.Context, input *listInput) (*listOutput, error) {
		out := &listOutput{}
		out.Body.Page = input.Page
		out.Body.Size = input.Size
		out.Body.Sort = input.Sort
		return out, nil
	})

	w := api.Get("/items?page=2&size=15&sort=name:asc&sort=created_at:desc")
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body)
	}
	var got struct {
		Page int      `json:"page"`
		Size int      `json:"size"`
		Sort []string `json:"sort"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	wantSort := []string{"name:asc", "created_at:desc"}
	if got.Page != 2 || got.Size != 15 || !reflect.DeepEqual(got.Sort, wantSort) {
		t.Fatalf("got %+v, want page=2 size=15 sort=%v", got, wantSort)
	}
}
