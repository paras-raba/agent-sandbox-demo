## 1. Installation


export VERSION="v0.4.6"
kubectl apply -f https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v0.4.6/manifest.yaml
kubectl apply -f https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v0.4.6/extensions.yaml


## 2. Create Isolated runtime env

k apply -f 01-sandboxclass.yaml ## No longer required

## 3. Create Namespace

kubectl create namespace pipeline-doctor
kubectl label namespace pipeline-doctor demo=self-healing-ci

## 4. Create RBAC Policy for Sandbox

k apply -f 02-agent-rbac.yaml

## 5. Create Go Code Configmap

k apply -f 03-gocode-conigmap.yaml

## 6. Create Go Deployment

k apply -f 04-gocode-deployment.yaml

## 7. Wait for deployment

kubectl -n pipeline-doctor get pods -l app=email-validator -w

## 8. Show the panic message

kubectl -n pipeline-doctor logs -l app=email-validator --previous | grep -A 8 "panic:"

## 9. Start the local ollama server

OLLAMA_HOST=0.0.0.0 ollama serve

## 10. Pull the llama 3.2

ollama pull llama3.2:1b

## 11. Verify that the models exist

curl -s http://localhost:11434/api/tags | jq '.models[].name'

## 12. Check the llama host

# On macOS + Docker Desktop the kind nodes run inside a Linux VM.
# The Docker bridge gateway (172.x.x.1) is the VM — not the macOS host.
# Use host.docker.internal to resolve the actual macOS host IP from inside the VM.
export OLLAMA_HOST_IP=$(docker run --rm --add-host=host.docker.internal:host-gateway alpine \
  sh -c 'getent ahostsv4 host.docker.internal | head -1 | cut -d" " -f1')
echo "Ollama host IP: $OLLAMA_HOST_IP"

# Verify Ollama is reachable through it before updating the template
docker run --rm --add-host=host.docker.internal:host-gateway alpine \
  wget -qO- http://$OLLAMA_HOST_IP:11434/api/tags | head -c 200

## 13. Apply the doctor script ConfigMap

kubectl apply -f 08-doctor-script-configmap.yaml

## 13b. Change the Ollama IP in 05-sandboxtemplate.yaml & apply

kubectl apply -f 05-sanboxtemplate.yaml  

### NOTE: IF you get the error `ensure CRDs are installed first`

check the crd version

kubectl get crd sandboxtemplates.extensions.agents.x-k8s.io \
  -o jsonpath='{.spec.versions[*].name}' && echo

## 14. Start the warmup pool & wait for it

k apply -f 06-sandbox-warmup-pool.yaml

kubectl -n pipeline-doctor get sandboxwarmpool pipeline-doctor-pool -w

## 15. Show the faulty Go code

kubectl -n pipeline-doctor get pods -l app=email-validator

kubectl -n pipeline-doctor logs -l app=email-validator --previous

## 16. Bind the Pipeline Doctor (Sandbox claim) to the pre warmed up pods

kubectl apply -f 07-sandbox-claim.yaml

kubectl -n pipeline-doctor get sandboxclaim pipeline-doctor-run-42 -w

kubectl -n pipeline-doctor logs pipeline-doctor-run-42 -f