// trio shows CPU, RAM and NVIDIA GPU usage in the terminal.
//
// Once running, an update allocates no memory and starts no processes: the
// /proc files stay open, the GPU is read through NVML, and each screen is
// built in one reused buffer and written with a single call.
package main

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"
)

const width = 40 // characters in each bar and history graph

var levels = [...]string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}

// procFile is a /proc file that is opened once and re-read from the start.
type procFile struct {
	fd  int
	buf [256]byte // the values trio needs are all at the start of the file
}

func openProc(path string) *procFile {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		panic(path + ": " + err.Error())
	}
	return &procFile{fd: fd}
}

func (f *procFile) read() []byte {
	n, err := syscall.Pread(f.fd, f.buf[:], 0)
	if err != nil {
		return nil
	}
	return f.buf[:n]
}

// number reads the next unsigned integer in b and returns what follows it.
func number(b []byte) (uint64, []byte) {
	i := 0
	for i < len(b) && (b[i] < '0' || b[i] > '9') {
		i++
	}
	var n uint64
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		n = n*10 + uint64(b[i]-'0')
		i++
	}
	return n, b[i:]
}

// cpuTimes returns the busy and total CPU time since boot from /proc/stat.
func cpuTimes(stat []byte) (busy, total uint64) {
	line, _, _ := bytes.Cut(stat, []byte("\n")) // cpu user nice system idle iowait irq softirq steal ...
	for i := range 8 {                          // guest time is already counted in user
		var n uint64
		n, line = number(line)
		total += n
		if i != 3 && i != 4 { // not idle or iowait
			busy += n
		}
	}
	return busy, total
}

// memory returns used and total RAM in GiB from /proc/meminfo.
func memory(meminfo []byte) (used, total float64) {
	field := func(name []byte) float64 {
		_, rest, found := bytes.Cut(meminfo, name)
		if !found {
			return 0
		}
		kib, _ := number(rest)
		return float64(kib) / (1 << 20)
	}
	total = field([]byte("MemTotal:"))
	return total - field([]byte("MemAvailable:")), total
}

// meter is one labelled bar with its recent history.
type meter struct {
	name    string
	history [width]uint8 // 0 is empty, otherwise 1 + index into levels
}

// draw appends the meter to b, up to where its note goes.
func (m *meter) draw(b []byte, percent float64) []byte {
	percent = min(max(percent, 0), 100)
	copy(m.history[:], m.history[1:])
	m.history[width-1] = 1 + uint8(percent/100*float64(len(levels)-1)+0.5)

	color := "\x1b[32m" // green
	if percent >= 85 {
		color = "\x1b[31m" // red
	} else if percent >= 60 {
		color = "\x1b[33m" // yellow
	}
	filled := int(percent/100*width + 0.5)

	b = append(b, m.name...)
	b = append(b, "     "[len(m.name):]...)
	b = append(b, color...)
	for i := range width {
		if i == filled {
			b = append(b, "\x1b[90m"...)
		}
		if i < filled {
			b = append(b, "█"...)
		} else {
			b = append(b, "░"...)
		}
	}
	b = append(b, "\x1b[0m "...)
	whole := int64(percent + 0.5)
	if whole < 100 {
		b = append(b, ' ')
	}
	if whole < 10 {
		b = append(b, ' ')
	}
	b = strconv.AppendInt(b, whole, 10)
	return append(b, "%  "...)
}

// graph ends the meter's first line and appends its history graph.
func (m *meter) graph(b []byte) []byte {
	b = append(b, "\x1b[K\n     \x1b[36m"...)
	for _, level := range m.history {
		if level == 0 {
			b = append(b, ' ')
		} else {
			b = append(b, levels[level-1]...)
		}
	}
	return append(b, "\x1b[0m\x1b[K\n\x1b[K\n"...)
}

func appendGiB(b []byte, used, total float64) []byte {
	b = strconv.AppendFloat(b, used, 'f', 1, 64)
	b = append(b, " / "...)
	b = strconv.AppendFloat(b, total, 'f', 1, 64)
	return append(b, " GiB"...)
}

func percentOf(part, whole float64) float64 {
	if whole == 0 {
		return 0
	}
	return part / whole * 100
}

type monitor struct {
	stat, meminfo        *procFile
	hasGPU               bool
	busy, total          uint64
	cpu, ram, load, vram meter
}

func newMonitor() *monitor {
	m := &monitor{
		stat:    openProc("/proc/stat"),
		meminfo: openProc("/proc/meminfo"),
		hasGPU:  openGPU(),
		cpu:     meter{name: "CPU"},
		ram:     meter{name: "RAM"},
		load:    meter{name: "GPU"},
		vram:    meter{name: "VRAM"},
	}
	m.busy, m.total = cpuTimes(m.stat.read())
	return m
}

// frame takes a new reading and appends the whole screen to b.
func (m *monitor) frame(b []byte) []byte {
	b = append(b, "\x1b[H\x1b[1mtrio\x1b[0m  Ctrl+C to quit\x1b[K\n\x1b[K\n"...)

	busy, total := cpuTimes(m.stat.read())
	b = m.cpu.draw(b, percentOf(float64(busy-m.busy), float64(total-m.total)))
	b = m.cpu.graph(b)
	m.busy, m.total = busy, total

	used, size := memory(m.meminfo.read())
	b = m.ram.draw(b, percentOf(used, size))
	b = appendGiB(b, used, size)
	b = m.ram.graph(b)

	var g gpu
	ok := false
	if m.hasGPU {
		g, ok = readGPU()
	}
	if ok {
		b = m.load.draw(b, g.load)
		b = strconv.AppendFloat(b, g.temp, 'f', 0, 64)
		b = append(b, "°C"...)
		b = m.load.graph(b)
		b = m.vram.draw(b, percentOf(g.usedGiB, g.totalGiB))
		b = appendGiB(b, g.usedGiB, g.totalGiB)
		b = m.vram.graph(b)
	} else {
		b = append(b, "GPU  no reading from the NVIDIA driver\x1b[K\n"...)
	}
	return append(b, "\x1b[J"...)
}

func main() {
	runtime.GOMAXPROCS(1) // one reading a second needs no parallelism

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	m := newMonitor()
	buf := make([]byte, 0, 4096)

	// Use a separate screen, hide the cursor and turn off line wrapping.
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?7l")
	defer os.Stdout.WriteString("\x1b[?7h\x1b[?25h\x1b[?1049l")

	tick := time.NewTicker(time.Second)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		os.Stdout.Write(m.frame(buf[:0]))
	}
}
