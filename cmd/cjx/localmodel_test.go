package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func modelServer(t *testing.T, body string) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestListModels(t *testing.T) {
	port := modelServer(t, `{"object":"list","data":[{"id":"qwen3.5:4b"},{"id":"lfm2.5:8b"}]}`)
	got, err := listModels(t.Context(), port)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"lfm2.5:8b", "qwen3.5:4b"}) {
		t.Errorf("listModels = %v", got)
	}
	empty := modelServer(t, `{"object":"list","data":[]}`)
	_, err = listModels(t.Context(), empty)
	if err == nil || !strings.Contains(err.Error(), "no model") {
		t.Errorf("an empty server: %v", err)
	}
}
