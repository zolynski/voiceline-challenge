-include .env
export

.PHONY: run test eval docker demo

run: ## Run the service locally on :8080
	go run ./cmd/server

test: ## Unit tests (offline, no API keys needed)
	go vet ./...
	go test ./...

eval: ## Score extraction against eval/cases (calls OpenAI). MODEL=... to compare models
	go run ./cmd/eval $(if $(MODEL),-model $(MODEL))

docker: ## Build and run with docker compose
	docker compose up --build

demo: ## Send the German sample note to a running service
	curl -s -F audio=@samples/de_baeckerei_huber.m4a -F contact_id=$(CONTACT_ID) http://localhost:8080/voice-notes
