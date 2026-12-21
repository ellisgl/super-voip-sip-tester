package scenario

import (
	"os"
	"path/filepath"
	"testing"
)

// Fuzz test: `go test` runs the seeds; `make fuzz` explores. Scenario files are shared
// and edited by hand: any input parses or gives an error, never a panic.
func FuzzParse(f *testing.F) {
	files, _ := filepath.Glob("../../scenarios/*.yaml")
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	f.Add([]byte("name: x\nphones: { a: \"Phone 1\" }\nsteps:\n  - a.dial: ${b.ext}\n  - a.wait: -1s\n  - pbx_command: { conn: x, cmd: \"\\\"\", within: 1h }\n"))
	f.Add([]byte("---\n---\nname: [\n"))
	f.Add([]byte("name: x\nsteps: [ { a.expect_key: { key: -1, lamp: zz } }, ~, 7 ]\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		scs, err := Parse(b, "fuzz.yaml")
		if err != nil {
			return
		}
		for _, sc := range scs {
			if sc == nil {
				t.Fatal("nil scenario")
			}
		}
	})
}
