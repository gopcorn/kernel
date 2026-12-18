package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Error is a business: a refusal the caller is meant to see.
type Error struct {
	Status  int    // HTTP style
	Code    string // short and stable e.g. insufficient_funds
	Message string // for people
}

// Error makes *Error satisfy Go's built-in error interface.
func (e *Error) Error() string {
	return fmt.Sprintf("%s (%d): %s", e.Code, e.Status, e.Message)
}

// Err builds an error for a handler to return. An empty code is filled in
// from the status, as StatusCode does.
func Err(status int, code, msg string) error {
	if code == "" {
		code = StatusCode(status)
	}
	return &Error{Status: status, Code: code, Message: msg}
}

// StatusError builds an error from an HTTP status alone. The code is derived
// from the status text: http.StatusNotFound gives "not_found".
func StatusError(status int, msg string) error {
	return Err(status, "", msg)
}

// StatusCode is the stable code for an HTTP status: its status text in
// snake_case, so http.StatusNotFound is "not_found". An unknown status gives
// "error".
func StatusCode(status int) string {
	t := http.StatusText(status)
	if t == "" {
		return "error"
	}
	t = strings.NewReplacer("'", "", "-", " ").Replace(strings.ToLower(t))
	return strings.Join(strings.Fields(t), "_")
}

// errorBody is the JSON shape every failure uses.
type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Fail builds the Response for a refusal directly.
func Fail(status int, code, msg string) Response {
	if code == "" {
		code = StatusCode(status)
	}
	var b errorBody
	b.Error.Code = code
	b.Error.Message = msg
	body, _ := json.Marshal(b)
	return Response{Status: status, Body: body}
}

// asError finds an *Error anywhere in err's chain.
func asError(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// errorFromResponse turns a failed Response back into an *Error
func errorFromResponse(res Response) *Error {
	var b errorBody
	if json.Unmarshal(res.Body, &b) != nil || b.Error.Code == "" {
		return &Error{Status: res.Status, Code: "unknown", Message: string(res.Body)}
	}
	return &Error{Status: res.Status, Code: b.Error.Code, Message: b.Error.Message}
}
