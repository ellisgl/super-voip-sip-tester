package profiling

import (
	"net/http"
	"testing"
)

func TestStart(t *testing.T) {
	t.Setenv("SVST_PPROF", "")
	if a, err := Start(); a != "" || err != nil {
		t.Fatalf("off: %q %v", a, err)
	}
	for _, bad := range []string{"0.0.0.0:6060", ":6060", "192.0.2.1:6060", "nohost"} {
		t.Setenv("SVST_PPROF", bad)
		if _, err := Start(); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	t.Setenv("SVST_PPROF", "127.0.0.1:0")
	a, err := Start()
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Get("http://" + a + "/debug/pprof/goroutine?debug=1")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("%v %v", res, err)
	}
	res.Body.Close()
}
