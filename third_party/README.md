Hand-maintained license notices for dependencies whose license text `go-licenses`
cannot find. `scripts/gen-notices.sh` adds them to `THIRD_PARTY_NOTICES`.

- `g722.txt`: github.com/gotranspile/g722 has no LICENSE file; its README states the
  terms below (BSD, with the underlying codec code in the public domain).
- `libopus.txt`: libopus is a C library linked through cgo (gopkg.in/hraban/opus.v2),
  so it is not part of the Go module graph.
- `preact.txt`: Preact is bundled into the UI by Bun (frontend/), outside the Go module
  graph. Update its version here when frontend/package.json changes.
