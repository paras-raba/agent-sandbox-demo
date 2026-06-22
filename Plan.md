# K8s Agent-Sandbox Live Demo Blueprint
**Target Audience:** DevX Engineering Team (Weekly Knowledge Sharing)
**Context:** Acquia Pipelines / CodeStudio — "Self-Healing CI Pipelines"
**Duration:** 20 Minutes (including 10-minute live `kubectl` demo)
**Environment:** Local `kind` cluster with `agent-sandbox` operator installed.

---

## 1. Executive Summary & Objective
Demonstrate how the Kubernetes `agent-sandbox` project (SIG Apps) can be used to securely execute untrusted, dynamically generated AI agent scripts. The architectural paradigm maps directly to a future feature for **Acquia Pipelines / CodeStudio**: an automated "Pipeline Doctor" agent that safely provisions an isolated sandbox, reproduces a customer's failed CI build, writes and validates a fix, and outputs success criteria—all with sub-second provisioning and strict multi-tenant container isolation (e.g., via gVisor).

---

## 2. Infrastructure Setup Prerequisites (Pre-Baked)
The AI should assume the local environment is pre-configured with the following components before the presentation starts:

1. **Local Cluster:** A `kind` cluster named `kind-agent-sandbox`.
2. **Operator:** The `agent-sandbox` CRDs and controller manager installed.
3. **Runtime Configuration:** A cluster-level `SandboxClass` configured to map to a secure runtime handler (e.g., `gvisor` or `kata`).

### Component 2.1: Cluster-Level RuntimeClass
```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor-isolated-runtime
handler: runsc # Maps to gVisor runtime handler configured in the container runtime
```

### Component 2.2: Demo Namespace & RBAC

Create the namespace where the Pipeline Doctor agent will operate:

```bash
kubectl create namespace pipeline-doctor
kubectl label namespace pipeline-doctor demo=self-healing-ci
```

Apply the minimal RBAC so the agent's service account can create `AgentSandbox` resources:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: pipeline-doctor-agent
  namespace: pipeline-doctor
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: agentsandbox-creator
  namespace: pipeline-doctor
rules:
  - apiGroups: ["agents.x-k8s.io"]
    resources: ["sandboxes"]
    verbs: ["create", "get", "watch", "list", "delete"]
  - apiGroups: ["extensions.agents.x-k8s.io"]
    resources: ["sandboxclaims"]
    verbs: ["create", "get", "watch", "list", "delete"]
  - apiGroups: [""]
    resources: ["pods", "pods/log", "configmaps"]
    verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: pipeline-doctor-binding
  namespace: pipeline-doctor
subjects:
  - kind: ServiceAccount
    name: pipeline-doctor-agent
    namespace: pipeline-doctor
roleRef:
  kind: Role
  name: agentsandbox-creator
  apiGroup: rbac.authorization.k8s.io
```

### Component 2.3: Buggy Go Service — Source ConfigMap

Store the Go source in a ConfigMap so the failing pod mounts it and the sandbox agent can later retrieve it for analysis:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: email-validator-src
  namespace: pipeline-doctor
  labels:
    app: email-validator
data:
  main.go: |
    package main

    import (
        "fmt"
        "log"
        "regexp"
    )

    // validateEmail checks if the given string is a valid email address.
    // BUG: FindStringSubmatch returns only the full match when the regex has
    // no capture groups. Accessing matches[1] therefore always panics at runtime.
    func validateEmail(email string) bool {
        re := regexp.MustCompile("^[a-zA-Z0-9._%+\\-]+@[a-zA-Z0-9.\\-]+\\.[a-zA-Z]{2,4}$")
        matches := re.FindStringSubmatch(email)
        return matches[1] != "" // panic: index out of range [1] with length 1
    }

    func main() {
        emails := []string{
            "alice@acquia.com",
            "bob@codestudio.io",
            "not-an-email",
        }
        log.Println("email-validator service starting...")
        for _, email := range emails {
            fmt.Printf("%-30s -> valid=%v\n", email, validateEmail(email))
        }
        log.Println("done.")
    }
```

### Component 2.4: Failing Go Service Deployment

Apply this Deployment — it will immediately enter `CrashLoopBackOff` due to the regex bug above:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: email-validator
  namespace: pipeline-doctor
  labels:
    app: email-validator
spec:
  replicas: 1
  selector:
    matchLabels:
      app: email-validator
  template:
    metadata:
      labels:
        app: email-validator
    spec:
      volumes:
        - name: source
          configMap:
            name: email-validator-src
      containers:
        - name: validator
          image: golang:1.26.4-alpine
          command: ["go", "run", "/src/main.go"]
          volumeMounts:
            - name: source
              mountPath: /src
          resources:
            limits:
              cpu: "500m"
              memory: "256Mi"
```

Verify the pod is crashing before starting the demo:

```bash
kubectl -n pipeline-doctor get pods -l app=email-validator
# Expected: STATUS=CrashLoopBackOff
```

---

### Component 2.5: Local Ollama LLM

The sandbox agent calls a local Ollama instance running on the presenter's host machine. Ollama is reachable from kind pods via the Docker network gateway IP.

```bash
# Start Ollama bound to all interfaces (required so kind pods can reach it)
OLLAMA_HOST=0.0.0.0 ollama serve &

# Pre-pull the model to avoid demo latency — use the exact tag
ollama pull llama3.2:1b

# Verify it's registered
curl -s http://localhost:11434/api/tags | jq '.models[].name'
# Expected: "llama3.2:1b"
```

> **macOS + Docker Desktop note:** The kind nodes run inside a Linux VM.
> The Docker bridge gateway (`172.x.x.1`) is the VM's internal IP — **not** the macOS host.
> Use `host.docker.internal` (IPv4) to get the actual macOS host IP as seen from inside Docker:

```bash
# Resolve the real host IP from inside the Docker Desktop VM
export OLLAMA_HOST_IP=$(docker run --rm --add-host=host.docker.internal:host-gateway alpine \
  sh -c 'getent ahostsv4 host.docker.internal | head -1 | cut -d" " -f1')
echo "Ollama host IP: $OLLAMA_HOST_IP"
# Expected: something like 192.168.65.254

# Verify Ollama is reachable through that IP before continuing
docker run --rm --add-host=host.docker.internal:host-gateway alpine \
  wget -qO- http://$OLLAMA_HOST_IP:11434/api/tags | head -c 200
```

---

### Component 2.6: SandboxTemplate (LLM-Enabled Sandbox Environment)

Based on the upstream [`llm.yaml`](https://github.com/kubernetes-sigs/agent-sandbox/blob/main/extensions/examples/llm.yaml) example. This `SandboxTemplate` configures every sandbox pod with:
- `hostAliases` that map `ollama.local` → the host machine's gateway IP (where Ollama listens)
- `LLM_API_BASE` and `LLM_MODEL` env vars pre-wired into the agent container
- A `NetworkPolicy` that allows egress only to the Ollama host port and the public internet, blocking all other private-network traffic

Replace `172.18.0.1` below with the value of `$OLLAMA_HOST_IP` from Component 2.5 before applying.

The template mounts two ConfigMaps into the agent container:
- `email-validator-src` → `/code` (the buggy Go source to diagnose)
- `pipeline-doctor-script` → `/agent` (the Go diagnostic script — see Component 2.8)

```yaml
apiVersion: extensions.agents.x-k8s.io/v1alpha1
kind: SandboxTemplate
metadata:
  name: pipeline-doctor-llm-template
  namespace: pipeline-doctor
spec:
  podTemplate:
    spec:
      # hostAliases injects /etc/hosts entries — no internal DNS needed for the LLM.
      # Pattern taken directly from the upstream llm.yaml example.
      hostAliases:
      - ip: "172.18.0.1"      # <- replace with $OLLAMA_HOST_IP
        hostnames:
        - "ollama.local"
      serviceAccountName: pipeline-doctor-agent
      restartPolicy: Never
      volumes:
      - name: source-code
        configMap:
          name: email-validator-src
      - name: doctor-script
        configMap:
          name: pipeline-doctor-script
      containers:
      - name: agent-executor
        image: golang:1.26.4-alpine
        command: ["go", "run", "/agent/diagnose.go"]
        volumeMounts:
        - name: source-code
          mountPath: /code
          readOnly: true
        - name: doctor-script
          mountPath: /agent
          readOnly: true
        env:
        - name: LLM_API_BASE
          value: "http://ollama.local:11434"
        - name: LLM_MODEL
          value: "llama3.2:1b"
        - name: TARGET_NAMESPACE
          value: "pipeline-doctor"
        - name: TARGET_APP_LABEL
          value: "app=email-validator"
        resources:
          limits:
            cpu: "1"
            memory: "512Mi"
  # NetworkPolicy mirrors the llm.yaml upstream pattern:
  # allow egress to the specific Ollama host, block all other private IPs.
  networkPolicy:
    egress:
    - to:
      - ipBlock:
          cidr: "172.18.0.1/32"   # <- replace with $OLLAMA_HOST_IP/32
      ports:
      - protocol: TCP
        port: 11434
    - to:
      - ipBlock:
          cidr: "0.0.0.0/0"
          except:
          - "10.0.0.0/8"
          - "172.16.0.0/12"
          - "192.168.0.0/16"
          - "169.254.0.0/16"
```

---

### Component 2.8: Doctor Script ConfigMap

The agent container is a plain `golang:alpine` image — it has no baked-in logic. The diagnostic script is delivered via ConfigMap (`08-doctor-script-configmap.yaml`) and mounted at `/agent/diagnose.go`. The script:
1. Reads `/code/main.go` (mounted from `email-validator-src`)
2. Builds a structured prompt and POSTs to `$LLM_API_BASE/api/generate`
3. Prints the diagnosis (`BUG IDENTIFIED / ROOT CAUSE / CORRECTED CODE`) to stdout

Apply before the `SandboxTemplate`:
```bash
kubectl apply -f 08-doctor-script-configmap.yaml
```

> **Local smoke-test:** Before running in-cluster, validate the LLM call works from your machine:
> ```bash
> go run test-doctor-local.go
> ```
> This calls `localhost:11434` directly and prints the diagnosis. Confirm it works before proceeding.

---

### Component 2.7: SandboxWarmPool

Pre-warm two sandbox pods so that when the Pipeline Doctor fires a `SandboxClaim`, checkout is near-instant (no cold-start latency):

```yaml
apiVersion: extensions.agents.x-k8s.io/v1beta1
kind: SandboxWarmPool
metadata:
  name: pipeline-doctor-pool
  namespace: pipeline-doctor
spec:
  replicas: 2
  sandboxTemplateRef:
    name: pipeline-doctor-llm-template
```

```bash
# Apply and watch the pool warm up
kubectl apply -f components/2.7-warmpool.yaml
kubectl -n pipeline-doctor get sandboxwarmpool pipeline-doctor-pool -w
# Wait until readyReplicas == 2
```

---

## 3. Demo Narrative & Story (Talking Points — 5 Minutes)

> **Presenter cue:** Set the scene before touching the terminal.

**The Problem (1 min)**
> "A Go microservice — `email-validator` — deployed in a customer's CodeStudio environment has been crash-looping for two hours. Every pod restart ends in the same Go runtime panic. The on-call engineer is blocked. There is no automated way to diagnose, reproduce, or fix the crash without a human pulling logs and experimenting locally. We're going to change that."

**The Vision (2 min)**
> "Imagine a 'Pipeline Doctor' — an AI agent that wakes up when a pod crashes, spins up an ephemeral, kernel-isolated sandbox, reads the crashing pod's logs and source code from inside the cluster, pinpoints the exact bug, validates a fix by compiling and running it *inside the sandbox*, and hands back a passing run — all without ever touching the customer's namespace or the host kernel."

**Why `agent-sandbox`? (2 min)**
Key talking points:
- **Untrusted code is the threat model.** AI-generated scripts are as dangerous as customer-supplied code. gVisor's user-space kernel means a compromised sandbox cannot do kernel exploits.
- **Sub-second provisioning.** Unlike a new VM, `AgentSandbox` resources spin up a pod with an alternate runtime in milliseconds — ideal for CI latency budgets.
- **Kubernetes-native lifecycle.** The TTL-based cleanup, resource quotas, and audit logs are all standard Kubernetes primitives. No bespoke orchestration layer.
- **Multi-tenancy by default.** Each customer failure gets its own isolated sandbox; the gVisor boundary enforces strict separation even on shared nodes.

---

## 4. Live `kubectl` Demo Script (10 Minutes)

> **Presenter cue:** Share your terminal. Use a large font (≥18pt). Each `Act` has a target time in brackets.

### Act 1 — Show the Crashing Go Pod [0:00 – 2:00]

```bash
# Show the Deployment and its pod status
kubectl -n pipeline-doctor get pods -l app=email-validator
# STATUS: CrashLoopBackOff

# Read the panic log from the last failed container
kubectl -n pipeline-doctor logs -l app=email-validator --previous

# Highlight the exact panic line
kubectl -n pipeline-doctor logs -l app=email-validator --previous \
  | grep -A 8 "panic:"
```

> **Say:** "The pod is stuck in `CrashLoopBackOff`. The logs show a Go runtime panic on `main.go:13`: `index out of range [1] with length 1`. This is a regex bug — the developer called `FindStringSubmatch` but the regex has no capture groups, so `matches[1]` is always an out-of-bounds access. The Pipeline Doctor agent has parsed this. It is about to provision a sandbox to inspect the live pod, read the source, and validate a fix."

---

### Act 2 — Pipeline Doctor Provisions the Sandbox [2:00 – 5:00]

The Pipeline Doctor emits a `SandboxClaim` — this checks out one of the pre-warmed pods from the `SandboxWarmPool`, injecting the run-specific target labels. Because the pool already has running pods, checkout is near-instant.

```bash
cat <<'EOF' | kubectl apply -f -
apiVersion: extensions.agents.x-k8s.io/v1alpha1
kind: SandboxClaim
metadata:
  name: pipeline-doctor-run-42
  namespace: pipeline-doctor
  labels:
    pipeline.codestudio.acquia.com/target-app: "email-validator"
    pipeline.codestudio.acquia.com/run-id: "42"
spec:
  sandboxTemplateRef:
    name: pipeline-doctor-llm-template
  warmpool: "pipeline-doctor-pool"
  lifecycle:
    ttlSecondsAfterFinished: 300
    shutdownPolicy: Delete
EOF
```

```bash
# Watch the claim bind to a warm sandbox instantly
kubectl -n pipeline-doctor get sandboxclaim pipeline-doctor-run-42 -w
```

> **Say:** "The `SandboxClaim` binds to a pre-warmed pod in under a second — there is no provisioning delay. The pod is already running under the `runsc` (gVisor) runtime handler. The agent container inherited the `LLM_API_BASE=http://ollama.local:11434` environment variable and the `hostAliases` entry from the `SandboxTemplate`, so it can call the local Ollama instance on the presenter's host machine without any DNS lookup or external network hop — exactly the pattern from the upstream `llm.yaml` example."

```bash
# Confirm the sandbox pod uses the gVisor runtime
kubectl -n pipeline-doctor get pod \
  -l sandbox.x-k8s.io/name=pipeline-doctor-run-42 \
  -o jsonpath='{.items[0].spec.runtimeClassName}' && echo

# Confirm hostAliases injected ollama.local
kubectl -n pipeline-doctor get pod \
  -l sandbox.x-k8s.io/name=pipeline-doctor-run-42 \
  -o jsonpath='{.items[0].spec.hostAliases}' | python3 -m json.tool
```

---

### Act 3 — Agent Inspects the Pod, Calls Ollama, Validates the Fix [5:00 – 8:00]

```bash
# Stream the agent's investigation log from inside the gVisor sandbox
kubectl -n pipeline-doctor logs \
  -l sandbox.x-k8s.io/name=pipeline-doctor-run-42 \
  -f --tail=80
```

> **Say:** "Phase 1 — the agent calls the Kubernetes API to pull the crash logs from the live `email-validator` pod. It parses the stack trace and locates `main.go:13`: `FindStringSubmatch` is called on a regex with zero capture groups, so `matches[1]` is always an out-of-bounds access. The panic is 100% deterministic."

> "Phase 2 — the agent fetches the Go source directly from the `email-validator-src` ConfigMap. It constructs a structured prompt containing the full stack trace and the source file, then calls `POST http://ollama.local:11434/api/generate`. The `ollama.local` hostname resolves via the `hostAliases` entry that was injected by the `SandboxTemplate` — the same pattern as the upstream `llm.yaml` example. The LLM is Llama 3.2, running locally on the presenter's host machine."

> "Phase 3 — Ollama responds with a corrected `validateEmail` function that replaces `FindStringSubmatch` + index access with `regexp.MatchString`. The agent writes the patched `main.go` to a temp path and runs `go run` inside the gVisor sandbox. Watch the output: three emails, correct results, exit code zero."

```bash
# Once logs confirm completion, inspect the structured sandbox status
kubectl -n pipeline-doctor get sandboxclaim pipeline-doctor-run-42 \
  -o jsonpath='{.status.sandbox}' | python3 -m json.tool
```

---

### Act 4 — Results & Automated Cleanup [8:00 – 10:00]

```bash
# Read the structured result the agent wrote to the sandbox status
kubectl -n pipeline-doctor get sandboxclaim pipeline-doctor-run-42 \
  -o jsonpath='{.status.sandbox}' | python3 -m json.tool
```

Expected output:
```json
{
  "status": "fixed",
  "targetApp": "email-validator",
  "bug": {
    "file": "main.go",
    "line": 13,
    "type": "runtime-panic",
    "description": "FindStringSubmatch on a zero-capture-group regex; matches[1] is always out of range"
  },
  "fix": {
    "description": "Replace FindStringSubmatch + index access with regexp.MatchString",
    "diff": "- return matches[1] != \"\"\n+ matched, _ := regexp.MatchString(pattern, email)\n+ return matched"
  },
  "validatedExitCode": 0,
  "durationSeconds": 4.2
}
```

> **Say:** "Structured result: root cause, exact line number, fix description, the one-line diff, and a validated exit code of zero. In production this triggers a draft PR to the customer's repo with the diff attached and the passing sandbox log as CI evidence."

```bash
# Show TTL — SandboxClaim auto-deletes 300s after completion (shutdownPolicy: Delete)
kubectl -n pipeline-doctor get sandboxclaim pipeline-doctor-run-42 \
  -o jsonpath='{.status.conditions}' | python3 -m json.tool

# Force cleanup now if TTL has not yet elapsed
kubectl -n pipeline-doctor delete sandboxclaim pipeline-doctor-run-42
```

> **Say:** "The claim and its underlying sandbox pod are gone. The warm pool immediately replenishes — it spins up a fresh pre-warmed pod to keep the pool at 2 replicas, ready for the next failure. No lingering state. The `email-validator` namespace was never written to. The host kernel was never reachable from the agent code."

---

## 5. Architecture Deep-Dive (3 Minutes)

```
 Host Machine (presenter's Mac)
   └── Ollama (llama3.2 @ :11434)
           ▲  hostAliases: ollama.local → 172.18.0.1
           │
 CodeStudio Webhook
        │
        ▼
 Pipeline Doctor Agent (Deployment)
        │  emits SandboxClaim
        ▼
 extensions controller — SandboxWarmPool (pre-warmed pods)
        │  binds claim to a warm pod (sub-second)
        ▼
 agent-sandbox Controller Manager
        │  pod already running with runtimeClassName=runsc
        ▼
 gVisor (runsc) Sandbox Pod          ← kernel boundary here
   ├── hostAliases: ollama.local (from SandboxTemplate)
   ├── LLM_API_BASE=http://ollama.local:11434 (from SandboxTemplate)
   └── agent-executor container
           │  1. reads crash logs + source (K8s API)
           │  2. calls Ollama → LLM generates fix
           │  3. go run validates patched binary
           └── writes structured result → SandboxClaim status
```

**Key components to highlight:**

| Component | Role |
|---|---|
| `SandboxTemplate` | Defines the LLM-wired environment: `hostAliases`, env vars, NetworkPolicy |
| `SandboxWarmPool` | Pre-warms N pods from the template — zero cold-start latency |
| `SandboxClaim` | Checks out a warm pod per agent invocation; carries TTL + shutdown policy |
| Controller Manager | Reconciles Claim → binds to warm Sandbox pod with correct `runtimeClassName` |
| gVisor (`runsc`) | User-space kernel — syscall interception without a full VM |
| Ollama (host) | Local LLM; reachable via `hostAliases` injection, never exposed outside the node |

**Why `SandboxTemplate` + `SandboxWarmPool` instead of a raw `Sandbox`?**
> `SandboxTemplate` centralises the LLM configuration (Ollama URL, NetworkPolicy, runtime class) so every sandbox environment is consistent and operator-controlled. `SandboxWarmPool` eliminates provisioning latency by keeping ready pods available — the pattern CI platforms need for tight latency budgets. A raw `Sandbox` provides none of this.

---

## 6. Acquia Pipelines / CodeStudio Connection (2 Minutes)

**The direct mapping:**

| Demo Component | CodeStudio Equivalent |
|---|---|
| `email-validator` CrashLoopBackOff pod | Failing customer microservice (crash alert webhook) |
| `email-validator-src` ConfigMap | Customer's source code artifact (Git or registry) |
| Pipeline Doctor agent | New CodeStudio service: `pipeline-doctor` |
| `SandboxTemplate` (LLM-enabled) | Per-tier sandbox policy: Ollama URL, NetworkPolicy, runtime class |
| `SandboxWarmPool` | Pre-provisioned sandbox fleet per tenant tier |
| `SandboxClaim` | Per-failure ephemeral investigation environment checkout |
| `gvisor-isolated-runtime` RuntimeClass | Multi-tenant isolation policy (one per tier) |
| Ollama (host) → `hostAliases` | Internal LLM service (e.g., Azure OpenAI endpoint via private link) |
| `SandboxClaim` TTL + `shutdownPolicy: Delete` | PR creation + audit log entry + auto-cleanup |

**Proposed rollout path:**
1. **Phase 1 (PoC):** Deploy pipeline-doctor agent in a dedicated namespace. Trigger manually on flagged failures. Output is a Slack message with the suggested fix diff.
2. **Phase 2 (Beta):** Integrate with CodeStudio GitHub App. Auto-open draft PRs with fix + passing sandbox log as evidence.
3. **Phase 3 (GA):** Implement `SandboxClass` admission policies per customer tier (standard = runc, enterprise = gVisor/kata). Rate-limit sandboxes per tenant via ResourceQuota.

---

## 7. Q&A Anticipated Questions (2 Minutes)

**Q: What LLM does the agent use, and does it ever leave the cluster?**
> Llama 3.2 via Ollama, running locally on the presenter's host machine. The sandbox pod reaches it via `hostAliases` — a `/etc/hosts` entry injected by the `SandboxTemplate` that maps `ollama.local` to the Docker network gateway IP. No traffic leaves the local machine. In production, you'd point the `SandboxTemplate` at an internal LLM endpoint (e.g., an Azure OpenAI private-link URL) and update the `NetworkPolicy` egress rule accordingly — the swap is one YAML field.

**Q: What if the agent's generated fix is wrong?**
> The sandbox validates before any PR is opened. A failing exit code blocks the PR. The human is only presented with a *passing* build diff.

**Q: How is this different from just spinning up a new kind cluster per failure?**
> Order-of-magnitude faster (milliseconds vs. minutes), no external infrastructure cost, and the lifecycle is managed by the existing Kubernetes control plane — no separate fleet to operate.

**Q: What's the blast radius if the agent goes rogue?**
> gVisor intercepts every syscall. Host filesystem, network, and kernel are unreachable. ResourceLimits cap CPU/memory. TTL ensures the pod dies. The worst case is a wasted sandbox pod that auto-deletes in 5 minutes.

**Q: Does this work with Kata Containers instead of gVisor?**
> Yes — swap `handler: runsc` for `handler: kata` in the `SandboxClass`. The `AgentSandbox` CR is runtime-agnostic; isolation policy lives entirely in the `SandboxClass`.

---

## 8. Demo Artifacts Checklist

Before starting the presentation, verify:

- [ ] `kubectl get nodes` — all nodes `Ready`
- [ ] `kubectl get runtimeclass gvisor-isolated-runtime` — exists
- [ ] `ollama list` — `llama3.2` model present; `curl http://localhost:11434/api/tags` returns a response
- [ ] `OLLAMA_HOST=0.0.0.0 ollama serve` — Ollama listening on all interfaces
- [ ] `export OLLAMA_HOST_IP=$(docker network inspect kind --format '{{range .IPAM.Config}}{{.Gateway}}{{end}}')` — recorded and substituted in Component 2.6 / 2.7 manifests
- [ ] `kubectl -n pipeline-doctor get sandboxtemplate pipeline-doctor-llm-template` — exists, `hostAliases` has correct IP
- [ ] `kubectl -n pipeline-doctor get sandboxwarmpool pipeline-doctor-pool` — `readyReplicas == 2`
- [ ] `kubectl -n pipeline-doctor get deployment email-validator` — pod is in `CrashLoopBackOff`
- [ ] `kubectl -n pipeline-doctor logs -l app=email-validator --previous` — shows Go panic on `main.go:13`
- [ ] `kubectl -n pipeline-doctor get configmap email-validator-src` — exists with `main.go` key
- [ ] `kubectl -n pipeline-doctor get serviceaccount pipeline-doctor-agent` — exists
- [ ] `docker pull ghcr.io/acquia/pipeline-doctor-agent:latest` — image pre-pulled locally (avoid pull latency during demo)
- [ ] Terminal font ≥ 18pt, dark theme, no notification banners
- [ ] Slides open in second monitor (if available) — architecture diagram on deck during Act 2 pause