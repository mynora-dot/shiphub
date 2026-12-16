package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"shiphub/internal/config"
)

func TestAliProbeDetectsMultipartDenied(t *testing.T) {
	var deleted atomic.Bool
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PUT":
			_, _ = io.Copy(io.Discard, r.Body)
		case "GET":
			fmt.Fprint(w, "shiphub probe\n")
		case "POST":
			w.WriteHeader(403)
			fmt.Fprint(w, `<Error><Code>AccessDenied</Code></Error>`)
		case "DELETE":
			deleted.Store(true)
			w.WriteHeader(204)
		}
	}))
	defer origin.Close()
	driver, err := newAliOSS("oss", config.Provider{Endpoint: origin.URL, Bucket: "test-bucket", Region: "cn-hangzhou"},
		func(string) (string, string, string, bool, error) { return "key", "secret", "", true, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = driver.HealthCheck(context.Background())
	if err == nil || !strings.Contains(err.Error(), "multipart") || !strings.Contains(err.Error(), "403") || !deleted.Load() {
		t.Fatalf("multipart probe did not detect denial or clean up: %v", err)
	}
}

func TestAliMultipartUpload(t *testing.T) {
	const partSize = 8 << 20
	data := make([]byte, 2*partSize)
	data[0], data[partSize] = 'a', 'b'
	for _, scenario := range []string{"retry", "cancel", "denied"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var first, second, completed, aborted atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				switch {
				case r.Method == "POST" && q.Has("uploads"):
					if r.Header.Get("Content-Disposition") != Disposition("app.zip") ||
						r.Header.Get("Cache-Control") == "" || r.Header.Get("Content-Type") != "application/zip" {
						t.Error("lost artifact metadata")
					}
					fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>private-id</UploadId></InitiateMultipartUploadResult>`)
				case q.Get("uploadId") != "private-id":
					t.Error("missing upload ID")
					w.WriteHeader(400)
				case r.Method == "PUT":
					var start [1]byte
					_, err := io.ReadFull(r.Body, start[:])
					n, readErr := io.Copy(io.Discard, r.Body)
					if ctx.Err() != nil {
						return // A sibling part was canceled mid-request.
					}
					if err != nil || readErr != nil || n+1 != partSize {
						t.Errorf("bad part size %d", n+1)
					}
					if q.Get("partNumber") == "1" && start[0] == 'a' {
						if first.Add(1) == 1 {
							switch scenario {
							case "cancel":
								cancel()
								return
							case "denied":
								w.WriteHeader(403)
								fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>private-message</Message></Error>`)
							default:
								w.WriteHeader(503)
								fmt.Fprint(w, `<Error><Code>ServiceUnavailable</Code></Error>`)
							}
							return
						}
					} else if q.Get("partNumber") == "2" && start[0] == 'b' {
						second.Add(1)
					} else {
						t.Error("uploaded wrong file section")
					}
					w.Header().Set("ETag", `"part-`+q.Get("partNumber")+`"`)
				case r.Method == "POST":
					completed.Add(1)
					fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>done</ETag></CompleteMultipartUploadResult>`)
				case r.Method == "DELETE":
					aborted.Add(1)
					w.WriteHeader(204)
				default:
					w.WriteHeader(400)
				}
			}))
			defer origin.Close()
			driver, err := newAliOSS("oss", config.Provider{
				Endpoint: origin.URL, Bucket: "shiphub-assets", Region: "cn-hangzhou",
			}, func(string) (string, string, string, bool, error) {
				return "test-key", "test-secret", "", true, nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = driver.PutObject(ctx, "releases/app.zip", bytes.NewReader(data), int64(len(data)), "application/zip")
			if scenario == "retry" {
				if err != nil || first.Load() != 2 || second.Load() != 1 || completed.Load() != 1 || aborted.Load() != 0 {
					t.Fatalf("parts %d/%d, complete %d, abort %d: %v", first.Load(), second.Load(), completed.Load(), aborted.Load(), err)
				}
				return
			}
			if err == nil || aborted.Load() != 1 || completed.Load() != 0 || strings.Contains(err.Error(), "private") {
				t.Fatalf("failed upload not safely aborted: %v", err)
			}
			if scenario == "cancel" && !errors.Is(err, context.Canceled) || scenario == "denied" && !strings.Contains(err.Error(), "HTTP 403") {
				t.Fatalf("missing failure cause: %v", err)
			}
		})
	}
}
