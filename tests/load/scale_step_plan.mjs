// tests/load/scale_step_plan.mjs — F17-Δ9 #39:
// Open-loop weighted scale-step load test plan (adapted from OpenBot
// `docs/architecture/scale-step-load-test.md`).

export const DEFAULT_ROUTE_WEIGHTS = Object.freeze([
  { name: 'dispatch', method: 'POST', path: '/api/v1/runs', weight: 25 },
  { name: 'nodes', method: 'GET', path: '/api/v1/nodes', weight: 30 },
  { name: 'attention', method: 'GET', path: '/api/v1/attention', weight: 20 },
  { name: 'healthz', method: 'GET', path: '/healthz', weight: 25 },
]);

export function buildScaleSteps({ stepsRps = [10, 20, 40], stepSeconds = 15 } = {}) {
  return stepsRps.map((rps) => ({
    rps,
    stepSeconds,
    totalRequests: rps * stepSeconds,
  }));
}
