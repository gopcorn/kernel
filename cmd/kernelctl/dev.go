// cmd/kernelctl/dev.go

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// runDev starts the ready-made kernel and the project's features process, and
// stops both when either ends or when the user presses Ctrl-C.
func runDev(args []string, out io.Writer) error {
	var kernelBin, addr, adminAddr string
	pos, err := parseFlags(args, map[string]*string{"kernel": &kernelBin, "addr": &addr, "admin-addr": &adminAddr}, nil)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return errors.New("usage: kernelctl dev [--kernel <path>] [--addr :8080] [--admin-addr 127.0.0.1:9090]")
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
	kSock, fSock, bin := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock"), filepath.Join(dir, "features")

	build := exec.Command("go", "build", "-o", bin, "./cmd/features")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("build ./cmd/features: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	kargs := []string{"-socket", kSock}
	if addr != "" {
		kargs = append(kargs, "-addr", addr)
	}
	if adminAddr != "" { // the admin API, the dashboard and /metrics leave the main address
		kargs = append(kargs, "-admin-addr", adminAddr)
	}
	kernelCmd := exec.Command(kernelBin, kargs...)
	kernelCmd.Env = env
	featuresCmd := exec.Command(bin)
	featuresCmd.Env = append(append([]string{}, env...), "KERNEL_SOCKET="+kSock, "FEATURES_SOCKET="+fSock)
	for _, c := range []*exec.Cmd{kernelCmd, featuresCmd} {
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
	}

	if err := kernelCmd.Start(); err != nil {
		return err
	}
	fmt.Fprintln(out, "kernel started; starting the features process")
	// The features process waits for the kernel's socket by itself (WaitForReady).
	if err := featuresCmd.Start(); err != nil {
		_ = kernelCmd.Process.Signal(syscall.SIGTERM)
		_ = kernelCmd.Wait()
		return err
	}

	var wg sync.WaitGroup
	exited := make(chan string, 2)
	wait := func(name string, c *exec.Cmd) {
		defer wg.Done()
		_ = c.Wait()
		exited <- name
	}
	wg.Add(2)
	go wait("kernel", kernelCmd)
	go wait("features process", featuresCmd)

	var first string
	select {
	case first = <-exited:
		fmt.Fprintf(out, "the %s stopped; stopping the other one\n", first)
	case <-ctx.Done():
		fmt.Fprintln(out, "stopping")
	}
	// Stop the features process first, so the kernel does not see it vanish.
	for _, c := range []*exec.Cmd{featuresCmd, kernelCmd} {
		if c.Process != nil {
			_ = c.Process.Signal(syscall.SIGTERM)
		}
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second): // the kernel drains for a few seconds first
		_ = kernelCmd.Process.Kill()
		_ = featuresCmd.Process.Kill()
		<-done
	}
	return nil
}

// devEnv adds the lines of an env file to the environment. A variable that is
// already set wins. A missing file is not an error. In development the admin
// token has a default, so the admin page works at once.
func devEnv(base []string, file string) ([]string, error) {
	have := map[string]bool{}
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			have[k] = true
		}
	}
	env := append([]string{}, base...)
	if f, err := os.Open(file); err == nil {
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
	if !have["KERNEL_ADMIN_TOKEN"] {
		env = append(env, "KERNEL_ADMIN_TOKEN=change-me-please-0123")
	}
	return env, nil
}
