package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBaseRouter(t *testing.T) {
	router, err := BaseRouter(Options{Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, testcase := range []struct {
		method, path, origin string
		status               int
		code                 int
	}{
		{"GET", "/healthz", "http://127.0.0.1:5173", 200, 0},
		{"OPTIONS", "/admin/api/apps", "http://localhost:5173", 204, 0},
		{"GET", "/admin/api/missing", "http://other.example", 404, Missing},
	} {
		request := httptest.NewRequest(testcase.method, testcase.path, nil)
		request.Header.Set("Origin", testcase.origin)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != testcase.status {
			t.Fatalf("%s %s: %d: %s", testcase.method, testcase.path, response.Code, response.Body)
		}
		if testcase.origin == "http://other.example" && response.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("untrusted origin was allowed")
		}
		if testcase.origin != "http://other.example" && response.Header().Get("Access-Control-Allow-Origin") != testcase.origin {
			t.Fatal("Vite origin was not allowed")
		}
		if testcase.status == http.StatusNoContent {
			continue
		}
		var body envelope
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Code != testcase.code ||
			body.RequestID == "" || body.RequestID != response.Header().Get("X-Request-ID") {
			t.Fatalf("invalid envelope: %s", response.Body)
		}
	}
}
