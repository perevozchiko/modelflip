// Command modelflip shows what breaks in an AI agent when you swap the
// model behind it, before your users find out.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/perevozchiko/modelflip/internal/compare"
	"github.com/perevozchiko/modelflip/internal/license"
	"github.com/perevozchiko/modelflip/internal/report"
	"github.com/perevozchiko/modelflip/internal/runner"
	"github.com/perevozchiko/modelflip/internal/suite"
)

// Set at build time.
var version = "dev"

const usage = `modelflip: see what breaks in your agent before you swap its model.

Usage:
  modelflip init [--demo] [dir]      write a starter modelflip.yaml
  modelflip validate [suite.yaml]    check a suite file
  modelflip run [suite.yaml] [flags] run both models and compare
  modelflip report RUN.json [flags]  rebuild reports from a saved run
  modelflip license activate KEY | status | deactivate
  modelflip version

Run flags:
  -o DIR                 where to save the run (default .modelflip/runs)
  --trials N             trials per task (overrides the suite)
  --concurrency N        parallel requests (overrides the suite)
  --candidate-model M    try another candidate model without editing the suite
  --baseline-from RUN    reuse baseline results from a saved run (Team)
  --only SIDE            run only baseline or candidate (with --baseline-from)
  --md FILE              write a Markdown summary (for a PR comment)
  --json FILE            write the full comparison as JSON
  --html FILE            write an HTML report (Team)
  --junit FILE           write JUnit XML for CI test views (Team)
  --fail-on LEVEL        exit 1 on "block" (default) or on "review" too
  --no-cache             call the models even for requests seen before
  -v                     list every task, including unchanged ones
  --no-color             plain output

Exit codes: 0 ok, 1 the gate says do not switch, 2 usage or run error.
`

func main() {
	os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr))
}

func realMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var err error
	code := 0
	switch args[0] {
	case "init":
		err = cmdInit(args[1:], stdout)
	case "validate":
		err = cmdValidate(args[1:], stdout)
	case "run":
		code, err = cmdRun(ctx, args[1:], stdout, stderr)
	case "report":
		code, err = cmdReport(ctx, args[1:], stdout)
	case "license":
		err = cmdLicense(ctx, args[1:], stdout)
	case "version", "--version", "-V":
		fmt.Fprintf(stdout, "modelflip %s\n", version)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "modelflip: %v\n", err)
		return 2
	}
	return code
}

func suiteArg(fs *flag.FlagSet) string {
	if fs.NArg() > 0 {
		return fs.Arg(0)
	}
	return "modelflip.yaml"
}

// parseInterleaved lets flags come before or after the positional argument.
func parseInterleaved(fs *flag.FlagSet, args []string) error {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	return fs.Parse(append([]string{"--"}, pos...))
}

func cmdValidate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	if err := parseInterleaved(fs, args); err != nil {
		return err
	}
	s, err := suite.Load(suiteArg(fs))
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: ok — %d task(s), %d tool(s), %d trial(s) each, %s → %s\n", suiteArg(fs), len(s.Tasks), len(s.Tools), s.Trials,
		s.Models["baseline"].Model, s.Models["candidate"].Model)
	return nil
}

type outputs struct {
	md, json, html, junit string
	failOn                string
	verbose, noColor      bool
}

func (o *outputs) register(fs *flag.FlagSet) {
	fs.StringVar(&o.md, "md", "", "")
	fs.StringVar(&o.json, "json", "", "")
	fs.StringVar(&o.html, "html", "", "")
	fs.StringVar(&o.junit, "junit", "", "")
	fs.StringVar(&o.failOn, "fail-on", "block", "")
	fs.BoolVar(&o.verbose, "v", false, "")
	fs.BoolVar(&o.noColor, "no-color", false, "")
}

func (o *outputs) team() bool { return o.html != "" || o.junit != "" }

func cmdRun(ctx context.Context, args []string, stdout, stderr io.Writer) (int, error) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o outputs
	o.register(fs)
	outDir := fs.String("o", filepath.Join(".modelflip", "runs"), "")
	trials := fs.Int("trials", 0, "")
	conc := fs.Int("concurrency", 0, "")
	candModel := fs.String("candidate-model", "", "")
	baseFrom := fs.String("baseline-from", "", "")
	only := fs.String("only", "", "")
	noCache := fs.Bool("no-cache", false, "")
	if err := parseInterleaved(fs, args); err != nil {
		return 2, err
	}
	if o.failOn != "block" && o.failOn != "review" {
		return 2, errors.New("--fail-on must be block or review")
	}
	s, err := suite.Load(suiteArg(fs))
	if err != nil {
		return 2, err
	}
	if *trials > 0 {
		s.Trials = *trials
	}
	if *conc > 0 {
		s.Concurrency = *conc
	}
	if *candModel != "" {
		s.Models["candidate"].Model = *candModel
	}
	opt := runner.Options{Version: version}
	if !*noCache {
		opt.CacheDir = filepath.Join(".modelflip", "cache")
	}
	if *baseFrom != "" {
		prev, err := runner.LoadRun(*baseFrom)
		if err != nil {
			return 2, err
		}
		if prev.SuiteHash != runner.Hash(s) {
			return 2, fmt.Errorf("%s was made from a different version of the suite (tasks, tools or fixtures changed); run both sides again", *baseFrom)
		}
		if prev.Trials != s.Trials {
			return 2, fmt.Errorf("%s has %d trials per task, the suite now asks for %d", *baseFrom, prev.Trials, s.Trials)
		}
		opt.Reuse = prev
		if *only == "" {
			*only = "candidate"
		}
	}
	if *only != "" {
		if *only != "baseline" && *only != "candidate" {
			return 2, errors.New("--only must be baseline or candidate")
		}
		if opt.Reuse == nil {
			return 2, errors.New("--only needs --baseline-from")
		}
		opt.Only = []string{*only}
	}
	if (o.team() || opt.Reuse != nil) && !teamUnlocked(ctx, stderr) {
		return 2, errors.New("--html, --junit and --baseline-from need a Team licence; see https://github.com/perevozchiko/modelflip#team")
	}

	color := !o.noColor && isTerminal(stdout) && os.Getenv("NO_COLOR") == ""
	sides := 2
	if len(opt.Only) > 0 {
		sides = len(opt.Only)
	}
	total := sides * len(s.Tasks) * s.Trials
	fmt.Fprintf(stderr, "modelflip: %d task(s) × %d trial(s) × %d model(s) = %d agent runs\n", len(s.Tasks), s.Trials, sides, total)
	if isTerminal(stderr) {
		opt.Progress = func(done, total int) {
			fmt.Fprintf(stderr, "\r  %d/%d", done, total)
			if done == total {
				fmt.Fprint(stderr, "\r\x1b[K")
			}
		}
	}
	start := time.Now()
	run, err := runner.Execute(ctx, s, opt)
	if err != nil {
		return 2, err
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return 2, err
	}
	runPath := filepath.Join(*outDir, run.StartedAt.Format("20060102-150405")+".json")
	if err := run.Save(runPath); err != nil {
		return 2, err
	}
	_ = run.Save(filepath.Join(*outDir, "latest.json"))
	r := compare.Build(run, s.Gate)
	report.Text(stdout, r, color, o.verbose)
	fmt.Fprintf(stderr, "run saved to %s (%.1fs)\n", runPath, time.Since(start).Seconds())
	if err := writeOutputs(r, &o, stderr); err != nil {
		return 2, err
	}
	return exitCode(r, o.failOn), nil
}

func cmdReport(ctx context.Context, args []string, stdout io.Writer) (int, error) {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	var o outputs
	o.register(fs)
	suitePath := fs.String("suite", "", "")
	if err := parseInterleaved(fs, args); err != nil {
		return 2, err
	}
	if fs.NArg() == 0 {
		return 2, errors.New("usage: modelflip report RUN.json [--suite modelflip.yaml] [--html FILE] ...")
	}
	run, err := runner.LoadRun(fs.Arg(0))
	if err != nil {
		return 2, err
	}
	if run.Sides["baseline"] == nil || run.Sides["candidate"] == nil {
		return 2, errors.New("the run does not have both baseline and candidate results")
	}
	gate := suite.Gate{}
	if *suitePath != "" {
		s, err := suite.Load(*suitePath)
		if err != nil {
			return 2, err
		}
		gate = s.Gate
	} else {
		z := 0
		gate.MaxRegressed = &z
	}
	if o.team() && !teamUnlocked(ctx, os.Stderr) {
		return 2, errors.New("--html and --junit need a Team licence; see https://github.com/perevozchiko/modelflip#team")
	}
	r := compare.Build(run, gate)
	color := !o.noColor && isTerminal(stdout) && os.Getenv("NO_COLOR") == ""
	report.Text(stdout, r, color, o.verbose)
	if err := writeOutputs(r, &o, os.Stderr); err != nil {
		return 2, err
	}
	return exitCode(r, o.failOn), nil
}

func exitCode(r *compare.Report, failOn string) int {
	if r.Verdict == compare.Block || (failOn == "review" && r.Verdict == compare.Review) {
		return 1
	}
	return 0
}

func writeOutputs(r *compare.Report, o *outputs, log io.Writer) error {
	write := func(path string, fn func(io.Writer) error) error {
		if path == "" {
			return nil
		}
		if dir := filepath.Dir(path); dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		if err := fn(f); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		fmt.Fprintf(log, "wrote %s\n", path)
		return nil
	}
	if err := write(o.md, func(w io.Writer) error { report.Markdown(w, r); return nil }); err != nil {
		return err
	}
	if err := write(o.json, func(w io.Writer) error { return report.JSON(w, r) }); err != nil {
		return err
	}
	if err := write(o.html, func(w io.Writer) error { return report.HTML(w, r, version) }); err != nil {
		return err
	}
	return write(o.junit, func(w io.Writer) error { return report.JUnit(w, r) })
}

func teamUnlocked(ctx context.Context, log io.Writer) bool {
	if version == "dev" && license.ProductID == "" {
		fmt.Fprintln(log, "modelflip: development build, Team features unlocked")
		return true
	}
	st := license.Check(ctx)
	if !st.Valid {
		fmt.Fprintf(log, "modelflip: Team licence: %s\n", st.Reason)
	}
	return st.Valid
}

func cmdLicense(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: modelflip license activate KEY | status | deactivate")
	}
	switch args[0] {
	case "activate":
		if len(args) < 2 {
			return errors.New("usage: modelflip license activate KEY")
		}
		st, err := license.Activate(ctx, args[1])
		if err != nil {
			return err
		}
		if !st.Valid {
			return fmt.Errorf("licence not active: %s", st.Reason)
		}
		fmt.Fprintf(out, "Team licence active. Saved to %s\n", license.Path())
	case "status":
		st := license.Check(ctx)
		if st.Valid {
			fmt.Fprintf(out, "Team licence active (key …%s)\n", tail(st.Key, 6))
			if st.Reason != "" {
				fmt.Fprintln(out, st.Reason)
			}
		} else {
			fmt.Fprintf(out, "Free edition: %s\n", st.Reason)
		}
	case "deactivate":
		if err := license.Deactivate(); err != nil {
			return err
		}
		fmt.Fprintln(out, "licence key removed from this machine")
	default:
		return fmt.Errorf("unknown license command %q", args[0])
	}
	return nil
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func cmdInit(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	demo := fs.Bool("demo", false, "")
	if err := parseInterleaved(fs, args); err != nil {
		return err
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, "modelflip.yaml")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	content := starterSuite
	if *demo {
		content = demoSuite
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}
	gi := filepath.Join(dir, ".modelflip", ".gitignore")
	_ = os.MkdirAll(filepath.Dir(gi), 0o755)
	_ = os.WriteFile(gi, []byte("cache/\n"), 0o644)
	next := "edit the models and tasks, then run: modelflip run"
	if *demo {
		next = "run it now, offline and free: modelflip run"
		if dir != "." {
			next = "cd " + dir + " && modelflip run"
		}
	}
	fmt.Fprintf(out, "wrote %s\n%s\n", path, next)
	return nil
}

//go:embed templates/starter.yaml
var starterSuite string

//go:embed templates/demo.yaml
var demoSuite string
