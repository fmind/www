package site

import (
	"context"
	"io"
	"log/slog"
	"os"
	"time"
)

// CloudTraceLogKey is the special Cloud Logging field joining app logs to request logs.
const CloudTraceLogKey = "logging.googleapis.com/trace"

type traceContextKey struct{}

// WithCloudTrace attaches a Cloud Logging trace resource path to ctx.
func WithCloudTrace(ctx context.Context, cloudTrace string) context.Context {
	if cloudTrace == "" {
		return ctx
	}
	return context.WithValue(ctx, traceContextKey{}, cloudTrace)
}

// WithoutCloudTrace returns a child context with any Cloud Logging trace cleared.
func WithoutCloudTrace(ctx context.Context) context.Context {
	return context.WithValue(ctx, traceContextKey{}, "")
}

// CloudTraceFromContext returns the Cloud Logging trace resource path on ctx, if any.
func CloudTraceFromContext(ctx context.Context) string {
	v, _ := ctx.Value(traceContextKey{}).(string)
	return v
}

type traceHandler struct {
	slog.Handler
}

func (h traceHandler) Handle(ctx context.Context, r slog.Record) error {
	if trace := CloudTraceFromContext(ctx); trace != "" {
		r.AddAttrs(slog.String(CloudTraceLogKey, trace)) //nolint:sloglint // GCP Cloud Logging standard trace field key
	}
	return h.Handler.Handle(ctx, r)
}

func (h traceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return traceHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h traceHandler) WithGroup(name string) slog.Handler {
	return traceHandler{Handler: h.Handler.WithGroup(name)}
}

// ConfigureLogging constructs a structured logger matching the environment.
func ConfigureLogging(cfg Config, out io.Writer) *slog.Logger {
	if out == nil {
		out = os.Stderr
	}
	if cfg.Environment == EnvProduction {
		base := slog.NewJSONHandler(out, &slog.HandlerOptions{
			Level: slog.LevelInfo,
			ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
				if len(groups) > 0 {
					return a
				}
				switch a.Key {
				case slog.LevelKey:
					a.Key = "severity"
					if lvl, ok := a.Value.Any().(slog.Level); ok && lvl == slog.LevelWarn {
						a.Value = slog.StringValue("WARNING")
					}
				case slog.TimeKey:
					if t, ok := a.Value.Any().(time.Time); ok {
						a.Value = slog.StringValue(UTCStamp(t))
					}
				}
				return a
			},
		})
		return slog.New(traceHandler{Handler: base})
	}
	return slog.New(traceHandler{
		Handler: slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}),
	})
}
