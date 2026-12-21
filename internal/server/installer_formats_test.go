package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"shiphub/internal/update"
)

func TestLatestCompatibleInstaller(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/test/desktop/releases":
			fmt.Fprint(w, `[
				{"id":2,"tag_name":"v2.0.0","assets":[
					{"id":21,"name":"Desktop-2.0.0-win-x64.zip","size":4},
					{"id":22,"name":"Desktop-Setup-2.0.0-arm64.exe","size":4}]},
				{"id":1,"tag_name":"v1.1.0","assets":[
					{"id":11,"name":"Desktop-Setup-1.1.0-x64.exe","size":4}]}]`)
		case "/repos/test/desktop/releases/assets/11", "/repos/test/desktop/releases/assets/21", "/repos/test/desktop/releases/assets/22":
			fmt.Fprint(w, "test")
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	app, srv := testRuntime(t, gh.URL)
	rest(t, srv, "POST", "/admin/api/apps", `{"id":"desktop","name":"Desktop","repo":"test/desktop","storage":"local","modules":{"updates":true}}`, 201, true, nil)
	waitFor(t, func() bool {
		var n int
		return app.DB.Read.QueryRow(`SELECT count(*) FROM release_assets WHERE app_id='desktop' AND sync_status='synced'`).Scan(&n) == nil && n == 3
	})
	const endpoint = "/api/v1/apps/desktop/updates/latest?platform=windows&arch=x64&current_version=1.0.0"
	for _, tc := range []struct{ query, want string }{
		{"", "Desktop-2.0.0-win-x64.zip"},
		{"&formats=exe,msi", "Desktop-Setup-1.1.0-x64.exe"},
		{"&formats=msi", ""},
	} {
		body, _ := rest(t, srv, "GET", endpoint+tc.query, "", 200, false, nil)
		var result update.Result
		if err := json.Unmarshal(body.Data, &result); err != nil {
			t.Fatal(err)
		}
		if tc.want == "" {
			if result.HasUpdate || result.Asset != nil {
				t.Error("offered an unsupported package")
			}
		} else if !result.HasUpdate || result.Asset == nil || result.Asset.FileName != tc.want {
			t.Errorf("query %q: expected %q", tc.query, tc.want)
		}
	}
	rest(t, srv, "GET", endpoint+"&formats=exe,,zip", "", 400, false, nil)
}
