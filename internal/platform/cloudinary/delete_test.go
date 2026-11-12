package cloudinary

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestDeleteDerivesPublicIDFromURL(t *testing.T) {
	var requestPath string
	var form url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestPath = r.URL.Path
		_ = r.ParseForm()
		form = r.PostForm
		_, _ = w.Write([]byte(`{"result":"ok"}`))
	}))
	defer server.Close()

	store, err := New(Config{
		CloudName:  "demo",
		APIKey:     "key",
		APISecret:  "secret",
		Folder:     "bizup",
		BaseURL:    server.URL,
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	publicURL := "https://res.cloudinary.com/demo/image/upload/v1794485337/bizup/businesses/abc/products/img.png"
	if err := store.Delete(context.Background(), publicURL); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if requestPath != "/demo/image/destroy" {
		t.Errorf("path = %q, want /demo/image/destroy", requestPath)
	}
	if got := form.Get("public_id"); got != "bizup/businesses/abc/products/img" {
		t.Errorf("public_id = %q, want the version-less id without extension", got)
	}
	if form.Get("signature") == "" || form.Get("api_key") != "key" {
		t.Errorf("destroy request was not signed: %v", form)
	}
}

func TestDeleteRefusesAssetsOutsideFolder(t *testing.T) {
	store, err := New(Config{CloudName: "demo", APIKey: "key", APISecret: "secret", Folder: "bizup"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	cases := []string{
		"https://res.cloudinary.com/demo/image/upload/v1/other/businesses/abc/products/img.png",
		"https://example.com/not-cloudinary.png",
	}
	for _, asset := range cases {
		if err := store.Delete(context.Background(), asset); err == nil {
			t.Errorf("Delete(%q) = nil, want a refusal", asset)
		}
	}
}
