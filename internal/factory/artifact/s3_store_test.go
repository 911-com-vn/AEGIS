package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestS3BlobStorePutGetDeleteWithSigV4(t *testing.T) {
	var mu sync.Mutex
	objs := map[string][]byte{}
	var authHeaders []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objs[r.URL.Path] = b
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			b, ok := objs[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(objs, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	store, err := NewS3BlobStore(S3Config{
		Bucket:       "aegis-test",
		Region:       "us-east-1",
		Endpoint:     srv.URL,
		AccessKey:    "AKIAEXAMPLE",
		SecretKey:    "SECRETEXAMPLE",
		SessionToken: "SESSION",
		PathStyle:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("hello-s3-blob")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	// Reject hash mismatch before HTTP call.
	if err := store.Put(context.Background(), strings.Repeat("0", 64), data); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}
	if err := store.Put(context.Background(), sha, data); err != nil {
		t.Fatalf("Put: %v", err)
	}
	rc, err := store.Get(context.Background(), sha)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != string(data) {
		t.Fatalf("Get = %q, want %q", got, data)
	}
	if err := store.Delete(context.Background(), sha); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(context.Background(), sha); err != ErrNotFound {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	for _, ah := range authHeaders {
		if !strings.HasPrefix(ah, "AWS4-HMAC-SHA256 ") || !strings.Contains(ah, "x-amz-date;x-amz-security-token,") {
			t.Fatalf("missing SigV4 header: %q", ah)
		}
	}
}

func TestFallbackBlobStoreReadsBlobsFromBeforeTheSwitch(t *testing.T) {
	ctx := context.Background()
	old, now := NewLocalBlobStore(t.TempDir()), NewMemoryBlobStore()
	put := func(s BlobStore, text string) string {
		sum := sha256.Sum256([]byte(text))
		sha := hex.EncodeToString(sum[:])
		if err := s.Put(ctx, sha, []byte(text)); err != nil {
			t.Fatal(err)
		}
		return sha
	}
	oldSHA := put(old, "before")
	store := FallbackBlobStore{BlobStore: now, Old: old}
	newSHA := put(store, "after")
	if _, err := old.Get(ctx, newSHA); err != ErrNotFound {
		t.Fatalf("new blob written to the old store: %v", err)
	}
	for sha, want := range map[string]string{oldSHA: "before", newSHA: "after"} {
		r, err := store.Get(ctx, sha)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(r)
		_ = r.Close()
		if string(got) != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		if err := store.Delete(ctx, sha); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Get(ctx, sha); err != ErrNotFound {
			t.Fatalf("after delete: %v", err)
		}
	}
}
