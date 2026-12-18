// Package temporal runs the workflows that features declare on Temporal.
//
// Engine implements sdk.WorkflowEngine: it is a Runner (the worker), and it
// starts, signals, describes, lists and terminates workflows. Each step of a
// workflow is an operation call that the kernel runs through Dispatch, so the
// timeout, limits, circuit breaker, metrics and tracing apply to it.
package temporal

import "github.com/gopcorn/kernel/adapters/temporalcfg"

// Config is the temporal: section of the config file. It lives in
// adapters/temporalcfg, which has no dependency on the Temporal SDK.
type Config = temporalcfg.Config

// TLS says how to connect securely.
type TLS = temporalcfg.TLS
