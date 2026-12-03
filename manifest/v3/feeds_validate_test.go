package v3

import (
	"encoding/json"
	"strings"
	"testing"
)

func float64Ptr(v float64) *float64 { return &v }

func validFeedManifestJSON(t *testing.T, feeds []FeedSpec) []byte {
	t.Helper()
	doc := map[string]any{
		"apiVersion": APIVersion,
		"kind":       KindAddon,
		"metadata": map[string]any{
			"key":     "inventory_feeds_test",
			"name":    "Inventory Feeds Test",
			"version": "1.0.0",
		},
		"compatibility": map[string]any{"requires": []any{map[string]any{"key": "kernel", "version": ">=3.0.0 <4.0.0"}}},
		"feeds":         feeds,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func TestValidateFeeds_ValidUploadAndScheduled(t *testing.T) {
	feeds := []FeedSpec{
		{
			Key:   "protek_existencias_manual",
			Label: "Existencias manual",
			Captor: FeedCaptor{
				Kind:   FeedCaptorUpload,
				Format: FeedFormatAuto,
			},
			Profile: FeedProfile{
				Ref:       "preset:lista-existencias-2-bodegas@1",
				Overrides: map[string]any{"defaults": map[string]any{"currency": "MXN"}},
			},
			Sink: FeedSink{
				Kind:       "inventory.stock_snapshot",
				Mode:       "snapshot",
				MissingSKU: FeedMissingSKUIgnore,
				Reason:     "feed_sync",
				Warehouses: map[string]string{
					"stock.cdmx":   "CDMX",
					"stock.edomex": "EDO-MEX",
				},
			},
			Guards: &FeedGuards{
				MaxChangedPct:    float64Ptr(40),
				MaxUnknownSKUPct: float64Ptr(5),
				MaxErrorCellPct:  float64Ptr(1),
				OnBreach:         FeedGuardReview,
			},
		},
		{
			Key:   "protek_existencias_diaria",
			Label: "Existencias diarias",
			Captor: FeedCaptor{
				Kind:         FeedCaptorEmailInbox,
				Match:        "Lista_*",
				Format:       FeedFormatCSV,
				ConnectorRef: "mail_inbox",
			},
			Profile: FeedProfile{
				Ref: "preset:lista-existencias-2-bodegas@1",
			},
			Sink: FeedSink{
				Kind:       "inventory.stock_snapshot",
				Mode:       "snapshot",
				MissingSKU: FeedMissingSKUZero,
				Reason:     "feed_sync",
				Warehouses: map[string]string{"stock.cdmx": "CDMX"},
			},
			Schedule: &FeedSchedule{
				Cron:      "0 7 * * *",
				TZ:        "America/Caracas",
				OnMissing: FeedOnMissingNotify,
			},
		},
	}

	raw := validFeedManifestJSON(t, feeds)
	m, err := Parse(raw)
	if err != nil {
		t.Fatalf("expected valid manifest with feeds, got: %v", err)
	}
	if len(m.Feeds) != 2 {
		t.Fatalf("expected 2 feeds, got %d", len(m.Feeds))
	}
}

func TestValidateFeedSpec_Errors(t *testing.T) {
	base := func() FeedSpec {
		return FeedSpec{
			Key: "protek_daily",
			Captor: FeedCaptor{
				Kind:   FeedCaptorEmailInbox,
				Format: FeedFormatCSV,
			},
			Profile: FeedProfile{Ref: "preset:lista-existencias-2-bodegas@1"},
			Sink:    FeedSink{Kind: "inventory.stock_snapshot"},
			Schedule: &FeedSchedule{
				Cron:      "0 7 * * *",
				TZ:        "UTC",
				OnMissing: FeedOnMissingNotify,
			},
		}
	}

	cases := []struct {
		name    string
		mutate  func(*FeedSpec)
		wantErr string
	}{
		{
			name:    "invalid captor kind",
			mutate:  func(f *FeedSpec) { f.Captor.Kind = "ftp_pull" },
			wantErr: "captor.kind",
		},
		{
			name:    "invalid format",
			mutate:  func(f *FeedSpec) { f.Captor.Format = "parquet" },
			wantErr: "captor.format",
		},
		{
			name:    "unknown sink",
			mutate:  func(f *FeedSpec) { f.Sink.Kind = "unknown.sink" },
			wantErr: "not a registered feed sink",
		},
		{
			name:    "invalid missing_sku",
			mutate:  func(f *FeedSpec) { f.Sink.MissingSKU = "delete" },
			wantErr: "sink.missing_sku",
		},
		{
			name:    "upload must not have schedule",
			mutate:  func(f *FeedSpec) { f.Captor.Kind = FeedCaptorUpload },
			wantErr: "schedule must not be set",
		},
		{
			name:    "non-upload requires schedule",
			mutate:  func(f *FeedSpec) { f.Schedule = nil },
			wantErr: "schedule is required",
		},
		{
			name:    "invalid cron expression",
			mutate:  func(f *FeedSpec) { f.Schedule.Cron = "99 99 * * *" },
			wantErr: "schedule.cron",
		},
		{
			name:    "invalid timezone",
			mutate:  func(f *FeedSpec) { f.Schedule.TZ = "Mars/Olympus" },
			wantErr: "schedule.tz",
		},
		{
			name: "guard pct > 100",
			mutate: func(f *FeedSpec) {
				f.Guards = &FeedGuards{MaxChangedPct: float64Ptr(101)}
			},
			wantErr: "between 0 and 100",
		},
		{
			name: "guard pct < 0",
			mutate: func(f *FeedSpec) {
				f.Guards = &FeedGuards{MaxErrorCellPct: float64Ptr(-1)}
			},
			wantErr: "between 0 and 100",
		},
		{
			name: "invalid guard on_breach",
			mutate: func(f *FeedSpec) {
				f.Guards = &FeedGuards{OnBreach: "explode"}
			},
			wantErr: "guards.on_breach",
		},
		{
			name:    "empty profile ref",
			mutate:  func(f *FeedSpec) { f.Profile.Ref = "" },
			wantErr: "profile.ref is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base()
			tc.mutate(&f)
			err := ValidateFeedSpec(f)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}

func TestValidateFeeds_DuplicateKey(t *testing.T) {
	f := FeedSpec{
		Key:     "dup_feed",
		Captor:  FeedCaptor{Kind: FeedCaptorUpload},
		Profile: FeedProfile{Ref: "preset:test@1"},
		Sink:    FeedSink{Kind: "inventory.stock_snapshot"},
	}
	raw := validFeedManifestJSON(t, []FeedSpec{f, f})
	err := Validate(raw)
	if err == nil || !strings.Contains(err.Error(), "duplicated") {
		t.Fatalf("expected duplicate key error, got: %v", err)
	}
}
