package scenario

import (
	"encoding/xml"
	"fmt"
	"html/template"
	"io"
	"path/filepath"
	"strings"
	"time"
)

// Summary counts results by status.
type Summary struct {
	Total, Passed, Failed, Errors int
	MS                            int64
}

// Summarize counts the results by status, with the total time.
func Summarize(rs []*Result) Summary {
	var s Summary
	for _, r := range rs {
		s.Total++
		s.MS += r.MS
		switch r.Status {
		case Pass:
			s.Passed++
		case Fail:
			s.Failed++
		default:
			s.Errors++
		}
	}
	return s
}

// OK reports whether every scenario passed.
func (s Summary) OK() bool { return s.Total > 0 && s.Passed == s.Total }

// ---- JUnit ----

type junitSuites struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Errors   int          `xml:"errors,attr"`
	Time     string       `xml:"time,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name      string      `xml:"name,attr"`
	Tests     int         `xml:"tests,attr"`
	Failures  int         `xml:"failures,attr"`
	Errors    int         `xml:"errors,attr"`
	Time      string      `xml:"time,attr"`
	Timestamp string      `xml:"timestamp,attr"`
	Cases     []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	File      string        `xml:"file,attr,omitempty"`
	Line      int           `xml:"line,attr,omitempty"`
	Time      string        `xml:"time,attr"`
	Failure   *junitProblem `xml:"failure,omitempty"`
	Error     *junitProblem `xml:"error,omitempty"`
	SystemOut string        `xml:"system-out,omitempty"`
}

type junitProblem struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

func secs(ms int64) string { return fmt.Sprintf("%.3f", float64(ms)/1000) }

// suiteName groups results by file ("scenarios" for text from the UI).
func suiteName(r *Result) string {
	if r.File == "" {
		return "scenarios"
	}
	return strings.TrimSuffix(filepath.Base(r.File), filepath.Ext(r.File))
}

// WriteJUnit writes results as JUnit XML, one test suite per scenario file.
func WriteJUnit(w io.Writer, rs []*Result) error {
	sum := Summarize(rs)
	out := junitSuites{Name: "svst", Tests: sum.Total, Failures: sum.Failed, Errors: sum.Errors, Time: secs(sum.MS)}
	idx := map[string]int{}
	for _, r := range rs {
		name := suiteName(r)
		i, ok := idx[name]
		if !ok {
			i = len(out.Suites)
			idx[name] = i
			out.Suites = append(out.Suites, junitSuite{Name: name, Timestamp: r.Started.UTC().Format(time.RFC3339)})
		}
		s := &out.Suites[i]
		s.Tests++
		c := junitCase{Name: r.Name, Classname: "svst." + name, File: r.File, Line: r.Line, Time: secs(r.MS)}
		var body strings.Builder
		for i, st := range r.Steps {
			fmt.Fprintf(&body, "%2d. %-4s %s", i+1, st.Status, st.Text)
			if st.Error != "" {
				fmt.Fprintf(&body, "\n      %s", st.Error)
			} else if st.Detail != "" {
				fmt.Fprintf(&body, "\n      %s", st.Detail)
			}
			body.WriteByte('\n')
		}
		switch r.Status {
		case Pass:
		case Fail:
			s.Failures++
			c.Failure = &junitProblem{Message: r.Error, Type: "step", Text: body.String()}
		default:
			s.Errors++
			c.Error = &junitProblem{Message: r.Error, Type: string(r.Status), Text: body.String()}
		}
		c.SystemOut = strings.Join(r.Log, "\n")
		if r.SIPLog != "" {
			c.SystemOut += "\n\n---- SIP ----\n" + r.SIPLog
		}
		s.Cases = append(s.Cases, c)
		var ms int64
		for _, cc := range s.Cases {
			var f float64
			fmt.Sscanf(cc.Time, "%f", &f)
			ms += int64(f * 1000)
		}
		s.Time = secs(ms)
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(out); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

// ---- HTML ----

var htmlTmpl = template.Must(template.New("report").Funcs(template.FuncMap{
	"secs": secs,
	"base": filepath.Base,
	"inc":  func(i int) int { return i + 1 },
}).Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
:root { --bg:#fff; --fg:#1c2330; --muted:#5d6878; --line:#dde2ea; --card:#f6f8fb; --ok:#1b7f4b; --bad:#c62828; --warn:#a15c00; --skip:#8a94a3; }
@media (prefers-color-scheme: dark) { :root { --bg:#12161d; --fg:#e6eaf0; --muted:#98a3b3; --line:#2a313d; --card:#1a2029; --ok:#3ecf8e; --bad:#f05252; --warn:#f0a83c; --skip:#6b7584; } }
* { box-sizing: border-box; }
body { margin: 0; padding: 24px; font: 14px/1.45 system-ui, -apple-system, "Segoe UI", sans-serif; background: var(--bg); color: var(--fg); }
main { max-width: 1100px; margin: 0 auto; }
h1 { font-size: 20px; margin: 0 0 4px; }
.sub { color: var(--muted); margin-bottom: 18px; }
.totals { display: flex; gap: 10px; margin-bottom: 20px; flex-wrap: wrap; }
.tile { background: var(--card); border: 1px solid var(--line); border-radius: 8px; padding: 10px 16px; min-width: 110px; }
.tile b { display: block; font-size: 22px; }
.tile span { color: var(--muted); font-size: 12px; text-transform: uppercase; letter-spacing: .04em; }
details.sc { background: var(--card); border: 1px solid var(--line); border-radius: 8px; margin-bottom: 10px; }
details.sc > summary { cursor: pointer; padding: 10px 14px; display: flex; gap: 10px; align-items: baseline; list-style: none; }
details.sc > summary::-webkit-details-marker { display: none; }
.name { font-weight: 600; flex: 1; }
.meta { color: var(--muted); font-size: 12px; }
.pill { font-size: 11px; font-weight: 700; text-transform: uppercase; border-radius: 10px; padding: 1px 8px; border: 1px solid currentColor; }
.pass { color: var(--ok); } .fail, .error { color: var(--bad); } .skip, .pending { color: var(--skip); } .running { color: var(--warn); }
.body { padding: 0 14px 14px; }
.err { color: var(--bad); margin: 4px 0 10px; font-weight: 500; }
table { border-collapse: collapse; width: 100%; font-size: 13px; margin: 8px 0; }
th, td { text-align: left; padding: 4px 8px; border-bottom: 1px solid var(--line); vertical-align: top; }
th { color: var(--muted); font-weight: 500; font-size: 12px; }
td.num { color: var(--muted); width: 1%; white-space: nowrap; }
code, pre { font: 12px/1.4 ui-monospace, "SF Mono", Menlo, Consolas, monospace; }
pre { background: var(--bg); border: 1px solid var(--line); border-radius: 6px; padding: 8px; overflow: auto; max-height: 420px; white-space: pre-wrap; }
details.more > summary { cursor: pointer; color: var(--muted); margin-top: 6px; }
.detail { color: var(--muted); }
</style>
</head>
<body>
<main>
<h1>{{.Title}}</h1>
<div class="sub">{{.When}} · {{.Sum.Total}} scenario{{if ne .Sum.Total 1}}s{{end}} · {{secs .Sum.MS}} s</div>
<div class="totals">
  <div class="tile"><b class="pass">{{.Sum.Passed}}</b><span>passed</span></div>
  <div class="tile"><b{{if .Sum.Failed}} class="fail"{{end}}>{{.Sum.Failed}}</b><span>failed</span></div>
  <div class="tile"><b{{if .Sum.Errors}} class="error"{{end}}>{{.Sum.Errors}}</b><span>errors</span></div>
</div>
{{range .Results}}
<details class="sc"{{if ne .Status "pass"}} open{{end}}>
  <summary><span class="pill {{.Status}}">{{.Status}}</span><span class="name">{{.Name}}</span><span class="meta">{{if .File}}{{base .File}}:{{.Line}} · {{end}}{{secs .MS}} s</span></summary>
  <div class="body">
    {{if .Error}}<div class="err">{{.Error}}</div>{{end}}
    {{if .Phones}}<table><tr><th>Phone</th><th>Name</th><th>Identity</th><th>Connection</th></tr>
    {{range .Phones}}<tr><td><code>{{.Alias}}</code></td><td>{{.Name}}</td><td>{{.Identity}}</td><td>{{.Conn}}</td></tr>{{end}}</table>{{end}}
    <table>
      <tr><th>#</th><th>Line</th><th>Step</th><th>Result</th><th>Time</th></tr>
      {{range $i, $s := .Steps}}<tr>
        <td class="num">{{inc $i}}</td><td class="num">{{$s.Line}}</td>
        <td><code>{{$s.Text}}</code>{{if $s.Error}}<div class="err">{{$s.Error}}</div>{{else if $s.Detail}}<div class="detail">{{$s.Detail}}</div>{{end}}</td>
        <td><span class="pill {{$s.Status}}">{{$s.Status}}</span></td>
        <td class="num">{{if or (eq $s.Status "pass") (eq $s.Status "fail")}}{{secs $s.MS}} s{{end}}</td>
      </tr>{{end}}
    </table>
    {{if .Log}}<details class="more"><summary>Run log</summary><pre>{{range .Log}}{{.}}
{{end}}</pre></details>{{end}}
    {{if .SIPLog}}<details class="more"><summary>SIP messages{{if .Artifact}} (also in {{base .Artifact}}){{end}}</summary><pre>{{.SIPLog}}</pre></details>{{end}}
  </div>
</details>
{{end}}
</main>
</body>
</html>
`))

// WriteHTML writes a self-contained HTML report.
func WriteHTML(w io.Writer, title string, rs []*Result) error {
	if title == "" {
		title = "SIP scenario report"
	}
	return htmlTmpl.Execute(w, map[string]any{
		"Title":   title,
		"When":    time.Now().Format("2006-01-02 15:04:05 MST"),
		"Sum":     Summarize(rs),
		"Results": rs,
	})
}
