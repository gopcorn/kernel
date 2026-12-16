module github.com/gopcorn/kernel/conformance

go 1.27.1

require github.com/gopcorn/kernel/sdk v1.1.0

retract v1.1.0 // tagged while go.mod still required sdk v1.0.0, which lacks the callback API: it does not build. Use v1.1.1 or later.
