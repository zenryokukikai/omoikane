package dashboard

import (
	"strings"
	"testing"
)

// The answer form's script declares constants: loading it twice on one
// page is a syntax error.
func TestHomeLoadsWorkScriptOnce(t *testing.T) {
	b, err := templatesFS.ReadFile("templates/home.html")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `{{template "work-js"`); n != 1 {
		t.Fatalf("work-js loaded %d times", n)
	}
}
