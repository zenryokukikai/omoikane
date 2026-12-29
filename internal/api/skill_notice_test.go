package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// Agents holding an old copy of the skill see only the body, so every
// read surface has to name the current version and the document there —
// including a search or lookup that found nothing.
func TestSkillNoticeInReadBodies(t *testing.T) {
	f := newLeakFixture(t)
	for _, c := range []struct {
		name, method, path, key string
		body                    any
	}{
		{"entry", "GET", "/v1/entries/{internal}", "_skill_notice", nil},
		{"search zero hit", "POST", "/v1/search", "skill_notice", map[string]any{"query": "nosuchwordanywhere"}},
		{"lookup zero hit", "POST", "/v1/lookup/by-symptom", "skill_notice", map[string]any{"symptom_description": "nosuchwordanywhere"}},
	} {
		resp, raw := doRaw(t, c.method, f.expand(c.path), f.memberTok, c.body, nil)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %d %v %s", c.name, resp.StatusCode, err, raw)
		}
		n, _ := out[c.key].(string)
		if !strings.Contains(n, SkillVersion) || !strings.Contains(n, "/skill.md") {
			t.Errorf("%s: %s = %q", c.name, c.key, n)
		}
	}
}
