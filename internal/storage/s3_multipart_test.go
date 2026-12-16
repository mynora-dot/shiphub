package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"shiphub/internal/config"
)

func TestS3MultipartRetryAndCleanup(t *testing.T) {
	const part = 8 << 20
	data := make([]byte, 17<<20)
	data[0], data[part], data[2*part] = 1, 2, 3
	for _, test := range []string{"retry", "denied", "cancel"} {
		t.Run(test, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var counts [4]atomic.Int32
			var bytesRead atomic.Int64
			var completed, aborted atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				switch {
				case r.Method == "POST" && q.Has("uploads"):
					if r.Header.Get("Content-Type") != "application/zip" || r.Header.Get("Content-Disposition") != Disposition("app.zip") || r.Header.Get("Cache-Control") == "" {
						t.Error("missing metadata")
					}
					fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>test-private</UploadId></InitiateMultipartUploadResult>`)
				case q.Get("uploadId") != "test-private":
					t.Error("missing upload id")
					w.WriteHeader(400)
				case r.Method == "PUT":
					number, _ := strconv.Atoi(q.Get("partNumber"))
					if number < 1 || number > 3 {
						t.Error("unexpected part")
						w.WriteHeader(400)
						return
					}
					var start [1]byte
					_, err := io.ReadFull(r.Body, start[:])
					n, e := io.Copy(io.Discard, r.Body)
					if e != nil || err != nil {
						if test == "retry" {
							t.Error("part interrupted")
						}
						return
					}
					bytesRead.Add(n + 1)
					if int(start[0]) != number || n+1 != int64(min(part, len(data)-(number-1)*part)) {
						t.Error("bad file section")
					}
					if counts[number].Add(1) == 1 && number == 1 {
						switch test {
						case "retry":
							w.WriteHeader(503)
							fmt.Fprint(w, `<Error><Code>ServiceUnavailable</Code></Error>`)
						case "denied":
							w.WriteHeader(403)
							fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>test-private</Message></Error>`)
						case "cancel":
							cancel()
						}
						return
					}
					w.Header().Set("ETag", fmt.Sprintf(`"part-%d"`, number))
				case r.Method == "POST":
					raw, _ := io.ReadAll(r.Body)
					for i := 1; i <= 3; i++ {
						if !bytes.Contains(raw, []byte(fmt.Sprintf("part-%d", i))) {
							t.Error("missing completed part")
						}
					}
					completed.Add(1)
					fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>done</ETag></CompleteMultipartUploadResult>`)
				case r.Method == "DELETE":
					aborted.Add(1)
					w.WriteHeader(204)
				default:
					t.Error("unexpected request")
				}
			}))
			defer srv.Close()
			p, err := newS3("r2", config.Provider{Type: "cloudflare-r2", Region: "auto", Endpoint: srv.URL, Bucket: "test-bucket"}, func(string) (string, string, string, bool, error) {
				return "key", "secret", "", true, nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = p.PutObject(ctx, "app.zip", bytes.NewReader(data), int64(len(data)), "application/zip")
			if test == "retry" {
				if err != nil || bytesRead.Load() != 25<<20 || counts[1].Load() != 2 || counts[2].Load() != 1 || counts[3].Load() != 1 || completed.Load() != 1 || aborted.Load() != 0 {
					t.Fatalf("sent %d bytes, completed %d, aborted %d: %v", bytesRead.Load(), completed.Load(), aborted.Load(), err)
				}
				return
			}
			if err == nil || aborted.Load() != 1 || completed.Load() != 0 || strings.Contains(err.Error(), "test-private") ||
				test == "denied" && !strings.Contains(err.Error(), "403") || test == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("unexpected failure or cleanup: %v, aborts %d", err, aborted.Load())
			}
		})
	}
}
