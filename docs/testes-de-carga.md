# Testes de carga (R12)

Com a aplicação rodando e **sem agentes ou usuários operando em PETR4**:

```bash
docker compose up -d --build
go run ./cmd/loadtest
```

Leva alguns minutos. São executados os cenários `usuários:ordens por segundo de cada um`
`5:2`, `20:2`, `50:2`, `100:2` e `100:20` (sobrecarga). Os arquivos saem em
`docs/carga/`:

* `relatorio-testes-carga.md`: tabelas de vazão, latência, CPU e memória, e
  conferência de dinheiro e ações;
* `resultados.json`: os mesmos dados para outras análises.

CPU e memória são lidos com `docker stats`; por isso, execute na raiz do projeto.

| Opção | Padrão | Uso |
|---|---|---|
| `-scenarios` | `5:2,20:2,50:2,100:2,100:20` | outros cenários |
| `-duration` | `30s` | tempo de envio de cada um |
| `-drain` | `90s` | espera máxima pelas respostas |
| `-ticker` | `PETR4` | ativo usado (deve estar em `TICKERS`) |
| `-server` | `http://localhost` | endereço da aplicação |
| `-out` | `docs/carga` | pasta do relatório |

Cada execução cria contas novas (`carga-...`), que permanecem no banco.
Antes de entregar, leia o relatório: a coluna **Consistência** deve mostrar `OK`.
