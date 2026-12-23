package definition

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"sync"

	"github.com/kaptinlin/jsonschema"
)

//go:embed schemas/*.schema.json
var embeddedSchemasFS embed.FS

const schemaBaseURI = "https://open-factory-spec.local/schemas/"

type compiledSchemas struct {
	factory        *jsonschema.Schema
	worker         *jsonschema.Schema
	automation     *jsonschema.Schema
	runner         *jsonschema.Schema
	webhook        *jsonschema.Schema
	scorer         *jsonschema.Schema
	benchmarkSuite *jsonschema.Schema
	benchmarkTask  *jsonschema.Schema
	imp            *jsonschema.Schema
	err            error
}

var (
	schemasOnce sync.Once
	schemasInst compiledSchemas
)

func loadCompiledSchemas() (*compiledSchemas, error) {
	schemasOnce.Do(func() {
		c := jsonschema.NewCompiler()
		c.SetDefaultBaseURI(schemaBaseURI)

		entries, err := fs.ReadDir(embeddedSchemasFS, "schemas")
		if err != nil {
			schemasInst.err = fmt.Errorf("read embedded schemas: %w", err)
			return
		}

		// Compile common.schema.json and import.schema.json first (referenced by others).
		batch := make(map[string][]byte, len(entries))
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".schema.json") {
				continue
			}
			data, readErr := fs.ReadFile(embeddedSchemasFS, "schemas/"+e.Name())
			if readErr != nil {
				schemasInst.err = fmt.Errorf("read embedded schema %s: %w", e.Name(), readErr)
				return
			}
			batch[schemaBaseURI+e.Name()] = data
		}

		compiled, err := c.CompileBatch(batch)
		if err != nil {
			schemasInst.err = fmt.Errorf("compile embedded schemas: %w", err)
			return
		}

		schemasInst.factory = compiled[schemaBaseURI+"factory.schema.json"]
		schemasInst.worker = compiled[schemaBaseURI+"worker.schema.json"]
		schemasInst.automation = compiled[schemaBaseURI+"automation.schema.json"]
		schemasInst.runner = compiled[schemaBaseURI+"runner.schema.json"]
		schemasInst.webhook = compiled[schemaBaseURI+"webhook.schema.json"]
		schemasInst.scorer = compiled[schemaBaseURI+"scorer.schema.json"]
		schemasInst.benchmarkSuite = compiled[schemaBaseURI+"benchmark-suite.schema.json"]
		schemasInst.benchmarkTask = compiled[schemaBaseURI+"benchmark-task.schema.json"]
		schemasInst.imp = compiled[schemaBaseURI+"import.schema.json"]
	})
	if schemasInst.err != nil {
		return nil, schemasInst.err
	}
	return &schemasInst, nil
}

// validateSchemas implements L2 JSON Schema 2020-12 validation using pinned OFS v0.2.0 schemas.
func validateSchemas(t *Tree) []Diagnostic {
	cs, err := loadCompiledSchemas()
	if err != nil {
		return []Diagnostic{newError(ErrSchemaUnknownField, "factory.yaml", 1, 1, "", fmt.Sprintf("schema compiler error: %v", err))}
	}

	var diags []Diagnostic

	// 1. factory.yaml (with explicit E0302_SCHEMA_VERSION gate).
	if t.factoryDoc != nil && t.factoryDoc.Data != nil {
		if m, ok := t.factoryDoc.Data.(map[string]any); ok {
			if rawVer, exists := m["schemaVersion"]; exists {
				verStr, isStr := rawVer.(string)
				if !isStr || verStr != SupportedSchemaVersion {
					line, col := lookupNodePos(t.factoryDoc, "/schemaVersion")
					diags = append(diags, newError(ErrSchemaVersion, "factory.yaml", line, col, "/schemaVersion", fmt.Sprintf("unsupported schemaVersion %v; expected %q", rawVer, SupportedSchemaVersion)))
				}
			}
		}
		fDiags := runSchema(cs.factory, t.factoryDoc, true)
		diags = append(diags, fDiags...)
	}

	// 2. workers / agents
	for _, name := range sortedKeys(t.workerDocs) {
		diags = append(diags, runSchema(cs.worker, t.workerDocs[name], false)...)
	}

	// 3. automations
	for _, name := range sortedKeys(t.automationDocs) {
		diags = append(diags, runSchema(cs.automation, t.automationDocs[name], false)...)
	}

	// 4. runners
	for _, name := range sortedKeys(t.runnerDocs) {
		diags = append(diags, runSchema(cs.runner, t.runnerDocs[name], false)...)
	}

	// 5. webhooks
	for _, name := range sortedKeys(t.webhookDocs) {
		diags = append(diags, runSchema(cs.webhook, t.webhookDocs[name], false)...)
	}

	// 6. scorers
	for _, slug := range sortedKeys(t.scorerDocs) {
		diags = append(diags, runSchema(cs.scorer, t.scorerDocs[slug], false)...)
	}

	// 7. benchmark suites
	for _, slug := range sortedKeys(t.benchmarkSuiteDocs) {
		diags = append(diags, runSchema(cs.benchmarkSuite, t.benchmarkSuiteDocs[slug], false)...)
	}

	// 8. benchmark tasks
	for _, key := range sortedKeys(t.benchmarkTaskDocs) {
		diags = append(diags, runSchema(cs.benchmarkTask, t.benchmarkTaskDocs[key], false)...)
	}

	// 9. imports
	for _, alias := range sortedKeys(t.importDocs) {
		diags = append(diags, runSchema(cs.imp, t.importDocs[alias], false)...)
	}

	return diags
}

func runSchema(s *jsonschema.Schema, doc *parsedDoc, isFactory bool) []Diagnostic {
	if s == nil || doc == nil || doc.Data == nil {
		return nil
	}
	res := s.Validate(doc.Data)
	if res.IsValid() {
		return nil
	}

	var diags []Diagnostic
	seen := make(map[string]bool)
	collectSchemaErrors(res, doc, isFactory, seen, &diags)
	return diags
}

func collectSchemaErrors(res *jsonschema.EvaluationResult, doc *parsedDoc, isFactory bool, seen map[string]bool, out *[]Diagnostic) {
	if res == nil || res.Valid {
		return
	}

	if len(res.Errors) > 0 {
		ptr := normalizeInstanceLocation(res.InstanceLocation)
		for kw, evalErr := range res.Errors {
			if evalErr == nil {
				continue
			}
			// Avoid duplicating explicit E0302_SCHEMA_VERSION error on /schemaVersion.
			if isFactory && ptr == "/schemaVersion" {
				continue
			}
			msg := evalErr.Error()
			code := classifySchemaError(kw, msg)
			dedupKey := code + "|" + ptr + "|" + msg
			if seen[dedupKey] {
				continue
			}
			seen[dedupKey] = true

			var line, col int
			if code == ErrSchemaUnknownField {
				if prop := extractAdditionalPropName(msg); prop != "" {
					keyPtr := ptr + "/" + escapeJSONPointer(prop)
					line, col = lookupKeyPos(doc, keyPtr)
					ptr = keyPtr
				} else {
					line, col = lookupKeyPos(doc, ptr)
				}
			} else {
				line, col = lookupNodePos(doc, ptr)
			}
			*out = append(*out, newError(code, doc.Path, line, col, ptr, msg))
		}
	}

	for _, d := range res.Details {
		collectSchemaErrors(d, doc, isFactory, seen, out)
	}
}

func extractAdditionalPropName(msg string) string {
	// kaptinlin/jsonschema formats: "Additional property 'foo' does not match the schema"
	const prefix = "Additional property '"
	idx := strings.Index(msg, prefix)
	if idx < 0 {
		return ""
	}
	rest := msg[idx+len(prefix):]
	end := strings.IndexByte(rest, '\'')
	if end <= 0 {
		return ""
	}
	return rest[:end]
}

func normalizeInstanceLocation(loc string) string {
	if loc == "" || loc == "#" {
		return ""
	}
	return strings.TrimPrefix(loc, "#")
}

func classifySchemaError(keyword, message string) string {
	lw := strings.ToLower(keyword)
	lm := strings.ToLower(message)
	if lw == "additionalproperties" || strings.Contains(lm, "additional property") || strings.Contains(lm, "additional properties") {
		return ErrSchemaUnknownField
	}
	if lw == "const" && strings.Contains(lm, "0.2.0") {
		return ErrSchemaVersion
	}
	return ErrSchemaUnknownField
}
