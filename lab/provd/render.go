package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"go.yaml.in/yaml/v3"

	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// devices.yaml: which phones the lab provisions, per PBX.
type devicesFile struct {
	PBXs    map[string]pbx `yaml:"pbxs"`
	Devices []device       `yaml:"devices"`
}

type pbx struct {
	Name string `yaml:"name"`
	Port int    `yaml:"port"`
	Byte string `yaml:"byte"` // 4th MAC byte for this PBX's devices
}

type device struct {
	Model string `yaml:"model"`
	MAC   string `yaml:"mac"` // default: OUI + PBX byte + 00 + index
	Lines []int  `yaml:"lines"`
	Keys  []key  `yaml:"keys"`
}

type key struct {
	Module int    `yaml:"module" json:"module"`
	Key    int    `yaml:"key" json:"index"`
	Kind   string `yaml:"kind" json:"kind"`
	Value  string `yaml:"value" json:"value"`
	Label  string `yaml:"label" json:"label"`
	Pickup string `yaml:"pickup" json:"pickup"`
}

type line struct {
	N        int    `json:"index"`
	User     string `json:"user"`
	Password string `json:"password"`
	Name     string `json:"displayName"`
}

// tdata is what a template sees.
type tdata struct {
	PBX, PBXName string
	Host         string
	Port         int
	HTTP, TFTP   string // base URLs of this PBX's directory
	Model        *models.Model
	MAC, Mac     string // upper / lower case, no separators
	Lines        []line
	Keys         []key
}

// Rendered is one PBX's device: what a test needs to check a provisioning result.
type Rendered struct {
	PBX   string `json:"pbx"`
	Model string `json:"model"`
	MAC   string `json:"mac"`
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Lines []line `json:"lines"`
	Keys  []key  `json:"keys"`
}

var funcs = template.FuncMap{
	"add": func(a, b int) int { return a + b },
	"sub": func(a, b int) int { return a - b },
	"mul": func(a, b int) int { return a * b },
	"code": func(vendor, kind string) string {
		v, ok := codes[vendor][kind]
		if !ok {
			panic(fmt.Sprintf("no %s code for key kind %q", vendor, kind))
		}
		return v
	},
	"upper": strings.ToUpper,
}

// Vendor key codes, from the admin guides (the templates' side of internal/provision).
var codes = map[string]map[string]string{
	"yealink":     {"line": "15", "blf": "16", "speeddial": "13", "park": "10", "dnd": "5", "intercom": "14", "voicemail": "12"},
	"aastra":      {"line": "line", "blf": "blf", "speeddial": "speeddial", "park": "park", "dnd": "dnd", "intercom": "intercom"},
	"grandstream": {"speeddial": "0", "blf": "1", "presence": "2", "voicemail": "6", "park": "9", "intercom": "10"},
	"panasonic":   {"line": "X_PANASONIC_IPTEL_LINE", "blf": "X_PANASONIC_IPTEL_BLF", "speeddial": "X_PANASONIC_IPTEL_ONETOUCH", "dnd": "X_PANASONIC_IPTEL_DND"},
	"vtech":       {"line": "line", "blf": "blf", "speeddial": "speed_dial", "dnd": "dnd", "voicemail": "voicemail", "park": "park"},
	"spa":         {"blf": "blf+sd+cp", "speeddial": "sd", "park": "prk"},
}

// render builds every file: "<pbx>/<name>" → content, plus the devices for tests.
func render(dir, devicesPath, host string, httpPort, tftpPort int) (map[string][]byte, []Rendered, error) {
	b, err := os.ReadFile(devicesPath)
	if err != nil {
		return nil, nil, err
	}
	var df devicesFile
	if err := yaml.Unmarshal(b, &df); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", devicesPath, err)
	}
	files := map[string][]byte{}
	var out []Rendered
	pbxIDs := make([]string, 0, len(df.PBXs))
	for id := range df.PBXs {
		pbxIDs = append(pbxIDs, id)
	}
	sort.Strings(pbxIDs)
	for _, pid := range pbxIDs {
		p := df.PBXs[pid]
		for i, d := range df.Devices {
			m, ok := models.Get(d.Model)
			if !ok {
				return nil, nil, fmt.Errorf("device %d: no model %q", i+1, d.Model)
			}
			mac := d.MAC
			if mac == "" {
				mac = fmt.Sprintf("%s%s%02x%02x", m.OUI, p.Byte, 0, i+1)
			}
			mac = models.NormalizeMAC(mac)
			td := tdata{
				PBX: pid, PBXName: p.Name, Host: host, Port: p.Port, Model: m,
				HTTP: fmt.Sprintf("http://%s:%d/%s/", host, httpPort, pid),
				TFTP: fmt.Sprintf("tftp://%s:%d/%s/", host, tftpPort, pid),
				MAC:  strings.ToUpper(mac), Mac: mac, Keys: d.Keys,
			}
			for n, ext := range d.Lines {
				td.Lines = append(td.Lines, line{N: n + 1, User: fmt.Sprint(ext), Password: fmt.Sprintf("lab-%d", ext), Name: fmt.Sprintf("Lab %d", ext)})
			}
			tdir := filepath.Join(dir, string(m.Format))
			tmpls, _ := filepath.Glob(filepath.Join(tdir, "*.tmpl"))
			if len(tmpls) == 0 {
				return nil, nil, fmt.Errorf("no templates in %s", tdir)
			}
			for _, tp := range tmpls {
				pattern := strings.TrimSuffix(filepath.Base(tp), ".tmpl")
				name := pid + "/" + m.FileName(pattern, mac)
				t, err := template.New(filepath.Base(tp)).Funcs(funcs).Option("missingkey=error").ParseFiles(tp)
				if err != nil {
					return nil, nil, err
				}
				var buf bytes.Buffer
				if err := t.Execute(&buf, td); err != nil {
					return nil, nil, fmt.Errorf("%s for %s: %w", tp, d.Model, err)
				}
				if old, dup := files[name]; dup && !bytes.Equal(old, buf.Bytes()) {
					return nil, nil, fmt.Errorf("%s: rendered differently for two devices", name)
				}
				files[name] = buf.Bytes()
			}
			out = append(out, Rendered{PBX: pid, Model: m.ID, MAC: models.FormatMAC(mac), Host: host, Port: p.Port, Lines: td.Lines, Keys: d.Keys})
		}
	}
	return files, out, nil
}

// writeTree writes rendered files and devices.json under out (the golden files).
func writeTree(out string, files map[string][]byte, devs []Rendered) error {
	for name, b := range files {
		p := filepath.Join(out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
	}
	j, _ := json.MarshalIndent(devs, "", "  ")
	return os.WriteFile(filepath.Join(out, "devices.json"), append(j, '\n'), 0o644)
}
