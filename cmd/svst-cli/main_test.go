package main

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cli(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := run(args, &out, &out)
	return code, out.String()
}

func TestCheck(t *testing.T) {
	if code, out := cli(t, "check", "../../scenarios"); code != exitOK || !strings.Contains(out, "Blind transfer") {
		t.Fatalf("check examples: %d\n%s", code, out)
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	os.WriteFile(bad, []byte("phones: {a: A}\nsteps:\n  - a.fly\n"), 0o644)
	if code, out := cli(t, "check", bad); code != exitUsage || !strings.Contains(out, `bad.yaml:3: unknown action "fly"`) {
		t.Fatalf("check bad: %d\n%s", code, out)
	}
	if code, _ := cli(t); code != exitUsage {
		t.Errorf("no args: %d", code)
	}
	if code, out := cli(t, "actions"); code != exitOK || !strings.Contains(out, "expect_audio") {
		t.Errorf("actions: %d %s", code, out)
	}
}

// A scenario whose phone cannot be set up fails without a lab, and still reports.
func TestRunSetupErrorReports(t *testing.T) {
	dir := t.TempDir()
	sc := filepath.Join(dir, "x.yaml")
	os.WriteFile(sc, []byte("name: no such profile\nphones:\n  a: { profile: nope, account: lab-1001 }\nsteps:\n  - wait: 0\n"), 0o644)
	junit := filepath.Join(dir, "out", "junit.xml")
	html := filepath.Join(dir, "out", "report.html")
	code, out := cli(t, "run", "--lab", "--junit", junit, "--html", html, sc)
	if code != exitFailed || !strings.Contains(out, `ERROR  no such profile`) || !strings.Contains(out, `no profile "nope"`) {
		t.Fatalf("run: %d\n%s", code, out)
	}
	b, err := os.ReadFile(junit)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Errors int `xml:"errors,attr"`
	}
	if err := xml.Unmarshal(b, &v); err != nil || v.Errors != 1 {
		t.Errorf("junit: %v %+v\n%s", err, v, b)
	}
	if h, _ := os.ReadFile(html); !strings.Contains(string(h), "no such profile") {
		t.Error("html report missing the scenario")
	}
	if code, _ := cli(t, "run", "--lab", "-run", "zzz", sc); code != exitUsage {
		t.Errorf("filter matching nothing: %d", code)
	}
}

func TestProvision(t *testing.T) {
	if code, out := cli(t, "provision", "-models"); code != exitOK || !strings.Contains(out, "yealink-t28p") {
		t.Fatalf("models: %d %s", code, out)
	}
	td := "../../internal/provision/testdata/ast/"
	code, out := cli(t, "provision", "-model", "yealink-t28p", "-file", td+"y000000000000.cfg", "-file", td+"001565a0000d.cfg")
	if code != exitOK || !strings.Contains(out, "1005@127.0.0.1:5060") || !strings.Contains(out, "result: usable") || strings.Contains(out, "lab-1005") {
		t.Fatalf("file import: %d\n%s", code, out)
	}
	if code, out := cli(t, "provision", "-model", "yealink-t28p", "-url", "file:///nonexistent/"); code != exitFailed || !strings.Contains(out, "NOT usable") {
		t.Fatalf("missing: %d\n%s", code, out)
	}
	if code, _ := cli(t, "provision", "-model", "nope", "-url", "x"); code != exitUsage {
		t.Errorf("bad model: %d", code)
	}
}
