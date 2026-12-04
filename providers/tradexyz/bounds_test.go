package tradexyz

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBounds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		ok     bool
	}{
		{"snapshot", 200, `{"assets":{"RELIANCE":{"reference_px":14.371000000000000001,"external_fair_px":14.371,"updated_at":"2026-12-04T13:31:34.221Z"}}}`, true},
		{"http failure", 503, "", false},
		{"empty", 200, `{"assets":{}}`, false},
		{"malformed", 200, `{"assets":`, false},
		{"too large", 200, strings.Repeat(" ", 1<<20+1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/api/bounds" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			rows, err := NewClient(server.URL+"/api/bounds", server.Client()).Bounds(t.Context())
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected result: %v", err)
			}
			if tc.ok && rows["RELIANCE"].ReferencePrice.String() != "14.371000000000000001" {
				t.Fatal("reference price lost precision")
			}
		})
	}
}
