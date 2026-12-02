package mediavariant

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"
)

// TestEncoderSpike prints the comparison table that justifies the default
// encoder (docs/mediavariant.md). It is skipped unless MEDIAVARIANT_SPIKE=1:
//
//	MEDIAVARIANT_SPIKE=1 go test ./mediavariant -run TestEncoderSpike -v -count=1
//
// Bytes are deterministic; milliseconds and heap numbers depend on the machine.
// Heap figures are HeapSys after the run minus before it (an upper bound of the
// extra resident memory, not RSS).
func TestEncoderSpike(t *testing.T) {
	if os.Getenv("MEDIAVARIANT_SPIKE") != "1" {
		t.Skip("set MEDIAVARIANT_SPIKE=1 to run the encoder comparison")
	}
	type fx struct {
		name string
		data []byte
	}
	fixtures := []fx{
		{"JPEG photo 2400x1800 q90 (synthetic)", jpegBytes(t, photo(2400, 1800), 90)},
		{"PNG alpha 2000x2000", pngBytes(t, alphaPNG(2000, 2000))},
		{"PNG opaque photo 1600x1200", pngBytes(t, photo(1600, 1200))},
	}
	fmt.Printf("%-30s %-5s %-26s %10s %9s %9s %9s\n", "fixture", "w", "encoder", "bytes", "% orig", "ms", "heap MiB")
	for _, f := range fixtures {
		for _, w := range []int{240, 480, 1024} {
			for _, e := range []Encoder{WebPEncoder{}, StdEncoder{}} {
				runtime.GC()
				var m0, m1 runtime.MemStats
				runtime.ReadMemStats(&m0)
				var res *Result
				var err error
				const n = 1
				t0 := time.Now()
				for i := 0; i < n; i++ {
					res, err = Transform(f.data, w, e, Limits{})
				}
				ms := float64(time.Since(t0).Microseconds()) / 1000 / n
				runtime.ReadMemStats(&m1)
				if err != nil {
					t.Fatal(err)
				}
				size := len(res.Data)
				if res.Orig {
					size = len(f.data)
				}
				fmt.Printf("%-30s %-5d %-26s %10d %8.2f%% %9.1f %9.1f\n", f.name, w, e.Name(), size,
					100*float64(size)/float64(len(f.data)), ms, float64(int64(m1.HeapSys)-int64(m0.HeapSys))/(1<<20))
			}
		}
	}
}

// Benchmarks of the full Transform (decode + scale + encode) for both encoders.
func BenchmarkTransform(b *testing.B) {
	src := jpegBytes(b, photo(2400, 1800), 90)
	for _, e := range []Encoder{WebPEncoder{}, StdEncoder{}} {
		b.Run(e.Name(), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := Transform(src, 480, e, Limits{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
