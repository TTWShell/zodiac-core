package pagination_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/TTWShell/zodiac-core/pagination"
)

func TestPageResponses(t *testing.T) {
	type messageSeq int64
	params := pagination.Params{Page: 2, SizeParams: pagination.SizeParams{Size: 1}}
	token := "next"
	seq := messageSeq(42)
	for _, tc := range []struct {
		name string
		page any
		want string
	}{
		{"empty numbered page", pagination.NewPage([]int(nil), 1, params), `{"items":[],"total":1,"page":2,"size":1}`},
		{"string cursor", pagination.NewCursorPage([]int{1}, 1, &token), `{"items":[1],"size":1,"next_cursor":"next","has_more":true}`},
		{"numeric cursor", pagination.NewCursorPage([]int{1}, 1, &seq), `{"items":[1],"size":1,"next_cursor":42,"has_more":true}`},
		{"last cursor page", pagination.NewCursorPage[int, string](nil, 1, nil), `{"items":[],"size":1,"next_cursor":null,"has_more":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(tc.page)
			if err != nil {
				t.Fatal(err)
			}
			var got, want map[string]json.RawMessage
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %s, want %s", body, tc.want)
			}
		})
	}
}
