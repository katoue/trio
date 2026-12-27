package main

// NVML is the library nvidia-smi is built on. It comes with the NVIDIA driver
// and is loaded at run time, so building needs no NVIDIA headers or SDK.

/*
#cgo LDFLAGS: -ldl
#define _GNU_SOURCE
#include <dlfcn.h>
#include <link.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <unistd.h>

typedef void *device;
typedef struct { unsigned int gpu, memory; } utilization;
typedef struct { unsigned int version; unsigned long long total, reserved, free, used; } memory_v2;
typedef struct { int ok; unsigned int load, temp; unsigned long long used, total; } sample;

static int (*init)(void);
static int (*handle)(unsigned int, device *);
static int (*get_util)(device, utilization *);
static int (*get_memory)(device, memory_v2 *);
static int (*get_temp)(device, int, unsigned int *);
static device first;

// NVML's calls to dlopen resolve to this one. It keeps NVML from loading CUDA,
// which costs memory, startup time and an extra thread, and which NVML only
// needs to report the CUDA version.
void *dlopen(const char *name, int flags) {
	if (name && strncmp(name, "libcuda.so", 10) == 0) return NULL;
	void *(*next)(const char *, int) = dlsym(RTLD_NEXT, "dlopen");
	return next ? next(name, flags) : NULL;
}

// release_zeros gives back the untouched part of NVML's static data. nvmlInit
// clears about 20 MB for 32 GPUs, which makes all of it occupy memory. A page
// that holds only zeros can be dropped, because it reads as zeros again. This
// is safe because no other thread is using NVML.
static int release_zeros(struct dl_phdr_info *lib, size_t size, void *arg) {
	size_t page = sysconf(_SC_PAGESIZE);
	if (!strstr(lib->dlpi_name, "libnvidia-ml.so")) return 0;
	for (int i = 0; i < lib->dlpi_phnum; i++) {
		const ElfW(Phdr) *seg = &lib->dlpi_phdr[i];
		if (seg->p_type != PT_LOAD || !(seg->p_flags & PF_W)) continue;
		// Zero-initialized data (.bss) follows the part loaded from the file.
		char *start = (char *)lib->dlpi_addr + seg->p_vaddr;
		char *end = start + seg->p_memsz;
		char *p = (char *)(((size_t)start + seg->p_filesz + page - 1) & -page);
		char *zeros = p; // start of the current run of zero pages
		for (; p + page <= end; p += page) {
			if (p[0] == 0 && memcmp(p, p + 1, page - 1) == 0) continue;
			if (p > zeros) madvise(zeros, p - zeros, MADV_DONTNEED);
			zeros = p + page;
		}
		if (p > zeros) madvise(zeros, p - zeros, MADV_DONTNEED);
	}
	return 1;
}

static int gpu_open(void) {
	void *lib = dlopen("libnvidia-ml.so.1", RTLD_NOW);
	if (!lib) return 0;
	init = dlsym(lib, "nvmlInit_v2");
	handle = dlsym(lib, "nvmlDeviceGetHandleByIndex_v2");
	get_util = dlsym(lib, "nvmlDeviceGetUtilizationRates");
	get_memory = dlsym(lib, "nvmlDeviceGetMemoryInfo_v2");
	get_temp = dlsym(lib, "nvmlDeviceGetTemperature");
	if (!init || !handle || !get_util || !get_memory || !get_temp) return 0;
	if (init() != 0 || handle(0, &first) != 0) return 0;
	// Without this the kernel may later merge the few pages still in use into
	// 2 MB ones, which would take the released memory back.
	prctl(PR_SET_THP_DISABLE, 1, 0, 0, 0);
	dl_iterate_phdr(release_zeros, NULL);
	return 1;
}

// gpu_read gets everything in one call to keep Go-to-C crossings to a minimum.
static sample gpu_read(void) {
	sample s = {0};
	utilization u;
	memory_v2 m = { .version = sizeof(memory_v2) | (2u << 24) };
	if (get_util(first, &u) || get_memory(first, &m) || get_temp(first, 0, &s.temp)) return s;
	s.ok = 1;
	s.load = u.gpu;
	s.used = m.used;
	s.total = m.total;
	return s;
}
*/
import "C"

type gpu struct {
	load, usedGiB, totalGiB, temp float64
}

// openGPU loads NVML and selects the first NVIDIA GPU.
func openGPU() bool { return C.gpu_open() != 0 }

// readGPU must only be called after openGPU has returned true.
func readGPU() (gpu, bool) {
	s := C.gpu_read()
	return gpu{
		load:     float64(s.load),
		usedGiB:  float64(s.used) / (1 << 30),
		totalGiB: float64(s.total) / (1 << 30),
		temp:     float64(s.temp),
	}, s.ok != 0
}
