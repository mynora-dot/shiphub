package scheduler

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestProgressWrappers(t *testing.T) {
	var mu sync.Mutex
	var last Progress
	ctx := WithProgress(context.Background(), func(p Progress) {
		mu.Lock()
		last = p
		mu.Unlock()
	})

	data := bytes.Repeat([]byte("a"), 1024)
	rc := WrapReadCloser(ctx, io.NopCloser(bytes.NewReader(data)), "下载产物", "v1.0.0 / demo.dmg", 1, 3, int64(len(data)))
	got, err := io.ReadAll(rc)
	if err != nil || len(got) != len(data) {
		t.Fatalf("read failed: len=%d err=%v", len(got), err)
	}
	mu.Lock()
	if last.Stage != "下载产物" || last.BytesDone != 1024 || last.BytesTotal != 1024 || last.Percent != 100 {
		t.Fatalf("unexpected read progress: %+v", last)
	}
	mu.Unlock()

	tmp := filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	f, err := os.Open(tmp)
	if err != nil {
		t.Fatalf("open tmp: %v", err)
	}
	defer f.Close()

	wrapped := WrapFile(ctx, f, "上传至 aliyun-oss", "v1.0.0 / demo.dmg", 1, 3, int64(len(data)))
	ra, ok := wrapped.(io.ReaderAt)
	if !ok {
		t.Fatal("wrapped file must implement io.ReaderAt for multipart uploads")
	}
	if _, ok := wrapped.(io.ReadSeeker); !ok {
		t.Fatal("wrapped file must implement io.ReadSeeker")
	}
	buf := make([]byte, 512)
	if _, err := ra.ReadAt(buf, 0); err != nil {
		t.Fatalf("ReadAt 0: %v", err)
	}
	if _, err := ra.ReadAt(buf, 512); err != nil {
		t.Fatalf("ReadAt 512: %v", err)
	}
	mu.Lock()
	if last.Stage != "上传至 aliyun-oss" || last.BytesDone != 1024 || last.Percent != 100 {
		t.Fatalf("unexpected file upload progress: %+v", last)
	}
	mu.Unlock()
}
