package inbound

import (
	"testing"
	"time"
	"unsafe"

	"github.com/google/uuid"
)

func TestNonceReplayWindowOwnsHeaderBytes(t *testing.T) {
	v := &HMACCanonicalV1{}
	org, now := uuid.New(), time.Now()
	buffer := []byte("synthetic-nonce-00000001")
	original := string(buffer)
	// Models zero-copy HTTP adapters that recycle their request buffers.
	borrowed := unsafe.String(unsafe.SliceData(buffer), len(buffer))
	if err := v.record(org, borrowed, now); err != nil {
		t.Fatal(err)
	}
	copy(buffer, "synthetic-nonce-00000002")
	if !v.seen(org, original, now) {
		t.Fatal("recorded nonce changed when request buffer was reused")
	}
	if v.seen(org, string(buffer), now) {
		t.Fatal("fresh nonce mistaken for a replay")
	}
}
