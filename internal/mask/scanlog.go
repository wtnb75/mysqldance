package mask

import (
	"context"
	"log/slog"
	"sync"
)

// scanWarnOnce returns a logger that passes a warning of the scan package once
// per rule id and filter kind. A filter expression that fails on every row of a
// large dump would otherwise log once per row and table (B-303). Other records
// pass as they are, and WithAttrs and WithGroup keep the same seen set.
func scanWarnOnce(log *slog.Logger) *slog.Logger {
	return slog.New(&scanWarnHandler{next: log.Handler(), seen: &sync.Map{}})
}

type scanWarnHandler struct {
	next slog.Handler
	seen *sync.Map // "rule\x00filter" -> struct{}
}

func (h *scanWarnHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *scanWarnHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		var rule, filter string
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "rule":
				rule = a.Value.String()
			case "filter":
				filter = a.Value.String()
			}
			return true
		})
		if rule != "" && filter != "" {
			if _, dup := h.seen.LoadOrStore(rule+"\x00"+filter, struct{}{}); dup {
				return nil
			}
		}
	}
	return h.next.Handle(ctx, r)
}

func (h *scanWarnHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &scanWarnHandler{next: h.next.WithAttrs(attrs), seen: h.seen}
}

func (h *scanWarnHandler) WithGroup(name string) slog.Handler {
	return &scanWarnHandler{next: h.next.WithGroup(name), seen: h.seen}
}
