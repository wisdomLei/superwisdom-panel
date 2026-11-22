package control

import (
	"testing"
)

func TestParseAction(t *testing.T) {
	for _, value := range []string{"start", "stop", "restart"} {
		if got, err := ParseAction(value); err != nil || string(got) != value {
			t.Fatalf("ParseAction(%q) = %q, %v", value, got, err)
		}
	}
	if _, err := ParseAction("explode"); err == nil {
		t.Fatal("ParseAction(explode) error = nil")
	}
}
