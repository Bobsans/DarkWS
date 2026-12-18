// Package diagnostics isolates SDK logging from application request contexts.
package diagnostics

import (
	"context"
	"log/slog"
)

// Log accepts only safe, explicitly selected attributes. A broken application
// handler must not change a response or terminate a transport goroutine.
func Log(logger *slog.Logger, level slog.Level, event string, attrs ...slog.Attr) {
	if logger == nil {
		return
	}
	defer func() { _ = recover() }()
	logger.LogAttrs(context.Background(), level, event, attrs...)
}
