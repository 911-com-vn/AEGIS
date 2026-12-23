// R30 enforcement: when egressBroker.enabled=true the sandbox receives no real
// API key (only AEGIS_BROKER_URL + short-lived workload JWT) and isolation is
// never silently downgraded.
package integration

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/worker"
)

// R30 node boundary: resolveContainerEnv in broker mode must strip all real
// credentials, including AEGIS_ENGINE_EXTRA_ENV, and keep isolation tiers exact.
func TestR30BrokerContainerEnvAndIsolationArgs(t *testing.T) {
	script := `
import { resolveContainerEnv, isolationRuntimeArgs, warmPoolSize } from './node-daemon/container.mjs';
const nodeEnv = {
  ANTHROPIC_API_KEY: 'sk-sentinel-anthropic',
  ANTHROPIC_AUTH_TOKEN: 'sentinel-token',
  OPENAI_API_KEY: 'sk-sentinel-openai',
  DEEPSEEK_API_KEY: 'sk-sentinel-deepseek',
  AEGIS_ENGINE_EXTRA_ENV: 'AWS_SECRET_ACCESS_KEY=sentinel-aws',
  AEGIS_BROKER_URL: 'http://127.0.0.1:8841',
};
const broker = resolveContainerEnv('claude', nodeEnv, {
  egressBroker: true,
  brokerUrl: nodeEnv.AEGIS_BROKER_URL,
  workloadToken: 'jwt-sentinel',
});
const off = resolveContainerEnv('claude', nodeEnv, { egressBroker: false });
console.log(JSON.stringify({
  broker, off,
  gvisor: isolationRuntimeArgs('gvisor'),
  microvm: isolationRuntimeArgs('microvm'),
  container: isolationRuntimeArgs('container'),
  defaultPool: warmPoolSize({}),
}));
`
	cmd := exec.Command("node", "--input-type=module", "-e", script)
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run node broker boundary check: %v", err)
	}
	var res struct {
		Broker struct {
			OK  bool              `json:"ok"`
			Env map[string]string `json:"env"`
		} `json:"broker"`
		Off struct {
			OK  bool              `json:"ok"`
			Env map[string]string `json:"env"`
		} `json:"off"`
		Gvisor      []string `json:"gvisor"`
		Microvm     []string `json:"microvm"`
		Container   []string `json:"container"`
		DefaultPool int      `json:"defaultPool"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode node output: %v", err)
	}
	if !res.Broker.OK {
		t.Fatal("broker env resolution failed closed unexpectedly")
	}
	if len(res.Broker.Env) != 2 || res.Broker.Env["AEGIS_BROKER_URL"] != "http://127.0.0.1:8841" ||
		res.Broker.Env["AEGIS_WORKLOAD_TOKEN"] != "jwt-sentinel" {
		t.Fatalf("broker container env must be exactly broker URL + workload token, got %v", res.Broker.Env)
	}
	for k, v := range res.Broker.Env {
		if strings.Contains(v, "sk-sentinel") || strings.Contains(v, "sentinel-token") ||
			strings.Contains(v, "sentinel-aws") || strings.Contains(k, "API_KEY") {
			t.Errorf("credential leak in broker container env: %s=%s", k, v)
		}
	}
	if !res.Off.OK || res.Off.Env["ANTHROPIC_API_KEY"] != "sk-sentinel-anthropic" {
		t.Errorf("non-broker allowlist path changed: %v", res.Off.Env)
	}
	if len(res.Gvisor) != 1 || res.Gvisor[0] != "--runtime=runsc" {
		t.Errorf("gvisor must use runsc, got %v", res.Gvisor)
	}
	if len(res.Microvm) != 1 || res.Microvm[0] != "--runtime=kata-runtime" {
		t.Errorf("microvm must use kata-runtime, got %v", res.Microvm)
	}
	if len(res.Container) != 0 {
		t.Errorf("container tier must not inject a runtime override, got %v", res.Container)
	}
	if res.DefaultPool != 0 {
		t.Errorf("warm pool default must be 0, got %d", res.DefaultPool)
	}
}

// R30 Go side: fail-closed isolation floor, egressBroker floor, and short-lived
// Ed25519 workload JWT never persisted in the invocation record.
func TestR30IsolationFloorBrokerFloorAndWorkloadJWT(t *testing.T) {
	priv, pub, err := worker.GenerateWorkloadKey()
	if err != nil {
		t.Fatalf("GenerateWorkloadKey: %v", err)
	}
	issuer := worker.NewWorkloadTokenIssuer(priv, 5*time.Minute, "aegis-gateway", "aegis-egress-broker")
	factoryGvisorBroker := `schemaVersion: "0.2.0"
name: test-factory
repositories: []
x-aegis:
  isolation: gvisor
  egressBroker: { enabled: true }
`
	snap := r22Snap(map[string]string{
		"factory.yaml":                factoryGvisorBroker,
		"workers/downgrade/worker.md": "---\nworkerRole: implement\nx-aegis:\n  isolation: container\n  egressBroker: { enabled: false }\n---\nWorker body.",
		"workers/ok/worker.md":        "---\nworkerRole: implement\n---\nWorker body.",
	})
	store := newR22Store()
	svc := &worker.Service{
		Store: store, Definitions: r22DefReader{snap: snap},
		WorkspaceMode: "hybrid", WorkloadTokenIssuer: issuer,
	}

	_, err = svc.Prepare(context.Background(), r22StageReq(snap, "implement", "downgrade"))
	if code := workerRuntimeError(t, err); code == "" {
		t.Fatal("downgrade of factory isolation/egressBroker must fail closed")
	}

	prep, err := svc.Prepare(context.Background(), r22StageReq(snap, "implement", "ok"))
	if err != nil {
		t.Fatalf("Prepare ok worker: %v", err)
	}
	if prep.Isolation != worker.IsolationGVisor || !prep.EgressBroker || prep.WorkloadToken == "" {
		t.Fatalf("effective isolation/broker/token = %q/%v/empty=%v", prep.Isolation, prep.EgressBroker, prep.WorkloadToken == "")
	}
	claims, err := worker.VerifyWorkloadToken(prep.WorkloadToken, pub, "aegis-gateway", "aegis-egress-broker", time.Now())
	if err != nil {
		t.Fatalf("verify minted workload JWT: %v", err)
	}
	if claims.Sub != "run_r22" || claims.WS != "ws_r22" || claims.Worker != "ok" {
		t.Errorf("unexpected workload claims: %+v", claims)
	}
	_, otherPub, _ := worker.GenerateWorkloadKey()
	if _, err := worker.VerifyWorkloadToken(prep.WorkloadToken, otherPub, "aegis-gateway", "aegis-egress-broker", time.Now()); err == nil {
		t.Error("workload JWT verified with wrong key")
	}
	if _, err := worker.VerifyWorkloadToken(prep.WorkloadToken, pub, "other-issuer", "aegis-egress-broker", time.Now()); err == nil {
		t.Error("workload JWT verified with wrong issuer")
	}
	if _, err := worker.VerifyWorkloadToken(prep.WorkloadToken, pub, "aegis-gateway", "aegis-egress-broker", time.Now().Add(6*time.Minute)); err == nil {
		t.Error("expired workload JWT accepted")
	}

	inv, err := store.GetInvocation(context.Background(), "run_r22")
	if err != nil {
		t.Fatalf("GetInvocation: %v", err)
	}
	if inv.WorkloadJTI != claims.JTI {
		t.Errorf("invocation jti = %q, want %q", inv.WorkloadJTI, claims.JTI)
	}
	raw, _ := json.Marshal(inv)
	if strings.Contains(string(raw), prep.WorkloadToken) {
		t.Error("raw workload JWT persisted in worker_invocations")
	}
	snapsh, _ := store.GetSnapshot(context.Background(), "wi_r22", "ok")
	rawSnap, _ := json.Marshal(snapsh)
	if strings.Contains(string(rawSnap), prep.WorkloadToken) {
		t.Error("raw workload JWT persisted in worker_snapshots")
	}
}

// R30 sovereign floor: a sovereign workspace must not run at container tier
// even when the factory declares container.
func TestR30SovereignIsolationFloor(t *testing.T) {
	snap := r22Snap(map[string]string{
		"factory.yaml":        "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\nx-aegis:\n  isolation: container\n",
		"workers/w/worker.md": "---\nworkerRole: implement\n---\nBody.",
	})
	svc := &worker.Service{Store: newR22Store(), Definitions: r22DefReader{snap: snap}, WorkspaceMode: "sovereign"}
	_, err := svc.Prepare(context.Background(), r22StageReq(snap, "implement", "w"))
	if code := workerRuntimeError(t, err); code == "" {
		t.Fatal("sovereign container-tier run must fail closed (floor gvisor)")
	}
}
