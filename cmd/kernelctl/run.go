// cmd/kernelctl/run.go

package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
)

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return errors.New("a command is needed")
	}
	switch args[0] {
	case "version", "-version", "--version":
		fmt.Fprintln(out, version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return nil
	case "new":
		return runNew(args[1:], out)
	case "features":
		return runFeatures(args[1:], out)
	case "auth":
		return runAuth(args[1:], out)
	case "config":
		return runConfig(args[1:], out)
	case "build":
		return runBuild(args[1:], out)
	case "policy":
		if len(args) != 2 || (args[1] != "show" && args[1] != "reload") {
			return errors.New("usage: kernelctl policy show|reload")
		}
		c, err := newAdminClient()
		if err != nil {
			return err
		}
		if args[1] == "show" {
			return c.policyShow(out)
		}
		return c.policyReload(out)
	case "workflows":
		return runWorkflows(args[1:], out)
	case "runners":
		if len(args) != 2 || args[1] != "list" {
			return errors.New("usage: kernelctl runners list")
		}
		c, err := newAdminClient()
		if err != nil {
			return err
		}
		return c.runners(out)
	case "dev":
		return runDev(args[1:], out)
	case "op":
		if len(args) != 3 || (args[1] != "on" && args[1] != "off") {
			return errors.New("usage: kernelctl op on|off <feature.operation>")
		}
		c, err := newAdminClient()
		if err != nil {
			return err
		}
		return c.setOp(out, args[2], args[1] == "on")
	case "ops":
		if len(args) > 2 {
			return errors.New("usage: kernelctl ops [feature]")
		}
		c, err := newAdminClient()
		if err != nil {
			return err
		}
		only := ""
		if len(args) == 2 {
			only = args[1]
		}
		return c.ops(out, only)
	}
	fmt.Fprint(out, usage)
	return fmt.Errorf("unknown command %q", args[0])
}

func runNew(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(`"new" needs "project" or "feature"`)
	}
	switch args[0] {
	case "project":
		opt := scaffoldOptions{}
		pos, err := parseFlags(args[1:], map[string]*string{"kernel-path": &opt.KernelPath}, map[string]*bool{"no-get": &opt.NoGet, "embedded": &opt.Embedded})
		if err != nil {
			return err
		}
		if len(pos) < 1 || len(pos) > 2 {
			return errors.New("usage: kernelctl new project <module-path> [dir]")
		}
		opt.Module = pos[0]
		opt.Dir = lastElem(pos[0])
		if len(pos) == 2 {
			opt.Dir = pos[1]
		}
		return scaffoldProject(opt, out)
	case "feature":
		if len(args) != 2 {
			return errors.New("usage: kernelctl new feature <name>")
		}
		return scaffoldFeature(".", args[1], out)
	case "workflow":
		if len(args) != 3 {
			return errors.New("usage: kernelctl new workflow <feature> <name>")
		}
		return scaffoldWorkflow(".", args[1], args[2], out)
	}
	return fmt.Errorf(`unknown "new %s": use "project", "feature" or "workflow"`, args[0])
}

func runWorkflows(args []string, out io.Writer) error {
	c, err := newAdminClient()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		return c.workflowsList(out)
	}
	switch args[0] {
	case "show":
		if len(args) != 2 {
			return errors.New("usage: kernelctl workflows show <id>")
		}
		return c.workflowShow(out, args[1])
	case "signal":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("usage: kernelctl workflows signal <id> <signal> [json-body]")
		}
		body := ""
		if len(args) == 4 {
			body = args[3]
		}
		return c.workflowSignal(out, args[1], args[2], body)
	case "terminate":
		if len(args) < 2 || len(args) > 3 {
			return errors.New("usage: kernelctl workflows terminate <id> [reason]")
		}
		reason := ""
		if len(args) == 3 {
			reason = args[2]
		}
		return c.workflowTerminate(out, args[1], reason)
	}
	return fmt.Errorf("unknown workflows command %q", args[0])
}

func runFeatures(args []string, out io.Writer) error {
	c, err := newAdminClient()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		return c.list(out)
	}
	switch args[0] {
	case "on", "off":
		if len(args) != 2 {
			return fmt.Errorf("usage: kernelctl features %s <name>", args[0])
		}
		return c.setEnabled(out, args[1], args[0] == "on")
	case "percent":
		if len(args) != 3 {
			return errors.New("usage: kernelctl features percent <name> <0-100>")
		}
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 0 || n > 100 {
			return errors.New("percent must be a whole number from 0 to 100")
		}
		return c.setPercent(out, args[1], n)
	case "tenant":
		if len(args) != 4 {
			return errors.New("usage: kernelctl features tenant <name> <tenant> on|off|clear")
		}
		return c.setTenant(out, args[1], args[2], args[3])
	}
	return fmt.Errorf("unknown features command %q", args[0])
}

// parseFlags pulls "--name value" and "--flag" arguments out of args wherever
// they appear, and returns the rest in order.
func parseFlags(args []string, strs map[string]*string, bools map[string]*bool) ([]string, error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 2 && a[:2] == "--" {
			name := a[2:]
			if p, ok := strs[name]; ok {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("--%s needs a value", name)
				}
				*p = args[i+1]
				i++
				continue
			}
			if p, ok := bools[name]; ok {
				*p = true
				continue
			}
			return nil, fmt.Errorf("unknown flag %s", a)
		}
		pos = append(pos, a)
	}
	return pos, nil
}

func lastElem(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[i+1:]
		}
	}
	return path
}
