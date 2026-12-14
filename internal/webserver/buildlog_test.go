package webserver

import (
	"sync"
	"testing"
)

func TestRunBuildLog_ReadEmpty(t *testing.T) {
	l := newRunBuildLog(16)
	data, start, next, truncated := l.Read(0)
	if data != nil || start != 0 || next != 0 || truncated {
		t.Fatalf("got data=%q start=%d next=%d truncated=%v", string(data), start, next, truncated)
	}
}

func TestRunBuildLog_WriteRead(t *testing.T) {
	l := newRunBuildLog(64)
	if _, err := l.Write([]byte("hello ")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Write([]byte("world")); err != nil {
		t.Fatal(err)
	}
	data, start, next, truncated := l.Read(0)
	if truncated || start != 0 || next != 11 || string(data) != "hello world" {
		t.Fatalf("got data=%q start=%d next=%d truncated=%v", string(data), start, next, truncated)
	}
	data, _, next2, truncated2 := l.Read(6)
	if truncated2 || next2 != 11 || string(data) != "world" {
		t.Fatalf("got data=%q next=%d truncated=%v", string(data), next2, truncated2)
	}
}

func TestRunBuildLog_TruncatesOldest(t *testing.T) {
	l := newRunBuildLog(5)
	_, _ = l.Write([]byte("abc"))
	_, _ = l.Write([]byte("defg")) // total 7, keep last 5 => "cdefg", start=2
	data, start, next, truncated := l.Read(0)
	if !truncated || start != 2 || next != 7 || string(data) != "cdefg" {
		t.Fatalf("got data=%q start=%d next=%d truncated=%v", string(data), start, next, truncated)
	}
	// reading from retained start is not truncated
	data, start, next, truncated = l.Read(2)
	if truncated || start != 2 || next != 7 || string(data) != "cdefg" {
		t.Fatalf("got data=%q start=%d next=%d truncated=%v", string(data), start, next, truncated)
	}
}

func TestRunBuildLog_OffsetPastEndClamped(t *testing.T) {
	l := newRunBuildLog(16)
	_, _ = l.Write([]byte("abc"))
	data, start, next, truncated := l.Read(99)
	if truncated || start != 0 || next != 3 || len(data) != 0 {
		t.Fatalf("got data=%q start=%d next=%d truncated=%v", string(data), start, next, truncated)
	}
}

func TestRunBuildLog_ConcurrentWriteRead(t *testing.T) {
	l := newRunBuildLog(64)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = l.Write([]byte("x"))
				_, _, _, _ = l.Read(0)
			}
		}()
	}
	wg.Wait()
	_, start, next, _ := l.Read(0)
	if next-start > 64 {
		t.Fatalf("retained=%d want <= 64", next-start)
	}
}
