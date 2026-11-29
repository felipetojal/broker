# Bolsa de Valores

Simulador de bolsa de valores multiplayer, desenvolvido para a disciplina de Sistemas Distribuídos (COMP0470, UFS). Investidores enviam ordens de compra e venda em tempo real por WebSocket; um motor de negociação casa as ordens, e PostgreSQL e RabbitMQ garantem persistência e recuperação.

## Time

* Luiz Felipe Tojal Gomes Corumba
* Lucas Dantas Vasconcelos

## Sumário

1. [Como executar](#como-executar)
2. [Agentes automatizados](#agentes-automatizados)
3. [Regras do mercado](#regras-do-mercado)
4. [Arquitetura](#arquitetura)
5. [Protocolos e API](#protocolos-e-api)
6. [Autenticação e sessões](#autenticação-e-sessões)
7. [Persistência e consistência](#persistência-e-consistência)
8. [Tolerância a falhas](#tolerância-a-falhas)
9. [Observabilidade](#observabilidade)
10. [Testes](#testes)
11. [Limitações conhecidas](#limitações-conhecidas)

## Como executar

Requisitos: Docker com Docker Compose. Para os agentes e os testes, também Go 1.25 ou superior.

```bash
cp .env.example .env
# Preencha JWT_SECRET (gere com: openssl rand -hex 32) e AGENT_PASSWORD.
docker compose up -d --build
```

| Endereço | Conteúdo |
|---|---|
| http://localhost/ | Terminal do investidor: cadastro, login, conta e ordens |
| http://localhost/dashboard | Painel público do mercado: preços, livro e negócios |
| http://localhost:15673 | Painel do RabbitMQ (`guest` / `guest`) |
| `localhost:5433` | PostgreSQL (`postgres` / `postgres`, banco `Bolsa`) |

Para jogar: abra o terminal, informe usuário e senha, clique em **Cadastrar** e depois em **Entrar**. Os preços e saldos são inteiros em **centavos**.

Comandos úteis:

```bash
docker compose logs -f motor_p   # acompanhar o motor
docker compose down              # parar, mantendo os dados
docker compose down -v           # parar e APAGAR os dados
```

### Variáveis de ambiente do motor

| Variável | Padrão | Descrição |
|---|---|---|
| `JWT_SECRET` | obrigatória | Chave dos tokens, com 32 bytes ou mais |
| `SESSION_TTL` | `8h` | Duração de uma sessão |
| `DB_URL` | PostgreSQL local, porta 5432 | Conexão com o banco |
| `RABBITMQ_URL` | RabbitMQ local, porta 5672 | Conexão com a fila |
| `TICKERS` | `PETR4` | Ativos negociáveis, separados por vírgula |
| `TRADE_QUEUE` | `bolsa_trades_settlement` | Fila de liquidação |
| `INITIAL_CASH` | `1000000` | Saldo inicial de novos investidores, em centavos |
| `INITIAL_STOCK` | `100` | Ações iniciais de cada ativo |
| `HTTP_ADDR` | `:8080` | Endereço de escuta |

No Compose, `DB_URL`, `RABBITMQ_URL`, `TICKERS` e `TRADE_QUEUE` estão definidos em `docker-compose.yml`. Para mudar `INITIAL_CASH`, `INITIAL_STOCK` ou `HTTP_ADDR`, acrescente a variável ao serviço `motor_p`.

### Execução sem contêiner para o motor

Com PostgreSQL e RabbitMQ do Compose no ar e o `motor_p` parado:

```bash
bash scripts/db-up.sh
set -a; source .env; set +a
DB_URL=postgres://postgres:postgres@localhost:5433/Bolsa \
RABBITMQ_URL=amqp://guest:guest@localhost:5673/ \
TICKERS=PETR4,PRIO3,ITUB4,BBDC4 go run .
```

O terminal fica em http://localhost:8080/.

## Agentes automatizados

O programa `cmd/random-trader` cria contas próprias e opera como um cliente comum (login e WebSocket). As contas precisam ser criadas com o motor parado, pois ele as carrega ao iniciar.

```bash
set -a; source .env; set +a      # exporta AGENT_PASSWORD

docker compose stop motor_p
go run ./cmd/random-trader -prepare -run-id npc1 -agents 20 -ticker PETR4
docker compose start motor_p

go run ./cmd/random-trader -run-id npc1 -agents 20 -ticker PETR4 -duration 5m
```

| Estratégia (`-strategy`) | Comportamento |
|---|---|
| `random` (padrão) | Compra e venda com preço e quantidade sorteados em torno de uma referência |
| `momentum` | Acompanha a variação recente do preço |
| `reversion` | Aposta no retorno do preço após uma variação |
| `zscore` | Um agente de reversão por z-score e os demais aleatórios |
| `mixed` | Metade aleatória e metade com a estratégia de `-signal` (número par, mínimo 4) |

Cada execução gera relatórios (`report.html`, `report.json` e arquivos CSV) em `agent_runs/`. Use `go run ./cmd/random-trader -help` para ver os demais parâmetros. Contas criadas por versões anteriores não têm senha: use um `-run-id` novo.

### Agentes no Docker Compose

Com `AGENT_PASSWORD` preenchida no `.env`:

```bash
docker compose down
docker compose --profile agentes up -d --build
docker compose logs -f agentes_petr4
docker compose --profile agentes down      # parar tudo
```

* `agentes_prepare` cria as contas que faltam antes de o motor iniciar. Ao aumentar `AGENT_COUNT`, execute `down` antes do `up`.
* Cada serviço `agentes_*` opera um ativo com a estratégia `random`. Ao terminar `AGENT_DURATION` (padrão 10m), outra execução começa.
* `AGENT_COUNT` é a quantidade por ativo (padrão 6, número par).
* Ordens deixadas por uma execução interrompida são canceladas na seguinte.
* Ao mudar `TICKERS`, atualize os serviços de agentes no `docker-compose.yml`.

## Regras do mercado

* **Ativos (Compose):** PETR4, PRIO3, ITUB4 e BBDC4.
* **Capital inicial:** 1.000.000 centavos e 100 ações de cada ativo.
* **Ordens:** limitadas, com preço e quantidade inteiros e positivos (tick e lote de 1).
* **Reserva:** ao enviar uma ordem, o saldo (compra) ou as ações (venda) ficam reservados.
* **Prioridade:** melhor preço primeiro (maior na compra, menor na venda); no empate, a ordem mais antiga.
* **Execução:** há negócio quando o preço de compra é maior ou igual ao de venda. Execuções parciais são permitidas.
* **Preço do negócio:** é sempre o preço da **ordem de venda**. A diferença reservada pelo comprador é devolvida na liquidação.
* **Expiração:** ordens abertas há mais de 30 minutos são canceladas e a reserva é devolvida.
* **Cancelamento:** somente pelo dono da ordem.
* **Funcionamento:** contínuo, sem horário de abertura ou fechamento.

## Arquitetura

Arquitetura cliente-servidor, com um motor central e serviços de apoio em contêineres.

```mermaid
flowchart LR
    H[Navegador: terminal e painel] -->|HTTP e WebSocket| N[Nginx]
    A[Agentes] -->|HTTP e WebSocket| N
    N --> M
    subgraph M[Motor em Go]
        AU[Autenticação e sessões]
        OS[Admissão de ordens]
        ME[Matching Engine]
        LQ[Liquidação e persistência]
        HB[Hub WebSocket]
    end
    AU --> P[(PostgreSQL)]
    OS --> ME
    OS --> P
    ME -->|publica o negócio| R[[RabbitMQ]]
    R -->|consome| LQ
    LQ --> P
    LQ --> HB
    HB --> N
    A -.->|criação de contas e conferência| P
```

### Caminho de uma ordem

1. O motor reserva saldo ou ações em memória.
2. A ordem é gravada no PostgreSQL.
3. O Matching Engine a insere no livro do ativo e procura contrapartes.
4. Cada negócio é gravado no diário (`matching_outbox`) junto com a nova quantidade das ordens.
5. O negócio é publicado no RabbitMQ, com confirmação do broker.
6. O consumidor liquida saldo e carteira em memória.
7. Um processo grava a liquidação em lote (a cada 100 negócios ou 2 segundos).
8. Só então a mensagem é confirmada na fila e enviada aos clientes.

### Organização do código

| Caminho | Responsabilidade |
|---|---|
| `main.go`, `session.go` | Inicialização, rotas e ligação entre os componentes |
| `internal/auth` | Cadastro, senhas, tokens e sessões |
| `internal/ws` | Conexões WebSocket e distribuição de eventos |
| `internal/engine` | Livro de ofertas e Matching Engine |
| `internal/user` | Saldos, carteiras e reservas em memória |
| `internal/db` | Persistência, diário e recuperação |
| `internal/broker` | Publicação e consumo no RabbitMQ |
| `internal/marketview` | Consultas públicas de mercado |
| `cmd/random-trader`, `internal/agents` | Agentes automatizados |

### Tecnologias e justificativas

| Tecnologia | Motivo |
|---|---|
| Go | Concorrência nativa (goroutines, canais e locks) e detector de condições de corrida |
| PostgreSQL | Transações atômicas e restrições que impedem saldos negativos |
| RabbitMQ | Mensagens persistentes, confirmação e reentrega entre o casamento e a liquidação |
| WebSocket | Comunicação bidirecional para ordens e notificações |
| Nginx | Porta única de entrada e bloqueio das rotas de diagnóstico |
| Docker Compose | Ambiente reproduzível |

## Protocolos e API

| Método e rota | Autenticação | Função |
|---|---|---|
| `POST /register` | não | Cria a conta: `{"username": "...", "password": "..."}` |
| `POST /login` | senha | Mesmo corpo; devolve `token`, `user_id` e `expires_at` |
| `GET /session` | `Authorization: Bearer <token>` | Saldo, carteira e ordens abertas do próprio usuário |
| `POST /logout` | `Authorization: Bearer <token>` | Revoga a sessão e fecha suas conexões |
| `GET /ws?token=<token>` | token | Conexão em tempo real |
| `GET /market/metrics?ticker=` | não | Melhores ofertas e último preço |
| `GET /market/book?ticker=` | não | Livro agregado por preço |
| `GET /market/trades?ticker=` | não | Negócios já persistidos |

### Mensagens do WebSocket

O cliente envia uma lista JSON (até 512 bytes). `type` vale 1 para compra e 2 para venda:

```json
[{"id": "id-unico", "ticker": "PETR4", "price": 100, "quantity": 10, "type": 1, "cancel": false}]
```

Para cancelar, envie os dados da ordem com `"cancel": true`.

O servidor envia, separadas por quebra de linha:

* **estado da conta** (`"type": "session"`) logo após a conexão;
* **resposta da solicitação** (`"status": "accepted"`, `"canceled"` ou `"error"`);
* **negócios** liquidados (com `id_trade`), para todos os conectados.

## Autenticação e sessões

* **Cadastro:** nome de 3 a 32 caracteres (letras, números, `_` ou `-`) e senha de 8 a 128. Os prefixos `random_` e `load_` são reservados. Conta, carteira e credencial são criadas na mesma transação, e o investidor opera sem reiniciar o motor.
* **Senhas:** armazenadas como PBKDF2-SHA256, com salt aleatório e 600.000 iterações, na tabela `auth_credentials`.
* **Login:** usuário inexistente e senha errada recebem a mesma resposta (401).
* **Token:** JWT HS256 com emissor, usuário, identificador da sessão e validade. A chave vem de `JWT_SECRET`.
* **Sessão:** registrada em `auth_sessions`, o que permite revogar o token antes de expirar. Sessões e revogações sobrevivem a reinícios.
* **Vários dispositivos:** um usuário pode ter várias sessões. O logout encerra apenas a sessão usada.
* **Encerramento:** no logout ou na expiração, o servidor fecha a conexão com o código `4001` e o cliente deve fazer login de novo.
* **Autorização:** o dono de cada ordem é o usuário do token; o `id_user` enviado pelo cliente é ignorado.
* **Reconexão:** o terminal guarda o token na aba do navegador, tenta reconectar com intervalos crescentes e recupera saldo, carteira e ordens abertas.

## Persistência e consistência

| Dados | Tabelas |
|---|---|
| Contas e carteiras | `users`, `inventory` |
| Credenciais e sessões | `auth_credentials`, `auth_sessions` |
| Ordens | `orders` |
| Negócios e histórico | `trades`, `trade_persistence_receipts` |
| Diário de negócios a liquidar | `matching_outbox` |

Os ativos são configurados pela variável `TICKERS`.

**Consistência forte no motor:**

* um lock no gerenciador de usuários torna atômicas a reserva e a liquidação, impedindo o gasto duplo;
* um lock por livro ordena o casamento; a admissão e o cancelamento são serializados pelo motor;
* o diário e a redução das ordens são gravados em uma transação;
* o recibo do negócio, os saldos, as carteiras e a baixa no diário são gravados em outra;
* o identificador de cada negócio evita que uma reentrega movimente recursos duas vezes;
* um *advisory lock* no PostgreSQL impede dois motores sobre o mesmo banco.

**Consistência eventual nos clientes:** a notificação de um negócio chega após a persistência, em até cerca de 2 segundos. O painel público consulta o servidor periodicamente.

## Tolerância a falhas

| Falha | Comportamento | Recuperação |
|---|---|---|
| Cliente desconecta | A sessão e as ordens continuam válidas | O terminal reconecta e recebe o estado |
| Cliente lento | É desconectado quando sua fila enche | Reconecta normalmente |
| RabbitMQ indisponível | Novas ordens são recusadas | Reconexão automática |
| PostgreSQL indisponível | O motor encerra para não divergir do banco | Subir o banco e executar `docker compose up -d motor_p` |
| Motor cai | O estado permanece no PostgreSQL | No início, reconstrói reservas e livro e republica os negócios pendentes |

### Roteiro de demonstração de falha

1. Conecte dois investidores e deixe uma ordem aberta.
2. Execute `docker compose stop rabbitmq` e envie uma ordem: ela deve ser recusada.
3. Execute `docker compose start rabbitmq` e acompanhe a reconexão com `docker compose logs -f motor_p`.
4. Envie a contraparte e confira o negócio, o saldo e a carteira.

Na apresentação, explique o componente que falhou, o impacto esperado, a detecção, a reação, o estado preservado e a recuperação.

## Observabilidade

O motor registra em texto os eventos de inicialização, recuperação, autenticação e falhas de comunicação. Os logs não incluem senhas nem tokens. As métricas disponíveis são as de mercado (`/market/*`).

## Testes

```bash
go test -race ./...

# Inclui os testes de integração com o banco (usam esquemas temporários):
RECOVERY_TEST_DB_URL=postgres://postgres:postgres@localhost:5433/Bolsa go test -race ./...
```

Os testes cobrem o casamento e a recuperação do livro, a consistência das reservas, a persistência, o broker, os agentes, as consultas de mercado, as senhas, os tokens e o fluxo de cadastro, login e logout.

Para carga, execute os agentes com `-agents 5`, `20`, `50` e `100`, preparando um `-run-id` para cada cenário. O relatório com latência, vazão, CPU e memória **ainda está pendente**.

## Limitações conhecidas

* O terminal não mostra patrimônio total, preço médio, lucro/prejuízo nem histórico do investidor.
* O motor aceita ordens para ativos fora de `TICKERS`.
* Há uma única instância do motor, sem replicação.
* Não há métricas do sistema nem rastreamento de cada ordem nos logs.
* Não há TLS; o token do WebSocket vai na URL (o Nginx não registra os parâmetros).
* O cadastro é aberto e não há limite de tentativas de login.
* As senhas do PostgreSQL e do RabbitMQ no Compose são apenas para desenvolvimento.
* O motor não tem política de reinício automático no Compose.
* `docker-compose.stress.yml` depende de um arquivo ausente no repositório.
* `db/init.sql` é um modelo anterior e não é usado.
* Eventos econômicos e ranking não foram implementados.
