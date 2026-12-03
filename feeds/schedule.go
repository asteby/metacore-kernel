package feeds

import (
	"strings"
	"time"

	"github.com/asteby/metacore-kernel/automation"
	v3 "github.com/asteby/metacore-kernel/manifest/v3"
)

// AutomationTrigger converts a FeedSpec's schedule into an automation.Trigger
// (type="cron") so the feed scheduler links directly to the automation cron
// engine without any http/sql/shell steps.
func AutomationTrigger(spec v3.FeedSpec) (*automation.Trigger, error) {
	if spec.Schedule == nil || strings.TrimSpace(spec.Schedule.Cron) == "" {
		return nil, newErr(CodeScheduleMissing, "key", spec.Key)
	}
	if _, err := automation.ParseCron(spec.Schedule.Cron); err != nil {
		return nil, wrapErr(err, CodeScheduleInvalid, "key", spec.Key)
	}
	if spec.Schedule.TZ != "" {
		if _, err := time.LoadLocation(spec.Schedule.TZ); err != nil {
			return nil, wrapErr(err, CodeScheduleInvalid, "key", spec.Key)
		}
	}
	return &automation.Trigger{
		Type:     "cron",
		Cron:     spec.Schedule.Cron,
		Timezone: spec.Schedule.TZ,
	}, nil
}

// NextScheduledRun computes the next firing time for spec.Schedule after the
// given instant, delegating to automation.NextRun.
func NextScheduledRun(spec v3.FeedSpec, after time.Time, defaultTZ string) (time.Time, bool, error) {
	tr, err := AutomationTrigger(spec)
	if err != nil {
		return time.Time{}, false, err
	}
	return automation.NextRun(tr, after, defaultTZ)
}
