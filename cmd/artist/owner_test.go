package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOwnerOnly(t *testing.T) {
	ok := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }

	guarded := (&app{dashUser: "owner", dashPass: "s3cret"}).ownerOnly(ok)

	cases := []struct {
		name   string
		user   string
		pass   string
		expect int
	}{
		{"no credentials", "", "", http.StatusUnauthorized},
		{"wrong password", "owner", "nope", http.StatusUnauthorized},
		{"wrong user", "fan", "s3cret", http.StatusUnauthorized},
		{"correct", "owner", "s3cret", http.StatusNoContent},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/admin/statement", nil)
		if tc.user != "" {
			req.SetBasicAuth(tc.user, tc.pass)
		}
		rec := httptest.NewRecorder()
		guarded(rec, req)
		if rec.Code != tc.expect {
			t.Errorf("%s: got %d, want %d", tc.name, rec.Code, tc.expect)
		}
		if tc.expect == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: missing challenge header", tc.name)
		}
	}

	open := (&app{}).ownerOnly(ok)
	rec := httptest.NewRecorder()
	open(rec, httptest.NewRequest(http.MethodGet, "/admin/status", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("an unconfigured dashboard stays open for local work, got %d", rec.Code)
	}
}
