# Relatório de testes de carga (R12)

* **Data:** 30/11/2026 17:17 -03
* **Máquina geradora de carga:** linux/amd64, 16 CPUs lógicas, 11.6 GiB de memória, 11th Gen Intel(R) Core(TM) i7-11800H @ 2.30GHz
* **Alvo:** `http://localhost`, ativo PETR4
* **Tempo de envio por cenário:** 30s

## Método

Cada usuário virtual tem conta, sessão e WebSocket próprios e envia ordens limitadas de 1 ação ao mesmo preço, alternando compra e venda. A carga pretendida é `usuários × taxa`. Após o envio, o teste espera as respostas, cancela o que restou no livro e confere se o total de dinheiro e de ações das contas foi conservado.

* **Tempo de resposta:** do envio da ordem à resposta `accepted` ou `error`.
* **Tempo de negociação:** do envio da ordem que provocou o negócio até a primeira notificação recebida. Inclui matching, fila e gravação em lote (até 2 s).
* **Vazão:** quantidade dividida pelo tempo do primeiro envio à última resposta ou negócio (no mínimo, o tempo de envio).

## Vazão

| # | Usuários | Ordens/s por usuário | Enviadas | Aceitas | Recusadas | Sem resposta | Conexões perdidas | Ordens aceitas/s | Negócios | Negócios/s | Consistência |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 5 | 2 | 300 | 300 | 0 | 0 | 0 | 10.0 | 150 | 4.7 | OK |
| 2 | 20 | 2 | 1201 | 1201 | 0 | 0 | 0 | 40.0 | 600 | 19.4 | OK |
| 3 | 50 | 2 | 3000 | 3000 | 0 | 0 | 0 | 100.0 | 1500 | 46.8 | OK |
| 4 | 100 | 2 | 6000 | 6000 | 0 | 0 | 0 | 181.6 | 3000 | 85.5 | OK |
| 5 | 100 | 20 | 59995 | 26784 | 0 | 33211 | 0 | 222.7 | 13334 | 111.0 | OK |

## Latência (ms)

| # | Usuários | Conexão de todos | Resposta média | p50 | p95 | p99 | máx. | Negociação média | p50 | p95 | p99 | máx. |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 5 | 5 | 10.2 | 10.4 | 19.0 | 21.7 | 25.3 | 1116.4 | 991.7 | 1971.8 | 1986.5 | 1993.0 |
| 2 | 20 | 8 | 8.3 | 6.5 | 17.4 | 24.0 | 57.9 | 1194.2 | 1170.3 | 2082.2 | 2131.5 | 2183.0 |
| 3 | 50 | 14 | 9.0 | 8.9 | 18.0 | 27.9 | 58.3 | 1318.1 | 1311.7 | 2222.9 | 2358.9 | 2473.0 |
| 4 | 100 | 35 | 1697.1 | 1601.5 | 2997.1 | 3039.5 | 3058.0 | 2627.9 | 2508.7 | 4088.6 | 5283.8 | 5616.0 |
| 5 | 100 | 37 | 56034.5 | 56667.8 | 101905.0 | 106022.7 | 106857.4 | 56581.9 | 57223.3 | 102322.4 | 106206.8 | 106834.7 |

## CPU e memória

Amostras durante o envio e o escoamento. Em CPU, 100% equivale a um núcleo.

| # | Usuários | Componente | Amostras | CPU média | CPU máxima | Memória máxima |
|---|---|---|---|---|---|---|
| 1 | 5 | broker-motor_p-1 | 9 | 5.3% | 8.8% | 98.1 MiB |
| 1 | 5 | broker-nginx-1 | 9 | 0.8% | 1.1% | 14.1 MiB |
| 1 | 5 | broker-postgres-1 | 9 | 17.8% | 42.7% | 136.5 MiB |
| 1 | 5 | broker-rabbitmq-1 | 9 | 94.3% | 310.2% | 186.1 MiB |
| 2 | 20 | broker-motor_p-1 | 9 | 12.1% | 16.0% | 98.1 MiB |
| 2 | 20 | broker-nginx-1 | 9 | 1.6% | 2.2% | 14.8 MiB |
| 2 | 20 | broker-postgres-1 | 9 | 19.1% | 27.9% | 138.2 MiB |
| 2 | 20 | broker-rabbitmq-1 | 9 | 144.9% | 681.6% | 194.9 MiB |
| 3 | 50 | broker-motor_p-1 | 9 | 20.6% | 32.5% | 98.5 MiB |
| 3 | 50 | broker-nginx-1 | 9 | 3.2% | 6.8% | 15.6 MiB |
| 3 | 50 | broker-postgres-1 | 9 | 22.1% | 42.3% | 140.1 MiB |
| 3 | 50 | broker-rabbitmq-1 | 9 | 93.3% | 549.1% | 141.8 MiB |
| 4 | 100 | broker-motor_p-1 | 9 | 55.6% | 71.2% | 99.5 MiB |
| 4 | 100 | broker-nginx-1 | 9 | 10.8% | 13.7% | 17.5 MiB |
| 4 | 100 | broker-postgres-1 | 9 | 47.1% | 64.0% | 146.5 MiB |
| 4 | 100 | broker-rabbitmq-1 | 9 | 202.4% | 667.4% | 199.8 MiB |
| 5 | 100 | broker-motor_p-1 | 30 | 63.0% | 79.5% | 129.0 MiB |
| 5 | 100 | broker-nginx-1 | 30 | 16.3% | 34.6% | 18.8 MiB |
| 5 | 100 | broker-postgres-1 | 30 | 64.0% | 138.6% | 172.3 MiB |
| 5 | 100 | broker-rabbitmq-1 | 30 | 95.8% | 582.6% | 198.1 MiB |

## Comportamento observado

* A maior vazão foi de **222.7 ordens aceitas por segundo**, com 100 usuários a 20 ordens/s cada.
* Cenário 1: carga pretendida de 10 ordens/s, 10.0 enviadas e 10.0 aceitas por segundo; p95 de resposta de 19 ms.
* Cenário 2: carga pretendida de 40 ordens/s, 40.0 enviadas e 40.0 aceitas por segundo; p95 de resposta de 17 ms.
* Cenário 3: carga pretendida de 100 ordens/s, 100.0 enviadas e 100.0 aceitas por segundo; p95 de resposta de 18 ms.
* Cenário 4: carga pretendida de 200 ordens/s, 200.0 enviadas e 181.6 aceitas por segundo; p95 de resposta de 2997 ms.
* Cenário 5: carga pretendida de 2000 ordens/s, 1999.8 enviadas e 222.7 aceitas por segundo; p95 de resposta de 101905 ms. **Sobrecarga:** o sistema processou menos de 90% da carga pretendida. Houve 0 ordens recusadas, 33211 sem resposta, 0 falhas de envio e 0 conexões encerradas.

## Limitações

* Uma execução por cenário: os números variam entre execuções e máquinas.
* O gerador de carga roda na mesma máquina dos serviços quando o alvo é local, e disputa CPU com eles.
* Todas as ordens usam um único ativo e o mesmo preço; o livro não chega a ficar profundo.
* O banco acumula dados entre os cenários.
* As latências consideram só as ordens respondidas; em sobrecarga, as sem resposta ficam de fora.

Dados completos em `resultados.json`.
