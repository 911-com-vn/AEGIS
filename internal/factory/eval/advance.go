package eval

import (
	"context"
	"errors"
	"strings"
)

// TrialOutcome reports how a trial's work item ended; done is false while it
// is still running.
type TrialOutcome func(ctx context.Context, trial BenchmarkTrial) (res TrialDispatchResult, done bool, err error)

// AdvanceRuns collects finished trials and fills free slots on every active
// benchmark run. It keeps no state of its own, so it also resumes after a restart.
func (s *Service) AdvanceRuns(ctx context.Context, dispatcher TrialDispatcher, outcome TrialOutcome) error {
	if s.cfg.Store == nil {
		return ErrEvalUnavailable
	}
	runs, err := s.cfg.Store.ListActiveBenchmarkRuns(ctx, 100)
	if err != nil {
		return err
	}
	var errs []error
	for _, run := range runs {
		trials, _, err := s.cfg.Store.ListTrials(ctx, run.ID, "", 200)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, tr := range trials {
			if tr.Status != TrialRunning {
				continue
			}
			res, done, err := outcome(ctx, tr)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if done {
				if err := s.FinalizeTrial(ctx, run.ID, tr.ID, res); err != nil {
					errs = append(errs, err)
				}
			}
		}
		if _, err := s.DispatchTrials(ctx, run.ID, dispatcher); err != nil {
			errs = append(errs, err)
		}
		// Trials that failed to dispatch never report back.
		if err := s.finalizeRunIfDone(ctx, run.ID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// correctnessScorer builds the built-in scorer of one benchmark trial from the
// task's successCriteria.
func (s *Service) correctnessScorer(ctx context.Context, def *CompiledDefinition, r ScorerResult) (*CompiledScorer, bool) {
	// DedupeKey is "benchmark|<run>|<trial>|<slug>".
	parts := strings.Split(r.DedupeKey, "|")
	if len(parts) < 4 {
		return nil, false
	}
	run, err := s.cfg.Store.GetBenchmarkRun(ctx, parts[1])
	if err != nil {
		return nil, false
	}
	suite := def.Suites[run.SuiteSlug]
	if suite == nil {
		return nil, false
	}
	trials, _, err := s.cfg.Store.ListTrials(ctx, run.ID, "", 200)
	if err != nil {
		return nil, false
	}
	_, records, err := s.cfg.Store.GetBenchmarkSuite(ctx, run.DefinitionSnapshotID, run.SuiteSlug)
	if err != nil {
		return nil, false
	}
	slugByID := map[string]string{}
	for _, t := range records {
		slugByID[t.ID] = t.TaskSlug
	}
	for _, tr := range trials {
		if tr.ID != r.TrialID {
			continue
		}
		task, ok := suite.TaskBySlug[slugByID[tr.TaskID]]
		if !ok {
			return nil, false
		}
		labels := []Label{{Value: "pass", Score: 1}, {Value: "fail", Score: 0}}
		sc := &CompiledScorer{
			Slug: CorrectnessScorer, Name: "Correctness", Enabled: true,
			SHA256: sha256Hex(CorrectnessScorer + "|" + run.SuiteSlug),
			Labels: labels, LabelByValue: map[string]Label{"pass": labels[0], "fail": labels[1]},
			PassingScore: 1,
			Rubric: "Answer pass only if the transcript shows that the success criteria are met.\nTask: " +
				task.Prompt + "\nSuccess criteria: " + task.SuccessCriteria,
		}
		if c := suite.CorrectnessScorer; c != nil {
			sc.Model, sc.Runner = c.Model, c.Runner
		}
		return sc, true
	}
	return nil, false
}
