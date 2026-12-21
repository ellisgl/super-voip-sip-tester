package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/EllisGL/super-voip-sip-tester/internal/app"
	"github.com/EllisGL/super-voip-sip-tester/internal/scenario"
	"github.com/EllisGL/super-voip-sip-tester/internal/siplog"
	"github.com/EllisGL/super-voip-sip-tester/scenarios"
)

// EventScenarioRun carries ScenarioRun after every step of a scenario run.
const EventScenarioRun = "scenario:run"

// ScenarioFile is an example (built in, read-only) or one of the user's files.
type ScenarioFile struct {
	Name    string `json:"name"`
	Builtin bool   `json:"builtin"`
	Text    string `json:"text"`
}

// ScenarioCheck is the result of parsing editor text.
type ScenarioCheck struct {
	Errors    []string          `json:"errors"`
	Scenarios []ScenarioSummary `json:"scenarios"`
}

type ScenarioSummary struct {
	Name   string `json:"name"`
	Line   int    `json:"line"`
	Phones int    `json:"phones"`
	Steps  int    `json:"steps"`
	Inline bool   `json:"inline"` // brings its own phones (added for the run)
}

// ScenarioRun is the state of the current or last run.
type ScenarioRun struct {
	Running bool              `json:"running"`
	Total   int               `json:"total"`
	Results []scenario.Result `json:"results"`
}

type scenarioRunner struct {
	mu     sync.Mutex // guards run, cancel and last (the run's goroutine vs. UI calls)
	run    ScenarioRun
	cancel context.CancelFunc
	last   []*scenario.Result // finished results, for reports
}

func (s *PhoneService) scenarioDir() string { return filepath.Join(s.dir, "scenarios") }

// ScenarioFiles lists the built-in examples and the user's scenario files.
func (s *PhoneService) ScenarioFiles() ([]ScenarioFile, error) {
	out := []ScenarioFile{}
	ex, _ := fs.Glob(scenarios.FS, "*.yaml")
	for _, n := range ex {
		b, err := scenarios.FS.ReadFile(n)
		if err != nil {
			return nil, err
		}
		out = append(out, ScenarioFile{Name: n, Builtin: true, Text: string(b)})
	}
	var mine []ScenarioFile
	for _, pat := range []string{"*.yaml", "*.yml"} {
		m, _ := filepath.Glob(filepath.Join(s.scenarioDir(), pat))
		for _, p := range m {
			b, err := os.ReadFile(p)
			if err != nil {
				return nil, err
			}
			mine = append(mine, ScenarioFile{Name: filepath.Base(p), Text: string(b)})
		}
	}
	sort.Slice(mine, func(i, j int) bool { return mine[i].Name < mine[j].Name })
	return append(out, mine...), nil
}

var scenarioName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]*\.ya?ml$`)

func cleanScenarioName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
		name += ".yaml"
	}
	if !scenarioName.MatchString(name) {
		return "", fmt.Errorf("file name %q: use letters, digits, space, . _ -", name)
	}
	return name, nil
}

// SaveScenarioFile writes a scenario file to the config folder's scenarios/ and
// returns the name used.
func (s *PhoneService) SaveScenarioFile(name, text string) (string, error) {
	name, err := cleanScenarioName(name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.scenarioDir(), 0o700); err != nil {
		return "", err
	}
	return name, os.WriteFile(filepath.Join(s.scenarioDir(), name), []byte(text), 0o600)
}

func (s *PhoneService) DeleteScenarioFile(name string) error {
	name, err := cleanScenarioName(name)
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(s.scenarioDir(), name))
}

// CheckScenarios parses editor text without running it.
func (s *PhoneService) CheckScenarios(text string) ScenarioCheck {
	scs, err := scenario.Parse([]byte(text), "")
	c := ScenarioCheck{Errors: []string{}, Scenarios: []ScenarioSummary{}}
	if err != nil {
		c.Errors = strings.Split(err.Error(), "\n")
	}
	for _, sc := range scs {
		inline := false
		for _, p := range sc.Phones {
			inline = inline || p.Slot != nil
		}
		c.Scenarios = append(c.Scenarios, ScenarioSummary{Name: sc.Name, Line: sc.Line, Phones: len(sc.Phones), Steps: len(sc.Steps), Inline: inline})
	}
	return c
}

// RunScenarios runs the named scenarios of the text (all when names is empty) one
// after another, in the background. Progress arrives as "scenario:run" events.
func (s *PhoneService) RunScenarios(text, file string, names []string) error {
	if err := s.ready(); err != nil {
		return err
	}
	scs, err := scenario.Parse([]byte(text), file)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		want := map[string]bool{}
		for _, n := range names {
			want[n] = true
		}
		var keep []*scenario.Scenario
		for _, sc := range scs {
			if want[sc.Name] {
				keep = append(keep, sc)
			}
		}
		scs = keep
	}
	if len(scs) == 0 {
		return errors.New("no scenario selected")
	}
	r := &s.scen
	r.mu.Lock()
	if r.run.Running {
		r.mu.Unlock()
		return errors.New("a scenario run is already in progress")
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.run = ScenarioRun{Running: true, Total: len(scs), Results: []scenario.Result{}}
	r.last = nil
	r.mu.Unlock()
	s.emitRun()

	go func() {
		defer cancel()
		host := app.ScenarioHost{Manager: s.m}
		for i, sc := range scs {
			if ctx.Err() != nil {
				break
			}
			res := scenario.Run(ctx, host, sc, scenario.Options{OnUpdate: func(u *scenario.Result) {
				r.mu.Lock()
				if i < len(r.run.Results) {
					r.run.Results[i] = *u
				} else {
					r.run.Results = append(r.run.Results, *u)
				}
				r.mu.Unlock()
				s.emitRun()
			}})
			if res.Status != scenario.Pass && len(res.SIP) > 0 {
				var b strings.Builder
				if err := siplog.WriteText(&b, res.SIP); err == nil {
					res.SIPLog = b.String()
				}
			}
			r.mu.Lock()
			if i < len(r.run.Results) {
				r.run.Results[i] = *res
			} else {
				r.run.Results = append(r.run.Results, *res)
			}
			r.last = append(r.last, res)
			r.mu.Unlock()
			s.emitRun()
		}
		r.mu.Lock()
		r.run.Running = false
		r.cancel = nil
		r.mu.Unlock()
		s.emitRun()
	}()
	return nil
}

// StopScenarios ends the running scenario (its phones are hung up and cleaned up).
func (s *PhoneService) StopScenarios() {
	s.scen.mu.Lock()
	if s.scen.cancel != nil {
		s.scen.cancel()
	}
	s.scen.mu.Unlock()
}

// ScenarioState returns the current or last run.
func (s *PhoneService) ScenarioState() ScenarioRun {
	s.scen.mu.Lock()
	defer s.scen.mu.Unlock()
	return cloneRun(s.scen.run)
}

func cloneRun(r ScenarioRun) ScenarioRun {
	c := r
	c.Results = make([]scenario.Result, len(r.Results))
	for i := range r.Results {
		c.Results[i] = *r.Results[i].Clone()
	}
	return c
}

func (s *PhoneService) emitRun() {
	if s.emit != nil {
		s.emit(EventScenarioRun, s.ScenarioState())
	}
}

// ExportScenarioReport saves the last run as "html" or "junit" (XML); "" = cancelled.
func (s *PhoneService) ExportScenarioReport(format string) (string, error) {
	s.scen.mu.Lock()
	res := append([]*scenario.Result(nil), s.scen.last...)
	s.scen.mu.Unlock()
	if len(res) == 0 {
		return "", errors.New("no finished scenarios to report")
	}
	var buf bytes.Buffer
	ext := "html"
	var err error
	switch format {
	case "html":
		err = scenario.WriteHTML(&buf, "", res)
	case "junit":
		ext = "xml"
		err = scenario.WriteJUnit(&buf, res)
	default:
		return "", fmt.Errorf("unknown report format %q", format)
	}
	if err != nil {
		return "", err
	}
	name := "svst-report-" + time.Now().Format("20060102-150405") + "." + ext
	d := application.Get().Dialog.SaveFile().SetFilename(name).CanCreateDirectories(true)
	if ext == "html" {
		d.AddFilter("HTML report (*.html)", "*.html")
	} else {
		d.AddFilter("JUnit XML (*.xml)", "*.xml")
	}
	path, err := d.PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	if !strings.HasSuffix(strings.ToLower(path), "."+ext) {
		path += "." + ext
	}
	return path, os.WriteFile(path, buf.Bytes(), 0o644)
}
