-- F16-Δ8: a transition can be decided from the stage outputs (x-aegis.if).
ALTER TABLE decision_evidence DROP CONSTRAINT IF EXISTS decision_evidence_method_check;
ALTER TABLE decision_evidence ADD CONSTRAINT decision_evidence_method_check
    CHECK (method IN ('deterministic','foreman','data'));
