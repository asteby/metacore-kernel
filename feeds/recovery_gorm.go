package feeds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// GormRecoveryJournal is durable host-owned storage. Call Migrate explicitly
// during host setup; constructing a journal does not perform any DDL.
type GormRecoveryJournal struct{ DB *gorm.DB }

func (j *GormRecoveryJournal) Migrate(ctx context.Context) error {
	if j == nil || j.DB == nil {
		return errors.New("feeds: recovery database unavailable")
	}
	return j.DB.WithContext(ctx).Exec(`CREATE TABLE IF NOT EXISTS metacore_feed_recovery (
 organization_id text NOT NULL, run_id text NOT NULL, intent text NOT NULL,
 receipt text, created_at timestamp NOT NULL, completed_at timestamp,
 PRIMARY KEY (organization_id, run_id))`).Error
}

func (j *GormRecoveryJournal) Begin(ctx context.Context, intent RecoveryIntent) error {
	if j == nil || j.DB == nil || intent.Org == "" || intent.RunID == "" {
		return errors.New("feeds: recovery database or identity unavailable")
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	result := j.DB.WithContext(ctx).Exec(`INSERT INTO metacore_feed_recovery (organization_id,run_id,intent,created_at) VALUES (?,?,?,?) ON CONFLICT (organization_id,run_id) DO NOTHING`, intent.Org, intent.RunID, string(raw), time.Now().UTC())
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	saved, _, err := j.Get(ctx, intent.Org, intent.RunID)
	if err != nil {
		return err
	}
	if !sameRecoveryIntent(saved, intent) {
		return errors.New("feeds: immutable recovery intent conflict")
	}
	return nil
}

func (j *GormRecoveryJournal) Get(ctx context.Context, org, runID string) (RecoveryIntent, *SinkResult, error) {
	if j == nil || j.DB == nil {
		return RecoveryIntent{}, nil, errors.New("feeds: recovery database unavailable")
	}
	var row struct {
		Intent  string
		Receipt *string
	}
	q := j.DB.WithContext(ctx).Raw(`SELECT intent,receipt FROM metacore_feed_recovery WHERE organization_id=? AND run_id=?`, org, runID).Scan(&row)
	if q.Error != nil {
		return RecoveryIntent{}, nil, q.Error
	}
	if q.RowsAffected != 1 {
		return RecoveryIntent{}, nil, errors.New("feeds: recovery intent not found")
	}
	var intent RecoveryIntent
	if err := json.Unmarshal([]byte(row.Intent), &intent); err != nil {
		return intent, nil, fmt.Errorf("feeds: invalid recovery intent: %w", err)
	}
	if intent.Org != org || intent.RunID != runID {
		return intent, nil, errors.New("feeds: recovery journal identity mismatch")
	}
	if row.Receipt == nil {
		return intent, nil, nil
	}
	var receipt SinkResult
	if err := json.Unmarshal([]byte(*row.Receipt), &receipt); err != nil {
		return intent, nil, fmt.Errorf("feeds: invalid recovery receipt: %w", err)
	}
	if receipt.Failed != 0 {
		return intent, nil, errors.New("feeds: invalid incomplete recovery receipt")
	}
	return intent, &receipt, nil
}

func (j *GormRecoveryJournal) Complete(ctx context.Context, intent RecoveryIntent, receipt SinkResult) error {
	if j == nil || j.DB == nil || receipt.Failed != 0 {
		return errors.New("feeds: invalid recovery completion")
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	result, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	q := j.DB.WithContext(ctx).Exec(`UPDATE metacore_feed_recovery SET receipt=?,completed_at=? WHERE organization_id=? AND run_id=? AND intent=? AND receipt IS NULL`, string(result), time.Now().UTC(), intent.Org, intent.RunID, string(raw))
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected == 1 {
		return nil
	}
	saved, existing, err := j.Get(ctx, intent.Org, intent.RunID)
	if err != nil {
		return err
	}
	if !sameRecoveryIntent(saved, intent) || existing == nil {
		return errors.New("feeds: immutable recovery intent conflict")
	}
	old, err := json.Marshal(existing)
	if err != nil {
		return err
	}
	if string(old) != string(result) {
		return errors.New("feeds: recovery receipt conflict")
	}
	return nil
}
