// cmd/kernelctl/config.go

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/gopcorn/kernel/kernel/config"
)

const configUsage = "usage: kernelctl config check|print <file>   |   kernelctl config diff <a> <b>"

// loadForCtl loads a file with the checks the kernel binary runs at startup,
// plus the FEATURE_ variables of this environment unless noEnv is set.
func loadForCtl(path string, withEnv bool) (*config.Config, error) {
	src, err := config.File(path)
	if err != nil {
		return nil, err
	}
	sources := []config.Source{src}
	if withEnv {
		sources = append(sources, config.FromEnv(os.Environ()))
	}
	c, err := config.Load(sources...)
	if err != nil {
		return nil, err
	}
	if err := c.CheckKernel(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := c.Strings("settings"); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// runConfig handles "kernelctl config check|print|diff".
func runConfig(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(configUsage)
	}
	switch args[0] {
	case "check":
		if len(args) != 2 {
			return errors.New(configUsage)
		}
		c, err := loadForCtl(args[1], false)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s is valid (config %s)\n", args[1], c.Hash())
		fmt.Fprintln(out, "Checked: YAML, section names, no secret written as a value. Each section is decoded strictly by the kernel at startup; kernelctl build runs that check on the binary it builds.")
		return nil
	case "print":
		if len(args) != 2 {
			return errors.New(configUsage)
		}
		c, err := loadForCtl(args[1], true)
		if err != nil {
			return err
		}
		c.Print(out, config.SecretSettings...)
		return nil
	case "diff":
		if len(args) != 3 {
			return errors.New(configUsage)
		}
		a, err := loadForCtl(args[1], false)
		if err != nil {
			return err
		}
		b, err := loadForCtl(args[2], false)
		if err != nil {
			return err
		}
		return diffConfigs(out, a, b)
	}
	return errors.New(configUsage)
}

func diffConfigs(out io.Writer, a, b *config.Config) error {
	av, bv := map[string]string{}, map[string]string{}
	paths := map[string]bool{}
	for _, l := range a.Leaves(config.SecretSettings...) {
		av[l.Path], paths[l.Path] = l.Value, true
	}
	for _, l := range b.Leaves(config.SecretSettings...) {
		bv[l.Path], paths[l.Path] = l.Value, true
	}
	var keys []string
	for p := range paths {
		keys = append(keys, p)
	}
	sortStrings(keys)
	n := 0
	for _, p := range keys {
		x, inA := av[p]
		y, inB := bv[p]
		switch {
		case inA && !inB:
			fmt.Fprintf(out, "- %s = %s\n", p, x)
		case !inA && inB:
			fmt.Fprintf(out, "+ %s = %s\n", p, y)
		case x != y:
			fmt.Fprintf(out, "~ %s: %s -> %s\n", p, x, y)
		default:
			continue
		}
		n++
	}
	if n == 0 {
		fmt.Fprintln(out, "no differences")
	}
	return nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
