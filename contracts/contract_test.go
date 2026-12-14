package contracts_test

import (
	"bytes"
	"embed"
	"fmt"
	"path"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed *.schema.json examples/*.json
var contractFiles embed.FS

var schemaNames = []string{
	"evidence.schema.json",
	"diagnosis.schema.json",
	"action_proposal.schema.json",
	"incident_event.schema.json",
}

func TestSchemaMetadata(t *testing.T) {
	for _, name := range schemaNames {
		t.Run(name, func(t *testing.T) {
			doc := asObject(t, readJSON(t, name))
			if got := doc["$schema"]; got != "https://json-schema.org/draft/2020-12/schema" {
				t.Errorf("$schema = %v", got)
			}
			if got, want := doc["$id"], schemaURL(name); got != want {
				t.Errorf("$id = %v, want %v", got, want)
			}
			if got := doc["additionalProperties"]; got != false {
				t.Errorf("additionalProperties = %v, want false", got)
			}
			for _, key := range []string{"title", "description"} {
				if value, ok := doc[key].(string); !ok || value == "" {
					t.Errorf("%s must be a non-empty string", key)
				}
			}
		})
	}
}

func TestValidExamples(t *testing.T) {
	schemas := compileSchemas(t)
	tests := []struct {
		name       string
		schemaName string
		example    string
	}{
		{name: "evidence", schemaName: "evidence.schema.json", example: "evidence.json"},
		{name: "diagnosed", schemaName: "diagnosis.schema.json", example: "diagnosis.json"},
		{name: "inconclusive", schemaName: "diagnosis.schema.json", example: "diagnosis-inconclusive.json"},
		{name: "action proposal", schemaName: "action_proposal.schema.json", example: "action_proposal.json"},
		{name: "incident event", schemaName: "incident_event.schema.json", example: "incident_event.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := readJSON(t, path.Join("examples", tt.example))
			if err := schemas[tt.schemaName].Validate(instance); err != nil {
				t.Fatalf("valid example rejected: %v", err)
			}
		})
	}
}

func TestExampleReferences(t *testing.T) {
	evidence := asObject(t, readJSON(t, "examples/evidence.json"))
	diagnosis := asObject(t, readJSON(t, "examples/diagnosis.json"))
	action := asObject(t, readJSON(t, "examples/action_proposal.json"))
	event := asObject(t, readJSON(t, "examples/incident_event.json"))

	for name, instance := range map[string]map[string]any{
		"diagnosis": diagnosis,
		"action":    action,
		"event":     event,
	} {
		if got, want := instance["incident_id"], evidence["incident_id"]; got != want {
			t.Errorf("%s incident_id = %v, want %v", name, got, want)
		}
	}

	hypotheses := asArray(t, diagnosis["hypotheses"], "hypotheses")
	hypothesis := asObject(t, hypotheses[0])
	if got, want := diagnosis["selected_hypothesis"], hypothesis["hypothesis_id"]; got != want {
		t.Errorf("selected_hypothesis = %v, want %v", got, want)
	}
	supporting := asArray(t, hypothesis["supporting_evidence"], "supporting_evidence")
	if got, want := supporting[0], evidence["evidence_id"]; got != want {
		t.Errorf("supporting evidence = %v, want %v", got, want)
	}
	actionEvidence := asArray(t, action["evidence_ids"], "evidence_ids")
	if got, want := actionEvidence[0], evidence["evidence_id"]; got != want {
		t.Errorf("action evidence = %v, want %v", got, want)
	}
}

func TestInvalidContracts(t *testing.T) {
	schemas := compileSchemas(t)
	tests := []struct {
		name       string
		schemaName string
		example    string
		mutate     func(*testing.T, map[string]any)
	}{
		{
			name:       "evidence missing incident",
			schemaName: "evidence.schema.json",
			example:    "evidence.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				delete(obj, "incident_id")
			},
		},
		{
			name:       "evidence remote raw URI",
			schemaName: "evidence.schema.json",
			example:    "evidence.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["raw_uri"] = "https://example.invalid/evidence.json"
			},
		},
		{
			name:       "evidence not redacted",
			schemaName: "evidence.schema.json",
			example:    "evidence.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "redaction")["applied"] = false
			},
		},
		{
			name:       "evidence free command",
			schemaName: "evidence.schema.json",
			example:    "evidence.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "query")["CoMmAnD"] = "kubectl delete pod checkout"
			},
		},
		{
			name:       "evidence nested free command",
			schemaName: "evidence.schema.json",
			example:    "evidence.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "query")["nested"] = map[string]any{
					"script": "delete everything",
				}
			},
		},
		{
			name:       "evidence trusted telemetry",
			schemaName: "evidence.schema.json",
			example:    "evidence.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["trust"] = "trusted"
			},
		},
		{
			name:       "evidence malformed time",
			schemaName: "evidence.schema.json",
			example:    "evidence.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["observed_at"] = "not-a-timestamp"
			},
		},
		{
			name:       "diagnosed without evidence",
			schemaName: "diagnosis.schema.json",
			example:    "diagnosis.json",
			mutate: func(t *testing.T, obj map[string]any) {
				hypotheses := asArray(t, obj["hypotheses"], "hypotheses")
				asObject(t, hypotheses[0])["supporting_evidence"] = []any{}
			},
		},
		{
			name:       "diagnosed without selection",
			schemaName: "diagnosis.schema.json",
			example:    "diagnosis.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["selected_hypothesis"] = nil
			},
		},
		{
			name:       "inconclusive with selected root cause",
			schemaName: "diagnosis.schema.json",
			example:    "diagnosis-inconclusive.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["selected_hypothesis"] = "h1"
			},
		},
		{
			name:       "diagnosis next query with script",
			schemaName: "diagnosis.schema.json",
			example:    "diagnosis.json",
			mutate: func(t *testing.T, obj map[string]any) {
				hypotheses := asArray(t, obj["hypotheses"], "hypotheses")
				asObject(t, hypotheses[0])["next_queries"] = []any{
					map[string]any{"script": "delete everything"},
				}
			},
		},
		{
			name:       "unknown diagnosis status",
			schemaName: "diagnosis.schema.json",
			example:    "diagnosis.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["status"] = "certain"
			},
		},
		{
			name:       "non allowlisted action",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["type"] = "kubernetes.kubectl"
			},
		},
		{
			name:       "action without evidence",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["evidence_ids"] = []any{}
			},
		},
		{
			name:       "approval without TTL",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(t *testing.T, obj map[string]any) {
				delete(nestedObject(t, obj, "approval"), "ttl_seconds")
			},
		},
		{
			name:       "reusable approval",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "approval")["single_use"] = false
			},
		},
		{
			name:       "optional approval",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "approval")["required"] = false
			},
		},
		{
			name:       "arbitrary action parameter",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "parameters")["image"] = "attacker/image:latest"
			},
		},
		{
			name:       "invalid target revision",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "parameters")["to_revision"] = 0
			},
		},
		{
			name:       "automatic compensation claim",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "compensation")["type"] = "automatic_rollback"
			},
		},
		{
			name:       "verification without ready check",
			schemaName: "action_proposal.schema.json",
			example:    "action_proposal.json",
			mutate: func(t *testing.T, obj map[string]any) {
				nestedObject(t, obj, "verification")["ready_replicas_equals_desired"] = false
			},
		},
		{
			name:       "unknown event type",
			schemaName: "incident_event.schema.json",
			example:    "incident_event.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["type"] = "agent_declared_success"
			},
		},
		{
			name:       "zero event sequence",
			schemaName: "incident_event.schema.json",
			example:    "incident_event.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["seq"] = 0
			},
		},
		{
			name:       "event missing incident version",
			schemaName: "incident_event.schema.json",
			example:    "incident_event.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				delete(obj, "incident_version")
			},
		},
		{
			name:       "unknown incident state",
			schemaName: "incident_event.schema.json",
			example:    "incident_event.json",
			mutate: func(_ *testing.T, obj map[string]any) {
				obj["incident_state"] = "SUCCESS"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := asObject(t, readJSON(t, path.Join("examples", tt.example)))
			tt.mutate(t, instance)
			if err := schemas[tt.schemaName].Validate(instance); err == nil {
				t.Fatal("invalid contract was accepted")
			}
		})
	}
}

func TestClosedContracts(t *testing.T) {
	schemas := compileSchemas(t)
	tests := []struct {
		name       string
		schemaName string
		example    string
	}{
		{name: "evidence", schemaName: "evidence.schema.json", example: "evidence.json"},
		{name: "diagnosis", schemaName: "diagnosis.schema.json", example: "diagnosis.json"},
		{name: "action proposal", schemaName: "action_proposal.schema.json", example: "action_proposal.json"},
		{name: "incident event", schemaName: "incident_event.schema.json", example: "incident_event.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instance := asObject(t, readJSON(t, path.Join("examples", tt.example)))
			instance["client_only_override"] = true
			if err := schemas[tt.schemaName].Validate(instance); err == nil {
				t.Fatal("unknown root field was accepted")
			}
		})
	}
}

func compileSchemas(t *testing.T) map[string]*jsonschema.Schema {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	for _, name := range schemaNames {
		doc := readJSON(t, name)
		if err := compiler.AddResource(schemaURL(name), doc); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
	}
	schemas := make(map[string]*jsonschema.Schema, len(schemaNames))
	for _, name := range schemaNames {
		schema, err := compiler.Compile(schemaURL(name))
		if err != nil {
			t.Fatalf("compile %s: %v", name, err)
		}
		schemas[name] = schema
	}
	return schemas
}

func readJSON(t *testing.T, name string) any {
	t.Helper()
	data, err := contractFiles.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	return doc
}

func schemaURL(name string) string {
	return fmt.Sprintf("https://aegis.dev/contracts/v1/%s", name)
}

func asObject(t *testing.T, value any) map[string]any {
	t.Helper()
	obj, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("value has type %T, want object", value)
	}
	return obj
}

func asArray(t *testing.T, value any, name string) []any {
	t.Helper()
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("%s must be a non-empty array", name)
	}
	return items
}

func nestedObject(t *testing.T, obj map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := obj[key]
	if !ok {
		t.Fatalf("missing %s", key)
	}
	return asObject(t, value)
}
