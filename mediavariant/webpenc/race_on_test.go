//go:build race

package webpenc

// libwebp transpiled to Go is instrumented instruction by instruction under the
// race detector (minutes per encode): these tests run in their own CI step without it.
const raceEnabled = true
