package headless

import (
	"encoding/json"
	"testing"
)

func TestRequireEmptyParams(t *testing.T) {
	for _, value := range []string{`{}`,
	} {
		if err := requireEmptyParams(json.RawMessage(value)); err != nil {
			t.Errorf("requireEmptyParams(%s) error = %v", value, err)
		}
	}
	for _, value := range []string{`{"workspace":"/tmp"}`, `[]`, `null`, `"unexpected"`} {
		if err := requireEmptyParams(json.RawMessage(value)); err == nil {
			t.Errorf("requireEmptyParams(%s) unexpectedly succeeded", value)
		}
	}
}
