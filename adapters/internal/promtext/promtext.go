// Package promtext writes Prometheus text-format lines. The adapters use it so
// that they need no metrics library; adapters/prometheus has the library.
package promtext

import (
	"fmt"
	"io"
	"strings"
)

// Family writes the HELP and TYPE lines of one metric.
func Family(w io.Writer, name, typ, help string) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

// Sample writes one line. labels is name, value, name, value...
func Sample(w io.Writer, name string, v float64, labels ...string) {
	var b strings.Builder
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "%s=%q", labels[i], escape(labels[i+1]))
		}
		b.WriteByte('}')
	}
	fmt.Fprintf(w, "%s %g\n", b.String(), v)
}

func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`).Replace(s)
}
