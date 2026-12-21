// svst-cli runs scenario files without the GUI and writes JUnit / HTML reports.
//
//	svst-cli run [flags] FILE|DIR...    run scenarios (exit 1 if any fails)
//	svst-cli check FILE|DIR...          parse and validate only
//	svst-cli actions                    list the step actions
//	svst-cli provision [flags]          fetch and check an emulated phone's provisioning files
//
// By default it uses a private copy of the app's config folder, so runs never change
// your settings. With --lab, or when there is no config yet, it starts from the lab
// presets (lab/README.md) with their passwords in memory.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/app"
	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/profiling"
	"github.com/EllisGL/super-voip-sip-tester/internal/scenario"
	"github.com/EllisGL/super-voip-sip-tester/internal/siplog"
)

// Exit codes.
const (
	exitOK     = 0
	exitFailed = 1 // a scenario failed
	exitUsage  = 2 // bad arguments, unreadable or invalid scenario files, config errors
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	fmt.Fprint(w, `svst-cli: run Super VoIP SIP Tester scenarios without the GUI

Usage:
  svst-cli run [flags] FILE|DIR...   run scenarios; exit 1 if any fails
  svst-cli check FILE|DIR...         validate scenario files
  svst-cli actions                   list step actions
  svst-cli provision [flags]         fetch and check a phone model's provisioning files
  svst-cli version

Run "svst-cli run -h" for the run flags.
`)
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "check":
		return cmdCheck(args[1:], stdout, stderr)
	case "provision":
		return cmdProvision(args[1:], stdout, stderr)
	case "actions":
		for _, a := range scenario.Actions() {
			fmt.Fprintln(stdout, a)
		}
		return exitOK
	case "version", "--version":
		fmt.Fprintln(stdout, "svst-cli", version)
		return exitOK
	case "help", "-h", "--help":
		usage(stdout)
		return exitOK
	}
	fmt.Fprintf(stderr, "svst-cli: unknown command %q\n\n", args[0])
	usage(stderr)
	return exitUsage
}

func cmdCheck(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "svst-cli check: give scenario files or folders")
		return exitUsage
	}
	scs, err := scenario.Load(args...)
	for _, s := range scs {
		fmt.Fprintf(stdout, "ok  %s:%d  %s (%d phones, %d steps)\n", s.File, s.Line, s.Name, len(s.Phones), len(s.Steps))
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	return exitOK
}

type runOpts struct {
	configDir, workspace       string
	lab                        bool
	junit, html, artifacts     string
	filter                     string
	verbose, debug, sipOnFails bool
	title                      string
	timeout                    time.Duration
}

func cmdRun(args []string, stdout, stderr io.Writer) int {
	var o runOpts
	fl := flag.NewFlagSet("run", flag.ContinueOnError)
	fl.SetOutput(stderr)
	fl.StringVar(&o.configDir, "config", "", "config folder to copy (default: the app's own)")
	fl.BoolVar(&o.lab, "lab", false, "ignore any config and use the lab presets")
	fl.StringVar(&o.workspace, "workspace", "", "workspace whose phones scenarios may name (default: the active one)")
	fl.StringVar(&o.junit, "junit", "", "write a JUnit XML report to this file")
	fl.StringVar(&o.html, "html", "", "write an HTML report to this file")
	fl.StringVar(&o.artifacts, "artifacts", "", "write each scenario's SIP messages (.pcap and .txt) to this folder")
	fl.StringVar(&o.filter, "run", "", "only scenarios whose name matches this regular expression")
	fl.StringVar(&o.title, "title", "", "report title")
	fl.DurationVar(&o.timeout, "timeout", 0, "override every scenario's timeout")
	fl.BoolVar(&o.verbose, "v", false, "print every step as it runs")
	fl.BoolVar(&o.debug, "debug", false, "log SIP/media details to stderr")
	fl.BoolVar(&o.sipOnFails, "sip", true, "include the SIP messages of failed scenarios in the reports")
	fl.Usage = func() {
		fmt.Fprintln(stderr, "Usage: svst-cli run [flags] FILE|DIR...")
		fl.PrintDefaults()
	}
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fl.NArg() == 0 {
		fmt.Fprintln(stderr, "svst-cli run: give scenario files or folders (e.g. scenarios/)")
		return exitUsage
	}
	scs, err := scenario.Load(fl.Args()...)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if o.filter != "" {
		re, err := regexp.Compile(o.filter)
		if err != nil {
			fmt.Fprintf(stderr, "svst-cli run: -run: %v\n", err)
			return exitUsage
		}
		var keep []*scenario.Scenario
		for _, s := range scs {
			if re.MatchString(s.Name) {
				keep = append(keep, s)
			}
		}
		scs = keep
	}
	if len(scs) == 0 {
		fmt.Fprintln(stderr, "svst-cli run: no scenarios to run")
		return exitUsage
	}

	level := slog.LevelError
	if o.debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	if addr, err := profiling.Start(); err != nil {
		fmt.Fprintf(stderr, "svst-cli: %v\n", err)
	} else if addr != "" {
		fmt.Fprintf(stderr, "pprof: http://%s/debug/pprof/\n", addr)
	}

	store, cleanup, err := openStore(o, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "svst-cli: %v\n", err)
		return exitUsage
	}
	defer cleanup()
	m := app.NewManager(store, nil, logger)
	defer m.Shutdown()
	host := app.ScenarioHost{Manager: m, Exclusive: true}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if o.artifacts != "" {
		if err := os.MkdirAll(o.artifacts, 0o755); err != nil {
			fmt.Fprintf(stderr, "svst-cli: %v\n", err)
			return exitUsage
		}
	}
	var results []*scenario.Result
	for i, sc := range scs {
		if ctx.Err() != nil {
			break
		}
		if o.timeout > 0 {
			sc.Timeout = o.timeout
		}
		fmt.Fprintf(stdout, "=== %s (%d/%d)\n", sc.Name, i+1, len(scs))
		printed := 0
		opt := scenario.Options{}
		if o.verbose {
			opt.OnUpdate = func(r *scenario.Result) {
				for ; printed < len(r.Log); printed++ {
					fmt.Fprintln(stdout, "    "+r.Log[printed])
				}
			}
		}
		r := scenario.Run(ctx, host, sc, opt)
		results = append(results, r)
		for ; o.verbose && printed < len(r.Log); printed++ {
			fmt.Fprintln(stdout, "    "+r.Log[printed])
		}
		label := map[scenario.Status]string{scenario.Pass: "PASS", scenario.Fail: "FAIL", scenario.Error: "ERROR"}[r.Status]
		fmt.Fprintf(stdout, "--- %s  %s (%.1fs)\n", label, sc.Name, float64(r.MS)/1000)
		if r.Status != scenario.Pass {
			fmt.Fprintf(stdout, "    %s\n", r.Error)
		}
		if err := attachSIP(r, o, i+1); err != nil {
			fmt.Fprintf(stderr, "svst-cli: SIP log: %v\n", err)
		}
	}
	sum := scenario.Summarize(results)
	fmt.Fprintf(stdout, "\n%d passed, %d failed, %d errors (%.1fs)\n", sum.Passed, sum.Failed, sum.Errors, float64(sum.MS)/1000)
	if ctx.Err() != nil {
		fmt.Fprintln(stdout, "interrupted")
	}
	code := exitOK
	if !sum.OK() || len(results) < len(scs) {
		code = exitFailed
	}
	if o.junit != "" {
		if err := writeFile(o.junit, func(w io.Writer) error { return scenario.WriteJUnit(w, results) }); err != nil {
			fmt.Fprintf(stderr, "svst-cli: junit: %v\n", err)
			code = exitUsage
		}
	}
	if o.html != "" {
		if err := writeFile(o.html, func(w io.Writer) error { return scenario.WriteHTML(w, o.title, results) }); err != nil {
			fmt.Fprintf(stderr, "svst-cli: html: %v\n", err)
			code = exitUsage
		}
	}
	return code
}

// openStore gives the run a private config: a copy of the app's (or --config) folder,
// or the lab presets. Passwords still come from the keychain / insecure file of the
// original folder; the lab presets keep theirs in memory.
func openStore(o runOpts, stderr io.Writer) (*config.Store, func(), error) {
	tmp, err := os.MkdirTemp("", "svst-cli-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	src := o.configDir
	if src == "" && !o.lab {
		if d, err := config.DefaultDir(); err == nil {
			src = d
		}
	}
	var secrets config.Secrets = config.NewMemorySecrets()
	fromConfig := false
	if !o.lab && src != "" {
		if _, err := os.Stat(filepath.Join(src, "config.toml")); err == nil {
			if err := copyConfig(src, tmp); err != nil {
				cleanup()
				return nil, nil, fmt.Errorf("copy %s: %w", src, err)
			}
			if secrets, err = config.OpenSecrets(src); err != nil {
				cleanup()
				return nil, nil, err
			}
			fromConfig = true
		} else if o.configDir != "" {
			cleanup()
			return nil, nil, fmt.Errorf("%s has no config.toml", o.configDir)
		}
	}
	store, err := config.Open(tmp, secrets)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if fromConfig {
		fmt.Fprintf(stderr, "svst-cli: using a copy of %s\n", src)
	} else {
		fmt.Fprintln(stderr, "svst-cli: using the lab presets")
	}
	if o.workspace != "" {
		if _, err := store.LoadWorkspace(o.workspace); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("workspace %q: %w", o.workspace, err)
		}
	}
	return store, cleanup, nil
}

// copyConfig copies config.toml and the workspaces (never the password file).
func copyConfig(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if rel == "." || rel == "workspaces" {
				return os.MkdirAll(filepath.Join(dst, rel), 0o700)
			}
			return filepath.SkipDir
		}
		if rel != "config.toml" && !(filepath.Dir(rel) == "workspaces" && strings.HasSuffix(rel, ".toml")) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o600)
	})
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// attachSIP writes the run's SIP messages to the artifacts folder and puts the text
// log of failed runs into the reports.
func attachSIP(r *scenario.Result, o runOpts, n int) error {
	if len(r.SIP) == 0 {
		return nil
	}
	if r.Status != scenario.Pass && o.sipOnFails {
		var b strings.Builder
		if err := siplog.WriteText(&b, r.SIP); err != nil {
			return err
		}
		r.SIPLog = b.String()
	}
	if o.artifacts == "" {
		return nil
	}
	base := filepath.Join(o.artifacts, fmt.Sprintf("%02d-%s", n, strings.Trim(unsafeName.ReplaceAllString(r.Name, "-"), "-")))
	for _, f := range []string{"pcap", "txt"} {
		if err := writeFile(base+"."+f, func(w io.Writer) error { return app.WriteScenarioSIP(w, r, f) }); err != nil {
			return err
		}
	}
	r.Artifact = base + ".pcap"
	return nil
}

func writeFile(path string, write func(io.Writer) error) error {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := write(f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
