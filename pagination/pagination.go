// Package pagination defines request parameters and results for paginated lists.
// Items use standard JSON slice encoding, including base64 encoding for []byte.
package pagination

// SizeParams supplies the page size for page-number and cursor queries.
type SizeParams struct {
	Size int `query:"size" default:"20" minimum:"1" maximum:"100"`
}

// Params selects a one-based page.
type Params struct {
	Page int `query:"page" default:"1" minimum:"1"`
	SizeParams
}

// Page contains one page and the total number of matching records.
// Use [NewPage] to initialize Items for empty results.
type Page[T any] struct {
	Items []T   `json:"items" nullable:"false"`
	Total int64 `json:"total"`
	Page  int   `json:"page"`
	Size  int   `json:"size"`
}

// NewPage returns the selected page with a non-nil Items slice.
func NewPage[T any](items []T, total int64, params Params) Page[T] {
	return Page[T]{Items: pageItems(items), Total: total, Page: params.Page, Size: params.Size}
}

// Cursor is a string token or an int64 sequence number.
type Cursor interface {
	~string | ~int64
}

// CursorPage contains one page and the cursor for the next request.
// Use [NewCursorPage] to initialize Items and derive HasMore from NextCursor.
type CursorPage[T any, C Cursor] struct {
	Items      []T  `json:"items" nullable:"false"`
	Size       int  `json:"size"`
	NextCursor *C   `json:"next_cursor"`
	HasMore    bool `json:"has_more"`
}

// NewCursorPage returns the selected page with a non-nil Items slice.
// Pass nil for next on the last page.
func NewCursorPage[T any, C Cursor](items []T, size int, next *C) CursorPage[T, C] {
	return CursorPage[T, C]{Items: pageItems(items), Size: size, NextCursor: next, HasMore: next != nil}
}

func pageItems[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}
