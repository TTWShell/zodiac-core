package response_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/TTWShell/zodiac-core/response"
)

func TestErrorJSON(t *testing.T) {
	err := response.NewError(409, "Already exists")
	err.Cause = errors.New("private database details")
	err.Code = 1001
	for _, tc := range []struct {
		name string
		data any
		want string
	}{
		{"null data", nil, `{"code":1001,"data":null,"message":"Already exists"}`},
		{"public data", map[string]string{"field": "name"}, `{"code":1001,"data":{"field":"name"},"message":"Already exists"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err.Data = tc.data
			body, marshalErr := json.Marshal(err)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			if string(body) != tc.want {
				t.Fatalf("JSON = %s; want %s", body, tc.want)
			}
		})
	}
}

func TestErrorChain(t *testing.T) {
	cause := errors.New("record missing")
	err := response.NotFound("User not found")
	err.Cause = cause
	wrapped := fmt.Errorf("get user: %w", err)
	if !errors.Is(wrapped, cause) {
		t.Fatal("original cause is missing from the error chain")
	}
	var public *response.Error
	if !errors.As(wrapped, &public) || public != err {
		t.Fatal("public error is missing from the error chain")
	}
	if err.Error() != "User not found" {
		t.Fatalf("Error() = %q", err.Error())
	}
}

func TestCommonErrors(t *testing.T) {
	for _, tc := range []struct {
		newError func(string) *response.Error
		status   int
		message  string
	}{
		{response.BadRequest, 400, "Bad Request"},
		{response.Unauthorized, 401, "Unauthorized"},
		{response.Forbidden, 403, "Forbidden"},
		{response.NotFound, 404, "Not Found"},
		{response.Conflict, 409, "Conflict"},
		{response.UnprocessableEntity, 422, "Unprocessable Entity"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			for _, message := range []string{"", "Public business error"} {
				err := tc.newError(message)
				want := message
				if want == "" {
					want = tc.message
				}
				if err.GetStatus() != tc.status || err.Code != tc.status || err.Message != want || err.Data != nil {
					t.Fatalf("unexpected error: %#v", err)
				}
			}
		})
	}
}
