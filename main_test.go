package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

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

// busyMonitor returns a monitor with full graphs.
func busyMonitor() *monitor {
	m := newMonitor()
	m.update()
	for i := range m.meters {
		for j := range m.meters[i].history {
			m.meters[i].history[j] = 101
		}
	}
	return m
}

func TestFrameDoesNotAllocate(t *testing.T) {
	m := busyMonitor()
	m.shown = 4
	for _, size := range [][2]uint16{{50, 200}, {12, 130}, {24, 80}, {10, 40}, {3, 5}, {1, 1}} {
		m.size.rows, m.size.cols = size[0], size[1]
		if n := len(m.draw(nil)); n > bufSize {
			t.Fatalf("%v: screen is %d bytes, more than bufSize", size, n)
		}
	}
	m.resize()
	buf := make([]byte, 0, bufSize)
	if n := testing.AllocsPerRun(100, func() { m.update(); m.resize(); m.draw(buf[:0]) }); n != 0 {
		t.Fatalf("frame allocates %v times", n)
	}
}

var escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// Every line must fit, whatever the size of the terminal.
func TestDrawFits(t *testing.T) {
	m := busyMonitor()
	for i := range m.meters {
		m.meters[i].percent = 100
		m.meters[i].note = appendGiB(nil, []float64{1.5, 99.9, 503.2, 2015}[i], []float64{8, 99.94, 503.5, 2015.4}[i])
	}
	for _, m.shown = range []int{2, 4} {
		for rows := 1; rows <= 40; rows++ {
			for cols := 16; cols <= 140; cols++ {
				m.size.rows, m.size.cols = uint16(rows), uint16(cols)
				screen := string(m.draw(nil))
				for _, part := range strings.Split(screen, "\x1b[K") {
					start := strings.LastIndex(part, "H")
					var row, col int
					i := strings.Index(part, "\x1b[")
					if strings.HasPrefix(part, "\x1b[2J") {
						i += len("\x1b[2J")
					}
					if start < 0 {
						continue
					}
					fmt.Sscanf(part[i:], "\x1b[%d;%dH", &row, &col)
					text := escapes.ReplaceAllString(part, "")
					if row < 1 || row > rows || col-1+utf8.RuneCountInString(text) >= cols {
						t.Fatalf("%d meters in %dx%d: %q is outside at row %d", m.shown, cols, rows, text, row)
					}
				}
			}
		}
	}
}

func BenchmarkFrame(b *testing.B) {
	m := newMonitor()
	buf := make([]byte, 0, bufSize)
	b.ReportAllocs()
	for b.Loop() {
		m.update()
		m.resize()
		m.draw(buf[:0])
	}
}
