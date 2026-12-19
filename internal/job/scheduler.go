package job

import (
	"context"
	stderrors "errors"
	"strconv"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
	"github.com/oekit/timertask/local"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/logger"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

var errNoClient = stderrors.New("ikuai client not initialized")

func itoa(n int) string { return strconv.Itoa(n) }

type Scheduler struct {
	cron   *local.Scheduler
	cancel context.CancelFunc
}

var (
	globalScheduler   *Scheduler
	TimedBlockExpirer func(ctx context.Context) error
)

// Start registers periodic jobs using oekit/timertask/local and launches them
// on a managed background lifecycle (no bare goroutines).
func Start(cfg *conf.Config) error {
	s, err := local.New(local.Config{Concurrency: 2})
	if err != nil {
		return err
	}

	jobsCfg := &cfg.Jobs

	for i, c := range jobsCfg.CustomISP {
		c := c
		tag := "custom-isp-" + strconv.Itoa(i+1)
		spec := normalizeCron(c.Cron)
		if err := s.ScheduleFor(tag, spec, func(ctx context.Context, _ time.Time) error {
			for _, routerID := range ikuai.GetRegistry().Names() {
				if err := SyncCustomISP(routerID, &c, jobsCfg); err != nil {
					logger.Error("custom-isp sync failed", "tag", tag, "router", routerID, "err", err)
				}
			}
			return nil
		}); err != nil {
			logger.Error("register custom-isp job failed", "tag", tag, "err", err)
		} else {
			logger.Info("registered custom-isp job", "tag", tag, "cron", spec)
		}
	}

	for i, c := range jobsCfg.StreamDomain {
		c := c
		tag := "stream-domain-" + strconv.Itoa(i+1)
		spec := normalizeCron(c.Cron)
		if err := s.ScheduleFor(tag, spec, func(ctx context.Context, _ time.Time) error {
			for _, routerID := range ikuai.GetRegistry().Names() {
				if err := SyncStreamDomain(routerID, &c, jobsCfg); err != nil {
					logger.Error("stream-domain sync failed", "tag", tag, "router", routerID, "err", err)
				}
			}
			return nil
		}); err != nil {
			logger.Error("register stream-domain job failed", "tag", tag, "err", err)
		} else {
			logger.Info("registered stream-domain job", "tag", tag, "cron", spec)
		}
	}

	// Per-minute auto-unblock check for timed client MAC blocks.
	_ = s.ScheduleFor("timed-client-block-expire", "* * * * *", func(ctx context.Context, _ time.Time) error {
		if TimedBlockExpirer != nil {
			if err := TimedBlockExpirer(ctx); err != nil {
				logx.Warn("timed client block expiry check failed", "err", err)
			}
		}
		return nil
	})

	// Daily telemetry retention cleanup (03:17 local time).
	retentionDays := cfg.AgentGateway.TelemetryRetentionDays
	if retentionDays <= 0 {
		retentionDays = 7
	}
	_ = s.ScheduleFor("telemetry-retention", "17 3 * * *", func(ctx context.Context, _ time.Time) error {
		gdb := db.GetDB()
		if gdb == nil {
			return nil
		}
		cutoff := time.Now().AddDate(0, 0, -retentionDays)
		res := gdb.WithContext(ctx).Where("collected_at < ?", cutoff).Delete(&model.TelemetrySample{})
		if res.Error != nil {
			logx.Warn("telemetry retention cleanup failed", "err", res.Error)
		} else if res.RowsAffected > 0 {
			logx.Info("cleaned expired telemetry samples", "rows", res.RowsAffected)
		}
		return nil
	})

	runCtx, cancel := context.WithCancel(context.Background())
	async.GoSafe(func() {
		if err := s.Start(runCtx); err != nil && !stderrors.Is(err, context.Canceled) {
			logger.Error("timertask scheduler exited", "err", err)
		}
	})

	globalScheduler = &Scheduler{cron: s, cancel: cancel}
	logger.Info("oekit timertask scheduler started")
	return nil
}

func Stop() {
	if globalScheduler != nil {
		if globalScheduler.cancel != nil {
			globalScheduler.cancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = globalScheduler.cron.Stop(ctx)
	}
}

func normalizeCron(raw string) string {
	if _, err := time.ParseDuration(raw); err == nil {
		// Convert simple duration like "4h" into equivalent hourly cron.
		d, _ := time.ParseDuration(raw)
		hrs := int(d.Hours())
		if hrs >= 1 && hrs < 24 {
			return "0 */" + strconv.Itoa(hrs) + " * * *"
		}
	}
	return raw
}

// Ensure sync import is referenced cleanly.
var _ sync.Locker
