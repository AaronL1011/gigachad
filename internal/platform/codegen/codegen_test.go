package codegen

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
)

type Color string

func (Color) Values() []string { return []string{"red", "green"} }

type Inner struct {
	N int `json:"n"`
}

type Thing struct {
	ID    id.ID             `json:"id" doc:"The thing"`
	At    time.Time         `json:"at"`
	Color Color             `json:"color"`
	Tags  []string          `json:"tags,omitempty"`
	Meta  map[string]Inner  `json:"meta"`
	Opt   *int              `json:"opt"`
	Raw   json.RawMessage   `json:"raw"`
	Pairs []map[string]bool `json:"pairs"`
}

func cat() *catalog.Catalog {
	c := catalog.New()
	catalog.DefineAction(c, "things.make.v1", func(_ context.Context, _ *catalog.Cmd, _ Thing) error { return nil }, catalog.Doc("Make a thing"))
	catalog.DefineEvent[Inner](c, "things.made.v1")
	return c
}

func TestTypeScript(t *testing.T) {
	b, err := TypeScript(cat())
	if err != nil {
		t.Fatal(err)
	}
	ts := string(b)
	for _, want := range []string{
		`export type Color = "red" | "green";`,
		"  /** The thing */\n  id: ID;",
		"  at: Timestamp;",
		"  tags?: string[];",
		"  meta: Record<string, Inner>;",
		"  opt?: number | null;",
		"  raw: unknown;",
		"  pairs: Record<string, boolean>[];",
		`"things.make.v1": Thing;`,
		`"things.made.v1": Inner;`,
	} {
		if !strings.Contains(ts, want) {
			t.Errorf("missing %q in:\n%s", want, ts)
		}
	}
}

func TestSchema(t *testing.T) {
	b, err := Schema(cat())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Actions map[string]struct {
			Description string                    `json:"description"`
			Required    []string                  `json:"required"`
			Properties  map[string]map[string]any `json:"properties"`
			Additional  bool                      `json:"additionalProperties"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	s := doc.Actions["things.make.v1"]
	if s.Description != "Make a thing" || s.Additional || strings.Join(s.Required, ",") != "at,color,id,meta,pairs,raw" {
		t.Fatalf("schema = %+v", s)
	}
	if s.Properties["id"]["format"] != "uuid" || s.Properties["color"]["enum"] == nil {
		t.Fatalf("props = %v", s.Properties)
	}
}
