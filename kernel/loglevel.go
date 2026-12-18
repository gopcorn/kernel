// kernel/loglevel.go

package kernel

import (
	"log/slog"
	"net/http"
	"strings"
)

// WithLogLevel lets the admin API change the log level while the kernel runs.
// Pass the LevelVar that the logger was built with.
func WithLogLevel(v *slog.LevelVar) Option { return func(k *Kernel) { k.logLevel = v } }

type logLevelBody struct {
	Level string `json:"level"`
}

func (k *Kernel) showLogLevel(w http.ResponseWriter, _ *http.Request) {
	if k.logLevel == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "this kernel was not given a log level to change (WithLogLevel)"})
		return
	}
	writeJSON(w, http.StatusOK, logLevelBody{Level: strings.ToLower(k.logLevel.Level().String())})
}

// setLogLevel is PUT /admin/log-level {"level":"debug"}. It needs the scope
// log:write and is audited like every other admin change.
func (k *Kernel) setLogLevel(w http.ResponseWriter, r *http.Request) {
	if k.logLevel == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "this kernel was not given a log level to change (WithLogLevel)"})
		return
	}
	var in logLevelBody
	if !readJSON(w, r, &in) {
		return
	}
	var lv slog.Level
	switch strings.ToLower(in.Level) {
	case "debug":
		lv = slog.LevelDebug
	case "info":
		lv = slog.LevelInfo
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "level must be debug, info, warn or error"})
		return
	}
	old := strings.ToLower(k.logLevel.Level().String())
	k.logLevel.Set(lv)
	k.audit(r.Context(), r, AuditEvent{Action: "log.level", Outcome: "ok", Detail: map[string]string{"level": old + " -> " + strings.ToLower(in.Level)}})
	writeJSON(w, http.StatusOK, logLevelBody{Level: strings.ToLower(in.Level)})
}
