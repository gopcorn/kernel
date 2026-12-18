package sdk

import (
	"net/http"
	"testing"
)

func TestStatusCode(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusNotFound:             "not_found",
		http.StatusBadRequest:           "bad_request",
		http.StatusTooManyRequests:      "too_many_requests",
		http.StatusTeapot:               "im_a_teapot",
		http.StatusNonAuthoritativeInfo: "non_authoritative_information",
		599:                             "error",
	} {
		if got := StatusCode(status); got != want {
			t.Errorf("StatusCode(%d) = %q, want %q", status, got, want)
		}
	}
}

func TestStatusErrorFillsCode(t *testing.T) {
	e, ok := asError(StatusError(http.StatusNotFound, "no such order"))
	if !ok || e.Status != 404 || e.Code != "not_found" || e.Message != "no such order" {
		t.Fatalf("got %+v", e)
	}
	if e, _ := asError(Err(http.StatusConflict, "", "x")); e.Code != "conflict" {
		t.Fatalf("empty code not filled: %+v", e)
	}
	if e, _ := asError(Err(http.StatusConflict, "dup", "x")); e.Code != "dup" {
		t.Fatalf("explicit code overridden: %+v", e)
	}
	res := Fail(http.StatusForbidden, "", "no")
	if got := errorFromResponse(res); got.Code != "forbidden" {
		t.Fatalf("Fail: %+v", got)
	}
}
