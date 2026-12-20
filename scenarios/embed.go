// Package scenarios holds the example scenarios for the lab (lab/), embedded in the
// app and svst-cli. Run them with `svst-cli run scenarios/` (see scenarios/README.md).
package scenarios

import "embed"

//go:embed *.yaml
var FS embed.FS
