-- F16-Δ15: the choice of a bestOf winner is recorded as evidence too. The old
-- check refused it, so a bestOf stage never ended.
ALTER TABLE decision_evidence DROP CONSTRAINT IF EXISTS decision_evidence_kind_check;
ALTER TABLE decision_evidence ADD CONSTRAINT decision_evidence_kind_check
    CHECK (kind IN ('entry','gate_when','transition','tournament_select'));
