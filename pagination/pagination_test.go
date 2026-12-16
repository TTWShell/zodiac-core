package pagination_test

import (
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"testing"

	"github.com/TTWShell/zodiac-core/pagination"
)

func TestOffset(t *testing.T) {
	for _, tc := range []struct {
		page, size int
		total      int64
		offset     int
		inRange    bool
	}{
		{1, 2, 0, 0, false},
		{1, 2, 1, 0, true},
		{3, 2, 5, 4, true},
		{3, 2, 4, 0, false},
		{math.MaxInt, 2, 4, 0, false},
		{math.MaxInt, 1, math.MaxInt64, math.MaxInt - 1, true},
	} {
		p := pagination.Params{Page: tc.page, SizeParams: pagination.SizeParams{Size: tc.size}}
		offset, inRange, err := p.Offset(tc.total)
		if err != nil || offset != tc.offset || inRange != tc.inRange {
			t.Errorf("params=%+v total=%d: got (%d, %t, %v), want (%d, %t, nil)",
				p, tc.total, offset, inRange, err, tc.offset, tc.inRange)
		}
	}

	for _, p := range []pagination.Params{
		{Page: 0, SizeParams: pagination.SizeParams{Size: 1}},
		{Page: 1, SizeParams: pagination.SizeParams{Size: -1}},
	} {
		if _, _, err := p.Offset(1); err == nil {
			t.Errorf("accepted invalid params %+v", p)
		}
	}
	if strconv.IntSize == 32 {
		p := pagination.Params{Page: math.MaxInt, SizeParams: pagination.SizeParams{Size: 2}}
		if _, _, err := p.Offset(math.MaxInt64); err == nil {
			t.Error("accepted an in-range offset that overflows int")
		}
	}
}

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
