// cmd/kernelctl/dev.go

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// runDev starts the ready-made kernel and the project's features process, and
// stops both when either ends or when the user presses Ctrl-C.
func runDev(args []string, out io.Writer) error {
	var kernelBin, addr, adminAddr string
	var noWatch bool
	pos, err := parseFlags(args, map[string]*string{"kernel": &kernelBin, "addr": &addr, "admin-addr": &adminAddr}, map[string]*bool{"no-watch": &noWatch})
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return errors.New("usage: kernelctl dev [--kernel <path>] [--addr :8080] [--admin-addr 127.0.0.1:9090] [--no-watch]")
	}
	if _, err := os.Stat("cmd/features/main.go"); err != nil {
		return errors.New("cmd/features/main.go not found: run this in a project made with `kernelctl new project`")
	}
	if kernelBin == "" {
		if kernelBin, err = exec.LookPath("kernel"); err != nil {
			return errors.New("the ready-made kernel is not installed: go install github.com/gopcorn/kernel/cmd/kernel@latest (or use --kernel <path>)")
		}
	}
	env, err := devEnv(os.Environ(), "kernel.env")
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "kdev") // short: a Unix socket path holds about 100 bytes
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	kSock, fSock := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")
	if env, err = devTokens(env, dir); err != nil {
		return err
	}

	gen := 0
	buildFeatures := func() (string, error) {
		gen++
		bin := filepath.Join(dir, fmt.Sprintf("features-%d", gen))
		build := exec.Command("go", "build", "-o", bin, "./cmd/features") // #nosec G204 -- the developer who runs kernelctl chooses what is built and run
		build.Stdout, build.Stderr = os.Stdout, os.Stderr
		if err := build.Run(); err != nil {
			return "", fmt.Errorf("build ./cmd/features: %w", err)
		}
		return bin, nil
	}
	bin, err := buildFeatures()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	kargs := []string{"-socket", kSock}
	if addr != "" {
		kargs = append(kargs, "-addr", addr)
	}
	if adminAddr != "" { // the admin API and /metrics leave the main address
		kargs = append(kargs, "-admin-addr", adminAddr)
	}
	kernelCmd := exec.Command(kernelBin, kargs...) // #nosec G204 -- the developer who runs kernelctl chooses what is built and run
	kernelCmd.Env = env
	kernelCmd.Stdout, kernelCmd.Stderr = os.Stdout, os.Stderr
	featEnv := append(append([]string{}, env...), "KERNEL_SOCKET="+kSock, "FEATURES_SOCKET="+fSock)
	// startFeatures starts one features process. Its channel closes when it exits.
	startFeatures := func(bin string) (*exec.Cmd, chan struct{}, error) {
		c := exec.Command(bin)
		c.Env = featEnv
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			return nil, nil, err
		}
		done := make(chan struct{})
		go func() { _ = c.Wait(); close(done) }()
		return c, done, nil
	}
	stopFeatures := func(c *exec.Cmd, done chan struct{}) {
		if c == nil {
			return
		}
		_ = c.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = c.Process.Kill()
			<-done
		}
	}

	if err := kernelCmd.Start(); err != nil {
		return err
	}
	fmt.Fprintln(out, "kernel started; starting the features process")
	kernelDone := make(chan struct{})
	go func() { _ = kernelCmd.Wait(); close(kernelDone) }()
	// The features process waits for the kernel's socket by itself (WaitForReady).
	featuresCmd, featuresDone, err := startFeatures(bin)
	if err != nil {
		_ = kernelCmd.Process.Signal(syscall.SIGTERM)
		<-kernelDone
		return err
	}

	// Watch the sources. A change builds the features again and starts the new
	// process, which joins the running kernel: new features and ops appear
	// without a kernel restart.
	var changes <-chan struct{}
	if !noWatch {
		changes = watchSources(ctx, ".", 500*time.Millisecond)
		fmt.Fprintln(out, "watching for changes; the kernel stays up when your features change (--no-watch turns this off)")
	}

loop:
	for {
		select {
		case <-kernelDone:
			fmt.Fprintln(out, "the kernel stopped; stopping the features process")
			break loop
		case <-ctx.Done():
			fmt.Fprintln(out, "stopping")
			break loop
		case <-featuresDone:
			if noWatch {
				fmt.Fprintln(out, "the features process stopped; stopping the kernel")
				featuresCmd = nil
				break loop
			}
			fmt.Fprintln(out, "the features process stopped; waiting for a change")
			featuresCmd, featuresDone = nil, nil
		case <-changes:
			nb, err := buildFeatures()
			if err != nil {
				fmt.Fprintln(out, err, "- the running features stay as they are")
				continue
			}
			fmt.Fprintln(out, "change found; restarting the features process")
			stopFeatures(featuresCmd, featuresDone)
			if featuresCmd, featuresDone, err = startFeatures(nb); err != nil {
				fmt.Fprintln(out, "start features:", err)
				featuresCmd, featuresDone = nil, nil
			}
		}
	}
	// Stop the features process first, so the kernel does not see it vanish.
	stopFeatures(featuresCmd, featuresDone)
	_ = kernelCmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-kernelDone:
	case <-time.After(20 * time.Second): // the kernel drains for a few seconds first
		_ = kernelCmd.Process.Kill()
		<-kernelDone
	}
	return nil
}

// watchSources polls the Go sources under root and sends one value when they
// change. Changes that come close together make one value.
func watchSources(ctx context.Context, root string, every time.Duration) <-chan struct{} {
	out := make(chan struct{}, 1)
	last := sourceStamp(root) // before the goroutine starts, so no change is missed
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if cur := sourceStamp(root); cur != last {
					// Wait until the files stop changing, so an editor that
					// writes several files gives one build.
					for {
						select {
						case <-ctx.Done():
							return
						case <-time.After(every):
						}
						next := sourceStamp(root)
						if next == cur {
							break
						}
						cur = next
					}
					last = cur
					select {
					case out <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	return out
}

// sourceStamp is a fingerprint of the Go sources, YAML files (the features
// config is compiled in) and module files under root:
// names, sizes and modification times. Hidden folders, vendor and node_modules
// are skipped.
func sourceStamp(root string) string {
	h := fnv.New64a()
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(name); ext != ".go" && ext != ".yaml" && ext != ".yml" && name != "go.mod" && name != "go.sum" {
			return nil
		}
		if info, err := d.Info(); err == nil {
			fmt.Fprintf(h, "%s|%d|%d\n", path, info.Size(), info.ModTime().UnixNano())
		}
		return nil
	})
	return fmt.Sprintf("%x", h.Sum64())
}

// devEnv adds the lines of an env file to the environment. A variable that is
// already set wins. A missing file is not an error. KERNEL_ENV is
// development when neither the environment nor the file sets it, so the
// kernel keeps its in-memory log buffer for GET /admin/logs.
func devEnv(base []string, file string) ([]string, error) {
	have := map[string]bool{}
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			have[k] = true
		}
	}
	env := append([]string{}, base...)
	if f, err := os.Open(file); err == nil { // #nosec G304 -- the developer who runs kernelctl names this file
		defer f.Close()
		sc := bufio.NewScanner(f)
		for n := 1; sc.Scan(); n++ {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			k, v, ok := strings.Cut(line, "=")
			k = strings.TrimSpace(k)
			if !ok || k == "" {
				return nil, fmt.Errorf("%s line %d: expected NAME=value", file, n)
			}
			v = strings.TrimSpace(v)
			if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
				v = v[1 : len(v)-1]
			}
			if !have[k] {
				env = append(env, k+"="+v)
				have[k] = true
			}
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if !have["KERNEL_ENV"] { // added with kernelctl v1.6.0
		env = append(env, "KERNEL_ENV=development")
	}
	return env, nil
}

// devAdminToken is the admin token that kernelctl dev gives you when you set no
// KERNEL_ADMIN_TOKENS_FILE. It is for development only.
const devAdminToken = "change-me-please-0123"

// devTokens makes sure the kernel has admin tokens. When KERNEL_ADMIN_TOKENS_FILE
// is not set, it writes a tokens file with one token that holds every scope into
// dir (which kernelctl dev removes on exit), so the admin API works at once.
func devTokens(env []string, dir string) ([]string, error) {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "KERNEL_ADMIN_TOKENS_FILE="); ok && v != "" {
			return env, nil
		}
	}
	path := filepath.Join(dir, "admin-tokens.json")
	data := fmt.Sprintf(`[{"name":"dev","token":%q,"scopes":["*"]}]`, devAdminToken)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		return nil, err
	}
	return append(env, "KERNEL_ADMIN_TOKENS_FILE="+path), nil
}
