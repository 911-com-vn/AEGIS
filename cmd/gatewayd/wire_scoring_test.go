package main

import (
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestStageForWorkerTakesTheFirstReachableStage(t *testing.T) {
	snap := definition.Snapshot{Files: []definition.File{
		{Path: "factory.yaml", Content: `schemaVersion: "0.2.0"
name: t
repositories: [{owner: a, name: b}]
workerDefaults: {model: m}
automationBlueprint:
  worker: foreman
  start: [{to: plan}]
  stages:
    later: {worker: impl, prompt: p, to: end}
    plan: {worker: foreman, prompt: p, to: first}
    first: {worker: impl, prompt: p, to: later}
`},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\nF.\n"},
		{Path: "workers/impl/worker.md", Content: "---\nworkerRole: custom\n---\nI.\n"},
	}}
	got, err := stageForWorker(snap, "impl")
	if err != nil || got != "first" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := stageForWorker(snap, "nobody"); err == nil {
		t.Fatal("an unused worker must be refused")
	}
}
