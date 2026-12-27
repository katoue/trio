# trio

A tiny terminal monitor for CPU, RAM and NVIDIA GPU on Linux.

![trio showing CPU, RAM, GPU and VRAM bars with history graphs](screenshot.png)

It shows four bars, each with a history graph, updated every second:

- **CPU**: use across all cores
- **RAM**: used and total memory
- **GPU**: load and temperature
- **VRAM**: used and total video memory

## Requirements

- Linux
- To build: Go 1.24 or newer and `gcc`
- For the GPU bars: an NVIDIA card and a recent driver

Without an NVIDIA GPU, trio still shows CPU and RAM.

## Build and run

```bash
go build -o trio .
```

```bash
./trio
```

Press Ctrl+C to quit.

To install it into `$(go env GOPATH)/bin`:

```bash
go install .
```

## Limits

- Only the first NVIDIA GPU is shown.
- AMD and Intel GPUs are not supported.
