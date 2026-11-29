#!/usr/bin/env bash
# Teste com agentes nos quatro ativos ao mesmo tempo.
# Rode na raiz do projeto:
#   bash teste_agentes.sh          motor no Docker Compose
#   bash teste_agentes.sh local    motor com "go run ."
# Opcional: AGENTES=20 DURACAO=5m bash teste_agentes.sh
set -euo pipefail

MODO=${1:-docker}
AGENTES=${AGENTES:-10}      # por ativo; número par, de 4 a 100
DURACAO=${DURACAO:-3m}
ATIVOS=(PETR4 PRIO3 ITUB4 BBDC4)
ID="t$(date +%d%H%M%S)"     # contas novas a cada execução

falhar() { echo "ERRO: $*" >&2; exit 1; }
[[ $MODO == docker || $MODO == local ]] || falhar "use 'docker' (padrão) ou 'local'"
[[ -f cmd/random-trader/main.go ]] || falhar "rode este script na raiz do projeto"
[[ -f .env ]] || falhar "arquivo .env não encontrado"
set -a; source .env; set +a
[[ -n ${AGENT_PASSWORD:-} ]] || falhar "preencha AGENT_PASSWORD no .env"
if [[ $MODO == docker ]]; then SERVIDOR=http://localhost; else SERVIDOR=http://localhost:8080; fi

TMP=$(mktemp -d)
PARADO=0
PIDS=()
limpar() {
    for pid in "${PIDS[@]}"; do kill "$pid" 2>/dev/null || true; done
    # Não deixa o motor parado se algo falhar durante a preparação.
    if [[ $PARADO == 1 ]]; then docker compose start motor_p || true; fi
    rm -rf "$TMP"
}
trap limpar EXIT

echo "== Compilando os agentes"
go build -o "$TMP/agentes" ./cmd/random-trader

if [[ $MODO == docker ]]; then
    echo "== Parando o motor para criar as contas"
    docker compose stop motor_p
    PARADO=1
else
    read -rp "Pare o motor (Ctrl+C no terminal do 'go run .') e tecle Enter: "
fi

for ativo in "${ATIVOS[@]}"; do
    "$TMP/agentes" -prepare -run-id "$ID-$ativo" -agents "$AGENTES" -ticker "$ativo"
done

if [[ $MODO == docker ]]; then
    echo "== Iniciando o motor"
    docker compose start motor_p
    PARADO=0
else
    read -rp "Inicie o motor ('go run .'), espere o recovery terminar e tecle Enter: "
fi

echo "== Executando $((AGENTES * ${#ATIVOS[@]})) agentes por $DURACAO"
echo "== Acompanhe em $SERVIDOR/dashboard"
for ativo in "${ATIVOS[@]}"; do
    "$TMP/agentes" -server "$SERVIDOR" -run-id "$ID-$ativo" -agents "$AGENTES" \
        -ticker "$ativo" -strategy mixed -duration "$DURACAO" >"$TMP/$ativo.log" 2>&1 &
    PIDS+=($!)
done

falhas=0
for i in "${!ATIVOS[@]}"; do
    ativo=${ATIVOS[$i]}
    if wait "${PIDS[$i]}"; then estado=OK; else estado=FALHOU; falhas=$((falhas + 1)); fi
    echo "--- $ativo: $estado"
    tail -n 2 "$TMP/$ativo.log"
done
PIDS=()

[[ $falhas == 0 ]] || falhar "$falhas de ${#ATIVOS[@]} execuções falharam"
echo "== Teste concluído. Relatórios em agent_runs/$ID-*/report.html"
