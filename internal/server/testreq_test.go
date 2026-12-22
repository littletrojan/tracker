package server

import (
	"io"
	"net/http"
	"net/http/httptest"
)

// newReq is httptest.NewRequest with a Host the board answers to. The stdlib
// default is "example.com", a DNS name, which F27-01's rebinding guard refuses
// unless configured — so a test built on it would be testing the guard, not the
// endpoint. Real callers reach the board by IP or localhost.
func newReq(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Host = "127.0.0.1:8787"
	return r
}
