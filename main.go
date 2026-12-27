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
	"unicode/utf8"
	"unsafe"
)

const (
	maxWidth = 60 // widest a meter gets
	gutter   = 3  // space between meters that are side by side

	minWidth   = 36 // narrowest a meter can be and still show its note
	labelWidth = 11 // the name and percentage before the bar
	noteWidth  = 15 // the longest note, such as "14.0 / 62.6 GiB"
)

const bufSize = 8 << 10 // more than the largest screen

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

// appendGiB drops the decimals from 100 GiB up, so that it stays within
// noteWidth columns.
func appendGiB(b []byte, used, total float64) []byte {
	decimals := 1
	if total >= 99.95 {
		decimals = 0
	}
	b = strconv.AppendFloat(b, used, 'f', decimals, 64)
	b = append(b, " / "...)
	b = strconv.AppendFloat(b, total, 'f', decimals, 64)
	return append(b, " GiB"...)
}

func percentOf(part, whole float64) float64 {
	if whole == 0 {
		return 0
	}
	return part / whole * 100
}

// Styles use the terminal's own colors, so they follow a light or dark theme.
const (
	reset = "\x1b[0m"
	bold  = "\x1b[1m"
	faint = "\x1b[2m"

	graphColor = "\x1b[36m" // cyan, drawn faint
)

func appendTimes(b []byte, s string, n int) []byte {
	for range n {
		b = append(b, s...)
	}
	return b
}

// moveTo appends the code that moves the cursor; the top left is 1, 1.
func moveTo(b []byte, row, col int) []byte {
	b = append(b, "\x1b["...)
	b = strconv.AppendInt(b, int64(row), 10)
	b = append(b, ';')
	b = strconv.AppendInt(b, int64(col), 10)
	return append(b, 'H')
}

// meter is one labelled value with its recent history.
type meter struct {
	name    string
	note    []byte          // extra detail, such as the temperature
	percent int             // latest value, 0 to 100
	history [maxWidth]uint8 // oldest first; 0 is empty, otherwise 1 + percent
}

func (m *meter) add(percent float64) {
	m.percent = int(min(max(percent, 0), 100) + 0.5)
	copy(m.history[:], m.history[1:])
	m.history[maxWidth-1] = 1 + uint8(m.percent)
}

// header appends the line with the name, percentage, bar and note.
func (m *meter) header(b []byte, width int) []byte {
	b = append(b, bold...)
	b = append(b, m.name...)
	b = appendTimes(b, " ", 5-len(m.name))
	if m.percent < 100 {
		b = append(b, ' ')
	}
	if m.percent < 10 {
		b = append(b, ' ')
	}
	b = strconv.AppendInt(b, int64(m.percent), 10)
	b = append(b, "%"+reset+"  "...)

	if width < minWidth { // too narrow for the note
		return m.bar(b, width-labelWidth)
	}
	b = m.bar(b, width-labelWidth-2-noteWidth)
	b = appendTimes(b, " ", 2+noteWidth-utf8.RuneCount(m.note))
	b = append(b, faint...)
	b = append(b, m.note...)
	return append(b, reset...)
}

// bar appends a thin bar, precise to half a column.
func (m *meter) bar(b []byte, width int) []byte {
	halves := (m.percent*width*2 + 50) / 100
	if m.percent > 0 {
		halves = max(halves, 1)
	}
	color := "\x1b[32m" // green
	if m.percent >= 85 {
		color = "\x1b[31m" // red
	} else if m.percent >= 60 {
		color = "\x1b[33m" // yellow
	}
	b = append(b, color...)
	b = appendTimes(b, "━", halves/2)
	b = appendTimes(b, "╸", halves%2)
	b = append(b, reset+faint...)
	b = appendTimes(b, "─", width-halves/2-halves%2)
	return append(b, reset...)
}

// graph appends one row of the history graph; row 0 is the bottom one.
func (m *meter) graph(b []byte, width, height, row int) []byte {
	b = appendTimes(b, " ", labelWidth) // line up with the bar
	h := m.history[maxWidth-(width-labelWidth):]

	// Before there is any history, draw only a baseline.
	empty := 0
	for empty < len(h) && h[empty] == 0 {
		empty++
	}
	b = append(b, faint...)
	if row == 0 {
		b = appendTimes(b, "▁", empty)
	} else {
		b = appendTimes(b, " ", empty)
	}

	b = append(b, graphColor...)
	for _, percent := range h[empty:] {
		// Each row has eight steps. Even 0% shows the lowest one.
		step := max(((int(percent)-1)*height*8+50)/100, 1) - row*8
		if step <= 0 {
			b = append(b, ' ')
		} else {
			b = append(b, levels[min(step, 8)-1]...)
		}
	}
	return append(b, reset...)
}

// layout says how the meters are arranged.
type layout struct {
	columns int // meters side by side
	graph   int // rows in each history graph, which is below the header
	gap     int // blank rows between meters
	width   int // columns in each meter
}

// layouts are tried in this order until one fits.
var layouts = [...]layout{
	{columns: 1, graph: 2, gap: 1},
	{columns: 2, graph: 2, gap: 1},
	{columns: 1, graph: 1, gap: 1},
	{columns: 2, graph: 1, gap: 1},
	{columns: 1, graph: 0, gap: 1},
	{columns: 1, graph: 0, gap: 0},
}

// height returns the rows needed for n meters and the footer.
func (l layout) height(n int) int {
	return (n+l.columns-1)/l.columns*(1+l.graph+l.gap) + 1
}

// fit picks the layout for n meters. One column stays free on each side.
func fit(n, rows, cols int) layout {
	var l layout
	for _, l = range layouts {
		l.width = min((cols-2-gutter*(l.columns-1))/l.columns, maxWidth)
		if l.height(n) <= rows && (l.columns == 1 || l.width >= minWidth) {
			break
		}
	}
	l.width = max(l.width, labelWidth)
	return l
}

type monitor struct {
	stat, meminfo *procFile
	hasGPU        bool
	busy, total   uint64
	meters        [4]meter // CPU, RAM, GPU, VRAM
	shown         int      // meters with a reading: 4, or 2 without a GPU
	size          struct{ rows, cols, x, y uint16 }
	last          layout
}

func newMonitor() *monitor {
	m := &monitor{
		stat:    openProc("/proc/stat"),
		meminfo: openProc("/proc/meminfo"),
		hasGPU:  openGPU(),
	}
	for i, name := range [...]string{"CPU", "RAM", "GPU", "VRAM"} {
		m.meters[i].name = name
	}
	m.busy, m.total = cpuTimes(m.stat.read())
	return m
}

// update takes a new reading.
func (m *monitor) update() {
	cpu, ram, load, vram := &m.meters[0], &m.meters[1], &m.meters[2], &m.meters[3]

	busy, total := cpuTimes(m.stat.read())
	cpu.add(percentOf(float64(busy-m.busy), float64(total-m.total)))
	m.busy, m.total = busy, total

	used, size := memory(m.meminfo.read())
	ram.add(percentOf(used, size))
	ram.note = appendGiB(ram.note[:0], used, size)

	m.shown = 2
	if !m.hasGPU {
		return
	}
	if g, ok := readGPU(); ok {
		load.add(g.load)
		load.note = append(strconv.AppendFloat(load.note[:0], g.temp, 'f', 0, 64), "°C"...)
		vram.add(percentOf(g.usedGiB, g.totalGiB))
		vram.note = appendGiB(vram.note[:0], g.usedGiB, g.totalGiB)
		m.shown = 4
	}
}

// resize asks the terminal for its size.
func (m *monitor) resize() {
	syscall.Syscall(syscall.SYS_IOCTL, uintptr(syscall.Stdout), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&m.size)))
	if m.size.rows == 0 || m.size.cols == 0 { // not a terminal
		m.size.rows, m.size.cols = 24, 80
	}
}

// draw appends the whole screen to b.
func (m *monitor) draw(b []byte) []byte {
	rows := int(m.size.rows)
	l := fit(m.shown, rows, int(m.size.cols))
	if l != m.last {
		b = append(b, "\x1b[2J"...)
		m.last = l
	}

	// Go row by row and clear the rest of each row, so that anything typed
	// into the terminal disappears again.
	row := 1
	for first := 0; first < m.shown; first += l.columns {
		for line := range 1 + l.graph {
			if row > rows {
				return b
			}
			b = moveTo(b, row, 2)
			for i := first; i < min(first+l.columns, m.shown); i++ {
				if i > first {
					b = appendTimes(b, " ", gutter)
				}
				if line == 0 {
					b = m.meters[i].header(b, l.width)
				} else {
					b = m.meters[i].graph(b, l.width, l.graph, l.graph-line)
				}
			}
			b = append(b, "\x1b[K"...)
			row++
		}
		if l.gap > 0 && row <= rows {
			b = moveTo(b, row, 1)
			b = append(b, "\x1b[K"...)
			row++
		}
	}
	if row > rows {
		return b
	}
	b = moveTo(b, row, 2)
	b = append(b, faint...)
	total := l.columns*(l.width+gutter) - gutter
	if m.shown == 2 {
		b = append(b, "No NVIDIA GPU"...)
		if total >= 30 {
			b = append(b, " · "...)
		}
	}
	if m.shown == 4 && total >= 14 || total >= 30 {
		b = append(b, "Ctrl+C to quit"...)
	}
	return append(b, reset+"\x1b[J"...)
}

func main() {
	runtime.GOMAXPROCS(1) // one reading a second needs no parallelism

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)

	m := newMonitor()
	buf := make([]byte, 0, bufSize)

	// Use a separate screen, hide the cursor and turn off line wrapping.
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?7l")
	defer os.Stdout.WriteString("\x1b[?7h\x1b[?25h\x1b[?1049l")

	tick := time.NewTicker(time.Second)
	defer tick.Stop()

	time.Sleep(100 * time.Millisecond) // CPU use needs two readings
	m.update()
	for {
		m.resize()
		os.Stdout.Write(m.draw(buf[:0]))
		select {
		case <-ctx.Done():
			return
		case <-resized: // draw again at the new size
		case <-tick.C:
			m.update()
		}
	}
}
