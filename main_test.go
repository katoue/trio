package main

import "testing"

func TestCPUTimes(t *testing.T) {
	busy, total := cpuTimes([]byte("cpu  10 1 5 100 4 2 3 1 7 0\ncpu0 9 9 9 9 9 9 9 9 9 9\n"))
	if busy != 22 || total != 126 {
		t.Fatalf("got busy %d, total %d; want 22, 126", busy, total)
	}
}

func TestMemory(t *testing.T) {
	used, total := memory([]byte("MemTotal: 8388608 kB\nMemFree: 1048576 kB\nMemAvailable: 6291456 kB\n"))
	if used != 2 || total != 8 {
		t.Fatalf("got %v / %v GiB; want 2 / 8", used, total)
	}
}

func TestFrameDoesNotAllocate(t *testing.T) {
	m := newMonitor()
	buf := make([]byte, 0, 4096)
	if n := testing.AllocsPerRun(100, func() { m.frame(buf[:0]) }); n != 0 {
		t.Fatalf("frame allocates %v times", n)
	}
}

func BenchmarkFrame(b *testing.B) {
	m := newMonitor()
	buf := make([]byte, 0, 4096)
	b.ReportAllocs()
	for b.Loop() {
		m.frame(buf[:0])
	}
}
