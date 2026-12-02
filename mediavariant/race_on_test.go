//go:build race

package mediavariant

// raceEnabled is true under the race detector. libwebp transpiled to Go is
// instrumented instruction by instruction there (one tiny encode takes minutes),
// so WebP-encoding tests are skipped under -race and run in their own CI step.
const raceEnabled = true
