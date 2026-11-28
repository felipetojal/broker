#!/usr/bin/env bash
set -euo pipefail
project_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$project_dir"

docker compose config --quiet
docker compose up -d --wait postgres rabbitmq
# run cria uma execução nova mesmo se uma execução antiga já tiver concluído.
docker compose run --rm --no-deps db_schema
docker compose exec -T postgres psql -U postgres -d Bolsa -c '\dt'
