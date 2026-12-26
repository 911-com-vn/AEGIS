package router

import (
	"net/http"
	"testing"
)

// The console sends field_type; a table with a bad field must not be created.
func TestF21TableCreateReadsSnakeCaseFields(t *testing.T) {
	f := newF21Fixture(t)
	path := "/api/v1/workspaces/" + f21WSA + "/tables"
	code, body := f21Do(f, http.MethodPost, path, f.adminA, map[string]any{"slug": "leads",
		"fields": []map[string]any{{"name": "title", "field_type": "text", "required": true}}})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, body)
	}
	got := f.fake.tables[f21WSA+"/leads"].Fields
	if len(got) != 1 || got[0].Name != "title" || got[0].FieldType != "text" || !got[0].Required {
		t.Fatalf("fields %+v", got)
	}
	for slug, fields := range map[string][]map[string]any{
		"no_type":  {{"name": "a"}},
		"bad_type": {{"name": "a", "field_type": "json"}},
		"no_name":  {{"field_type": "text"}},
		"twice":    {{"name": "a", "field_type": "text"}, {"name": "a", "field_type": "number"}},
	} {
		code, body := f21Do(f, http.MethodPost, path, f.adminA, map[string]any{"slug": slug, "fields": fields})
		if code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", slug, code, body)
		}
		if _, ok := f.fake.tables[f21WSA+"/"+slug]; ok {
			t.Errorf("%s: table was created", slug)
		}
	}
}
