package phone

import (
	"strings"
	"testing"
)

// A nil dereference inside diago (sipgo's Client.Do can return a nil response and a nil
// error) must become an error, not a crash.
func TestNoPanic(t *testing.T) {
	var res *struct{ StatusCode int }
	err := noPanic("unregister", func() error { _ = res.StatusCode; return nil })
	if err == nil || !strings.Contains(err.Error(), "unregister: no response") {
		t.Errorf("got %v", err)
	}
	if err := noPanic("x", func() error { return nil }); err != nil {
		t.Errorf("got %v", err)
	}
}
