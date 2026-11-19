.PHONY: up demo test down
up:      ## postgres + redis + Go API + dashboard -> http://localhost:8080/dashboard/  (API key: demo-key-change-me)
	docker compose up -d --build web
demo:    ## seed 3 links with 30 days of clicks
	docker compose run --rm --build demo
test:
	docker compose run --rm tests
down:
	docker compose down
