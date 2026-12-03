package feeds

// Code is a stable machine-readable message code ("feeds.<area>.<reason>").
// Never rename existing codes; add new ones here and in locales/es.json and
// locales/en.json (enforced by tests).
type Code string

const (
	// Request / configuration errors.
	CodeRequestIncomplete Code = "feeds.request.incomplete"
	CodeSpecInvalid       Code = "feeds.spec.invalid"
	CodeCaptorNotFound    Code = "feeds.captor.not_found"
	CodeSinkNotFound      Code = "feeds.sink.not_found"
	CodeProfileNotFound   Code = "feeds.profile.not_found"
	CodeOverridesInvalid  Code = "feeds.overrides.invalid"

	// Artifact / decode / freshness errors.
	CodeCaptorFetchFailed  Code = "feeds.captor.fetch_failed"
	CodeArtifactEmpty      Code = "feeds.artifact.empty"
	CodeArtifactStale      Code = "feeds.artifact.stale"
	CodeDecodeFailed       Code = "feeds.decode.failed"
	CodeNumbersUnsupported Code = "feeds.decode.numbers_unsupported"

	// Plan / apply / review / store errors.
	CodePlanFailed         Code = "feeds.plan.failed"
	CodeSinkPlanFailed     Code = "feeds.sink.plan_failed"
	CodeSinkApplyFailed    Code = "feeds.sink.apply_failed"
	CodeRunNotFound        Code = "feeds.run.not_found"
	CodeRunNotInReview     Code = "feeds.run.not_in_review"
	CodeScheduleMissing    Code = "feeds.schedule.missing"
	CodeScheduleInvalid    Code = "feeds.schedule.invalid"

	// Guard breach codes.
	CodeGuardMaxChangedPct    Code = "feeds.guard.max_changed_pct"
	CodeGuardMaxUnknownSKUPct Code = "feeds.guard.max_unknown_sku_pct"
	CodeGuardMaxErrorCellPct  Code = "feeds.guard.max_error_cell_pct"
)

// AllCodes returns every defined Code so tests can enforce 100% locale parity.
func AllCodes() []Code {
	return []Code{
		CodeRequestIncomplete,
		CodeSpecInvalid,
		CodeCaptorNotFound,
		CodeSinkNotFound,
		CodeProfileNotFound,
		CodeOverridesInvalid,
		CodeCaptorFetchFailed,
		CodeArtifactEmpty,
		CodeArtifactStale,
		CodeDecodeFailed,
		CodeNumbersUnsupported,
		CodePlanFailed,
		CodeSinkPlanFailed,
		CodeSinkApplyFailed,
		CodeRunNotFound,
		CodeRunNotInReview,
		CodeScheduleMissing,
		CodeScheduleInvalid,
		CodeGuardMaxChangedPct,
		CodeGuardMaxUnknownSKUPct,
		CodeGuardMaxErrorCellPct,
	}
}
