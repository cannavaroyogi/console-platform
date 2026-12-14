package jenkins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"devconsole/internal/kv"
)

func TestSegDoubleEncodes(t *testing.T) {
	if got := seg("release/2.8"); got != "release%252F2.8" {
		t.Fatal(got)
	}
}

func TestCategorize(t *testing.T) {
	for in, want := range map[string]string{"main": "branch", "PR-12": "pr", "v2.14.3": "tag", "release/2.8": "branch"} {
		if categorize(in) != want {
			t.Errorf("%s", in)
		}
	}
}

func TestBuildFollowsQueue(t *testing.T) {
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/job/svc/job/main/buildWithParameters", func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "bot" || p != "tok" {
			w.WriteHeader(401)
			return
		}
		if r.FormValue("TRIGGERED_BY") != "a@b" {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Location", srv.URL+"/queue/item/7/")
		w.WriteHeader(201)
	})
	mux.HandleFunc("/queue/item/7/api/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"executable":{"number":42}}`))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	c, _ := New(srv.URL, "bot", "tok", "", kv.NewMemory(), time.Second)
	n, err := c.Build(context.Background(), "svc", "main", map[string]string{"TRIGGERED_BY": "a@b"})
	if err != nil || n != 42 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}
