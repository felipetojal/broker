# Tolerância a falhas (R11)

## Comportamento

| Falha | Detecção | Reação e recuperação |
|---|---|---|
| Cliente perde a conexão | Ping/pong do WebSocket (até 60 s) ou fechamento | A sessão e as ordens continuam válidas. O terminal reconecta com intervalos crescentes e recebe saldo, carteira e ordens abertas |
| Ordem enviada sem resposta | O terminal guarda o ID até receber a resposta | Após reconectar, consulta `GET /orders/status?id=` e informa se foi registrada. Não reenvia sozinho |
| Cliente lento | Fila de envio cheia | É desconectado; os demais não são afetados |
| Motor cai | Fim do processo | O Docker reinicia; o motor reconstrói reservas e livro pelo PostgreSQL e republica negócios pendentes |
| PostgreSQL cai | Verificação da sessão exclusiva, a cada segundo | O motor encerra para não divergir do banco, é reiniciado, espera o banco voltar e recupera o estado |
| RabbitMQ cai | Fechamento da conexão | Novas ordens são recusadas; o motor reconecta sozinho |
| Dependência ausente na inicialização | Falha de conexão | O motor espera, com intervalos de até 5 s |
| Agente interrompido | Erro de conexão | No Compose, é reiniciado e cancela as ordens que ficaram abertas |

## Ordens durante uma falha

* Ordem **confirmada** (`accepted`) está gravada e sobrevive a reinícios.
* Ordem **sem resposta** pode ou não ter sido gravada: consulte pelo ID. Um ID já usado é recusado, então repetir o mesmo ID não duplica a operação.
* Ordens abertas continuam no livro enquanto o dono está desconectado e expiram após 30 minutos.

## Fora de um contêiner

Com `go run .`, o motor também espera as dependências, mas não há quem o reinicie: depois de uma queda do PostgreSQL, execute-o novamente.

## Roteiro de demonstração

Deixe um investidor conectado com uma ordem aberta e acompanhe com `docker compose logs -f motor_p`.

### 1. Queda do banco de dados

```bash
docker compose stop postgres      # o motor encerra, reinicia e fica esperando
docker compose ps
docker compose start postgres     # o motor recupera o estado
```

### 2. Queda do motor

```bash
docker compose exec motor_p kill 1     # o Docker o inicia de novo
```

`docker compose stop` e `docker compose kill` são paradas pedidas pelo operador: nesses casos o Docker não reinicia o serviço.

### 3. Queda do RabbitMQ

```bash
docker compose stop rabbitmq      # envie uma ordem: ela é recusada
docker compose start rabbitmq     # o motor reconecta
```

Em cada caso, mostre que a tela reconecta e que saldo, carteira e ordens abertas são os mesmos. Explique o componente que falhou, o impacto, a detecção, a reação, o estado preservado e a recuperação.
