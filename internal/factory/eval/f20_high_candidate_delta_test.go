package eval

import (
	"testing"
)

func f20DeltaReport(candidateTrials []BenchmarkTrial, candidateResults []ScorerResult) Report {
	yes := true
	score := 1.0
	run := BenchmarkRun{ID: "brun_f20", SuiteSlug: "golden", Status: RunCompleted, Params: map[string]any{}}
	suite := BenchmarkSuiteRecord{Name: "Suite"}
	tasks := []BenchmarkTaskRecord{
		{ID: "btask_a", TaskSlug: "task-a"},
		{ID: "btask_b", TaskSlug: "task-b"},
	}
	trials := []BenchmarkTrial{
		{ID: "tb_a", TaskID: "btask_a", ConfigurationName: "baseline", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
		{ID: "tb_b", TaskID: "btask_b", ConfigurationName: "baseline", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
	}
	trials = append(trials, candidateTrials...)
	results := []ScorerResult{
		{ID: "sr_b1", TrialID: "tb_a", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
		{ID: "sr_b2", TrialID: "tb_b", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
	}
	results = append(results, candidateResults...)
	return BuildReport(run, suite, tasks, trials, results)
}

func TestF20F2CandidateDeltaCoverageFailClosed(t *testing.T) {
	yes := true
	score := 1.0
	no := false

	// Complete candidate -> coverage 100%, no fail reason, no regressions.
	rep := f20DeltaReport([]BenchmarkTrial{
		{ID: "tc_a", TaskID: "btask_a", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
		{ID: "tc_b", TaskID: "btask_b", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
	}, []ScorerResult{
		{ID: "sr_c1", TrialID: "tc_a", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
		{ID: "sr_c2", TrialID: "tc_b", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
	})
	if rep.Delta == nil || !rep.Delta.CoverageComplete || rep.Delta.Coverage != 1 || rep.Delta.FailReason != "" || len(rep.Delta.Regressions) != 0 {
		t.Fatalf("complete candidate delta = %+v", rep.Delta)
	}
	if rep.Delta.CandidateTrials != 2 || rep.Delta.CandidateScored != 2 {
		t.Fatalf("complete candidate counts = %+v", rep.Delta)
	}

	// Candidate trial failed: coverage incomplete, regression counted.
	rep = f20DeltaReport([]BenchmarkTrial{
		{ID: "tc_a", TaskID: "btask_a", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
		{ID: "tc_b", TaskID: "btask_b", ConfigurationName: "candidate", Repetition: 1, Status: TrialFailed},
	}, []ScorerResult{
		{ID: "sr_c1", TrialID: "tc_a", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
		{ID: "sr_c2", TrialID: "tc_b", ScorerSlug: CorrectnessScorer, Status: ScorerUnknown, ErrorCode: "judge_timeout"},
	})
	if rep.Delta.CoverageComplete || rep.Delta.FailReason == "" || rep.Delta.FailedTrials != 1 || len(rep.Delta.Regressions) != 1 || rep.Delta.Regressions[0] != "task-b" {
		t.Fatalf("failed candidate delta = %+v", rep.Delta)
	}
	if rep.Delta.Coverage >= 1 {
		t.Fatalf("failed candidate coverage = %v", rep.Delta.Coverage)
	}

	// Unknown correctness is never imputed as pass and breaks coverage.
	rep = f20DeltaReport([]BenchmarkTrial{
		{ID: "tc_a", TaskID: "btask_a", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
		{ID: "tc_b", TaskID: "btask_b", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted},
	}, []ScorerResult{
		{ID: "sr_c1", TrialID: "tc_a", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
		{ID: "sr_c2", TrialID: "tc_b", ScorerSlug: CorrectnessScorer, Status: ScorerUnknown, ErrorCode: "judge_invalid_output"},
	})
	if rep.Delta.CoverageComplete || rep.Delta.UnknownTrials != 1 || rep.Delta.FailReason == "" {
		t.Fatalf("unknown candidate delta = %+v", rep.Delta)
	}

	// Candidate missing a baseline golden trial: coverage incomplete + regression.
	rep = f20DeltaReport([]BenchmarkTrial{
		{ID: "tc_a", TaskID: "btask_a", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
	}, []ScorerResult{
		{ID: "sr_c1", TrialID: "tc_a", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
	})
	if rep.Delta.CoverageComplete || rep.Delta.FailReason == "" || len(rep.Delta.Regressions) != 1 || rep.Delta.Regressions[0] != "task-b" {
		t.Fatalf("missing golden trial delta = %+v", rep.Delta)
	}

	// Blocked/cancelled trials also break coverage.
	rep = f20DeltaReport([]BenchmarkTrial{
		{ID: "tc_a", TaskID: "btask_a", ConfigurationName: "candidate", Repetition: 1, Status: TrialBlocked},
		{ID: "tc_b", TaskID: "btask_b", ConfigurationName: "candidate", Repetition: 1, Status: TrialCancelled},
	}, nil)
	if rep.Delta.CoverageComplete || rep.Delta.BlockedTrials != 1 || rep.Delta.CancelledTrials != 1 || len(rep.Delta.Regressions) != 2 {
		t.Fatalf("blocked/cancelled delta = %+v", rep.Delta)
	}

	// Candidate failing a task that passed baseline is a regression.
	rep = f20DeltaReport([]BenchmarkTrial{
		{ID: "tc_a", TaskID: "btask_a", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &score},
		{ID: "tc_b", TaskID: "btask_b", ConfigurationName: "candidate", Repetition: 1, Status: TrialCompleted, CorrectnessPassed: &no, CorrectnessScore: &score},
	}, []ScorerResult{
		{ID: "sr_c1", TrialID: "tc_a", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &yes, Score: &score},
		{ID: "sr_c2", TrialID: "tc_b", ScorerSlug: CorrectnessScorer, Status: ScorerSucceeded, Passed: &no, Score: &score},
	})
	if !rep.Delta.CoverageComplete || len(rep.Delta.Regressions) != 1 || rep.Delta.Regressions[0] != "task-b" {
		t.Fatalf("regression delta = %+v", rep.Delta)
	}
}
