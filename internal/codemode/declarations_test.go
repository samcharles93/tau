package codemode

import (
	"encoding/json"
	"strings"
	"testing"
)

func schemaOf(t *testing.T, raw string) json.RawMessage {
	t.Helper()
	if !json.Valid([]byte(raw)) {
		t.Fatalf("test schema is not valid JSON: %s", raw)
	}
	return json.RawMessage(raw)
}

func TestRenderToolDeclaration(t *testing.T) {
	spec := ToolSpec{
		Name:        "read",
		Description: "Read a file from the workspace",
		InputSchema: schemaOf(t, `{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "File path to read"},
				"limit": {"type": "integer", "minimum": 1, "default": 2000}
			},
			"required": ["path"]
		}`),
		OutputSchema: schemaOf(t, `{"type": "string"}`),
	}

	got := RenderToolDeclaration(spec)
	for _, want := range []string{
		"/** Read a file from the workspace */",
		"read(args: {",
		"/** File path to read */",
		"path: string;",
		"limit?: integer; // @integer @minimum 1 @default 2000",
		"}): Promise<string>;",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("declaration missing %q:\n%s", want, got)
		}
	}
}

func TestRenderDeclarationsTypes(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		want   string
	}{
		{"enum", `{"type":"string","enum":["fast","slow"]}`, `"fast" | "slow"`},
		{"array of strings", `{"type":"array","items":{"type":"string"}}`, "string[]"},
		{"union array", `{"type":"array","items":{"type":["string","number"]}}`, "(string | number)[]"},
		{"map", `{"type":"object","additionalProperties":{"type":"number"}}`, "Record<string, number>"},
		{"nested object", `{"type":"object","properties":{"a":{"type":"object","properties":{"b":{"type":"boolean"}}}}}`, "b?: boolean;"},
		{"oneOf", `{"oneOf":[{"type":"string"},{"type":"null"}]}`, "string | null"},
		{"local ref", `{"$defs":{"msg":{"type":"object","properties":{"text":{"type":"string"}}}},"$ref":"#/$defs/msg"}`, "text?: string;"},
		{"quoted key", `{"type":"object","properties":{"retry-after":{"type":"number"}}}`, `"retry-after"?: number;`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := ToolSpec{Name: "t", InputSchema: schemaOf(t, tc.schema)}
			if got := RenderToolDeclaration(spec); !strings.Contains(got, tc.want) {
				t.Fatalf("want %q in declaration:\n%s", tc.want, got)
			}
		})
	}
}

func TestRenderDeclarationsUnknownShapes(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":      ``,
		"not an obj": `"nope"`,
		"self ref":   `{"$ref":"#/$defs/loop","$defs":{"loop":{"$ref":"#/$defs/loop"}}}`,
		"remote ref": `{"$ref":"https://example.com/schema.json"}`,
		"no type":    `{"description":"mystery"}`,
	} {
		t.Run(name, func(t *testing.T) {
			spec := ToolSpec{Name: "t", InputSchema: json.RawMessage(raw)}
			got := RenderToolDeclaration(spec)
			if !strings.Contains(got, "unknown") && !strings.Contains(got, "Record<string, unknown>") {
				t.Fatalf("unrecognised schema should render unknown:\n%s", got)
			}
		})
	}
}

func TestRenderDeclarationsBudgetDropsLargest(t *testing.T) {
	tools := []ToolSpec{
		{Name: "small", Description: "Tiny tool", InputSchema: schemaOf(t, `{"type":"object","properties":{"a":{"type":"string"}}}`)},
		{Name: "huge", Description: "Large tool", InputSchema: schemaOf(t, `{"type":"object","properties":{
			"aaaaaaaaaaaaaaaaaaaa":{"type":"string","description":"a very long description repeated to make this declaration large enough to drop"},
			"bbbbbbbbbbbbbbbbbbbb":{"type":"string","description":"a very long description repeated to make this declaration large enough to drop"},
			"cccccccccccccccccccc":{"type":"string","description":"a very long description repeated to make this declaration large enough to drop"}
		}}`)},
	}

	full, dropped := RenderDeclarations(tools, 0)
	if dropped != 0 {
		t.Fatalf("no budget should drop nothing, dropped %d", dropped)
	}
	if !strings.Contains(full, "huge") || !strings.Contains(full, "small") {
		t.Fatalf("unbounded block is missing tools:\n%s", full)
	}

	bounded, dropped := RenderDeclarations(tools, estimateTokens(full)/2)
	if dropped != 1 {
		t.Fatalf("want the largest declaration dropped, dropped %d", dropped)
	}
	if strings.Contains(bounded, "huge(") {
		t.Fatalf("largest declaration should have been dropped:\n%s", bounded)
	}
	if !strings.Contains(bounded, "small(") {
		t.Fatalf("small declaration should have survived:\n%s", bounded)
	}
}

func TestSearchToolsRanking(t *testing.T) {
	tools := []ToolSpec{
		{Name: "read", Description: "Read a file"},
		{Name: "file_search", Description: "Find files by name"},
		{Name: "shell", Description: "Run a command"},
	}
	got := SearchTools(tools, "file", 2)
	if len(got) != 2 {
		t.Fatalf("want 2 results, got %d", len(got))
	}
	if got[0]["name"] != "file_search" {
		t.Fatalf("want the name match first, got %v", got[0]["name"])
	}
	if len(SearchTools(tools, "nothingmatchesthis", 5)) != 0 {
		t.Fatal("want no results for an unmatched query")
	}
}
