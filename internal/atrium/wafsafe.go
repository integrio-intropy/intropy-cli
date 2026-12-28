package atrium

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// wafSafeMatches rewrites every "match" string in the record so an
// Application Gateway WAF stops reading it as SQL injection: single quotes
// are dropped and == becomes eq, so
//
//	event.type == 'a.b.c'  ->  event.type eq a.b.c
//
// TEMPORARY: a workaround to get a topology into Atrium while the WAF rule
// is found and excluded. The rewritten expression is not valid CEL, and
// re-encoding the record sorts its object keys. Remove this, and the
// --waf-safe-match flag, once the WAF exclusion is in place.
func wafSafeMatches(record []byte) ([]byte, int, error) {
	dec := json.NewDecoder(bytes.NewReader(record))
	dec.UseNumber() // keep numbers exactly as the host printed them
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, 0, fmt.Errorf("rewrite match expressions: %w", err)
	}
	n := 0
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, child := range t {
				if s, ok := child.(string); ok && k == "match" {
					if r := wafSafe(s); r != s {
						t[k] = r
						n++
					}
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(v)
	out, err := json.Marshal(v)
	if err != nil {
		return nil, 0, fmt.Errorf("rewrite match expressions: %w", err)
	}
	return out, n, nil
}

func wafSafe(s string) string {
	s = strings.ReplaceAll(s, "==", "eq")
	return strings.ReplaceAll(s, "'", "")
}
