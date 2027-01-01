package wolbot

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oekit/logx"
)

// ChannelSettings is the runtime config passed into Reload.
type ChannelSettings struct {
	WeComEnabled    bool
	WeComBots       []WeComBotCred
	WeComAllowUsers string
	WeComWSURL      string
	Bemfa           BemfaConfig
}

// Manager supervises hot-reloadable WeCom & Bemfa outbound long connections.
type Manager struct {
	wakeFn    ActionWakeFunc
	logger    logx.Logger
	startedAt time.Time
	wakeCount atomic.Int64

	mu         sync.RWMutex
	cancel     context.CancelFunc
	bemfa      *BemfaWorker
	wecomBots  []*WeComBot
	generation int
}

func NewManager(wakeFn ActionWakeFunc, logger logx.Logger) *Manager {
	if logger == nil {
		logger = logx.NewStdLogger("wol-manager", logx.WithStdLevel(logx.LevelInfo))
	}
	return &Manager{
		wakeFn:    wakeFn,
		logger:    logger,
		startedAt: time.Now(),
	}
}

// Reload tears down existing background channels and launches a fresh generation.
func (m *Manager) Reload(settings ChannelSettings) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.bemfa = nil
	m.wecomBots = nil
	m.generation++

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel

	allowList := parseAllowList(settings.WeComAllowUsers)

	if settings.WeComEnabled {
		for _, cred := range settings.WeComBots {
			if strings.TrimSpace(cred.BotID) == "" || strings.TrimSpace(cred.Secret) == "" {
				continue
			}
			cred := cred
			allowCopy := allowList
			bot := NewWeComBot(cred, settings.WeComWSURL, allowCopy, func(text, actor string) string {
				eng := Engine{
					Targets:   m.loadTargets(),
					WakeFn:    m.wakeFn,
					Channel:   "wecom:" + cred.Label,
					Actor:     actor,
					UptimeSec: int64(time.Since(m.startedAt).Seconds()),
					WakeCount: m.wakeCount.Load(),
				}
				reply := eng.Handle(text)
				m.wakeCount.Add(1)
				return reply
			}, m.logger)
			m.wecomBots = append(m.wecomBots, bot)
			go bot.Run(ctx)
		}
	}

	if settings.Bemfa.Enabled && strings.TrimSpace(settings.Bemfa.UID) != "" && strings.TrimSpace(settings.Bemfa.Topic) != "" {
		bCfg := settings.Bemfa
		bCfg.Enabled = true
		bemfa := NewBemfaWorker(bCfg, func(actor string) (string, error) {
			targets := m.loadTargets()
			var tgt Target
			name := strings.TrimSpace(bCfg.TargetName)
			switch {
			case name != "":
				for _, t := range targets {
					if strings.EqualFold(t.Name, name) {
						tgt = t
						break
					}
				}
				if tgt.MAC == "" {
					return "", ErrTargetNotFound(name)
				}
			case len(targets) == 1:
				tgt = targets[0]
			case len(targets) == 0:
				return "", ErrNoTargets
			default:
				return "", ErrAmbiguousBemfaTarget
			}
			msg, err := m.wakeFn(tgt, "bemfa", actor)
			if err == nil {
				m.wakeCount.Add(1)
			}
			return msg, err
		}, m.logger)
		m.bemfa = bemfa
		go bemfa.Run(ctx)
	}
}

// TargetsProvider is injected so bots always read the latest DB device table without restarting.
var GlobalTargetsProvider func() []Target

func (m *Manager) loadTargets() []Target {
	if GlobalTargetsProvider != nil {
		return GlobalTargetsProvider()
	}
	return nil
}

// TriggerBemfaTest simulates a voice "打开电脑" event against the configured Bemfa target.
func (m *Manager) TriggerBemfaTest() (string, error) {
	m.mu.RLock()
	b := m.bemfa
	m.mu.RUnlock()
	if b != nil {
		return b.TriggerTest()
	}
	// Even when disconnected or disabled, resolve configured target and run wakeFn for testing.
	targets := m.loadTargets()
	if len(targets) == 0 {
		return "", ErrNoTargets
	}
	if m.wakeFn == nil {
		return "", nil
	}
	return m.wakeFn(targets[0], "bemfa:test", "manual-test")
}

// Stop shuts down all active outbound channels cleanly.
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.bemfa = nil
	m.wecomBots = nil
}

// StatusSnapshot returns the live status of all outbound channels.
type StatusSnapshot struct {
	WeComEnabled   bool           `json:"wecom_enabled"`
	WeComBots      []WeComBotView `json:"wecom_bots"`
	Bemfa          BemfaStatus    `json:"bemfa"`
	TotalWakeCount int64          `json:"total_wake_count"`
	UptimeSec      int64          `json:"uptime_sec"`
}

func (m *Manager) Status() StatusSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	bots := make([]WeComBotView, 0, len(m.wecomBots))
	for _, b := range m.wecomBots {
		bots = append(bots, b.Status())
	}
	var bf BemfaStatus
	if m.bemfa != nil {
		bf = m.bemfa.Status()
	}
	return StatusSnapshot{
		WeComEnabled:   len(bots) > 0,
		WeComBots:      bots,
		Bemfa:          bf,
		TotalWakeCount: m.wakeCount.Load(),
		UptimeSec:      int64(time.Since(m.startedAt).Seconds()),
	}
}

func parseAllowList(raw string) []string {
	var out []string
	for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '，' || r == ' ' || r == '\n' || r == '\t'
	}) {
		if s := strings.TrimSpace(tok); s != "" {
			out = append(out, s)
		}
	}
	return out
}

type wolError string

func (e wolError) Error() string { return string(e) }

const (
	ErrNoTargets            wolError = "尚未登记任何 WOL 设备"
	ErrAmbiguousBemfaTarget wolError = "登记了多台设备但未在小爱同学配置中指定默认唤醒设备"
)

func ErrTargetNotFound(name string) error {
	return wolError("未找到设备「" + name + "」")
}
