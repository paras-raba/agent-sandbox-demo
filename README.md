# Pipeline Doctor — Kubernetes Agent-Sandbox Demo

A live demo showcasing how the Kubernetes [`agent-sandbox`](https://github.com/kubernetes-sigs/agent-sandbox) project (SIG Apps) can power a self-healing CI pipeline. A **Pipeline Doctor** AI agent securely provisions an isolated sandbox, reproduces a crashing pod, calls a local LLM to generate a fix, validates it, and reports a structured result — all without touching the customer's namespace or the host kernel.

---

## Overview

A Go microservice (`email-validator`) is deployed with a deliberate runtime bug — a `FindStringSubmatch` call on a zero-capture-group regex causes a guaranteed panic. The Pipeline Doctor agent:

1. Reads the crash logs from the live pod.
2. Fetches the Go source from a ConfigMap.
3. Calls a locally-running Ollama LLM to generate a fix.
4. Runs the patched binary inside a gVisor-isolated sandbox to validate it.
5. Outputs a structured JSON result (root cause, fix diff, exit code).

The entire execution happens inside an ephemeral, kernel-isolated `SandboxClaim` that auto-deletes after completion.

---

## Architecture

```
 Host Machine (presenter's Mac)
   └── Ollama (llama3.2:1b @ :11434)
           ▲  hostAliases: ollama.local → <OLLAMA_HOST_IP>
           │
 Pipeline Doctor Agent
        │  emits SandboxClaim
        ▼
 SandboxWarmPool (pre-warmed pods, sub-second checkout)
        │  binds claim to a warm pod
        ▼
 agent-sandbox Controller Manager
        │  pod runs with runtimeClassName=runsc (gVisor)
        ▼
 gVisor Sandbox Pod           ← kernel boundary
   ├── hostAliases: ollama.local
   ├── LLM_API_BASE=http://ollama.local:11434
   └── agent-executor (golang:alpine)
           │  1. reads crash logs + source (K8s API)
           │  2. calls Ollama → LLM generates fix
           │  3. go run validates patched binary
           └── writes structured result → SandboxClaim status
```

---

## Prerequisites

| Requirement | Details |
|---|---|
| `kind` cluster | Named `kind-agent-sandbox` |
| agent-sandbox operator | CRDs + controller installed (`v0.4.6`) |
| gVisor (`runsc`) | Configured as a `RuntimeClass` on the cluster |
| [Ollama](https://ollama.com) | Running on the host with `llama3.2:1b` pulled |
| `kubectl`, `jq` | Available in `$PATH` |

---

## Setup

- Read the [Notes](./Notes.md)