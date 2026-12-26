package routeadapter

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/workspace/data"
)

type failingFields struct{ *data.MemoryStore }

func (failingFields) CreateField(context.Context, data.Field) error { return errors.New("boom") }

func TestCreateTableLeavesNothingBehindWhenAFieldFails(t *testing.T) {
	store := data.NewMemoryStore()
	b := &Backend{Data: failingFields{store}}
	_, err := b.CreateTable(t.Context(), router.F21Table{WorkspaceID: "ws_a", Slug: "leads",
		Fields: []router.F21Field{{Name: "title", FieldType: "text"}}})
	if err == nil {
		t.Fatal("no error")
	}
	if tables, _ := store.ListTables(t.Context(), "ws_a"); len(tables) != 0 {
		t.Fatalf("left %d table(s) behind", len(tables))
	}
}
