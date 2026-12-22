package atrium

import (
	"strings"
	"testing"
)

func TestWAFSafeMatchesRewritesOnlyMatch(t *testing.T) {
	in := `{"components":[{"name":"it's","subscribes":[{"routes":[` +
		`{"match":"event.type == 'a.b.c'","path":"/a.b.c"}],"bulk":{"maxMessagesCount":1000}}]}]}`
	out, n, err := wafSafeMatches([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("rewrote %d, want 1", n)
	}
	s := string(out)
	for _, want := range []string{`"match":"event.type eq a.b.c"`, `"name":"it's"`, `"maxMessagesCount":1000`} {
		if !strings.Contains(s, want) {
			t.Errorf("%s\nshould contain %s", s, want)
		}
	}
}
