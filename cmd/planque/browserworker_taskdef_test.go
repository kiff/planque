package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"testing"
)

// The worker's task definition, as deploy/browserworker/aws.sh writes it:
// one session in the task's life, a read-only root with /tmp its own, the
// agent's seeds a secret, and no container health check, entryPoint or
// ECS init, each of which would be a process with the task's environment
// (the seeds in it) beside Chromium, as the same user.
func TestTheWorkersTaskDefinition(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/browserworker/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)td=\$\(python3 -c '(import json,sys\n.*?)' \\`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("the task definition's script is missing")
	}
	out, err := exec.Command(py, "-c", string(m[1]), "img:1", "/ecs/w", "eu-west-1", "1024", "2048", "8787",
		"keysum", "arn:aws:iam::000000000000:role/exec", "w", "1", "https://agent.example", "arn:aws:secretsmanager:eu-west-1:000000000000:secret:k").Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var td struct {
		Volumes []struct {
			Name string `json:"name"`
		} `json:"volumes"`
		Containers []map[string]json.RawMessage `json:"containerDefinitions"`
	}
	if err := json.Unmarshal(out, &td); err != nil || len(td.Containers) != 1 {
		t.Fatalf("%v: %s", err, out)
	}
	c := td.Containers[0]
	if _, ok := c["healthCheck"]; ok {
		t.Error("the container has a health check: a process with the task's environment, the seeds in it, beside Chromium")
	}
	// The image's entrypoint is the worker, which takes the seeds out of
	// the environment before it starts its init. An entryPoint here, or
	// ECS's own init, would put a first process in front of it that holds
	// them in its /proc environ for the task's life.
	if _, ok := c["entryPoint"]; ok {
		t.Errorf("the container sets its own entryPoint: %s", c["entryPoint"])
	}
	var lp struct {
		InitProcessEnabled bool `json:"initProcessEnabled"`
	}
	_ = json.Unmarshal(c["linuxParameters"], &lp)
	if lp.InitProcessEnabled {
		t.Error("the container runs ECS's init in front of the worker, with the task's environment, the seeds in it")
	}
	if string(c["readonlyRootFilesystem"]) != "true" {
		t.Errorf("the root filesystem isn't read-only: %s", c["readonlyRootFilesystem"])
	}
	var mounts []struct {
		SourceVolume, ContainerPath string
	}
	_ = json.Unmarshal(c["mountPoints"], &mounts)
	if len(mounts) != 1 || mounts[0].ContainerPath != "/tmp" || len(td.Volumes) != 1 || td.Volumes[0].Name != mounts[0].SourceVolume {
		t.Errorf("/tmp isn't the task's own volume: %s %+v", c["mountPoints"], td.Volumes)
	}
	var env, secrets []struct {
		Name, Value, ValueFrom string
	}
	_ = json.Unmarshal(c["environment"], &env)
	_ = json.Unmarshal(c["secrets"], &secrets)
	got := map[string]string{}
	for _, e := range env {
		got[e.Name] = e.Value
	}
	if got["PLANQUE_WORKER_ONE_SESSION"] != "1" || got["PLANQUE_WORKER_MAX_SESSIONS"] != "1" {
		t.Errorf("not one session in the task's life: %v", got)
	}
	if _, ok := got["PLANQUE_AGENT_KEYS"]; ok || len(secrets) != 1 || secrets[0].Name != "PLANQUE_AGENT_KEYS" {
		t.Errorf("the seeds aren't the one secret: env %v, secrets %+v", got, secrets)
	}
}
