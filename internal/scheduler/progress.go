package scheduler

import (
	"context"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Progress describes the live execution state of an active sync job.
type Progress struct {
	Stage       string `json:"stage"`
	CurrentItem string `json:"current_item,omitempty"`
	DoneItems   int    `json:"done_items,omitempty"`
	TotalItems  int    `json:"total_items,omitempty"`
	BytesDone   int64  `json:"bytes_done,omitempty"`
	BytesTotal  int64  `json:"bytes_total,omitempty"`
	Percent     int    `json:"percent"`
	SpeedBPS    int64  `json:"speed_bps,omitempty"`
	UpdatedAt   string `json:"updated_at"`
}

type progressReporterKey struct{}

// ProgressReporter receives live progress updates for a running job.
type ProgressReporter func(Progress)

// WithProgress attaches a progress reporter callback to ctx.
func WithProgress(ctx context.Context, fn ProgressReporter) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressReporterKey{}, fn)
}

// ReportProgress publishes a progress snapshot if ctx carries a reporter.
func ReportProgress(ctx context.Context, p Progress) {
	fn, ok := ctx.Value(progressReporterKey{}).(ProgressReporter)
	if !ok || fn == nil {
		return
	}
	if p.Percent < 0 {
		p.Percent = 0
	}
	if p.Percent > 100 {
		p.Percent = 100
	}
	if p.Percent == 0 && p.BytesTotal > 0 && p.BytesDone > 0 {
		p.Percent = int(min(int64(100), p.BytesDone*100/p.BytesTotal))
	} else if p.Percent == 0 && p.TotalItems > 0 && p.DoneItems > 0 {
		p.Percent = min(100, p.DoneItems*100/p.TotalItems)
	}
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	fn(p)
}

type transferTracker struct {
	ctx        context.Context
	stage      string
	item       string
	doneItems  int
	totalItems int
	totalBytes int64
	doneBytes  atomic.Int64
	startedAt  time.Time
	mu         sync.Mutex
	lastReport time.Time
}

func newTransferTracker(ctx context.Context, stage, item string, doneItems, totalItems int, totalBytes int64) *transferTracker {
	t := &transferTracker{
		ctx:        ctx,
		stage:      stage,
		item:       item,
		doneItems:  doneItems,
		totalItems: totalItems,
		totalBytes: totalBytes,
		startedAt:  time.Now(),
	}
	t.emit(true)
	return t
}

func (t *transferTracker) add(n int) {
	if n <= 0 {
		return
	}
	cur := t.doneBytes.Add(int64(n))
	force := t.totalBytes > 0 && cur >= t.totalBytes
	t.emit(force)
}

func (t *transferTracker) emit(force bool) {
	now := time.Now()
	t.mu.Lock()
	if !force && !t.lastReport.IsZero() && now.Sub(t.lastReport) < 250*time.Millisecond {
		t.mu.Unlock()
		return
	}
	t.lastReport = now
	t.mu.Unlock()

	done := t.doneBytes.Load()
	if t.totalBytes > 0 && done > t.totalBytes {
		done = t.totalBytes
	}
	var pct int
	if t.totalBytes > 0 {
		pct = int(min(int64(100), done*100/t.totalBytes))
	} else if t.totalItems > 0 {
		pct = min(100, t.doneItems*100/t.totalItems)
	}
	var speed int64
	if elapsed := now.Sub(t.startedAt).Seconds(); elapsed >= 0.1 && done > 0 {
		speed = int64(float64(done) / elapsed)
	}
	ReportProgress(t.ctx, Progress{
		Stage:       t.stage,
		CurrentItem: t.item,
		DoneItems:   t.doneItems,
		TotalItems:  t.totalItems,
		BytesDone:   done,
		BytesTotal:  t.totalBytes,
		Percent:     pct,
		SpeedBPS:    speed,
	})
}

type progressReadCloser struct {
	io.ReadCloser
	tracker *transferTracker
}

func (r *progressReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.tracker.add(n)
	}
	if err == io.EOF {
		r.tracker.emit(true)
	}
	return n, err
}

// WrapReadCloser wraps an io.ReadCloser to emit throttled byte-level progress.
func WrapReadCloser(ctx context.Context, rc io.ReadCloser, stage, item string, doneItems, totalItems int, totalBytes int64) io.ReadCloser {
	if ctx.Value(progressReporterKey{}) == nil {
		return rc
	}
	return &progressReadCloser{
		ReadCloser: rc,
		tracker:    newTransferTracker(ctx, stage, item, doneItems, totalItems, totalBytes),
	}
}

type progressFile struct {
	f       *os.File
	tracker *transferTracker
}

func (p *progressFile) Read(b []byte) (int, error) {
	n, err := p.f.Read(b)
	if n > 0 {
		p.tracker.add(n)
	}
	if err == io.EOF {
		p.tracker.emit(true)
	}
	return n, err
}

func (p *progressFile) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.f.ReadAt(b, off)
	if n > 0 {
		p.tracker.add(n)
	}
	return n, err
}

func (p *progressFile) Seek(offset int64, whence int) (int64, error) {
	return p.f.Seek(offset, whence)
}

// WrapFile wraps an *os.File while preserving io.Reader, io.ReaderAt, and io.Seeker
// so both single-part and parallel multipart uploads report live progress.
func WrapFile(ctx context.Context, f *os.File, stage, item string, doneItems, totalItems int, totalBytes int64) io.Reader {
	if ctx.Value(progressReporterKey{}) == nil {
		return f
	}
	return &progressFile{
		f:       f,
		tracker: newTransferTracker(ctx, stage, item, doneItems, totalItems, totalBytes),
	}
}
