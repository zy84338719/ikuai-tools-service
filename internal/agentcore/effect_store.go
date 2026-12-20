package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/yi-nology/goagent-kernel/commitgate"
	"github.com/yi-nology/goagent-kernel/sideeffect"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

// EffectStore implements goagent-kernel/sideeffect.Store backed by GORM/SQLite
// (or an in-memory fallback when db == nil for unit tests).
// It enforces the exact 5-step priority contract:
//
//	Completed (Replayed) > Uncertain > Active Intent (Contended / Uncertain) > Resource Held (Contended) > Granted.
type EffectStore struct {
	db *gorm.DB

	mu          sync.Mutex
	memActions  map[sideeffect.Key]*memActionState
	memResource map[string]*memResourceLease
}

type memActionState struct {
	key          sideeffect.Key
	tenant       string
	resource     string
	payloadHash  string
	retrySafety  sideeffect.RetrySafety
	done         bool
	result       sideeffect.Result
	uncertain    bool
	uncertainMsg string
	intentFence  sideeffect.Fence
	intentHolder string
	intentExpiry time.Time
}

type memResourceLease struct {
	fence   sideeffect.Fence
	holder  string
	expires time.Time
}

func NewEffectStore(db *gorm.DB) *EffectStore {
	return &EffectStore{
		db:          db,
		memActions:  map[sideeffect.Key]*memActionState{},
		memResource: map[string]*memResourceLease{},
	}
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
		return s.memRelease(lease)
	}
	return s.dbUpdateLease(ctx, lease, "release", "")
}

func (s *EffectStore) Abandon(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, reason string) error {
	if s.db == nil {
		return s.memAbandon(act, lease)
	}
	return s.dbUpdateLease(ctx, lease, "abandon", reason)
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
	return s.dbUpdateLease(ctx, lease, "uncertain", reason)
}

func (s *EffectStore) ResolveUncertain(_ context.Context, _ sideeffect.Action, _ sideeffect.Resolution) (sideeffect.Outcome, sideeffect.Result, error) {
	return 0, sideeffect.Result{}, fmt.Errorf("use AIPendingAction reconciliation for uncertain actions")
}

func (s *EffectStore) BeginReconcile(_ context.Context, _ sideeffect.Action, _ time.Duration) (sideeffect.Reconcile, error) {
	return sideeffect.Reconcile{}, fmt.Errorf("reconcile not enabled on single-node store")
}

// ── GORM-backed transactional implementation ──────────────────────────────────

func (s *EffectStore) dbAcquire(ctx context.Context, act sideeffect.Action, ttl time.Duration) (sideeffect.Outcome, sideeffect.Lease, sideeffect.Result, error) {
	if act.Key == "" || act.Resource == "" {
		return 0, sideeffect.Lease{}, sideeffect.Result{}, sideeffect.ErrInvalidAction
	}
	now := time.Now()
	digest := sideeffect.HashPayload(act.Payload)
	var outcome sideeffect.Outcome
	var lease sideeffect.Lease
	var existingRes sideeffect.Result

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AIPendingAction
		qerr := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error
		if qerr != nil && !errors.Is(qerr, gorm.ErrRecordNotFound) {
			return qerr
		}

		if qerr == nil {
			if row.Resource != act.Resource || row.PayloadDigest != digest {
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
				Where("resource = ? AND idempotency_key <> ? AND status = 'executing' AND intent_expires > ?", act.Resource, string(act.Key), now).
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
				"status":         "executing",
				"fence_token":    nextFence,
				"holder_id":      holder,
				"intent_expires": &exp,
				"decided_at":     &now,
			}).Error; err != nil {
				return err
			}
			outcome = sideeffect.OutcomeApplied
			lease = sideeffect.Lease{Resource: act.Resource, Fence: sideeffect.Fence(nextFence), Holder: holder, TTL: ttl}
			return nil
		}

		var busy int64
		_ = tx.Model(&model.AIPendingAction{}).
			Where("resource = ? AND status = 'executing' AND intent_expires > ?", act.Resource, now).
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
		safetyStr := "unsafe"
		if act.RetrySafety == sideeffect.RetrySafetySafe {
			safetyStr = "safe"
		} else if act.RetrySafety == sideeffect.RetrySafetyUnknown {
			safetyStr = "unknown"
		}
		rec := &model.AIPendingAction{
			ID:             "act_" + uuid.NewString()[:14],
			RouterID:       act.Tenant,
			Resource:       act.Resource,
			ToolName:       "managed_effect",
			Title:          string(act.Key),
			ParamsJSON:     string(act.Payload),
			PayloadDigest:  digest,
			IdempotencyKey: string(act.Key),
			RetrySafety:    safetyStr,
			Status:         "executing",
			FenceToken:     nextFence,
			HolderID:       holder,
			IntentExpires:  &exp,
			CreatedAt:      now,
			ExpiresAt:      now.Add(15 * time.Minute),
			DecidedAt:      &now,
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

func verifyLeaseOnRow(tx *gorm.DB, act sideeffect.Action, lease sideeffect.Lease) (*model.AIPendingAction, error) {
	var row model.AIPendingAction
	if err := tx.Where("idempotency_key = ?", string(act.Key)).First(&row).Error; err != nil {
		return nil, err
	}
	if row.Resource != lease.Resource || row.Resource != act.Resource {
		return nil, sideeffect.ErrResourceMismatch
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
		if err := tx.Model(row).Updates(map[string]any{
			"status":     "executed",
			"result":     string(res.Payload),
			"error":      "",
			"decided_at": time.Now(),
		}).Error; err != nil {
			return err
		}
		finalRes = res
		return nil
	})
	return finalRes, err
}

func (s *EffectStore) dbUpdateLease(ctx context.Context, lease sideeffect.Lease, mode, reason string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.AIPendingAction
		if err := tx.Where("resource = ? AND holder_id = ? AND fence_token = ?", lease.Resource, lease.Holder, uint64(lease.Fence)).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return sideeffect.ErrNotHolder
			}
			return err
		}
		now := time.Now()
		switch mode {
		case "release":
			return tx.Model(&row).Update("intent_expires", &now).Error
		case "abandon":
			return tx.Model(&row).Updates(map[string]any{
				"status":     "failed",
				"error":      reason,
				"decided_at": &now,
			}).Error
		case "uncertain":
			return tx.Model(&row).Updates(map[string]any{
				"status":     "uncertain",
				"error":      reason,
				"decided_at": &now,
			}).Error
		default:
			return fmt.Errorf("unsupported lease update mode: %s", mode)
		}
	})
}

func (s *EffectStore) dbRenew(ctx context.Context, act sideeffect.Action, lease sideeffect.Lease, ttl time.Duration) (sideeffect.Lease, error) {
	var next sideeffect.Lease
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := verifyLeaseOnRow(tx, act, lease)
		if err != nil {
			return err
		}
		now := time.Now()
		if row.IntentExpires != nil && now.After(*row.IntentExpires) {
			return sideeffect.ErrFenceStale
		}
		exp := now.Add(ttl)
		if err := tx.Model(row).Update("intent_expires", &exp).Error; err != nil {
			return err
		}
		next = lease
		next.TTL = ttl
		return nil
	})
	return next, err
}

// ── In-memory transactional implementation (for unit tests) ───────────────────

func (s *EffectStore) memAcquire(act sideeffect.Action, ttl time.Duration) (sideeffect.Outcome, sideeffect.Lease, sideeffect.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if act.Key == "" || act.Resource == "" {
		return 0, sideeffect.Lease{}, sideeffect.Result{}, sideeffect.ErrInvalidAction
	}
	now := time.Now()
	digest := sideeffect.HashPayload(act.Payload)
	st, ok := s.memActions[act.Key]
	if ok {
		if st.resource != act.Resource || st.payloadHash != digest {
			return 0, sideeffect.Lease{}, sideeffect.Result{}, sideeffect.ErrActionConflict
		}
		if st.done {
			return sideeffect.OutcomeReplayed, sideeffect.Lease{}, st.result, nil
		}
		if st.uncertain {
			return sideeffect.OutcomeUncertain, sideeffect.Lease{}, sideeffect.Result{}, nil
		}
		if st.intentFence > 0 {
			if now.Before(st.intentExpiry) {
				return sideeffect.OutcomeContended, sideeffect.Lease{}, sideeffect.Result{}, nil
			}
			if act.RetrySafety != sideeffect.RetrySafetySafe {
				st.intentFence = 0
				st.uncertain = true
				st.uncertainMsg = "execution intent expired before commit"
				return sideeffect.OutcomeUncertain, sideeffect.Lease{}, sideeffect.Result{}, nil
			}
			st.intentFence = 0
			st.intentHolder = ""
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
	if resLease != nil && now.Before(resLease.expires) {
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
		return sideeffect.Result{}, gorm.ErrRecordNotFound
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
	st.done = true
	st.result = res
	st.intentFence = 0
	st.intentHolder = ""
	if rl := s.memResource[act.Resource]; rl != nil && rl.fence == lease.Fence && rl.holder == lease.Holder {
		rl.expires = time.Now()
	}
	return res, nil
}

func (s *EffectStore) memRelease(lease sideeffect.Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rl := s.memResource[lease.Resource]
	if rl == nil || rl.holder != lease.Holder || rl.fence != lease.Fence {
		return sideeffect.ErrNotHolder
	}
	rl.expires = time.Now()
	return nil
}

func (s *EffectStore) memAbandon(act sideeffect.Action, lease sideeffect.Lease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.memActions[act.Key]
	if !ok || st.intentHolder != lease.Holder || st.intentFence != lease.Fence {
		return sideeffect.ErrNotHolder
	}
	st.intentFence = 0
	st.intentHolder = ""
	if rl := s.memResource[lease.Resource]; rl != nil && rl.fence == lease.Fence && rl.holder == lease.Holder {
		rl.expires = time.Now()
	}
	return nil
}

func (s *EffectStore) memRenew(act sideeffect.Action, lease sideeffect.Lease, ttl time.Duration) (sideeffect.Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.memActions[act.Key]
	if !ok || st.intentHolder != lease.Holder || st.intentFence != lease.Fence || time.Now().After(st.intentExpiry) {
		return sideeffect.Lease{}, sideeffect.ErrFenceStale
	}
	exp := time.Now().Add(ttl)
	st.intentExpiry = exp
	if rl := s.memResource[lease.Resource]; rl != nil && rl.fence == lease.Fence && rl.holder == lease.Holder {
		rl.expires = exp
	}
	next := lease
	next.TTL = ttl
	return next, nil
}

func (s *EffectStore) memMarkUncertain(act sideeffect.Action, lease sideeffect.Lease, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.memActions[act.Key]
	if !ok || st.intentHolder != lease.Holder || st.intentFence != lease.Fence {
		return sideeffect.ErrNotHolder
	}
	st.uncertain = true
	st.uncertainMsg = reason
	st.intentFence = 0
	st.intentHolder = ""
	return nil
}

func ComputePayloadDigest(v any) string {
	b, _ := json.Marshal(v)
	return sideeffect.HashPayload(b)
}
