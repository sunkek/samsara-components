package s3_test

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	s3comp "github.com/sunkek/samsara-components/s3"
)

// fakeBucket serves just enough of the S3 API for DeleteByPrefix. Like S3, it
// lists and deletes at most 1000 keys a request, and reports an object it could
// not delete inside a 200 response.
type fakeBucket struct {
	keys   []string
	locked map[string]bool
}

func (b *fakeBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const limit = 1000
	switch r.Method {
	case http.MethodHead:
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		start := 0
		if token := r.URL.Query().Get("continuation-token"); token != "" {
			_, _ = fmt.Sscan(token, &start)
		}
		end := min(start+limit, len(b.keys))
		var out strings.Builder
		fmt.Fprintf(&out, "<ListBucketResult><IsTruncated>%t</IsTruncated>", end < len(b.keys))
		if end < len(b.keys) {
			fmt.Fprintf(&out, "<NextContinuationToken>%d</NextContinuationToken>", end)
		}
		for _, k := range b.keys[start:end] {
			fmt.Fprintf(&out, "<Contents><Key>%s</Key></Contents>", k)
		}
		out.WriteString("</ListBucketResult>")
		_, _ = io.WriteString(w, out.String())
	case http.MethodPost:
		var req struct {
			Objects []struct {
				Key string `xml:"Key"`
			} `xml:"Object"`
		}
		if err := xml.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Objects) > limit {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<Error><Code>MalformedXML</Code></Error>")
			return
		}
		gone := map[string]bool{}
		out := "<DeleteResult>"
		for _, o := range req.Objects {
			if b.locked[o.Key] {
				out += "<Error><Key>" + o.Key + "</Key><Code>AccessDenied</Code></Error>"
				continue
			}
			gone[o.Key] = true
		}
		var left []string
		for _, k := range b.keys {
			if !gone[k] {
				left = append(left, k)
			}
		}
		b.keys = left
		_, _ = io.WriteString(w, out+"</DeleteResult>")
	}
}

func startWithBucket(t *testing.T, b *fakeBucket) s3comp.Storage {
	t.Helper()
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	comp := s3comp.New(s3comp.Config{
		Endpoint: srv.URL, Region: "us-east-1", KeyID: "id", Secret: "secret", PathStyleForcing: true,
	})
	ctx, cancel := context.WithCancel(context.Background())
	ready, exited := make(chan struct{}), make(chan error, 1)
	go func() { exited <- comp.Start(ctx, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-exited:
		cancel()
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { cancel(); <-exited })
	return comp
}

func numberedKeys(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("user/7/%04d", i)
	}
	return keys
}

func TestDeleteByPrefix_MoreThanOneRequestHolds(t *testing.T) {
	bucket := &fakeBucket{keys: numberedKeys(2345)}
	n, err := startWithBucket(t, bucket).DeleteByPrefix(context.Background(), "b", "user/7/")
	if err != nil || n != 2345 || len(bucket.keys) != 0 {
		t.Fatalf("deleted %d, %d left, err %v; want all 2345 gone", n, len(bucket.keys), err)
	}
}

func TestDeleteByPrefix_ReportsObjectsThatStay(t *testing.T) {
	bucket := &fakeBucket{keys: numberedKeys(1200), locked: map[string]bool{"user/7/0003": true, "user/7/1100": true}}
	n, err := startWithBucket(t, bucket).DeleteByPrefix(context.Background(), "b", "user/7/")
	if err == nil {
		t.Fatal("two objects were not deleted, but no error was returned")
	}
	if !strings.Contains(err.Error(), "user/7/0003") || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("error does not say what stayed and why: %v", err)
	}
	if n != 1198 || len(bucket.keys) != 2 {
		t.Errorf("deleted %d, %d left; want 1198 and 2", n, len(bucket.keys))
	}
}
