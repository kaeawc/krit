package android

import (
	"testing"

	"github.com/kaeawc/krit/internal/threadcpu"
)

func TestResourceAndIconFuturesAcceptWorkerCap(t *testing.T) {
	resourceResDir := setupTestResDir(t)

	resourceFuture := NewResourceScanFuture(resourceResDir, nil, 1)
	idx, stats, err := resourceFuture.Await()
	if err != nil {
		t.Fatalf("ResourceScanFuture.Await: %v", err)
	}
	if idx == nil || len(idx.Layouts) == 0 {
		t.Fatalf("expected resource index to be populated, got %#v", idx)
	}
	if stats.LayoutDirCount == 0 || stats.ValuesDirCount == 0 {
		t.Fatalf("expected resource stats to be populated, got %#v", stats)
	}

	iconFuture := NewIconScanFuture(setupIconTestResDir(t), nil, 1)
	iconIdx, err := iconFuture.Await()
	if err != nil {
		t.Fatalf("IconScanFuture.Await: %v", err)
	}
	if iconIdx == nil || len(iconIdx.Icons) == 0 {
		t.Fatalf("expected icon index to be populated, got %#v", iconIdx)
	}
}

// Futures measure CPU time only when MeasureCPU asks, which the pipeline does
// only for perf runs; otherwise no scan goroutine is locked to a thread.
func TestFuturesMeasureCPUOnlyWhenAsked(t *testing.T) {
	res := writeCPUTestRes(t)
	iconRes := setupIconTestResDir(t)
	for _, measure := range []bool{false, true} {
		_, values, err := NewValuesScanFuture(res, nil, ValuesScanEvery, 2).MeasureCPU(measure).Await()
		if err != nil {
			t.Fatal(err)
		}
		_, layouts, err := NewLayoutScanFuture(res, nil, 2).MeasureCPU(measure).Await()
		if err != nil {
			t.Fatal(err)
		}
		icons := NewIconScanFuture(iconRes, nil, 2).MeasureCPU(measure)
		if _, err := icons.Await(); err != nil {
			t.Fatal(err)
		}
		if !measure {
			if values.CPUTimeNs != 0 || layouts.CPUTimeNs != 0 || icons.CPUTime() != 0 {
				t.Errorf("unmeasured futures reported CPU time: values=%d layouts=%d icons=%v", values.CPUTimeNs, layouts.CPUTimeNs, icons.CPUTime())
			}
			continue
		}
		if threadcpu.Supported() && (values.CPUTimeNs <= 0 || layouts.CPUTimeNs <= 0) {
			t.Errorf("measured futures reported no CPU time: values=%d layouts=%d", values.CPUTimeNs, layouts.CPUTimeNs)
		}
	}
}
