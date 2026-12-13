package remoteconfig

import (
	"testing"

	"shiphub/internal/db"
)

func TestStrongETagAndWeakComparison(t *testing.T) {
	_, empty, err := parse([]byte(` { } `))
	if err != nil || empty != db.EmptyConfigETag {
		t.Fatalf("initial ETag: %s, %v", empty, err)
	}
	first, a, err := parse([]byte(` {"b": true,"a":1} `))
	_, b, err2 := parse([]byte(`{"a":1,"b":true}`))
	if err != nil || err2 != nil || string(first) != `{"a":1,"b":true}` || a != b ||
		!Matches(`"old", W/`+a, a) || Matches(`"old"`, a) {
		t.Fatalf("unexpected config/tag: %s %s %s %v %v", first, a, b, err, err2)
	}
	for _, input := range []string{"[]", "null", "true", `{"key": 1}{}`} {
		if _, _, err := parse([]byte(input)); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}
