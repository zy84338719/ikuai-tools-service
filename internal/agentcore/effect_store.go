package agentcore

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/yi-nology/goagent-kernel/commitgate"
	"github.com/yi-nology/goagent-kernel/sideeffect"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

// EffectStore implements goagent-kernel/sideeffect.Store + sidetest.ClockedStore
// backed by GORM/SQLite (or in-memory when db == nil for unit tests).
//
// Enforces the exact 5-step priority contract:
//
//	Completed (Replayed) > Uncertain > Active Intent (Contended / Uncertain) > Resource Held (Contended) > Granted.
type EffectStore struct {
	db  *gorm.DB
	now func() time.Time

	mu          sync.Mutex
	memActions  map[sideeffect.Key]*memActionState
	memResource map[string]*memResourceLease
}

var (
	_ sideeffect.Store            = (*EffectStore)(nil)
	_ sideeffect.OwnedResolveStore = (*EffectStore)(nil)
)

type memActionState struct {
	key              sideeffect.Key
	tenant           string
	resource         string
	payloadHash      string
	retrySafety      sideeffect.RetrySafety
	done             bool
	result           sideeffect.Result
	uncertain        bool
	uncertainMsg     string
	intentFence      sideeffect.Fence
	intentHolder     string
	intentExpiry     time.Time
	reconcileHolder  string
	reconcileExpires time.Time
}

type memResourceLease struct {
	fence   sideeffect.Fence
	holder  string
	expires time.Time
}

func NewEffectStore(db *gorm.DB) *EffectStore {
	return &EffectStore{
		db:          db,
		now:         time.Now,
		memActions:  map[sideeffect.Key]*memActionState{},
		memResource: map[string]*memResourceLease{},
	}
}

// UseClock injects a deterministic clock (used by goagent-kernel/sidetest.ClockedStore).
func (s *EffectStore) UseClock(fn func() time.Time) {
	if fn == nil {
		fn = time.Now
	}
	s.now = fn
}

func (s *EffectStore) clockNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func NewRunner(store sideeffect.Store, ttl time.Duration) *sideeffect.Runner {
	if ttl <= 0 {
		ttl = 20 * time.Second
	}
	return sideeffect.NewRunner(store, ttl)
}

func NewCommitGuard() *commitgate.Guard {
	return commitgate.NewGuard(func(status string) bool {
		switch status {
		case "executed", "rejected", "failed", "uncertain", "expired":
			return true
		default:
			return false
		}
	})
}

// ActionForPending converts a persisted AIPendingAction into a deterministic
// goagent-kernel/sideeffect.Action with scoped idempotency key and explicit RetrySafety.
func ActionForPending(p *model.AIPendingAction) sideeffect.Action {
	safety := sideeffect.RetrySafetyUnsafe
	switch p.RetrySafety {
	case "safe":
		safety = sideeffect.RetrySafetySafe
	case "unknown":
		safety = sideeffect.RetrySafetyUnknown
	}
	if p.RetrySafety == "" {
		switch p.ToolName {
		case "unblock_client", "wake_wol":
			safety = sideeffect.RetrySafetySafe
		}
	}
	key := sideeffect.Key(p.IdempotencyKey)
	if key == "" {
		kb := sideeffect.NewActionKeyBuilderFor(p.RouterID, "ikuai-agent")
		key = kb.Key(p.ID)
	}
	payload := []byte(p.ParamsJSON)
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	return sideeffect.Action{
		Key:         key,
		Resource:    p.Resource,
		Payload:     payload,
		RetrySafety: safety,
		Tenant:      p.RouterID,
		Scope:       []string{"ikuai-agent", p.ToolName},
	}
}

func (s *EffectStore) Acquire(ctx context.Context, act sideeffect.Action, ttl time.Duration) (sideeffect.Outcome, sideeffect.Lease, sideeffect.Result, error) {
	if ttl <= 0 {
		return 0, sideeffect.Lease{}, sideeffect.Result{}, sideeffect.ErrInvalidTTL
	}
	if act.Key == "" || act.Resource == "" {
		return 0, sideeffect.Lease{}, sideeffect.Result{}, sideeffect.ErrInvalidAction
	}
	if s.db == nil {
		return s.memAcquire(act, ttl)
	}
	return s.dbAcquire(ctx, act, ttl)
}

func (s *EffectStore) Complete(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, res sideeffect.Result) (sideeffect.Result, error) {
	if s.db == nil {
		return s.memComplete(act, lease, res)
	}
	return s.dbComplete(ctx, act, lease, res)
}

func (s *EffectStore) Release(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease) error {
	if s.db == nil {
		return s.memRelease(act, lease)
	}
	return s.dbUpdateLease(ctx, act, lease, "release", "")
}

func (s *EffectStore) Abandon(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, reason string) error {
	if s.db == nil {
		return s.memAbandon(act, lease)
	}
	return s.dbUpdateLease(ctx, act, lease, "abandon", reason)
}

func (s *EffectStore) Renew(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, ttl time.Duration) (sideeffect.Lease, error) {
	if ttl <= 0 {
		return sideeffect.Lease{}, sideeffect.ErrInvalidTTL
	}
	if s.db == nil {
		return s.memRenew(act, lease, ttl)
	}
	return s.dbRenew(ctx, act, lease, ttl)
}

func (s *EffectStore) MarkUncertain(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, reason string) error {
	if s.db == nil {
		return s.memMarkUncertain(act, lease, reason)
	}
	return s.dbUpdateLease(ctx, act, lease, "uncertain", reason)
}

func (s *EffectStore) BeginReconcile(ctx context.Context, act sideeffect.Action, ttl time.Duration) (sideeffect.Reconcile, error) {
	if ttl <= 0 {
		return sideeffect.Reconcile{}, sideeffect.ErrInvalidTTL
	}
	if act.Key == "" || act.Resource == "" {
		return sideeffect.Reconcile{}, sideeffect.ErrInvalidAction
	}
	if s.db == nil {
		return s.memBeginReconcile(act, ttl)
	}
	return s.dbBeginReconcile(ctx, act, ttl)
}

func (s *EffectStore) ResolveUncertain(ctx context.Context, act sideeffect.Action, res sideeffect.Resolution) (sideeffect.Outcome, sideeffect.Result, error) {
	if s.db == nil {
		return s.memResolveUncertain(act, res)
	}
	return s.dbResolveUncertain(ctx, act, res)
}

func (s *EffectStore) ResolveUncertainOwned(ctx context.Context, act sideeffect.Action, res sideeffect.Resolution, holder string) (sideeffect.Outcome, sideeffect.Result, error) {
	if s.db == nil {
		return s.memResolveUncertainOwned(act, res, holder)
	}
	return s.dbResolveUncertainOwned(ctx, act, res, holder)
}

// ── GORM-backed transactional implementation ──────────────────────────────────

func (s *EffectStore) dbAcquire(ctx context.Context, act sideeffect.Action, ttl time.Duration) (sideeffect.Outcome, sideeffect.Lease, sideeffect.Result, error) {
	now := s.clockNow()
	digest := sideeffect.HashPayload(act.Payload)
	var outcome sideeffect.Outcome
	var lease sideeffect.Lease
	var existingRes sideeffect.Result

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AIPendingAction
		qerr := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error
		if qerr != nil && !stderrors.Is(qerr, gorm.ErrRecordNotFound) {
			return qerr
		}

		if qerr == nil {
			if row.Resource != act.Resource || row.PayloadDigest != digest || (row.RetrySafety != "" && row.RetrySafety != retrySafetyStr(act.RetrySafety)) {
				return sideeffect.ErrActionConflict
			}
			if row.Status == "executed" {
				outcome = sideeffect.OutcomeReplayed
				existingRes = sideeffect.Result{Payload: []byte(row.Result)}
				return nil
			}
			if row.Status == "uncertain" {
				outcome = sideeffect.OutcomeUncertain
				return nil
			}
			if row.ReconcileHolder != "" && row.ReconcileExpires != nil && now.Before(*row.ReconcileExpires) {
				outcome = sideeffect.OutcomeUncertain
				return nil
			}
			if row.Status == "executing" && row.IntentExpires != nil {
				if now.Before(*row.IntentExpires) {
					outcome = sideeffect.OutcomeContended
					return nil
				}
				if act.RetrySafety != sideeffect.RetrySafetySafe {
					if err := tx.Model(&row).Updates(map[string]any{
						"status": "uncertain",
						"error":  "execution intent expired before commit",
					}).Error; err != nil {
						return err
					}
					outcome = sideeffect.OutcomeUncertain
					return nil
				}
			}
			var busy int64
			_ = tx.Model(&model.AIPendingAction{}).
				Where("resource = ? AND idempotency_key <> ? AND resource_holder <> '' AND resource_expires > ?", act.Resource, string(act.Key), now).
				Count(&busy).Error
			if busy > 0 {
				outcome = sideeffect.OutcomeContended
				return nil
			}
			var maxFence uint64
			_ = tx.Model(&model.AIPendingAction{}).Where("resource = ?", act.Resource).
				Select("COALESCE(MAX(fence_token), 0)").Scan(&maxFence).Error
			nextFence := maxFence + 1
			holder := "hld_" + uuid.NewString()[:16]
			exp := now.Add(ttl)
			if err := tx.Model(&row).Updates(map[string]any{
				"status":            "executing",
				"fence_token":       nextFence,
				"holder_id":         holder,
				"intent_expires":    &exp,
				"resource_holder":   holder,
				"resource_expires":  &exp,
				"reconcile_holder":  "",
				"reconcile_expires": nil,
				"decided_at":        &now,
			}).Error; err != nil {
				return err
			}
			outcome = sideeffect.OutcomeApplied
			lease = sideeffect.Lease{Resource: act.Resource, Fence: sideeffect.Fence(nextFence), Holder: holder, TTL: ttl}
			return nil
		}

		var busy int64
		_ = tx.Model(&model.AIPendingAction{}).
			Where("resource = ? AND resource_holder <> '' AND resource_expires > ?", act.Resource, now).
			Count(&busy).Error
		if busy > 0 {
			outcome = sideeffect.OutcomeContended
			return nil
		}

		var maxFence uint64
		_ = tx.Model(&model.AIPendingAction{}).Where("resource = ?", act.Resource).
			Select("COALESCE(MAX(fence_token), 0)").Scan(&maxFence).Error
		nextFence := maxFence + 1
		holder := "hld_" + uuid.NewString()[:16]
		exp := now.Add(ttl)
		rec := &model.AIPendingAction{
			ID:              "act_" + uuid.NewString()[:14],
			RouterID:        act.Tenant,
			Resource:        act.Resource,
			ToolName:        "managed_effect",
			Title:           string(act.Key),
			ParamsJSON:      string(act.Payload),
			PayloadDigest:   digest,
			IdempotencyKey:  string(act.Key),
			RetrySafety:     retrySafetyStr(act.RetrySafety),
			Status:          "executing",
			FenceToken:      nextFence,
			HolderID:        holder,
			IntentExpires:   &exp,
			ResourceHolder:  holder,
			ResourceExpires: &exp,
			CreatedAt:       now,
			ExpiresAt:       now.Add(15 * time.Minute),
			DecidedAt:       &now,
		}
		if err := tx.Create(rec).Error; err != nil {
			return err
		}
		outcome = sideeffect.OutcomeApplied
		lease = sideeffect.Lease{Resource: act.Resource, Fence: sideeffect.Fence(nextFence), Holder: holder, TTL: ttl}
		return nil
	})
	return outcome, lease, existingRes, err
}

func retrySafetyStr(s sideeffect.RetrySafety) string {
	switch s {
	case sideeffect.RetrySafetySafe:
		return "safe"
	case sideeffect.RetrySafetyUnknown:
		return "unknown"
	default:
		return "unsafe"
	}
}

func verifyLeaseOnRow(tx *gorm.DB, act sideeffect.Action, lease sideeffect.Lease) (*model.AIPendingAction, error) {
	if act.Resource != lease.Resource {
		return nil, sideeffect.ErrResourceMismatch
	}
	var row model.AIPendingAction
	if err := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error; err != nil {
		return nil, err
	}
	if row.Resource != lease.Resource || row.Resource != act.Resource {
		return nil, sideeffect.ErrResourceMismatch
	}
	if uint64(lease.Fence) < row.FenceToken {
		return nil, sideeffect.ErrFenceStale
	}
	if row.HolderID != lease.Holder {
		return nil, sideeffect.ErrNotHolder
	}
	if uint64(lease.Fence) != row.FenceToken {
		return nil, sideeffect.ErrFenceStale
	}
	return &row, nil
}

func (s *EffectStore) dbComplete(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, res sideeffect.Result) (sideeffect.Result, error) {
	var finalRes sideeffect.Result
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := verifyLeaseOnRow(tx, act, lease)
		if err != nil {
			return err
		}
		if row.Status == "executed" {
			finalRes = sideeffect.Result{Payload: []byte(row.Result)}
			return nil
		}
		if row.Status == "uncertain" {
			return sideeffect.ErrOutcomeUnknown
		}
		if row.IntentExpires != nil && !s.clockNow().Before(*row.IntentExpires) {
			return sideeffect.ErrFenceStale
		}
		now := s.clockNow()
		if err := tx.Model(row).Updates(map[string]any{
			"status":           "executed",
			"result":           string(res.Payload),
			"error":            "",
			"holder_id":        "",
			"intent_expires":   &now,
			"resource_holder":  "",
			"resource_expires": &now,
			"decided_at":       &now,
		}).Error; err != nil {
			return err
		}
		finalRes = res
		return nil
	})
	return finalRes, err
}

func (s *EffectStore) dbUpdateLease(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, mode, reason string) error {
	if act.Resource != lease.Resource {
		return sideeffect.ErrResourceMismatch
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AIPendingAction
		if err := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error; err != nil {
			return err
		}
		if row.Resource != lease.Resource || row.Resource != act.Resource {
			return sideeffect.ErrResourceMismatch
		}
		if uint64(lease.Fence) < row.FenceToken {
			return sideeffect.ErrFenceStale
		}
		now := s.clockNow()
		if mode == "release" {
			if row.ResourceHolder == "" || uint64(lease.Fence) != row.FenceToken || row.ResourceExpires == nil || !now.Before(*row.ResourceExpires) {
				return sideeffect.ErrFenceStale
			}
			if row.ResourceHolder != lease.Holder {
				return sideeffect.ErrNotHolder
			}
			return tx.Model(&row).Updates(map[string]any{
				"resource_holder":  "",
				"resource_expires": &now,
			}).Error
		}
		if row.HolderID != lease.Holder {
			return sideeffect.ErrNotHolder
		}
		if uint64(lease.Fence) != row.FenceToken || (row.IntentExpires != nil && !now.Before(*row.IntentExpires)) {
			return sideeffect.ErrFenceStale
		}
		switch mode {
		case "abandon":
			return tx.Model(&row).Updates(map[string]any{
				"status":           "failed",
				"error":            reason,
				"holder_id":        "",
				"intent_expires":   &now,
				"resource_holder":  "",
				"resource_expires": &now,
				"decided_at":       &now,
			}).Error
		case "uncertain":
			return tx.Model(&row).Updates(map[string]any{
				"status":         "uncertain",
				"error":          reason,
				"holder_id":      "",
				"intent_expires": &now,
				"decided_at":     &now,
			}).Error
		default:
			return fmt.Errorf("unsupported lease update mode: %s", mode)
		}
	})
}

func (s *EffectStore) dbRenew(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, ttl time.Duration) (sideeffect.Lease, error) {
	if act.Resource != lease.Resource {
		return sideeffect.Lease{}, sideeffect.ErrResourceMismatch
	}
	var next sideeffect.Lease
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AIPendingAction
		if err := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error; err != nil {
			return err
		}
		if row.Resource != lease.Resource || row.Resource != act.Resource {
			return sideeffect.ErrResourceMismatch
		}
		now := s.clockNow()
		if uint64(lease.Fence) < row.FenceToken || row.ResourceHolder == "" {
			return sideeffect.ErrFenceStale
		}
		if row.ResourceHolder != lease.Holder || row.HolderID != lease.Holder {
			return sideeffect.ErrNotHolder
		}
		if uint64(lease.Fence) != row.FenceToken || row.ResourceExpires == nil || !now.Before(*row.ResourceExpires) || row.IntentExpires == nil || !now.Before(*row.IntentExpires) {
			return sideeffect.ErrFenceStale
		}
		exp := now.Add(ttl)
		if err := tx.Model(&row).Updates(map[string]any{
			"intent_expires":   &exp,
			"resource_expires": &exp,
		}).Error; err != nil {
			return err
		}
		next = lease
		next.TTL = ttl
		return nil
	})
	return next, err
}

func (s *EffectStore) dbBeginReconcile(ctx context.Context, act sideeffect.Action, ttl time.Duration) (sideeffect.Reconcile, error) {
	now := s.clockNow()
	var out sideeffect.Reconcile
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AIPendingAction
		if err := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error; err != nil {
			return err
		}
		if row.Resource != act.Resource {
			return sideeffect.ErrResourceMismatch
		}
		if row.Status != "uncertain" {
			return sideeffect.ErrNotUncertain
		}
		if row.ReconcileHolder != "" && row.ReconcileExpires != nil && now.Before(*row.ReconcileExpires) {
			return sideeffect.ErrReconcileTaken
		}
		holder := "rec_" + uuid.NewString()[:16]
		exp := now.Add(ttl)
		if err := tx.Model(&row).Updates(map[string]any{
			"reconcile_holder":  holder,
			"reconcile_expires": &exp,
		}).Error; err != nil {
			return err
		}
		out = sideeffect.Reconcile{Holder: holder, ExpiresAt: exp}
		return nil
	})
	return out, err
}

func (s *EffectStore) dbResolveUncertain(ctx context.Context, act sideeffect.Action, res sideeffect.Resolution) (sideeffect.Outcome, sideeffect.Result, error) {
	return s.dbResolveUncertainInternal(ctx, act, res, false, "")
}

func (s *EffectStore) dbResolveUncertainOwned(ctx context.Context, act sideeffect.Action, res sideeffect.Resolution, holder string) (sideeffect.Outcome, sideeffect.Result, error) {
	return s.dbResolveUncertainInternal(ctx, act, res, true, holder)
}

func (s *EffectStore) dbResolveUncertainInternal(ctx context.Context, act sideeffect.Action, res sideeffect.Resolution, requireHolder bool, holder string) (sideeffect.Outcome, sideeffect.Result, error) {
	var outOutcome sideeffect.Outcome
	var outResult sideeffect.Result
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AIPendingAction
		if err := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error; err != nil {
			return err
		}
		if row.Resource != act.Resource {
			return sideeffect.ErrResourceMismatch
		}
		if row.Status == "executed" {
			outOutcome = sideeffect.OutcomeReplayed
			outResult = sideeffect.Result{Payload: []byte(row.Result)}
			return nil
		}
		if requireHolder {
			if row.ReconcileHolder == "" || row.ReconcileHolder != holder || row.ReconcileExpires == nil || !s.clockNow().Before(*row.ReconcileExpires) {
				return sideeffect.ErrReconcileLost
			}
		}
		if row.Status != "uncertain" {
			return sideeffect.ErrNotUncertain
		}
		now := s.clockNow()
		if res.Applied {
			if err := tx.Model(&row).Updates(map[string]any{
				"status":            "executed",
				"result":            string(res.Result.Payload),
				"error":             "",
				"holder_id":         "",
				"intent_expires":    &now,
				"reconcile_holder":  "",
				"reconcile_expires": nil,
				"decided_at":        &now,
			}).Error; err != nil {
				return err
			}
			outOutcome = sideeffect.OutcomeReplayed
			outResult = res.Result
			return nil
		}
		if row.RetrySafety == "unsafe" && !res.ForceRetryable {
			return sideeffect.ErrUnsafeNotRetryable
		}
		if err := tx.Model(&row).Updates(map[string]any{
			"status":            "failed",
			"error":             res.Reason,
			"holder_id":         "",
			"intent_expires":    &now,
			"reconcile_holder":  "",
			"reconcile_expires": nil,
			"decided_at":        &now,
		}).Error; err != nil {
			return err
		}
		outOutcome = sideeffect.OutcomeApplied
		return nil
	})
	return outOutcome, outResult, err
}

// ── In-memory transactional implementation (for unit tests) ───────────────────

func (s *EffectStore) memAcquire(act sideeffect.Action, ttl time.Duration) (sideeffect.Outcome, sideeffect.Lease, sideeffect.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clockNow()
	digest := sideeffect.HashPayload(act.Payload)
	st, ok := s.memActions[act.Key]
	if ok {
		if st.resource != act.Resource || st.payloadHash != digest || st.retrySafety != act.RetrySafety {
			return 0, sideeffect.Lease{}, sideeffect.Result{}, sideeffect.ErrActionConflict
		}
		if st.done {
			return sideeffect.OutcomeReplayed, sideeffect.Lease{}, st.result, nil
		}
		if st.uncertain {
			return sideeffect.OutcomeUncertain, sideeffect.Lease{}, sideeffect.Result{}, nil
		}
		if st.intentHolder != "" {
			if now.Before(st.intentExpiry) {
				return sideeffect.OutcomeContended, sideeffect.Lease{}, sideeffect.Result{}, nil
			}
			if act.RetrySafety != sideeffect.RetrySafetySafe {
				st.uncertain = true
				st.uncertainMsg = "execution intent expired before commit"
				st.intentHolder = ""
				st.intentFence = 0
				return sideeffect.OutcomeUncertain, sideeffect.Lease{}, sideeffect.Result{}, nil
			}
			st.intentHolder = ""
			st.intentFence = 0
		}
	} else {
		st = &memActionState{
			key:         act.Key,
			tenant:      act.Tenant,
			resource:    act.Resource,
			payloadHash: digest,
			retrySafety: act.RetrySafety,
		}
		s.memActions[act.Key] = st
	}

	resLease := s.memResource[act.Resource]
	if resLease != nil && resLease.holder != "" && now.Before(resLease.expires) {
		return sideeffect.OutcomeContended, sideeffect.Lease{}, sideeffect.Result{}, nil
	}
	var nextFence sideeffect.Fence = 1
	if resLease != nil && resLease.fence >= 1 {
		nextFence = resLease.fence + 1
	}
	holder := "hld_" + uuid.NewString()[:16]
	exp := now.Add(ttl)
	s.memResource[act.Resource] = &memResourceLease{fence: nextFence, holder: holder, expires: exp}
	st.intentFence = nextFence
	st.intentHolder = holder
	st.intentExpiry = exp
	return sideeffect.OutcomeApplied, sideeffect.Lease{Resource: act.Resource, Fence: nextFence, Holder: holder, TTL: ttl}, sideeffect.Result{}, nil
}

func (s *EffectStore) memComplete(act sideeffect.Action, lease sideeffect.Lease, res sideeffect.Result) (sideeffect.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.memActions[act.Key]
	if !ok {
		return sideeffect.Result{}, sideeffect.ErrActionConflict
	}
	if st.resource != lease.Resource || st.resource != act.Resource {
		return sideeffect.Result{}, sideeffect.ErrResourceMismatch
	}
	if st.intentHolder != lease.Holder {
		return sideeffect.Result{}, sideeffect.ErrNotHolder
	}
	if st.intentFence != lease.Fence {
		return sideeffect.Result{}, sideeffect.ErrFenceStale
	}
	if st.done {
		return st.result, nil
	}
	if st.uncertain {
		return sideeffect.Result{}, sideeffect.ErrOutcomeUnknown
	}
	if !s.clockNow().Before(st.intentExpiry) {
		return sideeffect.Result{}, sideeffect.ErrFenceStale
	}
	now := s.clockNow()
	st.done = true
	st.result = res
	st.intentFence = 0
	st.intentHolder = ""
	st.intentExpiry = now
	if rl := s.memResource[act.Resource]; rl != nil && rl.fence == lease.Fence && rl.holder == lease.Holder {
		rl.expires = now
	}
	return res, nil
}

func (s *EffectStore) memRelease(act sideeffect.Action, lease sideeffect.Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if act.Resource != lease.Resource {
		return sideeffect.ErrResourceMismatch
	}
	rl := s.memResource[lease.Resource]
	if rl == nil {
		return sideeffect.ErrNotHolder
	}
	if rl.fence > lease.Fence {
		return sideeffect.ErrFenceStale
	}
	if rl.holder != lease.Holder {
		return sideeffect.ErrNotHolder
	}
	if rl.fence != lease.Fence || !s.clockNow().Before(rl.expires) {
		return sideeffect.ErrFenceStale
	}
	rl.holder = ""
	rl.expires = s.clockNow()
	return nil
}

func (s *EffectStore) memAbandon(act sideeffect.Action, lease sideeffect.Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if act.Resource != lease.Resource {
		return sideeffect.ErrResourceMismatch
	}
	rl := s.memResource[lease.Resource]
	if rl != nil && rl.fence > lease.Fence {
		return sideeffect.ErrFenceStale
	}
	st, ok := s.memActions[act.Key]
	if !ok {
		return sideeffect.ErrNotHolder
	}
	if st.resource != lease.Resource || st.resource != act.Resource {
		return sideeffect.ErrResourceMismatch
	}
	if st.intentHolder != lease.Holder {
		return sideeffect.ErrNotHolder
	}
	if st.intentFence != lease.Fence || !s.clockNow().Before(st.intentExpiry) {
		return sideeffect.ErrFenceStale
	}
	now := s.clockNow()
	st.intentFence = 0
	st.intentHolder = ""
	st.intentExpiry = now
	if rl != nil && rl.fence == lease.Fence && rl.holder == lease.Holder {
		rl.holder = ""
		rl.expires = now
	}
	return nil
}

func (s *EffectStore) memRenew(act sideeffect.Action, lease sideeffect.Lease, ttl time.Duration) (sideeffect.Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if act.Resource != lease.Resource {
		return sideeffect.Lease{}, sideeffect.ErrResourceMismatch
	}
	now := s.clockNow()
	rl := s.memResource[lease.Resource]
	if rl != nil && (rl.fence > lease.Fence || rl.holder == "") {
		return sideeffect.Lease{}, sideeffect.ErrFenceStale
	}
	st, ok := s.memActions[act.Key]
	if !ok {
		return sideeffect.Lease{}, sideeffect.ErrNotHolder
	}
	if st.resource != lease.Resource || st.resource != act.Resource {
		return sideeffect.Lease{}, sideeffect.ErrResourceMismatch
	}
	if st.intentFence > lease.Fence || st.intentHolder == "" {
		return sideeffect.Lease{}, sideeffect.ErrFenceStale
	}
	if rl == nil || rl.fence != lease.Fence || !now.Before(rl.expires) || st.intentFence != lease.Fence || !now.Before(st.intentExpiry) {
		return sideeffect.Lease{}, sideeffect.ErrFenceStale
	}
	if st.intentHolder != lease.Holder || rl.holder != lease.Holder {
		return sideeffect.Lease{}, sideeffect.ErrNotHolder
	}
	exp := now.Add(ttl)
	st.intentExpiry = exp
	rl.expires = exp
	next := lease
	next.TTL = ttl
	return next, nil
}

func (s *EffectStore) memMarkUncertain(act sideeffect.Action, lease sideeffect.Lease, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.memActions[act.Key]
	if !ok {
		return sideeffect.ErrNotHolder
	}
	if st.resource != lease.Resource || st.resource != act.Resource {
		return sideeffect.ErrResourceMismatch
	}
	if st.intentHolder != lease.Holder {
		return sideeffect.ErrNotHolder
	}
	if st.intentFence != lease.Fence || !s.clockNow().Before(st.intentExpiry) {
		return sideeffect.ErrFenceStale
	}
	now := s.clockNow()
	st.uncertain = true
	st.uncertainMsg = reason
	st.intentFence = 0
	st.intentHolder = ""
	st.intentExpiry = now
	return nil
}

func (s *EffectStore) memBeginReconcile(act sideeffect.Action, ttl time.Duration) (sideeffect.Reconcile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.memActions[act.Key]
	if !ok {
		return sideeffect.Reconcile{}, sideeffect.ErrNotUncertain
	}
	if st.resource != act.Resource {
		return sideeffect.Reconcile{}, sideeffect.ErrResourceMismatch
	}
	if st.done || !st.uncertain {
		return sideeffect.Reconcile{}, sideeffect.ErrNotUncertain
	}
	now := s.clockNow()
	if st.reconcileHolder != "" && now.Before(st.reconcileExpires) {
		return sideeffect.Reconcile{}, sideeffect.ErrReconcileTaken
	}
	holder := "rec_" + uuid.NewString()[:16]
	exp := now.Add(ttl)
	st.reconcileHolder = holder
	st.reconcileExpires = exp
	return sideeffect.Reconcile{Holder: holder, ExpiresAt: exp}, nil
}

func (s *EffectStore) memResolveUncertain(act sideeffect.Action, res sideeffect.Resolution) (sideeffect.Outcome, sideeffect.Result, error) {
	return s.memResolveUncertainInternal(act, res, false, "")
}

func (s *EffectStore) memResolveUncertainOwned(act sideeffect.Action, res sideeffect.Resolution, holder string) (sideeffect.Outcome, sideeffect.Result, error) {
	return s.memResolveUncertainInternal(act, res, true, holder)
}

func (s *EffectStore) memResolveUncertainInternal(act sideeffect.Action, res sideeffect.Resolution, requireHolder bool, holder string) (sideeffect.Outcome, sideeffect.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.memActions[act.Key]
	if !ok {
		return 0, sideeffect.Result{}, sideeffect.ErrNotUncertain
	}
	if st.resource != act.Resource {
		return 0, sideeffect.Result{}, sideeffect.ErrResourceMismatch
	}
	if st.done {
		return sideeffect.OutcomeReplayed, st.result, nil
	}
	if requireHolder {
		if st.reconcileHolder == "" || st.reconcileHolder != holder || !s.clockNow().Before(st.reconcileExpires) {
			return 0, sideeffect.Result{}, sideeffect.ErrReconcileLost
		}
	}
	if !st.uncertain {
		return 0, sideeffect.Result{}, sideeffect.ErrNotUncertain
	}
	now := s.clockNow()
	st.reconcileHolder = ""
	st.reconcileExpires = time.Time{}
	if res.Applied {
		st.done = true
		st.result = res.Result
		st.uncertain = false
		st.intentHolder = ""
		st.intentFence = 0
		st.intentExpiry = now
		return sideeffect.OutcomeReplayed, res.Result, nil
	}
	if st.retrySafety == sideeffect.RetrySafetyUnsafe && !res.ForceRetryable {
		return 0, sideeffect.Result{}, sideeffect.ErrUnsafeNotRetryable
	}
	st.uncertain = false
	st.uncertainMsg = ""
	st.intentHolder = ""
	st.intentFence = 0
	st.intentExpiry = now
	return sideeffect.OutcomeApplied, sideeffect.Result{}, nil
}

func ComputePayloadDigest(v any) string {
	b, _ := json.Marshal(v)
	return sideeffect.HashPayload(b)
}
