package android

import (
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/sysres"
	"github.com/kaeawc/krit/internal/threadcpu"
)

// resourceScanFunc scans a res/ dir with a worker cap, measuring CPU time when
// asked.
type resourceScanFunc func(dir string, workers int, measureCPU bool) (*ResourceIndex, ResourceScanStats, error)

// ResourceScanFuture memoizes a background resource scan for a single res/ dir.
type ResourceScanFuture struct {
	resDir       string
	maxWorkers   int
	startLimiter chan struct{}
	scan         resourceScanFunc
	measureCPU   bool

	once sync.Once
	done chan struct{}

	idx   *ResourceIndex
	stats ResourceScanStats
	err   error
	dur   time.Duration
}

func NewResourceScanFuture(resDir string, startLimiter chan struct{}, maxWorkers ...int) *ResourceScanFuture {
	workers := sysres.CPUs()
	if len(maxWorkers) > 0 && maxWorkers[0] > 0 {
		workers = maxWorkers[0]
	}
	return &ResourceScanFuture{
		resDir:       resDir,
		maxWorkers:   workers,
		startLimiter: startLimiter,
		scan:         scanEveryResource,
		done:         make(chan struct{}),
	}
}

func scanEveryResource(dir string, workers int, measureCPU bool) (*ResourceIndex, ResourceScanStats, error) {
	return scanResourceDirWithStatsWorkers(dir, workers, true, true, true, ValuesScanEvery, measureCPU)
}

// MeasureCPU makes the scan fill ResourceScanStats.CPUTimeNs. Call it before
// Start; it returns f. Measuring locks the scan goroutines to OS threads, so
// only perf runs should ask for it.
func (f *ResourceScanFuture) MeasureCPU(measure bool) *ResourceScanFuture {
	if f != nil {
		f.measureCPU = measure
	}
	return f
}

func NewLayoutScanFuture(resDir string, startLimiter chan struct{}, maxWorkers ...int) *ResourceScanFuture {
	f := NewResourceScanFuture(resDir, startLimiter, maxWorkers...)
	f.scan = ScanLayoutResourcesWithStatsWorkersCPU
	return f
}

func NewValuesScanFuture(resDir string, startLimiter chan struct{}, kinds ValuesScanKind, maxWorkers ...int) *ResourceScanFuture {
	f := NewResourceScanFuture(resDir, startLimiter, maxWorkers...)
	f.scan = func(dir string, workers int, measureCPU bool) (*ResourceIndex, ResourceScanStats, error) {
		return ScanValuesResourcesWithStatsKindsWorkersCPU(dir, workers, kinds, measureCPU)
	}
	return f
}

func (f *ResourceScanFuture) Start() {
	if f == nil {
		return
	}
	f.once.Do(func() {
		go func() {
			if f.startLimiter != nil {
				f.startLimiter <- struct{}{}
				defer func() { <-f.startLimiter }()
			}
			start := time.Now()
			scan := f.scan
			if scan == nil {
				scan = scanEveryResource
			}
			f.idx, f.stats, f.err = scan(f.resDir, f.maxWorkers, f.measureCPU)
			f.dur = time.Since(start)
			close(f.done)
		}()
	})
}

func (f *ResourceScanFuture) Await() (*ResourceIndex, ResourceScanStats, error) {
	if f == nil {
		return nil, ResourceScanStats{}, nil
	}
	f.Start()
	<-f.done
	return f.idx, f.stats, f.err
}

func (f *ResourceScanFuture) Duration() time.Duration {
	if f == nil {
		return 0
	}
	f.Start()
	<-f.done
	return f.dur
}

// IconScanFuture memoizes a background icon scan for a single res/ dir.
type IconScanFuture struct {
	resDir       string
	maxWorkers   int
	startLimiter chan struct{}

	once sync.Once
	done chan struct{}

	idx *IconIndex
	err error
	dur time.Duration
	// cpu is nil unless MeasureCPU asked for CPU time.
	cpu *threadcpu.Counter
}

func NewIconScanFuture(resDir string, startLimiter chan struct{}, maxWorkers ...int) *IconScanFuture {
	workers := sysres.CPUs()
	if len(maxWorkers) > 0 && maxWorkers[0] > 0 {
		workers = maxWorkers[0]
	}
	return &IconScanFuture{
		resDir:       resDir,
		maxWorkers:   workers,
		startLimiter: startLimiter,
		done:         make(chan struct{}),
	}
}

// MeasureCPU makes CPUTime report the scan's CPU time. Call it before Start;
// it returns f.
func (f *IconScanFuture) MeasureCPU(measure bool) *IconScanFuture {
	if f == nil {
		return f
	}
	f.cpu = nil
	if measure {
		f.cpu = new(threadcpu.Counter)
	}
	return f
}

func (f *IconScanFuture) Start() {
	if f == nil {
		return
	}
	f.once.Do(func() {
		go func() {
			if f.startLimiter != nil {
				f.startLimiter <- struct{}{}
				defer func() { <-f.startLimiter }()
			}
			start := time.Now()
			f.cpu.Run(func() {
				f.idx, f.err = ScanIconDirsCounted(f.resDir, f.maxWorkers, f.cpu)
			})
			f.dur = time.Since(start)
			close(f.done)
		}()
	})
}

func (f *IconScanFuture) Await() (*IconIndex, error) {
	if f == nil {
		return nil, nil
	}
	f.Start()
	<-f.done
	return f.idx, f.err
}

func (f *IconScanFuture) Duration() time.Duration {
	if f == nil {
		return 0
	}
	f.Start()
	<-f.done
	return f.dur
}

// CPUTime waits for the scan and returns the CPU time its goroutines used, or
// 0 unless MeasureCPU was set.
func (f *IconScanFuture) CPUTime() time.Duration {
	if f == nil {
		return 0
	}
	f.Start()
	<-f.done
	return f.cpu.Total()
}
