# Logging

By default the kernel writes JSON lines to stderr at level info, as it always
has. The `log:` section of the config file, or `KERNEL_LOG_*` variables, change
where lines go, how they look, and how log files are rotated.

```yaml
log:
  level: info              # debug | info | warn | error
  format: json             # json | text
  output: both             # stderr (default) | stdout | file | both (stdout and file)
  add_source: false        # file and line of each call
  time_format: ""          # a Go layout, or unix, or unix_ms
  keys: { level: severity, msg: message }    # rename built-in keys (time, level, msg, source)
  redact: [msisdn]         # more attribute names to mask
  file:
    path: /var/log/kernel/kernel.log
    mode: "0640"
    max_size_mb: 100       # rotate before a line would pass this size; 0 = never
    max_age_days: 14       # delete rotated files older than this; 0 = keep
    max_backups: 10        # keep this many rotated files; 0 = keep all
    compress: true         # gzip rotated files
  audit_file: /var/log/kernel/audit.log     # the admin audit log, rotated with the same settings
```

| Variable | Setting |
| --- | --- |
| `KERNEL_LOG_LEVEL`, `KERNEL_LOG_FORMAT`, `KERNEL_LOG_OUTPUT` | level, format, output |
| `KERNEL_LOG_FILE` | `file.path` (and output `file` when none is set) |
| `KERNEL_LOG_FILE_MODE`, `KERNEL_LOG_MAX_SIZE_MB`, `KERNEL_LOG_MAX_AGE_DAYS`, `KERNEL_LOG_MAX_BACKUPS`, `KERNEL_LOG_COMPRESS` | `file.*` |
| `KERNEL_LOG_ADD_SOURCE`, `KERNEL_LOG_REDACT` | `add_source`, `redact` (comma separated) |
| `KERNEL_AUDIT_LOG` | `audit_file` (mode 0600 unless `file.mode` is set) |

Environment variables win over the file.

## Rotation

A rotated file is named `kernel-20260102T150405.000.log` (with `.gz` when
compressed) in the same directory. A line is never split across files.
Rotation is by size, not by clock; for daily files use `logrotate` and let the
kernel reopen the file: **SIGHUP reopens the log and audit files**.

## Level while running

```sh
curl -XPUT -H "Authorization: Bearer $TOKEN" $ADMIN/admin/log-level -d '{"level":"debug"}'
```

Needs the scope `log:write`; the change is audited. `GET` shows the level.

## What is on each line

Lines written for a request carry `request_id`, and `trace_id` when tracing is
on. A feature's logger (`h.Log()`) adds `feature`. Attribute names such as
`authorization`, `cookie`, `password`, `token`, `api_key` and anything ending in
`_token`, `_secret`, `_password` or `_key` are masked as `***`. That is a safety
net, not a reason to log secrets.

## In your own program

`adapters/logging.New(cfg, os.Stdout, os.Stderr)` returns a logger with the
same behaviour, a `Level` you can change, `Reopen` and `Close`. Pass its logger
to `client.Config.Log` for a features process.

### A features process

`client.Config.Log` takes the logger. Read the same `KERNEL_LOG_*` variables
(or your own prefix) and reopen the file on `SIGHUP`:

```go
var lc logging.Config
if err := lc.ApplyEnv(os.Getenv); err != nil {
	log.Fatal(err)
}
lg, err := logging.New(lc, os.Stdout, os.Stderr)
if err != nil {
	log.Fatal(err)
}
defer lg.Close()
hup := make(chan os.Signal, 1)
signal.Notify(hup, syscall.SIGHUP)
go func() {
	for range hup {
		lg.Reopen()
	}
}()
cfg := client.Config{Log: lg.Logger /* , ... */}
```

The features process then logs to its own rotated file. Give it a different
`KERNEL_LOG_FILE` from the kernel's, or the two processes write to one file.
