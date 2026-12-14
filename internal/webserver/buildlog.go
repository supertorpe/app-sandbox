package webserver

import "sync"

const defaultBuildLogCap = 256 * 1024

// runBuildLog is a bounded, append-only byte buffer for one run's build
// output. It drops oldest bytes when over capacity and tracks the monotonic
// start offset so readers can detect truncation.
type runBuildLog struct {
	mu    sync.Mutex
	buf   []byte
	start int64
	cap   int
}

func newRunBuildLog(capBytes int) *runBuildLog {
	if capBytes <= 0 {
		capBytes = defaultBuildLogCap
	}
	return &runBuildLog{cap: capBytes}
}

func (l *runBuildLog) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if len(l.buf) > l.cap {
		drop := len(l.buf) - l.cap
		l.buf = l.buf[drop:]
		l.start += int64(drop)
	}
	return len(p), nil
}

func (l *runBuildLog) Read(offset int64) (data []byte, start, next int64, truncated bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	start = l.start
	end := l.start + int64(len(l.buf))
	next = end
	if len(l.buf) == 0 {
		return nil, 0, 0, false
	}
	if offset < l.start {
		truncated = true
		offset = l.start
	}
	if offset > end {
		return nil, start, end, false
	}
	from := int(offset - l.start)
	to := len(l.buf)
	out := make([]byte, to-from)
	copy(out, l.buf[from:to])
	return out, start, end, truncated
}
