package selfupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.1.5", "0.1.4", true},
		{"0.1.10", "0.1.9", true},
		{"0.2.0", "0.1.99", true},
		{"0.1.4", "0.1.4", false},
		{"0.1.3", "0.1.4", false},
		{"0.1.4", "dev", true},
		{"x", "0.1.4", false},
	}
	for _, c := range cases {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestLatest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/repos/"+Repo+"/releases") {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`[
		 {"tag_name":"app-v0.1.10","html_url":"u10","assets":[{"name":"orbit-loadtest-mac.dmg","browser_download_url":"d10"}]},
		 {"tag_name":"app-v0.2.0","draft":true,"assets":[{"name":"orbit-loadtest-mac.dmg","browser_download_url":"dd"}]},
		 {"tag_name":"app-v0.1.11","assets":[{"name":"other.zip","browser_download_url":"z"}]},
		 {"tag_name":"v9.9.9","assets":[{"name":"orbit-loadtest-mac.dmg","browser_download_url":"x"}]},
		 {"tag_name":"app-v0.1.9","assets":[{"name":"orbit-loadtest-mac.dmg","browser_download_url":"d9"}]}
		]`))
	}))
	defer srv.Close()
	r, err := Client{BaseURL: srv.URL}.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "0.1.10" || r.Asset != "d10" || r.URL != "u10" {
		t.Fatalf("got %+v", r)
	}
}
