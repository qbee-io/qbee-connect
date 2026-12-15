// Package apierror turns errors returned by the qbee API into readable text.
package apierror

import (
	"encoding/json"
	"errors"
	"strings"

	"go.qbee.io/client"
)

// unexpectedResponse is how the client library prefixes a failed OAuth2 response body.
const unexpectedResponse = "unexpected API response: "

func body(err error) map[string]any {
	var apiErr client.Error
	if errors.As(err, &apiErr) {
		return apiErr
	}

	_, raw, found := strings.Cut(err.Error(), unexpectedResponse)
	if !found {
		return nil
	}

	var decoded map[string]any
	if json.Unmarshal([]byte(raw), &decoded) != nil {
		return nil
	}
	return decoded
}

// Message returns the server's message, or err.Error() when there is none.
func Message(err error) string {
	if err == nil {
		return ""
	}

	fields := body(err)
	if nested, ok := fields["error"].(map[string]any); ok {
		if msg, ok := nested["message"].(string); ok && msg != "" {
			return msg
		}
	}
	if msg, ok := fields["message"].(string); ok && msg != "" {
		return msg
	}
	if msg, ok := fields["error"].(string); ok && msg != "" {
		return msg
	}
	return err.Error()
}

// StatusCode returns the HTTP status the server reported, or 0 when unknown.
func StatusCode(err error) int {
	if err == nil {
		return 0
	}

	fields := body(err)
	if nested, ok := fields["error"].(map[string]any); ok {
		if code, ok := nested["code"].(float64); ok {
			return int(code)
		}
	}
	if code, ok := fields["code"].(float64); ok {
		return int(code)
	}
	return 0
}
