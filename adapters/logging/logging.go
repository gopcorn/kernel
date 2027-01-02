// Package logging builds the kernel's logger from a config: where lines go
// (stdout, stderr, a file with rotation), their format (JSON or text), the
// level, and which fields are masked.
//
// With no config the result is what the kernel always did: JSON lines on
// stderr at level info.
package logging

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the log: section of the config file. The same settings can be given
// as KERNEL_LOG_* environment variables (see ApplyEnv).
type Config struct {
	Level     string `yaml:"level"`      // debug, info (default), warn or error
	Format    string `yaml:"format"`     // json (default) or text
	Output    string `yaml:"output"`     // stderr (default), stdout, file or both (stdout and file)
	AddSource bool   `yaml:"add_source"` // add the file and line of each call
	// TimeFormat is a Go time layout for the time of each line, or "unix" or
	// "unix_ms". The default is the slog format (RFC 3339 with nanoseconds).
	TimeFormat string `yaml:"time_format"`
	// Keys renames the built-in keys: time, level, msg, source. For example
	// {level: severity, msg: message} suits Google Cloud Logging.
	Keys   map[string]string `yaml:"keys"`
	Redact []string          `yaml:"redact"` // attribute names to mask, on top of the built-in list
	File   File              `yaml:"file"`   // used when output is file or both
	// AuditFile is where the admin audit log goes, rotated with the same File settings.
	// It replaces KERNEL_AUDIT_LOG when set.
	AuditFile string `yaml:"audit_file"`
}

// File is the rotation of a log file.
type File struct {
	Path       string `yaml:"path"`
	Mode       string `yaml:"mode"`        // permissions of a new file, octal; default 0640
	MaxSizeMB  int    `yaml:"max_size_mb"` // rotate when the file would pass this; 0 means never
	MaxAgeDays int    `yaml:"max_age_days"`
	MaxBackups int    `yaml:"max_backups"`
	Compress   bool   `yaml:"compress"`
}

// Validate checks the values. It is called when the section is decoded.
func (c *Config) Validate() error {
	if _, err := ParseLevel(c.Level); err != nil {
		return err
	}
	switch c.Format {
	case "", "json", "text":
	default:
		return fmt.Errorf("format %q must be json or text", c.Format)
	}
	switch c.Output {
	case "", "stderr", "stdout":
	case "file", "both":
	default:
		return fmt.Errorf("output %q must be stderr, stdout, file or both", c.Output)
	}
	for k := range c.Keys {
		switch k {
		case "time", "level", "msg", "source":
		default:
			return fmt.Errorf("keys: %q is not a built-in key (time, level, msg, source)", k)
		}
	}
	if c.File.MaxSizeMB < 0 || c.File.MaxAgeDays < 0 || c.File.MaxBackups < 0 {
		return errors.New("file.max_size_mb, max_age_days and max_backups cannot be negative")
	}
	if _, err := c.File.mode(); err != nil {
		return err
	}
	return nil
}

func (f File) mode() (os.FileMode, error) {
	if f.Mode == "" {
		return 0o640, nil
	}
	m, err := strconv.ParseUint(f.Mode, 8, 32)
	if err != nil || m > 0o777 {
		return 0, fmt.Errorf("file.mode %q must be an octal number such as 0640", f.Mode)
	}
	return os.FileMode(m), nil
}

func (f File) rotator(path string) (*Rotator, error) {
	mode, err := f.mode()
	if err != nil {
		return nil, err
	}
	return NewRotator(RotatorConfig{
		Path: path, Mode: mode, MaxSize: int64(f.MaxSizeMB) << 20,
		MaxAge: time.Duration(f.MaxAgeDays) * 24 * time.Hour, MaxBackups: f.MaxBackups, Compress: f.Compress,
	})
}

// ApplyEnv lets environment variables win over the file:
//
//	KERNEL_LOG_LEVEL, KERNEL_LOG_FORMAT, KERNEL_LOG_OUTPUT, KERNEL_LOG_ADD_SOURCE,
//	KERNEL_LOG_REDACT (comma separated), KERNEL_LOG_FILE (path), KERNEL_LOG_FILE_MODE,
//	KERNEL_LOG_MAX_SIZE_MB, KERNEL_LOG_MAX_AGE_DAYS, KERNEL_LOG_MAX_BACKUPS,
//	KERNEL_LOG_COMPRESS, KERNEL_AUDIT_LOG (the audit file).
func (c *Config) ApplyEnv(getenv func(string) string) error {
	str := func(name string, dst *string) {
		if v := getenv(name); v != "" {
			*dst = v
		}
	}
	num := func(name string, dst *int) error {
		if v := getenv(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return fmt.Errorf("%s %q must be a whole number of 0 or more", name, v)
			}
			*dst = n
		}
		return nil
	}
	boolean := func(name string, dst *bool) error {
		if v := getenv(name); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s %q must be true or false", name, v)
			}
			*dst = b
		}
		return nil
	}
	str("KERNEL_LOG_LEVEL", &c.Level)
	str("KERNEL_LOG_FORMAT", &c.Format)
	str("KERNEL_LOG_OUTPUT", &c.Output)
	str("KERNEL_LOG_FILE", &c.File.Path)
	str("KERNEL_LOG_FILE_MODE", &c.File.Mode)
	str("KERNEL_AUDIT_LOG", &c.AuditFile)
	if v := getenv("KERNEL_LOG_REDACT"); v != "" {
		c.Redact = strings.Split(v, ",")
	}
	for _, step := range []error{
		num("KERNEL_LOG_MAX_SIZE_MB", &c.File.MaxSizeMB), num("KERNEL_LOG_MAX_AGE_DAYS", &c.File.MaxAgeDays),
		num("KERNEL_LOG_MAX_BACKUPS", &c.File.MaxBackups),
		boolean("KERNEL_LOG_COMPRESS", &c.File.Compress), boolean("KERNEL_LOG_ADD_SOURCE", &c.AddSource),
	} {
		if step != nil {
			return step
		}
	}
	// A file path with no output chosen means "write there": that is what a person who sets only KERNEL_LOG_FILE wants.
	if c.Output == "" && c.File.Path != "" {
		c.Output = "file"
	}
	return c.Validate()
}

// ParseLevel reads debug, info, warn or error. Empty means info.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("level %q must be debug, info, warn or error", s)
}

// Logger is what New returns.
type Logger struct {
	*slog.Logger
	// Level can be changed while the program runs (the admin API does).
	Level *slog.LevelVar
	// Mask hides the value of an attribute that the logger redacts. Give it to
	// kernel.WithLogMask so that a copy of the lines is masked the same way.
	Mask func(groups []string, a slog.Attr) slog.Attr

	files []*Rotator
	// Audit is the writer of the audit log, or nil when AuditFile is not set.
	Audit *Rotator
}

// New builds a logger. Close it when the program stops.
func New(c Config, stdout, stderr io.Writer) (*Logger, error) {
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("log: %w", err)
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	l := &Logger{Level: new(slog.LevelVar), Mask: masker(c.Redact)}
	lv, _ := ParseLevel(c.Level)
	l.Level.Set(lv)

	var w io.Writer
	switch c.Output {
	case "", "stderr":
		w = stderr
	case "stdout":
		w = stdout
	case "file", "both":
		if c.File.Path == "" {
			return nil, fmt.Errorf("log: output %s needs file.path (or KERNEL_LOG_FILE)", c.Output)
		}
		rot, err := c.File.rotator(c.File.Path)
		if err != nil {
			return nil, fmt.Errorf("log file: %w", err)
		}
		l.files = append(l.files, rot)
		w = rot
		if c.Output == "both" {
			w = io.MultiWriter(stdout, rot)
		}
	}
	if c.AuditFile != "" {
		af := c.File
		if af.Mode == "" {
			af.Mode = "0600" // the audit log was always private; keep it so
		}
		rot, err := af.rotator(c.AuditFile)
		if err != nil {
			l.Close() // #nosec G104 -- the error below is the one to report
			return nil, fmt.Errorf("audit log: %w", err)
		}
		l.files = append(l.files, rot)
		l.Audit = rot
	}
	opts := &slog.HandlerOptions{Level: l.Level, AddSource: c.AddSource, ReplaceAttr: attrs(c)}
	var h slog.Handler
	if c.Format == "text" {
		h = slog.NewTextHandler(w, opts)
	} else {
		h = slog.NewJSONHandler(w, opts)
	}
	l.Logger = slog.New(h)
	return l, nil
}

// Reopen reopens every log file, for logrotate and SIGHUP.
func (l *Logger) Reopen() error {
	var errs []error
	for _, f := range l.files {
		if err := f.Reopen(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Close flushes and closes the files.
func (l *Logger) Close() error {
	var errs []error
	for _, f := range l.files {
		if err := f.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// builtin are attribute names that are always masked.
var builtin = []string{"authorization", "proxy-authorization", "cookie", "set-cookie", "password", "passwd", "secret", "token", "api_key", "apikey", "private_key"}

const mask = "***"

// masker returns a ReplaceAttr that hides the value of any attribute whose name
// is in the built-in list or in extra, or ends in _token, _secret, _password or
// _key. It is a safety net, not a reason to log secrets.
func masker(extra []string) func([]string, slog.Attr) slog.Attr {
	names := map[string]bool{}
	for _, n := range builtin {
		names[n] = true
	}
	for _, n := range extra {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			names[n] = true
		}
	}
	return func(_ []string, a slog.Attr) slog.Attr {
		k := strings.ToLower(a.Key)
		if names[k] || strings.HasSuffix(k, "_token") || strings.HasSuffix(k, "_secret") || strings.HasSuffix(k, "_password") || strings.HasSuffix(k, "_key") {
			if a.Value.Kind() != slog.KindGroup {
				return slog.String(a.Key, mask)
			}
		}
		return a
	}
}

// attrs combines masking, key renaming and the time format.
func attrs(c Config) func([]string, slog.Attr) slog.Attr {
	mask := masker(c.Redact)
	return func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 {
			switch a.Key {
			case slog.TimeKey:
				if t, ok := a.Value.Any().(time.Time); ok {
					switch c.TimeFormat {
					case "":
					case "unix":
						a = slog.Int64(a.Key, t.Unix())
					case "unix_ms":
						a = slog.Int64(a.Key, t.UnixMilli())
					default:
						a = slog.String(a.Key, t.Format(c.TimeFormat))
					}
				}
			}
			builtin := true
			switch a.Key {
			case slog.LevelKey:
				_, builtin = a.Value.Any().(slog.Level)
			case slog.TimeKey:
				_, builtin = a.Value.Any().(time.Time)
				if !builtin { // already formatted above
					builtin = c.TimeFormat != ""
				}
			}
			if to, ok := c.Keys[a.Key]; ok && to != "" && builtin {
				a.Key = to
			}
		}
		return mask(groups, a)
	}
}
