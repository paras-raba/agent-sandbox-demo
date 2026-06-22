// test-doctor-local.go — run with: go run test-doctor-local.go
// Quick local smoke-test for the pipeline-doctor LLM call.
// Adjust OLLAMA_BASE and MODEL as needed, then copy the working values
// back into 05-sanboxtemplate.yaml (LLM_MODEL) and 08-doctor-script-configmap.yaml.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
)

const (
	OLLAMA_BASE = "http://localhost:11434"
	MODEL       = "llama3.2:1b"
	BUGGY_CODE  = `package main

import (
    "fmt"
    "log"
    "regexp"
)

func validateEmail(email string) bool {
    re := regexp.MustCompile("^[a-zA-Z0-9._%+\\-]+@[a-zA-Z0-9.\\-]+\\.[a-zA-Z]{2,4}$")
    matches := re.FindStringSubmatch(email)
    return matches[1] != "" // panic: index out of range [1] with length 1
}

func main() {
    emails := []string{"alice@acquia.com", "bob@codestudio.io", "not-an-email"}
    log.Println("email-validator service starting...")
    for _, email := range emails {
        fmt.Printf("%-30s -> valid=%v\n", email, validateEmail(email))
    }
    log.Println("done.")
}`
)

type OllamaRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type OllamaResponse struct {
	Response string `json:"response"`
	Error    string `json:"error,omitempty"`
}

func main() {
	prompt := fmt.Sprintf(
		"You are an expert Go engineer acting as a CI Pipeline Doctor.\n"+
			"Analyze the following Go source code, identify every bug, explain why each one\n"+
			"causes a runtime failure, and provide the fully corrected source.\n\n"+
			"Source code:\n```go\n%s\n```\n\n"+
			"Reply in this exact format:\n"+
			"1. BUG IDENTIFIED: <one-line description>\n"+
			"2. ROOT CAUSE: <detailed explanation>\n"+
			"3. CORRECTED CODE:\n```go\n<fixed source>\n```",
		BUGGY_CODE,
	)

	payload, _ := json.Marshal(OllamaRequest{
		Model:  MODEL,
		Prompt: prompt,
		Stream: false,
	})

	log.Printf("Calling %s with model %s ...\n", OLLAMA_BASE, MODEL)
	resp, err := http.Post(OLLAMA_BASE+"/api/generate", "application/json", bytes.NewReader(payload))
	if err != nil {
		log.Fatalf("HTTP call failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		log.Fatalf("Ollama returned %d: %s", resp.StatusCode, string(body))
	}

	var ollamaResp OllamaResponse
	if err := json.Unmarshal(body, &ollamaResp); err != nil {
		log.Fatalf("Failed to parse response: %v\nraw: %s", err, string(body))
	}
	if ollamaResp.Error != "" {
		log.Fatalf("Ollama error: %s", ollamaResp.Error)
	}

	fmt.Println("\n========== Pipeline Doctor Diagnosis ==========")
	fmt.Println(ollamaResp.Response)
	fmt.Println("================================================")
}
