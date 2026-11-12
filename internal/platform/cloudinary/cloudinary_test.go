package cloudinary

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kuipid01/bizup/internal/platform/media"
)

func TestStoreUploadsSignedImageAndVideo(t *testing.T) {
	tests := []struct {
		name        string
		kind        media.Kind
		content     string
		contentType string
		extension   string
		pathKind    string
	}{
		{name: "image", kind: media.Image, content: "image-bytes", contentType: "image/jpeg", extension: ".jpg", pathKind: "image"},
		{name: "video", kind: media.Video, content: "video-bytes", contentType: "video/mp4", extension: ".mp4", pathKind: "video"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			businessID := uuid.New()
			var uploaded []byte
			var fields map[string]string
			var requestPath string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestPath = r.URL.Path
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Errorf("parse multipart: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				file, header, err := r.FormFile("file")
				if err != nil {
					t.Errorf("form file: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer file.Close()
				uploaded, _ = io.ReadAll(file)
				fields = map[string]string{
					"api_key":   r.FormValue("api_key"),
					"timestamp": r.FormValue("timestamp"),
					"signature": r.FormValue("signature"),
					"folder":    r.FormValue("folder"),
					"public_id": r.FormValue("public_id"),
				}
				if !strings.HasSuffix(header.Filename, test.extension) {
					t.Errorf("filename = %q, want extension %s", header.Filename, test.extension)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"secure_url":"https://res.cloudinary.com/demo/%s/upload/v1/asset%s"}`, test.pathKind, test.extension)
			}))
			defer server.Close()

			store, err := New(Config{
				CloudName:  "demo",
				APIKey:     "api-key",
				APISecret:  "api-secret",
				Folder:     "uploads",
				BaseURL:    server.URL + "/v1_1",
				HTTPClient: server.Client(),
			})
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			gotURL, err := store.Upload(
				context.Background(), businessID, test.kind,
				[]byte(test.content), test.contentType, test.extension,
			)
			if err != nil {
				t.Fatalf("Upload() error = %v", err)
			}
			if gotURL != "https://res.cloudinary.com/demo/"+test.pathKind+"/upload/v1/asset"+test.extension {
				t.Fatalf("URL = %q", gotURL)
			}
			if requestPath != "/v1_1/demo/"+test.pathKind+"/upload" {
				t.Fatalf("path = %q", requestPath)
			}
			if string(uploaded) != test.content {
				t.Fatalf("uploaded = %q", uploaded)
			}
			if fields["api_key"] != "api-key" || fields["folder"] != "uploads/businesses/"+businessID.String()+"/products" {
				t.Fatalf("fields = %+v", fields)
			}
			expectedSignature := signParams(map[string]string{
				"folder":    fields["folder"],
				"public_id": fields["public_id"],
				"timestamp": fields["timestamp"],
			}, "api-secret")
			if fields["signature"] != expectedSignature {
				t.Fatalf("signature = %q, want %q", fields["signature"], expectedSignature)
			}
		})
	}
}

func TestStoreReturnsCloudinaryError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid Signature"}}`))
	}))
	defer server.Close()

	store, err := New(Config{
		CloudName:  "demo",
		APIKey:     "api-key",
		APISecret:  "super-secret",
		BaseURL:    server.URL,
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	_, err = store.Upload(context.Background(), uuid.New(), media.Image, []byte("data"), "image/png", ".png")
	if err == nil {
		t.Fatal("Upload() returned no error")
	}
	if !strings.Contains(err.Error(), "Invalid Signature") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("error leaked API secret: %v", err)
	}
}

func TestNewCloudinaryRequiresCompleteConfig(t *testing.T) {
	_, err := New(Config{CloudName: "demo"})
	if err == nil {
		t.Fatal("New() accepted incomplete Cloudinary config")
	}
}
