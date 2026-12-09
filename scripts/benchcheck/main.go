// Command benchcheck reads the output of `go test -bench` and checks it against a
// budget file and, when given, against the output of the same benchmarks on
// another commit.
//
//	benchcheck -new new.txt -budget bench/budget.txt [-base base.txt] [-max 10]
//
// The budget file has one line for each benchmark:
//
//	BenchmarkFeaturesProcess/run  16000ns  120allocs
//
// A benchmark fails when it is above its budget, or when it is more than -max
// percent slower than the base, or has more than -max percent more allocations.
// Each benchmark is the median of its runs (use `go test -count 5`).
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type stat struct{ ns, allocs []float64 }

var line = regexp.MustCompile(`^(Benchmark\S+?)(?:-\d+)?\s+\d+\s+([\d.]+) ns/op(?:\s+[\d.]+ B/op)?(?:\s+([\d.]+) allocs/op)?`)

func parse(path string) (map[string]*stat, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]*stat{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		m := line.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		s := out[m[1]]
		if s == nil {
			s = &stat{}
			out[m[1]] = s
		}
		ns, _ := strconv.ParseFloat(m[2], 64)
		s.ns = append(s.ns, ns)
		if m[3] != "" {
			a, _ := strconv.ParseFloat(m[3], 64)
			s.allocs = append(s.allocs, a)
		}
	}
	return out, sc.Err()
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	return c[len(c)/2]
}

type budget struct{ ns, allocs float64 }

func readBudget(path string) (map[string]budget, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]budget{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		fs := strings.Fields(t)
		if len(fs) != 3 || !strings.HasSuffix(fs[1], "ns") || !strings.HasSuffix(fs[2], "allocs") {
			return nil, fmt.Errorf("budget line %q: want NAME 123ns 45allocs", t)
		}
		ns, err1 := strconv.ParseFloat(strings.TrimSuffix(fs[1], "ns"), 64)
		al, err2 := strconv.ParseFloat(strings.TrimSuffix(fs[2], "allocs"), 64)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("budget line %q: bad number", t)
		}
		out[fs[0]] = budget{ns, al}
	}
	return out, sc.Err()
}

func main() {
	newPath := flag.String("new", "", "benchmark output of this commit")
	basePath := flag.String("base", "", "benchmark output of the base commit")
	budgetPath := flag.String("budget", "", "the budget file")
	max := flag.Float64("max", 10, "the largest regression against the base, in percent")
	flag.Parse()
	if *newPath == "" {
		fmt.Fprintln(os.Stderr, "usage: benchcheck -new FILE [-budget FILE] [-base FILE] [-max PERCENT]")
		os.Exit(2)
	}
	cur, err := parse(*newPath)
	if err != nil || len(cur) == 0 {
		fmt.Fprintln(os.Stderr, "no benchmark results in", *newPath, err)
		os.Exit(2)
	}
	var base map[string]*stat
	if *basePath != "" {
		if base, err = parse(*basePath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	var bud map[string]budget
	if *budgetPath != "" {
		if bud, err = readBudget(*budgetPath); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	names := make([]string, 0, len(cur))
	for n := range cur {
		names = append(names, n)
	}
	sort.Strings(names)
	failed := false
	fmt.Printf("%-40s %12s %9s %12s %9s  %s\n", "benchmark", "ns/op", "allocs", "base ns/op", "vs base", "verdict")
	for _, n := range names {
		ns, al := median(cur[n].ns), median(cur[n].allocs)
		var why []string
		if b, ok := bud[n]; ok {
			if ns > b.ns {
				why = append(why, fmt.Sprintf("above budget %.0f ns", b.ns))
			}
			if al > b.allocs {
				why = append(why, fmt.Sprintf("above budget %.0f allocs", b.allocs))
			}
		}
		baseCol, vs := "-", "-"
		if bs, ok := base[n]; ok {
			bns, bal := median(bs.ns), median(bs.allocs)
			baseCol = fmt.Sprintf("%.0f", bns)
			if bns > 0 {
				pct := (ns - bns) / bns * 100
				vs = fmt.Sprintf("%+.1f%%", pct)
				if pct > *max {
					why = append(why, fmt.Sprintf("%.1f%% slower than the base", pct))
				}
			}
			if bal > 0 && (al-bal)/bal*100 > *max {
				why = append(why, fmt.Sprintf("%.0f%% more allocations than the base", (al-bal)/bal*100))
			}
		}
		verdict := "ok"
		if len(why) > 0 {
			verdict, failed = "FAIL: "+strings.Join(why, ", "), true
		}
		fmt.Printf("%-40s %12.0f %9.0f %12s %9s  %s\n", n, ns, al, baseCol, vs, verdict)
	}
	for n := range bud {
		if _, ok := cur[n]; !ok {
			fmt.Printf("%-40s the budget names a benchmark that did not run\n", n)
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}
