// Package config loads the kernel's settings from layered YAML sources.
//
// Layers, lowest first: the built-in defaults of each battery, a file compiled
// into the binary, an external file, environment variables and flags. This
// package merges the two file layers and the FEATURE_* environment layer into
// one document. A battery asks for its own section by name and decodes it
// strictly, so this package knows nothing about logging, metrics or runners.
//
// A secret is never written in a file. A key such as password_env or
// password_file names where the secret comes from; see sdk.SecretString.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/gopcorn/kernel/sdk"
)

// Source is one layer: a name for messages and the YAML text.
type Source struct {
	Name string
	Data []byte
}

// Embedded makes a Source from bytes compiled into the binary (go:embed).
func Embedded(name string, data []byte) Source { return Source{Name: "embedded " + name, Data: data} }

// File reads a Source from a file.
func File(path string) (Source, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
	if err != nil {
		return Source{}, err
	}
	return Source{Name: path, Data: b}, nil
}

// Config is the merged document.
type Config struct {
	root    *yaml.Node        // a mapping; never nil
	origin  map[string]string // dotted path of a leaf -> name of the source that set it
	sources []string
}

// Load merges sources in order: a later source wins, key by key. Mappings are
// merged; a scalar or a list in a later source replaces the earlier one. An
// empty source is fine.
func Load(sources ...Source) (*Config, error) {
	c := &Config{root: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, origin: map[string]string{}}
	for _, s := range sources {
		c.sources = append(c.sources, s.Name)
		if len(bytes.TrimSpace(s.Data)) == 0 {
			continue
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(s.Data, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", s.Name, err)
		}
		if len(doc.Content) == 0 {
			continue
		}
		top := doc.Content[0]
		if top.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("%s: line %d: the file must be a mapping of sections", s.Name, top.Line)
		}
		if err := merge(c.root, top, "", s.Name, c.origin); err != nil {
			return nil, fmt.Errorf("%s: %w", s.Name, err)
		}
	}
	return c, nil
}

func merge(dst, src *yaml.Node, path, name string, origin map[string]string) error {
	for i := 0; i+1 < len(src.Content); i += 2 {
		k, v := src.Content[i], src.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			return fmt.Errorf("line %d: keys must be plain words", k.Line)
		}
		p := k.Value
		if path != "" {
			p = path + "." + k.Value
		}
		if existing := find(dst, k.Value); existing != nil {
			if existing.Kind == yaml.MappingNode && v.Kind == yaml.MappingNode {
				if err := merge(existing, v, p, name, origin); err != nil {
					return err
				}
				continue
			}
			*existing = *v
			markOrigin(v, p, name, origin)
			continue
		}
		dst.Content = append(dst.Content, k, v)
		markOrigin(v, p, name, origin)
	}
	return nil
}

func markOrigin(n *yaml.Node, path, name string, origin map[string]string) {
	if n.Kind != yaml.MappingNode {
		origin[path] = name
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		markOrigin(n.Content[i+1], path+"."+n.Content[i].Value, name, origin)
	}
}

func find(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func lookup(root *yaml.Node, path string) *yaml.Node {
	n := root
	for _, part := range strings.Split(path, ".") {
		if n == nil || n.Kind != yaml.MappingNode {
			return nil
		}
		n = find(n, part)
	}
	return n
}

// Has reports whether the section or key at a dotted path is set.
func (c *Config) Has(path string) bool { return c != nil && lookup(c.root, path) != nil }

// Sections returns the names of the top-level sections, sorted.
func (c *Config) Sections() []string {
	var out []string
	if c == nil {
		return out
	}
	for i := 0; i+1 < len(c.root.Content); i += 2 {
		out = append(out, c.root.Content[i].Value)
	}
	sort.Strings(out)
	return out
}

// Unknown returns the top-level sections that are not in known. The binary
// uses it to stop on a misspelt section.
func (c *Config) Unknown(known ...string) []string {
	ok := map[string]bool{}
	for _, k := range known {
		ok[k] = true
	}
	var out []string
	for _, s := range c.Sections() {
		if !ok[s] {
			out = append(out, s)
		}
	}
	return out
}

// Section decodes the section at a dotted path (for example "log") into into,
// a pointer to a struct. Decoding is strict: an unknown key is an error that
// names the line. A missing section leaves into as it was, so the caller sets
// defaults first. Keys ending _env and _file turn into secret references (see
// sdk.SecretString). If into has Validate() error, it is called last.
func (c *Config) Section(path string, into any) error {
	if c != nil {
		if n := lookup(c.root, path); n != nil {
			if err := decode(rewrite(n, reflect.TypeOf(into)), into); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
	}
	if v, ok := into.(sdk.Validator); ok {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// Feature returns a function that decodes the section features.<name>. It is
// what sdk.Host.Config uses, and what client.Config.FeatureConfig takes.
func (c *Config) Feature(name string) func(into any) error {
	return func(into any) error { return c.Section("features."+name, into) }
}

func decode(n *yaml.Node, into any) error {
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(into); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// rewrite returns a copy of n in which a key X_env: NAME becomes X: {env: NAME}
// and X_file: PATH becomes X: {file: PATH}, but only where the struct t has a
// field X and no field of its own called X_env or X_file. So a field such as
// ca_file keeps its meaning, and only a field that is meant to be a secret
// (sdk.SecretString) is filled from the environment or a file.
func rewrite(n *yaml.Node, t reflect.Type) *yaml.Node {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		if n.Kind != yaml.MappingNode {
			return n
		}
		fields := yamlFields(t)
		out := *n
		out.Content = nil
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := *n.Content[i], n.Content[i+1]
			if ft, ok := fields[k.Value]; ok {
				v = rewrite(v, ft)
			} else {
				for _, suffix := range []string{"env", "file"} {
					base, cut := strings.CutSuffix(k.Value, "_"+suffix)
					if _, has := fields[base]; cut && has && v.Kind == yaml.ScalarNode {
						v = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
							{Kind: yaml.ScalarNode, Tag: "!!str", Value: suffix}, v}}
						k.Value = base
						break
					}
				}
			}
			out.Content = append(out.Content, &k, v)
		}
		return &out
	case reflect.Map:
		if n.Kind != yaml.MappingNode {
			return n
		}
		out := *n
		out.Content = nil
		for i := 0; i+1 < len(n.Content); i += 2 {
			out.Content = append(out.Content, n.Content[i], rewrite(n.Content[i+1], t.Elem()))
		}
		return &out
	case reflect.Slice:
		if n.Kind != yaml.SequenceNode {
			return n
		}
		out := *n
		out.Content = nil
		for _, c := range n.Content {
			out.Content = append(out.Content, rewrite(c, t.Elem()))
		}
		return &out
	}
	return n
}

// yamlFields maps the YAML key of each exported field of a struct to its type.
func yamlFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		out[name] = f.Type
	}
	return out
}

// Hash is a short fingerprint of the merged document, for -version and
// metrics, so that an operator can tell which config a binary runs.
func (c *Config) Hash() string {
	b, _ := yaml.Marshal(c.root)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

// Sources names the layers that were loaded, lowest first.
func (c *Config) Sources() []string { return append([]string(nil), c.sources...) }

var secretKey = regexp.MustCompile(`(?i)(^|[_-])(secret|password|passwd|token|api_?key|private_?key|credentials?)$`)

// RefuseLiterals returns an error that lists every key that holds a secret as a
// literal value. A key counts when its name ends in secret, password, token,
// api_key, private_key or credential. The keys of the settings section named
// in secretSettings (environment variable names such as DATABASE_URL) count
// too. Keys that end _env or _file are the allowed form.
func (c *Config) RefuseLiterals(secretSettings ...string) error {
	secrets := map[string]bool{}
	for _, s := range secretSettings {
		secrets[s] = true
	}
	var bad []string
	var walk func(n *yaml.Node, path string, inSettings bool)
	walk = func(n *yaml.Node, path string, inSettings bool) {
		if n.Kind != yaml.MappingNode {
			return
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			p := k.Value
			if path != "" {
				p = path + "." + k.Value
			}
			if v.Kind == yaml.ScalarNode && v.Value != "" {
				if (inSettings && secrets[k.Value]) || (!inSettings && secretKey.MatchString(k.Value)) {
					bad = append(bad, fmt.Sprintf("%s (%s)", p, c.origin[p]))
				}
			}
			walk(v, p, inSettings || (path == "" && k.Value == "settings"))
		}
	}
	walk(c.root, "", false)
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("a config file must not hold secrets as literal values; use the _env or _file form of the key instead: %s", strings.Join(bad, ", "))
	}
	return nil
}

// Leaf is one value of the merged document.
type Leaf struct {
	Path, Value, Source string
}

// Leaves returns every value, sorted by path. A value whose key looks like a
// secret, and the settings in secretSettings, are shown as ***.
func (c *Config) Leaves(secretSettings ...string) []Leaf {
	secrets := map[string]bool{}
	for _, s := range secretSettings {
		secrets[s] = true
	}
	var out []Leaf
	var walk func(n *yaml.Node, path string)
	walk = func(n *yaml.Node, path string) {
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				p := n.Content[i].Value
				if path != "" {
					p = path + "." + p
				}
				walk(n.Content[i+1], p)
			}
		default:
			val := n.Value
			if n.Kind != yaml.ScalarNode {
				b, _ := yaml.Marshal(n)
				val = strings.TrimSpace(strings.ReplaceAll(string(b), "\n", " "))
			}
			last := path[strings.LastIndex(path, ".")+1:]
			if strings.HasPrefix(path, "settings.") && secrets[last] || secretKey.MatchString(last) {
				val = "***"
			}
			out = append(out, Leaf{path, val, c.origin[path]})
		}
	}
	if c != nil {
		walk(c.root, "")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// Print writes every leaf as "path = value", with the layer that set it.
func (c *Config) Print(w io.Writer, secretSettings ...string) {
	for _, l := range c.Leaves(secretSettings...) {
		fmt.Fprintf(w, "%s = %s\t# %s\n", l.Path, l.Value, l.Source)
	}
}

// KernelSections are the top-level sections the kernel binary understands.
var KernelSections = []string{"sealed", "settings", "log", "metrics", "runners", "temporal", "features"}

// SecretSettings are the settings of the kernel binary that hold a secret. In a
// file they may only appear as NAME_FILE.
var SecretSettings = []string{
	"DATABASE_URL", "MARIADB_DSN", "MONGODB_URI", "REDIS_URL", "VALKEY_URL",
	"RABBITMQ_URL", "NATS_URL", "STREAMS_URL",
	"KERNEL_JWT_SECRET", "KERNEL_USER_TOKEN", "KERNEL_MARIADB_SECRET",
}

// CheckKernel runs the structural checks of the kernel binary: no unknown
// section, no secret written as a literal. The kernel binary and kernelctl both
// call it, so a file that passes kernelctl will not be refused for these reasons.
func (c *Config) CheckKernel() error {
	if bad := c.Unknown(KernelSections...); len(bad) > 0 {
		return fmt.Errorf("unknown section %s (known: %s)", strings.Join(bad, ", "), strings.Join(KernelSections, ", "))
	}
	return c.RefuseLiterals(SecretSettings...)
}

// FromEnv builds a Source from the FEATURE_ variables of an environment (the
// os.Environ form). FEATURE_PAYMENTS__TIMEOUT=5s sets features.payments.timeout;
// a double underscore separates the levels of nesting. Names are lower-cased.
func FromEnv(environ []string) Source {
	root := map[string]any{}
	for _, kv := range environ {
		name, val, ok := strings.Cut(kv, "=")
		rest, isFeature := strings.CutPrefix(name, "FEATURE_")
		if !ok || !isFeature || rest == "" {
			continue
		}
		parts := strings.Split(strings.ToLower(rest), "__")
		if parts[0] == "" {
			continue
		}
		cur := map[string]any(root)
		path := append([]string{"features"}, parts...)
		for i, p := range path {
			if i == len(path)-1 {
				cur[p] = scalar(val)
				break
			}
			next, ok := cur[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				cur[p] = next
			}
			cur = next
		}
	}
	if len(root) == 0 {
		return Source{Name: "environment"}
	}
	b, _ := yaml.Marshal(root)
	return Source{Name: "environment", Data: b}
}

// scalar keeps numbers and booleans typed and everything else a string.
func scalar(v string) any {
	var out any
	if err := yaml.Unmarshal([]byte(v), &out); err != nil {
		return v
	}
	switch out.(type) {
	case int, int64, float64, bool:
		return out
	}
	return v
}

// Strings returns the scalar entries of the mapping at path as strings, for
// example the settings section, whose keys are environment variable names. A
// nested mapping or a list is an error.
func (c *Config) Strings(path string) (map[string]string, error) {
	out := map[string]string{}
	if c == nil {
		return out, nil
	}
	n := lookup(c.root, path)
	if n == nil {
		return out, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: must be a mapping", path)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if v.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("%s.%s (line %d): must be a single value", path, k.Value, k.Line)
		}
		out[k.Value] = v.Value
	}
	return out, nil
}
