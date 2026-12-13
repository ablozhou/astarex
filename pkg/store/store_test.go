package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestLocalFSAdapterCASAndRange(t *testing.T) {
	ctx := context.Background()
	fs, err := NewLocalFSAdapter(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalFSAdapter: %v", err)
	}

	// PutIfAbsent succeeds first time, fails second time
	etag1, err := fs.PutIfAbsent(ctx, "index/u1/root.json", strings.NewReader(`{"v":1}`), 7)
	if err != nil {
		t.Fatalf("PutIfAbsent 1: %v", err)
	}
	if _, err := fs.PutIfAbsent(ctx, "index/u1/root.json", strings.NewReader(`{"v":2}`), 7); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("PutIfAbsent 2 expected ErrAlreadyExists, got %v", err)
	}

	// PutIfMatch with stale etag fails
	if _, err := fs.PutIfMatch(ctx, "index/u1/root.json", "stale", strings.NewReader(`{"v":2}`), 7); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("PutIfMatch stale expected ErrPreconditionFailed, got %v", err)
	}

	// PutIfMatch with valid etag succeeds
	etag2, err := fs.PutIfMatch(ctx, "index/u1/root.json", etag1, strings.NewReader(`{"v":2}`), 7)
	if err != nil || etag2 == "" || etag2 == etag1 {
		t.Fatalf("PutIfMatch valid failed: etag2=%q err=%v", etag2, err)
	}

	// Range read
	rc, err := fs.GetRange(ctx, "index/u1/root.json", 2, 3)
	if err != nil {
		t.Fatalf("GetRange: %v", err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if string(got) != `v":` {
		t.Fatalf("GetRange got %q, want %q", string(got), `v":`)
	}

	// ListPrefix
	_, _ = fs.PutChunk(ctx, "index/u1/recovery/1-abc.json", strings.NewReader("{}"), 2)
	keys, err := fs.ListPrefix(ctx, "index/u1/recovery/")
	if err != nil || len(keys) != 1 || keys[0] != "index/u1/recovery/1-abc.json" {
		t.Fatalf("ListPrefix got %v, err=%v", keys, err)
	}
}

func TestS3AdapterWithMockServer(t *testing.T) {
	var mu sync.Mutex
	objects := make(map[string][]byte)
	etags := make(map[string]string)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/bucket/")
		mu.Lock()
		defer mu.Unlock()

		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("If-None-Match") == "*" {
				if _, ok := objects[key]; ok {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			}
			if im := r.Header.Get("If-Match"); im != "" {
				if cur, ok := etags[key]; !ok || "\""+cur+"\"" != im {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			}
			b, _ := io.ReadAll(r.Body)
			objects[key] = b
			et := computeETag(b)
			etags[key] = et
			w.Header().Set("ETag", `"`+et+`"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			if r.URL.Query().Get("list-type") == "2" {
				pref := r.URL.Query().Get("prefix")
				var sb strings.Builder
				sb.WriteString("<ListBucketResult><IsTruncated>false</IsTruncated>")
				for k := range objects {
					if strings.HasPrefix(k, pref) {
						sb.WriteString("<Contents><Key>" + k + "</Key></Contents>")
					}
				}
				sb.WriteString("</ListBucketResult>")
				_, _ = w.Write([]byte(sb.String()))
				return
			}
			b, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if rng := r.Header.Get("Range"); rng != "" {
				var start, end int
				_, _ = strings.CutPrefix(rng, "bytes=")
				_, _ = bytes.NewBufferString(strings.TrimPrefix(rng, "bytes=")).ReadString(0)
				parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
				if len(parts) == 2 {
					start = atoi(parts[0])
					end = atoi(parts[1])
					w.Header().Set("Content-Range", "bytes "+parts[0]+"-"+parts[1]+"/"+itoa(len(b)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(b[start : end+1])
					return
				}
			}
			w.Header().Set("ETag", `"`+etags[key]+`"`)
			_, _ = w.Write(b)
		case http.MethodHead:
			b, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", `"`+etags[key]+`"`)
			w.Header().Set("Content-Length", itoa(len(b)))
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			delete(objects, key)
			delete(etags, key)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	s3, err := NewS3Adapter(S3Config{
		Endpoint:  srv.URL + "/bucket",
		Region:    "us-west-2",
		AccessKey: "testkey",
		SecretKey: "testsecret",
	})
	if err != nil {
		t.Fatalf("NewS3Adapter: %v", err)
	}

	ctx := context.Background()
	et1, err := s3.PutIfAbsent(ctx, "root.json", strings.NewReader("hello world"), 11)
	if err != nil {
		t.Fatalf("S3 PutIfAbsent: %v", err)
	}
	if _, err := s3.PutIfAbsent(ctx, "root.json", strings.NewReader("nope"), 4); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("S3 PutIfAbsent dup expected ErrAlreadyExists, got %v", err)
	}
	if _, err := s3.PutIfMatch(ctx, "root.json", "bad", strings.NewReader("x"), 1); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("S3 PutIfMatch stale expected ErrPreconditionFailed, got %v", err)
	}
	if _, err := s3.PutIfMatch(ctx, "root.json", et1, strings.NewReader("hello astarex"), 13); err != nil {
		t.Fatalf("S3 PutIfMatch valid: %v", err)
	}

	rc, err := s3.GetRange(ctx, "root.json", 6, 7)
	if err != nil {
		t.Fatalf("S3 GetRange: %v", err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != "astarex" {
		t.Fatalf("S3 GetRange got %q, want astarex", string(got))
	}

	keys, err := s3.ListPrefix(ctx, "root")
	if err != nil || len(keys) != 1 || keys[0] != "root.json" {
		t.Fatalf("S3 ListPrefix got %v, err=%v", keys, err)
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
func TestS3TemporaryCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Security-Token") != "session" || !strings.Contains(r.Header.Get("Authorization"), ";x-amz-security-token, Signature=") {
			t.Error("missing signed session token")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	s, err := NewS3Adapter(S3Config{Endpoint: srv.URL, AccessKey: "example", SecretKey: "example", SessionToken: "session"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.PutChunk(context.Background(), "obj", strings.NewReader("a"), 1); err != nil {
		t.Fatal(err)
	}
}

func TestS3RejectsInvalidRanges(t *testing.T) {
	for _, tc := range []struct {
		status          int
		header, content string
	}{
		{200, "", "abcd"},
		{206, "bytes 0-1/4", "ab"},
		{206, "bytes 1-2/4", "b"},
		{206, "bytes 1-2/2", "bc"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Range", tc.header)
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.content))
		}))
		s, err := NewS3Adapter(S3Config{Endpoint: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		rc, err := s.GetRange(context.Background(), "obj", 1, 2)
		if err == nil {
			rc.Close()
			t.Errorf("accepted invalid response %v", tc)
		}
		srv.Close()
	}
}

func TestS3Pagination(t *testing.T) {
	for _, repeated := range []bool{true, false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/bucket" || !strings.Contains(r.URL.RawQuery, "prefix=x%20y%2F") {
				t.Error("wrong list path", r.URL)
			}
			if token := r.URL.Query().Get("continuation-token"); token != "" {
				if token != "a+b/ c=" {
					t.Errorf("wrong token %q", token)
				}
				if !repeated {
					io.WriteString(w, "<ListBucketResult><Contents><Key>x y/b</Key></Contents></ListBucketResult>")
					return
				}
			}
			io.WriteString(w, "<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>a+b/ c=</NextContinuationToken><Contents><Key>x y/a</Key></Contents></ListBucketResult>")
		}))
		s, err := NewS3Adapter(S3Config{Endpoint: srv.URL + "/bucket"})
		if err != nil {
			t.Fatal(err)
		}
		keys, err := s.ListPrefix(context.Background(), "x y/")
		srv.Close()
		if repeated && err == nil || !repeated && (err != nil || strings.Join(keys, ",") != "x y/a,x y/b") {
			t.Fatal(keys, err)
		}
	}
}
