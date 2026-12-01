package push

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSendDetailed_HeadersFromPayloadAndBoundedReason(t *testing.T) {
	var ttl, urgency string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ttl, urgency = r.Header.Get("TTL"), r.Header.Get("Urgency")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("BadJwtToken contact ops@example.com \x00 " + strings.Repeat("x", 5000)))
	}))
	defer srv.Close()
	svc := setupService(t, setupTestDB(t), srv.Client())
	sub := &PushSubscription{Endpoint: srv.URL + "/x"}

	res, err := svc.SendDetailed(context.Background(), sub, Payload{Title: "t", TTL: 600, Urgency: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if ttl != "600" || urgency != "low" {
		t.Fatalf("headers ttl=%q urgency=%q", ttl, urgency)
	}
	if res.Status != 403 || !strings.HasPrefix(res.Reason, "BadJwtToken") || len(res.Reason) > 200 || strings.Contains(res.Reason, "ops@example.com") {
		t.Fatalf("reason not bounded/scrubbed: %d %q", res.Status, res.Reason)
	}

	// Defaults are unchanged for existing callers; a bogus urgency falls back.
	if _, err := svc.Send(context.Background(), sub, Payload{Title: "t", Urgency: "bogus"}); err != nil {
		t.Fatal(err)
	}
	if ttl != "86400" || urgency != "high" {
		t.Fatalf("defaults ttl=%q urgency=%q", ttl, urgency)
	}
}
