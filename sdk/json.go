// sdk/json.go
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
)

// Statuser is optional.
// A response type that has this method chooses its own success status e.g
// 201 Created
type Statuser interface {
	HTTPStatus() int
}

// JSON turns a typed function into a Handler.
func JSON[Req, Resp any](fn func(ctx context.Context, r Request, in Req) (Resp, error)) Handler {
	return func(ctx context.Context, r Request) Response {
		var in Req
		if len(bytes.TrimSpace(r.Body)) > 0 {
			if err := json.Unmarshal(r.Body, &in); err != nil {
				return Fail(400, "bad_request", err.Error())
			}
		}

		// Validate may return an sdk.Err to choose the status and code. Any
		// other error is a 422 with the text of the error as the message.
		if v, ok := any(&in).(interface{ Validate() error }); ok {
			if err := v.Validate(); err != nil {
				if e, ok := asError(err); ok {
					return Fail(e.Status, e.Code, e.Message)
				}
				return Fail(422, "invalid_request", err.Error())
			}
		}

		out, err := fn(ctx, r, in)
		if err != nil {
			if e, ok := asError(err); ok {
				return Fail(e.Status, e.Code, e.Message)
			}
			slog.ErrorContext(ctx, "sdk: handler failed",
				"feature", r.Feature, "op", r.Op, "err", err)
			return Fail(500, "internal", "internal error")
		}

		body, err := json.Marshal(out)
		if err != nil {
			slog.ErrorContext(ctx, "sdk: cannot encode response",
				"feature", r.Feature, "op", r.Op, "err", err)
			return Fail(500, "internal", "internal error")
		}
		status := 200
		if s, ok := any(out).(Statuser); ok {
			status = s.HTTPStatus()
		}
		return Response{Status: status, Body: body}

	}
}

// CallJSON calls another feature through the host with typed values.
func CallJSON[Req, Resp any](ctx context.Context, h Host, feature, op, key string, in Req) (Resp, error) {
	var zero Resp
	body, err := json.Marshal(in)
	if err != nil {
		return zero, err
	}
	res, err := h.Call(ctx, feature, op, key, body)
	if err != nil {
		return zero, err
	}
	if res.Status >= 400 {
		return zero, errorFromResponse(res)
	}
	var out Resp
	if len(bytes.TrimSpace(res.Body)) > 0 {
		if err := json.Unmarshal(res.Body, &out); err != nil {
			return zero, err
		}
	}
	return out, nil
}

// GetJSON reads a key and decodes it. ErrNotFound passes through untouched.
func GetJSON[T any](ctx context.Context, tx Tx, key string) (T, error) {
	var out T
	raw, err := tx.Get(ctx, key)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, errors.Join(errors.New("sdk: stored value is not valid JSON for "+key), err)
	}
	return out, nil
}

// PutJSON encodes a value and stores it under a key.
func PutJSON(ctx context.Context, tx Tx, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return tx.Put(ctx, key, raw)
}
