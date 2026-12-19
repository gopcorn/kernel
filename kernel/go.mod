module github.com/gopcorn/kernel/kernel

go 1.27.1

require (
	github.com/gopcorn/kernel/sdk v1.4.0
	go.yaml.in/yaml/v3 v3.0.6
)

retract v1.1.0 // tagged while go.mod still required sdk v1.0.0, which lacks the callback API: it does not build. Use v1.1.1 or later.
