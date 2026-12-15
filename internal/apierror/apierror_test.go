package apierror

import (
	"errors"
	"fmt"
	"testing"

	"go.qbee.io/client"
)

func TestMessageAndStatusCode(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantMsg  string
		wantCode int
	}{
		{"nil", nil, "", 0},
		{
			"nested shape",
			client.Error{"error": map[string]any{"code": float64(403), "message": "second factor required"}},
			"second factor required", 403,
		},
		{
			"flat shape",
			client.Error{"code": float64(401), "message": "user is inactive"},
			"user is inactive", 401,
		},
		{
			"error string",
			client.Error{"error": "unavailable"},
			"unavailable", 0,
		},
		{
			"wrapped client error",
			fmt.Errorf("switching: %w", client.Error{"code": float64(403), "message": "account disabled"}),
			"account disabled", 403,
		},
		{
			"code of the wrong type",
			client.Error{"code": "403", "message": "odd"},
			"odd", 0,
		},
		{
			"no message falls back to the error text",
			client.Error{"code": float64(500)},
			`{"code":500}`, 500,
		},
		{
			"device poll response",
			errors.New(`unexpected API response: {"error":{"code":403,"message":"second factor required"}}`),
			"second factor required", 403,
		},
		{
			"device poll response, flat",
			errors.New(`unexpected API response: {"code":403,"message":"account disabled"}`),
			"account disabled", 403,
		},
		{
			"device poll response that is not JSON",
			errors.New("unexpected API response: <html>"),
			"unexpected API response: <html>", 0,
		},
		{
			"plain error",
			errors.New("connection refused"),
			"connection refused", 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Message(tt.err); got != tt.wantMsg {
				t.Errorf("Message = %q, want %q", got, tt.wantMsg)
			}
			if got := StatusCode(tt.err); got != tt.wantCode {
				t.Errorf("StatusCode = %d, want %d", got, tt.wantCode)
			}
		})
	}
}
