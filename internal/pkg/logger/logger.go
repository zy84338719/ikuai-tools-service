package logger

import (
	"github.com/oekit/logx"
	"github.com/oekit/logx/sink"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
)

var (
	appLogger   logx.Logger
	rawLogger   logx.Logger
	auditLogger logx.Logger
	rotSink     *sink.RotatingSink
)

// Init wires oekit/logx structured logging with sensitive credential redaction
// and a dedicated audit logger (audit level locked at Info, immune to LOG_LEVEL).
func Init(cfg *conf.Config) error {
	level := logx.ParseLogLevelOr(cfg.Log.Level, logx.LevelInfo)

	raw := logx.NewSlogLogger(cfg.App.Name, logx.WithLevel(level))
	base := logx.WithFilter(raw, logx.FilterKey("password", "passwd", "token", "secret", "api_key", "apikey", "authorization"))
	if cfg.Log.Filename != "" {
		s, err := sink.NewRotatingSink(
			cfg.Log.Filename,
			cfg.Log.MaxSize,
			sink.WithMaxBackups(cfg.Log.MaxBackups),
			sink.WithMaxAge(cfg.Log.MaxAge),
			sink.WithCompress(cfg.Log.Compress),
		)
		if err != nil {
			return err
		}
		rotSink = s
	}
	logx.SetDefault(base)
	appLogger = base
	rawLogger = raw
	auditLogger = logx.NewAuditLogger("ikuai-audit")
	return nil
}

// ApplyLevel hot-applies a log level to the live logger (config hot-reload).
// Both the backend and the filter wrapper's gate are set: the wrapper can only
// tighten relative to its base, so raising verbosity must widen both.
func ApplyLevel(level string) {
	lvl := logx.ParseLogLevelOr(level, logx.LevelInfo)
	if rawLogger != nil {
		rawLogger.SetLevel(lvl)
	}
	if appLogger != nil {
		appLogger.SetLevel(lvl)
	}
}

func L() logx.Logger {
	if appLogger == nil {
		appLogger = logx.Default()
	}
	return appLogger
}

func Audit() logx.Logger {
	if auditLogger == nil {
		auditLogger = logx.NewAuditLogger("ikuai-audit")
	}
	return auditLogger
}

func Info(msg string, kv ...any)  { L().Info(msg, kv...) }
func Warn(msg string, kv ...any)  { L().Warn(msg, kv...) }
func Error(msg string, kv ...any) { L().Error(msg, kv...) }
func Debug(msg string, kv ...any) { L().Debug(msg, kv...) }

func Sync() {
	if rotSink != nil {
		_ = rotSink.Close()
	}
}
