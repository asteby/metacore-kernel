package v3

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/asteby/metacore-kernel/automation"
)

// FeedCaptorKind enumerates the closed set of supported feed captor kinds.
const (
	FeedCaptorUpload     = "upload"
	FeedCaptorEmailInbox = "email_inbox"
	FeedCaptorHTTPPull   = "http_pull"
	FeedCaptorSFTPPull   = "sftp_pull"
	FeedCaptorDrivePull  = "drive_pull"
)

// FeedFormat enumerates the closed set of supported input file formats.
const (
	FeedFormatAuto    = "auto"
	FeedFormatCSV     = "csv"
	FeedFormatXLSX    = "xlsx"
	FeedFormatNumbers = "numbers"
)

// FeedMissingSKU enumerates the closed set of missing-SKU policies.
const (
	FeedMissingSKUIgnore = "ignore"
	FeedMissingSKUZero   = "zero"
)

// FeedGuardAction enumerates the closed set of guard breach actions.
const (
	FeedGuardReview = "review"
	FeedGuardStop   = "stop"
	FeedGuardApply  = "apply"
)

// FeedOnMissing enumerates the closed set of scheduled missing-artifact actions.
const (
	FeedOnMissingNotify = "notify"
	FeedOnMissingIgnore = "ignore"
	FeedOnMissingFail   = "fail"
)

// FeedSpec declares a recurring or on-demand data feed (Captor + Profile +
// Sink + Guards + Schedule). Everything is declarative data (JSON), versioned
// per organization, with no per-company code.
type FeedSpec struct {
	Key      string        `json:"key"`
	Label    string        `json:"label,omitempty"`
	Captor   FeedCaptor    `json:"captor"`
	Profile  FeedProfile   `json:"profile"`
	Sink     FeedSink      `json:"sink"`
	Guards   *FeedGuards   `json:"guards,omitempty"`
	Schedule *FeedSchedule `json:"schedule,omitempty"`
}

// FeedCaptor describes how the feed obtains its input artifact.
type FeedCaptor struct {
	Kind         string         `json:"kind"`
	Match        string         `json:"match,omitempty"`
	Format       string         `json:"format,omitempty"`
	ConnectorRef string         `json:"connector_ref,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
}

// FeedProfile references a base dataload.Profile plus org-level overrides.
type FeedProfile struct {
	Ref       string         `json:"ref"`
	Overrides map[string]any `json:"overrides,omitempty"`
}

// FeedSink describes the destination domain sink and its reconciliation options.
type FeedSink struct {
	Kind       string            `json:"kind"`
	Mode       string            `json:"mode,omitempty"`
	MissingSKU string            `json:"missing_sku,omitempty"`
	Reason     string            `json:"reason,omitempty"`
	Warehouses map[string]string `json:"warehouses,omitempty"`
	Config     map[string]any    `json:"config,omitempty"`
}

// FeedGuards declares percentage thresholds that protect against bad uploads.
type FeedGuards struct {
	MaxChangedPct    *float64 `json:"max_changed_pct,omitempty"`
	MaxUnknownSKUPct *float64 `json:"max_unknown_sku_pct,omitempty"`
	MaxErrorCellPct  *float64 `json:"max_error_cell_pct,omitempty"`
	OnBreach         string   `json:"on_breach,omitempty"`
}

// FeedSchedule declares the cron schedule for automated captors.
type FeedSchedule struct {
	Cron      string `json:"cron"`
	TZ        string `json:"tz,omitempty"`
	OnMissing string `json:"on_missing,omitempty"`
}

var (
	feedCaptorKinds = map[string]struct{}{
		FeedCaptorUpload:     {},
		FeedCaptorEmailInbox: {},
		FeedCaptorHTTPPull:   {},
		FeedCaptorSFTPPull:   {},
		FeedCaptorDrivePull:  {},
	}
	feedFormats = map[string]struct{}{
		FeedFormatAuto:    {},
		FeedFormatCSV:     {},
		FeedFormatXLSX:    {},
		FeedFormatNumbers: {},
	}
	feedMissingSKUs = map[string]struct{}{
		FeedMissingSKUIgnore: {},
		FeedMissingSKUZero:   {},
	}
	feedGuardActions = map[string]struct{}{
		FeedGuardReview: {},
		FeedGuardStop:   {},
		FeedGuardApply:  {},
	}
	feedOnMissingActions = map[string]struct{}{
		FeedOnMissingNotify: {},
		FeedOnMissingIgnore: {},
		FeedOnMissingFail:   {},
	}

	knownFeedSinksMu sync.RWMutex
	knownFeedSinks   = map[string]struct{}{
		"inventory.stock_snapshot": {},
	}
)

// RegisterKnownFeedSink registers a sink kind so manifest validation accepts it.
// feeds.RegisterSink calls this automatically when a sink is registered.
func RegisterKnownFeedSink(kind string) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return
	}
	knownFeedSinksMu.Lock()
	defer knownFeedSinksMu.Unlock()
	knownFeedSinks[kind] = struct{}{}
}

// IsKnownFeedSink reports whether kind is a registered feed sink.
func IsKnownFeedSink(kind string) bool {
	knownFeedSinksMu.RLock()
	defer knownFeedSinksMu.RUnlock()
	_, ok := knownFeedSinks[strings.TrimSpace(kind)]
	return ok
}

// ValidateFeedSpec validates a single FeedSpec outside of a full manifest
// (e.g. when creating or updating a per-org feed via the HTTP API).
func ValidateFeedSpec(f FeedSpec) error {
	errs := validateFeedSpecAt("feed", f)
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("v3: feed validation failed:\n  - %s", strings.Join(errs, "\n  - "))
}

func validateFeeds(m *Manifest) []string {
	if len(m.Feeds) == 0 {
		return nil
	}
	var errs []string
	seen := make(map[string]struct{}, len(m.Feeds))
	for i, f := range m.Feeds {
		id := f.Key
		if id == "" {
			id = fmt.Sprintf("#%d", i)
		}
		where := fmt.Sprintf("feeds[%s]", id)
		if f.Key != "" {
			if _, dup := seen[f.Key]; dup {
				errs = append(errs, fmt.Sprintf("%s.key %q is duplicated within the manifest", where, f.Key))
			}
			seen[f.Key] = struct{}{}
		}
		errs = append(errs, validateFeedSpecAt(where, f)...)
	}
	return errs
}

func validateFeedSpecAt(where string, f FeedSpec) []string {
	var errs []string

	if strings.TrimSpace(f.Key) == "" {
		errs = append(errs, fmt.Sprintf("%s.key is required", where))
	} else if !addonKeyRe.MatchString(f.Key) {
		errs = append(errs, fmt.Sprintf("%s.key %q must match ^[a-z][a-z0-9_-]*$", where, f.Key))
	}

	if strings.TrimSpace(f.Captor.Kind) == "" {
		errs = append(errs, fmt.Sprintf("%s.captor.kind is required", where))
	} else if _, ok := feedCaptorKinds[f.Captor.Kind]; !ok {
		errs = append(errs, fmt.Sprintf("%s.captor.kind %q is not one of upload|email_inbox|http_pull|sftp_pull|drive_pull", where, f.Captor.Kind))
	}

	if f.Captor.Format != "" {
		if _, ok := feedFormats[f.Captor.Format]; !ok {
			errs = append(errs, fmt.Sprintf("%s.captor.format %q is not one of auto|csv|xlsx|numbers", where, f.Captor.Format))
		}
	}

	if strings.TrimSpace(f.Profile.Ref) == "" {
		errs = append(errs, fmt.Sprintf("%s.profile.ref is required", where))
	}

	if strings.TrimSpace(f.Sink.Kind) == "" {
		errs = append(errs, fmt.Sprintf("%s.sink.kind is required", where))
	} else if !IsKnownFeedSink(f.Sink.Kind) {
		errs = append(errs, fmt.Sprintf("%s.sink.kind %q is not a registered feed sink", where, f.Sink.Kind))
	}

	if f.Sink.MissingSKU != "" {
		if _, ok := feedMissingSKUs[f.Sink.MissingSKU]; !ok {
			errs = append(errs, fmt.Sprintf("%s.sink.missing_sku %q is not one of ignore|zero", where, f.Sink.MissingSKU))
		}
	}

	if f.Guards != nil {
		checkPct := func(field string, v *float64) {
			if v == nil {
				return
			}
			if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 || *v > 100 {
				errs = append(errs, fmt.Sprintf("%s.guards.%s (%v) must be between 0 and 100", where, field, *v))
			}
		}
		checkPct("max_changed_pct", f.Guards.MaxChangedPct)
		checkPct("max_unknown_sku_pct", f.Guards.MaxUnknownSKUPct)
		checkPct("max_error_cell_pct", f.Guards.MaxErrorCellPct)
		if f.Guards.OnBreach != "" {
			if _, ok := feedGuardActions[f.Guards.OnBreach]; !ok {
				errs = append(errs, fmt.Sprintf("%s.guards.on_breach %q is not one of review|stop|apply", where, f.Guards.OnBreach))
			}
		}
	}

	if f.Captor.Kind == FeedCaptorUpload {
		if f.Schedule != nil {
			errs = append(errs, fmt.Sprintf("%s.schedule must not be set when captor.kind is \"upload\"", where))
		}
	} else if _, knownCaptor := feedCaptorKinds[f.Captor.Kind]; knownCaptor {
		if f.Schedule == nil {
			errs = append(errs, fmt.Sprintf("%s.schedule is required when captor.kind is %q", where, f.Captor.Kind))
		} else {
			if strings.TrimSpace(f.Schedule.Cron) == "" {
				errs = append(errs, fmt.Sprintf("%s.schedule.cron is required", where))
			} else if _, err := automation.ParseCron(f.Schedule.Cron); err != nil {
				errs = append(errs, fmt.Sprintf("%s.schedule.cron %q is invalid: %v", where, f.Schedule.Cron, err))
			}
			if f.Schedule.TZ != "" {
				if _, err := time.LoadLocation(f.Schedule.TZ); err != nil {
					errs = append(errs, fmt.Sprintf("%s.schedule.tz %q is not a valid IANA timezone", where, f.Schedule.TZ))
				}
			}
			if f.Schedule.OnMissing != "" {
				if _, ok := feedOnMissingActions[f.Schedule.OnMissing]; !ok {
					errs = append(errs, fmt.Sprintf("%s.schedule.on_missing %q is not one of notify|ignore|fail", where, f.Schedule.OnMissing))
				}
			}
		}
	}

	return errs
}
